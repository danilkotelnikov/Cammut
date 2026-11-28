// Package netguard is the one place Cammut decides where an outgoing HTTP request may go.
//
// A Guard holds an allowlist of exact scheme+host+port origins and a (usually empty) list of private-destination
// grants. Its Client and Transport
//   - authorize every request against the allowlist (exact scheme, host and port; no userinfo, no ambiguous spellings),
//   - never follow redirects and never read proxy settings from the environment,
//   - resolve the host themselves, refuse the whole answer if any address is not public (unless the exact host:port
//     carries a grant), and dial only the validated IP literal, so DNS cannot change between check and use,
//   - leave TLS verification and SNI on the original host name,
//   - apply separate connect, TLS-handshake, response-header, stream-idle and total deadlines.
//
// Changing the policy (Update) builds a fresh transport, so no pooled connection outlives the policy that allowed it.
//
// Corners cut on purpose: only the well-known NAT64 prefix 64:ff9b::/96 and 6to4 are decoded (a network-specific NAT64
// prefix cannot be recognised from the address alone: run this guard where DNS64 answers are not trusted, or add the
// prefix to never6); an IPv4-mapped AAAA answer is judged as its embedded IPv4, because Go's resolver hands IPv4 answers
// over in the same 16-byte form and the two cannot be told apart; host names must be lower-case ASCII (IDNA is not decoded, so a punycode label is judged as
// the literal string the allowlist names); the resolver is the system one unless injected.
package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

var (
	// ErrAmbiguousURL: the URL (or origin) is malformed or has more than one reasonable reading.
	ErrAmbiguousURL = errors.New("netguard: ambiguous or malformed URL")
	// ErrNotAuthorized: the scheme, host and port are not on the allowlist (or the Host header disagrees).
	ErrNotAuthorized = errors.New("netguard: destination not authorized")
	// ErrRedirect: a redirect response was refused.
	ErrRedirect = errors.New("netguard: redirects are refused")
	// ErrUpgrade: a 101 Switching Protocols answer was refused.
	ErrUpgrade = errors.New("netguard: protocol upgrades are refused")
	// ErrNoAddress: the host resolved to nothing.
	ErrNoAddress = errors.New("netguard: host resolved to no address")
	// ErrTotalTimeout and ErrIdleTimeout: the total or the stream-idle deadline expired.
	ErrTotalTimeout = errors.New("netguard: total deadline exceeded")
	ErrIdleTimeout  = errors.New("netguard: no data within the stream-idle deadline")
)

// NonPublicError: a resolved or literal address is not allowed for the destination.
type NonPublicError struct {
	Host string
	IP   netip.Addr
}

func (e *NonPublicError) Error() string {
	return fmt.Sprintf("netguard: %s is or resolves to a non-public address (%s)", e.Host, e.IP)
}

func ambiguous(why string) error { return fmt.Errorf("%w: %s", ErrAmbiguousURL, why) }

// ---- address classification -------------------------------------------------------------------------------------

// Class is the verdict on one IP address.
type Class int

const (
	// ClassPublic is routable internet space.
	ClassPublic Class = iota
	// ClassPrivate is loopback, RFC 1918, ULA, link-local and CGNAT space: refused unless the host:port holds a grant.
	ClassPrivate
	// ClassNever is never reachable, grant or not: unspecified, multicast, broadcast, reserved, documentation,
	// tunnel embeddings of anything non-public, and the cloud metadata addresses.
	ClassNever
)

func pfx(s string) netip.Prefix { return netip.MustParsePrefix(s) }

var (
	metadataAddrs = map[netip.Addr]bool{
		netip.MustParseAddr("169.254.169.254"):      true,
		netip.MustParseAddr("169.254.170.2"):        true,
		netip.AddrFrom4([4]byte{100, 100, 100, 200}): true, // Alibaba Cloud metadata
		netip.AddrFrom4([4]byte{168, 63, 129, 16}):   true, // Azure WireServer
		netip.AddrFrom4([4]byte{192, 0, 0, 192}):     true, // Oracle Cloud metadata
		netip.MustParseAddr("fd00:ec2::254"):         true,
	}
	never4 = []netip.Prefix{
		pfx("0.0.0.0/8"),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 0, 0, 0}), 24), // IETF protocol assignments
		pfx("192.0.2.0/24"),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 88, 99, 0}), 24), // RFC 3068 6to4 relay
		netip.PrefixFrom(netip.AddrFrom4([4]byte{198, 18, 0, 0}), 15), // RFC 2544 benchmarking
		pfx("198.51.100.0/24"),
		pfx("203.0.113.0/24"),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{224, 0, 0, 0}), 4), // multicast
		netip.PrefixFrom(netip.AddrFrom4([4]byte{240, 0, 0, 0}), 4), // reserved
	}
	private4 = []netip.Prefix{
		pfx("10.0.0.0/8"),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{100, 64, 0, 0}), 10), // RFC 6598 CGNAT
		pfx("127.0.0.0/8"),
		pfx("169.254.0.0/16"),
		pfx("172.16.0.0/12"),
		pfx("192.168.0.0/16"),
	}
	never6    = []netip.Prefix{pfx("::/96"), pfx("64:ff9b:1::/48"), pfx("2001::/23"), pfx("2001:db8::/32"), pfx("3fff::/20"), pfx("5f00::/16"), pfx("fec0::/10"), pfx("ff00::/8")}
	private6  = []netip.Prefix{pfx("::1/128"), pfx("fc00::/7"), pfx("fe80::/10")}
	global6   = pfx("2000::/3")
	loopback6 = netip.MustParseAddr("::1")
	nat64     = pfx("64:ff9b::/96")
	sixToFour = pfx("2002::/16")
)

func inAny(a netip.Addr, ps []netip.Prefix) bool {
	for _, p := range ps {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Classify judges one address. IPv4-mapped IPv6 is judged as its IPv4; NAT64 and 6to4 embeddings are public only when the
// embedded IPv4 is public.
func Classify(a netip.Addr) Class {
	if !a.IsValid() || a.Zone() != "" {
		return ClassNever
	}
	a = a.Unmap()
	if metadataAddrs[a] {
		return ClassNever
	}
	if a.Is4() {
		switch {
		case inAny(a, never4):
			return ClassNever
		case inAny(a, private4):
			return ClassPrivate
		}
		return ClassPublic
	}
	b := a.As16()
	switch {
	case nat64.Contains(a):
		return embedded(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
	case sixToFour.Contains(a):
		return embedded(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}))
	case a == loopback6:
		return ClassPrivate
	case inAny(a, never6):
		return ClassNever
	case inAny(a, private6):
		return ClassPrivate
	case global6.Contains(a):
		return ClassPublic
	}
	return ClassNever
}

func embedded(v4 netip.Addr) Class {
	if Classify(v4) == ClassPublic {
		return ClassPublic
	}
	return ClassNever
}

// IsPublicIP reports whether ip is routable internet space (see Classify).
func IsPublicIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	return ok && Classify(a) == ClassPublic
}

// ---- URL, origin and grant parsing ------------------------------------------------------------------------------

// Origin is one exact scheme+host+port. Host is lower-case ASCII, IPv6 without brackets; Port is always explicit.
type Origin struct{ Scheme, Host, Port string }

// HostPort names one network destination (used for private-destination grants).
type HostPort struct{ Host, Port string }

func (o Origin) HostPort() string { return net.JoinHostPort(o.Host, o.Port) }

func (o Origin) String() string {
	def := "443"
	if o.Scheme == "http" {
		def = "80"
	}
	h := o.Host
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	if o.Port == def {
		return o.Scheme + "://" + h
	}
	return o.Scheme + "://" + h + ":" + o.Port
}

const maxURLLen = 2048

// ParseURL strictly extracts the origin of an absolute http(s) URL. It refuses, rather than normalises, anything with more
// than one reading: userinfo, backslashes, control characters, fragments, percent-encoded or non-ASCII or upper-case hosts,
// trailing dots, zone ids, IPv4 spelled any way but dotted-quad, IPv4-mapped IPv6 literals, empty or non-canonical ports.
// Errors never contain the URL.
func ParseURL(raw string) (Origin, error) {
	if raw == "" || len(raw) > maxURLLen {
		return Origin{}, ambiguous("empty or over-long URL")
	}
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c <= 0x20 || c == 0x7f || c == '\\' || c == '#' {
			return Origin{}, ambiguous("control character, space, backslash or fragment")
		}
	}
	i := strings.Index(raw, "://")
	if i < 0 {
		return Origin{}, ambiguous("not an absolute URL")
	}
	scheme, rest := raw[:i], raw[i+3:]
	if scheme != "http" && scheme != "https" {
		return Origin{}, ambiguous("scheme must be http or https")
	}
	authority := rest
	if j := strings.IndexAny(rest, "/?"); j >= 0 {
		authority = rest[:j]
	}
	if authority == "" {
		return Origin{}, ambiguous("no host")
	}
	for i := 0; i < len(authority); i++ {
		switch c := authority[i]; {
		case c == '@':
			return Origin{}, ambiguous("userinfo")
		case c == '%':
			return Origin{}, ambiguous("percent-encoding in the host")
		case c >= 0x80:
			return Origin{}, ambiguous("non-ASCII host")
		case c >= 'A' && c <= 'Z':
			return Origin{}, ambiguous("upper-case host")
		}
	}
	host, port := authority, ""
	if strings.HasPrefix(authority, "[") {
		end := strings.IndexByte(authority, ']')
		if end < 0 {
			return Origin{}, ambiguous("unterminated IPv6 literal")
		}
		host = authority[1:end]
		switch tail := authority[end+1:]; {
		case tail == "":
		case tail[0] == ':':
			port = tail[1:]
			if port == "" {
				return Origin{}, ambiguous("empty port")
			}
		default:
			return Origin{}, ambiguous("junk after the IPv6 literal")
		}
		a, err := netip.ParseAddr(host)
		if err != nil || !a.Is6() || a.Is4In6() || a.Zone() != "" || a.String() != host {
			return Origin{}, ambiguous("IPv6 literal is not canonical, or is IPv4-mapped")
		}
	} else {
		if k := strings.IndexByte(authority, ':'); k >= 0 {
			host, port = authority[:k], authority[k+1:]
			if port == "" {
				return Origin{}, ambiguous("empty port")
			}
		}
		if err := checkHostname(host); err != nil {
			return Origin{}, err
		}
	}
	if port == "" {
		port = "443"
		if scheme == "http" {
			port = "80"
		}
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return Origin{}, ambiguous("port must be a canonical number in 1-65535")
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host != authority || u.Scheme != scheme || u.Fragment != "" {
		return Origin{}, ambiguous("the URL does not parse the way it reads")
	}
	return Origin{Scheme: scheme, Host: host, Port: port}, nil
}

func checkHostname(host string) error {
	if a, err := netip.ParseAddr(host); err == nil {
		if !a.Is4() || a.String() != host {
			return ambiguous("IP literal is not canonical dotted-quad IPv4 or bracketed IPv6")
		}
		return nil
	}
	if host == "" || len(host) > 253 {
		return ambiguous("empty or over-long host")
	}
	labels := strings.Split(host, ".")
	for _, l := range labels {
		if l == "" {
			return ambiguous("empty label (leading, doubled or trailing dot)")
		}
		if len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return ambiguous("bad label")
		}
		for i := 0; i < len(l); i++ {
			if c := l[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return ambiguous("host contains a character outside a-z, 0-9 and hyphen")
			}
		}
	}
	// A numeric last label is how every legacy IPv4 spelling (2130706433, 0x7f.1, 0177.0.0.1, 127.1) reads.
	last := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			allDigits = false
		}
	}
	if allDigits || strings.HasPrefix(last, "0x") {
		return ambiguous("numeric host that is not a canonical IPv4 address")
	}
	return nil
}

// ParseOrigin parses an allowlist entry: scheme://host[:port] and nothing else.
func ParseOrigin(raw string) (Origin, error) {
	o, err := ParseURL(raw)
	if err != nil {
		return Origin{}, err
	}
	if strings.IndexAny(raw[strings.Index(raw, "://")+3:], "/?") >= 0 {
		return Origin{}, ambiguous("an origin has no path or query")
	}
	return o, nil
}

// ParseHostPort parses a grant: host:port with an explicit port, nothing else.
func ParseHostPort(s string) (HostPort, error) {
	if strings.ContainsAny(s, "/?#@") || strings.Contains(s, "://") {
		return HostPort{}, ambiguous("a grant is exactly host:port")
	}
	if !strings.HasPrefix(s, "[") && strings.Count(s, ":") != 1 {
		return HostPort{}, ambiguous("a grant needs an explicit port")
	}
	o, err := ParseURL("https://" + s)
	if err != nil {
		return HostPort{}, err
	}
	if !strings.HasSuffix(s, ":"+o.Port) {
		return HostPort{}, ambiguous("a grant needs an explicit port")
	}
	return HostPort{o.Host, o.Port}, nil
}

// ---- configuration ----------------------------------------------------------------------------------------------

// Resolver is the DNS dependency (net.DefaultResolver satisfies it).
type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// Timeouts are separate deadlines; a zero field takes its value from DefaultTimeouts.
type Timeouts struct {
	Connect        time.Duration // resolving plus connecting (all addresses together)
	TLSHandshake   time.Duration
	ResponseHeader time.Duration // from the end of the request to the response headers
	StreamIdle     time.Duration // maximum silence while reading a response body
	Total          time.Duration // request start to body close
	PoolIdle       time.Duration // how long an idle kept-alive connection lives
}

// DefaultTimeouts suit non-streaming LLM calls; give streaming callers a longer Total.
func DefaultTimeouts() Timeouts {
	return Timeouts{Connect: 10 * time.Second, TLSHandshake: 10 * time.Second, ResponseHeader: 120 * time.Second,
		StreamIdle: 60 * time.Second, Total: 300 * time.Second, PoolIdle: 60 * time.Second}
}

// Config builds a Guard. Dial and Resolver are injection points for tests; leave them nil in production.
type Config struct {
	Allow    []Origin
	Grants   []HostPort
	Resolver Resolver
	Dial     func(ctx context.Context, network, addr string) (net.Conn, error) // receives validated IP literals only
	TLS      *tls.Config                                                       // roots/certs only; verification cannot be disabled
	Timeouts Timeouts
}

type policy struct {
	allow   map[Origin]bool
	allowHP map[HostPort]bool
	grants  map[HostPort]bool
}

func buildPolicy(allow []Origin, grants []HostPort) (*policy, error) {
	p := &policy{allow: map[Origin]bool{}, allowHP: map[HostPort]bool{}, grants: map[HostPort]bool{}}
	for _, g := range grants {
		canon, err := ParseHostPort(net.JoinHostPort(g.Host, g.Port))
		if err != nil || canon != g {
			return nil, fmt.Errorf("netguard: grant %q is not a canonical host:port", net.JoinHostPort(g.Host, g.Port))
		}
		p.grants[g] = true
	}
	for _, o := range allow {
		canon, err := ParseOrigin(o.String())
		if err != nil || canon != o || o.Port == "" {
			return nil, fmt.Errorf("netguard: origin %q is not canonical", o.String())
		}
		hp := HostPort{o.Host, o.Port}
		// Cleartext is a separate decision from reaching a private address: it is only ever allowed to a granted destination.
		if o.Scheme == "http" && !p.grants[hp] {
			return nil, fmt.Errorf("netguard: cleartext origin %s needs a private-destination grant for %s", o.String(), o.HostPort())
		}
		p.allow[o] = true
		p.allowHP[hp] = true
	}
	return p, nil
}

// epoch is one policy plus the transport that enforces it.
type epoch struct {
	pol *policy
	to  Timeouts
	tr  *http.Transport
}

// Guard enforces a Config. Safe for concurrent use.
type Guard struct {
	cfg Config
	to  Timeouts
	cur atomic.Pointer[epoch]
}

// New validates cfg and returns a Guard.
func New(cfg Config) (*Guard, error) {
	pol, err := buildPolicy(cfg.Allow, cfg.Grants)
	if err != nil {
		return nil, err
	}
	d := DefaultTimeouts()
	to := cfg.Timeouts
	for _, f := range []struct {
		got *time.Duration
		def time.Duration
	}{{&to.Connect, d.Connect}, {&to.TLSHandshake, d.TLSHandshake}, {&to.ResponseHeader, d.ResponseHeader},
		{&to.StreamIdle, d.StreamIdle}, {&to.Total, d.Total}, {&to.PoolIdle, d.PoolIdle}} {
		if *f.got <= 0 {
			*f.got = f.def
		}
	}
	if cfg.Resolver == nil {
		cfg.Resolver = net.DefaultResolver
	}
	g := &Guard{cfg: cfg, to: to}
	g.cur.Store(g.newEpoch(pol))
	return g, nil
}

// Update replaces the allowlist and grants. The old transport's idle connections are closed and never used again.
func (g *Guard) Update(allow []Origin, grants []HostPort) error {
	pol, err := buildPolicy(allow, grants)
	if err != nil {
		return err
	}
	old := g.cur.Swap(g.newEpoch(pol))
	old.tr.CloseIdleConnections()
	return nil
}

// CloseIdleConnections drops kept-alive connections (the next request dials and validates again).
func (g *Guard) CloseIdleConnections() { g.cur.Load().tr.CloseIdleConnections() }

// NewRequest builds a request after validating the ORIGINAL URL string strictly: net/http would normalise spellings that
// ParseURL refuses (an upper-case scheme, a raw backslash), so build requests through here, not http.NewRequest.
func (g *Guard) NewRequest(ctx context.Context, method, rawURL string, body io.Reader) (*http.Request, error) {
	if _, err := g.Authorize(rawURL); err != nil {
		return nil, err
	}
	return http.NewRequestWithContext(ctx, method, rawURL, body)
}

// Authorize checks a URL against the current policy without touching the network.
func (g *Guard) Authorize(raw string) (Origin, error) { return g.cur.Load().authorize(raw) }

func (e *epoch) authorize(raw string) (Origin, error) {
	o, err := ParseURL(raw)
	if err != nil {
		return Origin{}, err
	}
	if !e.pol.allow[o] {
		return Origin{}, fmt.Errorf("%w: %s", ErrNotAuthorized, o.String())
	}
	return o, nil
}

func (g *Guard) newEpoch(pol *policy) *epoch {
	e := &epoch{pol: pol, to: g.to}
	tlsCfg := &tls.Config{}
	if g.cfg.TLS != nil {
		tlsCfg = g.cfg.TLS.Clone()
	}
	tlsCfg.InsecureSkipVerify = false
	tlsCfg.ServerName = "" // the transport sets SNI and verification from the original host
	if tlsCfg.MinVersion < tls.VersionTLS12 {
		tlsCfg.MinVersion = tls.VersionTLS12
	}
	e.tr = &http.Transport{
		Proxy: nil, // never the environment
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return g.dial(ctx, e, network, addr)
		},
		TLSClientConfig:        tlsCfg,
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    g.to.TLSHandshake,
		ResponseHeaderTimeout:  g.to.ResponseHeader,
		IdleConnTimeout:        g.to.PoolIdle,
		ExpectContinueTimeout:  time.Second,
		MaxIdleConns:           32,
		MaxIdleConnsPerHost:    4,
		MaxResponseHeaderBytes: 1 << 20,
	}
	return e
}

// ---- dialing ----------------------------------------------------------------------------------------------------

const maxAddrs = 8

func (g *Guard) dial(ctx context.Context, e *epoch, network, addr string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("%w: network %q", ErrNotAuthorized, network)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ambiguous("dial address")
	}
	hp := HostPort{host, port}
	if !e.pol.allowHP[hp] { // defence in depth: only authorized host:port pairs are ever dialed
		return nil, fmt.Errorf("%w: %s", ErrNotAuthorized, addr)
	}
	granted := e.pol.grants[hp]
	ctx, cancel := context.WithTimeout(ctx, e.to.Connect)
	defer cancel()

	var ips []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{a}
	} else {
		ans, err := g.cfg.Resolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("netguard: resolving %s: %w", host, err)
		}
		for _, x := range ans {
			a, ok := netip.AddrFromSlice(x.IP)
			if !ok || x.Zone != "" {
				return nil, &NonPublicError{Host: host}
			}
			ips = append(ips, a.Unmap())
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNoAddress, host)
	}
	// One unacceptable address spoils the whole answer: an attacker-controlled name must not be able to steer the choice.
	for _, a := range ips {
		switch Classify(a) {
		case ClassPublic:
		case ClassPrivate:
			if !granted {
				return nil, &NonPublicError{Host: host, IP: a}
			}
		default:
			return nil, &NonPublicError{Host: host, IP: a}
		}
	}
	if len(ips) > maxAddrs {
		ips = ips[:maxAddrs]
	}
	dialer := g.cfg.Dial
	if dialer == nil {
		dialer = (&net.Dialer{KeepAlive: 30 * time.Second, Control: control(granted)}).DialContext
	}
	var last error
	for i, a := range ips {
		actx, acancel := ctx, context.CancelFunc(func() {})
		if dl, ok := ctx.Deadline(); ok { // fair share of what remains
			actx, acancel = context.WithTimeout(ctx, time.Until(dl)/time.Duration(len(ips)-i))
		}
		c, err := dialer(actx, "tcp", net.JoinHostPort(a.String(), port))
		acancel()
		if err == nil {
			return c, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, fmt.Errorf("netguard: connecting to %s: %w", host, last)
}

// control re-checks the address the kernel is actually asked to connect to (belt and braces for the default dialer).
func control(granted bool) func(network, address string, c syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return &NonPublicError{Host: address}
		}
		switch Classify(ap.Addr()) {
		case ClassPublic:
			return nil
		case ClassPrivate:
			if granted {
				return nil
			}
		}
		return &NonPublicError{Host: address, IP: ap.Addr()}
	}
}

// ResolvePublic resolves host and returns its addresses only if every one of them is public.
func ResolvePublic(ctx context.Context, host string, r Resolver) ([]net.IP, error) {
	if r == nil {
		r = net.DefaultResolver
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ans, err := r.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ans) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNoAddress, host)
	}
	out := make([]net.IP, 0, len(ans))
	for _, x := range ans {
		a, ok := netip.AddrFromSlice(x.IP)
		if !ok || x.Zone != "" || Classify(a) != ClassPublic {
			return nil, &NonPublicError{Host: host, IP: a}
		}
		out = append(out, x.IP)
	}
	return out, nil
}

// ---- the round tripper ------------------------------------------------------------------------------------------

// Transport returns the guarded RoundTripper (authorization, redirect refusal and deadlines on top of the pinned dialer).
func (g *Guard) Transport() http.RoundTripper { return rt{g} }

// Client returns an http.Client over Transport that refuses redirects. Total deadlines live in the transport, so
// Client.Timeout is left zero and callers may still pass a context deadline.
func (g *Guard) Client() *http.Client {
	return &http.Client{Transport: rt{g}, CheckRedirect: func(*http.Request, []*http.Request) error { return ErrRedirect }}
}

type rt struct{ g *Guard }

func closeReqBody(req *http.Request) {
	if req.Body != nil {
		req.Body.Close()
	}
}

func (r rt) RoundTrip(req *http.Request) (*http.Response, error) {
	e := r.g.cur.Load()
	if req.URL == nil {
		closeReqBody(req)
		return nil, ambiguous("no URL")
	}
	if req.Host != "" && req.Host != req.URL.Host {
		closeReqBody(req)
		return nil, fmt.Errorf("%w: the Host header differs from the URL host", ErrNotAuthorized)
	}
	for k := range req.Header {
		if strings.EqualFold(k, "Host") {
			closeReqBody(req)
			return nil, fmt.Errorf("%w: a Host entry in the header map", ErrNotAuthorized)
		}
	}
	if req.URL.Opaque != "" { // the transport would use the raw scheme and host, not the ones that were authorized
		closeReqBody(req)
		return nil, ambiguous("opaque URL")
	}
	if _, err := e.authorize(req.URL.String()); err != nil {
		closeReqBody(req)
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(req.Context())
	var bodyRef atomic.Pointer[body]
	total := time.AfterFunc(e.to.Total, func() {
		cancel(ErrTotalTimeout)
		if b := bodyRef.Load(); b != nil {
			b.rc.Close() // wakes a blocked Read even when the transport would not notice the cancellation (HTTP/2 flow control)
		}
	})
	resp, err := e.tr.RoundTrip(req.WithContext(ctx))
	if err != nil {
		total.Stop()
		if c := context.Cause(ctx); errors.Is(c, ErrTotalTimeout) {
			err = fmt.Errorf("%w: %v", ErrTotalTimeout, err)
		}
		cancel(err)
		return nil, err
	}
	if resp.StatusCode == http.StatusSwitchingProtocols { // an upgraded connection would outlive every deadline here
		resp.Body.Close()
		total.Stop()
		cancel(ErrUpgrade)
		return nil, ErrUpgrade
	}
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if resp.Header.Get("Location") != "" {
			resp.Body.Close()
			total.Stop()
			cancel(ErrRedirect)
			return nil, ErrRedirect
		}
	}
	b := &body{rc: resp.Body, ctx: ctx, cancel: cancel, total: total, idle: e.to.StreamIdle}
	b.timer = time.AfterFunc(b.idle, func() { cancel(ErrIdleTimeout); b.rc.Close() })
	b.timer.Stop()
	bodyRef.Store(b)
	resp.Body = b
	return resp, nil
}

// body enforces the stream-idle deadline (silence while a Read is waiting) and releases the total timer.
type body struct {
	rc     io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	total  *time.Timer
	timer  *time.Timer
	idle   time.Duration
}

func (b *body) Read(p []byte) (int, error) {
	if b.ctx.Err() != nil { // buffered bytes must not be handed out after a deadline or a cancellation
		return 0, context.Cause(b.ctx)
	}
	b.timer.Reset(b.idle)
	n, err := b.rc.Read(p)
	b.timer.Stop()
	if err != nil && err != io.EOF {
		if c := context.Cause(b.ctx); errors.Is(c, ErrIdleTimeout) || errors.Is(c, ErrTotalTimeout) {
			err = c
		}
	}
	return n, err
}

func (b *body) Close() error {
	b.timer.Stop()
	b.total.Stop()
	err := b.rc.Close()
	b.cancel(nil)
	return err
}
