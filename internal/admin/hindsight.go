package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cammut/internal/netguard"
	"cammut/internal/store"
	"cammut/internal/vault"
)

// HindsightConfig configures how the console reaches Hindsight.
// Primary transport is the configured "hindsight" MCP upstream; BaseURL provides an optional loopback/HTTP fallback.
type HindsightConfig struct {
	UpstreamName string
	BaseURL      string
	DefaultBank  string
	AllowPrivate bool
	ResolveKey   func(host string) (string, error)
}

type HindsightTagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

type HindsightStatus struct {
	Configured bool                `json:"configured"`
	Connected  bool                `json:"connected"`
	Source     string              `json:"source"`
	Upstream   string              `json:"upstream,omitempty"`
	BankID     string              `json:"bank_id"`
	Banks      []string            `json:"banks"`
	NoteCount  *int                `json:"note_count"`
	Tags       []HindsightTagCount `json:"tags"`
	Error      string              `json:"error,omitempty"`
}

type HindsightItem struct {
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Date    string   `json:"date"`
	Type    string   `json:"type"`
	Score   *float64 `json:"score"`
	Tags    []string `json:"tags"`
	Context string   `json:"context,omitempty"`
}

type HindsightRecallResp struct {
	BankID string          `json:"bank_id"`
	Source string          `json:"source"`
	Mode   string          `json:"mode"`
	Total  int             `json:"total"`
	Items  []HindsightItem `json:"items"`
}

var (
	validBankIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	bearerLeakRe  = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]{8,}`)
)

func (h *handler) registerHindsight(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/memory/hindsight/status", h.authed(h.hindsightStatus))
	mux.HandleFunc("POST /api/v1/memory/hindsight/recall", h.guard(h.authed(h.hindsightRecall)))
	mux.HandleFunc("POST /api/v1/memory/hindsight/retain", h.guard(h.authed(h.hindsightRetain)))
}

func (h *handler) hsConfig() HindsightConfig {
	var cfg HindsightConfig
	if h.c.Hindsight != nil {
		cfg = *h.c.Hindsight
	}
	if cfg.UpstreamName == "" {
		cfg.UpstreamName = "hindsight"
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = strings.TrimSpace(os.Getenv("HINDSIGHT_URL"))
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.DefaultBank == "" {
		cfg.DefaultBank = strings.TrimSpace(os.Getenv("HINDSIGHT_BANK"))
	}
	return cfg
}

func (h *handler) setHSMCPBank(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	h.hsMu.Lock()
	h.hsMCPBank = id
	h.hsMu.Unlock()
}

func (h *handler) getHSMCPBank() string {
	h.hsMu.Lock()
	defer h.hsMu.Unlock()
	return h.hsMCPBank
}

// resolveMCPBank returns the MCP upstream's bank ID, probing get_bank once if not yet cached.
func (h *handler) resolveMCPBank(ctx context.Context, cfg HindsightConfig) string {
	if b := h.getHSMCPBank(); b != "" {
		return b
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	raw, err := h.hsMCPCall(pctx, cfg.UpstreamName, "get_bank", map[string]any{})
	if err != nil {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		if id := pickString(obj, "bank_id", "name", "id"); id != "" {
			h.setHSMCPBank(id)
			return id
		}
	}
	return ""
}

// hsChooseTransport decides whether to use the MCP upstream or the direct HTTP fallback,
// returning (useMCP, effectiveBankID).
func (h *handler) hsChooseTransport(ctx context.Context, cfg HindsightConfig, mcpReady, httpReady bool, requestedBank string) (bool, string) {
	bankID := strings.TrimSpace(requestedBank)
	if !mcpReady {
		if bankID == "" {
			if cfg.DefaultBank != "" {
				bankID = cfg.DefaultBank
			} else {
				bankID = "default"
			}
		}
		return false, bankID
	}
	mcpBank := h.resolveMCPBank(ctx, cfg)
	if bankID == "" {
		if mcpBank != "" {
			return true, mcpBank
		}
		if cfg.DefaultBank != "" {
			return true, cfg.DefaultBank
		}
		return true, "default"
	}
	if httpReady {
		expectedMCPBank := mcpBank
		if expectedMCPBank == "" {
			expectedMCPBank = cfg.DefaultBank
		}
		if expectedMCPBank != "" && bankID != expectedMCPBank {
			return false, bankID
		}
	}
	return true, bankID
}

func validateBankID(id string) error {
	if id == "" {
		return nil
	}
	if strings.Contains(id, "..") || !validBankIDRe.MatchString(id) {
		return errors.New("invalid bank_id")
	}
	return nil
}

func sanitizeTags(in []string) ([]string, error) {
	if len(in) > 20 {
		return nil, errors.New("at most 20 tags are allowed")
	}
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if len(t) > 128 {
			return nil, errors.New("tag must be at most 128 characters")
		}
		for _, r := range t {
			if r < 0x20 || r == 0x7f {
				return nil, errors.New("tag contains control characters")
			}
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out, nil
}

func redactSecrets(raw []byte, secrets ...string) []byte {
	out := string(raw)
	for _, s := range secrets {
		if s != "" && strings.Contains(out, s) {
			out = strings.ReplaceAll(out, s, "[REDACTED]")
		}
	}
	out = bearerLeakRe.ReplaceAllString(out, "Bearer [REDACTED]")
	return []byte(out)
}

func redactString(s string, secrets ...string) string {
	return string(redactSecrets([]byte(s), secrets...))
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Unmap().IsLoopback()
	}
	return false
}

// newGuardedHTTP builds an SSRF-protected netguard.Guard pinned to the single configured origin.
// Loopback origins receive a private grant automatically so local services (such as Hindsight on 127.0.0.1) work;
// other private addresses require allowPrivate, and metadata/reserved ranges are always refused by netguard.
func newGuardedHTTP(rawBaseURL string, allowPrivate bool, timeout time.Duration) (*netguard.Guard, netguard.Origin, error) {
	orig, err := netguard.ParseURL(rawBaseURL)
	if err != nil {
		return nil, netguard.Origin{}, err
	}
	var grants []netguard.HostPort
	if isLoopbackHost(orig.Host) || allowPrivate {
		grants = append(grants, netguard.HostPort{Host: orig.Host, Port: orig.Port})
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	g, err := netguard.New(netguard.Config{
		Allow:  []netguard.Origin{orig},
		Grants: grants,
		Timeouts: netguard.Timeouts{
			Connect:        5 * time.Second,
			TLSHandshake:   5 * time.Second,
			ResponseHeader: timeout,
			StreamIdle:     timeout,
			Total:          timeout + 5*time.Second,
			PoolIdle:       30 * time.Second,
		},
	})
	if err != nil {
		return nil, netguard.Origin{}, err
	}
	return g, orig, nil
}

func (h *handler) hsResolveKey(cfg HindsightConfig, host string) (string, error) {
	if cfg.ResolveKey != nil {
		return cfg.ResolveKey(host)
	}
	if h.c.Svc == nil {
		return "", nil
	}
	for _, name := range []string{"HINDSIGHT_API_KEY", "SHARED_MEMORY_HINDSIGHT_API_KEY"} {
		v, fromVault, err := h.c.Svc.SecretFor(name, vault.PurposeMCPBearer, host)
		if err != nil {
			return "", errors.New("Hindsight secret policy does not allow this host")
		}
		if v != "" {
			return v, nil
		}
		if fromVault {
			return "", errors.New("Hindsight secret is empty")
		}
	}
	return "", nil
}

func (h *handler) hsHTTP(ctx context.Context, cfg HindsightConfig, method, path string, body []byte, timeout time.Duration) ([]byte, int, error) {
	g, orig, err := newGuardedHTTP(cfg.BaseURL, cfg.AllowPrivate, timeout)
	if err != nil {
		return nil, 0, fmt.Errorf("Hindsight URL rejected: %v", err)
	}
	defer g.CloseIdleConnections()
	key, err := h.hsResolveKey(cfg, orig.Host)
	if err != nil {
		return nil, 0, err
	}
	target := cfg.BaseURL + path
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	req, err := g.NewRequest(ctx, method, target, rdr)
	if err != nil {
		return nil, 0, errors.New(redactString(err.Error(), key))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "cammut-console-hindsight/1.0")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := g.Client().Do(req)
	if err != nil {
		return nil, 502, errors.New(redactString(err.Error(), key))
	}
	defer resp.Body.Close()
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	raw = redactSecrets(raw, key)
	if rerr != nil {
		return raw, resp.StatusCode, errors.New(redactString(rerr.Error(), key))
	}
	return raw, resp.StatusCode, nil
}

func mcpResultText(res *mcp.CallToolResult, secrets ...string) (string, error) {
	if res == nil {
		return "", errors.New("empty MCP tool result")
	}
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok && tc.Text != "" {
			parts = append(parts, tc.Text)
		}
	}
	txt := strings.Join(parts, "\n")
	if res.IsError {
		if txt == "" {
			return "", errors.New("upstream tool returned an error")
		}
		return "", errors.New(redactString(txt, secrets...))
	}
	return txt, nil
}

func (h *handler) hsMCPCall(ctx context.Context, up, tool string, payload any) ([]byte, error) {
	if h.c.Svc == nil || !h.c.Svc.UpstreamHas(up) {
		return nil, errors.New("Hindsight upstream is not configured")
	}
	secrets := h.c.Svc.UpstreamRedactionSecrets(up)
	var args json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		args = b
	}
	res, err := h.c.Svc.UpstreamCall(ctx, up, tool, args)
	if err != nil {
		return nil, errors.New(redactString(err.Error(), secrets...))
	}
	txt, err := mcpResultText(res, secrets...)
	if err != nil {
		return nil, err
	}
	return redactSecrets([]byte(txt), secrets...), nil
}

func pickString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func pickFloat(m map[string]any, keys ...string) *float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			f := v
			return &f
		case json.Number:
			if f, err := v.Float64(); err == nil {
				return &f
			}
		}
	}
	return nil
}

func pickStringSlice(m map[string]any, key string) []string {
	arr, ok := m[key].([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(arr))
	for _, it := range arr {
		if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func parseHindsightItems(raw []byte) ([]HindsightItem, int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []HindsightItem{}, 0, nil
	}
	var arr []any
	total := 0
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil, 0, err
		}
		total = len(arr)
	} else {
		var obj map[string]any
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, 0, err
		}
		switch {
		case obj["results"] != nil:
			arr, _ = obj["results"].([]any)
		case obj["items"] != nil:
			arr, _ = obj["items"].([]any)
		case obj["memories"] != nil:
			arr, _ = obj["memories"].([]any)
		}
		if t, ok := obj["total"].(float64); ok && t >= 0 {
			total = int(t)
		} else {
			total = len(arr)
		}
	}
	items := make([]HindsightItem, 0, len(arr))
	for i, it := range arr {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		id := pickString(m, "id", "memory_id", "uuid")
		if id == "" {
			id = fmt.Sprintf("mem-%d", i+1)
		}
		text := pickString(m, "text", "content", "fact", "body")
		if text == "" {
			continue
		}
		date := pickString(m, "date", "occurred_start", "mentioned_at", "updated_at", "created_at")
		typ := pickString(m, "type", "fact_type", "kind")
		if typ == "" {
			typ = "memory"
		}
		items = append(items, HindsightItem{
			ID:      id,
			Text:    text,
			Date:    date,
			Type:    typ,
			Score:   pickFloat(m, "score", "relevance", "similarity"),
			Tags:    pickStringSlice(m, "tags"),
			Context: pickString(m, "context"),
		})
	}
	return items, total, nil
}

func parseHindsightBanks(raw []byte) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var arr []any
	if trimmed[0] == '[' {
		_ = json.Unmarshal(trimmed, &arr)
	} else {
		var obj map[string]any
		if json.Unmarshal(trimmed, &obj) == nil {
			if a, ok := obj["banks"].([]any); ok {
				arr = a
			} else if a, ok := obj["items"].([]any); ok {
				arr = a
			}
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, it := range arr {
		var name string
		switch v := it.(type) {
		case string:
			name = strings.TrimSpace(v)
		case map[string]any:
			name = pickString(v, "bank_id", "id", "name")
		}
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func parseHindsightTags(raw []byte) []HindsightTagCount {
	var obj struct {
		Items []HindsightTagCount `json:"items"`
		Tags  []HindsightTagCount `json:"tags"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return []HindsightTagCount{}
	}
	src := obj.Items
	if len(src) == 0 {
		src = obj.Tags
	}
	out := make([]HindsightTagCount, 0, len(src))
	for _, t := range src {
		if strings.TrimSpace(t.Tag) != "" {
			out = append(out, HindsightTagCount{Tag: strings.TrimSpace(t.Tag), Count: t.Count})
		}
	}
	return out
}

func appendUniqueBank(banks []string, b string) []string {
	b = strings.TrimSpace(b)
	if b == "" {
		return banks
	}
	for _, x := range banks {
		if x == b {
			return banks
		}
	}
	return append(banks, b)
}

func (h *handler) hindsightStatus(w http.ResponseWriter, r *http.Request, u store.User) {
	cfg := h.hsConfig()
	mcpReady := h.c.Svc != nil && h.c.Svc.UpstreamHas(cfg.UpstreamName)
	httpReady := cfg.BaseURL != ""

	defaultBank := cfg.DefaultBank
	if defaultBank == "" {
		defaultBank = "default"
	}
	st := HindsightStatus{
		Configured: mcpReady || httpReady,
		BankID:     defaultBank,
		Banks:      []string{},
		Tags:       []HindsightTagCount{},
	}
	if !st.Configured {
		writeJSON(w, 200, st)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	if mcpReady {
		st.Source = "mcp"
		st.Upstream = cfg.UpstreamName

		var wg sync.WaitGroup
		var bankRaw, listRaw, tagsRaw []byte
		var bankErr, listErr, tagsErr error

		wg.Add(3)
		go func() {
			defer wg.Done()
			bankRaw, bankErr = h.hsMCPCall(ctx, cfg.UpstreamName, "get_bank", map[string]any{})
		}()
		go func() {
			defer wg.Done()
			listRaw, listErr = h.hsMCPCall(ctx, cfg.UpstreamName, "list_memories", map[string]any{"limit": 1, "offset": 0})
		}()
		go func() {
			defer wg.Done()
			tagsRaw, tagsErr = h.hsMCPCall(ctx, cfg.UpstreamName, "list_tags", map[string]any{"limit": 24, "offset": 0})
		}()
		wg.Wait()

		if bankErr == nil {
			st.Connected = true
			var b map[string]any
			if json.Unmarshal(bankRaw, &b) == nil {
				if id := pickString(b, "bank_id", "name", "id"); id != "" {
					st.BankID = id
					h.setHSMCPBank(id)
				}
			}
		}
		if listErr == nil {
			st.Connected = true
			var l map[string]any
			if json.Unmarshal(listRaw, &l) == nil {
				if tot, ok := l["total"].(float64); ok && tot >= 0 {
					n := int(tot)
					st.NoteCount = &n
				} else if items, _, err := parseHindsightItems(listRaw); err == nil {
					n := len(items)
					st.NoteCount = &n
				}
			}
		}
		if tagsErr == nil {
			st.Connected = true
			st.Tags = parseHindsightTags(tagsRaw)
		}
		// Fallback for minimal MCP upstreams exposing only recall/retain: probe tools list via UpstreamTest-like behavior.
		if !st.Connected {
			if _, rerr := h.hsMCPCall(ctx, cfg.UpstreamName, "recall", map[string]any{"query": "health", "budget": "low"}); rerr == nil {
				st.Connected = true
			} else if bankErr != nil {
				st.Error = bankErr.Error()
			} else {
				st.Error = rerr.Error()
			}
		}
		if st.BankID != "" {
			st.Banks = appendUniqueBank(st.Banks, st.BankID)
		}
		if httpReady {
			if raw, code, err := h.hsHTTP(ctx, cfg, http.MethodGet, "/v1/default/banks", nil, 4*time.Second); err == nil && code == 200 {
				for _, b := range parseHindsightBanks(raw) {
					st.Banks = appendUniqueBank(st.Banks, b)
				}
			}
		}
		writeJSON(w, 200, st)
		return
	}

	// HTTP fallback mode (HINDSIGHT_URL set without a hindsight MCP upstream).
	st.Source = "http"
	bank := defaultBank
	if err := validateBankID(bank); err != nil {
		bank = "default"
		st.BankID = bank
	}
	raw, code, err := h.hsHTTP(ctx, cfg, http.MethodGet, "/v1/default/banks/"+url.PathEscape(bank)+"/config", nil, 5*time.Second)
	if err != nil || code >= 400 {
		hraw, hcode, herr := h.hsHTTP(ctx, cfg, http.MethodGet, "/health", nil, 5*time.Second)
		if herr == nil && hcode >= 200 && hcode < 300 {
			st.Connected = true
			_ = hraw
		} else {
			if err != nil {
				st.Error = err.Error()
			} else if herr != nil {
				st.Error = herr.Error()
			} else {
				st.Error = fmt.Sprintf("Hindsight returned HTTP %d", code)
			}
			st.Banks = appendUniqueBank(st.Banks, bank)
			writeJSON(w, 200, st)
			return
		}
	} else {
		st.Connected = true
		var b map[string]any
		if json.Unmarshal(raw, &b) == nil {
			if id := pickString(b, "bank_id", "name"); id != "" {
				st.BankID = id
			}
		}
	}
	st.Banks = appendUniqueBank(st.Banks, st.BankID)
	if braw, bcode, berr := h.hsHTTP(ctx, cfg, http.MethodGet, "/v1/default/banks", nil, 4*time.Second); berr == nil && bcode == 200 {
		for _, b := range parseHindsightBanks(braw) {
			st.Banks = appendUniqueBank(st.Banks, b)
		}
	}
	if mraw, mcode, merr := h.hsHTTP(ctx, cfg, http.MethodGet, "/v1/default/banks/"+url.PathEscape(st.BankID)+"/memories?limit=1", nil, 4*time.Second); merr == nil && mcode == 200 {
		var l map[string]any
		if json.Unmarshal(mraw, &l) == nil {
			if tot, ok := l["total"].(float64); ok && tot >= 0 {
				n := int(tot)
				st.NoteCount = &n
			}
		}
	}
	writeJSON(w, 200, st)
}

func (h *handler) hindsightRecall(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Query  string   `json:"query"`
		Budget string   `json:"budget"`
		Tags   []string `json:"tags"`
		BankID string   `json:"bank_id"`
		Limit  int      `json:"limit"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Query = strings.TrimSpace(in.Query)
	if len(in.Query) > 2000 {
		jsonErr(w, 400, "query must be at most 2000 characters")
		return
	}
	budget := strings.ToLower(strings.TrimSpace(in.Budget))
	if budget == "" {
		budget = "mid"
	}
	switch budget {
	case "low", "mid", "high":
	default:
		jsonErr(w, 400, "budget must be low, mid, or high")
		return
	}
	bankID := strings.TrimSpace(in.BankID)
	if err := validateBankID(bankID); err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	tags, err := sanitizeTags(in.Tags)
	if err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}

	cfg := h.hsConfig()
	mcpReady := h.c.Svc != nil && h.c.Svc.UpstreamHas(cfg.UpstreamName)
	httpReady := cfg.BaseURL != ""
	if !mcpReady && !httpReady {
		jsonErr(w, 503, "Hindsight is not configured (add a hindsight server or set HINDSIGHT_URL)")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	// Prefer MCP unless HTTP is explicitly needed (no MCP upstream, or caller selected a bank different from MCP's bank).
	useMCP, bankID := h.hsChooseTransport(ctx, cfg, mcpReady, httpReady, bankID)

	if useMCP {
		mode := "recall"
		var raw []byte
		if in.Query == "" {
			mode = "browse"
			args := map[string]any{"limit": limit, "offset": 0}
			if len(tags) > 0 {
				args["tags"] = tags
				args["tags_match"] = "all_strict"
			}
			raw, err = h.hsMCPCall(ctx, cfg.UpstreamName, "list_memories", args)
			if err != nil {
				// Graceful fallback for MCP servers that expose recall without list_memories.
				mode = "recall"
				rargs := map[string]any{"query": "recent project decisions and context", "budget": budget}
				if len(tags) > 0 {
					rargs["tags"] = tags
					rargs["tags_match"] = "all_strict"
				}
				raw, err = h.hsMCPCall(ctx, cfg.UpstreamName, "recall", rargs)
			}
		} else {
			args := map[string]any{"query": in.Query, "budget": budget}
			if len(tags) > 0 {
				args["tags"] = tags
				args["tags_match"] = "all_strict"
			}
			raw, err = h.hsMCPCall(ctx, cfg.UpstreamName, "recall", args)
		}
		if err != nil {
			jsonErr(w, 502, "Hindsight recall failed: "+err.Error())
			return
		}
		items, total, perr := parseHindsightItems(raw)
		if perr != nil {
			jsonErr(w, 502, "Hindsight returned unreadable JSON")
			return
		}
		if len(items) > limit {
			items = items[:limit]
		}
		writeJSON(w, 200, HindsightRecallResp{BankID: bankID, Source: "mcp", Mode: mode, Total: total, Items: items})
		return
	}

	// HTTP path
	mode := "recall"
	var raw []byte
	var code int
	if in.Query == "" {
		mode = "browse"
		q := url.Values{}
		q.Set("limit", fmt.Sprintf("%d", limit))
		for _, t := range tags {
			q.Add("tags", t)
		}
		raw, code, err = h.hsHTTP(ctx, cfg, http.MethodGet, "/v1/default/banks/"+url.PathEscape(bankID)+"/memories?"+q.Encode(), nil, 15*time.Second)
		if err != nil || code >= 400 {
			mode = "recall"
			bodyMap := map[string]any{"query": "recent project decisions and context", "budget": budget}
			if len(tags) > 0 {
				bodyMap["tags"] = tags
				bodyMap["tags_match"] = "all_strict"
			}
			b, _ := json.Marshal(bodyMap)
			raw, code, err = h.hsHTTP(ctx, cfg, http.MethodPost, "/v1/default/banks/"+url.PathEscape(bankID)+"/memories/recall", b, 15*time.Second)
		}
	} else {
		bodyMap := map[string]any{"query": in.Query, "budget": budget}
		if len(tags) > 0 {
			bodyMap["tags"] = tags
			bodyMap["tags_match"] = "all_strict"
		}
		b, _ := json.Marshal(bodyMap)
		raw, code, err = h.hsHTTP(ctx, cfg, http.MethodPost, "/v1/default/banks/"+url.PathEscape(bankID)+"/memories/recall", b, 15*time.Second)
	}
	if err != nil {
		jsonErr(w, 502, "Hindsight recall failed: "+err.Error())
		return
	}
	if code >= 400 {
		jsonErr(w, 502, fmt.Sprintf("Hindsight recall returned HTTP %d", code))
		return
	}
	items, total, perr := parseHindsightItems(raw)
	if perr != nil {
		jsonErr(w, 502, "Hindsight returned unreadable JSON")
		return
	}
	if len(items) > limit {
		items = items[:limit]
	}
	writeJSON(w, 200, HindsightRecallResp{BankID: bankID, Source: "http", Mode: mode, Total: total, Items: items})
}

func (h *handler) hindsightRetain(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Content string   `json:"content"`
		Context string   `json:"context"`
		Tags    []string `json:"tags"`
		BankID  string   `json:"bank_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Content = strings.TrimSpace(in.Content)
	if in.Content == "" {
		jsonErr(w, 400, "content is required")
		return
	}
	if len(in.Content) > 32768 {
		jsonErr(w, 400, "content must be at most 32768 bytes")
		return
	}
	in.Context = strings.TrimSpace(in.Context)
	if in.Context == "" {
		in.Context = "cammut-console"
	}
	if len(in.Context) > 256 {
		jsonErr(w, 400, "context must be at most 256 characters")
		return
	}
	bankID := strings.TrimSpace(in.BankID)
	if err := validateBankID(bankID); err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	tags, err := sanitizeTags(in.Tags)
	if err != nil {
		jsonErr(w, 400, err.Error())
		return
	}

	cfg := h.hsConfig()
	mcpReady := h.c.Svc != nil && h.c.Svc.UpstreamHas(cfg.UpstreamName)
	httpReady := cfg.BaseURL != ""
	if !mcpReady && !httpReady {
		jsonErr(w, 503, "Hindsight is not configured (add a hindsight server or set HINDSIGHT_URL)")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	useMCP, bankID := h.hsChooseTransport(ctx, cfg, mcpReady, httpReady, bankID)

	var raw []byte
	var source string
	if useMCP {
		source = "mcp"
		args := map[string]any{"content": in.Content, "context": in.Context}
		if len(tags) > 0 {
			args["tags"] = tags
		}
		raw, err = h.hsMCPCall(ctx, cfg.UpstreamName, "retain", args)
	} else {
		source = "http"
		item := map[string]any{"content": in.Content, "context": in.Context}
		if len(tags) > 0 {
			item["tags"] = tags
		}
		b, _ := json.Marshal(map[string]any{"items": []any{item}})
		var code int
		raw, code, err = h.hsHTTP(ctx, cfg, http.MethodPost, "/v1/default/banks/"+url.PathEscape(bankID)+"/memories", b, 15*time.Second)
		if err == nil && code >= 400 {
			err = fmt.Errorf("Hindsight retain returned HTTP %d", code)
		}
	}
	if h.c.Svc != nil {
		h.c.Svc.AuditAction(actor(r, u), "hindsight.retain", bankID, err)
	}
	if err != nil {
		jsonErr(w, 502, "Hindsight retain failed: "+err.Error())
		return
	}
	out := map[string]any{"ok": true, "bank_id": bankID, "source": source}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) == nil {
		if op := pickString(parsed, "operation_id", "id"); op != "" {
			out["operation_id"] = op
		}
	}
	writeJSON(w, 201, out)
}