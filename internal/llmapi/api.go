// Package llmapi serves Cammut's LLM gateway over HTTP: OpenAI chat completions and Anthropic messages with role
// aliases, read-only model and usage listings, all behind token scopes llm/role/<name>, llm/provider/<id>, llm/usage.
package llmapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"cammut/internal/acl"
	"cammut/internal/gateway"
	"cammut/internal/llm"
	"cammut/internal/store"
)

const maxRequestBody = 16 << 20 // route-specific: LLM contexts are large

// Deps are the handler's collaborators.
type Deps struct {
	Client *llm.Client
	Reg    *llm.Registry
	Audit  func(store.Audit)
	Log    *slog.Logger
	Now    func() time.Time
}

type api struct{ d Deps }

// New returns the handler for /v1/llm/. The caller mounts it behind the token check (gateway.Deps.LLM).
func New(d Deps) http.Handler {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	a := &api{d}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/llm/chat/completions", func(w http.ResponseWriter, r *http.Request) { a.chat(w, r, "openai") })
	mux.HandleFunc("POST /v1/llm/messages", func(w http.ResponseWriter, r *http.Request) { a.chat(w, r, "anthropic") })
	mux.HandleFunc("GET /v1/llm/models", a.models)
	mux.HandleFunc("GET /v1/llm/usage", a.usage)
	return mux
}

func scopeRole(role string) string   { return "role/" + role }
func scopeProvider(id string) string { return "provider/" + id }

// allowed counts only scopes that name the gateway: "*" and "*/*" (everything in the MCP sense) never grant LLM spend.
func allowed(tok store.Token, what string) bool {
	var own []string
	for _, s := range tok.Scopes {
		if s == "llm" || strings.HasPrefix(s, "llm/") {
			own = append(own, s)
		}
	}
	return acl.Allowed(own, "llm", what)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeErr renders an error in the caller's dialect with fixed local text.
func writeErr(w http.ResponseWriter, proto string, status int, code, msg string, retry time.Duration) {
	if retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int((retry+time.Second-1)/time.Second)))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if proto == "anthropic" {
		typ := ""
		if status == 404 {
			typ = "not_found_error"
		} else if status == 403 {
			typ = "permission_error"
		}
		_, _ = w.Write(llm.ErrorToAnthropic(status, msg, typ))
		return
	}
	_, _ = w.Write(llm.ErrorToOpenAI(status, msg, code))
}

func (a *api) audit(tok store.Token, r *http.Request, tool string, ok bool, note string, started time.Time) {
	if a.d.Audit == nil {
		return
	}
	a.d.Audit(store.Audit{TS: a.d.Now(), TokenID: tok.ID, Upstream: "llm", Tool: tool, OK: ok, Millis: a.d.Now().Sub(started).Milliseconds(),
		Note: note, IP: r.Header.Get("X-Cammut-Client-IP"), Actor: "token:" + tok.Label})
}

// authorize checks the route snapshot: a role scope covers exactly that role's chain, a direct model needs the
// provider scope of every provider it can reach, and neither implies the other.
func authorize(tok store.Token, res llm.Resolved) bool {
	if res.Role != "" {
		return allowed(tok, scopeRole(res.Role))
	}
	for _, t := range res.Chain {
		if !allowed(tok, scopeProvider(t.Provider.ID)) {
			return false
		}
	}
	return len(res.Chain) > 0
}

type flushWriter struct {
	w http.ResponseWriter
	f http.Flusher
}

func (fw flushWriter) Write(p []byte) (int, error) {
	n, err := fw.w.Write(p)
	if fw.f != nil {
		fw.f.Flush()
	}
	return n, err
}

func (a *api) chat(w http.ResponseWriter, r *http.Request, proto string) {
	started := a.d.Now()
	tok, ok := gateway.TokenFrom(r.Context())
	if !ok {
		writeErr(w, proto, 401, "invalid_api_key", "unauthorized", 0)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeErr(w, proto, 413, "request_too_large", "request body too large", 0)
		return
	}
	if err != nil {
		writeErr(w, proto, 400, "invalid_request", "could not read the request body", 0)
		return
	}
	var head struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if json.Unmarshal(body, &head) != nil || head.Model == "" {
		writeErr(w, proto, 400, "invalid_request", "the body must be a JSON object with a model", 0)
		return
	}
	// The route is resolved once, filtered by principal entitlement, authorized, and then run as exactly that snapshot.
	isAuto := head.Model == "auto" || head.Model == "role:auto"
	hasAutoBundle := allowed(tok, scopeRole("auto"))
	canUseRole := func(roleName string) bool {
		if allowed(tok, scopeRole(roleName)) {
			return true
		}
		return hasAutoBundle && llm.IsAutoRoutableRole(roleName)
	}
	res, dec, err := a.d.Reg.ResolveAutoFor(head.Model, body, r.Header.Get("X-Cammut-Stage"), canUseRole)
	if err != nil {
		if errors.Is(err, llm.ErrAutoForbidden) {
			writeErr(w, proto, 403, "permission_denied", "this token may not use that stage or model", 0)
			a.audit(tok, r, "role:auto", false, "forbidden", started)
			return
		}
		var ce *llm.CallError
		switch {
		case errors.Is(err, llm.ErrNoRoute), errors.Is(err, llm.ErrNotFound):
			writeErr(w, proto, 404, "model_not_found", "no enabled model serves this request", 0)
			ce = &llm.CallError{Kind: "no_route"}
		case errors.Is(err, llm.ErrAmbiguous):
			writeErr(w, proto, 400, "model_ambiguous", "model id is ambiguous: name the provider", 0)
			ce = &llm.CallError{Kind: "ambiguous"}
		default:
			writeErr(w, proto, 400, "invalid_request", "invalid model name", 0)
			ce = &llm.CallError{Kind: "bad_request"}
		}
		a.audit(tok, r, "-", false, ce.Kind, started)
		return
	}
	label := res.Role
	if label == "" {
		label = "direct"
		if len(res.Chain) > 0 {
			label = res.Chain[0].Provider.ID + "/" + res.Chain[0].Model.ModelID
		}
	} else {
		label = "role:" + label
	}
	var authorized bool
	if isAuto {
		authorized = res.Role != "" && canUseRole(res.Role)
	} else {
		authorized = authorize(tok, res)
	}
	if !authorized {
		writeErr(w, proto, 403, "permission_denied", "this token may not use that model", 0)
		a.audit(tok, r, label, false, "forbidden", started)
		return
	}
	if head.Stream {
		_ = rc.SetWriteDeadline(time.Now().Add(11 * time.Minute))
	} else {
		_ = rc.SetWriteDeadline(time.Now().Add(3 * time.Minute))
	}
	result, err := a.d.Client.DoResolved(r.Context(), llm.Call{Spec: head.Model, Proto: proto, Body: body, Caller: tok.Label, TokenID: tok.ID}, res)
	if err != nil {
		var ce *llm.CallError
		if !errors.As(err, &ce) {
			writeErr(w, proto, 500, "internal_error", "internal error", 0)
			a.audit(tok, r, label, false, "internal", started)
			return
		}
		a.writeCallError(w, proto, ce)
		a.audit(tok, r, label, false, ce.Kind, started)
		return
	}
	defer result.Body.Close()
	w.Header().Set("Content-Type", result.Header.Get("Content-Type"))
	w.Header().Set("X-Cammut-Request-Id", result.RequestID)
	if res.Role != "" {
		w.Header().Set("X-Cammut-Routed-Role", res.Role)
	}
	if result.Target.Provider.ID != "" && result.Target.Model.ModelID != "" {
		w.Header().Set("X-Cammut-Routed-Target", result.Target.Provider.ID+"/"+result.Target.Model.ModelID)
	}
	if isAuto && dec.Stage != "" {
		w.Header().Set("X-Cammut-Routed-Stage", dec.Stage)
	}
	if result.BestEffortJSON {
		w.Header().Set("X-Cammut-Structured", "best-effort")
	}
	if result.Stream {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		if fl != nil {
			fl.Flush()
		}
		_, cerr := io.Copy(flushWriter{w, fl}, result.Body)
		a.audit(tok, r, label, cerr == nil, noteOf(cerr == nil, "stream"), started)
		return
	}
	w.WriteHeader(200)
	_, _ = io.Copy(w, result.Body)
	a.audit(tok, r, label, true, "ok", started)
}

func noteOf(ok bool, what string) string {
	if ok {
		return "ok"
	}
	return what + "_interrupted"
}

func (a *api) writeCallError(w http.ResponseWriter, proto string, ce *llm.CallError) {
	status := ce.Status
	if status == 499 {
		status = 408
	}
	code := map[string]string{
		"no_route": "model_not_found", "ambiguous": "model_ambiguous", "bad_request": "invalid_request", "unsupported_cross_protocol": "unsupported_cross_protocol",
		"budget_exceeded": "budget_exceeded", "busy": "rate_limit_exceeded", "unavailable": "provider_unavailable", "indeterminate": "provider_indeterminate",
		"accounting": "accounting_unavailable", "structured_invalid": "structured_output_invalid",
	}[ce.Kind]
	if code == "" {
		code = "internal_error"
	}
	msg := ce.Message
	if ce.Kind == "bad_request" && len(ce.Upstream) > 0 {
		msg += ": " + string(ce.Upstream)
	}
	writeErr(w, proto, status, code, msg, ce.RetryAfter)
}

func (a *api) models(w http.ResponseWriter, r *http.Request) {
	tok, ok := gateway.TokenFrom(r.Context())
	if !ok {
		writeErr(w, "openai", 401, "invalid_api_key", "unauthorized", 0)
		return
	}
	var ids []string
	hasAnyRole := false
	roles, _ := a.d.Reg.Roles()
	for _, ro := range roles {
		if allowed(tok, scopeRole(ro.Role)) {
			if _, err := a.d.Reg.Resolve("role:" + ro.Role); err == nil {
				ids = append(ids, "role:"+ro.Role)
				hasAnyRole = true
			}
		}
	}
	if hasAnyRole || allowed(tok, scopeRole("auto")) {
		if _, err := a.d.Reg.Resolve("auto"); err == nil {
			ids = append(ids, "auto", "role:auto")
		}
	}
	provs, _ := a.d.Reg.Providers()
	for _, p := range provs {
		if !p.Enabled || !allowed(tok, scopeProvider(p.ID)) {
			continue
		}
		ms, _ := a.d.Reg.Models(p.ID)
		for _, m := range ms {
			if m.Enabled && m.Available {
				ids = append(ids, p.ID+"/"+m.ModelID)
			}
		}
	}
	sort.Strings(ids)
	data := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		data = append(data, map[string]any{"id": id, "object": "model", "created": 0, "owned_by": "cammut"})
	}
	writeJSON(w, 200, map[string]any{"object": "list", "data": data})
}

func (a *api) usage(w http.ResponseWriter, r *http.Request) {
	tok, ok := gateway.TokenFrom(r.Context())
	if !ok {
		writeErr(w, "openai", 401, "invalid_api_key", "unauthorized", 0)
		return
	}
	if !allowed(tok, "usage") {
		writeErr(w, "openai", 403, "permission_denied", "this token may not read usage", 0)
		return
	}
	q := r.URL.Query()
	days, _ := strconv.Atoi(q.Get("days"))
	if days < 1 || days > 90 {
		days = 1
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	role := q.Get("role")
	out, err := Usage(a.d.Reg, a.d.Client, role, days, limit, a.d.Now())
	if err != nil {
		writeErr(w, "openai", 500, "internal_error", "internal error", 0)
		return
	}
	writeJSON(w, 200, out)
}

// Usage builds the read-only usage document shared by the token API and the console: counts, names and costs.
func Usage(reg *llm.Registry, c *llm.Client, role string, days, limit int, now time.Time) (map[string]any, error) {
	since := now.AddDate(0, 0, -days)
	totals, err := reg.UsageSummary(since)
	if err != nil {
		return nil, err
	}
	tot := map[string]any{}
	for r, t := range totals {
		tot[r] = map[string]any{"calls": t.Calls, "ok": t.OK, "tokens_in": t.TokensIn, "tokens_out": t.TokensOut, "usage_unknown": t.Unknown, "cost_micro": t.CostMicro}
	}
	rows, err := reg.UsageRows(role, limit)
	if err != nil {
		return nil, err
	}
	list := make([]map[string]any, 0, len(rows))
	for _, u := range rows {
		list = append(list, map[string]any{"id": u.ID, "ts": u.TS.UTC().Format(time.RFC3339), "request_id": u.RequestID, "attempt": u.Attempt, "route_rev": u.RouteRev,
			"role": u.Role, "provider": u.Provider, "model": u.Model, "ok": u.OK, "outcome": u.Outcome, "err_kind": u.ErrKind, "ms": u.MS, "translated": u.Translated,
			"tokens_in": u.PromptTokens, "tokens_out": u.CompletionTokens, "usage_status": u.UsageStatus, "cost_micro": u.CostMicro, "caller": u.Caller})
	}
	budgets := map[string]any{}
	chains := map[string]any{} // read-only: which provider/model each role tries, in order (names only)
	roles, _ := reg.Roles()
	for _, ro := range roles {
		names := []string{}
		for _, ref := range ro.Chain {
			names = append(names, ref.Provider+"/"+ref.Model)
		}
		chains[ro.Role] = names
		committed, reserved, _ := c.Ledger().Spent(ro.Role)
		budgets[ro.Role] = map[string]any{"budget_micro": ro.DailyBudgetMicro, "committed_micro": committed, "reserved_micro": reserved}
	}
	return map[string]any{"totals": tot, "rows": list, "budgets": budgets, "chains": chains, "route_rev": reg.Revision()}, nil
}
