package admin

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

	"cammut/internal/auth"
	"cammut/internal/llm"
	"cammut/internal/service"
	"cammut/internal/store"
	"cammut/internal/upstream"
	"cammut/internal/vault"
)

const theKey = "nvapi-SUPER-SECRET-KEY-VALUE"

type llmAPI struct {
	*api
	reg *llm.Registry
	cl  *llm.Client
	v   *vault.Vault
}

func newLLMAPI(t *testing.T) *llmAPI {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	v, _ := vault.New(bytes.Repeat([]byte{1}, vault.KeySize), st)
	svc := service.New(st, upstream.NewManager(func(string) string { return "" }), v, func(string) string { return "" })
	au, _ := auth.New(st, v, auth.NewHasher(2, 1))
	enr, _ := au.CreateUser("alice", pw)
	reg := llm.NewRegistry(st.DB())
	if err := reg.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	cl, err := llm.NewClient(llm.Options{Registry: reg, SecretFor: func(name, purpose, host string) (string, error) {
		if _, ok := v.Policy(name); !ok {
			return "", llm.ErrNoKey
		}
		val, err := v.GetFor(name, purpose, host)
		if err != nil {
			return "", llm.ErrKeyNotAllowed
		}
		return val, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Auth: au, Svc: svc, Throttle: auth.NewThrottle(nil), Origins: []string{origin}, LoginEnabled: true, LLM: &LLMConfig{Reg: reg, Client: cl}}
	srv := httptest.NewServer(New(cfg))
	t.Cleanup(srv.Close)
	a := &api{t: t, srv: srv, st: st, au: au, enr: enr, codes: append([]string{}, enr.RecoveryCodes...)}
	return &llmAPI{api: a, reg: reg, cl: cl, v: v}
}

func (a *llmAPI) body(resp *http.Response) string {
	b, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(b), theKey) {
		a.t.Fatalf("the key is in a response: %s", b)
	}
	return string(b)
}

func TestProviderWizardKeepsTheKeyInTheVaultPinnedToTheConfirmedHost(t *testing.T) {
	a := newLLMAPI(t)
	tok := a.login()
	var presets []map[string]any
	decode(t, a.req("GET", "/api/v1/llm/presets", nil, tok), &presets)
	found := false
	for _, p := range presets {
		if p["id"] == "nvidia-nim" && p["base_url"] == "https://integrate.api.nvidia.com/v1" && p["rpm"].(float64) == 30 && p["max_concurrent"].(float64) == 2 {
			found = true
		}
		if p["id"] == "vertex" {
			t.Fatal("no Vertex preset")
		}
	}
	if !found {
		t.Fatalf("%v", presets)
	}
	add := map[string]any{"id": "nvidia-nim", "preset": "nvidia-nim", "base_url": "https://integrate.api.nvidia.com/v1", "key": theKey, "confirm_host": "wrong.example"}
	if r := a.req("POST", "/api/v1/llm/providers", add, tok); r.StatusCode != 400 || !strings.Contains(a.body(r), "integrate.api.nvidia.com") {
		t.Fatal("the host must be typed to confirm it")
	}
	if ms, _ := a.v.Meta(); len(ms) != 0 {
		t.Fatal("a refused wizard must not have stored the key")
	}
	add["confirm_host"] = "integrate.api.nvidia.com"
	r := a.req("POST", "/api/v1/llm/providers", add, tok)
	body := a.body(r)
	if r.StatusCode != 201 {
		t.Fatalf("%d %s", r.StatusCode, body)
	}
	var v map[string]any
	json.Unmarshal([]byte(body), &v)
	if v["secret_set"] != true || v["key_policy_ok"] != true || v["rpm"].(float64) != 30 || v["max_concurrent"].(float64) != 2 || v["host"] != "integrate.api.nvidia.com" || v["secret_name"] != "NVIDIA_API_KEY" {
		t.Fatalf("%s", body)
	}
	pol, ok := a.v.Policy("NVIDIA_API_KEY")
	if !ok || pol.Purpose != vault.PurposeLLMKey || len(pol.Hosts) != 1 || pol.Hosts[0] != "integrate.api.nvidia.com" {
		t.Fatalf("%+v", pol)
	}
	if r := a.req("POST", "/api/v1/llm/providers", add, tok); r.StatusCode != 409 {
		t.Fatalf("duplicate: %d", r.StatusCode)
	}
	// nothing listing the providers or the secrets or the audit log shows the key
	for _, p := range []string{"/api/v1/llm/providers", "/api/v1/secrets", "/api/v1/audit?limit=50"} {
		a.body(a.req("GET", p, nil, tok))
	}
	rows, _ := a.st.QueryAudit(store.AuditFilter{})
	sawAdd := false
	for _, row := range rows {
		if strings.Contains(row.Note, "SUPER-SECRET") || strings.Contains(row.Tool, "SUPER-SECRET") {
			t.Fatalf("audit leaks the key: %+v", row)
		}
		if row.Tool == "llm.provider.add" {
			sawAdd = true
		}
	}
	if !sawAdd {
		t.Fatal("the wizard must be audited")
	}
	// bad shapes
	for name, base := range map[string]string{"cleartext public": "http://api.example.com/v1", "userinfo": "https://user:pw@api.example.com/v1", "query": "https://api.example.com/v1?x=1", "scheme": "ftp://api.example.com"} {
		r := a.req("POST", "/api/v1/llm/providers", map[string]any{"id": "bad-" + strings.ReplaceAll(name, " ", ""), "kind": "openai", "base_url": base, "confirm_host": "api.example.com", "secret_name": ""}, tok)
		if r.StatusCode != 400 || strings.Contains(a.body(r), "pw@") {
			t.Errorf("%s: %d", name, r.StatusCode)
		}
	}
	// changing the host needs a new confirmation and leaves the old key policy behind: the provider is flagged
	patch := map[string]any{"base_url": "https://other.example.com/v1"}
	if r := a.req("PATCH", "/api/v1/llm/providers/nvidia-nim", patch, tok); r.StatusCode != 400 {
		t.Fatalf("a host change needs confirmation: %d", r.StatusCode)
	}
	patch["confirm_host"] = "other.example.com"
	if r := a.req("PATCH", "/api/v1/llm/providers/nvidia-nim", patch, tok); r.StatusCode != 204 {
		t.Fatalf("%d", r.StatusCode)
	}
	var list []map[string]any
	decode(t, a.req("GET", "/api/v1/llm/providers", nil, tok), &list)
	for _, p := range list {
		if p["id"] == "nvidia-nim" && p["key_policy_ok"] != false {
			t.Fatalf("the key lists the old host: the provider must be flagged: %v", p)
		}
	}
	// no CSRF header, no write
	if r := a.req("POST", "/api/v1/llm/providers", add, tok, func(r *http.Request) { r.Header.Del("X-Requested-With") }); r.StatusCode != 403 {
		t.Fatalf("csrf: %d", r.StatusCode)
	}
	if r := a.req("GET", "/api/v1/llm/providers", nil, ""); r.StatusCode != 401 {
		t.Fatalf("login required: %d", r.StatusCode)
	}
}

func TestModelsKeepUnknownPricesUnknownAndRolesNeedQualification(t *testing.T) {
	a := newLLMAPI(t)
	tok := a.login()
	a.req("POST", "/api/v1/llm/providers", map[string]any{"id": "nim", "preset": "nvidia-nim", "base_url": "https://integrate.api.nvidia.com/v1", "confirm_host": "integrate.api.nvidia.com"}, tok)
	if r := a.req("POST", "/api/v1/llm/models", map[string]any{"provider": "nim", "model": "meta/llama-3.3-70b-instruct", "enabled": true}, tok); r.StatusCode != 201 {
		t.Fatalf("%d", r.StatusCode)
	}
	if r := a.req("POST", "/api/v1/llm/models", map[string]any{"provider": "nim", "model": "free-model", "enabled": true, "price": map[string]any{"in": 0, "out": 0}}, tok); r.StatusCode != 201 {
		t.Fatalf("%d", r.StatusCode)
	}
	var ms []map[string]any
	decode(t, a.req("GET", "/api/v1/llm/models", nil, tok), &ms)
	by := map[string]map[string]any{}
	for _, m := range ms {
		if m["provider"] == "nim" {
			by[m["model"].(string)] = m
		}
	}
	if by["meta/llama-3.3-70b-instruct"]["price_in_usd_per_m"] != nil {
		t.Fatal("an unpriced model must show unknown (null), not 0")
	}
	if p := by["free-model"]["price_in_usd_per_m"]; p == nil || p.(float64) != 0 {
		t.Fatalf("an explicit 0 is a free model: %v", p)
	}
	if r := a.req("PATCH", "/api/v1/llm/models/nim/meta/llama-3.3-70b-instruct", map[string]any{"price": map[string]any{"in": 0.5, "out": 1.5}}, tok); r.StatusCode != 204 {
		t.Fatalf("slash-containing model ids must route: %d", r.StatusCode)
	}
	if r := a.req("PATCH", "/api/v1/llm/models/nim/meta/llama-3.3-70b-instruct", map[string]any{"price": map[string]any{"in": 0.5}}, tok); r.StatusCode != 400 {
		t.Fatalf("one price alone is ambiguous: %d", r.StatusCode)
	}
	m, _ := a.reg.Model("nim", "meta/llama-3.3-70b-instruct")
	if !m.PriceKnown || m.PriceInMicro != 500000 || m.PriceOutMicro != 1500000 {
		t.Fatalf("%+v", m)
	}
	// Hindsight roles only accept models that passed qualification
	chain := map[string]any{"chain": []string{"nim/meta/llama-3.3-70b-instruct", "gc/minimax-m2.7"}, "max_concurrent": 1, "rpm": 20, "daily_budget_usd": 1.5, "default_max_tokens": 2048, "max_output_tokens": 4096}
	r := a.req("PUT", "/api/v1/llm/roles/hindsight-retain", chain, tok)
	b := a.body(r)
	if r.StatusCode != 400 || !strings.Contains(b, "has not passed qualification") || !strings.Contains(b, "plain_chat") {
		t.Fatalf("%d %s", r.StatusCode, b)
	}
	for _, c := range []string{llm.CapPlain, llm.CapJSONSchema} {
		a.reg.SetQual(llm.Qual{ProviderID: "nim", ModelID: "meta/llama-3.3-70b-instruct", Capability: c, Pass: true})
	}
	a.reg.SetQual(llm.Qual{ProviderID: "gc", ModelID: "minimax-m2.7", Capability: llm.CapPlain, Pass: true})
	a.reg.SetQual(llm.Qual{ProviderID: "gc", ModelID: "minimax-m2.7", Capability: llm.CapJSONObject, Pass: true})
	if r := a.req("PUT", "/api/v1/llm/roles/hindsight-retain", chain, tok); r.StatusCode != 204 {
		t.Fatalf("a qualified chain is accepted: %d %s", r.StatusCode, a.body(r))
	}
	// reflect needs tool modes: refused without force, accepted with it and audited as forced
	reflect := map[string]any{"chain": []string{"nim/meta/llama-3.3-70b-instruct"}, "max_concurrent": 1, "rpm": 20, "default_max_tokens": 2048, "max_output_tokens": 4096}
	if r := a.req("PUT", "/api/v1/llm/roles/hindsight-reflect", reflect, tok); r.StatusCode != 400 {
		t.Fatalf("%d", r.StatusCode)
	}
	reflect["force"] = true
	if r := a.req("PUT", "/api/v1/llm/roles/hindsight-reflect", reflect, tok); r.StatusCode != 204 {
		t.Fatalf("force: %d", r.StatusCode)
	}
	rows, _ := a.st.QueryAudit(store.AuditFilter{})
	forced := false
	for _, row := range rows {
		if row.Tool == "llm.role.set" && strings.Contains(row.Note, "(force)") {
			forced = true
		}
	}
	if !forced {
		t.Fatal("a forced role edit must be audited as forced")
	}
	// editing only a limit of an existing chain never trips the gate
	chain["rpm"] = 10
	if r := a.req("PUT", "/api/v1/llm/roles/hindsight-retain", chain, tok); r.StatusCode != 204 {
		t.Fatalf("%d", r.StatusCode)
	}
	var roles []map[string]any
	decode(t, a.req("GET", "/api/v1/llm/roles", nil, tok), &roles)
	for _, ro := range roles {
		if ro["role"] == "hindsight-retain" && (len(ro["chain"].([]any)) != 2 || ro["daily_budget_usd"].(float64) != 1.5) {
			t.Fatalf("%v", ro)
		}
	}
	// a provider named by a chain cannot be removed
	if r := a.req("DELETE", "/api/v1/llm/providers/nim", nil, tok); r.StatusCode != 400 || !strings.Contains(a.body(r), "hindsight-") {
		t.Fatalf("a provider in a chain: %d", r.StatusCode)
	}
	// unknown roles / chain shapes
	if r := a.req("PUT", "/api/v1/llm/roles/scribe", map[string]any{"chain": []string{"nim/ghost"}}, tok); r.StatusCode != 400 {
		t.Fatalf("unknown chain entry: %d", r.StatusCode)
	}
	if r := a.req("PUT", "/api/v1/llm/roles/scribe", map[string]any{"chain": []string{"noslash"}}, tok); r.StatusCode != 400 {
		t.Fatalf("bad chain entry: %d", r.StatusCode)
	}
}

type miniProv struct {
	*httptest.Server
	mu    sync.Mutex
	auths []string
}

func newMini(t *testing.T) *miniProv {
	m := &miniProv{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.auths = append(m.auths, r.Header.Get("Authorization"))
		m.mu.Unlock()
		if r.Method == "GET" {
			io.WriteString(w, `{"data":[{"id":"alpha","context_length":4096},{"id":"beta"}]}`)
			return
		}
		io.WriteString(w, `{"id":"c","choices":[{"index":0,"message":{"role":"assistant","content":"PONG"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	}))
	t.Cleanup(m.Close)
	return m
}

func TestDiscoverTestAndQualifyThroughTheConsole(t *testing.T) {
	a := newLLMAPI(t)
	tok := a.login()
	prov := newMini(t)
	host := strings.TrimPrefix(prov.URL, "http://")
	hostname := strings.Split(host, ":")[0]
	r := a.req("POST", "/api/v1/llm/providers", map[string]any{"id": "local", "kind": "openai", "base_url": prov.URL, "allow_private": true, "key": theKey, "confirm_host": hostname}, tok)
	if r.StatusCode != 201 {
		t.Fatalf("%d %s", r.StatusCode, a.body(r))
	}
	var d map[string]any
	decode(t, a.req("POST", "/api/v1/llm/providers/local/discover", nil, tok), &d)
	if d["found"].(float64) != 2 || d["added"].(float64) != 2 || d["error"] != "" {
		t.Fatalf("%v", d)
	}
	a.reg.SetModelEnabled("local", "alpha", true)
	var tr map[string]any
	resp := a.req("POST", "/api/v1/llm/test", map[string]any{"provider": "local", "model": "alpha"}, tok)
	b := a.body(resp)
	json.Unmarshal([]byte(b), &tr)
	if tr["ok"] != true || tr["tokens_in"].(float64) != 3 {
		t.Fatalf("%s", b)
	}
	prov.mu.Lock()
	if prov.auths[len(prov.auths)-1] != "Bearer "+theKey {
		t.Fatalf("the vault key goes to the provider: %v", prov.auths)
	}
	prov.mu.Unlock()
	if r := a.req("POST", "/api/v1/llm/test", map[string]any{"provider": "local", "model": "ghost"}, tok); r.StatusCode != 404 {
		t.Fatalf("%d", r.StatusCode)
	}
	if r := a.req("POST", "/api/v1/llm/qualify", map[string]any{"provider": "local", "model": "alpha", "long_chars": 3000}, tok); r.StatusCode != 202 {
		t.Fatalf("%d", r.StatusCode)
	}
	var st map[string]any
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		decode(t, a.req("GET", "/api/v1/llm/qualify?provider=local&model=alpha", nil, tok), &st)
		if st["state"] == "done" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if st["state"] != "done" {
		t.Fatalf("%v", st)
	}
	results := st["results"].([]any)
	if len(results) != 8 || results[0].(map[string]any)["capability"] != "plain_chat" || results[0].(map[string]any)["pass"] != true {
		t.Fatalf("%v", results)
	}
	a.body(a.req("GET", "/api/v1/llm/models", nil, tok))
	// usage: names and counts
	var u map[string]any
	decode(t, a.req("GET", "/api/v1/llm/usage?days=1&limit=5", nil, tok), &u)
	if len(u["rows"].([]any)) == 0 || u["totals"] == nil || u["budgets"] == nil {
		t.Fatalf("%v", u)
	}
	// the stored qualification shows in the model list
	var ms []map[string]any
	decode(t, a.req("GET", "/api/v1/llm/models", nil, tok), &ms)
	for _, m := range ms {
		if m["provider"] == "local" && m["model"] == "alpha" && len(m["quals"].([]any)) != 8 {
			t.Fatalf("%v", m["quals"])
		}
	}
}
