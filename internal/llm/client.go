package llm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cammut/internal/netguard"
)

// Errors a SecretFor implementation returns so the client can tell a missing key from a forbidden one.
var (
	ErrNoKey         = errors.New("no key stored for this provider")
	ErrKeyNotAllowed = errors.New("the stored key may not be sent to this provider")
)

const (
	maxAnswer        = 32 << 20
	maxErrBody       = 64 << 10
	maxAttempts      = 4 // across the whole chain: one owner of transport retries, with a cap
	maxQueue         = 64
	maxSlotWait      = 30 * time.Second
	maxRetryAfter    = 30 * time.Second // longest Retry-After we sleep for; a longer one pauses the provider instead
	maxProviderPause = 120 * time.Second
	anthropicVersion = "2023-06-01"
)

// Call is one request from a caller.
type Call struct {
	Spec      string // role:<r>, <provider>/<model> or a model id
	Proto     string // the caller's protocol: openai | anthropic
	Body      []byte
	Caller    string // token label, for usage rows
	TokenID   int64
	RequestID string
}

// Result is a successful answer. For a stream Body is a pipe in the caller's dialect, and the role and provider
// slots stay held until it has been read to the end or closed.
type Result struct {
	Status         int
	Header         http.Header
	Body           io.ReadCloser
	Target         Target
	Translated     bool
	BestEffortJSON bool // a json_object request was carried by a prompt sentence: the answer is checked but the guarantee is weaker
	Stream         bool
	RequestID      string
}

// CallError is a failure the API layer renders in the caller's dialect.
type CallError struct {
	Kind       string // no_route ambiguous bad_request unsupported_cross_protocol budget_exceeded busy unavailable indeterminate accounting structured_invalid
	Status     int
	Message    string
	Field      string
	RetryAfter time.Duration
	Detail     string // for "unavailable": the vocabulary word of the last failed attempt (no_key, rate_limited, dial, ...)
	Upstream   []byte // scrubbed provider error text for bad_request
}

func (e *CallError) Error() string { return e.Kind + ": " + e.Message }

// Options configures a Client. Only Registry is required.
type Options struct {
	Registry  *Registry
	SecretFor func(name, purpose, host string) (string, error)
	Usage     func(UsageRow) error
	Now       func() time.Time
	Sleep     func(context.Context, time.Duration) error
	Jitter    func() time.Duration
	NewID     func() string
	GuardTune func(*netguard.Config)     // tests inject a resolver and a dialer
	Self      func(netguard.Origin) bool // true for an origin that is Cammut itself
	Timeouts  *struct{ Plain, Stream netguard.Timeouts }
	NoRecover bool // the CLI must not convert the running server's in-flight holds into charges
}

type Client struct {
	o      Options
	reg    *Registry
	ledger *Ledger
	now    func() time.Time

	mu       sync.Mutex
	seen     uint64
	guard    *netguard.Guard // non-streaming
	sguard   *netguard.Guard // streaming
	roleGate map[string]*gate
	roleWin  map[string]*window
	provGate map[string]*gate
	provWin  map[string]*window
	acctBad  atomic.Int64 // unix nanos until which budgeted calls are refused after a failed accounting write
}

func NewClient(o Options) (*Client, error) {
	if o.Registry == nil {
		return nil, errors.New("llm client needs a registry")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = realSleep
	}
	if o.Jitter == nil {
		o.Jitter = func() time.Duration {
			n, _ := rand.Int(rand.Reader, big.NewInt(1000))
			return 500*time.Millisecond + time.Duration(n.Int64())*time.Millisecond
		}
	}
	if o.NewID == nil {
		o.NewID = func() string {
			b := make([]byte, 8)
			rand.Read(b)
			return "req_" + hex.EncodeToString(b)
		}
	}
	if o.Usage == nil {
		o.Usage = o.Registry.AddUsage
	}
	if o.SecretFor == nil {
		o.SecretFor = func(string, string, string) (string, error) { return "", ErrNoKey }
	}
	c := &Client{o: o, reg: o.Registry, now: o.Now, ledger: NewLedger(o.Registry.DB(), o.Now),
		roleGate: map[string]*gate{}, roleWin: map[string]*window{}, provGate: map[string]*gate{}, provWin: map[string]*window{}}
	if !o.NoRecover {
		if err := c.ledger.RecoverStale(); err != nil {
			return nil, err
		}
	}
	if err := c.syncPolicy(true); err != nil {
		return nil, err
	}
	return c, nil
}

// Ledger exposes the spend ledger (the API layer reads budgets from it).
func (c *Client) Ledger() *Ledger { return c.ledger }

func (c *Client) timeouts() (plain, stream netguard.Timeouts) {
	if c.o.Timeouts != nil {
		return c.o.Timeouts.Plain, c.o.Timeouts.Stream
	}
	// The plain total stays below Hindsight's own call timeout (default 120 s): the gateway must give up first.
	plain = netguard.Timeouts{Connect: 10 * time.Second, TLSHandshake: 10 * time.Second, ResponseHeader: 100 * time.Second,
		StreamIdle: 60 * time.Second, Total: 110 * time.Second, PoolIdle: 60 * time.Second}
	stream = netguard.Timeouts{Connect: 10 * time.Second, TLSHandshake: 10 * time.Second, ResponseHeader: 60 * time.Second,
		StreamIdle: 60 * time.Second, Total: 600 * time.Second, PoolIdle: 60 * time.Second}
	return
}

// syncPolicy rebuilds the destination allowlist when the registry changed: exactly the origins of enabled providers,
// private destinations granted only for providers flagged allow_private. Idle connections of the old policy close.
func (c *Client) syncPolicy(force bool) error {
	rev := c.reg.Revision()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && rev == c.seen && c.guard != nil {
		return nil
	}
	ps, err := c.reg.Providers()
	if err != nil {
		return err
	}
	var allow []netguard.Origin
	var grants []netguard.HostPort
	for _, p := range ps {
		// Disabled providers stay on the list: a console test of a provider that is not yet in any chain goes through
		// the same guard. A chain never reaches a disabled provider (Resolve drops it).
		o, err := p.Origin()
		if err != nil {
			continue
		}
		allow = append(allow, o)
		if p.AllowPrivate {
			grants = append(grants, netguard.HostPort{Host: o.Host, Port: o.Port})
		}
	}
	pt, st := c.timeouts()
	build := func(t netguard.Timeouts) netguard.Config {
		cfg := netguard.Config{Allow: allow, Grants: grants, Timeouts: t}
		if c.o.GuardTune != nil {
			c.o.GuardTune(&cfg)
		}
		return cfg
	}
	if c.guard == nil {
		if c.guard, err = netguard.New(build(pt)); err != nil {
			return err
		}
		if c.sguard, err = netguard.New(build(st)); err != nil {
			return err
		}
	} else {
		if err := c.guard.Update(allow, grants); err != nil {
			return err
		}
		if err := c.sguard.Update(allow, grants); err != nil {
			return err
		}
	}
	c.seen = rev
	return nil
}

func (c *Client) limits(role string, rs Role, p Provider) (rg *gate, rw *window, pg *gate, pw *window) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if role != "" {
		if c.roleGate[role] == nil {
			c.roleGate[role], c.roleWin[role] = newGate(), newWindow(c.now)
		}
		rg, rw = c.roleGate[role], c.roleWin[role]
		rg.setLimit(rs.MaxConcurrent)
		rw.setLimit(rs.RPM)
	}
	if c.provGate[p.ID] == nil {
		c.provGate[p.ID], c.provWin[p.ID] = newGate(), newWindow(c.now)
	}
	pg, pw = c.provGate[p.ID], c.provWin[p.ID]
	pg.setLimit(p.MaxConcurrent)
	pw.setLimit(p.RPM)
	return
}

func (c *Client) record(u UsageRow) {
	if err := c.o.Usage(u); err != nil {
		c.acctBad.Store(c.now().Add(30 * time.Second).UnixNano()) // refuse for a while, then let one trial call through
		return
	}
	c.acctBad.Store(0)
}

func endpoint(p Provider) string {
	base := strings.TrimRight(p.BaseURL, "/")
	if p.Kind == "anthropic" {
		if strings.HasSuffix(base, "/v1") {
			return base + "/messages"
		}
		return base + "/v1/messages"
	}
	return base + "/chat/completions"
}

// scrub removes the key from provider text and clips it. A provider can reflect the credential it was sent.
func scrub(b []byte, key string, max int) []byte {
	if key != "" {
		b = bytes.ReplaceAll(b, []byte(key), []byte("[redacted]"))
		// providers also echo masked or partial keys: hide every stretch of 6 or more characters the key contains
		const n = 6
		if len(key) >= n {
			mask := make([]bool, len(b))
			for i := 0; i+n <= len(key); i++ {
				g := []byte(key[i : i+n])
				for from := 0; ; {
					j := bytes.Index(b[from:], g)
					if j < 0 {
						break
					}
					for k := from + j; k < from+j+n; k++ {
						mask[k] = true
					}
					from += j + 1
				}
			}
			var out []byte
			for i := 0; i < len(b); i++ {
				if !mask[i] {
					out = append(out, b[i])
				} else if i == 0 || !mask[i-1] {
					out = append(out, "[redacted]"...)
				}
			}
			b = out
		}
	}
	if len(b) > max {
		b = b[:max]
	}
	return b
}

func retryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

func retryableStatus(s int) bool {
	switch s {
	case 408, 429, 500, 502, 503, 504, 529:
		return true
	}
	return false
}

type action int

const (
	actDone  action = iota // finished (success or a final error)
	actRetry               // same target again, after a pause
	actNext                // give up on this target
)

type outcome struct {
	res   *Result
	err   error
	act   action
	pause time.Duration
	kind  string // why this attempt failed, in the usage-row vocabulary
}

func wantsStreamUsage(body []byte) bool {
	m, err := objectKeys(body)
	if err != nil {
		return false
	}
	var so struct {
		Include bool `json:"include_usage"`
	}
	_ = json.Unmarshal(m["stream_options"], &so)
	return so.Include
}

// Do resolves the call's model and runs it. DoResolved lets the API layer authorize one route snapshot and run
// exactly that snapshot.
func (c *Client) Do(ctx context.Context, call Call) (*Result, error) {
	res, err := c.reg.Resolve(call.Spec)
	if err != nil {
		return nil, resolveError(err)
	}
	return c.DoResolved(ctx, call, res)
}

func resolveError(err error) error {
	switch {
	case errors.Is(err, ErrNoRoute), errors.Is(err, ErrNotFound):
		return &CallError{Kind: "no_route", Status: 404, Message: "no enabled model serves this request"}
	case errors.Is(err, ErrAmbiguous):
		return &CallError{Kind: "ambiguous", Status: 400, Message: "model id is ambiguous: name the provider"}
	}
	return &CallError{Kind: "bad_request", Status: 400, Message: "invalid model name"}
}

func (c *Client) DoResolved(ctx context.Context, call Call, res Resolved) (*Result, error) {
	if call.Proto != "openai" && call.Proto != "anthropic" {
		return nil, &CallError{Kind: "bad_request", Status: 400, Message: "unknown protocol"}
	}
	if err := c.syncPolicy(false); err != nil {
		return nil, &CallError{Kind: "unavailable", Status: 503, Message: "routing policy could not be applied"}
	}
	reqID := call.RequestID
	if reqID == "" {
		reqID = c.o.NewID()
	}
	attempts := 0
	lastKind := ""
	var unsupportedErr error
	for _, t := range res.Chain {
		for try := 0; try < 2 && attempts < maxAttempts; try++ {
			attempts++
			out := c.attempt(ctx, call, res, t, reqID, attempts)
			if out.kind != "" {
				lastKind = out.kind
			}
			switch out.act {
			case actDone:
				return out.res, out.err
			case actRetry:
				if out.pause > 0 {
					if err := c.o.Sleep(ctx, out.pause); err != nil {
						return nil, &CallError{Kind: "busy", Status: 499, Message: "request cancelled"}
					}
				}
				continue
			}
			if out.err != nil {
				var u ErrUnsupported
				if errors.As(out.err, &u) {
					unsupportedErr = out.err
				}
			}
			break
		}
		if attempts >= maxAttempts {
			break
		}
	}
	if unsupportedErr != nil && attempts <= len(res.Chain) {
		var u ErrUnsupported
		errors.As(unsupportedErr, &u)
		return nil, &CallError{Kind: "unsupported_cross_protocol", Status: 400, Message: u.Error(), Field: u.Field}
	}
	return nil, &CallError{Kind: "unavailable", Status: 503, Message: "no provider could serve this request", RetryAfter: 30 * time.Second, Detail: lastKind}
}

func (c *Client) attempt(ctx context.Context, call Call, res Resolved, t Target, reqID string, n int) (out outcome) {
	p, m := t.Provider, t.Model
	role := res.Role
	rs := res.Spec
	rowRole := role
	if rowRole == "" {
		rowRole = "direct"
	}
	started := c.now()
	row := UsageRow{TS: started, RequestID: reqID, Attempt: n, RouteRev: c.reg.Revision(), Role: rowRole, Provider: p.ID, Model: m.ModelID,
		TokenID: call.TokenID, Caller: call.Caller, UsageStatus: "missing"}
	fail := func(kind string, act action, err error) outcome {
		row.ErrKind, row.Outcome, row.MS = kind, "error", c.now().Sub(started).Milliseconds()
		c.record(row)
		return outcome{act: act, err: err, kind: kind}
	}

	// 1. the key, for this provider's exact host, on every attempt
	key := ""
	if p.SecretName != "" {
		k, err := c.o.SecretFor(p.SecretName, "llm-provider-key", p.Host())
		if err != nil || k == "" {
			if errors.Is(err, ErrKeyNotAllowed) {
				return fail("secret_not_allowed", actNext, nil)
			}
			return fail("no_key", actNext, nil)
		}
		key = k
	}
	if o, err := p.Origin(); err != nil || (c.o.Self != nil && c.o.Self(o)) {
		return fail("self_route", actNext, nil)
	}

	// 2. the request for this target
	defMax, ceil := DirectDefaultMaxTokens, DirectMaxOutputTokens
	if rs.DefaultMaxTokens > 0 {
		defMax = rs.DefaultMaxTokens
	}
	if rs.MaxOutputTokens > 0 {
		ceil = rs.MaxOutputTokens
	}
	prep, err := Prepare(call.Proto, call.Body, t, PrepOpts{Model: m.ModelID, DefaultMax: defMax, MaxCeil: ceil})
	if err != nil {
		var u ErrUnsupported
		if errors.As(err, &u) {
			return fail("unsupported_cross", actNext, err)
		}
		row.ErrKind, row.Outcome = "bad_request", "error"
		c.record(row)
		return outcome{act: actDone, err: &CallError{Kind: "bad_request", Status: 400, Message: "the request body is not valid for this endpoint"}}
	}
	row.Translated = prep.Translated

	// 3. spend is reserved before dispatch
	reserve := ReserveFor(m, prep.InEst, prep.MaxOut)
	if rs.DailyBudgetMicro > 0 && c.now().UnixNano() < c.acctBad.Load() {
		return outcome{act: actDone, err: &CallError{Kind: "accounting", Status: 503, Message: "spend accounting is unavailable", RetryAfter: 30 * time.Second}}
	}
	rv, err := c.ledger.Reserve(rowRole, reserve, rs.DailyBudgetMicro)
	if err != nil {
		if errors.Is(err, ErrBudget) {
			row.ErrKind, row.Outcome, row.MS = "budget", "error", 0
			c.record(row)
			return outcome{act: actDone, err: &CallError{Kind: "budget_exceeded", Status: 429, Message: "the daily budget of this role is used up", RetryAfter: 300 * time.Second}}
		}
		return outcome{act: actDone, err: &CallError{Kind: "accounting", Status: 503, Message: "spend accounting is unavailable", RetryAfter: 30 * time.Second}}
	}
	row.ReservedMicro = reserve
	settle := func(charge int64) { _ = c.ledger.Settle(rv, charge) }

	// 4. admission: role and provider slots, then the per-attempt rate windows
	limRole := role
	if limRole == "" {
		limRole = rs.Role // the role named direct, when it exists, caps calls that name a model
	}
	rg, rw, pg, pw := c.limits(limRole, rs, p)
	var releases []func()
	releaseAll := func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}
	busy := func() outcome {
		releaseAll()
		settle(0)
		row.ErrKind, row.Outcome, row.MS = "busy", "error", 0
		c.record(row)
		return outcome{act: actDone, err: &CallError{Kind: "busy", Status: 429, Message: "too many requests in flight", RetryAfter: 5 * time.Second}}
	}
	if rg != nil {
		rel, err := rg.acquire(ctx, maxSlotWait, maxQueue)
		if err != nil {
			return busy()
		}
		releases = append(releases, rel)
	}
	rel, err := pg.acquire(ctx, maxSlotWait, maxQueue)
	if err != nil {
		return busy()
	}
	releases = append(releases, rel)
	if rw != nil {
		if err := rw.wait(ctx, maxSlotWait, c.o.Sleep); err != nil {
			return busy()
		}
	}
	if err := pw.wait(ctx, maxSlotWait, c.o.Sleep); err != nil {
		return busy()
	}

	// 5. send
	c.mu.Lock()
	g := c.guard
	if prep.Stream {
		g = c.sguard
	}
	c.mu.Unlock()
	rctx, cancel := context.WithCancel(ctx)
	req, err := g.NewRequest(rctx, http.MethodPost, endpoint(p), bytes.NewReader(prep.Body))
	if err != nil {
		cancel()
		releaseAll()
		settle(0)
		return fail("bad_endpoint", actNext, nil)
	}
	req.Header.Set("Content-Type", "application/json")
	if p.Kind == "anthropic" {
		req.Header.Set("anthropic-version", anthropicVersion)
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
	} else if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	var wrote atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(rctx, &httptrace.ClientTrace{WroteHeaders: func() { wrote.Store(true) }}))
	resp, err := g.Client().Do(req)
	if err != nil {
		cancel()
		releaseAll()
		if ctx.Err() != nil && !wrote.Load() {
			settle(0)
			return outcome{act: actDone, err: &CallError{Kind: "busy", Status: 499, Message: "request cancelled"}}
		}
		if !wrote.Load() {
			// demonstrably never transmitted: free to retry
			settle(0)
			return fail("dial", actRetry, nil).withPause(c.o.Jitter())
		}
		// sent, no answer: the provider may have run (and billed) it. Never replayed unless the role says so.
		settle(rv.Amount)
		row.Outcome, row.ErrKind, row.MS = "indeterminate", "timeout_indeterminate", c.now().Sub(started).Milliseconds()
		c.record(row)
		if rs.Replay {
			return outcome{act: actNext}
		}
		return outcome{act: actDone, err: &CallError{Kind: "indeterminate", Status: 502, Message: "the provider did not answer after receiving the request; it was not repeated"}}
	}

	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrBody))
		resp.Body.Close()
		cancel()
		releaseAll()
		settle(0) // an error answer is not billed
		ra := retryAfter(resp.Header, c.now())
		msg := string(scrub(raw, key, 300))
		switch {
		case retryableStatus(resp.StatusCode):
			kind := "server_error"
			if resp.StatusCode == 429 {
				kind = "rate_limited"
			}
			if ra > maxRetryAfter {
				pw.pauseFor(minDur(ra, maxProviderPause))
				return fail(kind, actNext, nil)
			}
			if ra > 0 {
				pw.pauseFor(ra)
			}
			pause := c.o.Jitter()
			if ra > 0 {
				pause = ra
			}
			o := fail(kind, actRetry, nil)
			o.pause = pause
			return o
		case resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404:
			return fail("provider_auth_or_model", actNext, nil)
		}
		switch resp.StatusCode {
		case 400, 409, 413, 422:
		default:
			// a redirect, a 501 or an odd 4xx is the provider's fault; its raw status is not the caller's to read
			return fail("provider_error", actNext, nil)
		}
		row.ErrKind, row.Outcome, row.MS = "bad_request", "error", c.now().Sub(started).Milliseconds()
		c.record(row)
		return outcome{act: actDone, err: &CallError{Kind: "bad_request", Status: resp.StatusCode, Message: "the provider rejected the request", Upstream: []byte(msg)}}
	}

	// 6. a success answer
	if prep.Stream {
		return c.startStream(call, t, prep, resp, cancel, releases, rv, row, started, reqID, ctx)
	}
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	resp.Body.Close()
	cancel()
	releaseAll()
	if rerr != nil || len(raw) > maxAnswer {
		settle(rv.Amount)
		row.Outcome, row.ErrKind, row.MS = "indeterminate", "truncated_answer", c.now().Sub(started).Milliseconds()
		c.record(row)
		if rs.Replay {
			return outcome{act: actNext}
		}
		return outcome{act: actDone, err: &CallError{Kind: "indeterminate", Status: 502, Message: "the provider's answer was cut off; the request was not repeated"}}
	}
	body, usage, ferr := Finish(call.Proto, t, prep, raw, call.Spec, started)
	row.MS = c.now().Sub(started).Milliseconds()
	row.PromptTokens, row.CompletionTokens, row.UsageStatus = usageCounts(usage)
	charge := ChargeOf(m, usage, rv.Amount)
	if cost, ok := CostOf(m, usage); ok {
		row.CostMicro = &cost
	}
	settle(charge)
	if ferr != nil {
		row.Outcome, row.ErrKind = "error", "bad_answer"
		if errors.Is(ferr, ErrStructured) {
			row.ErrKind = "structured_invalid"
		}
		c.record(row)
		return outcome{act: actNext}
	}
	row.OK = true
	c.record(row)
	h := http.Header{"Content-Type": []string{"application/json"}}
	return outcome{act: actDone, res: &Result{Status: 200, Header: h, Body: io.NopCloser(bytes.NewReader(body)), Target: t, Translated: prep.Translated, BestEffortJSON: prep.BestEffortJSON, RequestID: reqID}}
}

func (o outcome) withPause(d time.Duration) outcome { o.pause = d; return o }

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func usageCounts(u Usage) (p, c *int, status string) {
	if !u.Known {
		return nil, nil, "missing"
	}
	pp, cc := u.Prompt, u.Completion
	return &pp, &cc, "complete"
}

// startStream commits to this provider: from the first byte on there is no fallback. The returned body is a pipe;
// the goroutine holds the slots, then settles spend and writes the usage row when the stream ends.
func (c *Client) startStream(call Call, t Target, prep Prepared, resp *http.Response, cancel context.CancelFunc, releases []func(), rv Reservation, row UsageRow, started time.Time, reqID string, ctx context.Context) outcome {
	pr, pw := io.Pipe()
	wantUsage := wantsStreamUsage(call.Body)
	m := t.Model
	go func() {
		var usage Usage
		var serr error
		complete := true
		switch {
		case !prep.Translated:
			tap := NewStreamTap(t.Provider.Kind)
			_, serr = io.Copy(pw, io.TeeReader(resp.Body, tap))
			usage = tap.Usage()
			complete = tap.Complete()
			if serr == nil && !complete {
				// the provider's stream stopped early: end it with an explicit error in the caller's dialect
				if call.Proto == "openai" {
					_, _ = io.WriteString(pw, "data: "+string(ErrorToOpenAI(502, "the provider's stream ended before it completed", "upstream_stream_failed"))+"\n\n")
				} else {
					_, _ = io.WriteString(pw, "event: error\ndata: "+string(ErrorToAnthropic(502, "the provider's stream ended before it completed", "api_error"))+"\n\n")
				}
				serr = ErrStreamTruncated
			}
		case t.Provider.Kind == "anthropic":
			usage, serr = AnthStreamToOpenAI(resp.Body, pw, call.Spec, wantUsage)
		default:
			usage, serr = OpenAIStreamToAnth(resp.Body, pw, call.Spec)
		}
		resp.Body.Close()
		cancel()
		pw.CloseWithError(serr)
		row.MS = c.now().Sub(started).Milliseconds()
		row.PromptTokens, row.CompletionTokens, row.UsageStatus = usageCounts(usage)
		if cost, ok := CostOf(m, usage); ok {
			row.CostMicro = &cost
		}
		_ = c.ledger.Settle(rv, ChargeOf(m, usage, rv.Amount))
		switch {
		case serr == nil:
			row.OK = true
		case errors.Is(serr, io.ErrClosedPipe):
			row.Outcome, row.ErrKind = "error", "client_closed"
		default:
			row.Outcome, row.ErrKind = "error", "truncated"
		}
		c.record(row)
		// the slots are released last: once they are free, the row and the spend are already written
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}()
	body := &streamBody{pr: pr, cancel: cancel}
	return outcome{act: actDone, res: &Result{Status: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}, "Cache-Control": []string{"no-cache"}},
		Body: body, Target: t, Translated: prep.Translated, Stream: true, RequestID: reqID}}
}

type streamBody struct {
	pr     *io.PipeReader
	cancel context.CancelFunc
}

func (s *streamBody) Read(p []byte) (int, error) { return s.pr.Read(p) }
func (s *streamBody) Close() error               { s.cancel(); return s.pr.Close() }
