package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cammut/internal/llm"
	"cammut/internal/netguard"
	"cammut/internal/service"
	"cammut/internal/store"
	"cammut/internal/upstream"
	"cammut/internal/vault"
)

func TestServeWhenReadyRetriesUntilTheBridgeAddressExistsAndNeverBlocks(t *testing.T) {
	var tries atomic.Int32
	real, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := func(addr string) (net.Listener, error) {
		if tries.Add(1) < 3 {
			return nil, &net.OpError{Op: "listen", Err: io.ErrNoProgress} // the address does not exist yet
		}
		return real, nil
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "up") })
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := time.Now()
	srv := serveWhenReady(ctx, "172.30.1.1:7423", h, slog.New(slog.NewTextHandler(&logs, nil)), 10*time.Millisecond, listen)
	if time.Since(start) > time.Second {
		t.Fatal("starting the listener must not block the caller")
	}
	defer srv.Close()
	var got string
	for i := 0; i < 100 && got == ""; i++ {
		if r, err := http.Get("http://" + real.Addr().String() + "/"); err == nil {
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			got = string(b)
		} else {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if got != "up" || tries.Load() != 3 {
		t.Fatalf("got=%q tries=%d", got, tries.Load())
	}
	if bytes.Count(logs.Bytes(), []byte("waiting for the address")) != 2 {
		t.Fatalf("one log line per failed attempt:\n%s", logs.String())
	}
	// a listener that never appears stops with the context, not with the process
	ctx2, cancel2 := context.WithCancel(context.Background())
	srv2 := serveWhenReady(ctx2, "172.30.1.1:7423", h, slog.New(slog.NewTextHandler(io.Discard, nil)), 5*time.Millisecond, func(string) (net.Listener, error) { return nil, io.ErrClosedPipe })
	cancel2()
	srv2.Close()
}

func TestSelfOriginsMatchLoopbackSpellingsOfOwnListeners(t *testing.T) {
	o := func(scheme, host, port string) netguard.Origin {
		return netguard.Origin{Scheme: scheme, Host: host, Port: port}
	}
	self := selfOrigins("127.0.0.1:7421", "0.0.0.0:9000", "172.30.1.1:7423", "")
	yes := []netguard.Origin{o("http", "127.0.0.1", "7421"), o("http", "localhost", "7421"), o("http", "::1", "7421"), o("https", "127.0.0.1", "9000"), o("http", "172.30.1.1", "7423")}
	no := []netguard.Origin{o("https", "api.example.com", "7421"), o("http", "127.0.0.1", "8888"), o("http", "172.30.1.2", "7423"), o("https", "api.example.com", "9000")}
	for _, o := range yes {
		if !self(o) {
			t.Errorf("%v should be self", o)
		}
	}
	for _, o := range no {
		if self(o) {
			t.Errorf("%v must not be self", o)
		}
	}
}

func llmParts4Test(t *testing.T) (*adminParts, *store.Store, *vault.Vault) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	v, err := vault.New(bytes.Repeat([]byte{9}, vault.KeySize), st)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(st, upstream.NewManager(func(string) string { return "" }), v, func(string) string { return "" })
	return &adminParts{svc: svc, vault: v}, st, v
}

func TestProviderKeysAreReleasedOnlyForTheirPurposeAndHost(t *testing.T) {
	parts, st, v := llmParts4Test(t)
	var mu sync.Mutex
	var auths []string
	prov := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		io.WriteString(w, `{"id":"c","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer prov.Close()
	lp, err := buildLLM(st, parts, slog.New(slog.NewTextHandler(io.Discard, nil)), "127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	reg := lp.reg
	if err := reg.PutProvider(llm.Provider{ID: "fakep", Label: "f", Kind: "openai", BaseURL: prov.URL, SecretName: "FAKEP_API_KEY", Enabled: true, AllowPrivate: true}); err != nil {
		t.Fatal(err)
	}
	reg.PutModel(llm.Model{ProviderID: "fakep", ModelID: "m", Enabled: true, Available: true, PriceKnown: true})
	reg.PutRole(llm.Role{Role: "probe", Chain: []llm.Ref{{Provider: "fakep", Model: "m"}}, MaxConcurrent: 1, DefaultMaxTokens: 10, MaxOutputTokens: 10})
	call := func() error {
		_, err := lp.client.Do(context.Background(), llm.Call{Spec: "role:probe", Proto: "openai", Body: []byte(`{"model":"x","messages":[{"role":"user","content":"hi"}]}`)})
		return err
	}
	if err := call(); err == nil {
		t.Fatal("no key stored yet: the provider is skipped")
	}
	host := "127.0.0.1"
	if err := v.PutWithPolicy("FAKEP_API_KEY", "real-provider-key", vault.Policy{Purpose: vault.PurposeLLMKey, Hosts: []string{host}}); err != nil {
		t.Fatal(err)
	}
	if err := call(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(auths) != 1 || auths[0] != "Bearer real-provider-key" {
		t.Fatalf("%v", auths)
	}
	mu.Unlock()
	// policy changes apply on the very next request
	if err := v.SetPolicy("FAKEP_API_KEY", vault.Policy{Purpose: vault.PurposeLLMKey, Hosts: []string{"elsewhere.example"}}); err != nil {
		t.Fatal(err)
	}
	if call() == nil {
		t.Fatal("the key must stop working for the old host at once")
	}
	// an MCP bearer is never a provider key, even under the same name and host
	if err := v.SetPolicy("FAKEP_API_KEY", vault.Policy{Purpose: vault.PurposeMCPBearer, Hosts: []string{host}}); err != nil {
		t.Fatal(err)
	}
	if call() == nil {
		t.Fatal("a bearer secret must never serve as a provider key")
	}
	mu.Lock()
	if len(auths) != 1 {
		t.Fatalf("requests left for a forbidden key: %v", auths)
	}
	mu.Unlock()
	rows, _ := reg.UsageRows("probe", 10)
	kinds := map[string]int{}
	for _, r := range rows {
		kinds[r.ErrKind]++
	}
	if kinds["no_key"] == 0 || kinds["secret_not_allowed"] < 2 {
		t.Fatalf("usage rows must say why: %v", kinds)
	}
}

var _ = netguard.Origin{}
