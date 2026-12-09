// Package colab manages multi-account Google Colab Pro+ runtimes, Jupyter kernel execution, and file I/O.
package colab

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"cammut/internal/netguard"
	"cammut/internal/store"
	"cammut/internal/vault"
)

var (
	ErrBadInput     = errors.New("bad input")
	ErrNotFound     = errors.New("not found")
	ErrQuota        = errors.New("quota or entitlement exceeded")
	ErrUnauthorized = errors.New("account authorization failed")
)

const (
	// Official Google Cloud SDK public client used by googlecolab/google-colab-cli for remote PKCE auth.
	oauthClientID     = "764086051850-6qr4p6gpi6hn506pt8ejuq83di341hur.apps.googleusercontent.com" // privacy-scan: allow
	oauthClientSecret = "d-FL95Q19q7MQmFpd7hHD0Ty"
	oauthRedirectURI  = "https://sdk.cloud.google.com/applicationdefaultauthcode.html"
	oauthAuthURL      = "https://accounts.google.com/o/oauth2/auth"

	defaultTokenURL    = "https://oauth2.googleapis.com/token"
	defaultUserInfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
	defaultColabURL    = "https://colab.research.google.com"

	colabClientAgent = "colab-cli"
	secretPrefix     = "COLAB_ACCT_"
	metaSessionsKey  = "colab_sessions"
	maxAccounts      = 16
	maxHTTPBody      = 16 << 20
	defaultExecWait  = 180 * time.Second
	maxExecWait      = 290 * time.Second
)

var (
	oauthScopes = strings.Join([]string{
		"openid",
		"https://www.googleapis.com/auth/userinfo.profile",
		"https://www.googleapis.com/auth/userinfo.email",
		"https://www.googleapis.com/auth/cloud-platform",
		"https://www.googleapis.com/auth/colaboratory",
		"https://www.googleapis.com/auth/drive.file",
	}, " ")

	validGPUs = map[string]bool{
		"T4": true, "L4": true, "G4": true, "A100": true, "H100": true,
	}
	validTPUs = map[string]string{
		"V5E1": "V5E1", "V5E-1": "V5E1",
		"V6E1": "V6E1", "V6E-1": "V6E1",
	}
	highMemOnly = map[string]bool{
		"G4": true, "H100": true, "V5E1": true, "V6E1": true,
	}
	identRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,47}$`)
)

// Options configures the Colab service. Leave URLs, Resolver, Dial, and TLS empty in production.
type Options struct {
	Store                *store.Store
	Vault                *vault.Vault
	TokenURL             string
	UserInfoURL          string
	ColabBaseURL         string
	Resolver             netguard.Resolver
	Dial                 func(ctx context.Context, network, addr string) (net.Conn, error)
	TLS                  *tls.Config
	AllowLoopbackRuntime bool // test-only: permits 127.0.0.1 httptest TLS servers
}

type storedAccount struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Email        string `json:"email"`
	Sub          string `json:"sub"`
	RefreshToken string `json:"refresh_token"`
	CreatedAt    string `json:"created_at"`
}

type oauthStatePayload struct {
	Verifier string `json:"verifier"`
	UserID   int64  `json:"user_id"`
	Label    string `json:"label"`
}

type tokenCacheEntry struct {
	accessToken string
	expiresAt   time.Time
}

type proxyCacheEntry struct {
	url       string
	token     string
	expiresAt time.Time
}

type persistedSession struct {
	Session      string `json:"session"`
	AccountID    string `json:"account_id"`
	Endpoint     string `json:"endpoint"`
	Zone         string `json:"zone,omitempty"`
	NotebookHash string `json:"nbh,omitempty"`
	Accelerator  string `json:"accelerator,omitempty"`
	Variant      string `json:"variant,omitempty"`
	HighMem      bool   `json:"high_mem,omitempty"`
	KernelID     string `json:"kernel_id,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
}

// AccountView is the safe, secret-free representation of one enrolled Colab Pro+ account.
type AccountView struct {
	ID               string   `json:"id"`
	Label            string   `json:"label"`
	Email            string   `json:"email"`
	Status           string   `json:"status"` // "online" | "error"
	CCUBalance       float64  `json:"ccu_balance"`
	BurnRateHourly   float64  `json:"burn_rate_hourly"`
	AssignmentsCount int      `json:"assignments_count"`
	EligibleGPUs     []string `json:"eligible_gpus,omitempty"`
	EligibleTPUs     []string `json:"eligible_tpus,omitempty"`
	CreatedAt        string   `json:"created_at,omitempty"`
	Error            string   `json:"error,omitempty"`
}

// SessionView describes one active Colab runtime without exposing proxy or OAuth tokens.
type SessionView struct {
	Session     string `json:"session"`
	AccountID   string `json:"account_id"`
	Account     string `json:"account"`
	Email       string `json:"email,omitempty"`
	Endpoint    string `json:"endpoint"`
	Zone        string `json:"zone,omitempty"`
	Variant     string `json:"variant"`
	Accelerator string `json:"accelerator"`
	HighMem     bool   `json:"high_mem"`
	Hardware    string `json:"hardware"`
	CreatedAt   string `json:"created_at,omitempty"`
}

// PoolSummary aggregates capacity across all enrolled Colab Pro+ accounts.
type PoolSummary struct {
	TotalAccounts   int     `json:"total_accounts"`
	OnlineAccounts  int     `json:"online_accounts"`
	TotalCCUBalance float64 `json:"total_ccu_balance"`
	TotalBurnHourly float64 `json:"total_burn_hourly"`
	ActiveSessions  int     `json:"active_sessions"`
}

// StatusResponse is returned by both the admin console and colab_accounts.
type StatusResponse struct {
	Pool     PoolSummary   `json:"pool"`
	Accounts []AccountView `json:"accounts"`
	Sessions []SessionView `json:"sessions"`
	Regions  []RegionView  `json:"regions,omitempty"`
}

// AuthStartResponse holds the Google remote PKCE authorization URL and CSRF state token.
type AuthStartResponse struct {
	AuthURL string `json:"auth_url"`
	State   string `json:"state"`
	Label   string `json:"label"`
}

// AssignRequest describes a requested Colab runtime allocation.
type AssignRequest struct {
	Session string `json:"session"`
	Account string `json:"account"`          // "auto" (default), account id, label, or email
	Region  string `json:"region,omitempty"` // "auto" (default), "direct", or configured region id
	GPU     string `json:"gpu"`              // T4, L4, G4, A100, H100
	TPU     string `json:"tpu"`              // v5e1, v6e1
	HighMem bool   `json:"high_mem"`
}

// ExecResult is the structured result of Python or shell execution on a Colab kernel.
type ExecResult struct {
	OK          bool   `json:"ok"`
	Status      string `json:"status"`
	ExitCode    int    `json:"exit_code"`
	Stdout      string `json:"stdout"`
	Stderr      string `json:"stderr"`
	DisplayText string `json:"display_text,omitempty"`
	Error       string `json:"error,omitempty"`
	DurationMS  int64  `json:"duration_ms"`
	Session     string `json:"session"`
	AccountID   string `json:"account_id"`
	Hardware    string `json:"hardware"`
}

// FileEntry describes one remote file or directory under /content.
type FileEntry struct {
	Name         string `json:"name"`
	Path         string `json:"path"`
	Type         string `json:"type"`
	Size         int64  `json:"size,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
}

// Service coordinates multi-account Colab OAuth, runtime lifecycle, and Jupyter execution.
type Service struct {
	st          *store.Store
	v           *vault.Vault
	tokenURL    string
	tokenHost   string
	userInfoURL string
	colabBase   string
	resolver    netguard.Resolver
	customDial  func(ctx context.Context, network, addr string) (net.Conn, error)
	tlsCfg      *tls.Config
	allowLocal  bool

	mu         sync.Mutex
	tokCache   map[string]tokenCacheEntry
	proxyCache map[string]proxyCacheEntry // key: accountID + "|" + endpoint
	sessions   map[string]persistedSession
	inflight   map[string]int
}

func New(opts Options) *Service {
	if opts.TokenURL == "" {
		opts.TokenURL = defaultTokenURL
	}
	if opts.UserInfoURL == "" {
		opts.UserInfoURL = defaultUserInfoURL
	}
	if opts.ColabBaseURL == "" {
		opts.ColabBaseURL = defaultColabURL
	}
	if opts.Resolver == nil {
		opts.Resolver = net.DefaultResolver
	}
	tokHost := "oauth2.googleapis.com"
	if u, err := url.Parse(opts.TokenURL); err == nil && u.Hostname() != "" {
		tokHost = strings.ToLower(u.Hostname())
	}
	s := &Service{
		st:          opts.Store,
		v:           opts.Vault,
		tokenURL:    strings.TrimRight(opts.TokenURL, "/"),
		tokenHost:   tokHost,
		userInfoURL: strings.TrimRight(opts.UserInfoURL, "/"),
		colabBase:   strings.TrimRight(opts.ColabBaseURL, "/"),
		resolver:    opts.Resolver,
		customDial:  opts.Dial,
		tlsCfg:      opts.TLS,
		allowLocal:  opts.AllowLoopbackRuntime,
		tokCache:    map[string]tokenCacheEntry{},
		proxyCache:  map[string]proxyCacheEntry{},
		sessions:    map[string]persistedSession{},
		inflight:    map[string]int{},
	}
	s.loadSessionsLocked()
	return s
}

func (s *Service) loadSessionsLocked() {
	if s.st == nil {
		return
	}
	raw, ok, err := s.st.GetMeta(metaSessionsKey)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return
	}
	var m map[string]persistedSession
	if json.Unmarshal([]byte(raw), &m) == nil && m != nil {
		s.sessions = m
	}
}

func (s *Service) saveSessionsLocked() {
	if s.st == nil {
		return
	}
	b, err := json.Marshal(s.sessions)
	if err == nil {
		_ = s.st.PutMeta(metaSessionsKey, string(b))
	}
}

// ---- Guarded HTTP & Dialing ----------------------------------------------------------------------

func (s *Service) dialTarget(ctx context.Context, network, addr string) (net.Conn, error) {
	if s.customDial != nil {
		return s.customDial(ctx, network, addr)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("colab: invalid address %q", addr)
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if s.allowLocal {
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		}
		if strings.EqualFold(host, "localhost") {
			return dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port))
		}
	}
	if ip := net.ParseIP(host); ip != nil {
		if !netguard.IsPublicIP(ip) {
			return nil, fmt.Errorf("colab: non-public IP literal refused")
		}
		return dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
	}
	ips, err := netguard.ResolvePublic(ctx, host, s.resolver)
	if err != nil {
		return nil, fmt.Errorf("colab: resolve %s: %w", host, err)
	}
	var lastErr error
	for _, ip := range ips {
		c, derr := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		if derr == nil {
			return c, nil
		}
		lastErr = derr
	}
	return nil, fmt.Errorf("colab: connect %s: %w", host, lastErr)
}

func (s *Service) httpClient(timeout time.Duration) *http.Client {
	return s.httpClientViaProxy(timeout, "")
}

func (s *Service) httpClientViaProxy(timeout time.Duration, proxyURL string) *http.Client {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if s.tlsCfg != nil {
		tlsCfg = s.tlsCfg.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS12 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
	}
	dialFn := s.dialTarget
	if proxyURL != "" {
		dialFn = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return s.dialViaProxy(ctx, proxyURL, addr)
		}
	}
	tr := &http.Transport{
		Proxy:                 nil, // never consult environment proxies
		DialContext:           dialFn,
		TLSClientConfig:       tlsCfg,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConnsPerHost:   4,
	}
	return &http.Client{
		Transport:     tr,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("colab: redirects are refused") },
	}
}

func validateRuntimeProxyURL(raw string, allowLoopback bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 1024 {
		return "", errors.New("colab: invalid runtime proxy URL")
	}
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c <= 0x20 || c == 0x7f || c == '\\' || c == '#' {
			return "", errors.New("colab: malformed runtime proxy URL")
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("colab: runtime proxy URL must be clean https without credentials or query")
	}
	host := u.Hostname()
	if host == "" || host != strings.ToLower(host) {
		return "", errors.New("colab: runtime proxy hostname must be lowercase ASCII")
	}
	port := u.Port()
	if allowLoopback && (host == "127.0.0.1" || host == "localhost") {
		return strings.TrimRight(u.String(), "/"), nil
	}
	if port != "" && port != "443" {
		return "", errors.New("colab: runtime proxy port must be 443")
	}
	if net.ParseIP(host) != nil {
		return "", errors.New("colab: runtime proxy IP literal refused")
	}
	allowedColabDev := strings.HasSuffix(host, ".colab.dev") &&
		len(host) > len(".colab.dev") &&
		host != "prod.colab.dev" &&
		host != "r.colab.dev" &&
		host != "prod.r.colab.dev"
	allowedDomain := host == "colab.research.google.com" ||
		allowedColabDev ||
		(strings.HasSuffix(host, ".colab.googleusercontent.com") && len(host) > len(".colab.googleusercontent.com"))
	if !allowedDomain {
		return "", fmt.Errorf("colab: untrusted runtime proxy domain %q", host)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// ---- OAuth PKCE Multi-Account Enrollment ---------------------------------------------------------

func randomTokenURLSafe(bytesLen int) (string, error) {
	b := make([]byte, bytesLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func normalizeLabel(label string) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", nil
	}
	if !identRe.MatchString(label) || strings.EqualFold(label, "auto") {
		return "", fmt.Errorf("%w: label must match [A-Za-z0-9._-] (1-48 chars) and not be 'auto'", ErrBadInput)
	}
	return label, nil
}

// StartAuth creates a 10-minute PKCE challenge bound to userID and returns the Google authorization link.
func (s *Service) StartAuth(userID int64, label string) (AuthStartResponse, error) {
	if s.st == nil || s.v == nil {
		return AuthStartResponse{}, errors.New("colab: vault or store unavailable")
	}
	cleanLabel, err := normalizeLabel(label)
	if err != nil {
		return AuthStartResponse{}, err
	}
	verifier, err := randomTokenURLSafe(32)
	if err != nil {
		return AuthStartResponse{}, err
	}
	state, err := randomTokenURLSafe(24)
	if err != nil {
		return AuthStartResponse{}, err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	payloadBytes, _ := json.Marshal(oauthStatePayload{
		Verifier: verifier,
		UserID:   userID,
		Label:    cleanLabel,
	})
	if err := s.st.PutOAuthState(store.HashToken(state), string(payloadBytes), time.Now().Add(10*time.Minute)); err != nil {
		return AuthStartResponse{}, err
	}

	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", oauthClientID)
	q.Set("redirect_uri", oauthRedirectURI)
	q.Set("scope", oauthScopes)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("access_type", "offline")
	q.Set("prompt", "consent")
	q.Set("token_usage", "remote")

	return AuthStartResponse{
		AuthURL: oauthAuthURL + "?" + q.Encode(),
		State:   state,
		Label:   cleanLabel,
	}, nil
}

func extractAuthCode(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		if u, err := url.Parse(raw); err == nil {
			if c := strings.TrimSpace(u.Query().Get("code")); c != "" {
				return c
			}
		}
	}
	if strings.Contains(raw, "code=") {
		if q, err := url.ParseQuery(strings.TrimPrefix(raw, "?")); err == nil {
			if c := strings.TrimSpace(q.Get("code")); c != "" {
				return c
			}
		}
	}
	return raw
}

// CompleteAuth exchanges the pasted Google authorization code, verifies caller identity binding, and seals the account into Vault.
func (s *Service) CompleteAuth(ctx context.Context, userID int64, state, rawCode, labelOverride string) (AccountView, error) {
	if s.st == nil || s.v == nil {
		return AccountView{}, errors.New("colab: vault or store unavailable")
	}
	state = strings.TrimSpace(state)
	code := extractAuthCode(rawCode)
	if state == "" || code == "" {
		return AccountView{}, fmt.Errorf("%w: state and authorization code are required", ErrBadInput)
	}
	overrideLabel, err := normalizeLabel(labelOverride)
	if err != nil {
		return AccountView{}, err
	}

	rawPayload, valid, err := s.st.TakeOAuthState(store.HashToken(state), time.Now())
	if err != nil {
		return AccountView{}, err
	}
	if !valid || rawPayload == "" {
		return AccountView{}, fmt.Errorf("%w: authorization session expired or invalid; request a new link", ErrBadInput)
	}
	var stPayload oauthStatePayload
	if err := json.Unmarshal([]byte(rawPayload), &stPayload); err != nil || stPayload.Verifier == "" {
		return AccountView{}, fmt.Errorf("%w: invalid authorization state", ErrBadInput)
	}
	if stPayload.UserID != userID {
		return AccountView{}, fmt.Errorf("%w: authorization state belongs to a different user", ErrUnauthorized)
	}

	form := url.Values{}
	form.Set("client_id", oauthClientID)
	form.Set("client_secret", oauthClientSecret)
	form.Set("code", code)
	form.Set("code_verifier", stPayload.Verifier)
	form.Set("grant_type", "authorization_code")
	form.Set("redirect_uri", oauthRedirectURI)

	cl := s.httpClient(20 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return AccountView{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		return AccountView{}, fmt.Errorf("token exchange failed: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return AccountView{}, fmt.Errorf("%w: Google token exchange rejected code (HTTP %d)", ErrBadInput, resp.StatusCode)
	}

	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Scope        string `json:"scope"`
	}
	if err := json.Unmarshal(body, &tokResp); err != nil || tokResp.AccessToken == "" {
		return AccountView{}, fmt.Errorf("%w: malformed token response from Google", ErrBadInput)
	}
	if tokResp.RefreshToken == "" {
		return AccountView{}, fmt.Errorf("%w: Google did not issue a refresh token; approve offline consent and retry", ErrBadInput)
	}
	if tokResp.Scope != "" && !strings.Contains(tokResp.Scope, "colaboratory") {
		return AccountView{}, fmt.Errorf("%w: granted token lacks Google Colaboratory scope", ErrBadInput)
	}

	email, sub, err := s.fetchUserInfo(ctx, cl, tokResp.AccessToken)
	if err != nil {
		return AccountView{}, err
	}

	s.mu.Lock()
	existing, err := s.listStoredAccountsLocked()
	if err != nil {
		s.mu.Unlock()
		return AccountView{}, err
	}
	var chosenID string
	var chosenSecret string
	var createdAt string
	var prevLabel string
	for _, item := range existing {
		if (sub != "" && item.acct.Sub == sub) || (email != "" && strings.EqualFold(item.acct.Email, email)) {
			chosenID = item.acct.ID
			chosenSecret = item.secretName
			createdAt = item.acct.CreatedAt
			prevLabel = item.acct.Label
			break
		}
	}
	if chosenID == "" {
		if len(existing) >= maxAccounts {
			s.mu.Unlock()
			return AccountView{}, fmt.Errorf("%w: maximum of %d Colab accounts reached", ErrBadInput, maxAccounts)
		}
		used := map[string]bool{}
		for _, item := range existing {
			used[item.secretName] = true
		}
		for idx := 1; idx <= maxAccounts; idx++ {
			sec := fmt.Sprintf("%s%d", secretPrefix, idx)
			if !used[sec] {
				chosenID = fmt.Sprintf("acct%d", idx)
				chosenSecret = sec
				break
			}
		}
		createdAt = time.Now().UTC().Format(time.RFC3339)
	}
	finalLabel := overrideLabel
	if finalLabel == "" {
		finalLabel = stPayload.Label
	}
	if finalLabel == "" {
		finalLabel = prevLabel
	}
	if finalLabel == "" {
		finalLabel = chosenID
	}

	rec := storedAccount{
		ID:           chosenID,
		Label:        finalLabel,
		Email:        email,
		Sub:          sub,
		RefreshToken: tokResp.RefreshToken,
		CreatedAt:    createdAt,
	}
	recJSON, err := json.Marshal(rec)
	if err != nil {
		s.mu.Unlock()
		return AccountView{}, err
	}
	pol := vault.Policy{Purpose: vault.PurposeOAuth, Hosts: []string{s.tokenHost}}
	if err := s.v.PutWithPolicy(chosenSecret, string(recJSON), pol); err != nil {
		s.mu.Unlock()
		return AccountView{}, err
	}
	exp := time.Now().Add(50 * time.Minute)
	if tokResp.ExpiresIn > 120 {
		exp = time.Now().Add(time.Duration(tokResp.ExpiresIn-60) * time.Second)
	}
	s.tokCache[chosenID] = tokenCacheEntry{accessToken: tokResp.AccessToken, expiresAt: exp}
	s.mu.Unlock()

	view := AccountView{
		ID:        rec.ID,
		Label:     rec.Label,
		Email:     rec.Email,
		Status:    "online",
		CreatedAt: rec.CreatedAt,
	}
	if ccu, err := s.fetchCCU(ctx, tokResp.AccessToken); err == nil {
		view.CCUBalance = round2(ccu.balance)
		view.BurnRateHourly = round2(ccu.rate)
		view.AssignmentsCount = ccu.count
	}
	return view, nil
}

func (s *Service) fetchUserInfo(ctx context.Context, cl *http.Client, accessToken string) (email, sub string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.userInfoURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("userinfo lookup failed: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("%w: Google userinfo returned HTTP %d", ErrUnauthorized, resp.StatusCode)
	}
	var info struct {
		Sub   string `json:"sub"`
		Email string `json:"email"`
	}
	if err := json.Unmarshal(body, &info); err != nil || (info.Email == "" && info.Sub == "") {
		return "", "", fmt.Errorf("%w: Google userinfo missing identity", ErrUnauthorized)
	}
	return info.Email, info.Sub, nil
}

type secretAccountPair struct {
	secretName string
	acct       storedAccount
}

func (s *Service) listStoredAccountsLocked() ([]secretAccountPair, error) {
	if s.v == nil {
		return nil, nil
	}
	meta, err := s.v.Meta()
	if err != nil {
		return nil, err
	}
	var out []secretAccountPair
	for _, m := range meta {
		if !strings.HasPrefix(m.Name, secretPrefix) {
			continue
		}
		raw, err := s.v.GetFor(m.Name, vault.PurposeOAuth, s.tokenHost)
		if err != nil {
			continue
		}
		var acct storedAccount
		if err := json.Unmarshal([]byte(raw), &acct); err != nil || acct.ID == "" || acct.RefreshToken == "" {
			continue
		}
		out = append(out, secretAccountPair{secretName: m.Name, acct: acct})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].acct.ID < out[j].acct.ID })
	return out, nil
}

// RemoveAccount deletes an enrolled Colab account from Vault and drops its cached credentials.
func (s *Service) RemoveAccount(idOrLabel string) (string, error) {
	idOrLabel = strings.TrimSpace(idOrLabel)
	if idOrLabel == "" {
		return "", fmt.Errorf("%w: account id is required", ErrBadInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pairs, err := s.listStoredAccountsLocked()
	if err != nil {
		return "", err
	}
	for _, p := range pairs {
		if p.acct.ID == idOrLabel || strings.EqualFold(p.acct.Label, idOrLabel) || strings.EqualFold(p.acct.Email, idOrLabel) {
			if _, err := s.v.Delete(p.secretName); err != nil {
				return "", err
			}
			delete(s.tokCache, p.acct.ID)
			for k := range s.proxyCache {
				if strings.HasPrefix(k, p.acct.ID+"|") {
					delete(s.proxyCache, k)
				}
			}
			for name, sess := range s.sessions {
				if sess.AccountID == p.acct.ID {
					delete(s.sessions, name)
				}
			}
			s.saveSessionsLocked()
			return p.acct.ID, nil
		}
	}
	return "", fmt.Errorf("%w: account %q", ErrNotFound, idOrLabel)
}

func (s *Service) accessTokenFor(ctx context.Context, acct storedAccount) (string, error) {
	s.mu.Lock()
	if c, ok := s.tokCache[acct.ID]; ok && time.Now().Add(2*time.Minute).Before(c.expiresAt) {
		s.mu.Unlock()
		return c.accessToken, nil
	}
	s.mu.Unlock()

	form := url.Values{}
	form.Set("client_id", oauthClientID)
	form.Set("client_secret", oauthClientSecret)
	form.Set("refresh_token", acct.RefreshToken)
	form.Set("grant_type", "refresh_token")

	cl := s.httpClient(15 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		return "", fmt.Errorf("refresh token call failed: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: refresh rejected (HTTP %d)", ErrUnauthorized, resp.StatusCode)
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tr); err != nil || tr.AccessToken == "" {
		return "", fmt.Errorf("%w: invalid refresh response", ErrUnauthorized)
	}
	exp := time.Now().Add(50 * time.Minute)
	if tr.ExpiresIn > 120 {
		exp = time.Now().Add(time.Duration(tr.ExpiresIn-60) * time.Second)
	}
	s.mu.Lock()
	s.tokCache[acct.ID] = tokenCacheEntry{accessToken: tr.AccessToken, expiresAt: exp}
	s.mu.Unlock()
	return tr.AccessToken, nil
}

// ---- Colab Tunnel API (/tun/m/...) ---------------------------------------------------------------

func stripXSSI(b []byte) []byte {
	b = bytes.TrimSpace(b)
	if bytes.HasPrefix(b, []byte(")]}'")) {
		b = bytes.TrimLeft(b[4:], "\r\n\t ")
	}
	return b
}

type httpStatusError struct {
	code int
	msg  string
}

func (e *httpStatusError) Error() string { return e.msg }

func (s *Service) colabJSON(ctx context.Context, accessToken, method, relPath string, q url.Values, extraHeaders map[string]string, timeout time.Duration, dst any) error {
	return s.colabJSONViaProxy(ctx, accessToken, method, relPath, q, extraHeaders, timeout, "", dst)
}

func (s *Service) colabJSONViaProxy(ctx context.Context, accessToken, method, relPath string, q url.Values, extraHeaders map[string]string, timeout time.Duration, proxyURL string, dst any) error {
	if q == nil {
		q = url.Values{}
	}
	if q.Get("authuser") == "" {
		q.Set("authuser", "0")
	}
	fullURL := s.colabBase + relPath + "?" + q.Encode()
	var reqBody io.Reader
	if method == http.MethodPost {
		reqBody = strings.NewReader("{}")
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, reqBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Colab-Client-Agent", colabClientAgent)
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	cl := s.httpClientViaProxy(timeout, proxyURL)
	if proxyURL != "" {
		defer cl.CloseIdleConnections()
	}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &httpStatusError{
			code: resp.StatusCode,
			msg:  fmt.Sprintf("Colab API %s %s returned HTTP %d", method, relPath, resp.StatusCode),
		}
	}
	clean := stripXSSI(raw)
	if dst != nil && len(clean) > 0 {
		if err := json.Unmarshal(clean, dst); err != nil {
			return fmt.Errorf("colab: invalid JSON from %s: %w", relPath, err)
		}
	}
	return nil
}

type ccuSnapshot struct {
	balance      float64
	rate         float64
	count        int
	eligibleGPUs []string
	eligibleTPUs []string
}

func (s *Service) fetchCCU(ctx context.Context, accessToken string) (ccuSnapshot, error) {
	var raw struct {
		CurrentBalance          *float64 `json:"currentBalance"`
		PaidComputeUnitsBalance *float64 `json:"paidComputeUnitsBalance"`
		ConsumptionRateHourly   float64  `json:"consumptionRateHourly"`
		AssignmentsCount        int      `json:"assignmentsCount"`
		EligibleGPUs            []string `json:"eligibleGpus"`
		EligibleTPUs            []string `json:"eligibleTpus"`
	}
	if err := s.colabJSON(ctx, accessToken, http.MethodGet, "/tun/m/ccu-info", nil, nil, 10*time.Second, &raw); err != nil {
		return ccuSnapshot{}, err
	}
	bal := 0.0
	if raw.PaidComputeUnitsBalance != nil {
		bal = *raw.PaidComputeUnitsBalance
	} else if raw.CurrentBalance != nil {
		bal = *raw.CurrentBalance
	}
	return ccuSnapshot{
		balance:      bal,
		rate:         raw.ConsumptionRateHourly,
		count:        raw.AssignmentsCount,
		eligibleGPUs: raw.EligibleGPUs,
		eligibleTPUs: raw.EligibleTPUs,
	}, nil
}

type rawRuntimeProxy struct {
	Token                 string `json:"token"`
	TokenExpiresInSeconds int    `json:"tokenExpiresInSeconds"`
	URL                   string `json:"url"`
}

type rawAssignment struct {
	Endpoint         string          `json:"endpoint"`
	Accelerator      string          `json:"accelerator"`
	Variant          any             `json:"variant"`
	MachineShape     any             `json:"machineShape"`
	RuntimeProxyInfo rawRuntimeProxy `json:"runtimeProxyInfo"`
}

func parseVariant(v any) string {
	switch x := v.(type) {
	case float64:
		switch int(x) {
		case 1:
			return "GPU"
		case 2:
			return "TPU"
		default:
			return "DEFAULT"
		}
	case string:
		u := strings.ToUpper(strings.TrimSpace(x))
		if u == "GPU" || u == "TPU" || u == "DEFAULT" {
			return u
		}
		if strings.Contains(u, "GPU") {
			return "GPU"
		}
		if strings.Contains(u, "TPU") {
			return "TPU"
		}
	}
	return "DEFAULT"
}

func parseHighMem(shape any, accel string) bool {
	if highMemOnly[strings.ToUpper(accel)] {
		return true
	}
	switch x := shape.(type) {
	case float64:
		return int(x) == 1
	case string:
		u := strings.ToUpper(strings.TrimSpace(x))
		return u == "HM" || strings.Contains(u, "HIGH")
	}
	return false
}

func formatHardware(variant, accel string, highMem bool) string {
	accel = strings.ToUpper(strings.TrimSpace(accel))
	if accel == "NONE" {
		accel = ""
	}
	base := "CPU"
	switch variant {
	case "GPU":
		if accel != "" {
			base = accel
		} else {
			base = "GPU"
		}
	case "TPU":
		switch accel {
		case "V5E1":
			base = "TPU v5e1"
		case "V6E1":
			base = "TPU v6e1"
		default:
			if accel != "" {
				base = "TPU " + accel
			} else {
				base = "TPU"
			}
		}
	default:
		if accel != "" {
			base = accel
		}
	}
	if highMem && !highMemOnly[accel] {
		return base + " High-RAM"
	}
	return base
}

func (s *Service) fetchAssignments(ctx context.Context, acctID, accessToken string) ([]rawAssignment, error) {
	var resp struct {
		Assignments []rawAssignment `json:"assignments"`
	}
	if err := s.colabJSON(ctx, accessToken, http.MethodGet, "/tun/m/assignments", nil, nil, 10*time.Second, &resp); err != nil {
		return nil, err
	}
	s.mu.Lock()
	for _, a := range resp.Assignments {
		if a.Endpoint != "" && a.RuntimeProxyInfo.URL != "" && a.RuntimeProxyInfo.Token != "" {
			if cleanURL, err := validateRuntimeProxyURL(a.RuntimeProxyInfo.URL, s.allowLocal); err == nil {
				ttl := 45 * time.Minute
				if a.RuntimeProxyInfo.TokenExpiresInSeconds > 120 {
					ttl = time.Duration(a.RuntimeProxyInfo.TokenExpiresInSeconds-60) * time.Second
				}
				s.proxyCache[acctID+"|"+a.Endpoint] = proxyCacheEntry{
					url:       cleanURL,
					token:     a.RuntimeProxyInfo.Token,
					expiresAt: time.Now().Add(ttl),
				}
			}
		}
	}
	s.mu.Unlock()
	return resp.Assignments, nil
}

// Status queries compute units and live sessions across all enrolled Colab Pro+ accounts concurrently.
func (s *Service) Status(ctx context.Context) (StatusResponse, error) {
	s.mu.Lock()
	pairs, err := s.listStoredAccountsLocked()
	s.mu.Unlock()
	if err != nil {
		return StatusResponse{}, err
	}
	regions, _ := s.ListRegions()
	if len(pairs) == 0 {
		return StatusResponse{
			Pool:     PoolSummary{},
			Accounts: []AccountView{},
			Sessions: []SessionView{},
			Regions:  regions,
		}, nil
	}

	type acctProbe struct {
		idx         int
		acct        storedAccount
		view        AccountView
		assignments []rawAssignment
	}
	ch := make(chan acctProbe, len(pairs))
	for i, p := range pairs {
		go func(idx int, acct storedAccount) {
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			v := AccountView{
				ID:        acct.ID,
				Label:     acct.Label,
				Email:     acct.Email,
				Status:    "online",
				CreatedAt: acct.CreatedAt,
			}
			tok, err := s.accessTokenFor(pctx, acct)
			if err != nil {
				v.Status = "error"
				v.Error = "token refresh failed"
				ch <- acctProbe{idx: idx, acct: acct, view: v}
				return
			}
			var wg sync.WaitGroup
			var ccu ccuSnapshot
			var ccuErr, asgErr error
			var asgs []rawAssignment
			wg.Add(2)
			go func() {
				defer wg.Done()
				ccu, ccuErr = s.fetchCCU(pctx, tok)
			}()
			go func() {
				defer wg.Done()
				asgs, asgErr = s.fetchAssignments(pctx, acct.ID, tok)
			}()
			wg.Wait()
			if ccuErr != nil && asgErr != nil {
				v.Status = "error"
				v.Error = "Colab backend unreachable"
			} else {
				v.CCUBalance = round2(ccu.balance)
				v.BurnRateHourly = round2(ccu.rate)
				v.EligibleGPUs = ccu.eligibleGPUs
				v.EligibleTPUs = ccu.eligibleTPUs
				v.AssignmentsCount = len(asgs)
				if asgErr != nil && ccu.count > 0 {
					v.AssignmentsCount = ccu.count
				}
			}
			ch <- acctProbe{idx: idx, acct: acct, view: v, assignments: asgs}
		}(i, p.acct)
	}

	probes := make([]acctProbe, len(pairs))
	for range pairs {
		pr := <-ch
		probes[pr.idx] = pr
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	liveByEndpoint := map[string]bool{}
	byEndpointName := map[string]string{}
	for name, ps := range s.sessions {
		byEndpointName[ps.AccountID+"|"+ps.Endpoint] = name
	}

	views := []AccountView{}
	sessions := []SessionView{}
	var pool PoolSummary
	pool.TotalAccounts = len(probes)

	for _, pr := range probes {
		views = append(views, pr.view)
		if pr.view.Status == "online" {
			pool.OnlineAccounts++
			pool.TotalCCUBalance += pr.view.CCUBalance
			pool.TotalBurnHourly += pr.view.BurnRateHourly
		}
		for _, a := range pr.assignments {
			if a.Endpoint == "" {
				continue
			}
			key := pr.acct.ID + "|" + a.Endpoint
			liveByEndpoint[key] = true
			sessName := byEndpointName[key]
			variant := parseVariant(a.Variant)
			accel := strings.ToUpper(strings.TrimSpace(a.Accelerator))
			if accel == "NONE" {
				accel = ""
			}
			hm := parseHighMem(a.MachineShape, accel)
			zone := extractColabZone(a.Endpoint, a.RuntimeProxyInfo.URL)
			createdAt := ""
			if sessName == "" {
				sessName = defaultSessionAlias(pr.acct.Label, a.Endpoint, s.sessions)
				s.sessions[sessName] = persistedSession{
					Session:     sessName,
					AccountID:   pr.acct.ID,
					Endpoint:    a.Endpoint,
					Zone:        zone,
					Accelerator: accel,
					Variant:     variant,
					HighMem:     hm,
					CreatedAt:   time.Now().UTC().Format(time.RFC3339),
				}
				byEndpointName[key] = sessName
			} else if ps, ok := s.sessions[sessName]; ok {
				createdAt = ps.CreatedAt
				if ps.HighMem {
					hm = true
				}
				if zone == "" {
					zone = ps.Zone
				} else if ps.Zone != zone {
					ps.Zone = zone
					s.sessions[sessName] = ps
				}
			}
			if createdAt == "" {
				createdAt = s.sessions[sessName].CreatedAt
			}
			sessions = append(sessions, SessionView{
				Session:     sessName,
				AccountID:   pr.acct.ID,
				Account:     pr.acct.Label,
				Email:       pr.acct.Email,
				Endpoint:    a.Endpoint,
				Zone:        zone,
				Variant:     variant,
				Accelerator: accel,
				HighMem:     hm,
				Hardware:    formatHardware(variant, accel, hm),
				CreatedAt:   createdAt,
			})
		}
	}

	// Prune persisted mappings only for accounts whose assignments probe succeeded and confirmed the endpoint is gone.
	onlineSet := map[string]bool{}
	for _, pr := range probes {
		if pr.view.Status == "online" {
			onlineSet[pr.acct.ID] = true
		}
	}
	changed := false
	for name, ps := range s.sessions {
		if onlineSet[ps.AccountID] && !liveByEndpoint[ps.AccountID+"|"+ps.Endpoint] {
			delete(s.sessions, name)
			changed = true
		}
	}
	if changed || len(sessions) > 0 {
		s.saveSessionsLocked()
	}

	sort.Slice(sessions, func(i, j int) bool { return sessions[i].Session < sessions[j].Session })
	pool.TotalCCUBalance = round2(pool.TotalCCUBalance)
	pool.TotalBurnHourly = round2(pool.TotalBurnHourly)
	pool.ActiveSessions = len(sessions)

	return StatusResponse{
		Pool:     pool,
		Accounts: views,
		Sessions: sessions,
		Regions:  regions,
	}, nil
}

func defaultSessionAlias(label, endpoint string, existing map[string]persistedSession) string {
	short := endpoint
	if len(short) > 8 {
		short = short[len(short)-8:]
	}
	short = strings.Trim(strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, short), "-")
	if short == "" {
		short = "vm"
	}
	base := label + "-" + short
	if _, taken := existing[base]; !taken {
		return base
	}
	for i := 2; i < 100; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if _, taken := existing[cand]; !taken {
			return cand
		}
	}
	return base
}

// ---- Runtime Allocation & Failover ---------------------------------------------------------------

func normalizeHardwareReq(gpu, tpu string) (variant, accel string, err error) {
	gpu = strings.ToUpper(strings.TrimSpace(gpu))
	tpu = strings.ToUpper(strings.TrimSpace(tpu))
	if gpu != "" && tpu != "" {
		return "", "", fmt.Errorf("%w: specify either gpu or tpu, not both", ErrBadInput)
	}
	if gpu != "" {
		if gpu == "CPU" || gpu == "NONE" {
			return "DEFAULT", "", nil
		}
		if !validGPUs[gpu] {
			return "", "", fmt.Errorf("%w: unsupported GPU %q (valid: T4, L4, G4, A100, H100)", ErrBadInput, gpu)
		}
		return "GPU", gpu, nil
	}
	if tpu != "" {
		norm, ok := validTPUs[tpu]
		if !ok {
			return "", "", fmt.Errorf("%w: unsupported TPU %q (valid: v5e1, v6e1)", ErrBadInput, tpu)
		}
		return "TPU", norm, nil
	}
	return "DEFAULT", "", nil
}

func newNotebookHash() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	u := fmt.Sprintf("%08x_%04x_%04x_%04x_%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	if len(u) < 44 {
		u += strings.Repeat(".", 44-len(u))
	}
	return u, nil
}

// Assign allocates (or reuses) a Colab runtime across the enrolled Pro+ account pool.
func (s *Service) Assign(ctx context.Context, req AssignRequest) (SessionView, error) {
	variant, accel, err := normalizeHardwareReq(req.GPU, req.TPU)
	if err != nil {
		return SessionView{}, err
	}
	sessName := strings.TrimSpace(req.Session)
	if sessName == "" {
		var suffix [3]byte
		_, _ = rand.Read(suffix[:])
		prefix := "cpu"
		if accel != "" {
			prefix = strings.ToLower(accel)
		}
		sessName = prefix + "-" + hex.EncodeToString(suffix[:])
	} else if !identRe.MatchString(sessName) {
		return SessionView{}, fmt.Errorf("%w: session name must match [A-Za-z0-9._-] (1-48 chars)", ErrBadInput)
	}

	// If session already exists and is live, return it directly.
	if existing, ok := s.lookupLiveSession(ctx, sessName); ok {
		return existing, nil
	}

	routes, err := s.resolveRegionRoutes(req.Region)
	if err != nil {
		return SessionView{}, err
	}

	candidates, err := s.selectCandidateAccounts(ctx, req.Account)
	if err != nil {
		return SessionView{}, err
	}

	var lastFailoverErr error
	totalAttempts := len(routes) * len(candidates)
	attemptIdx := 0
	for _, rt := range routes {
		for _, cand := range candidates {
			attemptIdx++
			nbh, err := newNotebookHash()
			if err != nil {
				return SessionView{}, err
			}
			s.mu.Lock()
			s.inflight[cand.acct.ID]++
			s.mu.Unlock()

			sv, retryable, aerr := s.assignOnAccountViaProxy(ctx, cand.acct, sessName, nbh, variant, accel, req.HighMem, rt, false)

			s.mu.Lock()
			s.inflight[cand.acct.ID]--
			if s.inflight[cand.acct.ID] <= 0 {
				delete(s.inflight, cand.acct.ID)
			}
			s.mu.Unlock()

			if aerr == nil {
				return sv, nil
			}
			if !retryable || totalAttempts == 1 {
				return SessionView{}, aerr
			}
			lastFailoverErr = aerr
		}
	}
	if lastFailoverErr != nil {
		return SessionView{}, lastFailoverErr
	}
	return SessionView{}, fmt.Errorf("%w: no Colab Pro+ account could satisfy %s", ErrQuota, formatHardware(variant, accel, req.HighMem))
}

type accountCandidate struct {
	acct  storedAccount
	score float64
	load  int
}

func (s *Service) selectCandidateAccounts(ctx context.Context, selector string) ([]accountCandidate, error) {
	s.mu.Lock()
	pairs, err := s.listStoredAccountsLocked()
	inflightSnap := map[string]int{}
	for k, v := range s.inflight {
		inflightSnap[k] = v
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if len(pairs) == 0 {
		return nil, fmt.Errorf("%w: no Colab Pro+ accounts enrolled; add an account in Console -> Apps", ErrNotFound)
	}

	selector = strings.TrimSpace(selector)
	if selector != "" && !strings.EqualFold(selector, "auto") {
		for _, p := range pairs {
			if p.acct.ID == selector || strings.EqualFold(p.acct.Label, selector) || strings.EqualFold(p.acct.Email, selector) {
				return []accountCandidate{{acct: p.acct}}, nil
			}
		}
		return nil, fmt.Errorf("%w: account %q not found", ErrNotFound, selector)
	}

	type probe struct {
		acct storedAccount
		ccu  ccuSnapshot
		ok   bool
	}
	ch := make(chan probe, len(pairs))
	for _, p := range pairs {
		go func(acct storedAccount) {
			pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			tok, err := s.accessTokenFor(pctx, acct)
			if err != nil {
				ch <- probe{acct: acct}
				return
			}
			ccu, err := s.fetchCCU(pctx, tok)
			if err != nil {
				ch <- probe{acct: acct, ok: true}
				return
			}
			ch <- probe{acct: acct, ccu: ccu, ok: true}
		}(p.acct)
	}
	var cands []accountCandidate
	for range pairs {
		pr := <-ch
		if pr.ok {
			cands = append(cands, accountCandidate{
				acct:  pr.acct,
				score: pr.ccu.balance,
				load:  pr.ccu.count + inflightSnap[pr.acct.ID],
			})
		}
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("%w: all enrolled Colab accounts failed token refresh", ErrUnauthorized)
	}
	sort.Slice(cands, func(i, j int) bool {
		if math.Abs(cands[i].score-cands[j].score) > 0.01 {
			return cands[i].score > cands[j].score
		}
		if cands[i].load != cands[j].load {
			return cands[i].load < cands[j].load
		}
		return cands[i].acct.ID < cands[j].acct.ID
	})
	return cands, nil
}

func (s *Service) assignOnAccount(ctx context.Context, acct storedAccount, sessName, nbh, variant, accel string, highMem bool) (SessionView, bool, error) {
	return s.assignOnAccountViaProxy(ctx, acct, sessName, nbh, variant, accel, highMem, regionRoute{id: "direct"}, false)
}

func (s *Service) assignOnAccountViaProxy(ctx context.Context, acct storedAccount, sessName, nbh, variant, accel string, highMem bool, rt regionRoute, fastFail bool) (SessionView, bool, error) {
	tok, err := s.accessTokenFor(ctx, acct)
	if err != nil {
		return SessionView{}, true, err
	}
	q := url.Values{}
	q.Set("authuser", "0")
	q.Set("nbh", nbh)
	if variant != "" && variant != "DEFAULT" {
		q.Set("variant", variant)
	}
	if accel != "" {
		q.Set("accelerator", accel)
	}
	if highMem && !highMemOnly[accel] {
		q.Set("shape", "hm")
	}

	var step1 struct {
		Token            string          `json:"token"`
		Endpoint         string          `json:"endpoint"`
		Accelerator      string          `json:"accelerator"`
		Variant          any             `json:"variant"`
		MachineShape     any             `json:"machineShape"`
		RuntimeProxyInfo rawRuntimeProxy `json:"runtimeProxyInfo"`
	}
	if err := s.colabJSONViaProxy(ctx, tok, http.MethodGet, "/tun/m/assign", q, nil, 25*time.Second, rt.proxyURL, &step1); err != nil {
		return SessionView{}, isFailoverHTTP(err) || rt.proxyURL != "", translateAssignErr(acct.Label, variant, accel, highMem, err)
	}

	endpoint := step1.Endpoint
	proxyInfo := step1.RuntimeProxyInfo
	gotAccel := step1.Accelerator
	xsrfToken := step1.Token
	if endpoint == "" || proxyInfo.URL == "" {
		if xsrfToken == "" {
			return SessionView{}, false, errors.New("colab: assign handshake returned neither endpoint nor XSRF token")
		}
		maxRetries := 1
		if fastFail {
			maxRetries = 0
		}
		for attempt := 0; attempt <= maxRetries; attempt++ {
			var step2 struct {
				Endpoint         string          `json:"endpoint"`
				Accelerator      string          `json:"accelerator"`
				Variant          any             `json:"variant"`
				MachineShape     any             `json:"machineShape"`
				RuntimeProxyInfo rawRuntimeProxy `json:"runtimeProxyInfo"`
			}
			headers := map[string]string{"X-Goog-Colab-Token": xsrfToken}
			postErr := s.colabJSONViaProxy(ctx, tok, http.MethodPost, "/tun/m/assign", q, headers, 75*time.Second, rt.proxyURL, &step2)
			if postErr == nil {
				endpoint = step2.Endpoint
				proxyInfo = step2.RuntimeProxyInfo
				if step2.Accelerator != "" {
					gotAccel = step2.Accelerator
				}
				break
			}
			var he *httpStatusError
			isTransientEdge := errors.As(postErr, &he) && (he.code == http.StatusBadGateway || he.code == http.StatusServiceUnavailable || he.code == http.StatusGatewayTimeout)
			if !isTransientEdge || attempt == maxRetries {
				return SessionView{}, isFailoverHTTP(postErr) || rt.proxyURL != "", translateAssignErr(acct.Label, variant, accel, highMem, postErr)
			}
			// Wait briefly and reconcile via GET /tun/m/assign (matching official google-colab-cli client.py) in case the VM finished booting behind a 30s edge 503.
			timer := time.NewTimer(4 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return SessionView{}, false, ctx.Err()
			case <-timer.C:
			}
			var recon struct {
				Token            string          `json:"token"`
				Endpoint         string          `json:"endpoint"`
				Accelerator      string          `json:"accelerator"`
				RuntimeProxyInfo rawRuntimeProxy `json:"runtimeProxyInfo"`
			}
			if rerr := s.colabJSONViaProxy(ctx, tok, http.MethodGet, "/tun/m/assign", q, nil, 20*time.Second, rt.proxyURL, &recon); rerr == nil {
				if recon.Endpoint != "" && recon.RuntimeProxyInfo.URL != "" {
					endpoint = recon.Endpoint
					proxyInfo = recon.RuntimeProxyInfo
					if recon.Accelerator != "" {
						gotAccel = recon.Accelerator
					}
					break
				}
				if recon.Token != "" {
					xsrfToken = recon.Token
				}
			}
		}
	}
	if endpoint == "" || proxyInfo.URL == "" || proxyInfo.Token == "" {
		return SessionView{}, false, errors.New("colab: runtime allocation returned incomplete proxy details")
	}
	cleanURL, err := validateRuntimeProxyURL(proxyInfo.URL, s.allowLocal)
	if err != nil {
		return SessionView{}, false, err
	}

	finalAccel := strings.ToUpper(strings.TrimSpace(gotAccel))
	if finalAccel == "" || finalAccel == "NONE" {
		finalAccel = accel
	}
	hm := highMem || highMemOnly[finalAccel]
	zone := extractColabZone(endpoint, cleanURL)
	nowStr := time.Now().UTC().Format(time.RFC3339)

	ttl := 45 * time.Minute
	if proxyInfo.TokenExpiresInSeconds > 120 {
		ttl = time.Duration(proxyInfo.TokenExpiresInSeconds-60) * time.Second
	}

	s.mu.Lock()
	s.proxyCache[acct.ID+"|"+endpoint] = proxyCacheEntry{
		url:       cleanURL,
		token:     proxyInfo.Token,
		expiresAt: time.Now().Add(ttl),
	}
	s.sessions[sessName] = persistedSession{
		Session:      sessName,
		AccountID:    acct.ID,
		Endpoint:     endpoint,
		Zone:         zone,
		NotebookHash: nbh,
		Accelerator:  finalAccel,
		Variant:      variant,
		HighMem:      hm,
		CreatedAt:    nowStr,
	}
	s.saveSessionsLocked()
	s.mu.Unlock()

	return SessionView{
		Session:     sessName,
		AccountID:   acct.ID,
		Account:     acct.Label,
		Email:       acct.Email,
		Endpoint:    endpoint,
		Zone:        zone,
		Variant:     variant,
		Accelerator: finalAccel,
		HighMem:     hm,
		Hardware:    formatHardware(variant, finalAccel, hm),
		CreatedAt:   nowStr,
	}, false, nil
}

func isFailoverHTTP(err error) bool {
	var he *httpStatusError
	if !errors.As(err, &he) {
		return false
	}
	switch he.code {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusPreconditionFailed, http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return true
	default:
		return false
	}
}

func translateAssignErr(label, variant, accel string, highMem bool, err error) error {
	hw := formatHardware(variant, accel, highMem)
	var he *httpStatusError
	if errors.As(err, &he) {
		switch he.code {
		case http.StatusPreconditionFailed:
			return fmt.Errorf("%w: account %s reached active session limit for %s (HTTP 412)", ErrQuota, label, hw)
		case http.StatusBadRequest:
			return fmt.Errorf("%w: account %s lacks entitlement or capacity for %s (HTTP 400)", ErrQuota, label, hw)
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return fmt.Errorf("%w: %s unavailable on %s (HTTP %d)", ErrQuota, hw, label, he.code)
		}
	}
	return err
}

func (s *Service) lookupLiveSession(ctx context.Context, sessOrEndpoint string) (SessionView, bool) {
	st, err := s.Status(ctx)
	if err != nil {
		return SessionView{}, false
	}
	for _, sv := range st.Sessions {
		if sv.Session == sessOrEndpoint || sv.Endpoint == sessOrEndpoint {
			return sv, true
		}
	}
	return SessionView{}, false
}

// StopSession unassigns one runtime (or all runtimes when all == true) and frees billable compute units.
func (s *Service) StopSession(ctx context.Context, sessOrEndpoint, accountSelector string, all bool) ([]string, error) {
	st, err := s.Status(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	pairs, err := s.listStoredAccountsLocked()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	acctByID := map[string]storedAccount{}
	for _, p := range pairs {
		acctByID[p.acct.ID] = p.acct
	}

	var targets []SessionView
	for _, sv := range st.Sessions {
		if accountSelector != "" && sv.AccountID != accountSelector && !strings.EqualFold(sv.Account, accountSelector) && !strings.EqualFold(sv.Email, accountSelector) {
			continue
		}
		if all || sv.Session == sessOrEndpoint || sv.Endpoint == sessOrEndpoint {
			targets = append(targets, sv)
		}
	}
	if len(targets) == 0 {
		if all {
			return []string{}, nil
		}
		return nil, fmt.Errorf("%w: active session %q", ErrNotFound, sessOrEndpoint)
	}

	var stopped []string
	for _, t := range targets {
		acct, ok := acctByID[t.AccountID]
		if !ok {
			continue
		}
		tok, err := s.accessTokenFor(ctx, acct)
		if err != nil {
			return stopped, err
		}
		unassignPath := "/tun/m/unassign/" + url.PathEscape(t.Endpoint)
		var step1 struct {
			Token string `json:"token"`
		}
		if err := s.colabJSON(ctx, tok, http.MethodGet, unassignPath, nil, nil, 15*time.Second, &step1); err != nil {
			return stopped, err
		}
		headers := map[string]string{}
		if step1.Token != "" {
			headers["X-Goog-Colab-Token"] = step1.Token
		}
		if err := s.colabJSON(ctx, tok, http.MethodPost, unassignPath, nil, headers, 20*time.Second, nil); err != nil {
			return stopped, err
		}
		s.mu.Lock()
		delete(s.proxyCache, t.AccountID+"|"+t.Endpoint)
		delete(s.sessions, t.Session)
		s.saveSessionsLocked()
		s.mu.Unlock()
		stopped = append(stopped, t.Session)
	}
	return stopped, nil
}

// ---- Runtime Proxy Resolution, Kernel Execution & File Operations --------------------------------

type resolvedRuntime struct {
	view      SessionView
	acct      storedAccount
	proxyURL  string
	proxyTok  string
	kernelID  string
}

func (s *Service) resolveRuntime(ctx context.Context, sessOrEndpoint string) (resolvedRuntime, error) {
	sessOrEndpoint = strings.TrimSpace(sessOrEndpoint)
	if sessOrEndpoint == "" {
		return resolvedRuntime{}, fmt.Errorf("%w: session name is required", ErrBadInput)
	}
	s.mu.Lock()
	pairs, err := s.listStoredAccountsLocked()
	ps, hasPersisted := s.sessions[sessOrEndpoint]
	if !hasPersisted {
		for _, cand := range s.sessions {
			if cand.Endpoint == sessOrEndpoint {
				ps = cand
				hasPersisted = true
				break
			}
		}
	}
	var cachedProxy proxyCacheEntry
	if hasPersisted {
		cachedProxy = s.proxyCache[ps.AccountID+"|"+ps.Endpoint]
	}
	s.mu.Unlock()
	if err != nil {
		return resolvedRuntime{}, err
	}

	acctByID := map[string]storedAccount{}
	for _, p := range pairs {
		acctByID[p.acct.ID] = p.acct
	}

	if hasPersisted && cachedProxy.url != "" && cachedProxy.token != "" && time.Now().Add(2*time.Minute).Before(cachedProxy.expiresAt) {
		if acct, ok := acctByID[ps.AccountID]; ok {
			zone := ps.Zone
			if zone == "" {
				zone = extractColabZone(ps.Endpoint, cachedProxy.url)
			}
			return resolvedRuntime{
				view: SessionView{
					Session:     ps.Session,
					AccountID:   acct.ID,
					Account:     acct.Label,
					Email:       acct.Email,
					Endpoint:    ps.Endpoint,
					Zone:        zone,
					Variant:     ps.Variant,
					Accelerator: ps.Accelerator,
					HighMem:     ps.HighMem,
					Hardware:    formatHardware(ps.Variant, ps.Accelerator, ps.HighMem),
					CreatedAt:   ps.CreatedAt,
				},
				acct:     acct,
				proxyURL: cachedProxy.url,
				proxyTok: cachedProxy.token,
				kernelID: ps.KernelID,
			}, nil
		}
	}

	// Refresh live assignments across accounts to populate proxy token & URL.
	st, err := s.Status(ctx)
	if err != nil {
		return resolvedRuntime{}, err
	}
	for _, sv := range st.Sessions {
		if sv.Session == sessOrEndpoint || sv.Endpoint == sessOrEndpoint {
			s.mu.Lock()
			pc := s.proxyCache[sv.AccountID+"|"+sv.Endpoint]
			curPS := s.sessions[sv.Session]
			s.mu.Unlock()
			acct, ok := acctByID[sv.AccountID]
			if !ok || pc.url == "" || pc.token == "" {
				return resolvedRuntime{}, fmt.Errorf("colab: runtime proxy unavailable for session %q", sv.Session)
			}
			return resolvedRuntime{
				view:     sv,
				acct:     acct,
				proxyURL: pc.url,
				proxyTok: pc.token,
				kernelID: curPS.KernelID,
			}, nil
		}
	}
	return resolvedRuntime{}, fmt.Errorf("%w: active session %q", ErrNotFound, sessOrEndpoint)
}

func (s *Service) runtimeRequest(ctx context.Context, rt resolvedRuntime, method, apiPath string, q url.Values, body any, timeout time.Duration) ([]byte, int, error) {
	fullURL := rt.proxyURL + apiPath
	if len(q) > 0 {
		fullURL += "?" + q.Encode()
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("X-Colab-Runtime-Proxy-Token", rt.proxyTok)
	req.Header.Set("X-Colab-Client-Agent", colabClientAgent)
	req.Header.Set("Authorization", "Bearer "+rt.proxyTok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.httpClient(timeout).Do(req)
	if err != nil {
		return nil, 0, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
	resp.Body.Close()
	return raw, resp.StatusCode, nil
}

func (s *Service) ensureKernel(ctx context.Context, rt *resolvedRuntime, forceNew bool) (string, error) {
	if !forceNew && rt.kernelID != "" {
		raw, code, err := s.runtimeRequest(ctx, *rt, http.MethodGet, "/api/kernels/"+url.PathEscape(rt.kernelID), nil, nil, 10*time.Second)
		if err == nil && code == http.StatusOK && len(raw) > 0 {
			return rt.kernelID, nil
		}
	}
	if !forceNew {
		raw, code, err := s.runtimeRequest(ctx, *rt, http.MethodGet, "/api/kernels", nil, nil, 10*time.Second)
		if err == nil && code == http.StatusOK {
			var list []struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(raw, &list) == nil && len(list) > 0 && list[0].ID != "" {
				s.setKernelID(rt.view.Session, list[0].ID)
				rt.kernelID = list[0].ID
				return list[0].ID, nil
			}
		}
	}
	raw, code, err := s.runtimeRequest(ctx, *rt, http.MethodPost, "/api/kernels", nil, map[string]string{"name": "python3", "path": ""}, 20*time.Second)
	if err != nil {
		return "", err
	}
	if code < 200 || code >= 300 {
		return "", fmt.Errorf("colab: create kernel failed with HTTP %d", code)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.ID == "" {
		return "", errors.New("colab: kernel response missing id")
	}
	s.setKernelID(rt.view.Session, created.ID)
	rt.kernelID = created.ID
	return created.ID, nil
}

func (s *Service) setKernelID(sessName, kernelID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ps, ok := s.sessions[sessName]; ok {
		ps.KernelID = kernelID
		s.sessions[sessName] = ps
		s.saveSessionsLocked()
	}
}

// RestartKernel restarts the Python 3 kernel of an active Colab session while preserving the VM.
func (s *Service) RestartKernel(ctx context.Context, sessOrEndpoint string) error {
	rt, err := s.resolveRuntime(ctx, sessOrEndpoint)
	if err != nil {
		return err
	}
	kid, err := s.ensureKernel(ctx, &rt, false)
	if err != nil {
		return err
	}
	_, code, err := s.runtimeRequest(ctx, rt, http.MethodPost, "/api/kernels/"+url.PathEscape(kid)+"/restart", nil, map[string]any{}, 20*time.Second)
	if err != nil {
		return err
	}
	if code < 200 || code >= 300 {
		_, err = s.ensureKernel(ctx, &rt, true)
		return err
	}
	return nil
}

// ExecCode executes Python code on an active Colab session's persistent Jupyter kernel.
func (s *Service) ExecCode(ctx context.Context, sessOrEndpoint, code string, env map[string]string, timeout time.Duration) (ExecResult, error) {
	if strings.TrimSpace(code) == "" {
		return ExecResult{}, fmt.Errorf("%w: code must not be empty", ErrBadInput)
	}
	if timeout <= 0 {
		timeout = defaultExecWait
	}
	if timeout > maxExecWait {
		timeout = maxExecWait
	}
	rt, err := s.resolveRuntime(ctx, sessOrEndpoint)
	if err != nil {
		return ExecResult{}, err
	}
	kid, err := s.ensureKernel(ctx, &rt, false)
	if err != nil {
		return ExecResult{}, err
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var prelude strings.Builder
	prelude.WriteString("import os as __cammut_os\n__cammut_os.makedirs('/content', exist_ok=True)\n")
	if len(env) > 0 {
		envJSON, _ := json.Marshal(env)
		fmt.Fprintf(&prelude, "import json as __cammut_json\n__cammut_os.environ.update(__cammut_json.loads(%q))\n", string(envJSON))
	}
	fullCode := prelude.String() + code

	wsURL := "wss://" + strings.TrimPrefix(rt.proxyURL, "https://") +
		"/api/kernels/" + url.PathEscape(kid) + "/channels"
	wsSessionID, _ := randomTokenURLSafe(12)
	msgID, _ := randomTokenURLSafe(12)
	q := url.Values{}
	q.Set("session_id", wsSessionID)
	q.Set("colab-runtime-proxy-token", rt.proxyTok)
	headers := http.Header{}
	headers.Set("X-Colab-Runtime-Proxy-Token", rt.proxyTok)
	headers.Set("X-Colab-Client-Agent", colabClientAgent)
	headers.Set("Authorization", "Bearer "+rt.proxyTok)

	start := time.Now()
	ws, err := dialWS(execCtx, wsURL+"?"+q.Encode(), headers, s.dialTarget, s.tlsCfg)
	if err != nil {
		return ExecResult{}, err
	}
	defer ws.Close()
	stopCancel := context.AfterFunc(execCtx, func() { _ = ws.conn.Close() })
	defer stopCancel()

	reqMsg := map[string]any{
		"channel": "shell",
		"header": map[string]any{
			"msg_id":   msgID,
			"username": "cammut",
			"session":  wsSessionID,
			"date":     time.Now().UTC().Format(time.RFC3339Nano),
			"msg_type": "execute_request",
			"version":  "5.3",
		},
		"parent_header": map[string]any{},
		"metadata":      map[string]any{},
		"content": map[string]any{
			"code":             fullCode,
			"silent":           false,
			"store_history":    true,
			"user_expressions": map[string]any{},
			"allow_stdin":      false,
			"stop_on_error":    true,
		},
	}
	reqBytes, _ := json.Marshal(reqMsg)
	if err := ws.writeText(string(reqBytes)); err != nil {
		return ExecResult{}, fmt.Errorf("colab: send execute_request: %w", err)
	}

	var stdout, stderr, display capBuffer
	var errSummary string
	idleSeen := false
	replySeen := false
	replyStatus := "ok"

	for !(idleSeen && replySeen) {
		op, frame, rerr := ws.readMessage()
		if rerr != nil {
			if execCtx.Err() != nil {
				return ExecResult{
					OK:         false,
					Status:     "timeout",
					ExitCode:   124,
					Stdout:     stdout.String(),
					Stderr:     stderr.String(),
					Error:      "execution timed out",
					DurationMS: time.Since(start).Milliseconds(),
					Session:    rt.view.Session,
					AccountID:  rt.view.AccountID,
					Hardware:   rt.view.Hardware,
				}, nil
			}
			return ExecResult{}, fmt.Errorf("colab: kernel stream closed early: %w", rerr)
		}
		msg, ok := decodeJupyterFrame(op, frame)
		if !ok || msg.ParentHeader.MsgID != msgID {
			continue
		}
		switch msg.Header.MsgType {
		case "stream":
			var sc struct {
				Name string `json:"name"`
				Text string `json:"text"`
			}
			if json.Unmarshal(msg.Content, &sc) == nil {
				if sc.Name == "stderr" {
					stderr.WriteString(sc.Text)
				} else {
					stdout.WriteString(sc.Text)
				}
			}
		case "execute_result", "display_data":
			var dc struct {
				Data map[string]any `json:"data"`
			}
			if json.Unmarshal(msg.Content, &dc) == nil {
				if tp, ok := dc.Data["text/plain"].(string); ok && tp != "" {
					if display.buf.Len() > 0 {
						display.WriteString("\n")
					}
					display.WriteString(tp)
				}
			}
		case "error":
			var ec struct {
				EName     string   `json:"ename"`
				EValue    string   `json:"evalue"`
				Traceback []string `json:"traceback"`
			}
			if json.Unmarshal(msg.Content, &ec) == nil {
				replyStatus = "error"
				errSummary = strings.TrimSpace(ec.EName + ": " + ec.EValue)
				if len(ec.Traceback) > 0 {
					tb := stripANSI(strings.Join(ec.Traceback, "\n"))
					stderr.WriteString(tb + "\n")
				}
			}
		case "status":
			var stc struct {
				ExecutionState string `json:"execution_state"`
			}
			if json.Unmarshal(msg.Content, &stc) == nil && stc.ExecutionState == "idle" {
				idleSeen = true
			}
		case "execute_reply":
			var rc struct {
				Status string `json:"status"`
			}
			if json.Unmarshal(msg.Content, &rc) == nil {
				if rc.Status != "" {
					replyStatus = rc.Status
				}
				replySeen = true
			}
		}
	}

	ok := replyStatus == "ok" && errSummary == ""
	exitCode := 0
	if !ok {
		exitCode = 1
	}
	return ExecResult{
		OK:          ok,
		Status:      replyStatus,
		ExitCode:    exitCode,
		Stdout:      stdout.String(),
		Stderr:      stderr.String(),
		DisplayText: display.String(),
		Error:       errSummary,
		DurationMS:  time.Since(start).Milliseconds(),
		Session:     rt.view.Session,
		AccountID:   rt.view.AccountID,
		Hardware:    rt.view.Hardware,
	}, nil
}

// ExecShell runs a non-interactive bash command on an active Colab runtime and returns stdout, stderr, and exit_code.
func (s *Service) ExecShell(ctx context.Context, sessOrEndpoint, command, workdir string, env map[string]string, timeout time.Duration) (ExecResult, error) {
	if strings.TrimSpace(command) == "" {
		return ExecResult{}, fmt.Errorf("%w: command must not be empty", ErrBadInput)
	}
	if strings.TrimSpace(workdir) == "" {
		workdir = "/content"
	}
	sentinel, _ := randomTokenURLSafe(9)
	marker := "__CAMMUT_EXIT_" + sentinel + "__:"
	cmdJSON, _ := json.Marshal(command)
	cwdJSON, _ := json.Marshal(workdir)
	py := fmt.Sprintf(`import subprocess as __sp, sys as __sys
__r = __sp.run(["bash", "-lc", %s], cwd=%s, text=True, capture_output=True)
if __r.stdout:
    __sys.stdout.write(__r.stdout)
if __r.stderr:
    __sys.stderr.write(__r.stderr)
print(%q + str(__r.returncode))
`, string(cmdJSON), string(cwdJSON), marker)

	res, err := s.ExecCode(ctx, sessOrEndpoint, py, env, timeout)
	if err != nil || res.Status == "timeout" {
		return res, err
	}
	if idx := strings.LastIndex(res.Stdout, marker); idx >= 0 {
		tail := strings.TrimSpace(res.Stdout[idx+len(marker):])
		res.Stdout = res.Stdout[:idx]
		var code int
		if _, scanErr := fmt.Sscanf(tail, "%d", &code); scanErr == nil {
			res.ExitCode = code
			res.OK = (code == 0 && res.Error == "")
			if code != 0 {
				res.Status = "error"
			}
		}
	}
	return res, nil
}

// InstallPackages installs Python packages into the Colab system environment using uv (falling back to pip).
func (s *Service) InstallPackages(ctx context.Context, sessOrEndpoint string, packages []string, timeout time.Duration) (ExecResult, error) {
	var clean []string
	for _, p := range packages {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.ContainsAny(p, "\x00\r\n") {
			return ExecResult{}, fmt.Errorf("%w: invalid package specification %q", ErrBadInput, p)
		}
		clean = append(clean, p)
	}
	if len(clean) == 0 {
		return ExecResult{}, fmt.Errorf("%w: packages list must not be empty", ErrBadInput)
	}
	pkgsJSON, _ := json.Marshal(clean)
	py := fmt.Sprintf(`import shutil as __sh, subprocess as __sp, sys as __sys
__pkgs = %s
__cmd = ["uv", "pip", "install", "--system", *__pkgs] if __sh.which("uv") else [__sys.executable, "-m", "pip", "install", "-q", *__pkgs]
__r = __sp.run(__cmd, text=True, capture_output=True)
if __r.stdout:
    __sys.stdout.write(__r.stdout)
if __r.stderr:
    __sys.stderr.write(__r.stderr)
if __r.returncode != 0:
    raise RuntimeError(f"package install exited with code {__r.returncode}")
`, string(pkgsJSON))
	return s.ExecCode(ctx, sessOrEndpoint, py, nil, timeout)
}

// RunOneShot allocates a runtime, executes Python code, and unassigns the VM unless keep is true.
func (s *Service) RunOneShot(ctx context.Context, req AssignRequest, code string, keep bool, timeout time.Duration) (ExecResult, error) {
	if strings.TrimSpace(code) == "" {
		return ExecResult{}, fmt.Errorf("%w: code must not be empty", ErrBadInput)
	}
	sv, err := s.Assign(ctx, req)
	if err != nil {
		return ExecResult{}, err
	}
	if !keep {
		defer func() {
			stopCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_, _ = s.StopSession(stopCtx, sv.Session, sv.AccountID, false)
		}()
	}
	return s.ExecCode(ctx, sv.Session, code, nil, timeout)
}

// ---- Jupyter Contents API (/api/contents/...) ----------------------------------------------------

func cleanContentsPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" || p == "." {
		return "content", nil
	}
	p = strings.ReplaceAll(p, "\\", "/")
	clean := path.Clean("/" + p)
	if clean == "/" {
		return "content", nil
	}
	rel := strings.TrimPrefix(clean, "/")
	if rel != "content" && !strings.HasPrefix(rel, "content/") {
		rel = "content/" + rel
	}
	return rel, nil
}

func escapeContentsPath(rel string) string {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "/api/contents/" + strings.Join(parts, "/")
}

func (s *Service) ListFiles(ctx context.Context, sessOrEndpoint, remotePath string) ([]FileEntry, error) {
	rel, err := cleanContentsPath(remotePath)
	if err != nil {
		return nil, err
	}
	rt, err := s.resolveRuntime(ctx, sessOrEndpoint)
	if err != nil {
		return nil, err
	}
	q := url.Values{"content": {"1"}}
	raw, code, err := s.runtimeRequest(ctx, rt, http.MethodGet, escapeContentsPath(rel), q, nil, 15*time.Second)
	if err != nil {
		return nil, err
	}
	if code == http.StatusNotFound {
		return nil, fmt.Errorf("%w: remote path %q", ErrNotFound, "/"+rel)
	}
	if code < 200 || code >= 300 {
		return nil, fmt.Errorf("colab: list files HTTP %d", code)
	}
	var node struct {
		Name         string          `json:"name"`
		Path         string          `json:"path"`
		Type         string          `json:"type"`
		Size         int64           `json:"size"`
		LastModified string          `json:"last_modified"`
		Content      json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &node); err != nil {
		return nil, err
	}
	if node.Type != "directory" {
		return []FileEntry{{
			Name:         node.Name,
			Path:         "/" + strings.TrimPrefix(node.Path, "/"),
			Type:         node.Type,
			Size:         node.Size,
			LastModified: node.LastModified,
		}}, nil
	}
	var items []struct {
		Name         string `json:"name"`
		Path         string `json:"path"`
		Type         string `json:"type"`
		Size         int64  `json:"size"`
		LastModified string `json:"last_modified"`
	}
	_ = json.Unmarshal(node.Content, &items)
	out := make([]FileEntry, 0, len(items))
	for _, it := range items {
		out = append(out, FileEntry{
			Name:         it.Name,
			Path:         "/" + strings.TrimPrefix(it.Path, "/"),
			Type:         it.Type,
			Size:         it.Size,
			LastModified: it.LastModified,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Service) ReadFile(ctx context.Context, sessOrEndpoint, remotePath string, asBase64 bool) (string, error) {
	rel, err := cleanContentsPath(remotePath)
	if err != nil {
		return "", err
	}
	rt, err := s.resolveRuntime(ctx, sessOrEndpoint)
	if err != nil {
		return "", err
	}
	q := url.Values{"content": {"1"}}
	if asBase64 {
		q.Set("format", "base64")
		q.Set("type", "file")
	}
	raw, code, err := s.runtimeRequest(ctx, rt, http.MethodGet, escapeContentsPath(rel), q, nil, 30*time.Second)
	if err != nil {
		return "", err
	}
	if code == http.StatusNotFound {
		return "", fmt.Errorf("%w: remote file %q", ErrNotFound, "/"+rel)
	}
	if code < 200 || code >= 300 {
		return "", fmt.Errorf("colab: read file HTTP %d", code)
	}
	var node struct {
		Content string `json:"content"`
		Format  string `json:"format"`
	}
	if err := json.Unmarshal(raw, &node); err != nil {
		return "", err
	}
	if !asBase64 && node.Format == "base64" {
		dec, err := base64.StdEncoding.DecodeString(node.Content)
		if err == nil {
			return string(dec), nil
		}
	}
	return node.Content, nil
}

func (s *Service) WriteFile(ctx context.Context, sessOrEndpoint, remotePath, content string, isBase64 bool) (FileEntry, error) {
	rel, err := cleanContentsPath(remotePath)
	if err != nil || rel == "content" {
		return FileEntry{}, fmt.Errorf("%w: target file path under /content is required", ErrBadInput)
	}
	rt, err := s.resolveRuntime(ctx, sessOrEndpoint)
	if err != nil {
		return FileEntry{}, err
	}
	b64 := content
	if !isBase64 {
		b64 = base64.StdEncoding.EncodeToString([]byte(content))
	} else if _, err := base64.StdEncoding.DecodeString(content); err != nil {
		return FileEntry{}, fmt.Errorf("%w: invalid base64 content", ErrBadInput)
	}
	payload := map[string]any{
		"name":    path.Base(rel),
		"path":    rel,
		"type":    "file",
		"format":  "base64",
		"content": b64,
	}
	raw, code, err := s.runtimeRequest(ctx, rt, http.MethodPut, escapeContentsPath(rel), nil, payload, 30*time.Second)
	if err != nil {
		return FileEntry{}, err
	}
	if code < 200 || code >= 300 {
		return FileEntry{}, fmt.Errorf("colab: write file HTTP %d", code)
	}
	var node struct {
		Name         string `json:"name"`
		Path         string `json:"path"`
		Type         string `json:"type"`
		Size         int64  `json:"size"`
		LastModified string `json:"last_modified"`
	}
	_ = json.Unmarshal(raw, &node)
	return FileEntry{
		Name:         path.Base(rel),
		Path:         "/" + rel,
		Type:         "file",
		Size:         node.Size,
		LastModified: node.LastModified,
	}, nil
}

func (s *Service) RemoveFile(ctx context.Context, sessOrEndpoint, remotePath string) error {
	rel, err := cleanContentsPath(remotePath)
	if err != nil || rel == "content" {
		return fmt.Errorf("%w: refusing to delete root /content directory", ErrBadInput)
	}
	rt, err := s.resolveRuntime(ctx, sessOrEndpoint)
	if err != nil {
		return err
	}
	_, code, err := s.runtimeRequest(ctx, rt, http.MethodDelete, escapeContentsPath(rel), nil, nil, 15*time.Second)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound {
		return fmt.Errorf("%w: remote file %q", ErrNotFound, "/"+rel)
	}
	if code < 200 || code >= 300 {
		return fmt.Errorf("colab: delete file HTTP %d", code)
	}
	return nil
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
