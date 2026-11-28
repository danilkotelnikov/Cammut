package llm

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cammut/internal/store"
)

func TestRevisionIsSharedByEveryProcessUsingTheDatabase(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "r.db"))
	must(t, err)
	defer st.Close()
	a, b := NewRegistry(st.DB()), NewRegistry(st.DB())
	must(t, a.Seed(context.Background()))
	before := b.Revision()
	must(t, a.PutProvider(Provider{ID: "fresh", Label: "f", Kind: "openai", BaseURL: "https://api.example.com/v1", Enabled: true}))
	if b.Revision() == before {
		t.Fatal("a change written through one registry (the CLI) must change the revision every other process sees (the server)")
	}
}

func TestCLIAddedProviderReachesARunningClientWithoutARestart(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{})
	rg.provider("p1", "openai", p1)
	rg.role("scribe", 2, 0, 0, "p1")
	rg.start()
	res, err := rg.do("role:scribe", chatBody)
	must(t, err)
	readAll(t, res)
	// another process (the CLI) adds a provider and puts it in the chain: same database, a second registry
	other := NewRegistry(rg.reg.DB())
	p2 := newProv(t, "openai", responder{text: "from-two"})
	rg.net.add("p2.internal", p2.Server)
	must(t, other.PutProvider(Provider{ID: "p2", Label: "p2", Kind: "openai", BaseURL: "http://p2.internal:8081", SecretName: "P2_KEY", Enabled: true, AllowPrivate: true}))
	must(t, other.PutModel(Model{ProviderID: "p2", ModelID: "m-p2", Enabled: true, Available: true, PriceKnown: true}))
	must(t, other.PutRole(Role{Role: "scribe", Chain: []Ref{{"p2", "m-p2"}}, MaxConcurrent: 2, DefaultMaxTokens: 64, MaxOutputTokens: 64}))
	res, err = rg.do("role:scribe", chatBody)
	if err != nil || res.Target.Provider.ID != "p2" || !strings.Contains(readAll(t, res), "from-two") {
		t.Fatalf("the running client must allow the new origin: %+v %v", res, err)
	}
}

func TestQualificationsDoNotSurviveAChangeOfEndpointDeletionOrProfile(t *testing.T) {
	r := newReg(t)
	pr := Provider{ID: "q", Label: "q", Kind: "openai", BaseURL: "https://api.one.example/v1", SecretName: "Q_KEY", Enabled: true, RPM: 30, MaxConcurrent: 2}
	must(t, r.PutProvider(pr))
	must(t, r.PutModel(Model{ProviderID: "q", ModelID: "m", Enabled: true, Available: true}))
	pass := func() {
		must(t, r.SetQual(Qual{ProviderID: "q", ModelID: "m", Capability: CapPlain, Pass: true}))
		if qs, _ := r.Quals("q", "m"); len(qs) != 1 {
			t.Fatal("setup")
		}
	}
	count := func() int { qs, _ := r.Quals("q", "m"); return len(qs) }
	pass()
	pr.Label, pr.RPM = "renamed", 10 // limits and labels are not the endpoint
	must(t, r.PutProvider(pr))
	if count() != 1 {
		t.Fatal("a limit change keeps the verdicts")
	}
	pr.BaseURL = "https://api.two.example/v1"
	must(t, r.PutProvider(pr))
	if count() != 0 {
		t.Fatal("another endpoint is another service: old verdicts must go")
	}
	pass()
	pr.Profile = Profile{DropSampling: true}
	must(t, r.PutProvider(pr))
	if count() != 0 {
		t.Fatal("a profile change alters what is sent: re-qualify")
	}
	pass()
	must(t, r.PutModel(Model{ProviderID: "q", ModelID: "m", Enabled: true, Available: true, Profile: Profile{StripReasoningEffort: true}}))
	if count() != 0 {
		t.Fatal("a model profile change clears the model's verdicts")
	}
	pass()
	must(t, r.DeleteProvider("q"))
	must(t, r.PutProvider(pr))
	must(t, r.PutModel(Model{ProviderID: "q", ModelID: "m", Enabled: true, Available: true}))
	if count() != 0 {
		t.Fatal("a re-created provider id must not inherit the old verdicts")
	}
}

func TestAccountingTroubleExpiresSoABudgetedRoleRecoversOnItsOwn(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{usage: [2]int{1, 1}})
	rg.provider("p1", "openai", p1)
	rg.role("scribe", 2, 0, 1_000_000, "p1")
	rg.start()
	rg.mu.Lock()
	rg.sinkErr = errors.New("disk full")
	rg.mu.Unlock()
	res, err := rg.do("role:scribe", chatBody)
	must(t, err)
	readAll(t, res)
	if _, err := rg.do("role:scribe", chatBody); err == nil {
		t.Fatal("degraded: refused")
	}
	rg.mu.Lock()
	rg.sinkErr = nil
	rg.clock = rg.clock.Add(time.Minute)
	rg.mu.Unlock()
	res, err = rg.do("role:scribe", chatBody)
	if err != nil {
		t.Fatalf("after the hold-off a budgeted call is let through as a trial, and its row clears the flag: %v", err)
	}
	readAll(t, res)
	if _, err := rg.do("role:scribe", chatBody); err != nil {
		t.Fatalf("recovered: %v", err)
	}
}

func TestDirectCallsAreBoundedByTheDirectRole(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{usage: [2]int{10, 10}})
	rg.provider("p1", "openai", p1)
	// a budget that covers only one call's worst case
	must(t, rg.reg.PutRole(Role{Role: "direct", MaxConcurrent: 1, RPM: 0, DailyBudgetMicro: 200, DefaultMaxTokens: 64, MaxOutputTokens: 64}))
	rg.start()
	ok, over := 0, 0
	for i := 0; i < 6; i++ {
		res, err := rg.do("p1/m-p1", []byte(`{"model":"x","messages":[{"role":"user","content":"hi"}]}`))
		if err == nil {
			readAll(t, res)
			ok++
			continue
		}
		asCallErr(t, err, "budget_exceeded")
		over++
	}
	if ok == 0 || over == 0 {
		t.Fatalf("a token that may only name a provider must still hit a daily cap: ok=%d over=%d", ok, over)
	}
}

func TestProviderTextLeaksNeitherPartialKeysNorOddStatuses(t *testing.T) {
	rg := newRig(t)
	s := newSmart(t)
	s.failStatus, s.reflect = 400, "Incorrect API key provided: ****ABCDEFGH1234 and sk-LONGSECRET"
	rg.smartProvider("evil", "openai", s)
	rg.keyFn = func(n, p, h string) (string, error) { return "sk-LONGSECRET-ABCDEFGH1234", nil }
	rg.role("scribe", 1, 0, 0, "evil")
	rg.start()
	_, err := rg.do("role:scribe", chatBody)
	ce := asCallErr(t, err, "bad_request")
	if strings.Contains(string(ce.Upstream), "ABCDEFGH1234") || strings.Contains(string(ce.Upstream), "LONGSECRET") || strings.Contains(string(ce.Upstream), "sk-LON") {
		t.Fatalf("partial key text: %q", ce.Upstream)
	}
	// 3xx and 501 are provider faults, not the caller's problem to read
	for _, st := range []int{302, 501, 505} {
		s.mu.Lock()
		s.failStatus = st
		s.mu.Unlock()
		_, err := rg.do("role:scribe", chatBody)
		asCallErr(t, err, "unavailable")
	}
}

func TestAnEventMadeOfManySmallLinesIsBoundedToo(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("event: message_start\n")
	for i := 0; i < 40000; i++ { // never a blank line: more than 1 MiB in one event
		sb.WriteString("data: " + strings.Repeat("x", 24) + "\n")
	}
	var out bytes.Buffer
	_, err := AnthStreamToOpenAI(strings.NewReader(sb.String()), &out, "m", false)
	if !errors.Is(err, ErrStreamProtocol) {
		t.Fatalf("an unbounded event must end the stream: %v", err)
	}
}

func TestAToolCallWithoutArgumentFragmentsStreamsAnEmptyObject(t *testing.T) {
	in := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_9\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"t1\",\"name\":\"noargs\",\"input\":{}}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":3}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	var out bytes.Buffer
	if _, err := AnthStreamToOpenAI(strings.NewReader(in), &out, "role:scribe", false); err != nil {
		t.Fatal(err)
	}
	a := accumulate(t, sseData(t, out.String()))
	if c := a.calls[0]; c == nil || c[2] != "{}" {
		t.Fatalf("arguments must parse as JSON: %v", a.calls)
	}
}

func TestStructuredAnswersWithStrayClosersAreRefused(t *testing.T) {
	for _, bad := range []string{`{"a":1}}`, `{"a":1}]`, `{"a":1} {"b":2}`, `{"a":1},`} {
		if ValidateJSONText(nil, bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if ValidateJSONText(nil, " {\"a\":1}\n") != nil {
		t.Error("surrounding whitespace is fine")
	}
}
