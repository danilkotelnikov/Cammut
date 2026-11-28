package llmapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cammut/internal/gateway"
	"cammut/internal/llm"
	"cammut/internal/ratelimit"
	"cammut/internal/store"
	"cammut/internal/upstream"
)

type fake struct {
	*httptest.Server
	mu   sync.Mutex
	body []byte
	hdr  http.Header
}

func newFake(t *testing.T) *fake {
	f := &fake{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.body, f.hdr = b, r.Header.Clone()
		f.mu.Unlock()
		var asked struct {
			Stream bool `json:"stream"`
		}
		json.Unmarshal(b, &asked)
		if asked.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fl := w.(http.Flusher)
			for _, c := range []string{
				`data: {"id":"c","choices":[{"index":0,"delta":{"role":"assistant","content":"Hel"}}]}`,
				`data: {"id":"c","choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":"stop"}]}`,
				`data: {"id":"c","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":2}}`,
				`data: [DONE]`,
			} {
				io.WriteString(w, c+"\n\n")
				fl.Flush()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"c1","object":"chat.completion","model":"upstream-model","choices":[{"index":0,"message":{"role":"assistant","content":"hi there"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3}}`)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fake) lastBody() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var m map[string]any
	json.Unmarshal(f.body, &m)
	return m
}

type env struct {
	st   *store.Store
	reg  *llm.Registry
	cl   *llm.Client
	gw   *httptest.Server
	llmL *httptest.Server
	prov *fake
	aud  []store.Audit
	mu   sync.Mutex
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{st: st, reg: llm.NewRegistry(st.DB()), prov: newFake(t)}
	if err := e.reg.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := e.reg.PutProvider(llm.Provider{ID: "fakep", Label: "fake", Kind: "openai", BaseURL: e.prov.URL, SecretName: "FAKE_KEY", Enabled: true, AllowPrivate: true}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"m1", "m2"} {
		if err := e.reg.PutModel(llm.Model{ProviderID: "fakep", ModelID: m, Enabled: true, Available: true, PriceKnown: true, PriceInMicro: 1, PriceOutMicro: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.reg.PutRole(llm.Role{Role: "scribe", Chain: []llm.Ref{{Provider: "fakep", Model: "m1"}}, MaxConcurrent: 2, RPM: 600, DefaultMaxTokens: 100, MaxOutputTokens: 200}); err != nil {
		t.Fatal(err)
	}
	e.cl, err = llm.NewClient(llm.Options{Registry: e.reg, SecretFor: func(string, string, string) (string, error) { return "k-secret", nil }})
	if err != nil {
		t.Fatal(err)
	}
	h := New(Deps{Client: e.cl, Reg: e.reg, Audit: func(a store.Audit) { e.mu.Lock(); e.aud = append(e.aud, a); e.mu.Unlock() }})
	deps := gateway.Deps{Store: st, Mgr: upstream.NewManager(func(string) string { return "" }), Limiter: ratelimit.New(1000, 1000), LLM: h}
	e.gw = httptest.NewServer(gateway.Handler(deps))
	e.llmL = httptest.NewServer(gateway.LLMHandler(deps))
	t.Cleanup(e.gw.Close)
	t.Cleanup(e.llmL.Close)
	return e
}

func (e *env) token(t *testing.T, label string, scopes ...string) string {
	t.Helper()
	plain, _, err := e.st.CreateTokenOpts(label, scopes, time.Time{}, "lazy")
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

func (e *env) post(t *testing.T, base, path string, hdr map[string]string, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", base+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

const chat = `{"model":"role:scribe","messages":[{"role":"user","content":"hello"}],"chat_template_kwargs":{"x":1}}`

func TestRoleScopeServesTheRoleAndNothingElse(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "hindsight-retain", "llm/role/scribe")
	resp, body := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(tok), chat)
	if resp.StatusCode != 200 || !strings.Contains(body, `"object":"chat.completion"`) || !strings.Contains(body, "hi there") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	// pass-through: the provider got the body unchanged except the model id and the output-token allowance
	got := e.prov.lastBody()
	if got["model"] != "m1" || got["max_tokens"].(float64) != 100 || got["chat_template_kwargs"].(map[string]any)["x"].(float64) != 1 {
		t.Fatalf("%v", got)
	}
	e.prov.mu.Lock()
	auth := e.prov.hdr.Get("Authorization")
	e.prov.mu.Unlock()
	if auth != "Bearer k-secret" || strings.Contains(auth, tok) {
		t.Fatalf("provider auth %q", auth)
	}
	// the usage row carries the token and its label
	rows, _ := e.reg.UsageRows("scribe", 5)
	if len(rows) != 1 || rows[0].TokenID == 0 || rows[0].Caller != "hindsight-retain" || !rows[0].OK {
		t.Fatalf("%+v", rows)
	}
	e.mu.Lock()
	a := e.aud[len(e.aud)-1]
	e.mu.Unlock()
	if a.Upstream != "llm" || a.Tool != "role:scribe" || !a.OK || a.Note != "ok" || a.Actor != "token:hindsight-retain" {
		t.Fatalf("%+v", a)
	}
	// naming the concrete model, or a bare id, is not covered by a role scope
	for _, model := range []string{"fakep/m1", "m1", "fakep/m2"} {
		r, b := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(tok), `{"model":"`+model+`","messages":[{"role":"user","content":"x"}]}`)
		if r.StatusCode != 403 || !strings.Contains(b, "permission_denied") {
			t.Fatalf("%s: %d %s", model, r.StatusCode, b)
		}
	}
	// a provider scope covers direct models of that provider only, not roles
	ptok := e.token(t, "direct", "llm/provider/fakep")
	if r, b := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(ptok), `{"model":"fakep/m2","messages":[{"role":"user","content":"x"}]}`); r.StatusCode != 200 {
		t.Fatalf("%d %s", r.StatusCode, b)
	}
	if r, _ := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(ptok), chat); r.StatusCode != 403 {
		t.Fatalf("a provider scope must not open roles: %d", r.StatusCode)
	}
	// a role named like a provider cannot collide: scopes live in disjoint namespaces
	if err := e.reg.PutRole(llm.Role{Role: "fakep", Chain: []llm.Ref{{Provider: "fakep", Model: "m1"}}, MaxConcurrent: 1, DefaultMaxTokens: 10, MaxOutputTokens: 20}); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(ptok), `{"model":"role:fakep","messages":[{"role":"user","content":"x"}]}`); r.StatusCode != 403 {
		t.Fatalf("role:fakep must need llm/role/fakep: %d", r.StatusCode)
	}
	if r, _ := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(tok), `{"model":"ghost","messages":[{"role":"user","content":"x"}]}`); r.StatusCode != 404 {
		t.Fatalf("unknown model: %d", r.StatusCode)
	}
}

func TestAnthropicDialectAndCredentialHeaders(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "claude", "llm/role/*")
	body := `{"model":"role:scribe","max_tokens":50,"messages":[{"role":"user","content":"hi"}]}`
	resp, out := e.post(t, e.gw.URL, "/v1/llm/messages", map[string]string{"x-api-key": tok}, body)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, out)
	}
	var m map[string]any
	json.Unmarshal([]byte(out), &m)
	if m["type"] != "message" || m["stop_reason"] != "end_turn" || m["model"] != "role:scribe" || m["content"].([]any)[0].(map[string]any)["text"] != "hi there" {
		t.Fatalf("%s", out)
	}
	rows, _ := e.reg.UsageRows("scribe", 1)
	if !rows[0].Translated {
		t.Fatal("the usage row must say the call was translated")
	}
	// conflicting credentials, a bad token, none at all
	if r, _ := e.post(t, e.gw.URL, "/v1/llm/messages", map[string]string{"x-api-key": tok, "Authorization": "Bearer other"}, body); r.StatusCode != 400 {
		t.Fatalf("conflict: %d", r.StatusCode)
	}
	if r, _ := e.post(t, e.gw.URL, "/v1/llm/messages", map[string]string{"x-api-key": "cmt_nope"}, body); r.StatusCode != 401 {
		t.Fatalf("bad token: %d", r.StatusCode)
	}
	if r, _ := e.post(t, e.gw.URL, "/v1/llm/messages", nil, body); r.StatusCode != 401 {
		t.Fatalf("no token: %d", r.StatusCode)
	}
	// both headers carrying the same token are fine (some SDKs send both)
	if r, _ := e.post(t, e.gw.URL, "/v1/llm/messages", map[string]string{"x-api-key": tok, "Authorization": "Bearer " + tok}, body); r.StatusCode != 200 {
		t.Fatalf("same token twice: %d", r.StatusCode)
	}
	// unsupported across protocols: 400 in the caller's own dialect, nothing sent
	n := func() int { e.prov.mu.Lock(); defer e.prov.mu.Unlock(); return len(e.prov.body) }
	e.prov.mu.Lock()
	e.prov.body = nil
	e.prov.mu.Unlock()
	r2, b2 := e.post(t, e.gw.URL, "/v1/llm/messages", bearer(tok), `{"model":"role:scribe","max_tokens":5,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"x"}}]}]}`)
	// the provider here is OpenAI-kind, so an Anthropic image is unsupported across protocols
	if r2.StatusCode != 400 || !strings.Contains(b2, `"type":"error"`) || n() != 0 {
		t.Fatalf("%d %s sent=%d", r2.StatusCode, b2, n())
	}
	r3, b3 := e.post(t, e.gw.URL, "/v1/llm/messages", bearer(tok), `{"model":"role:scribe","max_tokens":5,"messages":[{"role":"user","content":"x"}],"top_k":3}`)
	if r3.StatusCode != 400 || !strings.Contains(b3, "top_k") {
		t.Fatalf("%d %s", r3.StatusCode, b3)
	}
}

func TestStreamingEndToEndAndModelsAndUsage(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "stream", "llm/role/scribe", "llm/usage")
	resp, out := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(tok), `{"model":"role:scribe","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"x"}]}`)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" || !strings.Contains(out, `"content":"Hel"`) || !strings.HasSuffix(strings.TrimSpace(out), "[DONE]") {
		t.Fatalf("%d %s", resp.StatusCode, out)
	}
	got := e.prov.lastBody()
	if got["stream_options"].(map[string]any)["include_usage"] != true {
		t.Fatalf("usage chunk requested upstream: %v", got)
	}
	// models: only what the token may use
	req, _ := http.NewRequest("GET", e.gw.URL+"/v1/llm/models", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	r, _ := http.DefaultClient.Do(req)
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if !strings.Contains(string(b), `"role:scribe"`) || strings.Contains(string(b), "fakep/") || strings.Contains(string(b), "role:judge") {
		t.Fatalf("%s", b)
	}
	// usage: counts and names only; needs llm/usage
	time.Sleep(100 * time.Millisecond)
	req, _ = http.NewRequest("GET", e.gw.URL+"/v1/llm/usage?role=scribe&days=1&limit=5", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	r, _ = http.DefaultClient.Do(req)
	b, _ = io.ReadAll(r.Body)
	r.Body.Close()
	var u map[string]any
	json.Unmarshal(b, &u)
	rows := u["rows"].([]any)
	if r.StatusCode != 200 || len(rows) == 0 || rows[0].(map[string]any)["provider"] != "fakep" || u["totals"].(map[string]any)["scribe"] == nil {
		t.Fatalf("%d %s", r.StatusCode, b)
	}
	if ch, _ := u["chains"].(map[string]any); ch == nil || ch["scribe"] == nil || u["route_rev"] == nil {
		t.Fatalf("usage names each role chain and the route revision so a swap can be proven: %s", b)
	}
	if strings.Contains(string(b), "hello") || strings.Contains(string(b), "k-secret") {
		t.Fatal("usage never carries bodies or keys")
	}
	noUsage := e.token(t, "nousage", "llm/role/scribe")
	req, _ = http.NewRequest("GET", e.gw.URL+"/v1/llm/usage", nil)
	req.Header.Set("Authorization", "Bearer "+noUsage)
	r, _ = http.DefaultClient.Do(req)
	r.Body.Close()
	if r.StatusCode != 403 {
		t.Fatalf("usage needs its own scope: %d", r.StatusCode)
	}
}

func TestRequestBodyLimitsAreRouteSpecific(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "big", "llm/role/scribe")
	big := `{"model":"role:scribe","messages":[{"role":"user","content":"` + strings.Repeat("a", 2<<20) + `"}]}`
	if r, b := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(tok), big); r.StatusCode != 200 {
		t.Fatalf("a 2 MiB context is normal for an LLM route: %d %.100s", r.StatusCode, b)
	}
	huge := `{"model":"role:scribe","messages":[{"role":"user","content":"` + strings.Repeat("a", 17<<20) + `"}]}`
	if r, _ := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(tok), huge); r.StatusCode != 413 {
		t.Fatalf("over the route limit: %d", r.StatusCode)
	}
}

func TestRestrictedListenerServesOnlyHealthAndTheLLMRoutes(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "svc", "llm/role/scribe", "memory/*")
	get := func(path string) int {
		req, _ := http.NewRequest("GET", e.llmL.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	for _, p := range []string{"/mcp", "/v1/memory/status", "/api/v1/tokens", "/console/", "/", "/v1/archive/stats", "/auth/login"} {
		if c := get(p); c != 404 {
			t.Errorf("%s on the container listener: %d, want 404", p, c)
		}
	}
	if c := get("/healthz"); c != 200 {
		t.Errorf("healthz: %d", c)
	}
	if r, _ := e.post(t, e.llmL.URL, "/v1/llm/chat/completions", nil, chat); r.StatusCode != 401 {
		t.Errorf("the LLM route on that listener still needs a token: %d", r.StatusCode)
	}
	if r, b := e.post(t, e.llmL.URL, "/v1/llm/chat/completions", bearer(tok), chat); r.StatusCode != 200 {
		t.Errorf("%d %s", r.StatusCode, b)
	}
	_ = bytes.NewReader
}
