package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"cammut/internal/colab"
	"cammut/internal/orchestrator"
	"cammut/internal/store"
)

func (h *handler) registerOrchestrator(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/orchestrator/status", h.authed(h.orchStatus))
	mux.HandleFunc("PUT /api/v1/orchestrator/config", h.guard(h.authed(h.orchConfigPut)))
	mux.HandleFunc("POST /api/v1/orchestrator/colab/prelaunch", h.guard(h.authed(h.orchColabPrelaunch)))
	mux.HandleFunc("GET /api/v1/orchestrator/cohorts", h.authed(h.orchCohortList))
	mux.HandleFunc("POST /api/v1/orchestrator/cohorts", h.guard(h.authed(h.orchCohortRun)))
	mux.HandleFunc("POST /api/v1/orchestrator/cohorts/{id}/gate", h.guard(h.authed(h.orchGateUpdate)))
}

func (h *handler) orchFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, orchestrator.ErrBadInput), errors.Is(err, colab.ErrBadInput):
		jsonErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, orchestrator.ErrNotFound), errors.Is(err, colab.ErrNotFound):
		jsonErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, orchestrator.ErrHumanGate):
		jsonErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, orchestrator.ErrUnconfigured):
		jsonErr(w, http.StatusPreconditionFailed, err.Error())
	case errors.Is(err, colab.ErrQuota):
		jsonErr(w, http.StatusConflict, err.Error())
	default:
		h.c.Log.Error("orchestrator admin", "err", err)
		jsonErr(w, http.StatusInternalServerError, "orchestrator error")
	}
}

func buildArcHarnessAttach(siteOrigin string) map[string]any {
	base := strings.TrimRight(siteOrigin, "/")
	if base == "" {
		base = "http://127.0.0.1:7421"
	}
	endpoint := base + "/v1/llm"
	localEndpoint := "http://127.0.0.1:7421/v1/llm"
	cordisSnippet := fmt.Sprintf(`      cammut-router:
        displayName: Cammut Router
        apiKeyEnv: CAMMUT_LLM_TOKEN
        api: openai-completions
        baseURL: %s
        compat:
          supportsStore: false
          supportsDeveloperRole: false
          supportsReasoningEffort: true
          maxTokensField: max_tokens
        models:
        - id: auto
          name: Cammut Auto Router
          contextWindow: 1000000
          maxTokens: 32768
          input: [text, image]
          reasoningEfforts: { false: null, low: low, medium: medium, high: high }
        - id: role:cyber-cli
          name: Stage 0 CLI
          contextWindow: 262144
          maxTokens: 8192
          input: [text]
        - id: role:cyber-triage
          name: Stage 1 Triage
          contextWindow: 1000000
          maxTokens: 16384
          input: [text]
        - id: role:cyber-audit
          name: Stage 2 Audit
          contextWindow: 1000000
          maxTokens: 32768
          input: [text, image]
        - id: role:cyber-judge
          name: Stage 3 Judge
          contextWindow: 1000000
          maxTokens: 32768
          input: [text]`, endpoint)
	return map[string]any{
		"openai_base_url":    endpoint,
		"local_base_url":     localEndpoint,
		"anthropic_base_url": endpoint,
		"auto_model":         "auto",
		"stage_models":       []string{"auto", "role:cyber-cli", "role:cyber-triage", "role:cyber-audit", "role:cyber-judge", "role:assistant"},
		"required_scopes":    []string{"llm/role/auto", "llm/role/cyber-cli", "llm/role/cyber-triage", "llm/role/cyber-audit", "llm/role/cyber-judge", "llm/role/assistant"},
		"cordis_snippet":     cordisSnippet,
	}
}

func (h *handler) orchStatus(w http.ResponseWriter, r *http.Request, _ store.User) {
	cfg := h.c.Orchestrator.GetConfig()
	islo := h.c.Orchestrator.InspectIslo(cfg)
	bridges := h.c.Orchestrator.InspectBridges(cfg)
	cohorts, _ := h.c.Orchestrator.ListCohorts(15)

	var colabView any
	if h.c.Colab != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		st, err := h.c.Colab.Status(ctx)
		cancel()
		if err == nil {
			colabView = st
		}
	}

	var arPool any
	arCfg := h.arConfig()
	if accts, g, _, err := h.arResolveAccounts(arCfg); err == nil {
		toks := collectTokens(accts)
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		views := h.probeAccountViews(ctx, g, accts, "", toks)
		cancel()
		g.CloseIdleConnections()
		arPool = buildPoolSummary(views)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"config":             cfg,
		"islo":               islo,
		"bridges":            bridges,
		"colab":              colabView,
		"agentrun_pool":      arPool,
		"arc_harness_attach": buildArcHarnessAttach(h.c.SiteOrigin),
		"cohorts":            cohorts,
	})
}

func (h *handler) orchConfigPut(w http.ResponseWriter, r *http.Request, u store.User) {
	var cfg orchestrator.Config
	if !readJSON(w, r, &cfg) {
		return
	}
	err := h.c.Orchestrator.SaveConfig(cfg)
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "orchestrator.config.set", cfg.DefaultBackend+":"+cfg.ColabAccount, err)
	}
	if err != nil {
		h.orchFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": h.c.Orchestrator.GetConfig()})
}

func (h *handler) orchColabPrelaunch(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Session string `json:"session"`
		Account string `json:"account"`
		Region  string `json:"region"`
		GPU     string `json:"gpu"`
		HighMem *bool  `json:"high_mem"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	sv, probe, err := h.c.Orchestrator.PrelaunchColab(ctx, in.Session, in.Account, in.Region, in.GPU, in.HighMem)
	target := in.Account
	if sv.Session != "" {
		target = sv.Account + ":" + sv.Session
	}
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "orchestrator.colab.prelaunch", target, err)
	}
	if err != nil {
		h.orchFail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"session": sv,
		"probe":   probe,
		"config":  h.c.Orchestrator.GetConfig(),
	})
}

func (h *handler) orchCohortList(w http.ResponseWriter, r *http.Request, _ store.User) {
	cohorts, err := h.c.Orchestrator.ListCohorts(25)
	if err != nil {
		h.orchFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cohorts)
}

func (h *handler) orchCohortRun(w http.ResponseWriter, r *http.Request, u store.User) {
	var in orchestrator.CohortRequest
	if !readJSON(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 240*time.Second)
	defer cancel()
	run, err := h.c.Orchestrator.RunCohort(ctx, in)
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "orchestrator.cohort.run", in.Target, err)
	}
	if err != nil {
		h.orchFail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, run)
}

func (h *handler) orchGateUpdate(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Gate   string `json:"gate"`
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	updated, err := h.c.Orchestrator.UpdateGate(id, in.Gate, in.Status, in.Note, "user", u.Username)
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "orchestrator.gate.set", id+":"+in.Gate+"="+in.Status, err)
	}
	if err != nil {
		h.orchFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
