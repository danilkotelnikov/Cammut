package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cammut/internal/netguard"
)

// ---- a fake network: distinct DNS names, an injected resolver and an injected validated dialer ----

type fakeNet struct {
	mu    sync.Mutex
	ips   map[string]string // host -> ip
	addrs map[string]string // ip:8081 -> real listener
	fail  map[string]error  // host -> dial error
	next  int
}

func newFakeNet() *fakeNet {
	return &fakeNet{ips: map[string]string{}, addrs: map[string]string{}, fail: map[string]error{}, next: 1}
}

func (n *fakeNet) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	ip, ok := n.ips[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
}

func (n *fakeNet) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	n.mu.Lock()
	target := n.addrs[addr]
	var ferr error
	for host, ip := range n.ips {
		if strings.HasPrefix(addr, ip+":") {
			ferr = n.fail[host]
		}
	}
	n.mu.Unlock()
	if ferr != nil {
		return nil, ferr
	}
	if target == "" {
		return nil, errors.New("fake net: nowhere to go: " + addr)
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", target)
}

func (n *fakeNet) tune(cfg *netguard.Config) { cfg.Resolver, cfg.Dial = n, n.dial }

func (n *fakeNet) add(host string, srv *httptest.Server) {
	n.mu.Lock()
	defer n.mu.Unlock()
	ip := fmt.Sprintf("10.9.0.%d", n.next)
	n.next++
	n.ips[host] = ip
	n.addrs[ip+":8081"] = srv.Listener.Addr().String()
}

// ---- a fake provider ----

type responder struct {
	statuses      []int         // consumed one per call; afterwards 200
	retryAfter    string        // header on a non-200 answer
	hold          time.Duration // sleep before answering
	usage         [2]int
	noUsage       bool
	text          string
	streamThenDie bool
	stream        bool
	reflectKey    bool // 400 answers echo the Authorization header
	hang          time.Duration
	tool          bool
}

type fakeProv struct {
	*httptest.Server
	kind string
	mu   sync.Mutex
	r    responder
	n    int
	in   int
	maxN int
	last http.Header
	body []byte
}

func newProv(t *testing.T, kind string, r responder) *fakeProv {
	t.Helper()
	f := &fakeProv{kind: kind, r: r}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeProv) set(r responder) { f.mu.Lock(); f.r = r; f.mu.Unlock() }
func (f *fakeProv) calls() int      { f.mu.Lock(); defer f.mu.Unlock(); return f.n }
func (f *fakeProv) maxInFlight() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxN
}
func (f *fakeProv) header(k string) string { f.mu.Lock(); defer f.mu.Unlock(); return f.last.Get(k) }
func (f *fakeProv) lastBody() string       { f.mu.Lock(); defer f.mu.Unlock(); return string(f.body) }

func (f *fakeProv) serve(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	f.n++
	f.in++
	if f.in > f.maxN {
		f.maxN = f.in
	}
	f.last, f.body = req.Header.Clone(), body
	r := f.r
	status := 200
	if len(f.r.statuses) > 0 {
		status, f.r.statuses = f.r.statuses[0], f.r.statuses[1:]
	}
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.in--; f.mu.Unlock() }()
	if r.hang > 0 {
		select {
		case <-time.After(r.hang):
		case <-req.Context().Done():
		}
		return
	}
	if r.hold > 0 {
		time.Sleep(r.hold)
	}
	if status != 200 {
		if r.retryAfter != "" {
			w.Header().Set("Retry-After", r.retryAfter)
		}
		w.WriteHeader(status)
		msg := "overloaded"
		if r.reflectKey {
			msg = "bad auth " + req.Header.Get("Authorization") + req.Header.Get("x-api-key")
		}
		io.WriteString(w, `{"error":{"message":"`+msg+`"}}`)
		return
	}
	var asked struct {
		Stream bool `json:"stream"`
	}
	json.Unmarshal(body, &asked)
	if asked.Stream {
		f.serveStream(w, r)
		return
	}
	text := r.text
	if text == "" {
		text = "ok"
	}
	w.Header().Set("Content-Type", "application/json")
	if f.kind == "anthropic" {
		usage := ""
		if !r.noUsage {
			usage = fmt.Sprintf(`,"usage":{"input_tokens":%d,"output_tokens":%d}`, r.usage[0], r.usage[1])
		}
		fmt.Fprintf(w, `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":%q}],"stop_reason":"end_turn"%s}`, text, usage)
		return
	}
	usage := ""
	if !r.noUsage {
		usage = fmt.Sprintf(`,"usage":{"prompt_tokens":%d,"completion_tokens":%d}`, r.usage[0], r.usage[1])
	}
	fmt.Fprintf(w, `{"id":"c1","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]%s}`, text, usage)
}

func (f *fakeProv) serveStream(w http.ResponseWriter, r responder) {
	w.Header().Set("Content-Type", "text/event-stream")
	fl := w.(http.Flusher)
	send := func(s string) { io.WriteString(w, s); fl.Flush() }
	if f.kind == "anthropic" {
		send("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":7,\"output_tokens\":1}}}\n\n")
		send("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		send("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hel\"}}\n\n")
		if r.streamThenDie {
			return
		}
		send("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"lo\"}}\n\n")
		send("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n")
		send("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		return
	}
	send(`data: {"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","content":"Hel"}}]}` + "\n\n")
	if r.streamThenDie {
		return
	}
	send(`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"lo"}}]}` + "\n\n")
	send(`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n")
	send(`data: {"id":"c1","choices":[],"usage":{"prompt_tokens":7,"completion_tokens":2}}` + "\n\n")
	send("data: [DONE]\n\n")
}

// ---- the rig ----

type rig struct {
	t       *testing.T
	reg     *Registry
	net     *fakeNet
	c       *Client
	mu      sync.Mutex
	rows    []UsageRow
	sleep   []time.Duration
	clock   time.Time
	keyFn   func(name, purpose, host string) (string, error)
	seen    [][3]string
	sinkErr error
}

func newRig(t *testing.T) *rig {
	t.Helper()
	rg := &rig{t: t, reg: newReg(t), net: newFakeNet(), clock: time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)}
	rg.keyFn = func(n, p, h string) (string, error) { return "secret-" + n, nil }
	return rg
}

func (rg *rig) now() time.Time { rg.mu.Lock(); defer rg.mu.Unlock(); return rg.clock }

func (rg *rig) provider(id, kind string, f *fakeProv) {
	rg.t.Helper()
	host := id + ".internal"
	rg.net.add(host, f.Server)
	must(rg.t, rg.reg.PutProvider(Provider{ID: id, Label: id, Kind: kind, BaseURL: "http://" + host + ":8081", SecretName: strings.ToUpper(id) + "_KEY", Enabled: true, AllowPrivate: true, RPM: 0, MaxConcurrent: 0}))
	must(rg.t, rg.reg.PutModel(Model{ProviderID: id, ModelID: "m-" + id, Enabled: true, Available: true, PriceKnown: true, PriceInMicro: 1_000_000, PriceOutMicro: 2_000_000}))
}

func (rg *rig) role(name string, conc, rpm int, budget int64, chain ...string) {
	rg.t.Helper()
	var refs []Ref
	for _, id := range chain {
		refs = append(refs, Ref{id, "m-" + id})
	}
	must(rg.t, rg.reg.PutRole(Role{Role: name, Chain: refs, MaxConcurrent: conc, RPM: rpm, DailyBudgetMicro: budget, DefaultMaxTokens: 64, MaxOutputTokens: 64}))
}

func (rg *rig) start() *Client {
	rg.t.Helper()
	c, err := NewClient(Options{Registry: rg.reg, Now: rg.now, GuardTune: rg.net.tune,
		SecretFor: func(n, p, h string) (string, error) {
			rg.mu.Lock()
			rg.seen = append(rg.seen, [3]string{n, p, h})
			fn := rg.keyFn
			rg.mu.Unlock()
			return fn(n, p, h)
		},
		Usage: func(u UsageRow) error {
			rg.mu.Lock()
			defer rg.mu.Unlock()
			if rg.sinkErr != nil {
				return rg.sinkErr
			}
			rg.rows = append(rg.rows, u)
			return nil
		},
		Sleep: func(_ context.Context, d time.Duration) error {
			rg.mu.Lock()
			rg.sleep = append(rg.sleep, d)
			rg.clock = rg.clock.Add(d) // the fake clock moves when the client sleeps
			rg.mu.Unlock()
			return nil
		},
		Jitter: func() time.Duration { return time.Millisecond },
	})
	must(rg.t, err)
	rg.c = c
	return c
}

func (rg *rig) usage() []UsageRow {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return append([]UsageRow(nil), rg.rows...)
}

var chatBody = []byte(`{"model":"role:scribe","messages":[{"role":"user","content":"hi"}]}`)

func (rg *rig) do(spec string, body []byte) (*Result, error) {
	return rg.c.Do(context.Background(), Call{Spec: spec, Proto: "openai", Body: body, Caller: "tester", TokenID: 7})
}

func readAll(t *testing.T, r *Result) string {
	t.Helper()
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	return string(b)
}

func asCallErr(t *testing.T, err error, kind string) *CallError {
	t.Helper()
	var ce *CallError
	if !errors.As(err, &ce) || ce.Kind != kind {
		t.Fatalf("want CallError %s, got %v", kind, err)
	}
	return ce
}

// ---- tests ----

func TestRetryOnRateLimitThenFallbackWithTranslation(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{statuses: []int{429}, retryAfter: "2"})
	p2 := newProv(t, "anthropic", responder{usage: [2]int{5, 3}})
	rg.provider("p1", "openai", p1)
	rg.provider("p2", "anthropic", p2)
	rg.role("scribe", 2, 600, 0, "p1", "p2")
	rg.start()
	res, err := rg.do("role:scribe", chatBody)
	if err != nil || res.Target.Provider.ID != "p1" || res.Translated {
		t.Fatalf("a retry on 429 stays on the primary: %+v %v", res, err)
	}
	readAll(t, res)
	if p1.calls() != 2 || p1.header("Authorization") != "Bearer secret-P1_KEY" {
		t.Fatalf("calls=%d auth=%q", p1.calls(), p1.header("Authorization"))
	}
	if len(rg.sleep) != 1 || rg.sleep[0] != 2*time.Second {
		t.Fatalf("Retry-After must be honoured: %v", rg.sleep)
	}
	rows := rg.usage()
	if len(rows) != 2 || rows[0].OK || rows[0].ErrKind != "rate_limited" || !rows[1].OK || rows[1].Attempt != 2 || rows[0].RequestID != rows[1].RequestID {
		t.Fatalf("one row per real attempt, same request id: %+v", rows)
	}
	if rows[1].Role != "scribe" || rows[1].TokenID != 7 || rows[1].Caller != "tester" {
		t.Fatalf("%+v", rows[1])
	}
	// the primary keeps failing: the chain moves on, translating into the Anthropic dialect
	p1.set(responder{statuses: []int{500, 500, 500, 500, 500, 500}})
	res, err = rg.do("role:scribe", chatBody)
	if err != nil || res.Target.Provider.ID != "p2" || !res.Translated {
		t.Fatalf("%+v %v", res, err)
	}
	out := readAll(t, res)
	if !strings.Contains(out, `"object":"chat.completion"`) || p2.header("x-api-key") != "secret-P2_KEY" || p2.header("anthropic-version") == "" {
		t.Fatalf("%s %v", out, p2.header("x-api-key"))
	}
	var sent map[string]any
	json.Unmarshal([]byte(p2.lastBody()), &sent)
	if sent["model"] != "m-p2" || sent["max_tokens"].(float64) != 64 {
		t.Fatalf("the provider's own model id and the role's default tokens: %v", sent)
	}
}

func TestBudgetIsReservedAtomicallyBeforeDispatch(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{hold: 1200 * time.Millisecond, usage: [2]int{10, 10}})
	rg.provider("p1", "openai", p1)
	// one call can cost up to ceil(est_in) + 64*2 = ~150 micro-dollars; the budget fits three reservations, not four
	rg.role("scribe", 16, 0, 500, "p1")
	rg.start()
	var wg sync.WaitGroup
	start := make(chan struct{})
	var ok, over atomic.Int64
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := rg.do("role:scribe", chatBody)
			switch {
			case err == nil:
				readAll(t, res)
				ok.Add(1)
			case errors.As(err, new(*CallError)) && err.(*CallError).Kind == "budget_exceeded":
				over.Add(1)
			default:
				t.Errorf("%v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if ok.Load() != 3 || over.Load() != 5 || p1.calls() != 3 {
		t.Fatalf("admission must be atomic: ok=%d over=%d provider calls=%d", ok.Load(), over.Load(), p1.calls())
	}
	committed, reserved, _ := rg.c.Ledger().Spent("scribe")
	if reserved != 0 || committed != 3*30 {
		t.Fatalf("settled by real usage (10*1 + 10*2 = 30 each): committed=%d reserved=%d", committed, reserved)
	}
	// midnight rollover: the next UTC day starts from zero
	rg.mu.Lock()
	rg.clock = rg.clock.Add(24 * time.Hour)
	rg.mu.Unlock()
	if c, _, _ := rg.c.Ledger().Spent("scribe"); c != 0 {
		t.Fatalf("new day: %d", c)
	}
	// restart: a hold left by a crashed process is charged in full
	rv, err := rg.c.Ledger().Reserve("scribe", 200, 500)
	if err != nil || !rv.held {
		t.Fatal(err)
	}
	rg.start()
	if c, r, _ := rg.c.Ledger().Spent("scribe"); c != 200 || r != 0 {
		t.Fatalf("stale hold after restart: committed=%d reserved=%d", c, r)
	}
}

func TestUnknownPriceAndUnknownUsageAreNeverFree(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{noUsage: true})
	rg.provider("p1", "openai", p1)
	must(t, rg.reg.PutModel(Model{ProviderID: "p1", ModelID: "m-p1", Enabled: true, Available: true})) // price unknown
	rg.role("scribe", 2, 0, 1_000_000, "p1")
	rg.start()
	res, err := rg.do("role:scribe", chatBody)
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, res)
	rows := rg.usage()
	if rows[0].CostMicro != nil || rows[0].PromptTokens != nil || rows[0].UsageStatus != "missing" {
		t.Fatalf("unknown stays unknown, not zero: %+v", rows[0])
	}
	committed, _, _ := rg.c.Ledger().Spent("scribe")
	if committed == 0 {
		t.Fatal("a call with unknown price and usage must still count against the budget (conservative reservation)")
	}
}

func TestAccountingFailureRefusesBudgetedCallsInsteadOfRunningThemUnmetered(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{usage: [2]int{1, 1}})
	rg.provider("p1", "openai", p1)
	rg.role("scribe", 2, 0, 1_000_000, "p1")
	rg.start()
	rg.mu.Lock()
	rg.sinkErr = errors.New("disk full")
	rg.mu.Unlock()
	res, err := rg.do("role:scribe", chatBody)
	if err != nil {
		t.Fatalf("the answer already exists and is delivered: %v", err)
	}
	readAll(t, res)
	_, err = rg.do("role:scribe", chatBody)
	asCallErr(t, err, "accounting")
	if p1.calls() != 1 {
		t.Fatalf("the second call must not reach the provider: %d", p1.calls())
	}
	rg.mu.Lock()
	rg.sinkErr = nil
	rg.mu.Unlock()
	rg.mu.Lock()
	rg.clock = rg.clock.Add(time.Minute) // the hold-off passes; a trial call may go through
	rg.mu.Unlock()
	if res, err = rg.do("role:scribe", chatBody); err != nil {
		t.Fatal(err)
	}
	readAll(t, res)
}

func TestRoleAndProviderConcurrencyAreEnforcedAcrossRoles(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{hold: 150 * time.Millisecond})
	rg.provider("p1", "openai", p1)
	rg.role("scribe", 2, 0, 0, "p1")
	rg.role("judge", 2, 0, 0, "p1")
	rg.start()
	run := func(role string, n int) {
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := rg.do("role:"+role, chatBody)
				if err == nil {
					readAll(t, res)
				}
			}()
		}
		wg.Wait()
	}
	run("scribe", 6)
	if p1.maxInFlight() != 2 {
		t.Fatalf("role limit 2: %d", p1.maxInFlight())
	}
	// the provider's own limit protects the shared credential from two roles at once
	pr, _ := rg.reg.Provider("p1")
	pr.MaxConcurrent = 1
	must(t, rg.reg.PutProvider(pr))
	p1.mu.Lock()
	p1.maxN = 0
	p1.mu.Unlock()
	var wg sync.WaitGroup
	for _, role := range []string{"scribe", "judge"} {
		wg.Add(1)
		go func() { defer wg.Done(); run(role, 3) }()
	}
	wg.Wait()
	if p1.maxInFlight() != 1 {
		t.Fatalf("provider limit 1 across roles: %d", p1.maxInFlight())
	}
}

func TestProviderRPMWindowWaitsAndRetryAfterPausesIt(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{})
	p2 := newProv(t, "openai", responder{})
	rg.provider("p1", "openai", p1)
	rg.provider("p2", "openai", p2)
	pr, _ := rg.reg.Provider("p1")
	pr.RPM = 2
	must(t, rg.reg.PutProvider(pr))
	rg.role("scribe", 4, 0, 0, "p1", "p2")
	rg.start()
	for i := 0; i < 2; i++ {
		res, err := rg.do("role:scribe", chatBody)
		if err != nil {
			t.Fatal(err)
		}
		readAll(t, res)
	}
	// the third request within the minute must wait for the window: the (fake) clock never moves, so it gives up
	_, err := rg.do("role:scribe", chatBody)
	if err == nil {
		t.Fatal("a third request in the same minute must not pass the 2 rpm window")
	}
	asCallErr(t, err, "busy")
	if p1.calls() != 2 {
		t.Fatalf("calls: %d", p1.calls())
	}
	// a long Retry-After pauses the provider and moves on instead of sleeping
	rg2 := newRig(t)
	q1 := newProv(t, "openai", responder{statuses: []int{429}, retryAfter: "100"})
	q2 := newProv(t, "openai", responder{})
	rg2.provider("q1", "openai", q1)
	rg2.provider("q2", "openai", q2)
	rg2.role("scribe", 4, 0, 0, "q1", "q2")
	rg2.start()
	res, err := rg2.do("role:scribe", chatBody)
	if err != nil || res.Target.Provider.ID != "q2" {
		t.Fatalf("%+v %v", res, err)
	}
	readAll(t, res)
	if len(rg2.sleep) != 0 {
		t.Fatalf("no sleep for a 100 s Retry-After: %v", rg2.sleep)
	}
}

func TestSecretsGoOnlyToTheirHostAndNeverIntoErrors(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{})
	p2 := newProv(t, "openai", responder{reflectKey: true, statuses: []int{400}})
	rg.provider("p1", "openai", p1)
	rg.provider("p2", "openai", p2)
	rg.role("scribe", 2, 0, 0, "p1", "p2")
	rg.keyFn = func(n, p, h string) (string, error) {
		if h == "p1.internal" {
			return "", ErrKeyNotAllowed
		}
		return "secret-" + n, nil
	}
	rg.start()
	// p1's key is not allowed for its host: the target is skipped, no request leaves for it
	_, err := rg.do("role:scribe", chatBody)
	ce := asCallErr(t, err, "bad_request")
	if p1.calls() != 0 {
		t.Fatalf("a forbidden key must not cause a request: %d", p1.calls())
	}
	if strings.Contains(string(ce.Upstream), "secret-P2_KEY") || !strings.Contains(string(ce.Upstream), "[redacted]") || strings.Contains(ce.Message, "secret-") {
		t.Fatalf("a provider that reflects the key must not leak it: %q / %q", ce.Upstream, ce.Message)
	}
	rows := rg.usage()
	if rows[0].Provider != "p1" || rows[0].ErrKind != "secret_not_allowed" {
		t.Fatalf("%+v", rows)
	}
	for _, s := range rg.seen {
		if s[1] != "llm-provider-key" || !strings.HasSuffix(s[2], ".internal") || strings.Contains(s[2], ":") {
			t.Fatalf("SecretFor must get the purpose and the bare host of the base URL: %v", s)
		}
	}
	for _, r := range rows {
		if strings.Contains(fmt.Sprint(r), "secret-") {
			t.Fatalf("usage row mentions a key: %+v", r)
		}
	}
	// a missing key is reported as such
	rg.keyFn = func(string, string, string) (string, error) { return "", ErrNoKey }
	rg.c.syncPolicy(true)
	_, err = rg.do("role:scribe", chatBody)
	asCallErr(t, err, "unavailable")
	if got := rg.usage(); got[len(got)-1].ErrKind != "no_key" {
		t.Fatalf("%+v", got[len(got)-1])
	}
}

func TestSendButNoAnswerIsIndeterminateNeverReplayedByDefault(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{hang: 3 * time.Second})
	p2 := newProv(t, "openai", responder{})
	rg.provider("p1", "openai", p1)
	rg.provider("p2", "openai", p2)
	rg.role("scribe", 2, 0, 1_000_000, "p1", "p2")
	rg.start()
	short := netguard.Timeouts{Connect: time.Second, TLSHandshake: time.Second, ResponseHeader: 200 * time.Millisecond, StreamIdle: time.Second, Total: 2 * time.Second, PoolIdle: time.Second}
	rg.c.o.Timeouts = &struct{ Plain, Stream netguard.Timeouts }{short, short}
	rg.c.syncPolicy(true)
	rg.c.guard, rg.c.sguard = nil, nil
	rg.c.syncPolicy(true)
	_, err := rg.do("role:scribe", chatBody)
	asCallErr(t, err, "indeterminate")
	if p1.calls() != 1 || p2.calls() != 0 {
		t.Fatalf("no automatic replay, on the same or another provider: p1=%d p2=%d", p1.calls(), p2.calls())
	}
	rows := rg.usage()
	if rows[0].Outcome != "indeterminate" {
		t.Fatalf("%+v", rows[0])
	}
	committed, reserved, _ := rg.c.Ledger().Spent("scribe")
	if committed == 0 || reserved != 0 {
		t.Fatalf("an indeterminate call keeps its conservative reservation charged: committed=%d reserved=%d", committed, reserved)
	}
	// the role may opt in to replay
	ro, _ := rg.reg.Role("scribe")
	ro.Replay = true
	must(t, rg.reg.PutRole(ro))
	res, err := rg.do("role:scribe", chatBody)
	if err != nil || res.Target.Provider.ID != "p2" {
		t.Fatalf("with replay on, the next provider serves: %+v %v", res, err)
	}
	readAll(t, res)
}

func TestNothingSentMeansItIsSafeToTryAgainElsewhere(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{})
	p2 := newProv(t, "openai", responder{})
	rg.provider("p1", "openai", p1)
	rg.provider("p2", "openai", p2)
	rg.net.fail["p1.internal"] = errors.New("connection refused")
	rg.role("scribe", 2, 0, 1_000_000, "p1", "p2")
	rg.start()
	res, err := rg.do("role:scribe", chatBody)
	if err != nil || res.Target.Provider.ID != "p2" {
		t.Fatalf("%+v %v", res, err)
	}
	readAll(t, res)
	if p1.calls() != 0 {
		t.Fatal("never reached")
	}
	if committed, _, _ := rg.c.Ledger().Spent("scribe"); committed > 40 {
		t.Fatalf("a request that never left is not charged: %d", committed)
	}
}

func TestNoFallbackAfterTheStreamStartedAndSlotsStayHeldUntilItEnds(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{streamThenDie: true})
	p2 := newProv(t, "openai", responder{})
	rg.provider("p1", "openai", p1)
	rg.provider("p2", "openai", p2)
	rg.role("scribe", 1, 0, 0, "p1", "p2")
	rg.start()
	body := []byte(`{"model":"role:scribe","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	res, err := rg.do("role:scribe", body)
	if err != nil || !res.Stream {
		t.Fatal(err)
	}
	g := rg.c.roleGate["scribe"]
	g.mu.Lock()
	used := g.used
	g.mu.Unlock()
	if used != 1 {
		t.Fatalf("the role slot is held while the stream is open: %d", used)
	}
	out := readAll(t, res)
	if !strings.Contains(out, `"content":"Hel"`) || !strings.Contains(out, "upstream_stream_failed") || strings.Contains(out, "[DONE]") || p2.calls() != 0 {
		t.Fatalf("a broken stream is returned truncated with an explicit error and must not restart on the fallback (p2 calls=%d): %s", p2.calls(), out)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		g.mu.Lock()
		used = g.used
		g.mu.Unlock()
		if used == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if used != 0 {
		t.Fatalf("slot not released after the stream ended: %d", used)
	}
	rows := rg.usage()
	if last := rows[len(rows)-1]; last.OK || last.ErrKind != "truncated" {
		t.Fatalf("%+v", last)
	}
}

func TestStreamsAreTranslatedAndAccountedWhenTheCallerClosesEarly(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "anthropic", responder{})
	rg.provider("p1", "anthropic", p1)
	rg.role("scribe", 1, 0, 0, "p1")
	rg.start()
	body := []byte(`{"model":"role:scribe","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`)
	res, err := rg.do("role:scribe", body)
	if err != nil || !res.Translated {
		t.Fatal(err)
	}
	out := readAll(t, res)
	if !strings.Contains(out, `"content":"Hel"`) || !strings.Contains(out, `"completion_tokens":2`) || !strings.HasSuffix(strings.TrimSpace(out), "[DONE]") {
		t.Fatalf("%s", out)
	}
	time.Sleep(100 * time.Millisecond)
	rows := rg.usage()
	if last := rows[len(rows)-1]; !last.OK || last.CompletionTokens == nil || *last.CompletionTokens != 2 || !last.Translated {
		t.Fatalf("%+v", last)
	}
	// the caller walks away: upstream is cancelled and the slot comes back
	res, err = rg.do("role:scribe", body)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 10)
	res.Body.Read(buf)
	res.Body.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rg.c.roleGate["scribe"].mu.Lock()
		u := rg.c.roleGate["scribe"].used
		rg.c.roleGate["scribe"].mu.Unlock()
		if u == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("slot not released after the caller closed the stream")
}

func TestRegistryChangesApplyWithoutRestartAndSelfRoutingIsRefused(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{})
	p2 := newProv(t, "openai", responder{text: "from-two"})
	rg.provider("p1", "openai", p1)
	rg.provider("p2", "openai", p2)
	rg.role("scribe", 2, 0, 0, "p1")
	rg.start()
	res, err := rg.do("role:scribe", chatBody)
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, res)
	// a role-chain edit takes effect at once: the model behind a role changes with no restart
	rg.role("scribe", 2, 0, 0, "p2", "p1")
	res, err = rg.do("role:scribe", chatBody)
	if err != nil || res.Target.Provider.ID != "p2" || !strings.Contains(readAll(t, res), "from-two") {
		t.Fatalf("%+v %v", res, err)
	}
	if p1.calls() != 1 {
		t.Fatalf("p1 must not be called after the swap: %d", p1.calls())
	}
	// moving a provider to a new origin updates the allowlist: the old origin is no longer reachable by name
	pr, _ := rg.reg.Provider("p2")
	pr.BaseURL = "http://elsewhere.internal:8081"
	must(t, rg.reg.PutProvider(pr))
	_, err = rg.do("role:scribe", chatBody) // elsewhere.internal does not resolve: p2 fails, p1 serves
	if err != nil {
		t.Fatal(err)
	}
	if p2.calls() != 1 {
		t.Fatalf("p2's old address must not be used after its base URL changed: %d", p2.calls())
	}
	// self routing
	rg.c.o.Self = func(o netguard.Origin) bool { return o.Host == "p1.internal" }
	rg.role("scribe", 2, 0, 0, "p1")
	_, err = rg.do("role:scribe", chatBody)
	asCallErr(t, err, "unavailable")
	if rows := rg.usage(); rows[len(rows)-1].ErrKind != "self_route" {
		t.Fatalf("%+v", rows[len(rows)-1])
	}
}

func TestCallerErrorsNeverReachAProvider(t *testing.T) {
	rg := newRig(t)
	p1 := newProv(t, "openai", responder{})
	rg.provider("p1", "openai", p1)
	rg.role("scribe", 2, 0, 0, "p1")
	rg.start()
	_, err := rg.do("role:nope", chatBody)
	asCallErr(t, err, "no_route")
	_, err = rg.do("role:scribe", []byte(`not json`))
	asCallErr(t, err, "bad_request")
	// a cross-protocol request with an unsupported field is refused before anything is sent
	rg2 := newRig(t)
	q1 := newProv(t, "anthropic", responder{})
	rg2.provider("q1", "anthropic", q1)
	rg2.role("scribe", 2, 0, 0, "q1")
	rg2.start()
	_, err = rg2.do("role:scribe", []byte(`{"model":"x","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:x"}}]}]}`))
	ce := asCallErr(t, err, "unsupported_cross_protocol")
	if ce.Status != 400 || ce.Field == "" || q1.calls() != 0 {
		t.Fatalf("%+v calls=%d", ce, q1.calls())
	}
}
