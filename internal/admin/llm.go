package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"cammut/internal/llm"
	"cammut/internal/llmapi"
	"cammut/internal/store"
	"cammut/internal/vault"
)

// LLMConfig wires the LLM gateway into the console. Nil leaves /api/v1/llm unmounted.
type LLMConfig struct {
	Reg    *llm.Registry
	Client *llm.Client
}

type qualJob struct {
	State    string // running | done
	Started  time.Time
	Finished time.Time
	Results  []llm.QualResult
}

type llmState struct {
	mu   sync.Mutex
	jobs map[string]*qualJob
}

func (h *handler) registerLLM(mux *http.ServeMux) {
	h.llm = &llmState{jobs: map[string]*qualJob{}}
	mux.HandleFunc("GET /api/v1/llm/presets", h.authed(h.llmPresets))
	mux.HandleFunc("GET /api/v1/llm/providers", h.authed(h.llmProviders))
	mux.HandleFunc("POST /api/v1/llm/providers", h.guard(h.authed(h.llmProviderAdd)))
	mux.HandleFunc("PATCH /api/v1/llm/providers/{id}", h.guard(h.authed(h.llmProviderPatch)))
	mux.HandleFunc("DELETE /api/v1/llm/providers/{id}", h.guard(h.authed(h.llmProviderDelete)))
	mux.HandleFunc("POST /api/v1/llm/providers/{id}/discover", h.guard(h.authed(h.llmDiscover)))
	mux.HandleFunc("GET /api/v1/llm/models", h.authed(h.llmModels))
	mux.HandleFunc("POST /api/v1/llm/models", h.guard(h.authed(h.llmModelAdd)))
	mux.HandleFunc("PATCH /api/v1/llm/models/{provider}/{model...}", h.guard(h.authed(h.llmModelPatch)))
	mux.HandleFunc("GET /api/v1/llm/roles", h.authed(h.llmRoles))
	mux.HandleFunc("PUT /api/v1/llm/roles/{role}", h.guard(h.authed(h.llmRolePut)))
	mux.HandleFunc("POST /api/v1/llm/roles/{role}/promote", h.guard(h.authed(h.llmRolePromote)))
	mux.HandleFunc("DELETE /api/v1/llm/roles/{role}", h.guard(h.authed(h.llmRoleDelete)))
	mux.HandleFunc("POST /api/v1/llm/route-preview", h.guard(h.authed(h.llmRoutePreview)))
	mux.HandleFunc("POST /api/v1/llm/test", h.guard(h.authed(h.llmTest)))
	mux.HandleFunc("POST /api/v1/llm/qualify", h.guard(h.authed(h.llmQualifyStart)))
	mux.HandleFunc("GET /api/v1/llm/qualify", h.authed(h.llmQualifyStatus))
	mux.HandleFunc("GET /api/v1/llm/usage", h.authed(h.llmUsage))
}

func microOf(usd float64) (int64, bool) {
	if math.IsNaN(usd) || usd < 0 || usd > 100000 {
		return 0, false
	}
	return int64(math.Round(usd * 1e6)), true
}

func usdOf(micro int64) float64 { return float64(micro) / 1e6 }

func (h *handler) llmAudit(r *http.Request, u store.User, action, target string, err error) {
	h.c.Svc.AuditAction(actor(r, u), action, target, err)
}

func llmFail(h *handler, w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, llm.ErrBadInput):
		jsonErr(w, 400, err.Error())
	case errors.Is(err, llm.ErrNotFound):
		jsonErr(w, 404, err.Error())
	default:
		h.fail(w, err)
	}
}

func (h *handler) llmPresets(w http.ResponseWriter, r *http.Request, u store.User) {
	type row struct {
		ID           string `json:"id"`
		Label        string `json:"label"`
		Kind         string `json:"kind"`
		BaseURL      string `json:"base_url"`
		SecretName   string `json:"secret_name"`
		KeyPrefix    string `json:"key_prefix"`
		RPM          int    `json:"rpm"`
		MaxConc      int    `json:"max_concurrent"`
		Notes        string `json:"notes"`
		ReasoningMin string `json:"reasoning_effort_floor"`
	}
	var out []row
	for _, p := range llm.Presets() {
		out = append(out, row{p.ID, p.Label, p.Kind, p.BaseURL, p.SecretName, p.KeyPrefix, p.RPM, p.MaxConcurrent, p.Notes, p.Profile.ReasoningEffortFloor})
	}
	writeJSON(w, 200, out)
}

type providerView struct {
	ID            string      `json:"id"`
	Label         string      `json:"label"`
	Kind          string      `json:"kind"`
	Preset        string      `json:"preset"`
	BaseURL       string      `json:"base_url"`
	Host          string      `json:"host"`
	SecretName    string      `json:"secret_name"`
	SecretSet     bool        `json:"secret_set"`
	KeyPolicyOK   bool        `json:"key_policy_ok"` // the stored key is for llm-provider-key and lists this provider's host
	Enabled       bool        `json:"enabled"`
	AllowPrivate  bool        `json:"allow_private"`
	RPM           int         `json:"rpm"`
	MaxConcurrent int         `json:"max_concurrent"`
	Profile       llm.Profile `json:"profile"`
	Models        int         `json:"models"`
	ModelsEnabled int         `json:"models_enabled"`
}

func (h *handler) providerViews() ([]providerView, error) {
	ps, err := h.c.LLM.Reg.Providers()
	if err != nil {
		return nil, err
	}
	meta, err := h.c.Svc.Secrets()
	if err != nil {
		return nil, err
	}
	by := map[string]store.SecretMeta{}
	for _, m := range meta {
		by[m.Name] = m
	}
	out := make([]providerView, 0, len(ps))
	for _, p := range ps {
		v := providerView{ID: p.ID, Label: p.Label, Kind: p.Kind, Preset: p.Preset, BaseURL: p.BaseURL, Host: p.Host(), SecretName: p.SecretName,
			Enabled: p.Enabled, AllowPrivate: p.AllowPrivate, RPM: p.RPM, MaxConcurrent: p.MaxConcurrent, Profile: p.Profile}
		if m, ok := by[p.SecretName]; ok {
			v.SecretSet = true
			v.KeyPolicyOK = m.Purpose == vault.PurposeLLMKey && contains(m.Hosts, p.Host())
		}
		if p.SecretName == "" { // a keyless endpoint has nothing to misconfigure
			v.KeyPolicyOK = true
		}
		ms, _ := h.c.LLM.Reg.Models(p.ID)
		v.Models = len(ms)
		for _, m := range ms {
			if m.Enabled {
				v.ModelsEnabled++
			}
		}
		out = append(out, v)
	}
	return out, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (h *handler) llmProviders(w http.ResponseWriter, r *http.Request, u store.User) {
	v, err := h.providerViews()
	if err != nil {
		llmFail(h, w, err)
		return
	}
	writeJSON(w, 200, v)
}

func defaultSecretName(id string) string {
	return strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_API_KEY"
}

func (h *handler) llmProviderAdd(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		ID           string       `json:"id"`
		Label        string       `json:"label"`
		Kind         string       `json:"kind"`
		Preset       string       `json:"preset"`
		BaseURL      string       `json:"base_url"`
		SecretName   *string      `json:"secret_name"`
		AllowPrivate bool         `json:"allow_private"`
		RPM          *int         `json:"rpm"`
		MaxConc      *int         `json:"max_concurrent"`
		Enabled      *bool        `json:"enabled"`
		Profile      *llm.Profile `json:"profile"`
		Key          string       `json:"key"`
		ConfirmHost  string       `json:"confirm_host"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	p := llm.Provider{ID: in.ID, Label: in.Label, Kind: in.Kind, Preset: in.Preset, BaseURL: in.BaseURL, AllowPrivate: in.AllowPrivate, Enabled: true, RPM: 30, MaxConcurrent: 2}
	if pr, ok := llm.PresetByID(in.Preset); ok {
		p.RPM, p.MaxConcurrent, p.Profile = pr.RPM, pr.MaxConcurrent, pr.Profile
		if p.Kind == "" {
			p.Kind = pr.Kind
		}
	}
	if in.RPM != nil {
		p.RPM = *in.RPM
	}
	if in.MaxConc != nil {
		p.MaxConcurrent = *in.MaxConc
	}
	if in.Enabled != nil {
		p.Enabled = *in.Enabled
	}
	if in.Profile != nil {
		p.Profile = *in.Profile
	}
	if p.Label == "" {
		p.Label = p.ID
	}
	if in.SecretName != nil {
		p.SecretName = *in.SecretName
	} else if pr, ok := llm.PresetByID(in.Preset); ok && pr.SecretName != "" && pr.ID == p.ID {
		p.SecretName = pr.SecretName // the preset's conventional name, only for the provider that carries the preset's own id
	} else {
		p.SecretName = defaultSecretName(p.ID)
	}
	if err := p.Validate(); err != nil {
		llmFail(h, w, err)
		return
	}
	if _, err := h.c.LLM.Reg.Provider(p.ID); err == nil {
		jsonErr(w, 409, "a provider with this id exists")
		return
	}
	// The key is sent to exactly this host: the person confirms it, spelled out.
	if in.ConfirmHost != p.Host() {
		jsonErr(w, 400, "type the host the key will be sent to ("+p.Host()+") to confirm it")
		return
	}
	if in.Key != "" {
		if p.SecretName == "" {
			jsonErr(w, 400, "a key needs a secret name")
			return
		}
		pol := vault.Policy{Purpose: vault.PurposeLLMKey, Hosts: []string{p.Host()}}
		if err := h.c.Svc.SecretPut(actor(r, u), p.SecretName, in.Key, &pol); err != nil {
			h.fail(w, err)
			return
		}
	}
	err := h.c.LLM.Reg.PutProvider(p)
	h.llmAudit(r, u, "llm.provider.add", p.ID, err)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	vs, _ := h.providerViews()
	for _, v := range vs {
		if v.ID == p.ID {
			writeJSON(w, 201, v)
			return
		}
	}
	w.WriteHeader(201)
}

func (h *handler) llmProviderPatch(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Label        *string      `json:"label"`
		Enabled      *bool        `json:"enabled"`
		BaseURL      *string      `json:"base_url"`
		SecretName   *string      `json:"secret_name"`
		AllowPrivate *bool        `json:"allow_private"`
		RPM          *int         `json:"rpm"`
		MaxConc      *int         `json:"max_concurrent"`
		Profile      *llm.Profile `json:"profile"`
		ConfirmHost  string       `json:"confirm_host"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	p, err := h.c.LLM.Reg.Provider(r.PathValue("id"))
	if err != nil {
		llmFail(h, w, err)
		return
	}
	oldOrigin, _ := p.Origin()
	if in.Label != nil {
		p.Label = *in.Label
	}
	if in.Enabled != nil {
		p.Enabled = *in.Enabled
	}
	if in.BaseURL != nil {
		p.BaseURL = *in.BaseURL
	}
	if in.SecretName != nil {
		p.SecretName = *in.SecretName
	}
	if in.AllowPrivate != nil {
		p.AllowPrivate = *in.AllowPrivate
	}
	if in.RPM != nil {
		p.RPM = *in.RPM
	}
	if in.MaxConc != nil {
		p.MaxConcurrent = *in.MaxConc
	}
	if in.Profile != nil {
		p.Profile = *in.Profile
	}
	if err := p.Validate(); err != nil {
		llmFail(h, w, err)
		return
	}
	if newOrigin, _ := p.Origin(); newOrigin != oldOrigin && in.ConfirmHost != p.Host() {
		jsonErr(w, 400, "the destination (scheme, host or port) changes: type the host ("+p.Host()+") to confirm. If the host changes, the stored key still lists the old one, so the provider stays unusable until you change the key's hosts")
		return
	}
	err = h.c.LLM.Reg.PutProvider(p)
	h.llmAudit(r, u, "llm.provider.update", p.ID, err)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	w.WriteHeader(204)
}

func (h *handler) llmProviderDelete(w http.ResponseWriter, r *http.Request, u store.User) {
	err := h.c.LLM.Reg.DeleteProvider(r.PathValue("id"))
	h.llmAudit(r, u, "llm.provider.remove", r.PathValue("id"), err)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	w.WriteHeader(204)
}

func (h *handler) llmDiscover(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	res := h.c.LLM.Client.Discover(ctx, r.PathValue("id"))
	var aerr error
	if res.Error != "" {
		aerr = errors.New(res.Error)
	}
	h.llmAudit(r, u, "llm.provider.discover", r.PathValue("id"), aerr)
	writeJSON(w, 200, res)
}

type qualView struct {
	Capability string `json:"capability"`
	Pass       bool   `json:"pass"`
	Detail     string `json:"detail"`
	At         string `json:"at"`
}

type modelView struct {
	Provider  string          `json:"provider"`
	Model     string          `json:"model"`
	Label     string          `json:"label"`
	Context   int             `json:"context"`
	PriceIn   *float64        `json:"price_in_usd_per_m"`
	PriceOut  *float64        `json:"price_out_usd_per_m"`
	Enabled   bool            `json:"enabled"`
	Available bool            `json:"available"`
	Source    string          `json:"source"`
	Profile   llm.Profile     `json:"profile"`
	Quals     []qualView      `json:"quals"`
	Ready     map[string]bool `json:"ready"` // per Hindsight role: has this model passed what the role needs?
}

func (h *handler) modelViews() ([]modelView, error) {
	ms, err := h.c.LLM.Reg.Models("")
	if err != nil {
		return nil, err
	}
	out := make([]modelView, 0, len(ms))
	for _, m := range ms {
		v := modelView{Provider: m.ProviderID, Model: m.ModelID, Label: m.Label, Context: m.Context, Enabled: m.Enabled, Available: m.Available, Source: m.Source, Profile: m.Profile,
			Quals: []qualView{}, Ready: map[string]bool{}}
		if m.PriceKnown {
			in, o := usdOf(m.PriceInMicro), usdOf(m.PriceOutMicro)
			v.PriceIn, v.PriceOut = &in, &o
		}
		qs, _ := h.c.LLM.Reg.Quals(m.ProviderID, m.ModelID)
		for _, q := range qs {
			v.Quals = append(v.Quals, qualView{q.Capability, q.Pass, q.Detail, q.At.UTC().Format(time.RFC3339)})
		}
		for role := range llm.RoleNeeds {
			v.Ready[role] = len(llm.Missing(role, qs)) == 0
		}
		out = append(out, v)
	}
	return out, nil
}

func (h *handler) llmModels(w http.ResponseWriter, r *http.Request, u store.User) {
	v, err := h.modelViews()
	if err != nil {
		llmFail(h, w, err)
		return
	}
	writeJSON(w, 200, v)
}

type priceIn struct {
	In  *float64 `json:"in"`
	Out *float64 `json:"out"`
}

func applyPrice(m *llm.Model, p *priceIn) error {
	if p == nil {
		return nil
	}
	if p.In == nil || p.Out == nil {
		m.PriceKnown, m.PriceInMicro, m.PriceOutMicro = false, 0, 0 // both null = unknown, never zero
		if p.In != nil || p.Out != nil {
			return fmt.Errorf("%w: give both prices or neither (0 means free, empty means unknown)", llm.ErrBadInput)
		}
		return nil
	}
	in, ok1 := microOf(*p.In)
	out, ok2 := microOf(*p.Out)
	if !ok1 || !ok2 {
		return fmt.Errorf("%w: prices are dollars per million tokens, 0 to 100000", llm.ErrBadInput)
	}
	m.PriceKnown, m.PriceInMicro, m.PriceOutMicro = true, in, out
	return nil
}

func (h *handler) llmModelAdd(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Provider string       `json:"provider"`
		Model    string       `json:"model"`
		Label    string       `json:"label"`
		Context  int          `json:"context"`
		Enabled  bool         `json:"enabled"`
		Price    *priceIn     `json:"price"`
		Profile  *llm.Profile `json:"profile"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if _, err := h.c.LLM.Reg.Provider(in.Provider); err != nil {
		llmFail(h, w, err)
		return
	}
	m := llm.Model{ProviderID: in.Provider, ModelID: in.Model, Label: in.Label, Context: in.Context, Enabled: in.Enabled, Available: true, Source: "manual"}
	if in.Profile != nil {
		m.Profile = *in.Profile
	}
	if err := applyPrice(&m, in.Price); err != nil {
		llmFail(h, w, err)
		return
	}
	if _, err := h.c.LLM.Reg.Model(in.Provider, in.Model); err == nil {
		jsonErr(w, 409, "this model exists: edit it instead")
		return
	}
	err := h.c.LLM.Reg.PutModel(m)
	h.llmAudit(r, u, "llm.model.add", in.Provider+"/"+in.Model, err)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	w.WriteHeader(201)
}

func (h *handler) llmModelPatch(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Enabled *bool        `json:"enabled"`
		Label   *string      `json:"label"`
		Context *int         `json:"context"`
		Price   *priceIn     `json:"price"`
		Profile *llm.Profile `json:"profile"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	prov, model := r.PathValue("provider"), r.PathValue("model")
	m, err := h.c.LLM.Reg.Model(prov, model)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	if in.Enabled != nil {
		m.Enabled = *in.Enabled
	}
	if in.Label != nil {
		m.Label = *in.Label
	}
	if in.Context != nil {
		m.Context = *in.Context
	}
	if in.Profile != nil {
		m.Profile = *in.Profile
	}
	if err := applyPrice(&m, in.Price); err != nil {
		llmFail(h, w, err)
		return
	}
	err = h.c.LLM.Reg.PutModel(m)
	h.llmAudit(r, u, "llm.model.update", prov+"/"+model, err)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	w.WriteHeader(204)
}

type roleView struct {
	Role        string   `json:"role"`
	Chain       []string `json:"chain"`
	MaxConc     int      `json:"max_concurrent"`
	RPM         int      `json:"rpm"`
	BudgetUSD   float64  `json:"daily_budget_usd"`
	DefaultMax  int      `json:"default_max_tokens"`
	MaxOut      int      `json:"max_output_tokens"`
	Replay      bool     `json:"replay"`
	SpentUSD    float64  `json:"spent_today_usd"`
	ReservedUSD float64  `json:"reserved_usd"`
	Needs       []string `json:"needs"`       // capabilities a model must pass to serve this role
	Unqualified []string `json:"unqualified"` // chain entries that have not passed them
}

func refString(r llm.Ref) string { return r.Provider + "/" + r.Model }

func parseRef(s string) (llm.Ref, bool) {
	prov, model, ok := strings.Cut(s, "/")
	if !ok || prov == "" || model == "" {
		return llm.Ref{}, false
	}
	return llm.Ref{Provider: prov, Model: model}, true
}

func (h *handler) roleViews() ([]roleView, error) {
	rs, err := h.c.LLM.Reg.Roles()
	if err != nil {
		return nil, err
	}
	out := make([]roleView, 0, len(rs))
	for _, ro := range rs {
		v := roleView{Role: ro.Role, Chain: []string{}, MaxConc: ro.MaxConcurrent, RPM: ro.RPM, BudgetUSD: usdOf(ro.DailyBudgetMicro), DefaultMax: ro.DefaultMaxTokens,
			MaxOut: ro.MaxOutputTokens, Replay: ro.Replay, Needs: llm.RoleNeeds[ro.Role], Unqualified: []string{}}
		for _, ref := range ro.Chain {
			v.Chain = append(v.Chain, refString(ref))
			if len(llm.RoleNeeds[ro.Role]) > 0 {
				qs, _ := h.c.LLM.Reg.Quals(ref.Provider, ref.Model)
				if len(llm.Missing(ro.Role, qs)) > 0 {
					v.Unqualified = append(v.Unqualified, refString(ref))
				}
			}
		}
		c, rv, _ := h.c.LLM.Client.Ledger().Spent(ro.Role)
		v.SpentUSD, v.ReservedUSD = usdOf(c), usdOf(rv)
		out = append(out, v)
	}
	return out, nil
}

func (h *handler) llmRoles(w http.ResponseWriter, r *http.Request, u store.User) {
	v, err := h.roleViews()
	if err != nil {
		llmFail(h, w, err)
		return
	}
	writeJSON(w, 200, v)
}

func (h *handler) llmRolePut(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Chain      []string `json:"chain"`
		MaxConc    int      `json:"max_concurrent"`
		RPM        int      `json:"rpm"`
		BudgetUSD  float64  `json:"daily_budget_usd"`
		DefaultMax int      `json:"default_max_tokens"`
		MaxOut     int      `json:"max_output_tokens"`
		Replay     bool     `json:"replay"`
		Force      bool     `json:"force"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	name := r.PathValue("role")
	budget, ok := microOf(in.BudgetUSD)
	if !ok {
		jsonErr(w, 400, "the budget is dollars per day, 0 to 100000 (0 = no cap)")
		return
	}
	ro := llm.Role{Role: name, MaxConcurrent: in.MaxConc, RPM: in.RPM, DailyBudgetMicro: budget, DefaultMaxTokens: in.DefaultMax, MaxOutputTokens: in.MaxOut, Replay: in.Replay}
	for _, s := range in.Chain {
		ref, ok := parseRef(s)
		if !ok {
			jsonErr(w, 400, "chain entries look like provider/model")
			return
		}
		ro.Chain = append(ro.Chain, ref)
	}
	// Hindsight must only be pointed at a model that passed what the role needs; force is an explicit, audited override.
	if !in.Force {
		if err := h.c.LLM.Reg.QualificationGate(name, ro.Chain); err != nil {
			llmFail(h, w, err)
			return
		}
	}
	err := h.c.LLM.Reg.PutRole(ro)
	target := name + " -> " + strings.Join(in.Chain, ",")
	if in.Force {
		target += " (force)"
	}
	h.llmAudit(r, u, "llm.role.set", target, err)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	w.WriteHeader(204)
}

func (h *handler) llmRoleDelete(w http.ResponseWriter, r *http.Request, u store.User) {
	err := h.c.LLM.Reg.DeleteRole(r.PathValue("role"))
	h.llmAudit(r, u, "llm.role.remove", r.PathValue("role"), err)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	w.WriteHeader(204)
}

func (h *handler) llmRolePromote(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Force    bool   `json:"force"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	roleName := r.PathValue("role")
	if roleName == "direct" {
		jsonErr(w, 400, "direct role caps direct model calls and does not take a chain")
		return
	}
	if _, err := h.c.LLM.Reg.Model(in.Provider, in.Model); err != nil {
		llmFail(h, w, err)
		return
	}
	ro, err := h.c.LLM.Reg.Role(roleName)
	if err != nil {
		if !errors.Is(err, llm.ErrNotFound) {
			llmFail(h, w, err)
			return
		}
		ro = llm.Role{
			Role:             roleName,
			MaxConcurrent:    2,
			RPM:              30,
			DailyBudgetMicro: 2_000_000,
			DefaultMaxTokens: 4096,
			MaxOutputTokens:  16384,
		}
	}
	head := llm.Ref{Provider: in.Provider, Model: in.Model}
	next := []llm.Ref{head}
	for _, ref := range ro.Chain {
		if ref != head {
			next = append(next, ref)
		}
	}
	ro.Chain = next
	if !in.Force {
		if err := h.c.LLM.Reg.QualificationGate(roleName, ro.Chain); err != nil {
			llmFail(h, w, err)
			return
		}
	}
	err = h.c.LLM.Reg.PutRole(ro)
	target := roleName + " primary -> " + in.Provider + "/" + in.Model
	if in.Force {
		target += " (force)"
	}
	h.llmAudit(r, u, "llm.role.promote", target, err)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	w.WriteHeader(204)
}

func (h *handler) llmRoutePreview(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Prompt    string `json:"prompt"`
		StageHint string `json:"stage_hint"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	body, _ := json.Marshal(map[string]any{
		"model": "auto",
		"messages": []map[string]string{
			{"role": "user", "content": in.Prompt},
		},
	})
	res, dec, err := h.c.LLM.Reg.ResolveAuto("auto", body, in.StageHint)
	chain := make([]string, 0, len(res.Chain))
	for _, t := range res.Chain {
		chain = append(chain, t.Provider.ID+"/"+t.Model.ModelID)
	}
	out := map[string]any{
		"stage":          dec.Stage,
		"resolved_role":  dec.ResolvedRole,
		"reason":         dec.Reason,
		"est_tokens":     dec.EstTokens,
		"fallback_roles": dec.FallbackRoles,
		"chain":          chain,
		"usable":         err == nil && len(chain) > 0,
	}
	if err != nil {
		out["error"] = err.Error()
	}
	writeJSON(w, 200, out)
}

func (h *handler) targetOf(provider, model string) (llm.Target, error) {
	p, err := h.c.LLM.Reg.Provider(provider)
	if err != nil {
		return llm.Target{}, err
	}
	m, err := h.c.LLM.Reg.Model(provider, model)
	if err != nil {
		return llm.Target{}, err
	}
	return llm.Target{Provider: p, Model: m}, nil
}

func (h *handler) llmTest(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	t, err := h.targetOf(in.Provider, in.Model)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	res := h.c.LLM.Client.TestTarget(ctx, t)
	var aerr error
	if !res.OK {
		aerr = errors.New(res.Error)
	}
	h.llmAudit(r, u, "llm.test", in.Provider+"/"+in.Model, aerr)
	writeJSON(w, 200, res)
}

func jobKey(provider, model string) string { return provider + "/" + model }

func (h *handler) llmQualifyStart(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Provider  string `json:"provider"`
		Model     string `json:"model"`
		LongChars int    `json:"long_chars"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	t, err := h.targetOf(in.Provider, in.Model)
	if err != nil {
		llmFail(h, w, err)
		return
	}
	if in.LongChars < 0 || in.LongChars > 400000 {
		jsonErr(w, 400, "long_chars must be 0-400000")
		return
	}
	key := jobKey(in.Provider, in.Model)
	h.llm.mu.Lock()
	if j := h.llm.jobs[key]; j != nil && j.State == "running" {
		h.llm.mu.Unlock()
		jsonErr(w, 409, "a qualification run for this model is already in progress")
		return
	}
	job := &qualJob{State: "running", Started: time.Now()}
	h.llm.jobs[key] = job
	h.llm.mu.Unlock()
	h.llmAudit(r, u, "llm.qualify", key, nil)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		h.c.LLM.Client.Qualify(ctx, t, llm.QualifyOptions{LongChars: in.LongChars}, func(res llm.QualResult) {
			h.llm.mu.Lock()
			job.Results = append(job.Results, res)
			h.llm.mu.Unlock()
		})
		h.llm.mu.Lock()
		job.State, job.Finished = "done", time.Now()
		h.llm.mu.Unlock()
	}()
	writeJSON(w, 202, map[string]string{"state": "running"})
}

func (h *handler) llmQualifyStatus(w http.ResponseWriter, r *http.Request, u store.User) {
	key := jobKey(r.URL.Query().Get("provider"), r.URL.Query().Get("model"))
	h.llm.mu.Lock()
	defer h.llm.mu.Unlock()
	j := h.llm.jobs[key]
	if j == nil {
		writeJSON(w, 200, map[string]any{"state": "none", "results": []llm.QualResult{}})
		return
	}
	res := append([]llm.QualResult{}, j.Results...)
	out := map[string]any{"state": j.State, "started": j.Started.UTC().Format(time.RFC3339), "results": res}
	if !j.Finished.IsZero() {
		out["finished"] = j.Finished.UTC().Format(time.RFC3339)
	}
	writeJSON(w, 200, out)
}

func (h *handler) llmUsage(w http.ResponseWriter, r *http.Request, u store.User) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days < 1 || days > 90 {
		days = 7
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	out, err := llmapi.Usage(h.c.LLM.Reg, h.c.LLM.Client, r.URL.Query().Get("role"), days, limit, time.Now())
	if err != nil {
		llmFail(h, w, err)
		return
	}
	writeJSON(w, 200, out)
}
