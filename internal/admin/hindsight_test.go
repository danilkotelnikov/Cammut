package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"cammut/internal/testutil/fakemcp"
)

func TestHindsightAuthAndCSRF(t *testing.T) {
	a := newAPI(t, nil)
	tok := a.login()

	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/memory/hindsight/status", nil},
		{"POST", "/api/v1/memory/hindsight/recall", map[string]any{"query": "hi"}},
		{"POST", "/api/v1/memory/hindsight/retain", map[string]any{"content": "fact"}},
	} {
		if resp := a.req(c.method, c.path, c.body, ""); resp.StatusCode != 401 {
			t.Fatalf("%s %s without session: got %d want 401", c.method, c.path, resp.StatusCode)
		}
	}

	// MCP bearer token must not access console Hindsight endpoints.
	plain, _, err := a.st.CreateToken("agent-hs", []string{"*"})
	if err != nil {
		t.Fatal(err)
	}
	if resp := a.req("GET", "/api/v1/memory/hindsight/status", nil, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+plain)
	}); resp.StatusCode != 401 {
		t.Fatalf("bearer token on hindsight status: got %d want 401", resp.StatusCode)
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
		{"/api/v1/memory/hindsight/recall", map[string]any{"query": "hi"}},
		{"/api/v1/memory/hindsight/retain", map[string]any{"content": "hello"}},
	} {
		for name, br := range breakers {
			resp := a.req("POST", rt.path, rt.body, tok, br)
			if resp.StatusCode != 403 && resp.StatusCode != 415 {
				t.Fatalf("POST %s with %s: got %d want 403/415", rt.path, name, resp.StatusCode)
			}
		}
	}
}

func TestHindsightUnconfiguredAndOfflineDegradeGracefully(t *testing.T) {
	a := newAPI(t, func(c *Config) {
		c.Hindsight = &HindsightConfig{UpstreamName: "hindsight", BaseURL: ""}
	})
	tok := a.login()

	var st HindsightStatus
	resp := a.req("GET", "/api/v1/memory/hindsight/status", nil, tok)
	if resp.StatusCode != 200 {
		t.Fatalf("status: %d", resp.StatusCode)
	}
	decode(t, resp, &st)
	if st.Configured || st.Connected {
		t.Fatalf("expected unconfigured status, got %+v", st)
	}
	if resp := a.req("POST", "/api/v1/memory/hindsight/recall", map[string]any{"query": "x"}, tok); resp.StatusCode != 503 {
		t.Fatalf("recall when unconfigured: got %d want 503", resp.StatusCode)
	}
	if resp := a.req("POST", "/api/v1/memory/hindsight/retain", map[string]any{"content": "x"}, tok); resp.StatusCode != 503 {
		t.Fatalf("retain when unconfigured: got %d want 503", resp.StatusCode)
	}

	// Offline/failing HTTP Hindsight degrades gracefully to HTTP 200 connected=false and never leaks key.
	const secretKey = "hs-TOP-SECRET-KEY-42"
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
		_, _ = w.Write([]byte("failed auth for " + secretKey))
	}))
	defer badSrv.Close()

	b := newAPI(t, func(c *Config) {
		c.Hindsight = &HindsightConfig{
			UpstreamName: "missing-up",
			BaseURL:      badSrv.URL,
			DefaultBank:  "team-shared",
			ResolveKey:   func(string) (string, error) { return secretKey, nil },
		}
	})
	btok := b.login()
	resp = b.req("GET", "/api/v1/memory/hindsight/status", nil, btok)
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("offline status: %d %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), secretKey) {
		t.Fatalf("secret leaked in offline status: %s", raw)
	}
	var st2 HindsightStatus
	if err := json.Unmarshal(raw, &st2); err != nil {
		t.Fatal(err)
	}
	if !st2.Configured || st2.Connected {
		t.Fatalf("expected configured=true connected=false, got %+v", st2)
	}
}

func TestHindsightMCPStatusRecallBrowseAndRetain(t *testing.T) {
	var mu sync.Mutex
	var lastRecallArgs, lastRetainArgs map[string]any

	hs := fakemcp.New(t, "",
		fakemcp.Tool{
			Name: "get_bank",
			Run: func(map[string]any) string {
				return `{"bank_id":"team-shared","name":"team-shared"}`
			},
		},
		fakemcp.Tool{
			Name: "list_memories",
			Run: func(args map[string]any) string {
				return `{"items":[{"id":"m1","text":"Verified C2 console design","fact_type":"observation","date":"2026-11-29T00:00:00+00:00","tags":["project:default","lesson:ui"]}],"total":42}`
			},
		},
		fakemcp.Tool{
			Name: "list_tags",
			Run: func(map[string]any) string {
				return `{"items":[{"tag":"project:default","count":35},{"tag":"lesson:ui","count":7}],"total":2}`
			},
		},
		fakemcp.Tool{
			Name: "recall",
			Run: func(args map[string]any) string {
				mu.Lock()
				lastRecallArgs = args
				mu.Unlock()
				return `{"results":[{"id":"r1","text":"Decision: keep kit.tsx native","type":"decision","date":"2026-12-01","score":0.95,"tags":["project:default"]}]}`
			},
		},
		fakemcp.Tool{
			Name: "retain",
			Run: func(args map[string]any) string {
				mu.Lock()
				lastRetainArgs = args
				mu.Unlock()
				return `{"ok":true,"operation_id":"op-77"}`
			},
		},
	)

	a := newAPI(t, func(c *Config) {
		c.Hindsight = &HindsightConfig{UpstreamName: "hindsight", BaseURL: ""}
	})
	tok := a.login()

	// Register the mock Hindsight MCP upstream.
	if resp := a.req("POST", "/api/v1/upstreams", map[string]any{"name": "hindsight", "url": hs.URL}, tok); resp.StatusCode != 201 {
		t.Fatalf("add hindsight upstream: %d", resp.StatusCode)
	}

	// Status
	var st HindsightStatus
	resp := a.req("GET", "/api/v1/memory/hindsight/status", nil, tok)
	if resp.StatusCode != 200 {
		t.Fatalf("status: %d", resp.StatusCode)
	}
	decode(t, resp, &st)
	if !st.Configured || !st.Connected || st.Source != "mcp" || st.BankID != "team-shared" || st.NoteCount == nil || *st.NoteCount != 42 || len(st.Tags) != 2 {
		t.Fatalf("unexpected MCP status: %+v", st)
	}

	// Empty-query browse via list_memories
	var browse HindsightRecallResp
	resp = a.req("POST", "/api/v1/memory/hindsight/recall", map[string]any{"query": "", "budget": "low"}, tok)
	if resp.StatusCode != 200 {
		t.Fatalf("browse recall: %d", resp.StatusCode)
	}
	decode(t, resp, &browse)
	if browse.Mode != "browse" || browse.Total != 42 || len(browse.Items) != 1 || browse.Items[0].ID != "m1" || browse.Items[0].Type != "observation" {
		t.Fatalf("unexpected browse response: %+v", browse)
	}

	// Semantic recall with budget and tags
	var rec HindsightRecallResp
	resp = a.req("POST", "/api/v1/memory/hindsight/recall", map[string]any{
		"query":  "kit.tsx native",
		"budget": "high",
		"tags":   []string{"project:default"},
	}, tok)
	if resp.StatusCode != 200 {
		t.Fatalf("semantic recall: %d", resp.StatusCode)
	}
	decode(t, resp, &rec)
	if rec.Mode != "recall" || len(rec.Items) != 1 || rec.Items[0].Score == nil || *rec.Items[0].Score != 0.95 {
		t.Fatalf("unexpected recall response: %+v", rec)
	}
	mu.Lock()
	if lastRecallArgs["query"] != "kit.tsx native" || lastRecallArgs["budget"] != "high" {
		t.Fatalf("unexpected MCP recall args: %+v", lastRecallArgs)
	}
	mu.Unlock()

	// Retain note
	var ret map[string]any
	resp = a.req("POST", "/api/v1/memory/hindsight/retain", map[string]any{
		"content": "Verified enterprise memory workspace works.",
		"context": "console-test",
		"tags":    []string{"project:default", "topic:cammut"},
	}, tok)
	if resp.StatusCode != 201 {
		t.Fatalf("retain: %d", resp.StatusCode)
	}
	decode(t, resp, &ret)
	if ret["ok"] != true || ret["operation_id"] != "op-77" {
		t.Fatalf("unexpected retain response: %+v", ret)
	}
	mu.Lock()
	if lastRetainArgs["content"] != "Verified enterprise memory workspace works." || lastRetainArgs["context"] != "console-test" {
		t.Fatalf("unexpected MCP retain args: %+v", lastRetainArgs)
	}
	mu.Unlock()

	// Audit log recorded retain without leaking note body.
	var audit []map[string]any
	decode(t, a.req("GET", "/api/v1/audit?limit=20", nil, tok), &audit)
	foundAudit := false
	for _, row := range audit {
		if row["tool"] == "hindsight.retain" {
			foundAudit = true
			if strings.Contains(row["note"].(string), "enterprise memory workspace") {
				t.Fatalf("audit note must not contain memory content: %v", row)
			}
		}
	}
	if !foundAudit {
		t.Fatalf("expected hindsight.retain audit row, got %+v", audit)
	}
}

func TestHindsightHTTPFallbackValidationRedactionAndSSRF(t *testing.T) {
	const apiKey = "hs-SUPER-SECRET-TOKEN-888"
	hsHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+apiKey {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/default/banks/team-shared/config":
			_, _ = w.Write([]byte(`{"bank_id":"team-shared"}`))
		case r.Method == "GET" && r.URL.Path == "/v1/default/banks":
			_, _ = w.Write([]byte(`{"banks":[{"bank_id":"team-shared"},{"bank_id":"research"}]}`))
		case r.Method == "GET" && r.URL.Path == "/v1/default/banks/team-shared/memories":
			_, _ = w.Write([]byte(`{"items":[],"total":19}`))
		case r.Method == "POST" && r.URL.Path == "/v1/default/banks/research/memories/recall":
			// Echo secret on purpose to verify redaction.
			_, _ = w.Write([]byte(`{"results":[{"id":"h1","text":"Found note leaking ` + apiKey + `","type":"fact","date":"2026-12-03","score":0.88,"tags":["topic:lab"]}]}`))
		case r.Method == "POST" && r.URL.Path == "/v1/default/banks/research/memories":
			_, _ = w.Write([]byte(`{"ok":true,"id":"op-http-1"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer hsHTTP.Close()

	a := newAPI(t, func(c *Config) {
		c.Hindsight = &HindsightConfig{
			UpstreamName: "absent",
			BaseURL:      hsHTTP.URL,
			DefaultBank:  "team-shared",
			ResolveKey:   func(string) (string, error) { return apiKey, nil },
		}
	})
	tok := a.login()

	var st HindsightStatus
	decode(t, a.req("GET", "/api/v1/memory/hindsight/status", nil, tok), &st)
	if !st.Connected || st.Source != "http" || st.NoteCount == nil || *st.NoteCount != 19 || len(st.Banks) != 2 {
		t.Fatalf("http status: %+v", st)
	}

	// Recall on alternate bank redacts leaked API key.
	resp := a.req("POST", "/api/v1/memory/hindsight/recall", map[string]any{"query": "lab", "budget": "mid", "bank_id": "research"}, tok)
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("http recall: %d %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), apiKey) || !strings.Contains(string(raw), "[REDACTED]") {
		t.Fatalf("api key must be redacted: %s", raw)
	}

	// Retain on HTTP bank.
	if r := a.req("POST", "/api/v1/memory/hindsight/retain", map[string]any{"content": "lab fact", "bank_id": "research"}, tok); r.StatusCode != 201 {
		t.Fatalf("http retain: %d", r.StatusCode)
	}

	// Validation checks (path traversal bank_id, bad budget, empty content, unknown fields).
	for _, bad := range []struct {
		path string
		body map[string]any
	}{
		{"/api/v1/memory/hindsight/recall", map[string]any{"query": "x", "bank_id": "../other"}},
		{"/api/v1/memory/hindsight/recall", map[string]any{"query": "x", "budget": "ultra"}},
		{"/api/v1/memory/hindsight/recall", map[string]any{"query": "x", "extra": 1}},
		{"/api/v1/memory/hindsight/retain", map[string]any{"content": "   "}},
		{"/api/v1/memory/hindsight/retain", map[string]any{"content": "ok", "bank_id": "a/b"}},
	} {
		if r := a.req("POST", bad.path, bad.body, tok); r.StatusCode != 400 {
			t.Fatalf("%s %v: got %d want 400", bad.path, bad.body, r.StatusCode)
		}
	}

	// SSRF protection: cloud metadata IP must be refused by netguard even if configured.
	ssrf := newAPI(t, func(c *Config) {
		c.Hindsight = &HindsightConfig{
			UpstreamName: "absent",
			BaseURL:      "http://169.254.169.254",
			AllowPrivate: true,
		}
	})
	stok := ssrf.login()
	if r := ssrf.req("POST", "/api/v1/memory/hindsight/recall", map[string]any{"query": "meta"}, stok); r.StatusCode != 502 {
		t.Fatalf("metadata SSRF must fail: got %d want 502", r.StatusCode)
	}
}

func TestHindsightDualModeKeepsMCPForDiscoveredBankAndRedactsMCPSecret(t *testing.T) {
	const mcpBearer = "hs-MCP-BEARER-SECRET-777"
	var mcpCalls, httpCalls int
	var mu sync.Mutex

	hsMCP := fakemcp.New(t, mcpBearer,
		fakemcp.Tool{
			Name: "get_bank",
			Run:  func(map[string]any) string { return `{"bank_id":"team-shared","name":"team-shared"}` },
		},
		fakemcp.Tool{
			Name: "recall",
			Run: func(map[string]any) string {
				mu.Lock()
				mcpCalls++
				mu.Unlock()
				// Echo MCP bearer to verify F-09d redaction.
				return `{"results":[{"id":"m1","text":"MCP note leaking ` + mcpBearer + `","type":"observation","date":"2026-12-03","score":0.91,"tags":["project:default"]}]}`
			},
		},
		fakemcp.Tool{
			Name: "retain",
			Run: func(map[string]any) string {
				mu.Lock()
				mcpCalls++
				mu.Unlock()
				return `{"ok":true,"operation_id":"op-mcp-1"}`
			},
		},
	)

	hsHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		httpCalls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/default/banks":
			_, _ = w.Write([]byte(`{"banks":[{"bank_id":"team-shared"},{"bank_id":"research"}]}`))
		case r.Method == "POST" && r.URL.Path == "/v1/default/banks/research/memories/recall":
			_, _ = w.Write([]byte(`{"results":[{"id":"h1","text":"Research bank hit","type":"fact","date":"2026-12-03","score":0.85,"tags":[]}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer hsHTTP.Close()

	// Both MCP upstream AND HINDSIGHT_URL configured, while DefaultBank / HINDSIGHT_BANK is unset (F-06).
	a := newAPI(t, func(c *Config) {
		c.Hindsight = &HindsightConfig{
			UpstreamName: "hindsight",
			BaseURL:      hsHTTP.URL,
			DefaultBank:  "",
		}
	})
	tok := a.login()

	if r := a.req("PUT", "/api/v1/secrets/HS_MCP_KEY", sv(mcpBearer), tok); r.StatusCode != 204 {
		t.Fatalf("put secret: %d", r.StatusCode)
	}
	if r := a.req("POST", "/api/v1/upstreams", map[string]any{"name": "hindsight", "url": hsMCP.URL, "bearer_secret": "HS_MCP_KEY"}, tok); r.StatusCode != 201 {
		t.Fatalf("add hindsight upstream: %d", r.StatusCode)
	}

	// Status discovers team-shared from MCP and also lists research from HTTP.
	var st HindsightStatus
	decode(t, a.req("GET", "/api/v1/memory/hindsight/status", nil, tok), &st)
	if !st.Connected || st.Source != "mcp" || st.BankID != "team-shared" || len(st.Banks) != 2 {
		t.Fatalf("dual-mode status: %+v", st)
	}

	// Recall with bank_id=team-shared MUST stay on MCP (not flip to HTTP) AND redact mcpBearer!
	resp := a.req("POST", "/api/v1/memory/hindsight/recall", map[string]any{"query": "cammut", "budget": "mid", "bank_id": "team-shared"}, tok)
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("dual-mode mcp recall: %d %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), mcpBearer) || !strings.Contains(string(raw), "[REDACTED]") {
		t.Fatalf("MCP upstream secret must be redacted: %s", raw)
	}
	var rec HindsightRecallResp
	_ = json.Unmarshal(raw, &rec)
	if rec.Source != "mcp" || rec.BankID != "team-shared" {
		t.Fatalf("expected MCP routing for discovered bank team-shared, got %+v", rec)
	}

	// Retain with bank_id=team-shared MUST stay on MCP too.
	var ret map[string]any
	resp = a.req("POST", "/api/v1/memory/hindsight/retain", map[string]any{"content": "saved via mcp", "bank_id": "team-shared"}, tok)
	decode(t, resp, &ret)
	if resp.StatusCode != 201 || ret["source"] != "mcp" {
		t.Fatalf("expected MCP retain for team-shared: %d %+v", resp.StatusCode, ret)
	}

	// Recall on an explicitly different bank (research) routes to HTTP fallback.
	var recHTTP HindsightRecallResp
	resp = a.req("POST", "/api/v1/memory/hindsight/recall", map[string]any{"query": "lab", "budget": "low", "bank_id": "research"}, tok)
	decode(t, resp, &recHTTP)
	if resp.StatusCode != 200 || recHTTP.Source != "http" || recHTTP.BankID != "research" || len(recHTTP.Items) != 1 {
		t.Fatalf("expected HTTP routing for alternate bank research, got %d %+v", resp.StatusCode, recHTTP)
	}

	mu.Lock()
	if mcpCalls < 2 || httpCalls < 2 {
		t.Fatalf("expected both MCP (%d) and HTTP (%d) calls", mcpCalls, httpCalls)
	}
	mu.Unlock()
}
