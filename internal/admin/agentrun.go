package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"cammut/internal/netguard"
	"cammut/internal/store"
	"cammut/internal/vault"
)

const defaultAgentRunBaseURL = "https://api.agentrun.ai/v2"

// AgentRunConfig configures the enterprise AgentRun Cloud console routes.
type AgentRunConfig struct {
	BaseURL       string
	AllowPrivate  bool
	ResolveSecret func(name, host string) (val string, fromVault bool, err error)
}

type agentRunSlot struct {
	Name       string
	SecretName string
}

var agentRunSlots = []agentRunSlot{
	{Name: "acct1", SecretName: "AGENTRUN_API_KEY"},
	{Name: "acct2", SecretName: "AGENTRUN_API_KEY_2"},
	{Name: "acct3", SecretName: "AGENTRUN_API_KEY_3"},
	{Name: "acct4", SecretName: "AGENTRUN_API_KEY_4"},
	{Name: "acct5", SecretName: "AGENTRUN_API_KEY_5"},
}

type PartnerQuotas struct {
	OpenAIUSD    int `json:"openai_usd"`
	ParticleUSD  int `json:"particle_usd"`
	GroundboxUSD int `json:"groundbox_usd"`
	FirecrawlUSD int `json:"firecrawl_usd"`
	CashUSD      int `json:"cash_usd"`
}

type AgentRunPoolSummary struct {
	OpenAIUSD      int `json:"openai_usd"`
	ParticleUSD    int `json:"particle_usd"`
	GroundboxUSD   int `json:"groundbox_usd"`
	FirecrawlUSD   int `json:"firecrawl_usd"`
	CashUSD        int `json:"cash_usd"`
	TotalUSD       int `json:"total_usd"`
	ActiveAccounts int `json:"active_accounts"`
	OnlineAccounts int `json:"online_accounts"`
	MaxAccounts    int `json:"max_accounts"`
}

type AgentRunAccountView struct {
	Name          string        `json:"name"`
	BaseURL       string        `json:"base_url"`
	SecretName    string        `json:"secret_name"`
	SecretSet     bool          `json:"secret_set"`
	Enabled       bool          `json:"enabled"`
	Status        string        `json:"status"`
	PartnerQuotas PartnerQuotas `json:"partner_quotas"`
	BalanceUSD    *float64      `json:"balance_usd"`
	SpentUSD      *float64      `json:"spent_usd"`
	Usage         any           `json:"usage,omitempty"`
	Error         string        `json:"error,omitempty"`
}

type resolvedAgentRunAccount struct {
	Slot          agentRunSlot
	BaseURL       string
	Token         string
	SecretSet     bool
	PolicyBlocked bool
	Error         string
}

var validRunIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$`)

func (h *handler) registerAgentRun(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/agentrun/accounts", h.authed(h.agentRunAccounts))
	mux.HandleFunc("GET /api/v1/agentrun/lookup", h.authed(h.agentRunLookup))
	mux.HandleFunc("GET /api/v1/agentrun/computers", h.authed(h.agentRunComputers))
	mux.HandleFunc("POST /api/v1/agentrun/runs", h.guard(h.authed(h.agentRunStart)))
	mux.HandleFunc("GET /api/v1/agentrun/runs/{id}", h.authed(h.agentRunDetail))
	mux.HandleFunc("GET /api/v1/agentrun/runs/{id}/files/{path...}", h.authed(h.agentRunFile))
	mux.HandleFunc("POST /api/v1/agentrun/runs/{id}/cancel", h.guard(h.authed(h.agentRunCancel)))
	mux.HandleFunc("POST /api/v1/agentrun/runs/{id}/control", h.guard(h.authed(h.agentRunControl)))
	mux.HandleFunc("POST /api/v1/agentrun/workflows/validate", h.guard(h.authed(h.agentRunWorkflowValidate)))
}

func (h *handler) arConfig() AgentRunConfig {
	var cfg AgentRunConfig
	if h.c.AgentRun != nil {
		cfg = *h.c.AgentRun
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = strings.TrimSpace(os.Getenv("AGENTRUN_BASE_URL"))
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultAgentRunBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return cfg
}

func validateResourceID(id, label string) error {
	if id == "" || id == "." || id == ".." || strings.Contains(id, "..") || strings.ContainsAny(id, "/\\\x00") || !validRunIDRe.MatchString(id) {
		return fmt.Errorf("invalid %s", label)
	}
	return nil
}

func validateRelPath(parts []string) (string, error) {
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		dec, err := url.PathUnescape(seg)
		if err != nil || dec == "." || dec == ".." || strings.Contains(dec, "..") || strings.ContainsAny(dec, "\\/\x00") {
			return "", errors.New("invalid file path segment")
		}
		clean = append(clean, url.PathEscape(dec))
	}
	if len(clean) == 0 {
		return "", errors.New("empty file path")
	}
	return strings.Join(clean, "/"), nil
}

func (h *handler) arResolveAccounts(cfg AgentRunConfig) ([]resolvedAgentRunAccount, *netguard.Guard, netguard.Origin, error) {
	g, orig, err := newGuardedHTTP(cfg.BaseURL, cfg.AllowPrivate, 15*time.Second)
	if err != nil {
		return nil, nil, netguard.Origin{}, err
	}
	out := make([]resolvedAgentRunAccount, 0, len(agentRunSlots))
	for _, slot := range agentRunSlots {
		var val string
		var fromVault bool
		var rerr error
		if cfg.ResolveSecret != nil {
			val, fromVault, rerr = cfg.ResolveSecret(slot.SecretName, orig.Host)
		} else if h.c.Svc != nil {
			val, fromVault, rerr = h.c.Svc.SecretFor(slot.SecretName, vault.PurposeMCPBearer, orig.Host)
		} else {
			val = os.Getenv(slot.SecretName)
		}
		val = strings.TrimSpace(val)
		acc := resolvedAgentRunAccount{
			Slot:      slot,
			BaseURL:   cfg.BaseURL,
			Token:     val,
			SecretSet: val != "" || fromVault,
		}
		if rerr != nil {
			acc.PolicyBlocked = true
			acc.Token = ""
			acc.Error = fmt.Sprintf("vault policy for %s does not allow host %s", slot.SecretName, orig.Host)
		}
		out = append(out, acc)
	}
	return out, g, orig, nil
}

func collectTokens(accts []resolvedAgentRunAccount) []string {
	toks := make([]string, 0, len(accts))
	for _, a := range accts {
		if a.Token != "" {
			toks = append(toks, a.Token)
		}
	}
	return toks
}

func arHTTP(ctx context.Context, g *netguard.Guard, baseURL, token, method, path string, body []byte, allTokens []string) ([]byte, int, string, error) {
	target := strings.TrimRight(baseURL, "/") + path
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	req, err := g.NewRequest(ctx, method, target, rdr)
	if err != nil {
		return nil, 400, "", errors.New(redactString(err.Error(), allTokens...))
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "cammut-console-agentrun/1.0")
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.Client().Do(req)
	if err != nil {
		return nil, 502, "", errors.New(redactString(err.Error(), allTokens...))
	}
	defer resp.Body.Close()
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	raw = redactSecrets(raw, allTokens...)
	if rerr != nil {
		return raw, resp.StatusCode, resp.Header.Get("Content-Type"), errors.New(redactString(rerr.Error(), allTokens...))
	}
	return raw, resp.StatusCode, resp.Header.Get("Content-Type"), nil
}

func quotasFor(active bool) PartnerQuotas {
	if !active {
		return PartnerQuotas{}
	}
	return PartnerQuotas{OpenAIUSD: 500, ParticleUSD: 100, GroundboxUSD: 100, FirecrawlUSD: 100, CashUSD: 10}
}

func buildPoolSummary(views []AgentRunAccountView) AgentRunPoolSummary {
	p := AgentRunPoolSummary{MaxAccounts: len(agentRunSlots)}
	for _, v := range views {
		if v.Enabled && v.SecretSet && v.Status != "policy_blocked" && v.Status != "skipped" {
			p.ActiveAccounts++
			p.OpenAIUSD += v.PartnerQuotas.OpenAIUSD
			p.ParticleUSD += v.PartnerQuotas.ParticleUSD
			p.GroundboxUSD += v.PartnerQuotas.GroundboxUSD
			p.FirecrawlUSD += v.PartnerQuotas.FirecrawlUSD
			p.CashUSD += v.PartnerQuotas.CashUSD
			if v.Status == "ok" {
				p.OnlineAccounts++
			}
		}
	}
	p.TotalUSD = p.OpenAIUSD + p.ParticleUSD + p.GroundboxUSD + p.FirecrawlUSD + p.CashUSD
	return p
}

func extractUsageMetrics(usage any) (*float64, *float64) {
	m, ok := usage.(map[string]any)
	if !ok {
		return nil, nil
	}
	var bal, spent *float64
	if acct, ok := m["account"].(map[string]any); ok {
		bal = pickFloat(acct, "balance_usd", "remaining_usd", "credits_remaining_usd")
		spent = pickFloat(acct, "month_to_date_usd", "spent_usd", "total_usd")
	}
	if bal == nil {
		bal = pickFloat(m, "balance_usd", "remaining_usd", "credits_remaining_usd", "cash_balance_usd")
	}
	if bal == nil {
		if b, ok := m["balance"].(map[string]any); ok {
			bal = pickFloat(b, "usd", "remaining_usd", "available_usd")
		}
	}
	if topTotal := pickFloat(m, "total_usd"); topTotal != nil {
		spent = topTotal
	}
	if spent == nil {
		spent = pickFloat(m, "total_cost_usd", "spent_usd", "cost_usd", "used_usd")
	}
	if spent == nil {
		if t, ok := m["totals"].(map[string]any); ok {
			spent = pickFloat(t, "cost_usd", "usd", "spent_usd")
		}
	}
	return bal, spent
}

func extractUpstreamError(parsed any, status int, tokens []string) string {
	var detail string
	if m, ok := parsed.(map[string]any); ok {
		switch e := m["error"].(type) {
		case map[string]any:
			detail = pickString(e, "message", "detail", "error", "code")
		case string:
			detail = strings.TrimSpace(e)
		}
		if detail == "" {
			detail = pickString(m, "message", "detail", "text")
		}
	}
	detail = strings.TrimSpace(redactString(detail, tokens...))
	if r := []rune(detail); len(r) > 300 {
		detail = string(r[:300]) + "..."
	}
	if detail != "" {
		return fmt.Sprintf("AgentRun HTTP %d: %s", status, detail)
	}
	return fmt.Sprintf("AgentRun returned HTTP %d", status)
}

func stringOrUnknown(m map[string]any, key string) string {
	if m == nil {
		return "unknown"
	}
	if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return "unknown"
}

func extractCostUSD(m map[string]any) any {
	if v, ok := m["cost_usd"]; ok && v != nil {
		return v
	}
	if c, ok := m["cost"].(map[string]any); ok {
		if u, ok := c["usd"]; ok && u != nil {
			return u
		}
	}
	return nil
}

func parseRFC3339(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func extractDurationMS(m map[string]any) any {
	if v, ok := m["duration_ms"]; ok && v != nil {
		return v
	}
	if v, ok := m["elapsed_ms"]; ok && v != nil {
		return v
	}
	startStr := pickString(m, "created_at", "started_at")
	endStr := pickString(m, "ended_at", "completed_at", "finished_at")
	if start, ok1 := parseRFC3339(startStr); ok1 {
		if end, ok2 := parseRFC3339(endStr); ok2 && !end.Before(start) {
			return end.Sub(start).Milliseconds()
		}
	}
	return nil
}

func extractItemsArray(raw []byte, keys ...string) []map[string]any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var arr []any
	if trimmed[0] == '[' {
		_ = json.Unmarshal(trimmed, &arr)
	} else {
		var obj map[string]any
		if json.Unmarshal(trimmed, &obj) == nil {
			for _, k := range keys {
				if a, ok := obj[k].([]any); ok {
					arr = a
					break
				}
			}
		}
	}
	out := make([]map[string]any, 0, len(arr))
	for _, it := range arr {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func visibleAccounts(accts []resolvedAgentRunAccount) []resolvedAgentRunAccount {
	out := make([]resolvedAgentRunAccount, 0, len(accts))
	for i, a := range accts {
		if i < 2 || a.SecretSet || a.PolicyBlocked {
			out = append(out, a)
		}
	}
	return out
}

func (h *handler) probeAccountViews(ctx context.Context, g *netguard.Guard, accts []resolvedAgentRunAccount, acctFilter string, allTokens []string) []AgentRunAccountView {
	shown := visibleAccounts(accts)
	views := make([]AgentRunAccountView, len(shown))
	var wg sync.WaitGroup
	for i, a := range shown {
		active := a.Token != "" && !a.PolicyBlocked
		v := AgentRunAccountView{
			Name:          a.Slot.Name,
			BaseURL:       a.BaseURL,
			SecretName:    a.Slot.SecretName,
			SecretSet:     a.SecretSet,
			Enabled:       active,
			Status:        "disabled",
			PartnerQuotas: quotasFor(active),
		}
		if a.PolicyBlocked {
			v.Status = "policy_blocked"
			v.Error = a.Error
			views[i] = v
			continue
		}
		if !active {
			views[i] = v
			continue
		}
		if acctFilter != "" && acctFilter != a.Slot.Name {
			v.Status = "skipped"
			views[i] = v
			continue
		}
		views[i] = v
		wg.Add(1)
		go func(idx int, acct resolvedAgentRunAccount) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			raw, code, _, err := arHTTP(pctx, g, acct.BaseURL, acct.Token, http.MethodGet, "/usage", nil, allTokens)
			if err == nil && code == 200 {
				var u any
				_ = json.Unmarshal(raw, &u)
				bal, spent := extractUsageMetrics(u)
				views[idx].Usage = u
				views[idx].BalanceUSD = bal
				views[idx].SpentUSD = spent
				views[idx].Status = "ok"
			} else {
				views[idx].Status = "error"
				if err != nil {
					views[idx].Error = err.Error()
				} else {
					var parsed any
					_ = json.Unmarshal(raw, &parsed)
					views[idx].Error = extractUpstreamError(parsed, code, allTokens)
				}
			}
		}(i, a)
	}
	wg.Wait()
	return views
}

func (h *handler) findAgentRunAccount(accts []resolvedAgentRunAccount, requested string) (*resolvedAgentRunAccount, int, string) {
	req := strings.ToLower(strings.TrimSpace(requested))
	if req != "" {
		for i := range accts {
			if accts[i].Slot.Name == req {
				if accts[i].PolicyBlocked {
					return nil, 403, accts[i].Error
				}
				if accts[i].Token == "" {
					return nil, 412, fmt.Sprintf("account %s secret (%s) is not configured", req, accts[i].Slot.SecretName)
				}
				return &accts[i], 200, ""
			}
		}
		return nil, 404, "unknown account"
	}
	for i := range accts {
		if accts[i].Token != "" && !accts[i].PolicyBlocked {
			return &accts[i], 200, ""
		}
	}
	for i := range accts {
		if accts[i].PolicyBlocked {
			return nil, 403, accts[i].Error
		}
	}
	return nil, 412, "no AgentRun account secret configured (set AGENTRUN_API_KEY)"
}

func (h *handler) writeRedactedJSON(w http.ResponseWriter, status int, v any, tokens []string) {
	b, err := json.Marshal(v)
	if err != nil {
		jsonErr(w, 500, "internal error")
		return
	}
	b = redactSecrets(b, tokens...)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func (h *handler) agentRunAccounts(w http.ResponseWriter, r *http.Request, u store.User) {
	cfg := h.arConfig()
	accts, g, _, err := h.arResolveAccounts(cfg)
	if err != nil {
		jsonErr(w, 502, "AgentRun base URL rejected: "+err.Error())
		return
	}
	defer g.CloseIdleConnections()
	toks := collectTokens(accts)
	views := h.probeAccountViews(r.Context(), g, accts, "", toks)
	h.writeRedactedJSON(w, 200, map[string]any{
		"base_url": cfg.BaseURL,
		"accounts": views,
		"pool":     buildPoolSummary(views),
	}, toks)
}

func (h *handler) agentRunLookup(w http.ResponseWriter, r *http.Request, u store.User) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	acctFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("account")))
	kindFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	statusFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))

	switch kindFilter {
	case "", "all", "agent", "agents", "run", "runs", "workflow", "workflows", "sandbox", "sandboxes", "computer", "computers":
	default:
		jsonErr(w, 400, "kind must be all, agents, runs, workflows, or sandboxes")
		return
	}

	wantAgents := kindFilter == "" || kindFilter == "all" || kindFilter == "agent" || kindFilter == "agents" || kindFilter == "workflow" || kindFilter == "workflows"
	wantRuns := kindFilter == "" || kindFilter == "all" || kindFilter == "run" || kindFilter == "runs" || kindFilter == "workflow" || kindFilter == "workflows"
	wantWorkflows := kindFilter == "" || kindFilter == "all" || kindFilter == "workflow" || kindFilter == "workflows"
	wantSandboxes := kindFilter == "" || kindFilter == "all" || kindFilter == "sandbox" || kindFilter == "sandboxes" || kindFilter == "computer" || kindFilter == "computers"

	cfg := h.arConfig()
	accts, g, _, err := h.arResolveAccounts(cfg)
	if err != nil {
		jsonErr(w, 502, "AgentRun base URL rejected: "+err.Error())
		return
	}
	defer g.CloseIdleConnections()
	toks := collectTokens(accts)

	var views []AgentRunAccountView
	agents := make([]map[string]any, 0)
	runs := make([]map[string]any, 0)
	workflows := make([]map[string]any, 0)
	sandboxes := make([]map[string]any, 0)
	wfSeen := map[string]bool{}
	var mu sync.Mutex

	var topWG sync.WaitGroup
	topWG.Add(1)
	go func() {
		defer topWG.Done()
		views = h.probeAccountViews(r.Context(), g, accts, acctFilter, toks)
	}()

	for _, acct := range accts {
		if acct.Token == "" || acct.PolicyBlocked {
			continue
		}
		if acctFilter != "" && acctFilter != acct.Slot.Name {
			continue
		}
		topWG.Add(1)
		go func(a resolvedAgentRunAccount) {
			defer topWG.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			defer cancel()

			var subWG sync.WaitGroup

			if wantAgents {
				subWG.Add(1)
				go func() {
					defer subWG.Done()
					raw, code, _, err := arHTTP(ctx, g, a.BaseURL, a.Token, http.MethodGet, "/agents?limit=50", nil, toks)
					if err != nil || code != 200 {
						return
					}
					for _, m := range extractItemsArray(raw, "agents", "items") {
						m["account"] = a.Slot.Name
						defn, _ := m["definition"].(map[string]any)
						id := pickString(m, "id", "agent_id")
						if id == "" && defn != nil {
							id = pickString(defn, "id")
						}
						if id != "" {
							m["id"] = id
						}
						name := pickString(m, "name")
						if name == "" && defn != nil {
							name = pickString(defn, "name")
						}
						if name == "" {
							name = id
						}
						if name != "" {
							m["name"] = name
						}
						if m["harness"] == nil && defn != nil && defn["harness"] != nil {
							m["harness"] = defn["harness"]
						}
						if m["model"] == nil && defn != nil && defn["model"] != nil {
							m["model"] = defn["model"]
						}
						if m["kind"] == nil && defn != nil && defn["kind"] != nil {
							m["kind"] = defn["kind"]
						}
						var wfDef any
						if defn != nil {
							if wf, ok := defn["workflow"]; ok && wf != nil {
								wfDef = wf
							} else {
								wfDef = defn
							}
						}
						isWF := strings.EqualFold(stringOrUnknown(m, "kind"), "workflow") ||
							(defn != nil && (strings.EqualFold(stringOrUnknown(defn, "kind"), "workflow") || defn["workflow"] != nil || defn["steps"] != nil))
						blob, _ := json.Marshal(m)
						if q != "" && !strings.Contains(strings.ToLower(string(blob)), q) {
							continue
						}
						mu.Lock()
						if kindFilter == "" || kindFilter == "all" || kindFilter == "agent" || kindFilter == "agents" {
							agents = append(agents, m)
						}
						if wantWorkflows && isWF {
							key := a.Slot.Name + ":" + id
							if !wfSeen[key] {
								wfSeen[key] = true
								st := pickString(m, "status")
								if st == "" {
									st = "ready"
								}
								workflows = append(workflows, map[string]any{
									"id":         id,
									"name":       name,
									"account":    a.Slot.Name,
									"kind":       "workflow",
									"status":     st,
									"definition": wfDef,
									"source":     "agent",
								})
							}
						}
						mu.Unlock()
					}
				}()
			}

			if wantRuns {
				subWG.Add(1)
				go func() {
					defer subWG.Done()
					runPath := "/runs?limit=50"
					if statusFilter != "" {
						runPath += "&status=" + url.QueryEscape(statusFilter)
					}
					raw, code, _, err := arHTTP(ctx, g, a.BaseURL, a.Token, http.MethodGet, runPath, nil, toks)
					if err != nil || code != 200 {
						return
					}
					for _, m := range extractItemsArray(raw, "runs", "items") {
						st := strings.ToLower(stringOrUnknown(m, "status"))
						if statusFilter != "" && st != statusFilter {
							continue
						}
						rid := pickString(m, "run_id", "id")
						if rid != "" {
							m["run_id"] = rid
							m["id"] = rid
						}
						m["account"] = a.Slot.Name
						m["status"] = stringOrUnknown(m, "status")
						m["kind"] = stringOrUnknown(m, "kind")
						if m["kind"] == "unknown" {
							m["kind"] = "agentic"
						}
						m["cost_usd"] = extractCostUSD(m)
						m["duration_ms"] = extractDurationMS(m)
						blob, _ := json.Marshal(m)
						if q != "" && !strings.Contains(strings.ToLower(string(blob)), q) {
							continue
						}
						mu.Lock()
						if kindFilter == "" || kindFilter == "all" || kindFilter == "run" || kindFilter == "runs" {
							runs = append(runs, m)
						}
						if wantWorkflows && strings.EqualFold(fmt.Sprint(m["kind"]), "workflow") {
							id := pickString(m, "run_id", "id")
							key := a.Slot.Name + ":run:" + id
							if !wfSeen[key] {
								wfSeen[key] = true
								workflows = append(workflows, map[string]any{
									"id":          id,
									"name":        pickString(m, "name", "agent_id", "run_id"),
									"account":     a.Slot.Name,
									"kind":        "workflow",
									"status":      m["status"],
									"cost_usd":    m["cost_usd"],
									"duration_ms": m["duration_ms"],
									"definition":  m["definition"],
									"source":      "run",
								})
							}
						}
						mu.Unlock()
					}
				}()
			}

			if wantSandboxes {
				subWG.Add(1)
				go func() {
					defer subWG.Done()
					raw, code, _, err := arHTTP(ctx, g, a.BaseURL, a.Token, http.MethodGet, "/computers/running", nil, toks)
					if err != nil || code != 200 {
						return
					}
					for _, m := range extractItemsArray(raw, "runs", "computers", "items") {
						comp, _ := m["computer"].(map[string]any)
						stateStr := stringOrUnknown(comp, "state")
						if stateStr == "unknown" {
							stateStr = stringOrUnknown(m, "state")
						}
						if stateStr == "unknown" {
							stateStr = stringOrUnknown(m, "status")
						}
						if statusFilter != "" && strings.ToLower(stateStr) != statusFilter && strings.ToLower(stringOrUnknown(m, "status")) != statusFilter {
							continue
						}
						row := map[string]any{
							"run_id":   pickString(m, "run_id", "id"),
							"agent_id": pickString(m, "agent_id"),
							"account":  a.Slot.Name,
							"kind":     stringOrUnknown(comp, "kind"),
							"provider": stringOrUnknown(comp, "provider"),
							"state":    stateStr,
						}
						if row["kind"] == "unknown" {
							row["kind"] = stringOrUnknown(m, "kind")
						}
						if row["provider"] == "unknown" {
							row["provider"] = stringOrUnknown(m, "provider")
						}
						blob, _ := json.Marshal(row)
						if q != "" && !strings.Contains(strings.ToLower(string(blob)), q) {
							continue
						}
						mu.Lock()
						sandboxes = append(sandboxes, row)
						mu.Unlock()
					}
				}()
			}

			subWG.Wait()
		}(acct)
	}
	topWG.Wait()

	h.writeRedactedJSON(w, 200, map[string]any{
		"accounts":  views,
		"pool":      buildPoolSummary(views),
		"agents":    agents,
		"runs":      runs,
		"workflows": workflows,
		"sandboxes": sandboxes,
	}, toks)
}

func (h *handler) agentRunComputers(w http.ResponseWriter, r *http.Request, u store.User) {
	acctFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("account")))
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	cfg := h.arConfig()
	accts, g, _, err := h.arResolveAccounts(cfg)
	if err != nil {
		jsonErr(w, 502, "AgentRun base URL rejected: "+err.Error())
		return
	}
	defer g.CloseIdleConnections()
	toks := collectTokens(accts)

	running := make([]map[string]any, 0)
	catalog := make([]map[string]any, 0)
	computersOK := 0
	computersErr := 0
	var mu sync.Mutex
	var wg sync.WaitGroup

	activeCount := 0
	for _, acct := range accts {
		if acct.Token == "" || acct.PolicyBlocked {
			continue
		}
		if acctFilter != "" && acctFilter != acct.Slot.Name {
			continue
		}
		activeCount++
		wg.Add(2)
		go func(a resolvedAgentRunAccount) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			defer cancel()
			raw, code, _, err := arHTTP(ctx, g, a.BaseURL, a.Token, http.MethodGet, "/computers/running", nil, toks)
			if err != nil || code != 200 {
				return
			}
			for _, m := range extractItemsArray(raw, "runs", "computers", "items") {
				comp, _ := m["computer"].(map[string]any)
				state := stringOrUnknown(comp, "state")
				if state == "unknown" {
					state = stringOrUnknown(m, "status")
				}
				row := map[string]any{
					"run_id":   pickString(m, "run_id", "id"),
					"agent_id": pickString(m, "agent_id"),
					"account":  a.Slot.Name,
					"kind":     stringOrUnknown(comp, "kind"),
					"provider": stringOrUnknown(comp, "provider"),
					"state":    state,
				}
				if row["kind"] == "unknown" {
					row["kind"] = stringOrUnknown(m, "kind")
				}
				if row["provider"] == "unknown" {
					row["provider"] = stringOrUnknown(m, "provider")
				}
				blob, _ := json.Marshal(row)
				if q != "" && !strings.Contains(strings.ToLower(string(blob)), q) {
					continue
				}
				mu.Lock()
				running = append(running, row)
				mu.Unlock()
			}
		}(acct)
		go func(a resolvedAgentRunAccount) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			defer cancel()
			raw, code, _, err := arHTTP(ctx, g, a.BaseURL, a.Token, http.MethodGet, "/computers", nil, toks)
			if err != nil || code != 200 {
				mu.Lock()
				computersErr++
				mu.Unlock()
				return
			}
			var entries []map[string]any
			var obj map[string]any
			if json.Unmarshal(raw, &obj) == nil {
				if kindsArr, ok := obj["kinds"].([]any); ok {
					for _, kIt := range kindsArr {
						km, ok := kIt.(map[string]any)
						if !ok {
							continue
						}
						kindName := pickString(km, "kind")
						offered, hasOffered := km["offered"].(bool)
						provs, _ := km["providers"].([]any)
						for _, pIt := range provs {
							pm, ok := pIt.(map[string]any)
							if !ok {
								continue
							}
							row := map[string]any{
								"account": a.Slot.Name,
								"kind":    kindName,
								"id":      pickString(pm, "id", "provider", "name"),
								"name":    pickString(pm, "name", "id"),
							}
							if hasOffered {
								row["offered"] = offered
							}
							if rdy, ok := pm["ready"].(bool); ok {
								row["ready"] = rdy
							}
							if ref := pickString(pm, "runs_refused"); ref != "" {
								row["runs_refused"] = ref
							}
							if st := pickString(pm, "status", "state"); st != "" {
								row["status"] = st
							}
							entries = append(entries, row)
						}
					}
				}
			}
			if len(entries) == 0 {
				for _, m := range extractItemsArray(raw, "computers", "providers", "items") {
					m["account"] = a.Slot.Name
					entries = append(entries, m)
				}
			}
			mu.Lock()
			computersOK++
			catalog = append(catalog, entries...)
			mu.Unlock()
		}(acct)
	}
	wg.Wait()

	providerInfo := func(id, label, defaultKind string, quotaUSD int) map[string]any {
		out := map[string]any{
			"id":        id,
			"label":     label,
			"kind":      defaultKind,
			"status":    "unknown",
			"quota_usd": quotaUSD,
		}
		if activeCount == 0 {
			out["status"] = "unconfigured"
			return out
		}
		matched := false
		anyReady := false
		var refusedReason string
		var fallbackStatus string
		var seenKind string
		for _, c := range catalog {
			cid := strings.ToLower(pickString(c, "id", "provider", "name"))
			if cid != id {
				continue
			}
			matched = true
			if k := pickString(c, "kind"); k != "" && seenKind == "" {
				seenKind = k
			}
			offered := true
			if off, ok := c["offered"].(bool); ok {
				offered = off
			}
			refused := pickString(c, "runs_refused")
			if rdy, ok := c["ready"].(bool); ok {
				if rdy && offered && refused == "" {
					anyReady = true
				} else if refused != "" && refusedReason == "" {
					refusedReason = refused
				} else if !offered && refusedReason == "" {
					refusedReason = "not offered"
				}
			} else if st := strings.ToLower(pickString(c, "status", "state")); st != "" {
				if st == "ready" || st == "ok" || st == "online" {
					anyReady = true
				} else if fallbackStatus == "" {
					fallbackStatus = st
				}
			}
		}
		if seenKind != "" {
			out["kind"] = seenKind
		}
		switch {
		case anyReady:
			out["status"] = "ready"
		case matched:
			if fallbackStatus != "" {
				out["status"] = fallbackStatus
			} else {
				out["status"] = "unavailable"
			}
			if refusedReason != "" {
				out["reason"] = refusedReason
			}
		case computersOK == 0 && computersErr > 0:
			out["status"] = "error"
		default:
			out["status"] = "unknown"
		}
		return out
	}
	providers := []map[string]any{
		providerInfo("groundbox", "Groundbox", "desktop", activeCount*100),
		providerInfo("daytona", "Daytona", "sandbox", 0),
		providerInfo("render", "Render", "service", 0),
		providerInfo("browserbase", "Browserbase", "browser", 0),
	}

	h.writeRedactedJSON(w, 200, map[string]any{
		"running":   running,
		"catalog":   catalog,
		"providers": providers,
	}, toks)
}

func (h *handler) agentRunStart(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Account    string   `json:"account"`
		AgentID    string   `json:"agent_id"`
		Prompt     string   `json:"prompt"`
		MaxCostUSD *float64 `json:"max_cost_usd"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.AgentID = strings.TrimSpace(in.AgentID)
	if err := validateResourceID(in.AgentID, "agent_id"); err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	in.Prompt = strings.TrimSpace(in.Prompt)
	if in.Prompt == "" {
		jsonErr(w, 400, "prompt is required")
		return
	}
	if len(in.Prompt) > 32768 {
		jsonErr(w, 400, "prompt must be at most 32768 bytes")
		return
	}
	if in.MaxCostUSD != nil {
		v := *in.MaxCostUSD
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > 10000 {
			jsonErr(w, 400, "max_cost_usd must be greater than 0 and at most 10000")
			return
		}
	}

	cfg := h.arConfig()
	accts, g, _, err := h.arResolveAccounts(cfg)
	if err != nil {
		jsonErr(w, 502, "AgentRun base URL rejected: "+err.Error())
		return
	}
	defer g.CloseIdleConnections()
	acct, code, emsg := h.findAgentRunAccount(accts, in.Account)
	if acct == nil {
		jsonErr(w, code, emsg)
		return
	}
	toks := collectTokens(accts)

	payload := map[string]any{"input": map[string]string{"content": in.Prompt}}
	if in.MaxCostUSD != nil {
		payload["max_cost_usd"] = *in.MaxCostUSD
	}
	body, _ := json.Marshal(payload)

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	raw, status, _, err := arHTTP(ctx, g, acct.BaseURL, acct.Token, http.MethodPost, "/agents/"+url.PathEscape(in.AgentID)+"/runs", body, toks)
	var aerr error
	if err != nil {
		aerr = err
	} else if status >= 400 {
		aerr = fmt.Errorf("HTTP %d", status)
	}
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "agentrun.run.start", acct.Slot.Name+"/"+in.AgentID, aerr)
	}
	if err != nil {
		jsonErr(w, 502, "AgentRun start run failed: "+err.Error())
		return
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		parsed = map[string]string{"text": string(raw)}
	}
	if status >= 400 {
		h.writeRedactedJSON(w, status, map[string]any{"error": extractUpstreamError(parsed, status, toks), "detail": parsed}, toks)
		return
	}
	h.writeRedactedJSON(w, 201, map[string]any{"account": acct.Slot.Name, "run": parsed}, toks)
}

func (h *handler) agentRunDetail(w http.ResponseWriter, r *http.Request, u store.User) {
	runID := r.PathValue("id")
	if err := validateResourceID(runID, "run_id"); err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	cfg := h.arConfig()
	accts, g, _, err := h.arResolveAccounts(cfg)
	if err != nil {
		jsonErr(w, 502, "AgentRun base URL rejected: "+err.Error())
		return
	}
	defer g.CloseIdleConnections()
	acct, code, emsg := h.findAgentRunAccount(accts, r.URL.Query().Get("account"))
	if acct == nil {
		jsonErr(w, code, emsg)
		return
	}
	toks := collectTokens(accts)

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	base := "/runs/" + url.PathEscape(runID)

	var runRaw, filesRaw, tlRaw []byte
	var runCode, filesCode, tlCode int
	var runErr, filesErr, tlErr error

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		runRaw, runCode, _, runErr = arHTTP(ctx, g, acct.BaseURL, acct.Token, http.MethodGet, base, nil, toks)
	}()
	go func() {
		defer wg.Done()
		filesRaw, filesCode, _, filesErr = arHTTP(ctx, g, acct.BaseURL, acct.Token, http.MethodGet, base+"/files", nil, toks)
	}()
	go func() {
		defer wg.Done()
		tlRaw, tlCode, _, tlErr = arHTTP(ctx, g, acct.BaseURL, acct.Token, http.MethodGet, base+"/timeline?limit=50", nil, toks)
	}()
	wg.Wait()

	if runErr != nil {
		jsonErr(w, 502, "AgentRun detail failed: "+runErr.Error())
		return
	}
	var runObj any
	_ = json.Unmarshal(runRaw, &runObj)
	if runCode >= 400 {
		h.writeRedactedJSON(w, runCode, map[string]any{"error": extractUpstreamError(runObj, runCode, toks), "detail": runObj}, toks)
		return
	}
	var filesObj, tlObj any
	if filesErr == nil && filesCode == 200 {
		_ = json.Unmarshal(filesRaw, &filesObj)
	}
	if tlErr == nil && tlCode == 200 {
		_ = json.Unmarshal(tlRaw, &tlObj)
	}
	h.writeRedactedJSON(w, 200, map[string]any{
		"account":  acct.Slot.Name,
		"run":      runObj,
		"files":    filesObj,
		"timeline": tlObj,
	}, toks)
}

func (h *handler) agentRunFile(w http.ResponseWriter, r *http.Request, u store.User) {
	runID := r.PathValue("id")
	if err := validateResourceID(runID, "run_id"); err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	rawPath := r.PathValue("path")
	if rp := r.URL.RawPath; rp != "" {
		if rest, ok := strings.CutPrefix(rp, "/api/v1/agentrun/runs/"+url.PathEscape(runID)+"/files/"); ok {
			rawPath = rest
		} else if rest, ok := strings.CutPrefix(rp, "/api/v1/agentrun/runs/"+runID+"/files/"); ok {
			rawPath = rest
		}
	}
	cleanPath, err := validateRelPath(strings.Split(rawPath, "/"))
	if err != nil {
		jsonErr(w, 400, err.Error())
		return
	}

	cfg := h.arConfig()
	accts, g, _, err := h.arResolveAccounts(cfg)
	if err != nil {
		jsonErr(w, 502, "AgentRun base URL rejected: "+err.Error())
		return
	}
	defer g.CloseIdleConnections()
	acct, code, emsg := h.findAgentRunAccount(accts, r.URL.Query().Get("account"))
	if acct == nil {
		jsonErr(w, code, emsg)
		return
	}
	toks := collectTokens(accts)

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	raw, status, ctype, err := arHTTP(ctx, g, acct.BaseURL, acct.Token, http.MethodGet, "/runs/"+url.PathEscape(runID)+"/files/"+cleanPath, nil, toks)
	if err != nil {
		jsonErr(w, 502, "AgentRun file read failed: "+err.Error())
		return
	}
	if status >= 400 {
		var parsed any
		_ = json.Unmarshal(raw, &parsed)
		h.writeRedactedJSON(w, status, map[string]any{"error": extractUpstreamError(parsed, status, toks)}, toks)
		return
	}
	h.writeRedactedJSON(w, 200, map[string]any{
		"account":      acct.Slot.Name,
		"path":         r.PathValue("path"),
		"content_type": ctype,
		"size_bytes":   len(raw),
		"text":         string(raw),
	}, toks)
}

func (h *handler) agentRunCancel(w http.ResponseWriter, r *http.Request, u store.User) {
	runID := r.PathValue("id")
	if err := validateResourceID(runID, "run_id"); err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	acctName := strings.TrimSpace(r.URL.Query().Get("account"))
	if r.ContentLength != 0 {
		var in struct {
			Account string `json:"account"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if strings.TrimSpace(in.Account) != "" {
			acctName = strings.TrimSpace(in.Account)
		}
	}

	cfg := h.arConfig()
	accts, g, _, err := h.arResolveAccounts(cfg)
	if err != nil {
		jsonErr(w, 502, "AgentRun base URL rejected: "+err.Error())
		return
	}
	defer g.CloseIdleConnections()
	acct, code, emsg := h.findAgentRunAccount(accts, acctName)
	if acct == nil {
		jsonErr(w, code, emsg)
		return
	}
	toks := collectTokens(accts)

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	raw, status, _, err := arHTTP(ctx, g, acct.BaseURL, acct.Token, http.MethodPost, "/runs/"+url.PathEscape(runID)+"/cancel", []byte("{}"), toks)
	var aerr error
	if err != nil {
		aerr = err
	} else if status >= 400 {
		aerr = fmt.Errorf("HTTP %d", status)
	}
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "agentrun.run.cancel", acct.Slot.Name+"/"+runID, aerr)
	}
	if err != nil {
		jsonErr(w, 502, "AgentRun cancel failed: "+err.Error())
		return
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		parsed = map[string]any{"ok": status < 400}
	}
	if status >= 400 {
		h.writeRedactedJSON(w, status, map[string]any{"error": extractUpstreamError(parsed, status, toks), "detail": parsed}, toks)
		return
	}
	h.writeRedactedJSON(w, 200, map[string]any{"ok": true, "account": acct.Slot.Name, "result": parsed}, toks)
}

func (h *handler) agentRunControl(w http.ResponseWriter, r *http.Request, u store.User) {
	runID := r.PathValue("id")
	if err := validateResourceID(runID, "run_id"); err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	var in struct {
		Account string `json:"account"`
		Action  string `json:"action"`
		Content string `json:"content"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	var upstreamPath string
	var body []byte
	switch action {
	case "pause", "resume", "stop", "cancel":
		upstreamPath = "/runs/" + url.PathEscape(runID) + "/" + action
		body = []byte("{}")
	case "message":
		content := strings.TrimSpace(in.Content)
		if content == "" {
			jsonErr(w, 400, "content is required for message action")
			return
		}
		if len(content) > 16384 {
			jsonErr(w, 400, "content must be at most 16384 bytes")
			return
		}
		upstreamPath = "/runs/" + url.PathEscape(runID) + "/messages"
		body, _ = json.Marshal(map[string]string{"content": content})
	default:
		jsonErr(w, 400, "action must be pause, resume, stop, cancel, or message")
		return
	}

	cfg := h.arConfig()
	accts, g, _, err := h.arResolveAccounts(cfg)
	if err != nil {
		jsonErr(w, 502, "AgentRun base URL rejected: "+err.Error())
		return
	}
	defer g.CloseIdleConnections()
	acct, code, emsg := h.findAgentRunAccount(accts, in.Account)
	if acct == nil {
		jsonErr(w, code, emsg)
		return
	}
	toks := collectTokens(accts)

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	raw, status, _, err := arHTTP(ctx, g, acct.BaseURL, acct.Token, http.MethodPost, upstreamPath, body, toks)
	var aerr error
	if err != nil {
		aerr = err
	} else if status >= 400 {
		aerr = fmt.Errorf("HTTP %d", status)
	}
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "agentrun.run."+action, acct.Slot.Name+"/"+runID, aerr)
	}
	if err != nil {
		jsonErr(w, 502, "AgentRun control failed: "+err.Error())
		return
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		parsed = map[string]any{"ok": status < 400}
	}
	if status >= 400 {
		h.writeRedactedJSON(w, status, map[string]any{"error": extractUpstreamError(parsed, status, toks), "detail": parsed}, toks)
		return
	}
	h.writeRedactedJSON(w, 200, map[string]any{"ok": true, "account": acct.Slot.Name, "action": action, "result": parsed}, toks)
}

func (h *handler) agentRunWorkflowValidate(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Account    string          `json:"account"`
		Definition json.RawMessage `json:"definition"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	def := bytes.TrimSpace(in.Definition)
	if len(def) == 0 || bytes.Equal(def, []byte("null")) {
		jsonErr(w, 400, "definition is required")
		return
	}
	if def[0] == '"' {
		var s string
		if err := json.Unmarshal(def, &s); err != nil {
			jsonErr(w, 400, "definition must be a JSON object")
			return
		}
		def = bytes.TrimSpace([]byte(s))
	}
	var obj map[string]any
	if err := json.Unmarshal(def, &obj); err != nil || len(obj) == 0 {
		jsonErr(w, 400, "definition must be a non-empty JSON object")
		return
	}
	// AgentRun v2 POST /workflows/validate accepts {"workflow": <object>, "tools"?: [...]} with additionalProperties: false.
	reqObj := map[string]any{}
	if wf, ok := obj["workflow"].(map[string]any); ok && len(wf) > 0 {
		reqObj["workflow"] = wf
		if tools, ok := obj["tools"]; ok && tools != nil {
			reqObj["tools"] = tools
		}
	} else {
		reqObj["workflow"] = obj
	}
	reqBody, err := json.Marshal(reqObj)
	if err != nil {
		jsonErr(w, 400, "invalid workflow definition")
		return
	}

	cfg := h.arConfig()
	accts, g, _, err := h.arResolveAccounts(cfg)
	if err != nil {
		jsonErr(w, 502, "AgentRun base URL rejected: "+err.Error())
		return
	}
	defer g.CloseIdleConnections()
	acct, code, emsg := h.findAgentRunAccount(accts, in.Account)
	if acct == nil {
		jsonErr(w, code, emsg)
		return
	}
	toks := collectTokens(accts)

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	raw, status, _, err := arHTTP(ctx, g, acct.BaseURL, acct.Token, http.MethodPost, "/workflows/validate", reqBody, toks)
	var aerr error
	if err != nil {
		aerr = err
	} else if status >= 400 {
		aerr = fmt.Errorf("HTTP %d", status)
	}
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "agentrun.workflow.validate", acct.Slot.Name, aerr)
	}
	if err != nil {
		jsonErr(w, 502, "AgentRun workflow validate failed: "+err.Error())
		return
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		parsed = map[string]string{"text": string(raw)}
	}
	valid := status >= 200 && status < 300
	if m, ok := parsed.(map[string]any); ok {
		if v, has := m["ok"].(bool); has {
			valid = v
		} else if v, has := m["valid"].(bool); has {
			valid = v
		}
	}
	if status >= 400 {
		valid = false
	}
	outCode := 200
	if status >= 500 {
		outCode = status
	}
	respBody := map[string]any{
		"account":    acct.Slot.Name,
		"valid":      valid,
		"status":     status,
		"validation": parsed,
	}
	if status >= 400 {
		respBody["error"] = extractUpstreamError(parsed, status, toks)
	}
	h.writeRedactedJSON(w, outCode, respBody, toks)
}
