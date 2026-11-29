package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// smart is an OpenAI-style server whose abilities can be switched off.
type smart struct {
	*httptest.Server
	mu         sync.Mutex
	weakSchema bool // answers json_schema requests with fenced text
	weakObject bool
	noTools    bool
	weakLong   bool
	list       string // body of GET /models
	listStatus int
	reqs       int
	reflect    string // text a hostile provider puts into error answers
	failStatus int
}

func newSmart(t *testing.T) *smart {
	s := &smart{listStatus: 200}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

var labelRe = regexp.MustCompile(`labelled (\d{4})`)

func (s *smart) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.reqs++
	cfg := struct {
		weakSchema, weakObject, noTools, weakLong bool
		list, reflect                             string
		listStatus, failStatus                    int
	}{s.weakSchema, s.weakObject, s.noTools, s.weakLong, s.list, s.reflect, s.listStatus, s.failStatus}
	s.mu.Unlock()
	if r.Method == http.MethodGet {
		w.WriteHeader(cfg.listStatus)
		io.WriteString(w, cfg.list)
		return
	}
	b, _ := io.ReadAll(r.Body)
	if cfg.failStatus != 0 {
		w.WriteHeader(cfg.failStatus)
		io.WriteString(w, `{"error":{"message":"`+cfg.reflect+`"}}`)
		return
	}
	var req struct {
		Stream         bool              `json:"stream"`
		Messages       []json.RawMessage `json:"messages"`
		Tools          []any             `json:"tools"`
		ResponseFormat *struct {
			Type string `json:"type"`
		} `json:"response_format"`
	}
	json.Unmarshal(b, &req)
	reply := func(content string, calls string) {
		w.Header().Set("Content-Type", "application/json")
		msg := fmt.Sprintf(`{"role":"assistant","content":%s}`, jsonStr(content))
		fin := "stop"
		if calls != "" {
			msg = `{"role":"assistant","content":null,"tool_calls":` + calls + `}`
			fin = "tool_calls"
		}
		fmt.Fprintf(w, `{"id":"c","model":"m","choices":[{"index":0,"message":%s,"finish_reason":%q}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`, msg, fin)
	}
	// the last message decides
	var last struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	if n := len(req.Messages); n > 0 {
		json.Unmarshal(req.Messages[n-1], &last)
	}
	switch {
	case req.Stream:
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"id":"c","choices":[{"index":0,"delta":{"role":"assistant","content":"1 2 3"}}]}`+"\n\n")
		io.WriteString(w, `data: {"id":"c","choices":[{"index":0,"delta":{"content":" 4 5"},"finish_reason":"stop"}]}`+"\n\n")
		io.WriteString(w, `data: {"id":"c","choices":[],"usage":{"prompt_tokens":6,"completion_tokens":5}}`+"\n\ndata: [DONE]\n\n")
	case len(req.Tools) > 0 && last.Role == "tool":
		reply("It is 18 C and clear in Paris.", "")
	case len(req.Tools) > 0 && !cfg.noTools:
		reply("", `[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]`)
	case len(req.Tools) > 0:
		reply("I would check the weather but I cannot call tools.", "")
	case req.ResponseFormat != nil && req.ResponseFormat.Type == "json_schema":
		if cfg.weakSchema {
			reply("```json\n{\"city\":\"Paris\"}\n```", "")
		} else {
			reply(`{"city":"Paris","country":"France","population_millions":2.1,"tags":["capital","river"]}`, "")
		}
	case req.ResponseFormat != nil && req.ResponseFormat.Type == "json_object":
		if cfg.weakObject {
			reply("Sure! {\"ok\": true}", "")
		} else {
			reply(`{"ok":true,"word":"pong"}`, "")
		}
	case strings.Contains(last.Content, "labelled"):
		m := labelRe.FindStringSubmatch(last.Content)
		if cfg.weakLong || m == nil {
			reply("I do not know.", "")
			return
		}
		i := strings.Index(last.Content, "label "+m[1]+" code ")
		line := last.Content[i:]
		reply(strings.Fields(line)[3], "")
	default:
		reply("PONG", "")
	}
}

func jsonStr(s string) string {
	if s == "" {
		return `""`
	}
	b, _ := json.Marshal(s)
	return string(b)
}

func (rg *rig) smartProvider(id, kind string, s *smart) {
	rg.t.Helper()
	rg.provider(id, kind, &fakeProv{Server: s.Server, kind: kind})
	ps, _ := rg.reg.Provider(id)
	ps.RPM, ps.MaxConcurrent = 0, 0
	must(rg.t, rg.reg.PutProvider(ps))
}

func (rg *rig) target(id string) Target {
	p, err := rg.reg.Provider(id)
	must(rg.t, err)
	m, err := rg.reg.Model(id, "m-"+id)
	must(rg.t, err)
	return Target{Provider: p, Model: m}
}

func byCap(rs []QualResult) map[string]QualResult {
	m := map[string]QualResult{}
	for _, r := range rs {
		m[r.Capability] = r
	}
	return m
}

func TestQualifyPassesAGoodModelAndStoresTheVerdicts(t *testing.T) {
	rg := newRig(t)
	s := newSmart(t)
	rg.smartProvider("good", "openai", s)
	rg.start()
	res := rg.c.Qualify(context.Background(), rg.target("good"), QualifyOptions{LongChars: 6000}, nil)
	got := byCap(res)
	for _, cap := range []string{CapPlain, CapJSONSchema, CapJSONObject, CapToolForced, CapToolAuto, CapStreaming, CapLongContext, CapRateLimit} {
		if r, ok := got[cap]; !ok || !r.Pass {
			t.Errorf("%s: %+v", cap, r)
		}
	}
	quals, _ := rg.reg.Quals("good", "m-good")
	if len(quals) != 8 {
		t.Fatalf("stored: %+v", quals)
	}
	for role := range RoleNeeds {
		if miss := Missing(role, quals); len(miss) != 0 {
			t.Errorf("%s still missing %v", role, miss)
		}
	}
}

func TestQualifyFindsWhatAWeakModelCannotDoAndNeverQuotesIt(t *testing.T) {
	rg := newRig(t)
	s := newSmart(t)
	s.weakSchema, s.noTools, s.weakLong = true, true, true
	rg.smartProvider("weak", "openai", s)
	rg.start()
	res := rg.c.Qualify(context.Background(), rg.target("weak"), QualifyOptions{LongChars: 6000}, nil)
	got := byCap(res)
	if !got[CapPlain].Pass || !got[CapJSONObject].Pass || !got[CapStreaming].Pass {
		t.Fatalf("%+v", got)
	}
	for _, cap := range []string{CapJSONSchema, CapToolForced, CapToolAuto, CapLongContext} {
		if got[cap].Pass || got[cap].Detail == "" {
			t.Errorf("%s must fail with a reason: %+v", cap, got[cap])
		}
	}
	quals, _ := rg.reg.Quals("weak", "m-weak")
	if miss := Missing("hindsight-reflect", quals); len(miss) != 2 {
		t.Fatalf("reflect needs both tool modes: %v", miss)
	}
	if miss := Missing("hindsight-retain", quals); len(miss) != 0 {
		t.Fatalf("retain accepts json_object when json_schema fails: %v", miss)
	}
	// both structured modes failing blocks retain and consolidate
	s.mu.Lock()
	s.weakObject = true
	s.mu.Unlock()
	rg.c.Qualify(context.Background(), rg.target("weak"), QualifyOptions{Only: []string{CapJSONObject}}, nil)
	quals, _ = rg.reg.Quals("weak", "m-weak")
	if miss := Missing("hindsight-retain", quals); len(miss) != 1 || miss[0] != "json_schema|json_object" {
		t.Fatalf("%v", miss)
	}
	for _, r := range res {
		if strings.Contains(r.Detail, "capital") || strings.Contains(r.Detail, "PONG") || strings.Contains(r.Detail, "K0000") {
			t.Fatalf("a verdict must not quote an answer: %q", r.Detail)
		}
	}
}

func TestProviderTextAndKeysNeverReachVerdictsOrTests(t *testing.T) {
	rg := newRig(t)
	s := newSmart(t)
	s.failStatus, s.reflect = 400, "bad key secret-GOOD_KEY and SECRET-REFLECT"
	rg.smartProvider("evil", "openai", s)
	rg.keyFn = func(n, p, h string) (string, error) { return "secret-GOOD_KEY", nil }
	rg.start()
	tr := rg.c.TestTarget(context.Background(), rg.target("evil"))
	if tr.OK || strings.Contains(tr.Error, "REFLECT") || strings.Contains(tr.Error, "secret-") || tr.Error == "" {
		t.Fatalf("%+v", tr)
	}
	for _, r := range rg.c.Qualify(context.Background(), rg.target("evil"), QualifyOptions{LongChars: 3000}, nil) {
		if strings.Contains(r.Detail, "REFLECT") || strings.Contains(r.Detail, "secret-") {
			t.Fatalf("%+v", r)
		}
	}
	for _, u := range rg.usage() {
		if strings.Contains(fmt.Sprint(u), "REFLECT") || strings.Contains(fmt.Sprint(u), "secret-") {
			t.Fatalf("%+v", u)
		}
	}
	// the fixed ping works against a healthy provider and reports token counts
	s.mu.Lock()
	s.failStatus = 0
	s.mu.Unlock()
	tr = rg.c.TestTarget(context.Background(), rg.target("evil"))
	if !tr.OK || tr.TokensIn == nil || *tr.TokensIn != 10 {
		t.Fatalf("%+v", tr)
	}
}

func TestDiscoverStoresDisabledUnpricedModelsAndBoundsTheAnswer(t *testing.T) {
	rg := newRig(t)
	s := newSmart(t)
	s.list = `{"object":"list","data":[{"id":"models/gemini-3.8-flash","context_length":1000000},{"id":"meta/llama-3.3-70b-instruct"},{"id":"bad id with spaces"},{"id":"m-keep"},{"id":"m-keep"},{"id":"x\u0000y"}]}`
	rg.smartProvider("disc", "openai", s)
	must(t, rg.reg.PutModel(Model{ProviderID: "disc", ModelID: "m-keep", Enabled: true, Available: true, PriceKnown: true, PriceInMicro: 5, PriceOutMicro: 6}))
	rg.start()
	r := rg.c.Discover(context.Background(), "disc")
	if r.Error != "" || r.Found != 3 || r.Added != 2 || r.Skipped != 2 {
		t.Fatalf("%+v", r)
	}
	ms, _ := rg.reg.Models("disc")
	got := map[string]Model{}
	for _, m := range ms {
		got[m.ModelID] = m
	}
	g := got["gemini-3.8-flash"]
	if g.Enabled || g.PriceKnown || g.Source != "discovered" || g.Context != 1000000 {
		t.Fatalf("a discovered model starts disabled, with an unknown price: %+v", g)
	}
	if k := got["m-keep"]; !k.Enabled || !k.PriceKnown || k.PriceInMicro != 5 {
		t.Fatalf("an existing model keeps its flags and price: %+v", k)
	}
	// error mapping, in fixed words
	s.mu.Lock()
	s.listStatus, s.list = 401, `{"error":"bad key secret-GOOD_KEY"}`
	s.mu.Unlock()
	if r := rg.c.Discover(context.Background(), "disc"); r.Error != "provider rejected the key" {
		t.Fatalf("%+v", r)
	}
	s.mu.Lock()
	s.listStatus = 404
	s.mu.Unlock()
	if r := rg.c.Discover(context.Background(), "disc"); !strings.Contains(r.Error, "add models by hand") {
		t.Fatalf("%+v", r)
	}
	s.mu.Lock()
	s.listStatus, s.list = 200, `{"data":[`+strings.Repeat(`{"id":"aaaa"},`, 400000)+`{"id":"z"}]}`
	s.mu.Unlock()
	if r := rg.c.Discover(context.Background(), "disc"); r.Error == "" {
		t.Fatalf("an oversized list must be refused: %+v", r)
	}
	if r := rg.c.Discover(context.Background(), "ghost"); r.Error != "unknown provider" {
		t.Fatalf("%+v", r)
	}
}

func TestDiscoverFollowsOnlyCursorsAndNeverAnAnswerSuppliedURL(t *testing.T) {
	rg := newRig(t)
	other := newSmart(t) // must never be contacted
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.RequestURI())
		mu.Unlock()
		if r.URL.Query().Get("after_id") == "" {
			fmt.Fprintf(w, `{"data":[{"id":"claude-a"}],"has_more":true,"last_id":"claude-a","next":%q}`, other.URL+"/steal")
			return
		}
		io.WriteString(w, `{"data":[{"id":"claude-b"}],"has_more":false,"last_id":"claude-b"}`)
	}))
	defer srv.Close()
	rg.provider("anth", "anthropic", &fakeProv{Server: srv, kind: "anthropic"})
	rg.start()
	r := rg.c.Discover(context.Background(), "anth")
	if r.Error != "" || r.Found != 2 {
		t.Fatalf("%+v", r)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 2 || !strings.Contains(queries[0], "/v1/models?limit=1000") || !strings.Contains(queries[1], "after_id=claude-a") {
		t.Fatalf("%v", queries)
	}
	other.mu.Lock()
	defer other.mu.Unlock()
	if other.reqs != 0 {
		t.Fatal("a URL supplied by an answer must never be requested")
	}
}
