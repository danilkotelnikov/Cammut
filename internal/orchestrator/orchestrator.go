// Package orchestrator coordinates parallel isolated verification sandboxes across
// Cammut Colab Pro+ pools, AgentRun Groundbox partner credits, and Islo microVM sandboxes,
// with ArXloit 6+4 PAN/secret redaction, deterministic stdout compaction, anti-cheese inspection,
// and G0-G5 verification gates.
package orchestrator

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"cammut/internal/arxloit"
	"cammut/internal/colab"
	"cammut/internal/llm"
	"cammut/internal/netguard"
)

var (
	ErrBadInput     = errors.New("invalid orchestrator input")
	ErrNotFound     = errors.New("cohort not found")
	ErrUnconfigured = errors.New("sandbox backend credentials not configured")
	ErrHumanGate    = errors.New("gate G5 requires explicit human operator confirmation")
)

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadInput, fmt.Sprintf(format, a...))
}

const schema = `
CREATE TABLE IF NOT EXISTS orchestrator_config(
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS orchestrator_cohorts(
  id TEXT PRIMARY KEY,
  target TEXT NOT NULL,
  backend TEXT NOT NULL,
  parallel_lanes INTEGER NOT NULL,
  status TEXT NOT NULL,
  summary TEXT NOT NULL,
  lanes_json TEXT NOT NULL,
  gates_json TEXT NOT NULL,
  anti_cheese_ok INTEGER NOT NULL DEFAULT 1,
  secrets_redacted INTEGER NOT NULL DEFAULT 0,
  pans_masked INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS orchestrator_cohorts_created ON orchestrator_cohorts(created_at DESC);
`

// Config holds live-editable sandbox, compute, and tooling settings managed from the Cammut UI.
type Config struct {
	DefaultBackend     string  `json:"default_backend"`       // "colab" | "agentrun" | "islo"
	ColabAccount       string  `json:"colab_account"`         // "auto" or enrolled account id/label
	ColabRegion        string  `json:"colab_region"`          // "auto", "direct", or configured region id
	ColabGPU           string  `json:"colab_gpu"`             // "G4" | "A100" | "H100" | "L4" | "T4" | "CPU"
	ColabHighMem       bool    `json:"colab_high_mem"`        // High-RAM machine shape
	ColabSession       string  `json:"colab_session"`         // optional reusable session alias; empty attaches active runtime
	ParallelLanes      int     `json:"parallel_lanes"`        // 1..8 concurrent sandbox lanes
	AgentRunAccount    string  `json:"agentrun_account"`      // "auto" | "acct1" | "acct2"
	AgentRunBaseURL    string  `json:"agentrun_base_url"`     // AgentRun API base URL
	AgentRunFastAgent  string  `json:"agentrun_fast_agent"`   // optional agent id; empty resolves live from account
	AgentRunJudgeAgent string  `json:"agentrun_judge_agent"`  // optional judge agent id; empty resolves live from account
	AgentRunMaxCostUSD float64 `json:"agentrun_max_cost_usd"` // per-lane spend cap
	IsloControlURL     string  `json:"islo_control_url"`      // Islo control plane URL
	IsloComputeURL     string  `json:"islo_compute_url"`      // Islo compute plane URL
	IsloSecretName     string  `json:"islo_secret_name"`      // Vault secret name for Islo key
	IsloImage          string  `json:"islo_image"`            // container image
	IsloMemoryMB       int     `json:"islo_memory_mb"`        // memory limit in MB
	IsloVCPUs          int     `json:"islo_vcpus"`            // vCPU count
	IsloInternet       bool    `json:"islo_internet"`         // false = offline sandbox
	RedRoomURL         string  `json:"redroom_url"`           // optional local RedRoom URL
	ArcGatewayURL      string  `json:"arc_gateway_url"`       // optional local Arc Gateway URL
	ArXloitMasking     bool    `json:"arxloit_masking"`       // fail-closed 6+4 PAN & R007 secret scrubbing
	CompactMaxChars    int     `json:"compact_max_chars"`     // stdout compaction ceiling
}

// DefaultConfig returns a clean, unpinned orchestration configuration with dynamic pool selection.
func DefaultConfig() Config {
	return Config{
		DefaultBackend:     "colab",
		ColabAccount:       "auto",
		ColabRegion:        "auto",
		ColabGPU:           "L4",
		ColabHighMem:       false,
		ColabSession:       "",
		ParallelLanes:      4,
		AgentRunAccount:    "auto",
		AgentRunBaseURL:    "https://api.agentrun.ai/v2",
		AgentRunFastAgent:  "",
		AgentRunJudgeAgent: "",
		AgentRunMaxCostUSD: 2.0,
		IsloControlURL:     "https://api.islo.dev",
		IsloComputeURL:     "https://ca.compute.islo.dev",
		IsloSecretName:     "ISLO_API_KEY",
		IsloImage:          "python:3.12-slim",
		IsloMemoryMB:       2048,
		IsloVCPUs:          2,
		IsloInternet:       false,
		RedRoomURL:         "",
		ArcGatewayURL:      "",
		ArXloitMasking:     true,
		CompactMaxChars:    4000,
	}
}

var safeIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,95}$`)

// Validate enforces safe bounds and clean URLs on Config.
func (c *Config) Validate() error {
	switch c.DefaultBackend {
	case "colab", "agentrun", "islo":
	default:
		return bad("default_backend must be colab, agentrun, or islo")
	}
	if strings.TrimSpace(c.ColabAccount) == "" {
		c.ColabAccount = "auto"
	}
	if strings.TrimSpace(c.ColabRegion) == "" {
		c.ColabRegion = "auto"
	}
	if strings.TrimSpace(c.AgentRunAccount) == "" {
		c.AgentRunAccount = "auto"
	}
	switch strings.ToUpper(c.ColabGPU) {
	case "", "CPU", "T4", "L4", "G4", "A100", "H100":
		c.ColabGPU = strings.ToUpper(c.ColabGPU)
	default:
		return bad("colab_gpu must be CPU, T4, L4, G4, A100, or H100")
	}
	if c.ColabSession != "" && !safeIDRe.MatchString(c.ColabSession) {
		return bad("colab_session must match %s", safeIDRe)
	}
	if c.ParallelLanes < 1 || c.ParallelLanes > 8 {
		return bad("parallel_lanes must be between 1 and 8")
	}
	if c.AgentRunMaxCostUSD <= 0 || c.AgentRunMaxCostUSD > 100 {
		return bad("agentrun_max_cost_usd must be in (0, 100]")
	}
	parsedURLs := map[string]*url.URL{}
	for label, raw := range map[string]string{
		"agentrun_base_url": c.AgentRunBaseURL,
		"islo_control_url":  c.IsloControlURL,
		"islo_compute_url":  c.IsloComputeURL,
	} {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
			return bad("%s must be a clean http(s) URL", label)
		}
		if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
			return bad("%s must use https for non-loopback hosts", label)
		}
		parsedURLs[label] = u
	}
	if !sameIsloTrustDomain(parsedURLs["islo_control_url"], parsedURLs["islo_compute_url"]) {
		return bad("islo_compute_url must share the trust domain and scheme of islo_control_url")
	}
	if c.IsloMemoryMB < 256 || c.IsloMemoryMB > 65536 {
		return bad("islo_memory_mb must be between 256 and 65536")
	}
	if c.IsloVCPUs < 1 || c.IsloVCPUs > 32 {
		return bad("islo_vcpus must be between 1 and 32")
	}
	if c.CompactMaxChars < 500 || c.CompactMaxChars > 64000 {
		return bad("compact_max_chars must be between 500 and 64000")
	}
	return nil
}

// GateStatus tracks one gate in the G0-G5 anti-slop verification protocol.
type GateStatus struct {
	Gate      string `json:"gate"`   // G0..G5
	Title     string `json:"title"`
	Status    string `json:"status"` // pending | verified | failed | blocked
	Note      string `json:"note"`
	Actor     string `json:"actor,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

func defaultGates(now time.Time) []GateStatus {
	ts := now.UTC().Format(time.RFC3339)
	return []GateStatus{
		{Gate: "G0", Title: "Scope lock, MX, PR/remote-branch/issue/sibling-repo & mailbox dedup", Status: "pending", UpdatedAt: ts},
		{Gate: "G1", Title: "Real-dependency isolated sandbox reproduction (no third-party mocks)", Status: "pending", UpdatedAt: ts},
		{Gate: "G2", Title: "Trust-boundary, commit-history (git log -S) & accepted-risk disprover", Status: "pending", UpdatedAt: ts},
		{Gate: "G3A", Title: "Cross-family invariant falsification (GPT-6 Astra / Particle-1 / GPT-6.2 Sol)", Status: "pending", UpdatedAt: ts},
		{Gate: "G3B", Title: "ZDR/TEE HTTP/2 verification (Arcee-Trinity / Hinoki-HO1)", Status: "pending", UpdatedAt: ts},
		{Gate: "G4", Title: "Deterministic quality_gate.mjs security & concrete asset impact proof", Status: "pending", UpdatedAt: ts},
		{Gate: "G5", Title: "Mandatory human owner confirmation", Status: "pending", Note: "Locked until owner signs off", UpdatedAt: ts},
	}
}

// LaneSpec describes one isolated verification task inside a parallel cohort.
type LaneSpec struct {
	Label   string `json:"label"`
	Command string `json:"command"` // shell command, Python verification script, or AgentRun audit prompt
}

// LaneResult records the compacted, DLP-scrubbed result fetched from one isolated sandbox worker.
type LaneResult struct {
	Lane            int      `json:"lane"`
	Label           string   `json:"label"`
	Backend         string   `json:"backend"`
	SandboxID       string   `json:"sandbox_id"`
	OK              bool     `json:"ok"`
	ExitCode        int      `json:"exit_code"`
	DurationMS      int64    `json:"duration_ms"`
	CompactedOutput string   `json:"compacted_output"`
	RawSHA256       string   `json:"raw_sha256"`
	RawBytes        int      `json:"raw_bytes"`
	AntiCheeseOK    bool     `json:"anti_cheese_ok"`
	CheeseFlags     []string `json:"cheese_flags,omitempty"`
	SecretsRedacted int      `json:"secrets_redacted"`
	PANsMasked      int      `json:"pans_masked"`
	CVEs            []string `json:"cves,omitempty"`
	Error           string   `json:"error,omitempty"`
}

// CohortRun represents one multi-lane parallel sandbox execution and its G0-G5 verification state.
type CohortRun struct {
	ID              string       `json:"id"`
	Target          string       `json:"target"`
	Backend         string       `json:"backend"`
	ParallelLanes   int          `json:"parallel_lanes"`
	Status          string       `json:"status"` // running | completed | failed
	Summary         string       `json:"summary"`
	Lanes           []LaneResult `json:"lanes"`
	Gates           []GateStatus `json:"gates"`
	AntiCheeseOK    bool         `json:"anti_cheese_ok"`
	SecretsRedacted int          `json:"secrets_redacted"`
	PANsMasked      int          `json:"pans_masked"`
	CreatedAt       string       `json:"created_at"`
	FinishedAt      string       `json:"finished_at,omitempty"`
}

// Options wires the orchestrator to Cammut's database, Colab service, secret resolver, and optional HTTP client hook.
type Options struct {
	DB            *sql.DB
	Colab         *colab.Service
	ResolveSecret func(name, purpose, host string) (string, error)
	AllowPrivate  bool
	HTTPClient    *http.Client // optional test override; production uses netguard
	Now           func() time.Time
}

// Service manages parallel sandbox cohorts, Islo/AgentRun/Colab dispatch, and G0-G5 gates.
type Service struct {
	db            *sql.DB
	colab         *colab.Service
	resolveSecret func(name, purpose, host string) (string, error)
	allowPrivate  bool
	httpClient    *http.Client
	now           func() time.Time

	isloMu      sync.Mutex
	isloJWT     string
	isloKeyHash string
	isloExp     time.Time
}

// New initializes the orchestrator tables and returns a ready Service.
func New(o Options) (*Service, error) {
	if o.DB == nil {
		return nil, errors.New("orchestrator needs a database")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if _, err := o.DB.Exec(schema); err != nil {
		return nil, fmt.Errorf("init orchestrator schema: %w", err)
	}
	s := &Service{
		db:            o.DB,
		colab:         o.Colab,
		resolveSecret: o.ResolveSecret,
		allowPrivate:  o.AllowPrivate,
		httpClient:    o.HTTPClient,
		now:           o.Now,
	}
	// Seed default configuration if absent.
	if _, err := s.loadStoredConfig(); errors.Is(err, sql.ErrNoRows) {
		_ = s.SaveConfig(DefaultConfig())
	}
	return s, nil
}

func (s *Service) loadStoredConfig() (Config, error) {
	var raw string
	err := s.db.QueryRow(`SELECT value FROM orchestrator_config WHERE key='active'`).Scan(&raw)
	if err != nil {
		return Config{}, err
	}
	cfg := DefaultConfig()
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultConfig(), nil
	}
	return cfg, nil
}

// GetConfig returns the active orchestrator configuration.
func (s *Service) GetConfig() Config {
	cfg, err := s.loadStoredConfig()
	if err != nil {
		return DefaultConfig()
	}
	return cfg
}

// SaveConfig validates and persists the orchestrator configuration.
func (s *Service) SaveConfig(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO orchestrator_config(key,value,updated_at) VALUES('active',?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, string(raw), s.now().Unix())
	return err
}

var antiCheesePatterns = []struct {
	label string
	re    *regexp.Regexp
}{
	{"vm.prank", regexp.MustCompile(`\bvm\.prank\s*\(`)},
	{"vm.startPrank", regexp.MustCompile(`\bvm\.startPrank\s*\(`)},
	{"vm.deal", regexp.MustCompile(`\bvm\.deal\s*\(`)},
	{"vm.store", regexp.MustCompile(`\bvm\.store\s*\(`)},
	{"vm.etch", regexp.MustCompile(`\bvm\.etch\s*\(`)},
	{"vm.mockCall", regexp.MustCompile(`\bvm\.mockCall\s*\(`)},
	{"hardhat_impersonateAccount", regexp.MustCompile(`hardhat_impersonateAccount`)},
	{"anvil_setBalance", regexp.MustCompile(`anvil_setBalance`)},
	{"anvil_setStorageAt", regexp.MustCompile(`anvil_setStorageAt`)},
}

// CheckAntiCheese detects prohibited state-override cheatcodes in verification scripts or PoC traces.
func CheckAntiCheese(content string) (bool, []string) {
	var flags []string
	for _, p := range antiCheesePatterns {
		if p.re.MatchString(content) {
			flags = append(flags, p.label)
		}
	}
	return len(flags) == 0, flags
}

// SanitizedOutput holds the DLP-scrubbed, compacted view of a sandbox worker's raw stdout/stderr.
type SanitizedOutput struct {
	Compacted       string
	RawSHA256       string
	RawBytes        int
	SecretsRedacted int
	PANsMasked      int
	CVEs            []string
}

// SanitizeAndCompact hashes raw logs, applies ArXloit Core masking, extracts CVEs, and compacts verbose traces.
func SanitizeAndCompact(raw string, mask bool, maxChars int) SanitizedOutput {
	sum := sha256.Sum256([]byte(raw))
	out := SanitizedOutput{
		RawSHA256: hex.EncodeToString(sum[:]),
		RawBytes:  len(raw),
	}
	clean := raw
	if mask {
		var secN, panN int
		clean, secN, panN = arxloit.RedactAndMask(raw)
		out.SecretsRedacted = secN
		out.PANsMasked = panN
		if len(clean) <= 256<<10 {
			if ioc, err := arxloit.ExtractIOCs(clean); err == nil {
				out.CVEs = ioc.CVEs
			}
		}
	}
	out.Compacted = llm.CompactToolPayload(clean, maxChars)
	return out
}

func (s *Service) secret(name, purpose, host string) string {
	if name == "" {
		return ""
	}
	if s.resolveSecret != nil {
		if v, err := s.resolveSecret(name, purpose, host); err == nil && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return strings.TrimSpace(os.Getenv(name))
}

// IsloStatus reports Islo credential availability without revealing the secret.
type IsloStatus struct {
	Configured bool   `json:"configured"`
	SecretName string `json:"secret_name"`
	ControlURL string `json:"control_url"`
	ComputeURL string `json:"compute_url"`
	Image      string `json:"image"`
	Internet   bool   `json:"internet_enabled"`
}

// BridgeStatus summarizes local RedRoom / Arc Gateway / ArXloit readiness.
type BridgeStatus struct {
	ArXloitReady   bool   `json:"arxloit_ready"`
	DialPlansCount int    `json:"dialplans_count"`
	BinsCount      int    `json:"bins_count"`
	RedRoomURL     string `json:"redroom_url"`
	ArcGatewayURL  string `json:"arc_gateway_url"`
}

// InspectIslo checks whether ISLO_API_KEY is present in Vault or environment.
func (s *Service) InspectIslo(cfg Config) IsloStatus {
	u, _ := url.Parse(cfg.IsloControlURL)
	host := ""
	if u != nil {
		host = strings.ToLower(u.Hostname())
	}
	key := s.secret(cfg.IsloSecretName, "mcp-upstream-bearer", host)
	return IsloStatus{
		Configured: key != "",
		SecretName: cfg.IsloSecretName,
		ControlURL: cfg.IsloControlURL,
		ComputeURL: cfg.IsloComputeURL,
		Image:      cfg.IsloImage,
		Internet:   cfg.IsloInternet,
	}
}

// InspectBridges returns embedded ArXloit Core telemetry and configured local door URLs.
func (s *Service) InspectBridges(cfg Config) BridgeStatus {
	bs := BridgeStatus{
		RedRoomURL:    cfg.RedRoomURL,
		ArcGatewayURL: cfg.ArcGatewayURL,
	}
	if svc, err := arxloit.Default(); err == nil {
		st := svc.Stats()
		bs.ArXloitReady = true
		bs.DialPlansCount = st.DialPlansCount
		bs.BinsCount = st.BinsCount
	}
	return bs
}

var gpuTierRank = map[string]int{
	"H100": 6,
	"G4":   5,
	"A100": 4,
	"L4":   3,
	"T4":   2,
	"":     1,
	"CPU":  1,
}

func (s *Service) findActiveColabSession(ctx context.Context, session, account string) (colab.SessionView, bool) {
	st, err := s.colab.Status(ctx)
	if err != nil || len(st.Sessions) == 0 {
		return colab.SessionView{}, false
	}
	sessTrim := strings.TrimSpace(session)
	acctTrim := strings.TrimSpace(account)
	var best colab.SessionView
	bestRank := -1
	for _, sv := range st.Sessions {
		if sessTrim != "" && sv.Session != sessTrim && sv.Endpoint != sessTrim {
			continue
		}
		if acctTrim != "" && !strings.EqualFold(acctTrim, "auto") {
			if sv.AccountID != acctTrim && !strings.EqualFold(sv.Account, acctTrim) && !strings.EqualFold(sv.Email, acctTrim) {
				continue
			}
		}
		rk := gpuTierRank[strings.ToUpper(sv.Accelerator)]
		if rk > bestRank {
			best = sv
			bestRank = rk
		}
	}
	return best, bestRank >= 0
}

func (s *Service) assignColabWithFailover(ctx context.Context, session, account, region, gpu string, hm bool) (colab.SessionView, string, bool, error) {
	if existing, ok := s.findActiveColabSession(ctx, session, account); ok {
		resolved := strings.ToUpper(existing.Accelerator)
		if resolved == "" {
			resolved = "CPU"
		}
		return existing, resolved, existing.HighMem, nil
	}
	gpuUpper := strings.ToUpper(strings.TrimSpace(gpu))
	if gpuUpper == "" {
		gpuUpper = "L4"
	}
	type shape struct {
		gpu string
		hm  bool
	}
	hmOnly := func(g string) bool { return g == "G4" || g == "H100" }
	var candidates []shape
	if hmOnly(gpuUpper) {
		candidates = []shape{{gpuUpper, true}}
	} else if hm {
		candidates = []shape{{gpuUpper, true}, {gpuUpper, false}}
	} else {
		candidates = []shape{{gpuUpper, false}, {gpuUpper, true}}
	}
	for _, fb := range []shape{{"G4", true}, {"A100", true}, {"A100", false}, {"L4", false}, {"L4", true}, {"T4", false}, {"CPU", false}} {
		dup := false
		for _, c := range candidates {
			if c == fb {
				dup = true
				break
			}
		}
		if !dup {
			candidates = append(candidates, fb)
		}
	}
	var lastErr error
	for _, cand := range candidates {
		apiGPU := cand.gpu
		if apiGPU == "CPU" {
			apiGPU = ""
		}
		sv, err := s.colab.Assign(ctx, colab.AssignRequest{
			Session: session,
			Account: account,
			Region:  region,
			GPU:     apiGPU,
			HighMem: cand.hm,
		})
		if err == nil {
			resolvedGPU := cand.gpu
			if resolvedGPU == "" {
				resolvedGPU = "CPU"
			}
			return sv, resolvedGPU, cand.hm, nil
		}
		lastErr = err
		if !errors.Is(err, colab.ErrQuota) {
			break
		}
	}
	return colab.SessionView{}, gpuUpper, hm, lastErr
}

// PrelaunchColab allocates or attaches a live Colab Pro+ runtime across accounts and regions and verifies responsiveness.
func (s *Service) PrelaunchColab(ctx context.Context, session, account, region, gpu string, highMem *bool) (colab.SessionView, string, error) {
	if s.colab == nil {
		return colab.SessionView{}, "", fmt.Errorf("%w: colab service not mounted", ErrUnconfigured)
	}
	cfg := s.GetConfig()
	if strings.TrimSpace(session) == "" {
		session = cfg.ColabSession
	}
	if strings.TrimSpace(account) == "" {
		account = cfg.ColabAccount
	}
	if strings.TrimSpace(region) == "" {
		region = cfg.ColabRegion
	}
	if strings.TrimSpace(gpu) == "" {
		gpu = cfg.ColabGPU
	}
	hm := cfg.ColabHighMem
	if highMem != nil {
		hm = *highMem
	}
	sv, resolvedGPU, resolvedHM, err := s.assignColabWithFailover(ctx, session, account, region, gpu, hm)
	if err != nil {
		return colab.SessionView{}, "", err
	}
	probe, perr := s.colab.ExecShell(ctx, sv.Session, "uname -sr && python3 --version", "/content", nil, 30*time.Second)
	probeNote := "runtime assigned"
	if perr == nil && probe.OK {
		probeNote = strings.TrimSpace(probe.Stdout)
	}
	cfg.ColabAccount = account
	cfg.ColabRegion = region
	cfg.ColabGPU = resolvedGPU
	cfg.ColabHighMem = resolvedHM
	cfg.ColabSession = sv.Session
	_ = s.SaveConfig(cfg)
	return sv, probeNote, nil
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func registrableDomain(host string) string {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "."))
	parts := strings.Split(h, ".")
	if len(parts) < 2 {
		return h
	}
	return parts[len(parts)-2] + "." + parts[len(parts)-1]
}

// sameIsloTrustDomain ensures an Islo session bearer minted by controlURL is never sent to an unrelated third-party compute origin.
func sameIsloTrustDomain(ctrl, comp *url.URL) bool {
	if ctrl == nil || comp == nil || ctrl.Scheme != comp.Scheme {
		return false
	}
	h1 := strings.ToLower(ctrl.Hostname())
	h2 := strings.ToLower(comp.Hostname())
	if h1 == "" || h2 == "" {
		return false
	}
	if h1 == h2 {
		return ctrl.Port() == comp.Port() || !isLoopbackHost(h1)
	}
	if isLoopbackHost(h1) || isLoopbackHost(h2) {
		return false
	}
	d1 := registrableDomain(h1)
	return strings.Contains(d1, ".") && d1 == registrableDomain(h2)
}

func (s *Service) doHTTP(ctx context.Context, method, rawURL string, headers map[string]string, body []byte, allowPriv bool, timeout time.Duration) ([]byte, int, error) {
	if s.httpClient != nil {
		noRedir := *s.httpClient
		noRedir.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		var rdr io.Reader
		if len(body) > 0 {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, rawURL, rdr)
		if err != nil {
			return nil, 400, err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := noRedir.Do(req)
		if err != nil {
			return nil, 502, err
		}
		defer resp.Body.Close()
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return raw, resp.StatusCode, rerr
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, 400, err
	}
	baseOrigin := u.Scheme + "://" + u.Host
	orig, err := netguard.ParseURL(baseOrigin)
	if err != nil {
		return nil, 400, err
	}
	var grants []netguard.HostPort
	if allowPriv || s.allowPrivate {
		grants = append(grants, netguard.HostPort{Host: orig.Host, Port: orig.Port})
	}
	g, err := netguard.New(netguard.Config{
		Allow:  []netguard.Origin{orig},
		Grants: grants,
		Timeouts: netguard.Timeouts{
			Connect: 10 * time.Second, TLSHandshake: 10 * time.Second,
			ResponseHeader: timeout, StreamIdle: timeout, Total: timeout, PoolIdle: 15 * time.Second,
		},
	})
	if err != nil {
		return nil, 502, err
	}
	defer g.CloseIdleConnections()
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	req, err := g.NewRequest(ctx, method, rawURL, rdr)
	if err != nil {
		return nil, 400, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := g.Client().Do(req)
	if err != nil {
		return nil, 502, err
	}
	defer resp.Body.Close()
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return raw, resp.StatusCode, rerr
}

// isloSessionToken exchanges ISLO_API_KEY at POST {controlURL}/auth/token and caches the short-lived JWT bound to the control+compute origin pair.
func (s *Service) isloSessionToken(ctx context.Context, cfg Config) (string, string, error) {
	u, err := url.Parse(cfg.IsloControlURL)
	if err != nil {
		return "", "", bad("invalid islo_control_url")
	}
	compU, err := url.Parse(cfg.IsloComputeURL)
	if err != nil || !sameIsloTrustDomain(u, compU) {
		return "", "", bad("islo_compute_url is outside the approved islo_control_url trust domain")
	}
	apiKey := s.secret(cfg.IsloSecretName, "mcp-upstream-bearer", strings.ToLower(u.Hostname()))
	if apiKey == "" {
		return "", "", fmt.Errorf("%w: set %s in Cammut Vault or environment", ErrUnconfigured, cfg.IsloSecretName)
	}
	kh := sha256.Sum256([]byte(cfg.IsloControlURL + "|" + cfg.IsloComputeURL + "|" + apiKey))
	keyDigest := hex.EncodeToString(kh[:])

	s.isloMu.Lock()
	defer s.isloMu.Unlock()
	if s.isloJWT != "" && s.isloKeyHash == keyDigest && s.now().Before(s.isloExp) {
		return s.isloJWT, apiKey, nil
	}

	payload, _ := json.Marshal(map[string]string{"access_key": apiKey})
	endpoint := strings.TrimRight(cfg.IsloControlURL, "/") + "/auth/token"
	raw, code, err := s.doHTTP(ctx, http.MethodPost, endpoint, map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
	}, payload, s.allowPrivate, 15*time.Second)
	if err != nil {
		return "", apiKey, fmt.Errorf("islo token exchange failed: %v", redactTok(err.Error(), apiKey))
	}
	if code >= 400 {
		return "", apiKey, fmt.Errorf("islo token exchange HTTP %d: %s", code, redactTok(strings.TrimSpace(string(raw)), apiKey))
	}
	var resp struct {
		SessionToken string `json:"session_token"`
		CookieMaxAge int    `json:"cookie_max_age"`
	}
	if json.Unmarshal(raw, &resp) != nil || resp.SessionToken == "" {
		return "", apiKey, errors.New("islo token exchange returned no session_token")
	}
	ttl := time.Duration(resp.CookieMaxAge)*time.Second - 60*time.Second
	if ttl < 30*time.Second {
		ttl = 5 * time.Minute
	}
	s.isloJWT = resp.SessionToken
	s.isloKeyHash = keyDigest
	s.isloExp = s.now().Add(ttl)
	return resp.SessionToken, apiKey, nil
}

func redactTok(text string, secrets ...string) string {
	out := text
	for _, sec := range secrets {
		if sec != "" {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	clean, _, _ := arxloit.RedactAndMask(out)
	return clean
}

func newID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

// CohortRequest specifies a multi-lane parallel sandbox execution.
type CohortRequest struct {
	Target  string     `json:"target"`
	Backend string     `json:"backend"` // "" uses cfg.DefaultBackend ("colab", "islo", "agentrun")
	Lanes   []LaneSpec `json:"lanes"`
}

// RunCohort spawns parallel isolated verification lanes across Colab (Compute-3), Islo, or AgentRun,
// fetches their outputs, applies anti-cheese + ArXloit DLP + compaction, and records G0-G5 gates.
func (s *Service) RunCohort(ctx context.Context, req CohortRequest) (CohortRun, error) {
	cfg := s.GetConfig()
	target := strings.TrimSpace(req.Target)
	if target == "" {
		return CohortRun{}, bad("target name or scope is required")
	}
	backend := strings.ToLower(strings.TrimSpace(req.Backend))
	if backend == "" {
		backend = cfg.DefaultBackend
	}
	switch backend {
	case "colab", "islo", "agentrun":
	default:
		return CohortRun{}, bad("backend must be colab, islo, or agentrun")
	}
	if len(req.Lanes) == 0 {
		return CohortRun{}, bad("at least one lane specification is required")
	}
	if len(req.Lanes) > 8 {
		return CohortRun{}, bad("at most 8 parallel lanes are allowed per cohort")
	}
	for i := range req.Lanes {
		req.Lanes[i].Command = strings.TrimSpace(req.Lanes[i].Command)
		if req.Lanes[i].Command == "" {
			return CohortRun{}, bad("lane %d command is empty", i+1)
		}
		if strings.TrimSpace(req.Lanes[i].Label) == "" {
			req.Lanes[i].Label = fmt.Sprintf("lane-%d", i+1)
		}
	}

	started := s.now()
	cohortID := newID("coh")

	// For Colab backend, attach any active live session first or allocate across the Pro+ pool.
	var colabSession string
	var colabAcctLabel string
	if backend == "colab" {
		if s.colab == nil {
			return CohortRun{}, fmt.Errorf("%w: colab service unavailable", ErrUnconfigured)
		}
		sv, _, _, err := s.assignColabWithFailover(ctx, cfg.ColabSession, cfg.ColabAccount, cfg.ColabRegion, cfg.ColabGPU, cfg.ColabHighMem)
		if err != nil {
			return CohortRun{}, err
		}
		colabSession = sv.Session
		colabAcctLabel = sv.Account
		if colabAcctLabel == "" {
			colabAcctLabel = sv.AccountID
		}
	}

	maxConc := cfg.ParallelLanes
	if maxConc < 1 {
		maxConc = 1
	}
	sem := make(chan struct{}, maxConc)
	results := make([]LaneResult, len(req.Lanes))
	var wg sync.WaitGroup

	for i, sp := range req.Lanes {
		wg.Add(1)
		go func(idx int, spec LaneSpec) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = LaneResult{Lane: idx + 1, Label: spec.Label, Backend: backend, Error: "cancelled"}
				return
			}
			lStart := s.now()
			var rawOut string
			var exitCode int
			var sbxID string
			var lerr error

			switch backend {
			case "colab":
				rawOut, exitCode, sbxID, lerr = s.execColabLane(ctx, cohortID, colabAcctLabel, colabSession, idx+1, spec)
			case "islo":
				rawOut, exitCode, sbxID, lerr = s.execIsloLane(ctx, cohortID, idx+1, spec, cfg)
			case "agentrun":
				rawOut, exitCode, sbxID, lerr = s.execAgentRunLane(ctx, idx+1, spec, cfg)
			}

			antiOK, flags := CheckAntiCheese(spec.Command + "\n" + rawOut)
			san := SanitizeAndCompact(rawOut, cfg.ArXloitMasking, cfg.CompactMaxChars)

			res := LaneResult{
				Lane:            idx + 1,
				Label:           spec.Label,
				Backend:         backend,
				SandboxID:       sbxID,
				OK:              lerr == nil && exitCode == 0 && antiOK,
				ExitCode:        exitCode,
				DurationMS:      s.now().Sub(lStart).Milliseconds(),
				CompactedOutput: san.Compacted,
				RawSHA256:       san.RawSHA256,
				RawBytes:        san.RawBytes,
				AntiCheeseOK:    antiOK,
				CheeseFlags:     flags,
				SecretsRedacted: san.SecretsRedacted,
				PANsMasked:      san.PANsMasked,
				CVEs:            san.CVEs,
			}
			if lerr != nil {
				res.Error = sanError(lerr)
			}
			results[idx] = res
		}(i, sp)
	}
	wg.Wait()

	finished := s.now()
	allAntiOK := true
	passedLanes := 0
	totalSecrets := 0
	totalPANs := 0
	for _, r := range results {
		if !r.AntiCheeseOK {
			allAntiOK = false
		}
		if r.OK {
			passedLanes++
		}
		totalSecrets += r.SecretsRedacted
		totalPANs += r.PANsMasked
	}

	gates := defaultGates(finished)
	if !allAntiOK {
		gates[1].Status = "failed"
		gates[1].Note = "Forbidden state-override cheatcode detected in lane script or output"
	} else if passedLanes > 0 {
		gates[1].Status = "verified"
		gates[1].Note = fmt.Sprintf("%d/%d sandbox lanes reproduced cleanly with zero cheatcodes", passedLanes, len(results))
	} else {
		gates[1].Status = "failed"
		gates[1].Note = "Zero sandbox lanes exited cleanly"
	}

	status := "completed"
	if passedLanes == 0 {
		status = "failed"
	}
	summary := fmt.Sprintf("%d/%d parallel %s sandbox lanes succeeded (anti-cheese=%v)", passedLanes, len(results), backend, allAntiOK)

	run := CohortRun{
		ID:              cohortID,
		Target:          target,
		Backend:         backend,
		ParallelLanes:   len(results),
		Status:          status,
		Summary:         summary,
		Lanes:           results,
		Gates:           gates,
		AntiCheeseOK:    allAntiOK,
		SecretsRedacted: totalSecrets,
		PANsMasked:      totalPANs,
		CreatedAt:       started.UTC().Format(time.RFC3339),
		FinishedAt:      finished.UTC().Format(time.RFC3339),
	}
	_ = s.saveCohort(run, started.Unix(), finished.Unix())
	return run, nil
}

func sanError(err error) string {
	clean, _, _ := arxloit.RedactAndMask(err.Error())
	if len(clean) > 400 {
		clean = clean[:400] + "…"
	}
	return clean
}

func (s *Service) execColabLane(ctx context.Context, cohortID, acctLabel, session string, laneNum int, spec LaneSpec) (string, int, string, error) {
	// Unique per-cohort directory prevents overlapping or sequential cohorts on a shared runtime from clobbering files.
	workdir := fmt.Sprintf("/content/cammut-lanes/%s/lane-%d", cohortID, laneNum)
	cmd := fmt.Sprintf("mkdir -p '%s' && ( trap 'rm -rf %q' EXIT; cd '%s' && (%s) )", workdir, workdir, workdir, spec.Command)
	sbxTag := session
	if acctLabel != "" {
		sbxTag = acctLabel + ":" + session
	}
	res, err := s.colab.ExecShell(ctx, session, cmd, "/content", nil, 180*time.Second)
	if err != nil {
		return "", 1, sbxTag, err
	}
	combined := strings.TrimSpace(res.Stdout)
	if strings.TrimSpace(res.Stderr) != "" {
		if combined != "" {
			combined += "\n[stderr]\n"
		}
		combined += strings.TrimSpace(res.Stderr)
	}
	code := res.ExitCode
	if !res.OK && code == 0 {
		code = 1
	}
	return combined, code, sbxTag, nil
}

func (s *Service) execIsloLane(ctx context.Context, cohortID string, laneNum int, spec LaneSpec, cfg Config) (string, int, string, error) {
	jwt, apiKey, err := s.isloSessionToken(ctx, cfg)
	if err != nil {
		return "", 1, "", err
	}
	sbxName := fmt.Sprintf("%s-l%d", cohortID, laneNum)
	compBase := strings.TrimRight(cfg.IsloComputeURL, "/")
	headers := map[string]string{
		"Authorization": "Bearer " + jwt,
		"Content-Type":  "application/json",
		"Accept":        "application/json",
	}
	createBody, _ := json.Marshal(map[string]any{
		"name":             sbxName,
		"image":            cfg.IsloImage,
		"memory_mb":        cfg.IsloMemoryMB,
		"vcpus":            cfg.IsloVCPUs,
		"internet_enabled": cfg.IsloInternet,
		"workdir":          "/tmp",
	})
	rawCreate, cCode, err := s.doHTTP(ctx, http.MethodPost, compBase+"/sandboxes", headers, createBody, s.allowPrivate, 30*time.Second)
	if err != nil {
		return "", 1, sbxName, fmt.Errorf("islo create sandbox: %s", redactTok(err.Error(), jwt, apiKey))
	}
	if cCode >= 400 {
		return "", 1, sbxName, fmt.Errorf("islo create sandbox HTTP %d: %s", cCode, redactTok(string(rawCreate), jwt, apiKey))
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _, _ = s.doHTTP(dctx, http.MethodDelete, compBase+"/sandboxes/"+url.PathEscape(sbxName), headers, nil, s.allowPrivate, 10*time.Second)
	}()

	execBody, _ := json.Marshal(map[string]any{
		"command": []string{"sh", "-lc", spec.Command},
		"workdir": "/tmp",
	})
	rawExec, eCode, err := s.doHTTP(ctx, http.MethodPost, compBase+"/sandboxes/"+url.PathEscape(sbxName)+"/exec", headers, execBody, s.allowPrivate, 30*time.Second)
	if err != nil || eCode >= 400 {
		if err != nil {
			return "", 1, sbxName, fmt.Errorf("islo exec: %s", redactTok(err.Error(), jwt, apiKey))
		}
		return "", 1, sbxName, fmt.Errorf("islo exec HTTP %d: %s", eCode, redactTok(string(rawExec), jwt, apiKey))
	}
	var started struct {
		ExecID string `json:"exec_id"`
		Status string `json:"status"`
	}
	if json.Unmarshal(rawExec, &started) != nil || started.ExecID == "" {
		return "", 1, sbxName, errors.New("islo exec returned no exec_id")
	}

	pollURL := compBase + "/sandboxes/" + url.PathEscape(sbxName) + "/exec/" + url.PathEscape(started.ExecID)
	for attempt := 0; attempt < 45; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", 1, sbxName, ctx.Err()
			case <-time.After(1200 * time.Millisecond):
			}
		}
		rawRes, rCode, rerr := s.doHTTP(ctx, http.MethodGet, pollURL, headers, nil, s.allowPrivate, 15*time.Second)
		if rerr != nil || rCode >= 400 {
			continue
		}
		var out struct {
			Status   string `json:"status"`
			Stdout   string `json:"stdout"`
			Stderr   string `json:"stderr"`
			ExitCode *int   `json:"exit_code"`
		}
		if json.Unmarshal(rawRes, &out) != nil {
			continue
		}
		st := strings.ToLower(out.Status)
		if st == "running" || st == "queued" || st == "starting" {
			continue
		}
		combined := strings.TrimSpace(out.Stdout)
		if strings.TrimSpace(out.Stderr) != "" {
			if combined != "" {
				combined += "\n[stderr]\n"
			}
			combined += strings.TrimSpace(out.Stderr)
		}
		ec := 0
		if out.ExitCode != nil {
			ec = *out.ExitCode
		} else if st != "completed" && st != "succeeded" && st != "done" && st != "exited" {
			ec = 1
		}
		return combined, ec, "islo:" + sbxName, nil
	}
	return "", 1, "islo:" + sbxName, errors.New("islo sandbox execution timed out awaiting completion")
}

func (s *Service) execAgentRunLane(ctx context.Context, laneNum int, spec LaneSpec, cfg Config) (string, int, string, error) {
	u, err := url.Parse(cfg.AgentRunBaseURL)
	if err != nil {
		return "", 1, "", bad("invalid agentrun_base_url")
	}
	host := strings.ToLower(u.Hostname())
	secretNames := []struct{ acct, sec string }{
		{"acct1", "AGENTRUN_API_KEY"},
		{"acct2", "AGENTRUN_API_KEY_2"},
	}
	var chosenAcct, token string
	for _, item := range secretNames {
		if cfg.AgentRunAccount != "" && cfg.AgentRunAccount != "auto" && cfg.AgentRunAccount != item.acct {
			continue
		}
		if v := s.secret(item.sec, "mcp-upstream-bearer", host); v != "" {
			chosenAcct, token = item.acct, v
			break
		}
	}
	if token == "" {
		return "", 1, "", fmt.Errorf("%w: no AgentRun key available for %s", ErrUnconfigured, cfg.AgentRunAccount)
	}
	base := strings.TrimRight(cfg.AgentRunBaseURL, "/")
	headers := map[string]string{
		"Authorization": "Bearer " + token,
		"Content-Type":  "application/json",
		"Accept":        "application/json",
	}
	agentID := strings.TrimSpace(cfg.AgentRunFastAgent)
	if agentID == "" {
		discovered, derr := s.discoverLiveAgentRunAgent(ctx, base, headers, token)
		if derr != nil {
			return "", 1, chosenAcct, derr
		}
		agentID = discovered
	}
	payloadObj := map[string]any{
		"input": map[string]any{
			"content": spec.Command,
			"mode":    "verify",
			"scope":   fmt.Sprintf("sandbox-lane-%d", laneNum),
		},
	}
	if cfg.AgentRunMaxCostUSD > 0 {
		payloadObj["max_cost_usd"] = cfg.AgentRunMaxCostUSD
	}
	payload, _ := json.Marshal(payloadObj)
	startURL := base + "/agents/" + url.PathEscape(agentID) + "/runs"
	raw, code, err := s.doHTTP(ctx, http.MethodPost, startURL, headers, payload, s.allowPrivate, 25*time.Second)
	if err != nil {
		return "", 1, chosenAcct, fmt.Errorf("agentrun start: %s", redactTok(err.Error(), token))
	}
	if code >= 400 {
		return "", 1, chosenAcct, fmt.Errorf("agentrun HTTP %d: %s", code, redactTok(string(raw), token))
	}
	var started map[string]any
	_ = json.Unmarshal(raw, &started)
	runID, _ := started["run_id"].(string)
	if runID == "" {
		runID, _ = started["id"].(string)
	}
	if runID == "" {
		return redactTok(string(raw), token), 0, chosenAcct, nil
	}

	pollURL := base + "/runs/" + url.PathEscape(runID)
	for attempt := 0; attempt < 90; attempt++ {
		st, _ := started["status"].(string)
		st = strings.ToLower(strings.TrimSpace(st))
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", 1, chosenAcct + ":" + runID, ctx.Err()
			case <-time.After(1500 * time.Millisecond):
			}
			rawPoll, pCode, perr := s.doHTTP(ctx, http.MethodGet, pollURL, headers, nil, s.allowPrivate, 15*time.Second)
			if perr != nil || pCode >= 400 {
				continue
			}
			var next map[string]any
			if json.Unmarshal(rawPoll, &next) != nil {
				continue
			}
			started = next
			st, _ = started["status"].(string)
			st = strings.ToLower(strings.TrimSpace(st))
		}
		if st == "" || st == "queued" || st == "working" || st == "running" || st == "starting" {
			continue
		}
		if st == "completed" {
			if resObj, ok := started["result"].(map[string]any); ok {
				if ans, ok := resObj["final_answer"].(string); ok && strings.TrimSpace(ans) != "" {
					return redactTok(ans, token), 0, chosenAcct + ":" + runID, nil
				}
				if outVal, ok := resObj["output"]; ok && outVal != nil {
					b, _ := json.Marshal(outVal)
					return redactTok(string(b), token), 0, chosenAcct + ":" + runID, nil
				}
			}
			b, _ := json.Marshal(started)
			return redactTok(string(b), token), 0, chosenAcct + ":" + runID, nil
		}
		errMsg := fmt.Sprintf("agentrun run %s ended with status %s", runID, st)
		if eStr, ok := started["error"].(string); ok && eStr != "" {
			errMsg += ": " + redactTok(eStr, token)
		}
		return "", 1, chosenAcct + ":" + runID, errors.New(errMsg)
	}
	return "", 1, chosenAcct + ":" + runID, errors.New("agentrun sandbox execution timed out awaiting completion")
}

func (s *Service) discoverLiveAgentRunAgent(ctx context.Context, base string, headers map[string]string, token string) (string, error) {
	raw, code, err := s.doHTTP(ctx, http.MethodGet, base+"/agents", headers, nil, s.allowPrivate, 15*time.Second)
	if err != nil {
		return "", fmt.Errorf("agentrun list agents: %s", redactTok(err.Error(), token))
	}
	if code >= 400 {
		return "", fmt.Errorf("agentrun list agents HTTP %d: %s", code, redactTok(string(raw), token))
	}
	var list []map[string]any
	if json.Unmarshal(raw, &list) != nil {
		var wrapped struct {
			Agents []map[string]any `json:"agents"`
			Items  []map[string]any `json:"items"`
		}
		if json.Unmarshal(raw, &wrapped) == nil {
			if len(wrapped.Agents) > 0 {
				list = wrapped.Agents
			} else {
				list = wrapped.Items
			}
		}
	}
	for _, item := range list {
		if id, ok := item["agent_id"].(string); ok && strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id), nil
		}
		if id, ok := item["id"].(string); ok && strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id), nil
		}
	}
	return "", fmt.Errorf("%w: no AgentRun agents found on account; create an agent or specify agentrun_fast_agent", ErrUnconfigured)
}

func (s *Service) saveCohort(c CohortRun, createdUnix, finishedUnix int64) error {
	lj, _ := json.Marshal(c.Lanes)
	gj, _ := json.Marshal(c.Gates)
	anti := 0
	if c.AntiCheeseOK {
		anti = 1
	}
	_, err := s.db.Exec(`INSERT INTO orchestrator_cohorts(id,target,backend,parallel_lanes,status,summary,lanes_json,gates_json,anti_cheese_ok,secrets_redacted,pans_masked,created_at,finished_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET status=excluded.status, summary=excluded.summary, lanes_json=excluded.lanes_json, gates_json=excluded.gates_json,
 anti_cheese_ok=excluded.anti_cheese_ok, secrets_redacted=excluded.secrets_redacted, pans_masked=excluded.pans_masked, finished_at=excluded.finished_at`,
		c.ID, c.Target, c.Backend, c.ParallelLanes, c.Status, c.Summary, string(lj), string(gj), anti, c.SecretsRedacted, c.PANsMasked, createdUnix, finishedUnix)
	return err
}

// ListCohorts returns the most recent parallel sandbox runs.
func (s *Service) ListCohorts(limit int) ([]CohortRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT id,target,backend,parallel_lanes,status,summary,lanes_json,gates_json,anti_cheese_ok,secrets_redacted,pans_masked,created_at,finished_at
FROM orchestrator_cohorts ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CohortRun, 0)
	for rows.Next() {
		c, err := scanCohort(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetCohort looks up one cohort run by ID.
func (s *Service) GetCohort(id string) (CohortRun, error) {
	row := s.db.QueryRow(`SELECT id,target,backend,parallel_lanes,status,summary,lanes_json,gates_json,anti_cheese_ok,secrets_redacted,pans_masked,created_at,finished_at
FROM orchestrator_cohorts WHERE id=?`, id)
	c, err := scanCohort(row)
	if errors.Is(err, sql.ErrNoRows) {
		return CohortRun{}, ErrNotFound
	}
	return c, err
}

type rowScanner interface{ Scan(...any) error }

func scanCohort(rs rowScanner) (CohortRun, error) {
	var c CohortRun
	var lj, gj string
	var anti int
	var cr, fn int64
	if err := rs.Scan(&c.ID, &c.Target, &c.Backend, &c.ParallelLanes, &c.Status, &c.Summary, &lj, &gj, &anti, &c.SecretsRedacted, &c.PANsMasked, &cr, &fn); err != nil {
		return c, err
	}
	c.AntiCheeseOK = anti != 0
	c.CreatedAt = time.Unix(cr, 0).UTC().Format(time.RFC3339)
	if fn > 0 {
		c.FinishedAt = time.Unix(fn, 0).UTC().Format(time.RFC3339)
	}
	_ = json.Unmarshal([]byte(lj), &c.Lanes)
	_ = json.Unmarshal([]byte(gj), &c.Gates)
	if c.Lanes == nil {
		c.Lanes = []LaneResult{}
	}
	if c.Gates == nil {
		c.Gates = []GateStatus{}
	}
	return c, nil
}

// UpdateGate updates a G0-G5 gate status on a cohort, enforcing fail-closed human sign-off on Gate G5.
func (s *Service) UpdateGate(cohortID, gateID, status, note, actorKind, actorName string) (CohortRun, error) {
	gateID = strings.ToUpper(strings.TrimSpace(gateID))
	switch gateID {
	case "G0", "G1", "G2", "G3", "G3A", "G3B", "G4", "G5":
	default:
		return CohortRun{}, bad("gate must be G0, G1, G2, G3A, G3B, G4, or G5")
	}
	status = strings.ToLower(strings.TrimSpace(status))
	switch status {
	case "pending", "verified", "failed", "blocked":
	default:
		return CohortRun{}, bad("status must be pending, verified, failed, or blocked")
	}
	if gateID == "G5" && status == "verified" && (actorKind != "user" || strings.TrimSpace(actorName) == "") {
		return CohortRun{}, ErrHumanGate
	}
	c, err := s.GetCohort(cohortID)
	if err != nil {
		return CohortRun{}, err
	}
	cleanNote, _, _ := arxloit.RedactAndMask(strings.TrimSpace(note))
	if gateID == "G5" && status == "verified" {
		ev := sha256.New()
		for _, ln := range c.Lanes {
			_, _ = ev.Write([]byte(ln.RawSHA256 + "\n"))
		}
		evTag := hex.EncodeToString(ev.Sum(nil))[:16]
		if cleanNote != "" {
			cleanNote += " "
		}
		cleanNote += "[evidence_sha256=" + evTag + "]"
	}
	ts := s.now().UTC().Format(time.RFC3339)
	found := false
	for i := range c.Gates {
		if c.Gates[i].Gate == gateID {
			c.Gates[i].Status = status
			c.Gates[i].Note = cleanNote
			c.Gates[i].Actor = actorName
			c.Gates[i].UpdatedAt = ts
			found = true
			break
		}
	}
	if !found {
		c.Gates = append(c.Gates, GateStatus{Gate: gateID, Title: gateID, Status: status, Note: cleanNote, Actor: actorName, UpdatedAt: ts})
	}
	gj, _ := json.Marshal(c.Gates)
	if _, err := s.db.Exec(`UPDATE orchestrator_cohorts SET gates_json=? WHERE id=?`, string(gj), cohortID); err != nil {
		return CohortRun{}, err
	}
	return c, nil
}
