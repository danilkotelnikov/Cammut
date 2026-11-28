package llm

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"cammut/internal/store"
)

func newReg(t *testing.T) *Registry {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := NewRegistry(st.DB())
	if err := r.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestSeedIsIdempotentAndResolutionFollowsEnablement(t *testing.T) {
	r := newReg(t)
	must(t, r.Seed(context.Background()))
	ps, _ := r.Providers()
	if len(ps) != 2 {
		t.Fatalf("providers: %+v", ps)
	}
	for _, role := range []string{"hindsight-retain", "hindsight-reflect", "hindsight-consolidate", "scribe", "assistant"} {
		if _, err := r.Role(role); err != nil {
			t.Fatalf("seeded role %s: %v", role, err)
		}
	}
	res, err := r.Resolve("role:scribe")
	if err != nil || res.Role != "scribe" || len(res.Chain) != 2 || res.Chain[0].Model.ModelID != "minimax-m2.7" || res.Chain[0].Provider.Kind != "openai" {
		t.Fatalf("scribe: %+v %v", res, err)
	}
	if _, err := r.Resolve("anthropic/claude-sonnet-4-5"); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("a disabled provider must not resolve: %v", err)
	}
	must(t, r.PutModel(Model{ProviderID: "anthropic", ModelID: "claude-sonnet-4-5", Enabled: true, Available: true, PriceKnown: true, PriceInMicro: 3_000_000, PriceOutMicro: 15_000_000}))
	p, _ := r.Provider("anthropic")
	p.Enabled = true
	must(t, r.PutProvider(p))
	res, err = r.Resolve("claude-sonnet-4-5")
	if err != nil || res.Chain[0].Provider.ID != "anthropic" {
		t.Fatalf("bare unique id: %+v %v", res, err)
	}
	must(t, r.PutModel(Model{ProviderID: "gc", ModelID: "claude-sonnet-4-5", Enabled: true, Available: true}))
	if _, err := r.Resolve("claude-sonnet-4-5"); !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("a bare id present at two providers must be ambiguous: %v", err)
	}
	must(t, r.SetModelEnabled("gc", "minimax-m2.7", false))
	res, _ = r.Resolve("role:scribe")
	if len(res.Chain) != 1 || res.Chain[0].Model.ModelID != "deepseek-v3.2" {
		t.Fatalf("disabled models drop out of chains: %+v", res)
	}
	must(t, r.SetModelEnabled("gc", "deepseek-v3.2", false))
	if _, err := r.Resolve("role:scribe"); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("empty chain: %v", err)
	}
	for _, bad := range []string{"", "role:", "role:ghost", "gc/", "/x", "gc/nope", "a b"} {
		if _, err := r.Resolve(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if err := r.PutRole(Role{Role: "scribe", Chain: []Ref{{"gc", "ghost"}}}); err == nil {
		t.Fatal("a chain entry must reference an existing model")
	}
}

func TestModelIDsWithSlashesResolveAsProviderOrBare(t *testing.T) {
	r := newReg(t)
	must(t, r.PutProvider(Provider{ID: "nim", Label: "NIM", Kind: "openai", BaseURL: "https://integrate.api.nvidia.com/v1", SecretName: "NIM_API_KEY", Enabled: true, RPM: 30, MaxConcurrent: 2}))
	must(t, r.PutModel(Model{ProviderID: "nim", ModelID: "meta/llama-3.3-70b-instruct", Enabled: true, Available: true}))
	for _, spec := range []string{"nim/meta/llama-3.3-70b-instruct", "meta/llama-3.3-70b-instruct"} {
		res, err := r.Resolve(spec)
		if err != nil || res.Chain[0].Provider.ID != "nim" || res.Chain[0].Model.ModelID != "meta/llama-3.3-70b-instruct" {
			t.Fatalf("%s: %+v %v", spec, res, err)
		}
	}
	must(t, r.PutRole(Role{Role: "hindsight-retain", Chain: []Ref{{"nim", "meta/llama-3.3-70b-instruct"}, {"gc", "minimax-m2.7"}}, MaxConcurrent: 1, RPM: 10, DefaultMaxTokens: 100, MaxOutputTokens: 200}))
	ro, err := r.Role("hindsight-retain")
	if err != nil || len(ro.Chain) != 2 || ro.Chain[0].Model != "meta/llama-3.3-70b-instruct" {
		t.Fatalf("%+v %v", ro, err)
	}
}

func TestProviderValidationClosesTheCleartextAndAmbiguousURLEscapes(t *testing.T) {
	r := newReg(t)
	base := Provider{ID: "x1", Label: "X", Kind: "openai", SecretName: "X1_API_KEY", Enabled: true, RPM: 30, MaxConcurrent: 2}
	cases := map[string]struct {
		url     string
		private bool
		ok      bool
	}{
		"https public":                    {"https://api.example.com/v1", false, true},
		"http without private":            {"http://api.example.com/v1", false, false},
		"http public name with private":   {"http://api.example.com/v1", true, false},
		"http loopback with private":      {"http://127.0.0.1:8081/v1", true, true},
		"http docker name with private":   {"http://embeddings:80/v1", true, true},
		"http localhost with private":     {"http://localhost:8080/v1", true, true},
		"http bridge ip with private":     {"http://172.30.1.2:8000/v1", true, true},
		"http public ip with private":     {"http://93.184.216.34/v1", true, false},
		"userinfo":                        {"https://u:p@api.example.com/v1", false, false},
		"query":                           {"https://api.example.com/v1?key=1", false, false},
		"fragment":                        {"https://api.example.com/v1#x", false, false},
		"upper-case host":                 {"https://API.example.com/v1", false, false},
		"ftp":                             {"ftp://api.example.com/v1", false, false},
		"empty":                           {"", false, false},
		"https private ip needs the flag": {"https://10.0.0.5/v1", false, false},
		"https private ip with the flag":  {"https://10.0.0.5/v1", true, true},
	}
	for name, c := range cases {
		p := base
		p.BaseURL, p.AllowPrivate = c.url, c.private
		err := r.PutProvider(p)
		if (err == nil) != c.ok {
			t.Errorf("%s: ok=%v err=%v", name, c.ok, err)
		}
		if err != nil && strings.Contains(err.Error(), "p@") {
			t.Errorf("%s: error echoes userinfo: %v", name, err)
		}
	}
	for _, id := range []string{"", "A", "a b", "-x", strings.Repeat("a", 40), "a/b"} {
		p := base
		p.ID, p.BaseURL = id, "https://api.example.com/v1"
		if r.PutProvider(p) == nil {
			t.Errorf("accepted id %q", id)
		}
	}
}

func TestRoleChainsCannotLoopOrNameThemselves(t *testing.T) {
	r := newReg(t)
	if err := r.PutRole(Role{Role: "a", Chain: []Ref{{"gc", "minimax-m2.7"}, {"gc", "minimax-m2.7"}}, MaxConcurrent: 1, RPM: 1, DefaultMaxTokens: 10, MaxOutputTokens: 10}); err == nil {
		t.Fatal("duplicate chain entries make a cyclic fallback")
	}
	if err := r.PutRole(Role{Role: "role:x", Chain: []Ref{{"gc", "minimax-m2.7"}}}); err == nil {
		t.Fatal("role names are plain words")
	}
}

func TestPriceUnknownIsNotZero(t *testing.T) {
	r := newReg(t)
	must(t, r.PutModel(Model{ProviderID: "gc", ModelID: "free-one", Enabled: true, Available: true, PriceKnown: true}))
	must(t, r.PutModel(Model{ProviderID: "gc", ModelID: "mystery", Enabled: true, Available: true}))
	ms, _ := r.Models("gc")
	got := map[string]Model{}
	for _, m := range ms {
		got[m.ModelID] = m
	}
	if !got["free-one"].PriceKnown || got["mystery"].PriceKnown {
		t.Fatalf("known/unknown price must survive the database: %+v", got)
	}
}
