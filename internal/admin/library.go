package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"cammut/internal/library"
	"cammut/internal/store"
)

const maxLibraryBody = 1 << 20

func (h *handler) registerLibrary(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/library/status", h.authed(h.libraryStatus))
	mux.HandleFunc("GET /api/v1/library/cards", h.authed(h.libraryCards))
	mux.HandleFunc("POST /api/v1/library/cards", h.guard(h.authed(h.libraryIngestCards)))
	mux.HandleFunc("GET /api/v1/library/figures", h.authed(h.libraryFigures))
	mux.HandleFunc("POST /api/v1/library/figures", h.guard(h.authed(h.libraryIngestFigures)))
	mux.HandleFunc("GET /api/v1/library/campaign", h.authed(h.libraryCampaign))
	mux.HandleFunc("POST /api/v1/library/rerank", h.guard(h.authed(h.libraryRerank)))
	mux.HandleFunc("GET /api/v1/library/sim", h.authed(h.librarySIMList))
	mux.HandleFunc("POST /api/v1/library/sim", h.guard(h.authed(h.librarySIMUpsert)))
}

func (h *handler) libFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, library.ErrBadInput):
		jsonErr(w, 400, err.Error())
	case errors.Is(err, library.ErrNotFound):
		jsonErr(w, 404, err.Error())
	default:
		h.fail(w, err)
	}
}

func readLibraryJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxLibraryBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			jsonErr(w, 413, "request too large")
		} else {
			jsonErr(w, 400, "invalid JSON body")
		}
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		jsonErr(w, 400, "invalid JSON body")
		return false
	}
	return true
}

func intQuery(r *http.Request, key string, def int) int {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}

func floatQuery(r *http.Request, key string, def float64) float64 {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return def
	}
	return f
}

func (h *handler) libraryStatus(w http.ResponseWriter, _ *http.Request, _ store.User) {
	st, err := h.c.Library.Status()
	if err != nil {
		h.libFail(w, err)
		return
	}
	writeJSON(w, 200, st)
}

func (h *handler) libraryCards(w http.ResponseWriter, r *http.Request, _ store.User) {
	q := r.URL.Query()
	items, err := h.c.Library.ListCards(library.SearchQuery{
		Campaign:      q.Get("campaign"),
		Concept:       q.Get("concept"),
		Verdict:       q.Get("verdict"),
		Query:         q.Get("q"),
		MinPosteriorQ: floatQuery(r, "min_q", 0),
		Limit:         intQuery(r, "limit", 60),
	})
	if err != nil {
		h.libFail(w, err)
		return
	}
	writeJSON(w, 200, items)
}

func (h *handler) libraryIngestCards(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Card  *library.Card  `json:"card"`
		Cards []library.Card `json:"cards"`
	}
	if !readLibraryJSON(w, r, &in) {
		return
	}
	list := in.Cards
	if in.Card != nil {
		list = append(list, *in.Card)
	}
	n, camp, cal, err := h.c.Library.IngestCards(list)
	h.c.Svc.AuditAction(actor(r, u), "library.cards.ingest", camp, err)
	if err != nil {
		h.libFail(w, err)
		return
	}
	writeJSON(w, 201, map[string]any{"stored": n, "campaign": camp, "calibration": cal})
}

func (h *handler) libraryFigures(w http.ResponseWriter, r *http.Request, _ store.User) {
	q := r.URL.Query()
	items, err := h.c.Library.ListFigures(library.SearchQuery{
		Campaign:  q.Get("campaign"),
		Archetype: q.Get("archetype"),
		Query:     q.Get("q"),
		Limit:     intQuery(r, "limit", 80),
	})
	if err != nil {
		h.libFail(w, err)
		return
	}
	writeJSON(w, 200, items)
}

func (h *handler) libraryIngestFigures(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Figure  *library.FigureRecord  `json:"figure"`
		Figures []library.FigureRecord `json:"figures"`
	}
	if !readLibraryJSON(w, r, &in) {
		return
	}
	list := in.Figures
	if in.Figure != nil {
		list = append(list, *in.Figure)
	}
	n, err := h.c.Library.IngestFigures(list)
	h.c.Svc.AuditAction(actor(r, u), "library.figures.ingest", strconv.Itoa(len(list)), err)
	if err != nil {
		h.libFail(w, err)
		return
	}
	writeJSON(w, 201, map[string]any{"stored": n})
}

func (h *handler) libraryCampaign(w http.ResponseWriter, r *http.Request, _ store.User) {
	rep, err := h.c.Library.CampaignStatus(
		r.URL.Query().Get("campaign"),
		intQuery(r, "min_sources", 100),
		intQuery(r, "min_per_concept", 15),
		intQuery(r, "min_per_archetype", 50),
	)
	if err != nil {
		h.libFail(w, err)
		return
	}
	writeJSON(w, 200, rep)
}

func (h *handler) libraryRerank(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Query        string `json:"query"`
		Campaign     string `json:"campaign"`
		Concept      string `json:"concept"`
		Limit        int    `json:"limit"`
		WithLLMJudge bool   `json:"with_llm_judge"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	res, err := h.c.Library.Rerank(in.Query, in.Campaign, in.Concept, in.Limit, in.WithLLMJudge)
	h.c.Svc.AuditAction(actor(r, u), "library.rerank", in.Campaign, err)
	if err != nil {
		h.libFail(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (h *handler) librarySIMList(w http.ResponseWriter, r *http.Request, _ store.User) {
	q := r.URL.Query()
	items, err := h.c.Library.QuerySIM(q.Get("domain"), q.Get("q"), q.Get("include_superseded") == "true", intQuery(r, "limit", 60))
	if err != nil {
		h.libFail(w, err)
		return
	}
	writeJSON(w, 200, items)
}

func (h *handler) librarySIMUpsert(w http.ResponseWriter, r *http.Request, u store.User) {
	var in library.SimEntry
	if !readJSON(w, r, &in) {
		return
	}
	saved, err := h.c.Library.UpsertSIM(in)
	h.c.Svc.AuditAction(actor(r, u), "library.sim.upsert", in.RuleKey, err)
	if err != nil {
		h.libFail(w, err)
		return
	}
	writeJSON(w, 201, saved)
}
