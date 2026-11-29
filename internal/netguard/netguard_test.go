package netguard

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A counting "proxy" is installed in the process environment before any HTTP code runs (Go reads the proxy
// variables once), so a transport that honours the environment would send its fake-DNS-name requests here.
var proxyHits atomic.Int64

func TestMain(m *testing.M) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			proxyHits.Add(1)
			c.Close()
		}
	}()
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		os.Setenv(k, "http://"+ln.Addr().String())
	}
	os.Unsetenv("NO_PROXY")
	os.Unsetenv("no_proxy")
	os.Exit(m.Run())
}

// ---- the fake world: distinct DNS names, an injected resolver and an injected dialer ----------------------------

type world struct {
	mu       sync.Mutex
	dials    []string
	lookups  map[string]int
	answers  map[string][][]string // host -> successive answers; the last one repeats
	failDial map[string]error
	target   string // every successful fake dial connects here
}

func newWorld() *world {
	return &world{lookups: map[string]int{}, answers: map[string][][]string{}, failDial: map[string]error{}}
}

func (w *world) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := w.lookups[host]
	w.lookups[host]++
	seq := w.answers[host]
	if len(seq) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	if n >= len(seq) {
		n = len(seq) - 1
	}
	var out []net.IPAddr
	for _, s := range seq[n] {
		out = append(out, net.IPAddr{IP: net.ParseIP(s)})
	}
	return out, nil
}

func (w *world) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	w.mu.Lock()
	w.dials = append(w.dials, addr)
	err := w.failDial[addr]
	target := w.target
	w.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", target)
}

func (w *world) dialed() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.dials...)
}

func (w *world) lookupCount(host string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lookups[host]
}

// ---- TLS fixture ------------------------------------------------------------------------------------------------

type fixture struct {
	srv  *httptest.Server
	pool *x509.CertPool
	mu   sync.Mutex
	snis []string
	hits atomic.Int64
}

func (f *fixture) sniList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.snis...)
}

func selfSigned(t *testing.T, dns []string, ips []string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "netguard test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true, DNSNames: dns,
	}
	for _, s := range ips {
		tpl.IPAddresses = append(tpl.IPAddresses, net.ParseIP(s))
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

func startTLS(t *testing.T, names, ips []string, h http.Handler) *fixture {
	t.Helper()
	return startFixture(t, names, ips, h, false)
}

func startFixture(t *testing.T, names, ips []string, h http.Handler, h2 bool) *fixture {
	t.Helper()
	cert, pool := selfSigned(t, names, ips)
	f := &fixture{pool: pool}
	if h == nil {
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	}
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		h.ServeHTTP(w, r)
	}))
	f.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		f.mu.Lock()
		f.snis = append(f.snis, h.ServerName)
		f.mu.Unlock()
		return nil, nil
	}}
	f.srv.EnableHTTP2 = h2
	f.srv.StartTLS()
	t.Cleanup(f.srv.Close)
	return f
}

func (w *world) guard(t *testing.T, f *fixture, allow, grants []string, mut func(*Config)) *Guard {
	t.Helper()
	cfg := Config{Resolver: w, Dial: w.dial}
	if f != nil {
		cfg.TLS = &tls.Config{RootCAs: f.pool}
		w.target = f.srv.Listener.Addr().String()
	}
	for _, a := range allow {
		o, err := ParseOrigin(a)
		if err != nil {
			t.Fatalf("ParseOrigin(%q): %v", a, err)
		}
		cfg.Allow = append(cfg.Allow, o)
	}
	for _, g := range grants {
		hp, err := ParseHostPort(g)
		if err != nil {
			t.Fatalf("ParseHostPort(%q): %v", g, err)
		}
		cfg.Grants = append(cfg.Grants, hp)
	}
	if mut != nil {
		mut(&cfg)
	}
	g, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.CloseIdleConnections)
	return g
}

func get(t *testing.T, g *Guard, url string) (string, error) {
	t.Helper()
	resp, err := g.Client().Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func onlyIPLiterals(t *testing.T, addrs []string) {
	t.Helper()
	for _, a := range addrs {
		if _, err := netip.ParseAddrPort(a); err != nil {
			t.Errorf("the dialer must only ever see validated IP literals, got %q", a)
		}
	}
}

// ---- address classification -------------------------------------------------------------------------------------

func TestIsPublicIPRejectsEverythingThatIsNotTheInternet(t *testing.T) {
	bad := []string{"127.0.0.1", "127.1.2.3", "::1", "0.0.0.0", "::", "0.1.2.3", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"169.254.169.254", "169.254.170.2", "169.254.1.1", "fe80::1", "fd00:ec2::254", "100.64.0.1", "100.100.100.200", "168.63.129.16", "192.0.0.192",
		"224.0.0.1", "239.255.255.250", "255.255.255.255", "240.0.0.1", "192.0.0.5", "198.18.0.1", "198.51.100.7", "192.0.2.4", "203.0.113.9", "192.88.99.1",
		"2001:db8::1", "3fff::1", "fc00::1", "fd12:3456::1", "fec0::1", "ff02::1", "2001::1", "2001:10::1", "::1.2.3.4", "100::1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "::ffff:7f00:1",
		"64:ff9b::7f00:1", "64:ff9b::a9fe:a9fe", "64:ff9b:1::1", "2002:7f00:1::1", "2002:a9fe:a9fe::1", "2002:0a00:0001::1"}
	for _, s := range bad {
		if IsPublicIP(net.ParseIP(s)) {
			t.Errorf("%s must not be public", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "140.82.112.3", "2606:4700:4700::1111", "2a00:1450:4001::200e", "::ffff:8.8.8.8", "64:ff9b::808:808", "2002:0808:0808::1"} {
		if !IsPublicIP(net.ParseIP(s)) {
			t.Errorf("%s is public", s)
		}
	}
	if IsPublicIP(nil) || IsPublicIP(net.IP{1, 2, 3}) {
		t.Error("garbage is not public")
	}
}

func TestClassifySeparatesGrantableFromNever(t *testing.T) {
	for s, want := range map[string]Class{
		"10.0.0.9": ClassPrivate, "172.30.1.1": ClassPrivate, "192.168.0.2": ClassPrivate, "127.0.0.1": ClassPrivate, "::1": ClassPrivate,
		"fd12::1": ClassPrivate, "fe80::1": ClassPrivate, "100.64.9.9": ClassPrivate, "169.254.7.7": ClassPrivate, "::ffff:10.0.0.1": ClassPrivate,
		"169.254.169.254": ClassNever, "100.100.100.200": ClassNever, "168.63.129.16": ClassNever, "fd00:ec2::254": ClassNever,
		"0.0.0.0": ClassNever, "::": ClassNever, "224.0.0.1": ClassNever, "ff02::1": ClassNever, "255.255.255.255": ClassNever, "240.0.0.1": ClassNever,
		"64:ff9b::a00:1": ClassNever, "2002:a00:1::1": ClassNever, "2001:db8::1": ClassNever,
		"8.8.8.8": ClassPublic, "2606:4700:4700::1111": ClassPublic,
	} {
		if got := Classify(netip.MustParseAddr(s)); got != want {
			t.Errorf("Classify(%s) = %d, want %d", s, got, want)
		}
	}
}

// ---- URL and origin rules ---------------------------------------------------------------------------------------

func TestParseURLAcceptsOnlyCanonicalOrigins(t *testing.T) {
	for raw, want := range map[string]Origin{
		"https://api.example.com/v1/x?q=1":      {"https", "api.example.com", "443"},
		"https://api.example.com:443":           {"https", "api.example.com", "443"},
		"https://api.example.com:8443/":         {"https", "api.example.com", "8443"},
		"http://tei.example.com:8081/v1":        {"http", "tei.example.com", "8081"},
		"https://[2606:4700:4700::1111]:8443/x": {"https", "2606:4700:4700::1111", "8443"},
		"https://93.184.216.34/":                {"https", "93.184.216.34", "443"},
		"https://xn--bcher-kva.example/":        {"https", "xn--bcher-kva.example", "443"},
		"https://intranet/":                     {"https", "intranet", "443"},
	} {
		got, err := ParseURL(raw)
		if err != nil || got != want {
			t.Errorf("ParseURL(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
	}
	long := "https://" + strings.Repeat("a", 64) + ".example.com/"
	for _, bad := range []string{
		"", "example.com", "//example.com/", "ftp://example.com/", "https://", "https:///x", "file:///etc/passwd", "javascript:alert(1)",
		"https://user:secretpw@example.com/", "https://user@example.com/", "https://:secretpw@example.com/", "https://example.com:443@evil.com/",
		"https://example.com\\@evil.com/", "https://example.com/a\\b", "https://example.com\\evil.com/", "https:\\\\example.com/",
		"https://exa%6dple.com/", "https://%65xample.com/", "https://example.com%2f@evil.com/", "https://example%00.com/",
		"https://example.com./", "https://example.com.:443/", "https://Example.com/", "HTTPS://example.com/", "Https://example.com/", "https://EXAMPLE.COM/",
		"https://example.com:/", "https://example.com:0/", "https://example.com:00443/", "https://example.com:65536/", "https://example.com:-1/", "https://example.com:80a/", "https://example.com:443:443/", "https://[::1]:99999/",
		"https://exаmple.com/", "https://例え.jp/", "https://ex ample.com/", "https://exam\tple.com/", "https://example.com/\x00", "https://example.com/a b", "https://example.com/\n",
		"https://example.com/#frag", "https://example.com#x",
		"https://-bad.example.com/", "https://bad-.example.com/", "https://a..b.com/", "https://.example.com/", "https://exa_mple.com/", "https://exa*mple.com/", long,
		"https://2130706433/", "https://0x7f.1/", "https://0x7f.0x1/", "https://017700000001/", "https://0177.0.0.1/", "https://127.1/", "https://1.2.3/", "https://01.2.3.4/", "https://example.123/", "https://0x/",
		"https://[::ffff:7f00:1]/", "https://[::ffff:127.0.0.1]/", "https://[::ffff:8.8.8.8]/", "https://[::1%25eth0]/", "https://[::1%eth0]/", "https://[FE80::1]/", "https://[0:0:0:0:0:0:0:1]/",
		"https://::1/", "https://[::1/", "https://[::1]x/", "https://[]/", "https://[example.com]/",
		"https://" + strings.Repeat("a.", 130) + "com/", "https://example.com/" + strings.Repeat("a", 3000),
	} {
		o, err := ParseURL(bad)
		if err == nil {
			t.Errorf("accepted %q as %+v", bad, o)
			continue
		}
		if !errors.Is(err, ErrAmbiguousURL) {
			t.Errorf("%q: error %v must wrap ErrAmbiguousURL", bad, err)
		}
		if strings.Contains(err.Error(), "secretpw") {
			t.Errorf("%q: the error echoes the credential: %v", bad, err)
		}
	}
}

func TestOriginAndGrantParsingAndConfigValidation(t *testing.T) {
	if o, err := ParseOrigin("https://api.example.com"); err != nil || o.String() != "https://api.example.com" {
		t.Fatalf("%+v %v", o, err)
	}
	if o, _ := ParseOrigin("https://api.example.com:8443"); o.String() != "https://api.example.com:8443" {
		t.Fatalf("%s", o)
	}
	if o, _ := ParseOrigin("https://[2606:4700:4700::1111]:8443"); o.String() != "https://[2606:4700:4700::1111]:8443" || o.HostPort() != "[2606:4700:4700::1111]:8443" {
		t.Fatalf("%s %s", o, o.HostPort())
	}
	for _, bad := range []string{"https://api.example.com/v1", "https://api.example.com/", "https://api.example.com?x=1", "api.example.com", "https://user@api.example.com"} {
		if _, err := ParseOrigin(bad); err == nil {
			t.Errorf("origin %q accepted: an allowlist entry is scheme+host+port only", bad)
		}
	}
	if hp, err := ParseHostPort("tei.example.com:8081"); err != nil || hp != (HostPort{"tei.example.com", "8081"}) {
		t.Fatalf("%+v %v", hp, err)
	}
	if hp, err := ParseHostPort("[::1]:8081"); err != nil || hp != (HostPort{"::1", "8081"}) {
		t.Fatalf("%+v %v", hp, err)
	}
	for _, bad := range []string{"tei.example.com", "tei.example.com:", "tei.example.com:8081/x", "https://tei.example.com:8081", "user@tei.example.com:8081", "TEI.example.com:8081", "tei.example.com:0", ":8081"} {
		if _, err := ParseHostPort(bad); err == nil {
			t.Errorf("grant %q accepted: it must name exactly one canonical host:port", bad)
		}
	}
	// a hand-built, non-canonical origin must not slip into the allowlist
	if _, err := New(Config{Allow: []Origin{{"https", "API.example.com", "443"}}}); err == nil {
		t.Error("non-canonical origin accepted")
	}
	if _, err := New(Config{Allow: []Origin{{"https", "api.example.com", ""}}}); err == nil {
		t.Error("origin without port accepted")
	}
	if _, err := New(Config{Grants: []HostPort{{"tei.example.com", ""}}}); err == nil {
		t.Error("grant without port accepted")
	}
	// cleartext HTTP is only ever allowed to an explicitly granted destination
	if _, err := New(Config{Allow: []Origin{{"http", "api.example.com", "80"}}}); err == nil {
		t.Error("http to a destination without a private grant must be refused at construction")
	}
	if _, err := New(Config{Allow: []Origin{{"http", "tei.example.com", "8081"}}, Grants: []HostPort{{"tei.example.com", "8081"}}}); err != nil {
		t.Errorf("http with a grant: %v", err)
	}
}

func TestAuthorizeIsExactSchemeHostAndPort(t *testing.T) {
	w := newWorld()
	g := w.guard(t, nil, []string{"https://api.example.com", "https://api.example.com:8443", "http://tei.example.com:8081"}, []string{"tei.example.com:8081"}, nil)
	for raw, ok := range map[string]bool{
		"https://api.example.com/x":               true,
		"https://api.example.com:443/x":           true,
		"https://api.example.com:8443/x":          true,
		"http://tei.example.com:8081/v1/models":   true,
		"https://api.example.com:9443/":           false,
		"http://api.example.com/":                 false,
		"http://api.example.com:443/":             false,
		"https://api.example.com.evil.com/":       false,
		"https://evil.api.example.com/":           false,
		"https://xapi.example.com/":               false,
		"https://api.example.com@evil.com/":       false,
		"https://tei.example.com:8081/":           false,
		"http://tei.example.com/":                 false,
		"http://tei.example.com:8082/":            false,
		"https://other.example.com/":              false,
		"https://API.example.com/":                false,
		"https://api.example.com/\\..\\":          false,
		"https://user:pw@api.example.com/":        false,
		"https://[::ffff:7f00:1]/":                false,
		"https://api.example.com%2eevil.com/":     false,
		"https://api.example.com:8443@evil.com/x": false,
	} {
		_, err := g.Authorize(raw)
		if (err == nil) != ok {
			t.Errorf("Authorize(%q) = %v, want ok=%v", raw, err, ok)
		}
	}
	if _, err := g.Authorize("https://other.example.com/"); !errors.Is(err, ErrNotAuthorized) {
		t.Errorf("an unlisted origin is ErrNotAuthorized: %v", err)
	}
}

// ---- the guarded transport --------------------------------------------------------------------------------------

func TestRequestGoesOnlyToTheValidatedIPWithSNIOnTheOriginalHost(t *testing.T) {
	w := newWorld()
	f := startTLS(t, []string{"api.fake-a.test"}, nil, nil)
	w.answers["api.fake-a.test"] = [][]string{{"93.184.216.34"}}
	g := w.guard(t, f, []string{"https://api.fake-a.test"}, nil, nil)
	body, err := get(t, g, "https://api.fake-a.test/hello")
	if err != nil || body != "ok" {
		t.Fatalf("%q %v", body, err)
	}
	if d := w.dialed(); len(d) != 1 || d[0] != "93.184.216.34:443" {
		t.Fatalf("dialed %v", d)
	}
	onlyIPLiterals(t, w.dialed())
	if s := f.sniList(); len(s) != 1 || s[0] != "api.fake-a.test" {
		t.Fatalf("SNI %v", s)
	}
	// keep-alive: the second request reuses the pinned connection; there is no second resolution or dial
	if _, err := get(t, g, "https://api.fake-a.test/again"); err != nil {
		t.Fatal(err)
	}
	if len(w.dialed()) != 1 || w.lookupCount("api.fake-a.test") != 1 {
		t.Fatalf("dials %v lookups %d", w.dialed(), w.lookupCount("api.fake-a.test"))
	}
}

func TestTLSVerificationStaysOn(t *testing.T) {
	w := newWorld()
	f := startTLS(t, []string{"other.fake-z.test"}, nil, nil) // certificate for another name
	w.answers["api.fake-a.test"] = [][]string{{"93.184.216.34"}}
	g := w.guard(t, f, []string{"https://api.fake-a.test"}, nil, func(c *Config) {
		c.TLS = &tls.Config{RootCAs: f.pool, InsecureSkipVerify: true} // a caller cannot switch verification off
	})
	_, err := get(t, g, "https://api.fake-a.test/")
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("a certificate for the wrong name must fail verification: %v", err)
	}
	if f.hits.Load() != 0 {
		t.Fatal("no request may reach a server whose certificate does not match")
	}
}

func TestRedirectsAreRefusedByClientAndTransport(t *testing.T) {
	w := newWorld()

	f := startTLS(t, []string{"api.fake-a.test", "api.fake-b.test"}, nil, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/r" {
			http.Redirect(rw, r, "https://api.fake-b.test/landed", http.StatusFound)
			return
		}
		if r.URL.Path == "/r307" {
			rw.Header().Set("Location", "/same-host")
			rw.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		io.WriteString(rw, "ok")
	}))
	w.answers["api.fake-a.test"] = [][]string{{"93.184.216.34"}}
	w.answers["api.fake-b.test"] = [][]string{{"93.184.216.35"}}
	g := w.guard(t, f, []string{"https://api.fake-a.test", "https://api.fake-b.test"}, nil, nil)
	for _, p := range []string{"/r", "/r307"} {
		if _, err := get(t, g, "https://api.fake-a.test"+p); !errors.Is(err, ErrRedirect) {
			t.Errorf("%s: want ErrRedirect, got %v", p, err)
		}
	}
	req, _ := http.NewRequest("GET", "https://api.fake-a.test/r", nil)
	if resp, err := g.Transport().RoundTrip(req); !errors.Is(err, ErrRedirect) {
		if resp != nil {
			resp.Body.Close()
		}
		t.Errorf("the bare transport must refuse redirects too: %v", err)
	}
	if got := w.lookupCount("api.fake-b.test"); got != 0 {
		t.Fatalf("the redirect target must never be resolved, lookups=%d", got)
	}
	for _, d := range w.dialed() {
		if strings.HasPrefix(d, "93.184.216.35") {
			t.Fatalf("redirect target dialed: %v", w.dialed())
		}
	}
	if body, err := get(t, g, "https://api.fake-a.test/plain"); err != nil || body != "ok" {
		t.Fatalf("a normal answer still works: %q %v", body, err)
	}
}

func TestProxyEnvironmentIsIgnored(t *testing.T) {
	probe, _ := http.NewRequest("GET", "https://api.fake-a.test/", nil)
	if u, err := http.ProxyFromEnvironment(probe); err != nil || u == nil {
		t.Fatalf("the test is only meaningful when the environment really configures a proxy: %v %v", u, err)
	}
	before := proxyHits.Load()
	w := newWorld()
	f := startTLS(t, []string{"api.fake-a.test"}, nil, nil)
	w.answers["api.fake-a.test"] = [][]string{{"93.184.216.34"}}
	g := w.guard(t, f, []string{"https://api.fake-a.test"}, nil, nil)
	if body, err := get(t, g, "https://api.fake-a.test/"); err != nil || body != "ok" {
		t.Fatalf("%q %v", body, err)
	}
	if proxyHits.Load() != before {
		t.Fatal("the request went to the environment proxy")
	}
}

func TestEveryNonPublicOrMixedAnswerIsRefusedWholesale(t *testing.T) {
	for name, ans := range map[string][]string{
		"mixed public and private":  {"93.184.216.34", "10.0.0.5"},
		"private first":             {"10.0.0.5", "93.184.216.34"},
		"loopback v4":               {"127.0.0.1"},
		"loopback v6":               {"::1"},
		"v4-mapped loopback":        {"::ffff:127.0.0.1"},
		"v4-mapped metadata":        {"::ffff:169.254.169.254"},
		"metadata":                  {"169.254.169.254"},
		"cgnat":                     {"100.64.0.1"},
		"ula":                       {"fd00::1"},
		"link-local v6":             {"fe80::1"},
		"nat64 embedding loopback":  {"64:ff9b::7f00:1"},
		"6to4 embedding loopback":   {"2002:7f00:1::1"},
		"multicast":                 {"224.0.0.1"},
		"unspecified":               {"0.0.0.0"},
		"documentation":             {"2001:db8::1"},
		"public v6 plus private v4": {"2606:4700:4700::1111", "192.168.0.7"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			f := startTLS(t, []string{"api.fake-a.test"}, nil, nil)
			w.answers["api.fake-a.test"] = [][]string{ans}
			g := w.guard(t, f, []string{"https://api.fake-a.test"}, nil, nil)
			_, err := get(t, g, "https://api.fake-a.test/")
			var np *NonPublicError
			if !errors.As(err, &np) {
				t.Fatalf("want NonPublicError, got %v", err)
			}
			if len(w.dialed()) != 0 || f.hits.Load() != 0 {
				t.Fatalf("nothing may be dialed when any answer is unacceptable: %v", w.dialed())
			}
		})
	}
	t.Run("empty and failing answers", func(t *testing.T) {
		w := newWorld()
		f := startTLS(t, []string{"api.fake-a.test", "api.fake-b.test"}, nil, nil)
		w.answers["api.fake-a.test"] = [][]string{{}}
		g := w.guard(t, f, []string{"https://api.fake-a.test", "https://api.fake-b.test"}, nil, nil)
		if _, err := get(t, g, "https://api.fake-a.test/"); err == nil || !errors.Is(err, ErrNoAddress) {
			t.Fatalf("empty answer: %v", err)
		}
		if _, err := get(t, g, "https://api.fake-b.test/"); err == nil { // NXDOMAIN
			t.Fatal("unresolvable host accepted")
		}
		if len(w.dialed()) != 0 {
			t.Fatal("dialed")
		}
	})
}

func TestRebindingBetweenCheckAndUseCannotRedirectTheConnection(t *testing.T) {
	w := newWorld()
	f := startTLS(t, []string{"api.fake-a.test"}, nil, nil)
	w.answers["api.fake-a.test"] = [][]string{{"93.184.216.34"}, {"127.0.0.1"}} // the second resolution is hostile
	g := w.guard(t, f, []string{"https://api.fake-a.test"}, nil, nil)
	if _, err := get(t, g, "https://api.fake-a.test/"); err != nil {
		t.Fatal(err)
	}
	// the kept-alive connection stays pinned to the validated address; DNS is not consulted again
	if _, err := get(t, g, "https://api.fake-a.test/"); err != nil || w.lookupCount("api.fake-a.test") != 1 {
		t.Fatalf("pooled connection: %v lookups=%d", err, w.lookupCount("api.fake-a.test"))
	}
	// a new connection resolves again, sees loopback and is refused
	g.CloseIdleConnections()
	if _, err := get(t, g, "https://api.fake-a.test/"); err == nil {
		t.Fatal("a rebound name must be refused when a fresh connection is needed")
	} else if np := new(NonPublicError); !errors.As(err, &np) {
		t.Fatalf("want NonPublicError: %v", err)
	}
	if d := w.dialed(); len(d) != 1 || d[0] != "93.184.216.34:443" {
		t.Fatalf("only the validated address was ever dialed: %v", d)
	}
	if w.lookupCount("api.fake-a.test") != 2 {
		t.Fatalf("exactly one resolution per dial: %d", w.lookupCount("api.fake-a.test"))
	}
}

func TestIPLiteralDestinations(t *testing.T) {
	w := newWorld()
	f := startTLS(t, nil, []string{"93.184.216.34", "2606:4700:4700::1111", "10.0.0.5", "127.0.0.1"}, nil)
	g := w.guard(t, f, []string{"https://93.184.216.34", "https://[2606:4700:4700::1111]", "https://10.0.0.5", "https://127.0.0.1:8443"}, nil, nil)
	if body, err := get(t, g, "https://93.184.216.34/x"); err != nil || body != "ok" {
		t.Fatalf("public v4 literal: %q %v", body, err)
	}
	if body, err := get(t, g, "https://[2606:4700:4700::1111]/x"); err != nil || body != "ok" {
		t.Fatalf("public v6 literal: %q %v", body, err)
	}
	if d := w.dialed(); len(d) != 2 || d[0] != "93.184.216.34:443" || d[1] != "[2606:4700:4700::1111]:443" {
		t.Fatalf("dialed %v", d)
	}
	for _, u := range []string{"https://10.0.0.5/", "https://127.0.0.1:8443/"} {
		var np *NonPublicError
		if _, err := get(t, g, u); !errors.As(err, &np) {
			t.Errorf("%s: private literal needs a grant: %v", u, err)
		}
	}
	if len(w.dialed()) != 2 {
		t.Fatalf("private literals were dialed: %v", w.dialed())
	}
	if n := w.lookupCount("93.184.216.34") + w.lookupCount("10.0.0.5"); n != 0 {
		t.Fatalf("a literal is never sent to DNS: %d", n)
	}
	// weird spellings and mapped forms never even reach the allowlist
	for _, u := range []string{"https://2130706433/", "https://0x7f.1/", "https://[::ffff:7f00:1]/", "https://[::ffff:8.8.8.8]/"} {
		if _, err := get(t, g, u); !errors.Is(err, ErrAmbiguousURL) {
			t.Errorf("%s: want ErrAmbiguousURL, got %v", u, err)
		}
	}
	// a literal with a grant works (loopback test server stands in for a LAN service)
	g2 := w.guard(t, f, []string{"https://127.0.0.1:8443"}, []string{"127.0.0.1:8443"}, nil)
	if body, err := get(t, g2, "https://127.0.0.1:8443/x"); err != nil || body != "ok" {
		t.Fatalf("granted literal: %q %v", body, err)
	}
}

func TestIPv6AndMappedAnswersAndDialFallback(t *testing.T) {
	w := newWorld()
	f := startTLS(t, []string{"api.fake-a.test", "api.fake-b.test", "api.fake-c.test"}, nil, nil)
	w.answers["api.fake-a.test"] = [][]string{{"2606:4700:4700::1111"}}
	w.answers["api.fake-b.test"] = [][]string{{"::ffff:8.8.8.8"}}
	w.answers["api.fake-c.test"] = [][]string{{"2606:4700:4700::1111", "93.184.216.34"}}
	w.failDial["[2606:4700:4700::1111]:443"] = nil
	g := w.guard(t, f, []string{"https://api.fake-a.test", "https://api.fake-b.test", "https://api.fake-c.test"}, nil, nil)
	if _, err := get(t, g, "https://api.fake-a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := get(t, g, "https://api.fake-b.test/"); err != nil {
		t.Fatal(err)
	}
	if d := w.dialed(); len(d) != 2 || d[0] != "[2606:4700:4700::1111]:443" || d[1] != "8.8.8.8:443" {
		t.Fatalf("IPv6 is dialed bracketed and a mapped answer is dialed as the embedded IPv4: %v", d)
	}
	// the first address is unreachable: the next validated one is tried, nothing else
	w.mu.Lock()
	w.failDial["[2606:4700:4700::1111]:443"] = errors.New("network is unreachable")
	w.mu.Unlock()
	if _, err := get(t, g, "https://api.fake-c.test/"); err != nil {
		t.Fatal(err)
	}
	d := w.dialed()
	if len(d) != 4 || d[2] != "[2606:4700:4700::1111]:443" || d[3] != "93.184.216.34:443" {
		t.Fatalf("fallback order: %v", d)
	}
	onlyIPLiterals(t, d)
}

func TestPortsAreAuthorizedExactly(t *testing.T) {
	w := newWorld()
	f := startTLS(t, []string{"api.fake-a.test"}, nil, nil)
	w.answers["api.fake-a.test"] = [][]string{{"93.184.216.34"}}
	g := w.guard(t, f, []string{"https://api.fake-a.test:8443"}, nil, nil)
	for _, u := range []string{"https://api.fake-a.test/", "https://api.fake-a.test:443/", "https://api.fake-a.test:9443/", "http://api.fake-a.test:8443/"} {
		if _, err := get(t, g, u); !errors.Is(err, ErrNotAuthorized) {
			t.Errorf("%s: want ErrNotAuthorized, got %v", u, err)
		}
	}
	if len(w.dialed()) != 0 {
		t.Fatalf("dialed %v", w.dialed())
	}
	if body, err := get(t, g, "https://api.fake-a.test:8443/x"); err != nil || body != "ok" {
		t.Fatalf("%q %v", body, err)
	}
	if d := w.dialed(); len(d) != 1 || d[0] != "93.184.216.34:8443" {
		t.Fatalf("%v", d)
	}
}

func TestUserinfoAndHostHeaderTricksAreRefusedBeforeAnyDial(t *testing.T) {
	w := newWorld()
	f := startTLS(t, []string{"api.fake-a.test"}, nil, nil)
	w.answers["api.fake-a.test"] = [][]string{{"93.184.216.34"}}
	g := w.guard(t, f, []string{"https://api.fake-a.test"}, nil, nil)
	_, err := get(t, g, "https://user:secretpw@api.fake-a.test/")
	if !errors.Is(err, ErrAmbiguousURL) || strings.Contains(err.Error(), "secretpw") {
		t.Fatalf("userinfo: %v", err)
	}
	req, _ := http.NewRequest("GET", "https://api.fake-a.test/", nil)
	req.Host = "evil.example"
	if resp, err := g.Client().Do(req); !errors.Is(err, ErrNotAuthorized) {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatalf("a Host header that differs from the dialed host: %v", err)
	}
	if len(w.dialed()) != 0 || f.hits.Load() != 0 {
		t.Fatalf("dialed %v", w.dialed())
	}
}

func TestPrivateDestinationGrantSemantics(t *testing.T) {
	t.Run("without a grant a private answer is refused, with the exact grant it works over cleartext http", func(t *testing.T) {
		w := newWorld()
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { hits.Add(1); io.WriteString(rw, "tei") }))
		defer srv.Close()
		w.target = srv.Listener.Addr().String()
		w.answers["tei.fake.test"] = [][]string{{"10.0.0.9"}}
		g := w.guard(t, nil, []string{"https://tei.fake.test:8081"}, nil, nil)
		var np *NonPublicError
		if _, err := get(t, g, "https://tei.fake.test:8081/"); !errors.As(err, &np) {
			t.Fatalf("no grant: %v", err)
		}
		g2 := w.guard(t, nil, []string{"http://tei.fake.test:8081"}, []string{"tei.fake.test:8081"}, nil)
		if body, err := get(t, g2, "http://tei.fake.test:8081/v1/models"); err != nil || body != "tei" {
			t.Fatalf("granted: %q %v", body, err)
		}
		if d := w.dialed(); len(d) != 1 || d[0] != "10.0.0.9:8081" {
			t.Fatalf("%v", d)
		}
	})
	t.Run("a grant is exact host:port and never extends to other names or ports", func(t *testing.T) {
		w := newWorld()
		f := startTLS(t, []string{"tei.fake.test", "other.fake.test"}, nil, nil)
		w.answers["tei.fake.test"] = [][]string{{"10.0.0.9"}}
		w.answers["other.fake.test"] = [][]string{{"10.0.0.9"}}
		g := w.guard(t, f, []string{"https://tei.fake.test:8081", "https://tei.fake.test:9090", "https://other.fake.test:8081"}, []string{"tei.fake.test:8081"}, nil)
		var np *NonPublicError
		for _, u := range []string{"https://tei.fake.test:9090/", "https://other.fake.test:8081/"} {
			if _, err := get(t, g, u); !errors.As(err, &np) {
				t.Errorf("%s: %v", u, err)
			}
		}
		if len(w.dialed()) != 0 {
			t.Fatalf("%v", w.dialed())
		}
		if body, err := get(t, g, "https://tei.fake.test:8081/"); err != nil || body != "ok" {
			t.Fatalf("%q %v", body, err)
		}
	})
	t.Run("a grant lifts private ranges only, never metadata, multicast or unspecified", func(t *testing.T) {
		for name, ans := range map[string][]string{
			"metadata":      {"169.254.169.254"},
			"azure":         {"168.63.129.16"},
			"alibaba":       {"100.100.100.200"},
			"aws v6":        {"fd00:ec2::254"},
			"multicast":     {"224.0.0.1"},
			"unspecified":   {"0.0.0.0"},
			"mixed":         {"10.0.0.9", "169.254.169.254"},
			"nat64 private": {"64:ff9b::a00:9"},
		} {
			w := newWorld()
			f := startTLS(t, []string{"tei.fake.test"}, nil, nil)
			w.answers["tei.fake.test"] = [][]string{ans}
			g := w.guard(t, f, []string{"https://tei.fake.test:8081"}, []string{"tei.fake.test:8081"}, nil)
			var np *NonPublicError
			if _, err := get(t, g, "https://tei.fake.test:8081/"); !errors.As(err, &np) || len(w.dialed()) != 0 {
				t.Errorf("%s: %v dialed=%v", name, err, w.dialed())
			}
		}
		for name, ans := range map[string][]string{"loopback": {"127.0.0.1"}, "loopback v6": {"::1"}, "ula": {"fd00::9"}, "cgnat": {"100.64.9.9"}, "mapped private": {"::ffff:192.168.0.2"}, "link-local": {"169.254.7.7"}, "mixed with public": {"93.184.216.34", "10.0.0.9"}} {
			w := newWorld()
			f := startTLS(t, []string{"tei.fake.test"}, nil, nil)
			w.answers["tei.fake.test"] = [][]string{ans}
			g := w.guard(t, f, []string{"https://tei.fake.test:8081"}, []string{"tei.fake.test:8081"}, nil)
			if body, err := get(t, g, "https://tei.fake.test:8081/"); err != nil || body != "ok" {
				t.Errorf("%s with a grant: %q %v", name, body, err)
			}
		}
	})
	t.Run("a grant does not authorize the origin by itself", func(t *testing.T) {
		w := newWorld()
		f := startTLS(t, []string{"tei.fake.test"}, nil, nil)
		w.answers["tei.fake.test"] = [][]string{{"10.0.0.9"}}
		g := w.guard(t, f, []string{"https://api.example.com"}, []string{"tei.fake.test:8081"}, nil)
		if _, err := get(t, g, "https://tei.fake.test:8081/"); !errors.Is(err, ErrNotAuthorized) {
			t.Fatalf("%v", err)
		}
	})
}

func TestConnectionReuseNeverBypassesPolicy(t *testing.T) {
	w := newWorld()
	f := startTLS(t, []string{"tei.fake.test", "a.fake.test", "b.fake.test", "c.fake.test"}, nil, nil)
	w.answers["tei.fake.test"] = [][]string{{"10.0.0.9"}}
	for _, h := range []string{"a.fake.test", "b.fake.test", "c.fake.test"} {
		w.answers[h] = [][]string{{"93.184.216.34"}} // all three share one IP
	}
	allow := []string{"https://tei.fake.test:8081", "https://a.fake.test", "https://b.fake.test"}
	g := w.guard(t, f, allow, []string{"tei.fake.test:8081"}, nil)
	if _, err := get(t, g, "https://tei.fake.test:8081/"); err != nil {
		t.Fatal(err)
	}
	// revoke the grant: the pooled connection to the private address must not be reused
	var origins []Origin
	for _, a := range allow {
		o, _ := ParseOrigin(a)
		origins = append(origins, o)
	}
	if err := g.Update(origins, nil); err != nil {
		t.Fatal(err)
	}
	hits := f.hits.Load()
	var np *NonPublicError
	if _, err := get(t, g, "https://tei.fake.test:8081/"); !errors.As(err, &np) {
		t.Fatalf("after revoking the grant: %v", err)
	}
	if f.hits.Load() != hits {
		t.Fatal("the revoked destination still received a request over the pooled connection")
	}
	// removing an origin refuses it at once even though a connection to it is pooled
	if _, err := get(t, g, "https://a.fake.test/"); err != nil {
		t.Fatal(err)
	}
	if err := g.Update(origins[2:], nil); err != nil { // only b remains
		t.Fatal(err)
	}
	hits = f.hits.Load()
	if _, err := get(t, g, "https://a.fake.test/"); !errors.Is(err, ErrNotAuthorized) || f.hits.Load() != hits {
		t.Fatalf("removed origin: %v", err)
	}
	// a pooled connection is keyed by the authorized host: a second name on the same IP gets its own dial, an unlisted one none
	before := len(w.dialed())
	if _, err := get(t, g, "https://b.fake.test/"); err != nil {
		t.Fatal(err)
	}
	if len(w.dialed()) != before+1 {
		t.Fatalf("a different host must not ride on another host's connection: %v", w.dialed())
	}
	if _, err := get(t, g, "https://c.fake.test/"); !errors.Is(err, ErrNotAuthorized) || len(w.dialed()) != before+1 {
		t.Fatalf("an unlisted host sharing the pooled IP: %v", err)
	}
	if err := g.Update([]Origin{{"http", "x.fake.test", "80"}}, nil); err == nil {
		t.Fatal("Update must validate like New (http needs a grant)")
	}
}

func TestDeadlinesAreSeparate(t *testing.T) {
	ms := time.Millisecond
	setup := func(t *testing.T, h http.HandlerFunc, to Timeouts) (*Guard, *world) {
		w := newWorld()
		f := startTLS(t, []string{"api.fake-a.test"}, nil, h)
		w.answers["api.fake-a.test"] = [][]string{{"93.184.216.34"}}
		return w.guard(t, f, []string{"https://api.fake-a.test"}, nil, func(c *Config) { c.Timeouts = to }), w
	}
	t.Run("connect", func(t *testing.T) {
		w := newWorld()
		w.answers["api.fake-a.test"] = [][]string{{"93.184.216.34"}}
		g := w.guard(t, nil, []string{"https://api.fake-a.test"}, nil, func(c *Config) {
			c.Timeouts = Timeouts{Connect: 60 * ms}
			c.Dial = func(ctx context.Context, _, _ string) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }
		})
		start := time.Now()
		if _, err := get(t, g, "https://api.fake-a.test/"); err == nil || time.Since(start) > 3*time.Second {
			t.Fatalf("connect must give up on its own deadline: %v after %v", err, time.Since(start))
		}
	})
	t.Run("tls handshake", func(t *testing.T) {
		silent, _ := net.Listen("tcp", "127.0.0.1:0")
		defer silent.Close()
		go func() {
			for {
				c, err := silent.Accept()
				if err != nil {
					return
				}
				defer c.Close()
			}
		}()
		w := newWorld()
		w.answers["api.fake-a.test"] = [][]string{{"93.184.216.34"}}
		w.target = silent.Addr().String()
		g := w.guard(t, nil, []string{"https://api.fake-a.test"}, nil, func(c *Config) { c.Timeouts = Timeouts{TLSHandshake: 80 * ms, Connect: 5 * time.Second} })
		start := time.Now()
		_, err := get(t, g, "https://api.fake-a.test/")
		if err == nil || !strings.Contains(err.Error(), "TLS handshake timeout") || time.Since(start) > 3*time.Second {
			t.Fatalf("%v after %v", err, time.Since(start))
		}
	})
	t.Run("response header", func(t *testing.T) {
		g, _ := setup(t, func(rw http.ResponseWriter, r *http.Request) { time.Sleep(400 * ms); io.WriteString(rw, "late") }, Timeouts{ResponseHeader: 80 * ms})
		start := time.Now()
		if _, err := get(t, g, "https://api.fake-a.test/"); err == nil || time.Since(start) > 3*time.Second {
			t.Fatalf("%v after %v", err, time.Since(start))
		}
	})
	t.Run("stream idle", func(t *testing.T) {
		g, _ := setup(t, func(rw http.ResponseWriter, r *http.Request) {
			io.WriteString(rw, "a")
			rw.(http.Flusher).Flush()
			select {
			case <-time.After(1500 * ms):
			case <-r.Context().Done():
			}
			io.WriteString(rw, "b")
		}, Timeouts{StreamIdle: 100 * ms})
		resp, err := g.Client().Get("https://api.fake-a.test/")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if !errors.Is(err, ErrIdleTimeout) || string(b) != "a" {
			t.Fatalf("%q %v", b, err)
		}
	})
	t.Run("a slow but live stream is fine; total caps it", func(t *testing.T) {
		h := func(rw http.ResponseWriter, r *http.Request) {
			for i := 0; i < 40; i++ {
				if _, err := io.WriteString(rw, "x"); err != nil {
					return
				}
				rw.(http.Flusher).Flush()
				select {
				case <-time.After(20 * ms):
				case <-r.Context().Done():
					return
				}
			}
		}
		g, _ := setup(t, h, Timeouts{StreamIdle: 400 * ms, Total: 20 * time.Second})
		if b, err := get(t, g, "https://api.fake-a.test/"); err != nil || len(b) != 40 {
			t.Fatalf("live stream: %d %v", len(b), err)
		}
		// the same endless-looking stream, capped by the total deadline (generous enough for a slow, loaded test machine)
		g2, _ := setup(t, func(rw http.ResponseWriter, r *http.Request) {
			for {
				if _, err := io.WriteString(rw, "x"); err != nil {
					return
				}
				rw.(http.Flusher).Flush()
				select {
				case <-time.After(20 * ms):
				case <-r.Context().Done():
					return
				}
			}
		}, Timeouts{StreamIdle: 400 * ms, Total: 1500 * ms})
		resp, err := g2.Client().Get("https://api.fake-a.test/")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if _, err := io.ReadAll(resp.Body); !errors.Is(err, ErrTotalTimeout) {
			t.Fatalf("want ErrTotalTimeout, got %v", err)
		}
	})
	t.Run("defaults are filled and separate", func(t *testing.T) {
		d := DefaultTimeouts()
		if d.Connect <= 0 || d.TLSHandshake <= 0 || d.ResponseHeader <= 0 || d.StreamIdle <= 0 || d.Total <= 0 || d.PoolIdle <= 0 || d.ResponseHeader <= d.Connect {
			t.Fatalf("%+v", d)
		}
	})
}

func TestNewClientErrorsDoNotEchoURLs(t *testing.T) {
	w := newWorld()
	g := w.guard(t, nil, []string{"https://api.example.com"}, nil, nil)
	_, err := g.Authorize("https://user:secretpw@api.example.com/x")
	if err == nil || strings.Contains(err.Error(), "secretpw") {
		t.Fatalf("%v", err)
	}
}

func TestDefaultDialerReachesAGrantedLoopbackServerAndRefusesWithoutAGrant(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { io.WriteString(rw, "local") }))
	defer srv.Close()
	origin := "http://" + srv.Listener.Addr().String()
	o, err := ParseOrigin(origin)
	if err != nil {
		t.Fatal(err)
	}
	hp := HostPort{o.Host, o.Port}
	g, err := New(Config{Allow: []Origin{o}, Grants: []HostPort{hp}}) // real resolver and real dialer
	if err != nil {
		t.Fatal(err)
	}
	if body, err := get(t, g, origin+"/x"); err != nil || body != "local" {
		t.Fatalf("granted loopback through the default dialer: %q %v", body, err)
	}
	if err := g.Update([]Origin{{"https", o.Host, o.Port}}, nil); err != nil {
		t.Fatal(err)
	}
	var np *NonPublicError
	if _, err := get(t, g, "https://"+srv.Listener.Addr().String()+"/x"); !errors.As(err, &np) {
		t.Fatalf("without the grant the loopback address is refused: %v", err)
	}
}

func TestReviewHardening(t *testing.T) {
	t.Run("opaque URLs cannot smuggle another destination", func(t *testing.T) {
		w := newWorld()
		f := startTLS(t, []string{"a.fake.test", "b.fake.test"}, nil, nil)
		w.answers["a.fake.test"] = [][]string{{"93.184.216.34"}}
		w.answers["b.fake.test"] = [][]string{{"93.184.216.35"}}
		g := w.guard(t, f, []string{"https://a.fake.test", "https://b.fake.test"}, nil, nil)
		req, _ := http.NewRequest("GET", "https://b.fake.test/", nil)
		req.URL.Opaque = "//a.fake.test/"
		if resp, err := g.Transport().RoundTrip(req); !errors.Is(err, ErrAmbiguousURL) {
			if resp != nil {
				resp.Body.Close()
			}
			t.Fatalf("%v", err)
		}
		if len(w.dialed()) != 0 {
			t.Fatalf("dialed %v", w.dialed())
		}
	})
	t.Run("a Host entry in the header map, in any case, is refused", func(t *testing.T) {
		w := newWorld()
		f := startTLS(t, []string{"a.fake.test"}, nil, nil)
		w.answers["a.fake.test"] = [][]string{{"93.184.216.34"}}
		g := w.guard(t, f, []string{"https://a.fake.test"}, nil, nil)
		req, _ := g.NewRequest(context.Background(), "GET", "https://a.fake.test/", nil)
		req.Header["host"] = []string{"unlisted.test"}
		if resp, err := g.Client().Do(req); !errors.Is(err, ErrNotAuthorized) {
			if resp != nil {
				resp.Body.Close()
			}
			t.Fatalf("%v", err)
		}
	})
	t.Run("NewRequest validates the original string", func(t *testing.T) {
		w := newWorld()
		g := w.guard(t, nil, []string{"https://a.fake.test"}, nil, nil)
		for _, raw := range []string{"HTTPS://a.fake.test/", "https://a.fake.test/a\\b", "https://u:secretpw@a.fake.test/", "https://A.fake.test/"} {
			if _, err := g.NewRequest(context.Background(), "GET", raw, nil); err == nil {
				t.Errorf("%q accepted", raw)
			}
		}
		if _, err := g.NewRequest(context.Background(), "GET", "https://a.fake.test/ok?q=1", nil); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a 101 upgrade is refused and does not hang", func(t *testing.T) {
		w := newWorld()
		f := startTLS(t, []string{"a.fake.test"}, nil, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			c, _, err := rw.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer c.Close()
			io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n")
			time.Sleep(500 * time.Millisecond)
		}))
		w.answers["a.fake.test"] = [][]string{{"93.184.216.34"}}
		g := w.guard(t, f, []string{"https://a.fake.test"}, nil, nil)
		start := time.Now()
		if _, err := get(t, g, "https://a.fake.test/"); !errors.Is(err, ErrUpgrade) || time.Since(start) > 3*time.Second {
			t.Fatalf("%v after %v", err, time.Since(start))
		}
	})
	t.Run("deadlines also work over HTTP/2", func(t *testing.T) {
		w := newWorld()
		f := startFixture(t, []string{"a.fake.test"}, nil, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			io.WriteString(rw, "a")
			rw.(http.Flusher).Flush()
			select {
			case <-time.After(1500 * time.Millisecond):
			case <-r.Context().Done():
			}
		}), true)
		w.answers["a.fake.test"] = [][]string{{"93.184.216.34"}}
		g := w.guard(t, f, []string{"https://a.fake.test"}, nil, func(c *Config) { c.Timeouts = Timeouts{StreamIdle: 100 * time.Millisecond} })
		resp, err := g.Client().Get("https://a.fake.test/")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.ProtoMajor != 2 {
			t.Fatalf("expected HTTP/2, got %s", resp.Proto)
		}
		if _, err := io.ReadAll(resp.Body); !errors.Is(err, ErrIdleTimeout) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("buffered bytes are not handed out after the total deadline", func(t *testing.T) {
		w := newWorld()
		f := startTLS(t, []string{"a.fake.test"}, nil, nil)
		w.answers["a.fake.test"] = [][]string{{"93.184.216.34"}}
		g := w.guard(t, f, []string{"https://a.fake.test"}, nil, func(c *Config) { c.Timeouts = Timeouts{Total: 150 * time.Millisecond} })
		resp, err := g.Client().Get("https://a.fake.test/")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		time.Sleep(400 * time.Millisecond)
		if _, err := io.ReadAll(resp.Body); !errors.Is(err, ErrTotalTimeout) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("the caller's TLS verification callbacks are kept", func(t *testing.T) {
		w := newWorld()
		f := startTLS(t, []string{"a.fake.test"}, nil, nil)
		w.answers["a.fake.test"] = [][]string{{"93.184.216.34"}}
		g := w.guard(t, f, []string{"https://a.fake.test"}, nil, func(c *Config) {
			c.TLS.VerifyConnection = func(tls.ConnectionState) error { return errors.New("pinned certificate mismatch") }
		})
		if _, err := get(t, g, "https://a.fake.test/"); err == nil || !strings.Contains(err.Error(), "pinned certificate mismatch") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("a zone id is refused before unmapping", func(t *testing.T) {
		if Classify(netip.MustParseAddr("::ffff:8.8.8.8%eth0")) != ClassNever {
			t.Fatal("zoned addresses are never public")
		}
	})
}

// Phase 4 gap review (task 4.0): a private-destination grant is not HTTP permission. Cleartext needs its own
// exact http:// origin, and an http:// origin never authorizes the https:// spelling of the same host and port.
func TestGrantIsNotCleartextPermission(t *testing.T) {
	w := newWorld()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { hits.Add(1); io.WriteString(rw, "tei") }))
	defer srv.Close()
	w.target = srv.Listener.Addr().String()
	w.answers["tei.fake.test"] = [][]string{{"10.0.0.9"}}
	g := w.guard(t, nil, []string{"https://tei.fake.test:8081"}, []string{"tei.fake.test:8081"}, nil)
	if _, err := get(t, g, "http://tei.fake.test:8081/"); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("a grant must not turn on cleartext: %v", err)
	}
	g2 := w.guard(t, nil, []string{"http://tei.fake.test:8081"}, []string{"tei.fake.test:8081"}, nil)
	if _, err := get(t, g2, "https://tei.fake.test:8081/"); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("an http origin must not authorize https: %v", err)
	}
	if hits.Load() != 0 || len(w.dialed()) != 0 {
		t.Fatalf("refusals must happen before any dial: hits=%d dialed=%v", hits.Load(), w.dialed())
	}
}
