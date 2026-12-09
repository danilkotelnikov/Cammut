package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"cammut/internal/vault"
)

func TestAgentRunAuthAndCSRF(t *testing.T) {
	a := newAPI(t, nil)
	tok := a.login()

	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/agentrun/accounts", nil},
		{"GET", "/api/v1/agentrun/lookup", nil},
		{"GET", "/api/v1/agentrun/computers", nil},
		{"POST", "/api/v1/agentrun/runs", map[string]any{"agent_id": "ag1", "prompt": "hi"}},
		{"GET", "/api/v1/agentrun/runs/run_1", nil},
		{"GET", "/api/v1/agentrun/runs/run_1/files/out.txt", nil},
		{"POST", "/api/v1/agentrun/runs/run_1/cancel", map[string]any{"account": "acct1"}},
		{"POST", "/api/v1/agentrun/runs/run_1/control", map[string]any{"account": "acct1", "action": "pause"}},
		{"POST", "/api/v1/agentrun/workflows/validate", map[string]any{"definition": map[string]any{"start": "s1"}}},
	} {
		if resp := a.req(c.method, c.path, c.body, ""); resp.StatusCode != 401 {
			t.Fatalf("%s %s without session: got %d want 401", c.method, c.path, resp.StatusCode)
		}
	}

	breakers := map[string]func(*http.Request){
		"no X-Requested-With": func(r *http.Request) { r.Header.Del("X-Requested-With") },
		"foreign origin":      func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"null origin":         func(r *http.Request) { r.Header.Set("Origin", "null") },
		"form content type":   func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") },
	}
	for _, rt := range []struct {
		path string
		body any
	}{
		{"/api/v1/agentrun/runs", map[string]any{"agent_id": "ag1", "prompt": "hi"}},
		{"/api/v1/agentrun/runs/run_1/cancel", map[string]any{"account": "acct1"}},
		{"/api/v1/agentrun/runs/run_1/control", map[string]any{"account": "acct1", "action": "pause"}},
		{"/api/v1/agentrun/workflows/validate", map[string]any{"definition": map[string]any{"start": "s1"}}},
	} {
		for name, br := range breakers {
			resp := a.req("POST", rt.path, rt.body, tok, br)
			if resp.StatusCode != 403 && resp.StatusCode != 415 {
				t.Fatalf("POST %s with %s: got %d want 403/415", rt.path, name, resp.StatusCode)
			}
		}
	}
}

func mockAgentRunServer(t *testing.T, key1, key2 string, seenStart *map[string]any, seenValidate *map[string]any, mu *sync.Mutex) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		var acct string
		switch auth {
		case "Bearer " + key1:
			acct = "acct1"
		case "Bearer " + key2:
			acct = "acct2"
		default:
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"bad token"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/v2/usage":
			// Real live AgentRun v2 GET /v2/usage shape (F-02).
			if acct == "acct1" {
				_, _ = w.Write([]byte(`{"total_usd":1.24,"account":{"monthly_cap_usd":null,"month_to_date_usd":1.24,"balance_usd":8.76,"hard_stop":true},"debug":"` + key1 + `"}`))
			} else {
				_, _ = w.Write([]byte(`{"total_usd":0.00,"account":{"monthly_cap_usd":null,"month_to_date_usd":0.00,"balance_usd":10.00,"hard_stop":true}}`))
			}
		case r.Method == "GET" && r.URL.Path == "/v2/agents":
			// Real live AgentRun v2 GET /v2/agents shape: agent_id + definition.{id,name,harness,model,workflow}, no top-level id/name (F-01).
			if acct == "acct1" {
				_, _ = w.Write([]byte(`{"agents":[{"agent_id":"w90cd-cammut-ru-narrator","kind":"agentic","definition":{"id":"cammut-ru-narrator","name":"Code Agent","harness":"pi","model":"gpt-5"}},{"agent_id":"w90cd-bio-wf","kind":"workflow","definition":{"id":"bio-wf","name":"Bio Pipeline","workflow":{"start":"fetch","steps":{"fetch":{"kind":"agent"}}}}}]}`))
			} else {
				_, _ = w.Write([]byte(`{"agents":[{"agent_id":"w90cd-web-agent","kind":"agentic","definition":{"id":"web-agent","name":"Web Agent","harness":"browser","model":"gpt-5-mini"}}]}`))
			}
		case r.Method == "GET" && r.URL.Path == "/v2/runs":
			// Real live RunSummary shape with created_at/ended_at and cost.usd (F-09b).
			if acct == "acct1" {
				_, _ = w.Write([]byte(`{"runs":[{"run_id":"run-101","agent_id":"w90cd-cammut-ru-narrator","kind":"agentic","status":"working","cost":{"usd":0.12},"created_at":"2026-12-01T10:00:00Z","ended_at":"2026-12-01T10:00:04.2Z"},{"run_id":"run-102","agent_id":"w90cd-bio-wf","kind":"workflow","status":"completed","cost":{"usd":0.45},"created_at":"2026-12-01T10:00:00Z","ended_at":"2026-12-01T10:00:12.5Z"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"runs":[{"run_id":"run-201","agent_id":"w90cd-web-agent","kind":"agentic","status":"failed","cost":{"usd":0.02},"created_at":"2026-12-01T10:00:00Z","ended_at":"2026-12-01T10:00:00.8Z"}]}`))
			}
		case r.Method == "GET" && r.URL.Path == "/v2/workflows":
			// Live AgentRun v2 has no /v2/workflows listing endpoint (F-09e).
			t.Errorf("spurious GET /v2/workflows request must not be issued")
			w.WriteHeader(404)
		case r.Method == "GET" && r.URL.Path == "/v2/computers/running":
			if acct == "acct1" {
				_, _ = w.Write([]byte(`{"runs":[{"run_id":"run-101","agent_id":"w90cd-cammut-ru-narrator","status":"working","computer":{"kind":"desktop","provider":"groundbox","state":"ready"}}]}`))
			} else {
				_, _ = w.Write([]byte(`{"runs":[]}`))
			}
		case r.Method == "GET" && r.URL.Path == "/v2/computers":
			// Real live GET /v2/computers shape: kinds[].providers[] with ready/runs_refused (F-04).
			_, _ = w.Write([]byte(`{"kinds":[{"kind":"sandbox","offered":true,"providers":[{"id":"groundbox","name":"Groundbox","ready":true,"runs_refused":null},{"id":"daytona","name":"Daytona","ready":false,"runs_refused":"quota exhausted"}]},{"kind":"browser","offered":true,"providers":[{"id":"browserbase","name":"Browserbase","ready":true,"runs_refused":null}]}]}`))
		case r.Method == "POST" && r.URL.Path == "/v2/agents/w90cd-cammut-ru-narrator/runs":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if mu != nil && seenStart != nil {
				mu.Lock()
				*seenStart = body
				mu.Unlock()
			}
			if mc, ok := body["max_cost_usd"].(float64); ok && mc < 1.0 {
				w.WriteHeader(422)
				_, _ = w.Write([]byte(`{"error":{"code":"invalid_budget","message":"max_cost_usd must be >= 1.00 for effort low (` + key1 + `)"}}`))
				return
			}
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"run_id":"run-new-9","agent_id":"w90cd-cammut-ru-narrator","status":"queued"}`))
		case r.Method == "GET" && r.URL.Path == "/v2/runs/run-101":
			_, _ = w.Write([]byte(`{"run_id":"run-101","agent_id":"w90cd-cammut-ru-narrator","status":"working","token_echo":"` + key1 + `"}`))
		case r.Method == "GET" && r.URL.Path == "/v2/runs/run-101/files":
			_, _ = w.Write([]byte(`{"files":[{"path":"reports/out.txt","size":12}]}`))
		case r.Method == "GET" && r.URL.Path == "/v2/runs/run-101/timeline":
			_, _ = w.Write([]byte(`{"events":[{"type":"started"}]}`))
		case r.Method == "GET" && (r.URL.Path == "/v2/runs/run-101/files/reports/out.txt" || r.URL.Path == "/v2/runs/run-files-1/files/reports/out.txt"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("report ok " + key1))
		case r.Method == "POST" && r.URL.Path == "/v2/runs/run-101/cancel":
			_, _ = w.Write([]byte(`{"run_id":"run-101","status":"cancelled"}`))
		case r.Method == "POST" && r.URL.Path == "/v2/runs/run-101/messages":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == "POST" && r.URL.Path == "/v2/workflows/validate":
			// Real live /v2/workflows/validate contract: {"workflow": <object>, "tools"?: [...]}, additionalProperties: false (F-03).
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(400)
				return
			}
			if mu != nil && seenValidate != nil {
				mu.Lock()
				*seenValidate = body
				mu.Unlock()
			}
			for k := range body {
				if k != "workflow" && k != "tools" {
					w.WriteHeader(422)
					_, _ = w.Write([]byte(`{"error":{"code":"extra_forbidden","message":"Extra inputs are not permitted: ` + k + `"}}`))
					return
				}
			}
			wf, ok := body["workflow"].(map[string]any)
			if !ok {
				w.WriteHeader(422)
				_, _ = w.Write([]byte(`{"error":{"code":"missing","message":"workflow field is required"}}`))
				return
			}
			if wf["invalid_demo"] == true {
				// HTTP 200 with ok: false (F-03).
				_, _ = w.Write([]byte(`{"ok":false,"issues":[{"path":"steps","code":"empty","message":"workflow requires at least one step"}],"warnings":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"issues":[],"warnings":[]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAgentRunAccountsQuotaAggregationPolicyAndRedaction(t *testing.T) {
	const key1 = "ar_live_SECRET_KEY_ONE_999"
	const key2 = "ar_live_SECRET_KEY_TWO_888"
	srv := mockAgentRunServer(t, key1, key2, nil, nil, nil)

	a := newAPI(t, func(c *Config) {
		c.AgentRun = &AgentRunConfig{
			BaseURL: srv.URL + "/v2",
			ResolveSecret: func(name, host string) (string, bool, error) {
				switch name {
				case "AGENTRUN_API_KEY":
					return key1, true, nil
				case "AGENTRUN_API_KEY_2":
					return key2, true, nil
				case "AGENTRUN_API_KEY_3":
					return "", true, vault.ErrNotAllowed
				default:
					return "", false, nil
				}
			},
		}
	})
	tok := a.login()

	resp := a.req("GET", "/api/v1/agentrun/accounts", nil, tok)
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("accounts: %d %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), key1) || strings.Contains(string(raw), key2) {
		t.Fatalf("API key leaked in accounts response: %s", raw)
	}
	var out struct {
		Accounts []AgentRunAccountView `json:"accounts"`
		Pool     AgentRunPoolSummary   `json:"pool"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Accounts) != 3 {
		t.Fatalf("expected 3 accounts (acct1, acct2, blocked acct3), got %d", len(out.Accounts))
	}
	if out.Accounts[2].Status != "policy_blocked" {
		t.Fatalf("acct3 must be policy_blocked: %+v", out.Accounts[2])
	}
	if out.Pool.ActiveAccounts != 2 || out.Pool.OnlineAccounts != 2 ||
		out.Pool.OpenAIUSD != 1000 || out.Pool.ParticleUSD != 200 ||
		out.Pool.GroundboxUSD != 200 || out.Pool.FirecrawlUSD != 200 ||
		out.Pool.CashUSD != 20 || out.Pool.TotalUSD != 1620 {
		t.Fatalf("unexpected quota pool totals: %+v", out.Pool)
	}
	// F-02: live usage.account.balance_usd and usage.total_usd extraction.
	if out.Accounts[0].BalanceUSD == nil || *out.Accounts[0].BalanceUSD != 8.76 {
		t.Fatalf("expected extracted account.balance_usd=8.76, got %+v", out.Accounts[0])
	}
	if out.Accounts[0].SpentUSD == nil || *out.Accounts[0].SpentUSD != 1.24 {
		t.Fatalf("expected extracted total_usd=1.24, got %+v", out.Accounts[0])
	}
}

func TestAgentRunLookupNormalizationFilteringAndComputers(t *testing.T) {
	const key1 = "ar_live_LOOKUP_KEY_1"
	const key2 = "ar_live_LOOKUP_KEY_2"
	srv := mockAgentRunServer(t, key1, key2, nil, nil, nil)

	a := newAPI(t, func(c *Config) {
		c.AgentRun = &AgentRunConfig{
			BaseURL: srv.URL + "/v2",
			ResolveSecret: func(name, host string) (string, bool, error) {
				if name == "AGENTRUN_API_KEY" {
					return key1, false, nil
				}
				if name == "AGENTRUN_API_KEY_2" {
					return key2, false, nil
				}
				return "", false, nil
			},
		}
	})
	tok := a.login()

	// Unfiltered lookup across both accounts.
	var all struct {
		Pool      AgentRunPoolSummary `json:"pool"`
		Agents    []map[string]any    `json:"agents"`
		Runs      []map[string]any    `json:"runs"`
		Workflows []map[string]any    `json:"workflows"`
		Sandboxes []map[string]any    `json:"sandboxes"`
	}
	decode(t, a.req("GET", "/api/v1/agentrun/lookup", nil, tok), &all)
	if len(all.Agents) != 3 || len(all.Runs) != 3 || len(all.Workflows) != 2 || len(all.Sandboxes) != 1 {
		t.Fatalf("lookup all counts: agents=%d runs=%d workflows=%d sandboxes=%d", len(all.Agents), len(all.Runs), len(all.Workflows), len(all.Sandboxes))
	}

	// F-01: verify agent_id/definition.name/harness normalized onto top-level id/name/harness and workflow definition extracted.
	var foundNarrator, foundBioWF bool
	for _, ag := range all.Agents {
		if ag["id"] == "w90cd-cammut-ru-narrator" && ag["name"] == "Code Agent" && ag["harness"] == "pi" {
			foundNarrator = true
		}
	}
	if !foundNarrator {
		t.Fatalf("expected normalized live agent id/name/harness, got %+v", all.Agents)
	}
	for _, wf := range all.Workflows {
		if wf["id"] == "w90cd-bio-wf" && wf["name"] == "Bio Pipeline" {
			if def, ok := wf["definition"].(map[string]any); ok && def["start"] == "fetch" {
				foundBioWF = true
			}
		}
	}
	if !foundBioWF {
		t.Fatalf("expected workflow extracted from definition.workflow, got %+v", all.Workflows)
	}

	// F-09b: verify duration_ms computed from ended_at - created_at and run_id/id normalized.
	var foundRun101 bool
	for _, rn := range all.Runs {
		if rn["run_id"] == "run-101" && rn["id"] == "run-101" {
			if d, ok := rn["duration_ms"].(float64); ok && d == 4200 && rn["cost_usd"] == 0.12 {
				foundRun101 = true
			}
		}
	}
	if !foundRun101 {
		t.Fatalf("expected normalized run-101 with computed duration_ms=4200, got %+v", all.Runs)
	}

	// F-09a: filter by account=acct2 must compute pool summary for active queried account only (1/1, not 1/2).
	var filtered struct {
		Pool      AgentRunPoolSummary `json:"pool"`
		Agents    []map[string]any    `json:"agents"`
		Runs      []map[string]any    `json:"runs"`
		Sandboxes []map[string]any    `json:"sandboxes"`
	}
	decode(t, a.req("GET", "/api/v1/agentrun/lookup?account=acct2&status=failed&kind=runs", nil, tok), &filtered)
	if len(filtered.Runs) != 1 || filtered.Runs[0]["run_id"] != "run-201" || len(filtered.Agents) != 0 || len(filtered.Sandboxes) != 0 {
		t.Fatalf("filtered lookup: %+v", filtered)
	}
	if filtered.Pool.ActiveAccounts != 1 || filtered.Pool.OnlineAccounts != 1 || filtered.Pool.OpenAIUSD != 500 {
		t.Fatalf("filtered pool must exclude skipped accounts: %+v", filtered.Pool)
	}

	// Invalid kind rejected.
	if resp := a.req("GET", "/api/v1/agentrun/lookup?kind=bogus", nil, tok); resp.StatusCode != 400 {
		t.Fatalf("invalid kind: got %d want 400", resp.StatusCode)
	}

	// F-04: Computers endpoint unwraps kinds[].providers[] and never hardcodes ready.
	var comp struct {
		Running   []map[string]any `json:"running"`
		Catalog   []map[string]any `json:"catalog"`
		Providers []map[string]any `json:"providers"`
	}
	decode(t, a.req("GET", "/api/v1/agentrun/computers", nil, tok), &comp)
	if len(comp.Running) != 1 || len(comp.Catalog) != 6 || len(comp.Providers) != 4 {
		t.Fatalf("computers counts: running=%d catalog=%d providers=%d", len(comp.Running), len(comp.Catalog), len(comp.Providers))
	}
	pByID := map[string]map[string]any{}
	for _, p := range comp.Providers {
		pByID[p["id"].(string)] = p
	}
	if pByID["groundbox"]["status"] != "ready" || pByID["browserbase"]["status"] != "ready" {
		t.Fatalf("groundbox & browserbase must be ready: %+v", pByID)
	}
	if pByID["daytona"]["status"] != "unavailable" || pByID["daytona"]["reason"] != "quota exhausted" {
		t.Fatalf("daytona must report unavailable + reason: %+v", pByID["daytona"])
	}
	if pByID["render"]["status"] != "unknown" {
		t.Fatalf("absent provider render must be unknown, never hardcoded ready: %+v", pByID["render"])
	}

	// F-04: when /v2/computers fails with HTTP 500, providers must report "error", never "ready".
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"error":"upstream down"}`))
	}))
	defer errSrv.Close()
	errAPI := newAPI(t, func(c *Config) {
		c.AgentRun = &AgentRunConfig{
			BaseURL: errSrv.URL + "/v2",
			ResolveSecret: func(name, host string) (string, bool, error) {
				if name == "AGENTRUN_API_KEY" {
					return key1, false, nil
				}
				return "", false, nil
			},
		}
	})
	etok := errAPI.login()
	var errComp struct {
		Providers []map[string]any `json:"providers"`
	}
	decode(t, errAPI.req("GET", "/api/v1/agentrun/computers", nil, etok), &errComp)
	for _, p := range errComp.Providers {
		if p["status"] != "error" {
			t.Fatalf("provider %s must be error when /computers fails, got %v", p["id"], p["status"])
		}
	}
}

func TestAgentRunLifecycleWorkflowValidatePathTraversalAndSSRF(t *testing.T) {
	const key1 = "ar_live_LIFE_KEY_1"
	var mu sync.Mutex
	var seenStart, seenValidate map[string]any
	srv := mockAgentRunServer(t, key1, "unused", &seenStart, &seenValidate, &mu)

	a := newAPI(t, func(c *Config) {
		c.AgentRun = &AgentRunConfig{
			BaseURL: srv.URL + "/v2",
			ResolveSecret: func(name, host string) (string, bool, error) {
				if name == "AGENTRUN_API_KEY" {
					return key1, false, nil
				}
				return "", false, nil
			},
		}
	})
	tok := a.login()

	// F-05: reject max_cost_usd <= 0 locally.
	for _, badCost := range []float64{0, -1.5} {
		if r := a.req("POST", "/api/v1/agentrun/runs", map[string]any{
			"account": "acct1", "agent_id": "w90cd-cammut-ru-narrator", "prompt": "go", "max_cost_usd": badCost,
		}, tok); r.StatusCode != 400 {
			t.Fatalf("max_cost_usd=%v must be 400, got %d", badCost, r.StatusCode)
		}
	}

	// F-05: upstream 422 error message is surfaced cleanly and redacted in top-level "error".
	resp := a.req("POST", "/api/v1/agentrun/runs", map[string]any{
		"account": "acct1", "agent_id": "w90cd-cammut-ru-narrator", "prompt": "go", "max_cost_usd": 0.5,
	}, tok)
	raw422, _ := io.ReadAll(resp.Body)
	var err422 map[string]any
	_ = json.Unmarshal(raw422, &err422)
	errMsg, _ := err422["error"].(string)
	if resp.StatusCode != 422 || strings.Contains(string(raw422), key1) || !strings.Contains(errMsg, "max_cost_usd must be >= 1.00") || !strings.Contains(errMsg, "[REDACTED]") {
		t.Fatalf("expected surfaced & redacted 422 message, got %d %s", resp.StatusCode, raw422)
	}

	// Valid start run.
	resp = a.req("POST", "/api/v1/agentrun/runs", map[string]any{
		"account":      "acct1",
		"agent_id":     "w90cd-cammut-ru-narrator",
		"prompt":       "Run unit tests",
		"max_cost_usd": 1.5,
	}, tok)
	if resp.StatusCode != 201 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("start run: %d %s", resp.StatusCode, b)
	}
	mu.Lock()
	if seenStart["max_cost_usd"] != 1.5 {
		t.Fatalf("upstream start payload: %+v", seenStart)
	}
	mu.Unlock()

	// Detail + redaction
	resp = a.req("GET", "/api/v1/agentrun/runs/run-101?account=acct1", nil, tok)
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || strings.Contains(string(raw), key1) || !strings.Contains(string(raw), "reports/out.txt") {
		t.Fatalf("detail: %d %s", resp.StatusCode, raw)
	}

	// Clean nested file read + F-09c run_id containing "files" + redaction
	for _, p := range []string{
		"/api/v1/agentrun/runs/run-101/files/reports/out.txt?account=acct1",
		"/api/v1/agentrun/runs/run-files-1/files/reports/out.txt?account=acct1",
	} {
		resp = a.req("GET", p, nil, tok)
		raw, _ = io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || strings.Contains(string(raw), key1) || !strings.Contains(string(raw), "report ok [REDACTED]") {
			t.Fatalf("file read %s: %d %s", p, resp.StatusCode, raw)
		}
	}

	// Path traversal rejections
	for _, bad := range []string{
		"/api/v1/agentrun/runs/run-101/files/..%2F..%2Fetc%2Fpasswd",
		"/api/v1/agentrun/runs/run-101/files/a/%2e%2e/secret",
		"/api/v1/agentrun/runs/foo..bar",
		"/api/v1/agentrun/runs/..%2Fadmin",
	} {
		if r := a.req("GET", bad, nil, tok); r.StatusCode != 400 {
			t.Fatalf("traversal %s: got %d want 400", bad, r.StatusCode)
		}
	}
	if r := a.req("POST", "/api/v1/agentrun/runs", map[string]any{"agent_id": "../evil", "prompt": "hi"}, tok); r.StatusCode != 400 {
		t.Fatalf("traversal agent_id: got %d want 400", r.StatusCode)
	}

	// Cancel run (JSON body and empty body with query param)
	if r := a.req("POST", "/api/v1/agentrun/runs/run-101/cancel", map[string]any{"account": "acct1"}, tok); r.StatusCode != 200 {
		t.Fatalf("cancel with json: %d", r.StatusCode)
	}
	if r := a.req("POST", "/api/v1/agentrun/runs/run-101/cancel?account=acct1", nil, tok); r.StatusCode != 200 {
		t.Fatalf("cancel empty body: %d", r.StatusCode)
	}

	// Control message
	if r := a.req("POST", "/api/v1/agentrun/runs/run-101/control", map[string]any{"account": "acct1", "action": "message", "content": "continue"}, tok); r.StatusCode != 200 {
		t.Fatalf("control message: %d", r.StatusCode)
	}

	// F-03: Workflow validate wraps bare object in {"workflow": ...} and parses {"ok": true/false}.
	var wfRes map[string]any
	resp = a.req("POST", "/api/v1/agentrun/workflows/validate", map[string]any{
		"account":    "acct1",
		"definition": map[string]any{"start": "fetch", "steps": map[string]any{"fetch": map[string]any{"kind": "agent"}}},
	}, tok)
	if resp.StatusCode != 200 {
		t.Fatalf("workflow validate: %d", resp.StatusCode)
	}
	decode(t, resp, &wfRes)
	if wfRes["valid"] != true {
		t.Fatalf("expected valid=true: %+v", wfRes)
	}
	mu.Lock()
	if _, hasWF := seenValidate["workflow"]; !hasWF {
		t.Fatalf("expected wrapped workflow payload sent upstream, got %+v", seenValidate)
	}
	mu.Unlock()

	// F-03: HTTP 200 with {"ok": false, "issues": [...]} must return valid=false!
	var wfBad map[string]any
	resp = a.req("POST", "/api/v1/agentrun/workflows/validate", map[string]any{
		"account":    "acct1",
		"definition": map[string]any{"workflow": map[string]any{"invalid_demo": true}, "extra_should_strip": 1},
	}, tok)
	if resp.StatusCode != 200 {
		t.Fatalf("workflow validate invalid_demo: %d", resp.StatusCode)
	}
	decode(t, resp, &wfBad)
	if wfBad["valid"] != false {
		t.Fatalf("HTTP 200 ok=false must map to valid=false, got %+v", wfBad)
	}

	if r := a.req("POST", "/api/v1/agentrun/workflows/validate", map[string]any{"definition": "{}"}, tok); r.StatusCode != 400 {
		t.Fatalf("empty workflow definition must be 400: got %d", r.StatusCode)
	}

	// Redirect refusal (netguard must refuse 302 redirects).
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example/steal", http.StatusFound)
	}))
	defer redir.Close()
	arRedir := newAPI(t, func(c *Config) {
		c.AgentRun = &AgentRunConfig{
			BaseURL: redir.URL,
			ResolveSecret: func(name, host string) (string, bool, error) {
				if name == "AGENTRUN_API_KEY" {
					return key1, false, nil
				}
				return "", false, nil
			},
		}
	})
	rtok := arRedir.login()
	if r := arRedir.req("POST", "/api/v1/agentrun/runs", map[string]any{"agent_id": "ag1", "prompt": "go"}, rtok); r.StatusCode != 502 {
		t.Fatalf("redirect must be refused with 502, got %d", r.StatusCode)
	}

	// Cloud metadata SSRF refusal.
	arMeta := newAPI(t, func(c *Config) {
		c.AgentRun = &AgentRunConfig{
			BaseURL:      "http://169.254.169.254/v2",
			AllowPrivate: true,
			ResolveSecret: func(name, host string) (string, bool, error) {
				if name == "AGENTRUN_API_KEY" {
					return key1, false, nil
				}
				return "", false, nil
			},
		}
	})
	mtok := arMeta.login()
	if r := arMeta.req("POST", "/api/v1/agentrun/runs", map[string]any{"agent_id": "ag1", "prompt": "go"}, mtok); r.StatusCode != 502 {
		t.Fatalf("metadata SSRF must fail with 502, got %d", r.StatusCode)
	}
}
