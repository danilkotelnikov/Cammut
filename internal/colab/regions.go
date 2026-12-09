package colab

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"cammut/internal/vault"
)

const (
	regionSecretPrefix = "COLAB_REGION_"
	maxRegions         = 16
)

type storedRegion struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	ProxyURL  string `json:"proxy_url"`
	CreatedAt string `json:"created_at"`
}

// RegionView is the secret-free view of one configured regional egress route.
type RegionView struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Direct   bool   `json:"direct,omitempty"`
	Scheme   string `json:"scheme,omitempty"`
	Host     string `json:"host,omitempty"`
	HasAuth  bool   `json:"has_auth,omitempty"`
}

// ProbeRequest specifies a multi-account, multi-region Colab GPU availability sweep.
type ProbeRequest struct {
	GPUs       []string `json:"gpus"`
	Accounts   []string `json:"accounts,omitempty"`
	Regions    []string `json:"regions,omitempty"`
	HighMem    *bool    `json:"high_mem,omitempty"`
	TryHighMem bool     `json:"try_high_mem,omitempty"`
	KeepFirst  bool     `json:"keep_first"`
	Session    string   `json:"session,omitempty"`
}

// ProbeAttempt records the outcome of one (region, account, accelerator) probe.
type ProbeAttempt struct {
	Account    string `json:"account"`
	AccountID  string `json:"account_id"`
	Region     string `json:"region"`
	GPU        string `json:"gpu"`
	HighMem    bool   `json:"high_mem,omitempty"`
	OK         bool   `json:"ok"`
	Active     bool   `json:"active,omitempty"`
	Kept       bool   `json:"kept,omitempty"`
	Session    string `json:"session,omitempty"`
	Zone       string `json:"zone,omitempty"`
	Hardware   string `json:"hardware,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Detail     string `json:"detail,omitempty"`
}

// ProbeResponse aggregates all probe attempts and any newly claimed runtime.
type ProbeResponse struct {
	Attempts []ProbeAttempt `json:"attempts"`
	Claimed  *SessionView   `json:"claimed,omitempty"`
}

var colabZonePrefixes = []struct {
	prefix string
	region string
}{
	{"euw4", "europe-west4"},
	{"euw1", "europe-west1"},
	{"euw2", "europe-west2"},
	{"euw3", "europe-west3"},
	{"euw6", "europe-west6"},
	{"euw8", "europe-west8"},
	{"euw9", "europe-west9"},
	{"euc1", "europe-central2"},
	{"eun1", "europe-north1"},
	{"use1", "us-east1"},
	{"use4", "us-east4"},
	{"use5", "us-east5"},
	{"usc1", "us-central1"},
	{"usw1", "us-west1"},
	{"usw2", "us-west2"},
	{"usw3", "us-west3"},
	{"usw4", "us-west4"},
	{"uss1", "us-south1"},
	{"ass1", "asia-southeast1"},
	{"ass2", "asia-southeast2"},
	{"ase1", "asia-east1"},
	{"ase2", "asia-east2"},
	{"asn1", "asia-northeast1"},
	{"asn2", "asia-northeast2"},
	{"asn3", "asia-northeast3"},
	{"asi1", "asia-south1"},
	{"asi2", "asia-south2"},
	{"aus1", "australia-southeast1"},
	{"sae1", "southamerica-east1"},
	{"nam1", "northamerica-northeast1"},
}

// extractColabZone derives the GCP region/zone from Colab's endpoint slug or runtime proxy URL.
func extractColabZone(endpoint, proxyURL string) string {
	var proxyRegion string
	if proxyURL != "" {
		if u, err := url.Parse(proxyURL); err == nil {
			host := strings.ToLower(u.Hostname())
			for _, suffix := range []string{".prod.r.colab.dev", ".prod.colab.dev", ".colab.googleusercontent.com"} {
				if strings.HasSuffix(host, suffix) {
					trimmed := strings.TrimSuffix(host, suffix)
					if dot := strings.LastIndexByte(trimmed, '.'); dot >= 0 && dot+1 < len(trimmed) {
						cand := trimmed[dot+1:]
						if strings.Contains(cand, "-") {
							proxyRegion = cand
						}
					}
					break
				}
			}
		}
	}

	ep := strings.ToLower(strings.TrimSpace(endpoint))
	rest := ""
	if idx := strings.Index(ep, "-hm-"); idx >= 0 {
		rest = ep[idx+4:]
	} else if idx := strings.Index(ep, "-s-"); idx >= 0 {
		rest = ep[idx+3:]
	}
	if rest != "" {
		slug := rest
		if dash := strings.IndexByte(rest, '-'); dash > 0 {
			slug = rest[:dash]
		}
		for _, zp := range colabZonePrefixes {
			if strings.HasPrefix(slug, zp.prefix) {
				rem := slug[len(zp.prefix):]
				if len(rem) > 0 && rem[0] >= 'a' && rem[0] <= 'z' {
					return zp.region + "-" + string(rem[0])
				}
				return zp.region
			}
		}
		if proxyRegion != "" {
			return proxyRegion
		}
		if len(slug) >= 3 && len(slug) <= 10 {
			return slug
		}
	}
	return proxyRegion
}

func validateRegionProxyURL(raw string, allowLoopback bool) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 {
		return nil, fmt.Errorf("%w: proxy URL is required", ErrBadInput)
	}
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c <= 0x20 || c == 0x7f {
			return nil, fmt.Errorf("%w: malformed proxy URL", ErrBadInput)
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("%w: proxy URL must be scheme://[user:pass@]host:port without path or query", ErrBadInput)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "socks5", "socks5h", "http", "https":
	default:
		return nil, fmt.Errorf("%w: proxy scheme must be socks5, socks5h, http, or https", ErrBadInput)
	}
	host := u.Hostname()
	portStr := u.Port()
	if host == "" || portStr == "" {
		return nil, fmt.Errorf("%w: proxy URL must specify host and port", ErrBadInput)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("%w: invalid proxy port", ErrBadInput)
	}
	if !allowLoopback {
		if ip := net.ParseIP(host); ip != nil && !ip.IsGlobalUnicast() && !ip.IsLoopback() {
			return nil, fmt.Errorf("%w: non-public proxy IP refused", ErrBadInput)
		}
	}
	return u, nil
}

func regionSecretName(id string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(id))))
	return regionSecretPrefix + strings.ToUpper(hex.EncodeToString(sum[:8]))
}

func (s *Service) colabHost() string {
	if u, err := url.Parse(s.colabBase); err == nil && u.Hostname() != "" {
		return strings.ToLower(u.Hostname())
	}
	return "colab.research.google.com"
}

func (s *Service) listStoredRegionsLocked() ([]storedRegion, error) {
	if s.v == nil {
		return nil, nil
	}
	meta, err := s.v.Meta()
	if err != nil {
		return nil, err
	}
	host := s.colabHost()
	var out []storedRegion
	for _, m := range meta {
		if !strings.HasPrefix(m.Name, regionSecretPrefix) {
			continue
		}
		raw, err := s.v.GetFor(m.Name, vault.PurposeOAuth, host)
		if err != nil || strings.TrimSpace(raw) == "" {
			continue
		}
		var sr storedRegion
		if json.Unmarshal([]byte(raw), &sr) == nil && sr.ID != "" && sr.ProxyURL != "" {
			out = append(out, sr)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func toRegionView(sr storedRegion) RegionView {
	rv := RegionView{
		ID:    sr.ID,
		Label: sr.Label,
	}
	if rv.Label == "" {
		rv.Label = sr.ID
	}
	if u, err := url.Parse(sr.ProxyURL); err == nil {
		rv.Scheme = strings.ToLower(u.Scheme)
		rv.Host = net.JoinHostPort(u.Hostname(), u.Port())
		rv.HasAuth = u.User != nil
	}
	return rv
}

// ListRegions returns the built-in direct egress route followed by all configured regional proxies.
func (s *Service) ListRegions() ([]RegionView, error) {
	s.mu.Lock()
	stored, err := s.listStoredRegionsLocked()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := []RegionView{{ID: "direct", Label: "Direct", Direct: true}}
	for _, sr := range stored {
		out = append(out, toRegionView(sr))
	}
	return out, nil
}

// UpsertRegion validates and seals a regional egress proxy into Vault.
func (s *Service) UpsertRegion(id, label, proxyURL string) (RegionView, error) {
	if s.v == nil {
		return RegionView{}, errors.New("colab: vault unavailable")
	}
	id = strings.ToLower(strings.TrimSpace(id))
	if !identRe.MatchString(id) || id == "direct" || id == "auto" {
		return RegionView{}, fmt.Errorf("%w: region id must match [a-z0-9._-] and cannot be 'direct' or 'auto'", ErrBadInput)
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = id
	}
	if len(label) > 64 {
		return RegionView{}, fmt.Errorf("%w: region label exceeds 64 characters", ErrBadInput)
	}
	u, err := validateRegionProxyURL(proxyURL, s.allowLocal)
	if err != nil {
		return RegionView{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	existing, err := s.listStoredRegionsLocked()
	if err != nil {
		return RegionView{}, err
	}
	found := false
	for _, sr := range existing {
		if sr.ID == id {
			found = true
			break
		}
	}
	if !found && len(existing) >= maxRegions {
		return RegionView{}, fmt.Errorf("%w: maximum of %d regional routes reached", ErrQuota, maxRegions)
	}
	sr := storedRegion{
		ID:        id,
		Label:     label,
		ProxyURL:  u.String(),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	raw, err := json.Marshal(sr)
	if err != nil {
		return RegionView{}, err
	}
	pol := vault.Policy{Purpose: vault.PurposeOAuth, Hosts: []string{s.colabHost()}}
	if err := s.v.PutWithPolicy(regionSecretName(id), string(raw), pol); err != nil {
		return RegionView{}, err
	}
	return toRegionView(sr), nil
}

// RemoveRegion deletes a configured regional egress proxy from Vault.
func (s *Service) RemoveRegion(id string) error {
	if s.v == nil {
		return errors.New("colab: vault unavailable")
	}
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" || id == "direct" || id == "auto" {
		return fmt.Errorf("%w: built-in direct route cannot be removed", ErrBadInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, err := s.listStoredRegionsLocked()
	if err != nil {
		return err
	}
	for _, sr := range existing {
		if sr.ID == id {
			_, derr := s.v.Delete(regionSecretName(sr.ID))
			return derr
		}
	}
	return fmt.Errorf("%w: region %q", ErrNotFound, id)
}

type regionRoute struct {
	id       string
	proxyURL string // "" means direct
}

// workingAPACRegions pins Ring-0 L4 allocation to the empirically verified APAC GPU routes (08.XII.2026).
var workingAPACRegions = []string{"eu-east", "ap-tok"}

func (s *Service) resolveRegionRoutes(selector string) ([]regionRoute, error) {
	s.mu.Lock()
	stored, err := s.listStoredRegionsLocked()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]storedRegion, len(stored))
	for _, sr := range stored {
		byID[sr.ID] = sr
	}
	sel := strings.ToLower(strings.TrimSpace(selector))
	if sel == "direct" {
		return []regionRoute{{id: "direct"}}, nil
	}
	if sel == "" || sel == "auto" {
		var apac []regionRoute
		for _, id := range workingAPACRegions {
			if sr, ok := byID[id]; ok {
				apac = append(apac, regionRoute{id: sr.ID, proxyURL: sr.ProxyURL})
			}
		}
		if len(apac) > 0 {
			return apac, nil
		}
		if len(stored) > 0 {
			routes := []regionRoute{{id: "direct"}}
			for _, sr := range stored {
				routes = append(routes, regionRoute{id: sr.ID, proxyURL: sr.ProxyURL})
			}
			return routes, nil
		}
		return []regionRoute{{id: "direct"}}, nil
	}
	if strings.Contains(sel, ",") {
		var routes []regionRoute
		seen := map[string]bool{}
		for _, part := range strings.Split(sel, ",") {
			key := strings.TrimSpace(part)
			if key == "" {
				continue
			}
			if key == "direct" && !seen["direct"] {
				seen["direct"] = true
				routes = append(routes, regionRoute{id: "direct"})
				continue
			}
			for _, sr := range stored {
				if (strings.EqualFold(sr.ID, key) || strings.EqualFold(sr.Label, key)) && !seen[sr.ID] {
					seen[sr.ID] = true
					routes = append(routes, regionRoute{id: sr.ID, proxyURL: sr.ProxyURL})
				}
			}
		}
		if len(routes) > 0 {
			return routes, nil
		}
	}
	for _, sr := range stored {
		if sr.ID == sel || strings.EqualFold(sr.Label, sel) {
			return []regionRoute{{id: sr.ID, proxyURL: sr.ProxyURL}}, nil
		}
	}
	return nil, fmt.Errorf("%w: region %q not configured", ErrNotFound, selector)
}

type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

func (s *Service) dialViaProxy(ctx context.Context, proxyRawURL, targetAddr string) (net.Conn, error) {
	if proxyRawURL == "" {
		return s.dialTarget(ctx, "tcp", targetAddr)
	}
	u, err := validateRegionProxyURL(proxyRawURL, s.allowLocal)
	if err != nil {
		return nil, err
	}
	targetHost, targetPortStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, fmt.Errorf("colab proxy: invalid target %q", targetAddr)
	}
	targetPort, err := strconv.Atoi(targetPortStr)
	if err != nil || targetPort < 1 || targetPort > 65535 {
		return nil, fmt.Errorf("colab proxy: invalid target port %q", targetPortStr)
	}

	proxyAddr := net.JoinHostPort(u.Hostname(), u.Port())
	var rawConn net.Conn
	if ip := net.ParseIP(u.Hostname()); (ip != nil && ip.IsLoopback()) || strings.EqualFold(u.Hostname(), "localhost") {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		rawConn, err = dialer.DialContext(ctx, "tcp", proxyAddr)
	} else {
		rawConn, err = s.dialTarget(ctx, "tcp", proxyAddr)
	}
	if err != nil {
		return nil, fmt.Errorf("colab proxy connect %s: %w", u.Hostname(), err)
	}

	conn := rawConn
	scheme := strings.ToLower(u.Scheme)
	if scheme == "https" {
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}
		if s.tlsCfg != nil {
			tlsCfg = s.tlsCfg.Clone()
			tlsCfg.ServerName = u.Hostname()
		}
		tlsConn := tls.Client(rawConn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			rawConn.Close()
			return nil, fmt.Errorf("colab proxy TLS handshake: %w", err)
		}
		conn = tlsConn
	}

	deadline := time.Now().Add(15 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	defer func() { _ = conn.SetDeadline(time.Time{}) }()

	switch scheme {
	case "socks5", "socks5h":
		if err := handshakeSOCKS5(conn, u.User, targetHost, uint16(targetPort)); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil

	case "http", "https":
		tunned, err := handshakeHTTPConnect(conn, u.User, net.JoinHostPort(targetHost, targetPortStr))
		if err != nil {
			conn.Close()
			return nil, err
		}
		return tunned, nil

	default:
		conn.Close()
		return nil, fmt.Errorf("colab proxy: unsupported scheme %q", scheme)
	}
}

func handshakeSOCKS5(conn net.Conn, user *url.Userinfo, host string, port uint16) error {
	if len(host) == 0 || len(host) > 255 {
		return errors.New("colab socks5: invalid target hostname")
	}
	var greet []byte
	if user != nil {
		greet = []byte{0x05, 0x02, 0x00, 0x02}
	} else {
		greet = []byte{0x05, 0x01, 0x00}
	}
	if _, err := conn.Write(greet); err != nil {
		return fmt.Errorf("colab socks5 greet: %w", err)
	}
	var choice [2]byte
	if _, err := io.ReadFull(conn, choice[:]); err != nil {
		return fmt.Errorf("colab socks5 method read: %w", err)
	}
	if choice[0] != 0x05 {
		return errors.New("colab socks5: unexpected protocol version")
	}
	switch choice[1] {
	case 0x00:
		// No authentication required.
	case 0x02:
		if user == nil {
			return errors.New("colab socks5: proxy requires credentials")
		}
		uname := user.Username()
		pass, _ := user.Password()
		if len(uname) > 255 || len(pass) > 255 {
			return errors.New("colab socks5: credentials exceed 255 bytes")
		}
		authBuf := make([]byte, 0, 3+len(uname)+len(pass))
		authBuf = append(authBuf, 0x01, byte(len(uname)))
		authBuf = append(authBuf, uname...)
		authBuf = append(authBuf, byte(len(pass)))
		authBuf = append(authBuf, pass...)
		if _, err := conn.Write(authBuf); err != nil {
			return fmt.Errorf("colab socks5 auth write: %w", err)
		}
		var authResp [2]byte
		if _, err := io.ReadFull(conn, authResp[:]); err != nil {
			return fmt.Errorf("colab socks5 auth read: %w", err)
		}
		if authResp[1] != 0x00 {
			return errors.New("colab socks5: proxy authentication rejected")
		}
	default:
		return errors.New("colab socks5: no acceptable auth method")
	}

	req := make([]byte, 0, 7+len(host))
	req = append(req, 0x05, 0x01, 0x00, 0x03, byte(len(host)))
	req = append(req, host...)
	var portBytes [2]byte
	binary.BigEndian.PutUint16(portBytes[:], port)
	req = append(req, portBytes[:]...)
	if _, err := conn.Write(req); err != nil {
		return fmt.Errorf("colab socks5 connect write: %w", err)
	}

	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return fmt.Errorf("colab socks5 reply read: %w", err)
	}
	if hdr[0] != 0x05 || hdr[1] != 0x00 {
		return fmt.Errorf("colab socks5: connect failed (code 0x%02x)", hdr[1])
	}
	var skip int
	switch hdr[3] {
	case 0x01:
		skip = 4 + 2
	case 0x04:
		skip = 16 + 2
	case 0x03:
		var dlen [1]byte
		if _, err := io.ReadFull(conn, dlen[:]); err != nil {
			return err
		}
		skip = int(dlen[0]) + 2
	default:
		return errors.New("colab socks5: unknown address type in reply")
	}
	if _, err := io.CopyN(io.Discard, conn, int64(skip)); err != nil {
		return err
	}
	return nil
}

func handshakeHTTPConnect(conn net.Conn, user *url.Userinfo, authority string) (net.Conn, error) {
	var b strings.Builder
	b.WriteString("CONNECT ")
	b.WriteString(authority)
	b.WriteString(" HTTP/1.1\r\nHost: ")
	b.WriteString(authority)
	b.WriteString("\r\n")
	if user != nil {
		pass, _ := user.Password()
		cred := base64.StdEncoding.EncodeToString([]byte(user.Username() + ":" + pass))
		b.WriteString("Proxy-Authorization: Basic ")
		b.WriteString(cred)
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
	if _, err := io.WriteString(conn, b.String()); err != nil {
		return nil, fmt.Errorf("colab http proxy connect: %w", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return nil, fmt.Errorf("colab http proxy response: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("colab http proxy returned HTTP %d", resp.StatusCode)
	}
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: io.MultiReader(io.LimitReader(br, int64(br.Buffered())), conn)}, nil
	}
	return conn, nil
}

func summarizeProbeErr(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "Timeout"
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "HTTP 503"), strings.Contains(s, "503"):
		return "No capacity (503)"
	case strings.Contains(s, "HTTP 412"):
		return "Session limit (412)"
	case strings.Contains(s, "HTTP 400"):
		return "Unsupported shape (400)"
	case strings.Contains(s, "HTTP 429"):
		return "Rate limit (429)"
	case strings.Contains(s, "HTTP 502"), strings.Contains(s, "HTTP 504"):
		return "Gateway error"
	case errors.Is(err, ErrUnauthorized):
		return "Auth error"
	case strings.Contains(s, "proxy"):
		return "Proxy error"
	default:
		if len(s) > 48 {
			return s[:48] + "..."
		}
		return s
	}
}
// Active runtimes already running on an account are reported safely and are never disturbed.
func (s *Service) ProbeGPUs(ctx context.Context, req ProbeRequest) (ProbeResponse, error) {
	gpus := req.GPUs
	if len(gpus) == 0 {
		gpus = []string{"A100", "L4", "G4", "H100"}
	}
	var cleanGPUs []string
	seenGPU := map[string]bool{}
	for _, g := range gpus {
		u := strings.ToUpper(strings.TrimSpace(g))
		if u == "" {
			continue
		}
		if !validGPUs[u] {
			return ProbeResponse{}, fmt.Errorf("%w: unsupported GPU %q (valid: T4, L4, G4, A100, H100)", ErrBadInput, g)
		}
		if !seenGPU[u] {
			seenGPU[u] = true
			cleanGPUs = append(cleanGPUs, u)
		}
	}
	if len(cleanGPUs) == 0 {
		return ProbeResponse{}, fmt.Errorf("%w: at least one GPU must be specified", ErrBadInput)
	}

	var routes []regionRoute
	if len(req.Regions) == 0 {
		var err error
		routes, err = s.resolveRegionRoutes("auto")
		if err != nil {
			return ProbeResponse{}, err
		}
	} else {
		seenR := map[string]bool{}
		for _, rSel := range req.Regions {
			rs, err := s.resolveRegionRoutes(rSel)
			if err != nil {
				return ProbeResponse{}, err
			}
			for _, r := range rs {
				if !seenR[r.id] {
					seenR[r.id] = true
					routes = append(routes, r)
				}
			}
		}
	}

	st, err := s.Status(ctx)
	if err != nil {
		return ProbeResponse{}, err
	}
	if len(st.Accounts) == 0 {
		return ProbeResponse{}, fmt.Errorf("%w: no Colab Pro+ accounts enrolled", ErrNotFound)
	}

	s.mu.Lock()
	pairs, err := s.listStoredAccountsLocked()
	s.mu.Unlock()
	if err != nil {
		return ProbeResponse{}, err
	}
	storedByID := map[string]storedAccount{}
	for _, p := range pairs {
		storedByID[p.acct.ID] = p.acct
	}

	acctFilter := map[string]bool{}
	for _, a := range req.Accounts {
		t := strings.ToLower(strings.TrimSpace(a))
		if t != "" && t != "auto" {
			acctFilter[t] = true
		}
	}

	sessionsByAcct := map[string][]SessionView{}
	for _, sv := range st.Sessions {
		sessionsByAcct[sv.AccountID] = append(sessionsByAcct[sv.AccountID], sv)
	}

	var idleAccts, busyAccts []AccountView
	for _, av := range st.Accounts {
		if av.Status != "online" {
			continue
		}
		if len(acctFilter) > 0 {
			if !acctFilter[strings.ToLower(av.ID)] && !acctFilter[strings.ToLower(av.Label)] && !acctFilter[strings.ToLower(av.Email)] {
				continue
			}
		}
		if len(sessionsByAcct[av.ID]) > 0 {
			busyAccts = append(busyAccts, av)
		} else {
			idleAccts = append(idleAccts, av)
		}
	}

	out := ProbeResponse{Attempts: []ProbeAttempt{}}

	// Report any already-running matching GPUs on busy accounts without disturbing them.
	for _, av := range busyAccts {
		for _, sv := range sessionsByAcct[av.ID] {
			out.Attempts = append(out.Attempts, ProbeAttempt{
				Account:   av.Label,
				AccountID: av.ID,
				Region:    "active",
				GPU:       sv.Accelerator,
				OK:        true,
				Active:    true,
				Kept:      true,
				Session:   sv.Session,
				Zone:      sv.Zone,
				Hardware:  sv.Hardware,
				Detail:    "Active",
			})
		}
	}

	if len(idleAccts) == 0 {
		return out, nil
	}

	for _, gpu := range cleanGPUs {
		hmModes := []bool{false}
		if req.HighMem != nil {
			hmModes = []bool{*req.HighMem}
			if req.TryHighMem {
				hmModes = append(hmModes, !*req.HighMem)
			}
		} else if highMemOnly[gpu] {
			hmModes = []bool{true}
		} else if req.TryHighMem || gpu == "A100" {
			hmModes = []bool{true, false}
		}
		for _, hm := range hmModes {
			for _, rt := range routes {
				for _, av := range idleAccts {
					if ctx.Err() != nil {
						return out, ctx.Err()
					}
					acct, ok := storedByID[av.ID]
					if !ok {
						continue
					}
					nbh, err := newNotebookHash()
					if err != nil {
						return out, err
					}
					sessAlias := strings.TrimSpace(req.Session)
					if sessAlias == "" || !req.KeepFirst {
						sessAlias = fmt.Sprintf("probe-%s-%s", strings.ToLower(gpu), av.ID)
					}

					t0 := time.Now()
					pctx, cancel := context.WithTimeout(ctx, 45*time.Second)
					sv, _, aerr := s.assignOnAccountViaProxy(pctx, acct, sessAlias, nbh, "GPU", gpu, hm, rt, true)
					cancel()
					dur := time.Since(t0).Milliseconds()

					if aerr != nil {
						out.Attempts = append(out.Attempts, ProbeAttempt{
							Account:    av.Label,
							AccountID:  av.ID,
							Region:     rt.id,
							GPU:        gpu,
							HighMem:    hm,
							OK:         false,
							DurationMS: dur,
							Detail:     summarizeProbeErr(aerr),
						})
						continue
					}

					if req.KeepFirst {
						out.Attempts = append(out.Attempts, ProbeAttempt{
							Account:    av.Label,
							AccountID:  av.ID,
							Region:     rt.id,
							GPU:        gpu,
							HighMem:    sv.HighMem,
							OK:         true,
							Kept:       true,
							Session:    sv.Session,
							Zone:       sv.Zone,
							Hardware:   sv.Hardware,
							DurationMS: dur,
							Detail:     "Claimed",
						})
						claimed := sv
						out.Claimed = &claimed
						return out, nil
					}

					// Cleanly release probe runtime so zero compute units are burned after verification.
					stopCtx, stopCancel := context.WithTimeout(context.Background(), 20*time.Second)
					_, _ = s.StopSession(stopCtx, sv.Session, sv.AccountID, false)
					stopCancel()

					out.Attempts = append(out.Attempts, ProbeAttempt{
						Account:    av.Label,
						AccountID:  av.ID,
						Region:     rt.id,
						GPU:        gpu,
						HighMem:    sv.HighMem,
						OK:         true,
						Kept:       false,
						Zone:       sv.Zone,
						Hardware:   sv.Hardware,
						DurationMS: dur,
						Detail:     "Available",
					})
				}
			}
		}
	}

	return out, nil
}
