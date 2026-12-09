package library

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cammut/internal/version"
)

// Connector returns an in-memory MCP client session factory for upstream.Manager.SetLocalWithTimeout.
func Connector(srv *mcp.Server) func(ctx context.Context) (*mcp.ClientSession, error) {
	return func(ctx context.Context) (*mcp.ClientSession, error) {
		ct, st := mcp.NewInMemoryTransports()
		ss, err := srv.Connect(ctx, st, nil)
		if err != nil {
			return nil, err
		}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "cammut-library-client", Version: version.Version}, nil).Connect(ctx, ct, nil)
		if err != nil {
			ss.Close()
			return nil, err
		}
		return cs, nil
	}
}

type mcpHandler struct{ svc *Service }

// NewMCPServer builds Cammut's built-in `library` MCP server (Library-1M, Cammuteur-R1, Tree-Scorer, CRSI SIM).
func NewMCPServer(svc *Service) *mcp.Server {
	h := &mcpHandler{svc: svc}
	srv := mcp.NewServer(&mcp.Implementation{Name: "cammut-library", Version: version.Version}, nil)

	srv.AddTool(&mcp.Tool{
		Name:        "library_status",
		Description: "Inspect Cammut Library-1M totals (source cards, distilled figures, active CRSI SIM rules, campaigns) and live Cammuteur-R1 ONNX reranker and bge-m3 TEI health.",
		InputSchema: mcpSchema(`{}`),
	}, h.status)

	srv.AddTool(&mcp.Tool{
		Name:        "library_ingest_card",
		Description: "Ingest one or a batch of verified scientific reading cards (cammut.library_1m/2) with explicit figure/SI links and zero-authority-bias forensic chain_tree scores (h_to_m, m_to_r, r_to_fig_si, fraud_clean, reproducible), then recalibrate 2-fold Platt posteriors.",
		InputSchema: mcpSchema(`{"card":{"type":"object"},"cards":{"type":"array","items":{"type":"object"}}}`),
	}, h.ingestCard)

	srv.AddTool(&mcp.Tool{
		Name:        "library_ingest_figure",
		Description: "Ingest one or a batch of distilled SOTA scientific figure records across the 5 canonical archetypes (plots, renders_3d, schematics_math, facility_bio_art, network_arch).",
		InputSchema: mcpSchema(`{"figure":{"type":"object"},"figures":{"type":"array","items":{"type":"object"}}}`),
	}, h.ingestFigure)

	srv.AddTool(&mcp.Tool{
		Name:        "library_search",
		Description: "Search Cammut Library-1M reading cards and/or distilled SOTA figures using FTS5 BM25 + tree-posterior ranking with campaign, concept, archetype, verdict, and min_posterior_q filters.",
		InputSchema: mcpSchema(`{"query":{"type":"string"},"campaign":{"type":"string"},"concept":{"type":"string"},"archetype":{"type":"string","enum":["","plots","renders_3d","schematics_math","facility_bio_art","network_arch"]},"verdict":{"type":"string","enum":["","rely","use-with-conditions","background","reject"]},"kind":{"type":"string","enum":["","all","cards","figures"]},"min_posterior_q":{"type":"number","minimum":0,"maximum":1},"limit":{"type":"integer","minimum":1,"maximum":300}}`),
	}, h.search)

	srv.AddTool(&mcp.Tool{
		Name:        "library_rerank",
		Description: "Rerank campaign reading cards with Cammuteur-R1 ONNX cross-encoder relevance paired with 2-fold Platt-calibrated zero-authority-bias tree posteriors (cammut.decision/1) and optional SOTA LLM judge synthesis.",
		InputSchema: mcpSchema(`{"query":{"type":"string"},"campaign":{"type":"string"},"concept":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":100},"with_llm_judge":{"type":"boolean"}}`, "query"),
	}, h.rerank)

	srv.AddTool(&mcp.Tool{
		Name:        "library_campaign_status",
		Description: "Check whether a research campaign satisfies the mandatory SOTA thresholds (>=100-120 sources total, >=15 studies per concept, >=50 figures across each of the 5 depiction archetypes).",
		InputSchema: mcpSchema(`{"campaign":{"type":"string"},"min_sources":{"type":"integer","minimum":1},"min_per_concept":{"type":"integer","minimum":1},"min_per_archetype":{"type":"integer","minimum":1}}`),
	}, h.campaignStatus)

	srv.AddTool(&mcp.Tool{
		Name:        "library_sim_upsert",
		Description: "Upsert a verified Google Gemini CRSI Self-Improvement Memory rule (cammut.sim/1, salience*validity >= 0.60), silently superseding any prior rule on the same root-cause rule_key.",
		InputSchema: mcpSchema(`{"rule_key":{"type":"string"},"domain":{"type":"string"},"root_cause":{"type":"string"},"directive":{"type":"string"},"evidence_hash":{"type":"string"},"salience":{"type":"number","minimum":0,"maximum":1},"validity":{"type":"number","minimum":0,"maximum":1}}`, "rule_key", "domain", "root_cause", "directive", "salience", "validity"),
	}, h.simUpsert)

	srv.AddTool(&mcp.Tool{
		Name:        "library_sim_query",
		Description: "Query active Google Gemini CRSI Self-Improvement Memory rules (cammut.sim/1) by domain or keyword without exposing superseded historical policy rules.",
		InputSchema: mcpSchema(`{"domain":{"type":"string"},"query":{"type":"string"},"include_superseded":{"type":"boolean"},"limit":{"type":"integer","minimum":1,"maximum":200}}`),
	}, h.simQuery)

	return srv
}

func mcpSchema(props string, required ...string) json.RawMessage {
	req := ""
	if len(required) > 0 {
		b, _ := json.Marshal(required)
		req = `,"required":` + string(b)
	}
	return json.RawMessage(`{"type":"object","properties":` + props + `,"additionalProperties":false` + req + `}`)
}

func mcpParse(req *mcp.CallToolRequest, dst any) error {
	raw := req.Params.Arguments
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func mcpErr(err error) *mcp.CallToolResult {
	msg := "internal error"
	if errors.Is(err, ErrBadInput) || errors.Is(err, ErrNotFound) {
		msg = err.Error()
	}
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: redact(msg)}}}
}

func mcpJSON(v any) *mcp.CallToolResult {
	b, err := json.Marshal(v)
	if err != nil {
		return mcpErr(errors.New("serialization failed"))
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

func (h *mcpHandler) status(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct{}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	st, err := h.svc.Status()
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(st), nil
}

func (h *mcpHandler) ingestCard(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Card  *Card  `json:"card"`
		Cards []Card `json:"cards"`
	}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	list := in.Cards
	if in.Card != nil {
		list = append(list, *in.Card)
	}
	n, camp, cal, err := h.svc.IngestCards(list)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(map[string]any{"stored": n, "campaign": camp, "calibration": cal}), nil
}

func (h *mcpHandler) ingestFigure(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Figure  *FigureRecord  `json:"figure"`
		Figures []FigureRecord `json:"figures"`
	}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	list := in.Figures
	if in.Figure != nil {
		list = append(list, *in.Figure)
	}
	n, err := h.svc.IngestFigures(list)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(map[string]any{"stored": n}), nil
}

func (h *mcpHandler) search(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Query         string  `json:"query"`
		Campaign      string  `json:"campaign"`
		Concept       string  `json:"concept"`
		Archetype     string  `json:"archetype"`
		Verdict       string  `json:"verdict"`
		Kind          string  `json:"kind"`
		MinPosteriorQ float64 `json:"min_posterior_q"`
		Limit         int     `json:"limit"`
	}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	sq := SearchQuery{
		Campaign:      in.Campaign,
		Concept:       in.Concept,
		Archetype:     in.Archetype,
		Verdict:       in.Verdict,
		Query:         in.Query,
		MinPosteriorQ: in.MinPosteriorQ,
		Limit:         in.Limit,
	}
	out := map[string]any{}
	if in.Kind == "" || in.Kind == "all" || in.Kind == "cards" {
		cards, err := h.svc.ListCards(sq)
		if err != nil {
			return mcpErr(err), nil
		}
		out["cards"] = cards
	}
	if in.Kind == "" || in.Kind == "all" || in.Kind == "figures" {
		figs, err := h.svc.ListFigures(sq)
		if err != nil {
			return mcpErr(err), nil
		}
		out["figures"] = figs
	}
	return mcpJSON(out), nil
}

func (h *mcpHandler) rerank(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Query        string `json:"query"`
		Campaign     string `json:"campaign"`
		Concept      string `json:"concept"`
		Limit        int    `json:"limit"`
		WithLLMJudge bool   `json:"with_llm_judge"`
	}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	res, err := h.svc.Rerank(in.Query, in.Campaign, in.Concept, in.Limit, in.WithLLMJudge)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(res), nil
}

func (h *mcpHandler) campaignStatus(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Campaign        string `json:"campaign"`
		MinSources      int    `json:"min_sources"`
		MinPerConcept   int    `json:"min_per_concept"`
		MinPerArchetype int    `json:"min_per_archetype"`
	}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	rep, err := h.svc.CampaignStatus(in.Campaign, in.MinSources, in.MinPerConcept, in.MinPerArchetype)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(rep), nil
}

func (h *mcpHandler) simUpsert(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in SimEntry
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	saved, err := h.svc.UpsertSIM(in)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(saved), nil
}

func (h *mcpHandler) simQuery(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Domain            string `json:"domain"`
		Query             string `json:"query"`
		IncludeSuperseded bool   `json:"include_superseded"`
		Limit             int    `json:"limit"`
	}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	items, err := h.svc.QuerySIM(in.Domain, in.Query, in.IncludeSuperseded, in.Limit)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(map[string]any{"count": len(items), "items": items}), nil
}
