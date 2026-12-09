// Package llm is Cammut's LLM gateway core: a registry of providers, models and roles, protocol translation,
// and a client that walks a role's chain with limits, budgets and usage accounting.
package llm

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"cammut/internal/netguard"
)

var (
	ErrNoRoute   = errors.New("no enabled model serves this request")
	ErrAmbiguous = errors.New("model id is ambiguous: name the provider")
	ErrNotFound  = errors.New("not found")
	ErrBadInput  = errors.New("invalid input")
)

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadInput, fmt.Sprintf(format, a...))
}

var (
	idRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	roleRe  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$`)
	secRe   = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)
)

// ValidProviderID and ValidRole expose the name rules to the API layers.
func ValidProviderID(s string) bool { return idRe.MatchString(s) }
func ValidRole(s string) bool       { return roleRe.MatchString(s) }
func ValidModelID(s string) bool    { return modelRe.MatchString(s) }

// Profile adapts requests to one provider or model: the knobs that differ between "OpenAI-compatible" servers.
type Profile struct {
	MaxTokensParam       string   `json:"max_tokens_param,omitempty"`       // "" or "max_tokens" | "max_completion_tokens"
	DropSampling         bool     `json:"drop_sampling,omitempty"`          // omit temperature and top_p
	ReasoningEffort      string   `json:"reasoning_effort,omitempty"`       // default effort: "" | "minimal" | "low" | "medium" | "high" | "xhigh"
	ReasoningEffortFloor string   `json:"reasoning_effort_floor,omitempty"` // "minimal" (and "none") is raised to this value
	StripReasoningEffort bool     `json:"strip_reasoning_effort,omitempty"`
	Temperature          *float64 `json:"temperature,omitempty"`         // optional model/provider default temperature (0..2)
	TopP                 *float64 `json:"top_p,omitempty"`               // optional model/provider default top_p (0..1]
	CompactToolOutput    bool     `json:"compact_tool_output,omitempty"` // compact verbose tool_result payloads (>4 KiB) with SHA-256 digest
}

func validEffort(e string) bool {
	switch e {
	case "", "none", "minimal", "low", "medium", "high", "xhigh":
		return true
	default:
		return false
	}
}

// Validate checks profile field bounds.
func (p Profile) Validate() error {
	switch p.MaxTokensParam {
	case "", "max_tokens", "max_completion_tokens":
	default:
		return bad("unknown max_tokens_param")
	}
	if !validEffort(p.ReasoningEffort) {
		return bad("unknown reasoning_effort %q", p.ReasoningEffort)
	}
	if !validEffort(p.ReasoningEffortFloor) {
		return bad("unknown reasoning_effort_floor %q", p.ReasoningEffortFloor)
	}
	if p.Temperature != nil && (math.IsNaN(*p.Temperature) || *p.Temperature < 0 || *p.Temperature > 2) {
		return bad("temperature must be between 0 and 2")
	}
	if p.TopP != nil && (math.IsNaN(*p.TopP) || *p.TopP <= 0 || *p.TopP > 1) {
		return bad("top_p must be in (0, 1]")
	}
	return nil
}

func ptrFloatEq(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// Equal compares two profiles by value (handling float pointers cleanly).
func (p Profile) Equal(o Profile) bool {
	return p.MaxTokensParam == o.MaxTokensParam &&
		p.DropSampling == o.DropSampling &&
		p.ReasoningEffort == o.ReasoningEffort &&
		p.ReasoningEffortFloor == o.ReasoningEffortFloor &&
		p.StripReasoningEffort == o.StripReasoningEffort &&
		p.CompactToolOutput == o.CompactToolOutput &&
		ptrFloatEq(p.Temperature, o.Temperature) &&
		ptrFloatEq(p.TopP, o.TopP)
}

// Merge returns p overridden by the non-zero fields of o.
func (p Profile) Merge(o Profile) Profile {
	if o.MaxTokensParam != "" {
		p.MaxTokensParam = o.MaxTokensParam
	}
	p.DropSampling = p.DropSampling || o.DropSampling
	if o.ReasoningEffort != "" {
		p.ReasoningEffort = o.ReasoningEffort
	}
	if o.ReasoningEffortFloor != "" {
		p.ReasoningEffortFloor = o.ReasoningEffortFloor
	}
	p.StripReasoningEffort = p.StripReasoningEffort || o.StripReasoningEffort
	if o.Temperature != nil {
		v := *o.Temperature
		p.Temperature = &v
	}
	if o.TopP != nil {
		v := *o.TopP
		p.TopP = &v
	}
	p.CompactToolOutput = p.CompactToolOutput || o.CompactToolOutput
	return p
}

type Provider struct {
	ID, Label, Kind, Preset, BaseURL, SecretName string
	Enabled, AllowPrivate                        bool
	RPM, MaxConcurrent                           int
	Profile                                      Profile
}

// Origin is the exact scheme+host+port of the base URL.
func (p Provider) Origin() (netguard.Origin, error) { return netguard.ParseURL(p.BaseURL) }

// Host is the lower-case host name of the base URL (no port): the name a secret policy lists.
func (p Provider) Host() string {
	o, err := p.Origin()
	if err != nil {
		return ""
	}
	return o.Host
}

func isPrivateName(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return netguard.Classify(a) == netguard.ClassPrivate
	}
	if host == "localhost" || !strings.Contains(host, ".") {
		return true
	}
	for _, suf := range []string{".localhost", ".local", ".internal", ".lan", ".home.arpa"} {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return false
}

// Validate checks everything that can be checked without the network.
func (p Provider) Validate() error {
	if !idRe.MatchString(p.ID) {
		return bad("provider id must match %s", idRe)
	}
	if p.Kind != "openai" && p.Kind != "anthropic" {
		return bad("kind must be openai or anthropic")
	}
	if len([]rune(p.Label)) > 80 {
		return bad("label is too long")
	}
	if p.SecretName != "" && !secRe.MatchString(p.SecretName) {
		return bad("secret name looks like MY_API_KEY")
	}
	if strings.ContainsAny(p.BaseURL, "?") {
		return bad("base URL must not carry a query string")
	}
	o, err := netguard.ParseURL(p.BaseURL)
	if err != nil {
		return bad("base URL is not a plain absolute http(s) URL")
	}
	if o.Scheme != "https" {
		// Cleartext is only for private destinations: a public name over http would send the key in the clear.
		if !p.AllowPrivate || !isPrivateName(o.Host) {
			return bad("base URL must be https (http is allowed only for a private address with the private flag set)")
		}
	} else if !p.AllowPrivate {
		if a, err := netip.ParseAddr(o.Host); err == nil && netguard.Classify(a) != netguard.ClassPublic {
			return bad("a private address needs the private flag")
		}
	}
	if p.RPM < 0 || p.RPM > 100000 || p.MaxConcurrent < 0 || p.MaxConcurrent > 256 {
		return bad("rpm 0-100000 and concurrency 0-256")
	}
	if err := p.Profile.Validate(); err != nil {
		return err
	}
	return nil
}

type Model struct {
	ProviderID, ModelID, Label string
	Context                    int
	PriceKnown                 bool  // false = unknown price (never read as zero)
	PriceInMicro               int64 // micro-USD per 1M tokens
	PriceOutMicro              int64
	Enabled, Available         bool
	Source                     string // manual | discovered | seed
	Profile                    Profile
}

type Ref struct{ Provider, Model string }

type Role struct {
	Role             string
	Chain            []Ref
	MaxConcurrent    int
	RPM              int
	DailyBudgetMicro int64 // 0 = no cap
	DefaultMaxTokens int
	MaxOutputTokens  int  // hard ceiling on output tokens for this role
	Replay           bool // an explicitly allowed replay of indeterminate requests (off by default)
}

type Target struct {
	Provider Provider
	Model    Model
}

type Resolved struct {
	Role  string
	Spec  Role
	Chain []Target
}

// Registry holds providers, models and roles in the database. Every write bumps Revision.
type Registry struct {
	db  *sql.DB
	now func() time.Time
}

func NewRegistry(db *sql.DB) *Registry { return &Registry{db: db, now: time.Now} }

// Revision identifies the routing configuration that served a request (usage rows carry it). It lives in the database,
// so a change made by the CLI is seen by the running server.
func (r *Registry) Revision() uint64 {
	var v string
	if err := r.db.QueryRow(`SELECT value FROM meta WHERE key='llm_rev'`).Scan(&v); err != nil {
		return 0
	}
	n, _ := strconv.ParseUint(v, 10, 64)
	return n
}

func (r *Registry) bump() {
	_, _ = r.db.Exec(`INSERT INTO meta(key,value) VALUES('llm_rev','1') ON CONFLICT(key) DO UPDATE SET value=CAST(value AS INTEGER)+1`)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (r *Registry) PutProvider(p Provider) error {
	if err := p.Validate(); err != nil {
		return err
	}
	prof, _ := json.Marshal(p.Profile)
	if old, err := r.Provider(p.ID); err == nil && (old.BaseURL != p.BaseURL || old.Kind != p.Kind || !old.Profile.Equal(p.Profile)) {
		// another endpoint, protocol or request shaping is not the service that was qualified
		_, _ = r.db.Exec(`DELETE FROM llm_qual WHERE provider_id=?`, p.ID)
	}
	_, err := r.db.Exec(`INSERT INTO llm_providers(id,label,kind,preset,base_url,secret_name,enabled,allow_private,rpm,max_concurrent,profile,created_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET label=excluded.label, kind=excluded.kind, preset=excluded.preset, base_url=excluded.base_url, secret_name=excluded.secret_name,
 enabled=excluded.enabled, allow_private=excluded.allow_private, rpm=excluded.rpm, max_concurrent=excluded.max_concurrent, profile=excluded.profile`,
		p.ID, p.Label, p.Kind, p.Preset, p.BaseURL, p.SecretName, b2i(p.Enabled), b2i(p.AllowPrivate), p.RPM, p.MaxConcurrent, string(prof), r.now().Unix())
	if err == nil {
		r.bump()
	}
	return err
}

const provCols = `id,label,kind,preset,base_url,secret_name,enabled,allow_private,rpm,max_concurrent,profile`

type scanner interface{ Scan(...any) error }

func scanProvider(s scanner) (Provider, error) {
	var p Provider
	var en, priv int
	var prof string
	if err := s.Scan(&p.ID, &p.Label, &p.Kind, &p.Preset, &p.BaseURL, &p.SecretName, &en, &priv, &p.RPM, &p.MaxConcurrent, &prof); err != nil {
		return p, err
	}
	p.Enabled, p.AllowPrivate = en != 0, priv != 0
	_ = json.Unmarshal([]byte(prof), &p.Profile)
	return p, nil
}

func (r *Registry) Provider(id string) (Provider, error) {
	p, err := scanProvider(r.db.QueryRow(`SELECT `+provCols+` FROM llm_providers WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, fmt.Errorf("%w: provider %q", ErrNotFound, id)
	}
	return p, err
}

func (r *Registry) Providers() ([]Provider, error) {
	rows, err := r.db.Query(`SELECT ` + provCols + ` FROM llm_providers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Provider
	for rows.Next() {
		p, err := scanProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteProvider is refused while a role chain names the provider.
func (r *Registry) DeleteProvider(id string) error {
	roles, err := r.Roles()
	if err != nil {
		return err
	}
	for _, ro := range roles {
		for _, ref := range ro.Chain {
			if ref.Provider == id {
				return bad("provider %q is in the chain of role %q: remove it from the chain first", id, ro.Role)
			}
		}
	}
	res, err := r.db.Exec(`DELETE FROM llm_providers WHERE id=?`, id)
	if err != nil {
		return err
	}
	_, _ = r.db.Exec(`DELETE FROM llm_qual WHERE provider_id=?`, id)
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: provider %q", ErrNotFound, id)
	}
	r.bump()
	return nil
}

func nullable(known bool, v int64) any {
	if !known {
		return nil
	}
	return v
}

func (r *Registry) PutModel(m Model) error {
	if !idRe.MatchString(m.ProviderID) || !modelRe.MatchString(m.ModelID) {
		return bad("provider id or model id has a bad shape")
	}
	if m.Context < 0 || m.Context > 10_000_000 {
		return bad("context tokens must be between 0 and 10,000,000")
	}
	if m.PriceKnown && (m.PriceInMicro < 0 || m.PriceOutMicro < 0) {
		return bad("prices cannot be negative")
	}
	if err := m.Profile.Validate(); err != nil {
		return err
	}
	if m.Source == "" {
		m.Source = "manual"
	}
	prof, _ := json.Marshal(m.Profile)
	if old, err := r.Model(m.ProviderID, m.ModelID); err == nil && !old.Profile.Equal(m.Profile) {
		_, _ = r.db.Exec(`DELETE FROM llm_qual WHERE provider_id=? AND model_id=?`, m.ProviderID, m.ModelID)
	}
	_, err := r.db.Exec(`INSERT INTO llm_models(provider_id,model_id,label,context,price_in_micro,price_out_micro,enabled,available,source,profile) VALUES(?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(provider_id,model_id) DO UPDATE SET label=excluded.label, context=excluded.context, price_in_micro=excluded.price_in_micro,
 price_out_micro=excluded.price_out_micro, enabled=excluded.enabled, available=excluded.available, source=excluded.source, profile=excluded.profile`,
		m.ProviderID, m.ModelID, m.Label, m.Context, nullable(m.PriceKnown, m.PriceInMicro), nullable(m.PriceKnown, m.PriceOutMicro), b2i(m.Enabled), b2i(m.Available), m.Source, string(prof))
	if err == nil {
		r.bump()
	}
	return err
}

// AddDiscovered inserts a discovered model as disabled and leaves an existing row alone. It reports whether it added one.
func (r *Registry) AddDiscovered(providerID, modelID string, ctxLen int) (bool, error) {
	if !modelRe.MatchString(modelID) {
		return false, nil
	}
	res, err := r.db.Exec(`INSERT OR IGNORE INTO llm_models(provider_id,model_id,context,enabled,available,source) VALUES(?,?,?,0,1,'discovered')`, providerID, modelID, ctxLen)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		r.bump()
	}
	return n > 0, nil
}

const modelCols = `provider_id,model_id,label,context,price_in_micro,price_out_micro,enabled,available,source,profile`

func scanModel(s scanner) (Model, error) {
	var m Model
	var pin, pout sql.NullInt64
	var en, av int
	var prof string
	if err := s.Scan(&m.ProviderID, &m.ModelID, &m.Label, &m.Context, &pin, &pout, &en, &av, &m.Source, &prof); err != nil {
		return m, err
	}
	m.PriceKnown = pin.Valid && pout.Valid
	m.PriceInMicro, m.PriceOutMicro = pin.Int64, pout.Int64
	m.Enabled, m.Available = en != 0, av != 0
	_ = json.Unmarshal([]byte(prof), &m.Profile)
	return m, nil
}

func (r *Registry) Model(provider, model string) (Model, error) {
	m, err := scanModel(r.db.QueryRow(`SELECT `+modelCols+` FROM llm_models WHERE provider_id=? AND model_id=?`, provider, model))
	if errors.Is(err, sql.ErrNoRows) {
		return m, fmt.Errorf("%w: model %s/%s", ErrNotFound, provider, model)
	}
	return m, err
}

// Models lists one provider's models, or all of them when provider is empty.
func (r *Registry) Models(provider string) ([]Model, error) {
	q, args := `SELECT `+modelCols+` FROM llm_models ORDER BY provider_id, model_id`, []any{}
	if provider != "" {
		q, args = `SELECT `+modelCols+` FROM llm_models WHERE provider_id=? ORDER BY model_id`, []any{provider}
	}
	rows, err := r.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Model
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (r *Registry) SetModelEnabled(provider, model string, enabled bool) error {
	res, err := r.db.Exec(`UPDATE llm_models SET enabled=? WHERE provider_id=? AND model_id=?`, b2i(enabled), provider, model)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: model %s/%s", ErrNotFound, provider, model)
	}
	r.bump()
	return nil
}

func (r *Registry) PutRole(ro Role) error {
	if !roleRe.MatchString(ro.Role) {
		return bad("role name must match %s", roleRe)
	}
	if ro.MaxConcurrent < 0 || ro.MaxConcurrent > 64 || ro.RPM < 0 || ro.RPM > 100000 || ro.DailyBudgetMicro < 0 || ro.DefaultMaxTokens < 0 || ro.MaxOutputTokens < 0 {
		return bad("limits out of range")
	}
	if ro.DefaultMaxTokens > 0 && ro.MaxOutputTokens > 0 && ro.DefaultMaxTokens > ro.MaxOutputTokens {
		return bad("default_max_tokens exceeds max_output_tokens")
	}
	seen := map[Ref]bool{}
	for _, ref := range ro.Chain {
		if seen[ref] {
			return bad("%s/%s appears twice in the chain (a cyclic fallback)", ref.Provider, ref.Model)
		}
		seen[ref] = true
		if _, err := r.Model(ref.Provider, ref.Model); err != nil {
			return bad("chain entry %s/%s is not a known model", ref.Provider, ref.Model)
		}
	}
	chain, _ := json.Marshal(ro.Chain)
	_, err := r.db.Exec(`INSERT INTO llm_roles(role,chain,max_concurrent,rpm,daily_budget_micro,default_max_tokens,max_output_tokens,replay,updated_at) VALUES(?,?,?,?,?,?,?,?,?)
ON CONFLICT(role) DO UPDATE SET chain=excluded.chain, max_concurrent=excluded.max_concurrent, rpm=excluded.rpm, daily_budget_micro=excluded.daily_budget_micro,
 default_max_tokens=excluded.default_max_tokens, max_output_tokens=excluded.max_output_tokens, replay=excluded.replay, updated_at=excluded.updated_at`,
		ro.Role, string(chain), ro.MaxConcurrent, ro.RPM, ro.DailyBudgetMicro, ro.DefaultMaxTokens, ro.MaxOutputTokens, b2i(ro.Replay), r.now().Unix())
	if err == nil {
		r.bump()
	}
	return err
}

func (r *Registry) DeleteRole(role string) error {
	res, err := r.db.Exec(`DELETE FROM llm_roles WHERE role=?`, role)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: role %q", ErrNotFound, role)
	}
	r.bump()
	return nil
}

const roleCols = `role,chain,max_concurrent,rpm,daily_budget_micro,default_max_tokens,max_output_tokens,replay`

func scanRole(s scanner) (Role, error) {
	var ro Role
	var chain string
	var rep int
	if err := s.Scan(&ro.Role, &chain, &ro.MaxConcurrent, &ro.RPM, &ro.DailyBudgetMicro, &ro.DefaultMaxTokens, &ro.MaxOutputTokens, &rep); err != nil {
		return ro, err
	}
	ro.Replay = rep != 0
	if err := json.Unmarshal([]byte(chain), &ro.Chain); err != nil {
		return ro, err
	}
	return ro, nil
}

func (r *Registry) Role(name string) (Role, error) {
	ro, err := scanRole(r.db.QueryRow(`SELECT `+roleCols+` FROM llm_roles WHERE role=?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return ro, fmt.Errorf("%w: role %q", ErrNotFound, name)
	}
	return ro, err
}

func (r *Registry) Roles() ([]Role, error) {
	rows, err := r.db.Query(`SELECT ` + roleCols + ` FROM llm_roles ORDER BY role`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Role
	for rows.Next() {
		ro, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ro)
	}
	return out, rows.Err()
}

func (r *Registry) target(ref Ref) (Target, bool) {
	p, err := r.Provider(ref.Provider)
	if err != nil || !p.Enabled {
		return Target{}, false
	}
	m, err := r.Model(ref.Provider, ref.Model)
	if err != nil || !m.Enabled || !m.Available {
		return Target{}, false
	}
	return Target{Provider: p, Model: m}, true
}

// Resolve turns role:<r>, <provider>/<model> or a unique <model> into an ordered list of usable targets.
func (r *Registry) Resolve(spec string) (Resolved, error) {
	if spec == "" || strings.ContainsAny(spec, " \t\r\n") || len(spec) > 200 {
		return Resolved{}, bad("model must be role:<name>, <provider>/<model> or a model id")
	}
	if spec == "auto" || spec == "role:auto" {
		res, _, err := r.ResolveAuto(spec, nil, "")
		return res, err
	}
	if rest, ok := strings.CutPrefix(spec, "role:"); ok {
		if rest == "" {
			return Resolved{}, bad("empty role name")
		}
		ro, err := r.Role(rest)
		if err != nil {
			return Resolved{}, err
		}
		res := Resolved{Role: rest, Spec: ro}
		for _, ref := range ro.Chain {
			if t, ok := r.target(ref); ok {
				res.Chain = append(res.Chain, t)
			}
		}
		if len(res.Chain) == 0 {
			return res, fmt.Errorf("%w: role %q has no usable entry", ErrNoRoute, rest)
		}
		return res, nil
	}
	if prov, model, ok := strings.Cut(spec, "/"); ok && idRe.MatchString(prov) {
		if _, err := r.Provider(prov); err == nil {
			if model == "" {
				return Resolved{}, bad("empty model id")
			}
			if t, ok := r.target(Ref{prov, model}); ok {
				return Resolved{Chain: []Target{t}, Spec: r.directLimits()}, nil
			}
			return Resolved{}, fmt.Errorf("%w: %s", ErrNoRoute, spec)
		}
	}
	if strings.HasPrefix(spec, "/") || strings.HasSuffix(spec, "/") || !modelRe.MatchString(spec) {
		return Resolved{}, bad("model must be role:<name>, <provider>/<model> or a model id")
	}
	ms, err := r.Models("")
	if err != nil {
		return Resolved{}, err
	}
	var found []Target
	for _, m := range ms {
		if m.ModelID == spec {
			if t, ok := r.target(Ref{m.ProviderID, m.ModelID}); ok {
				found = append(found, t)
			}
		}
	}
	switch len(found) {
	case 0:
		return Resolved{}, fmt.Errorf("%w: %s", ErrNoRoute, spec)
	case 1:
		return Resolved{Chain: found, Spec: r.directLimits()}, nil
	}
	return Resolved{}, ErrAmbiguous
}

// directLimits is the role named "direct": the cap every call that names a model instead of a role runs under.
// Without it such calls (a token with only llm/provider/<id>) would be unmetered.
func (r *Registry) directLimits() Role {
	ro, err := r.Role("direct")
	if err != nil {
		return Role{}
	}
	return ro
}

// Qual is one qualification result for a provider/model/capability.
type Qual struct {
	ProviderID, ModelID, Capability string
	Pass                            bool
	Detail                          string
	At                              time.Time
}

func (r *Registry) SetQual(q Qual) error {
	_, err := r.db.Exec(`INSERT INTO llm_qual(provider_id,model_id,capability,pass,detail,at) VALUES(?,?,?,?,?,?)
ON CONFLICT(provider_id,model_id,capability) DO UPDATE SET pass=excluded.pass, detail=excluded.detail, at=excluded.at`,
		q.ProviderID, q.ModelID, q.Capability, b2i(q.Pass), q.Detail, r.now().Unix())
	return err
}

func (r *Registry) Quals(provider, model string) ([]Qual, error) {
	rows, err := r.db.Query(`SELECT provider_id,model_id,capability,pass,detail,at FROM llm_qual WHERE provider_id=? AND model_id=? ORDER BY capability`, provider, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Qual
	for rows.Next() {
		var q Qual
		var p int
		var at int64
		if err := rows.Scan(&q.ProviderID, &q.ModelID, &q.Capability, &p, &q.Detail, &at); err != nil {
			return nil, err
		}
		q.Pass, q.At = p != 0, time.Unix(at, 0)
		out = append(out, q)
	}
	return out, rows.Err()
}
