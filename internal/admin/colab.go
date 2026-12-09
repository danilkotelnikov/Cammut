package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"cammut/internal/colab"
	"cammut/internal/store"
)

func (h *handler) registerColab(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/colab/status", h.authed(h.colabStatus))
	mux.HandleFunc("POST /api/v1/colab/auth/start", h.guard(h.authed(h.colabAuthStart)))
	mux.HandleFunc("POST /api/v1/colab/auth/complete", h.guard(h.authed(h.colabAuthComplete)))
	mux.HandleFunc("DELETE /api/v1/colab/accounts/{id}", h.guard(h.authed(h.colabAccountDelete)))
	mux.HandleFunc("POST /api/v1/colab/sessions", h.guard(h.authed(h.colabSessionCreate)))
	mux.HandleFunc("DELETE /api/v1/colab/sessions/{session}", h.guard(h.authed(h.colabSessionStop)))
	mux.HandleFunc("GET /api/v1/colab/regions", h.authed(h.colabRegionsList))
	mux.HandleFunc("PUT /api/v1/colab/regions/{id}", h.guard(h.authed(h.colabRegionPut)))
	mux.HandleFunc("DELETE /api/v1/colab/regions/{id}", h.guard(h.authed(h.colabRegionDelete)))
	mux.HandleFunc("POST /api/v1/colab/probe", h.guard(h.authed(h.colabProbe)))
}

func (h *handler) colabFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, colab.ErrBadInput):
		jsonErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, colab.ErrNotFound):
		jsonErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, colab.ErrUnauthorized):
		jsonErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, colab.ErrQuota):
		jsonErr(w, http.StatusConflict, err.Error())
	default:
		h.c.Log.Error("colab admin", "err", err)
		jsonErr(w, http.StatusInternalServerError, "colab backend error")
	}
}

func (h *handler) colabStatus(w http.ResponseWriter, r *http.Request, _ store.User) {
	st, err := h.c.Colab.Status(r.Context())
	if err != nil {
		h.colabFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *handler) colabAuthStart(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Label string `json:"label"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	res, err := h.c.Colab.StartAuth(u.ID, in.Label)
	if err != nil {
		h.colabFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *handler) colabAuthComplete(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		State string `json:"state"`
		Code  string `json:"code"`
		Label string `json:"label"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	acct, err := h.c.Colab.CompleteAuth(r.Context(), u.ID, in.State, in.Code, in.Label)
	target := in.Label
	if acct.ID != "" {
		target = acct.ID
	}
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "colab.account.add", target, err)
	}
	if err != nil {
		h.colabFail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"account": acct})
}

func (h *handler) colabAccountDelete(w http.ResponseWriter, r *http.Request, u store.User) {
	id := r.PathValue("id")
	removedID, err := h.c.Colab.RemoveAccount(id)
	target := id
	if removedID != "" {
		target = removedID
	}
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "colab.account.remove", target, err)
	}
	if err != nil {
		h.colabFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) colabSessionCreate(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Session string `json:"session"`
		Account string `json:"account"`
		Region  string `json:"region"`
		GPU     string `json:"gpu"`
		TPU     string `json:"tpu"`
		HighMem bool   `json:"high_mem"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	sv, err := h.c.Colab.Assign(r.Context(), colab.AssignRequest{
		Session: in.Session,
		Account: in.Account,
		Region:  in.Region,
		GPU:     in.GPU,
		TPU:     in.TPU,
		HighMem: in.HighMem,
	})
	target := in.Session
	if sv.Session != "" {
		target = sv.Session
	}
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "colab.session.start", target, err)
	}
	if err != nil {
		h.colabFail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"session": sv})
}

func (h *handler) colabRegionsList(w http.ResponseWriter, _ *http.Request, _ store.User) {
	list, err := h.c.Colab.ListRegions()
	if err != nil {
		h.colabFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"regions": list})
}

func (h *handler) colabRegionPut(w http.ResponseWriter, r *http.Request, u store.User) {
	id := r.PathValue("id")
	var in struct {
		Label    string `json:"label"`
		ProxyURL string `json:"proxy_url"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	rv, err := h.c.Colab.UpsertRegion(id, in.Label, in.ProxyURL)
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "colab.region.put", strings.ToLower(strings.TrimSpace(id)), err)
	}
	if err != nil {
		h.colabFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"region": rv})
}

func (h *handler) colabRegionDelete(w http.ResponseWriter, r *http.Request, u store.User) {
	id := r.PathValue("id")
	err := h.c.Colab.RemoveRegion(id)
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "colab.region.delete", strings.ToLower(strings.TrimSpace(id)), err)
	}
	if err != nil {
		h.colabFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) colabProbe(w http.ResponseWriter, r *http.Request, u store.User) {
	var in colab.ProbeRequest
	if !readJSON(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 240*time.Second)
	defer cancel()
	res, err := h.c.Colab.ProbeGPUs(ctx, in)
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "colab.gpu.probe", strings.Join(in.GPUs, ","), err)
	}
	if err != nil {
		h.colabFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *handler) colabSessionStop(w http.ResponseWriter, r *http.Request, u store.User) {
	sess := r.PathValue("session")
	acct := r.URL.Query().Get("account")
	_, err := h.c.Colab.StopSession(r.Context(), sess, acct, false)
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "colab.session.stop", sess, err)
	}
	if err != nil {
		h.colabFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
