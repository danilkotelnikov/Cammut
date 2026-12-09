package arxloit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cammut/internal/version"
)

type mcpHandler struct{ svc *Service }

// NewMCPServer builds the ArXloit safe Core lookup & defensive IOC MCP server.
func NewMCPServer(svc *Service) *mcp.Server {
	h := &mcpHandler{svc: svc}
	srv := mcp.NewServer(&mcp.Implementation{Name: "cammut-arxloit", Version: version.Version}, nil)

	srv.AddTool(&mcp.Tool{
		Name:        "arxloit_lookup",
		Description: "Safe ArXloit Core lookup: resolves an ISO country/name, ITU-T E.164 MSISDN phone number, BIN prefix, or Luhn-checked card number (always masked to 6+4 digits so raw PANs never leave memory).",
		InputSchema: mcpSchema(`{"query":{"type":"string","description":"Country ISO/name, E.164 phone number (+...), 4-8 digit BIN prefix, or card number to verify and mask"}}`, "query"),
	}, h.lookup)

	srv.AddTool(&mcp.Tool{
		Name:        "arxloit_bin_search",
		Description: "Search the embedded 36,000-row ArXloit BIN/IIN issuer table by BIN prefix, card scheme/brand, issuing bank, or ISO country code.",
		InputSchema: mcpSchema(`{"prefix":{"type":"string","description":"4-8 digit BIN prefix"},"brand":{"type":"string","description":"Card brand, e.g. VISA, MASTERCARD, AMERICAN EXPRESS"},"bank":{"type":"string","description":"Issuer name substring"},"country":{"type":"string","description":"2-letter ISO country code, e.g. US, GB, DE"},"limit":{"type":"integer","minimum":1,"maximum":50}}`),
	}, h.binSearch)

	srv.AddTool(&mcp.Tool{
		Name:        "arxloit_dialplan",
		Description: "Query ArXloit ITU-T E.164 national numbering plans (dial code, trunk prefix, NSN length bounds, mobile prefixes, MCC, timezone, locale).",
		InputSchema: mcpSchema(`{"query":{"type":"string","description":"ISO code (e.g. DE), country name, calling code (e.g. 49), or MCC (e.g. 262); empty lists first 25"}}`),
	}, h.dialplan)

	srv.AddTool(&mcp.Tool{
		Name:        "arxloit_ioc_extract",
		Description: "Defensive IOC and secret-redaction analyzer: extracts IPv4/IPv6, defanged URLs, SHA-256/SHA-1/MD5 hashes, and CVEs while scrubbing R007 tokens and masking any PANs fail-closed.",
		InputSchema: mcpSchema(`{"text":{"type":"string","description":"Text or log snippet to inspect and redact (max 256 KiB)"}}`, "text"),
	}, h.iocExtract)

	srv.AddTool(&mcp.Tool{
		Name:        "arxloit_stats",
		Description: "Return loaded ArXloit Core dataset counts (DialPlans and BIN rows) and SHA-256 integrity digests.",
		InputSchema: mcpSchema(`{}`),
	}, h.stats)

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
	if errors.Is(err, ErrBadInput) {
		msg = err.Error()
	}
	clean, _, _ := RedactAndMask(msg)
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: clean}}}
}

func mcpJSON(v any) *mcp.CallToolResult {
	b, err := json.Marshal(v)
	if err != nil {
		return mcpErr(errors.New("serialization failed"))
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

func (h *mcpHandler) lookup(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Query string `json:"query"`
	}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	res, err := h.svc.Lookup(in.Query)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(res), nil
}

func (h *mcpHandler) binSearch(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Prefix  string `json:"prefix"`
		Brand   string `json:"brand"`
		Bank    string `json:"bank"`
		Country string `json:"country"`
		Limit   int    `json:"limit"`
	}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	rows, err := h.svc.SearchBINs(BinQuery{Prefix: in.Prefix, Brand: in.Brand, Bank: in.Bank, Country: in.Country, Limit: in.Limit})
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(map[string]any{"count": len(rows), "items": rows}), nil
}

func (h *mcpHandler) dialplan(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Query string `json:"query"`
	}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	rows, err := h.svc.QueryDialPlans(in.Query)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(map[string]any{"count": len(rows), "items": rows}), nil
}

func (h *mcpHandler) iocExtract(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Text string `json:"text"`
	}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	rep, err := ExtractIOCs(in.Text)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(rep), nil
}

func (h *mcpHandler) stats(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct{}
	if err := mcpParse(req, &in); err != nil {
		return mcpErr(bad("invalid arguments: %v", err)), nil
	}
	return mcpJSON(h.svc.Stats()), nil
}
