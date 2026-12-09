package colab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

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
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "cammut-colab-client", Version: version.Version}, nil).Connect(ctx, ct, nil)
		if err != nil {
			ss.Close()
			return nil, err
		}
		return cs, nil
	}
}

type mcpHandler struct{ svc *Service }

// NewMCPServer builds the built-in `colab` MCP server for multi-account Colab Pro+ operation.
func NewMCPServer(svc *Service) *mcp.Server {
	h := &mcpHandler{svc: svc}
	srv := mcp.NewServer(&mcp.Implementation{Name: "cammut-colab", Version: version.Version}, nil)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_accounts",
		Description: "List enrolled Google Colab Pro+ accounts, compute-unit balances, hourly burn rates, active runtimes, and pool totals.",
		InputSchema: mcpSchema(`{}`),
	}, h.accounts)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_sessions",
		Description: "List all active Google Colab Pro+ runtimes across enrolled accounts (CPU, T4, L4, G4, A100, H100, TPU v5e1, TPU v6e1).",
		InputSchema: mcpSchema(`{}`),
	}, h.sessions)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_new",
		Description: "Allocate or reuse a Google Colab Pro+ runtime. Supports account='auto' (highest compute units with automatic failover), region ('auto' rotates configured regional proxies on 503, 'direct', or a region id), gpu (T4, L4, G4, A100, H100), tpu (v5e1, v6e1), and high_mem.",
		InputSchema: mcpSchema(`{"session":{"type":"string","description":"session alias, e.g. train-a100 (optional; auto-generated when omitted)"},"account":{"type":"string","description":"auto (default), account id, label, or email"},"region":{"type":"string","description":"auto (default), direct, or configured region id"},"gpu":{"type":"string","enum":["","CPU","T4","L4","G4","A100","H100"]},"tpu":{"type":"string","enum":["","v5e1","v6e1","V5E1","V6E1"]},"high_mem":{"type":"boolean","description":"request High-RAM machine shape"}}`),
	}, h.newSession)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_probe",
		Description: "Probe Google Colab Pro+ GPU availability (G4, A100, H100, L4, T4) across configured regional routes and enrolled accounts without disturbing active runtimes. Set keep_first=true to claim and retain the first available GPU.",
		InputSchema: mcpSchema(`{"gpus":{"type":"array","items":{"type":"string"},"description":"GPUs to probe in priority order, default [G4, A100, H100]"},"accounts":{"type":"array","items":{"type":"string"},"description":"optional account id/label filter"},"regions":{"type":"array","items":{"type":"string"},"description":"optional region id filter (default: all configured regions)"},"keep_first":{"type":"boolean","description":"keep and return the first allocated GPU runtime (default false)"},"session":{"type":"string","description":"optional session alias when keep_first=true"}}`),
	}, h.probe)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_regions",
		Description: "List, add, or remove regional egress proxy routes (socks5:// or http://) sealed in Vault for Colab GPU region swapping.",
		InputSchema: mcpSchema(`{"action":{"type":"string","enum":["list","put","rm"]},"id":{"type":"string","description":"short region id such as eu-west or us-east"},"label":{"type":"string","description":"display label"},"proxy_url":{"type":"string","description":"socks5:// or http:// proxy address (sealed in Vault)"}}`, "action"),
	}, h.regions)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_exec",
		Description: "Execute Python code on an active Colab Pro+ session's persistent Jupyter kernel. Variables and imports persist across calls in the same session.",
		InputSchema: mcpSchema(`{"session":{"type":"string","description":"session alias or endpoint id"},"code":{"type":"string","description":"Python source code to execute"},"env":{"type":"object","additionalProperties":{"type":"string"}},"timeout_sec":{"type":"integer","minimum":1,"maximum":290}}`, "session", "code"),
	}, h.execCode)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_shell",
		Description: "Run a non-interactive bash command or script in /content on an active Colab Pro+ session (for nvidia-smi, git, curl, training CLIs, or file checks).",
		InputSchema: mcpSchema(`{"session":{"type":"string","description":"session alias or endpoint id"},"command":{"type":"string","description":"bash command to run"},"workdir":{"type":"string","description":"working directory, default /content"},"env":{"type":"object","additionalProperties":{"type":"string"}},"timeout_sec":{"type":"integer","minimum":1,"maximum":290}}`, "session", "command"),
	}, h.execShell)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_run",
		Description: "Run a one-shot Python job on Google Colab Pro+: allocates hardware across the multi-account pool, executes the code, and automatically stops the runtime unless keep=true.",
		InputSchema: mcpSchema(`{"code":{"type":"string","description":"Python source code to run"},"session":{"type":"string","description":"optional session alias"},"account":{"type":"string","description":"auto (default), account id, label, or email"},"region":{"type":"string","description":"auto (default), direct, or configured region id"},"gpu":{"type":"string","enum":["","CPU","T4","L4","G4","A100","H100"]},"tpu":{"type":"string","enum":["","v5e1","v6e1","V5E1","V6E1"]},"high_mem":{"type":"boolean"},"keep":{"type":"boolean","description":"keep the runtime alive after completion (default false)"},"timeout_sec":{"type":"integer","minimum":1,"maximum":290}}`, "code"),
	}, h.runOneShot)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_install",
		Description: "Install Python packages on an active Colab Pro+ session using uv pip install --system (with pip fallback).",
		InputSchema: mcpSchema(`{"session":{"type":"string"},"packages":{"type":"array","items":{"type":"string"},"minItems":1},"timeout_sec":{"type":"integer","minimum":5,"maximum":290}}`, "session", "packages"),
	}, h.install)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_files",
		Description: "List, read, write, or delete files under /content on an active Colab Pro+ session.",
		InputSchema: mcpSchema(`{"action":{"type":"string","enum":["ls","read","write","rm"]},"session":{"type":"string"},"path":{"type":"string","description":"path under /content, e.g. /content/out.json or results.csv"},"content":{"type":"string","description":"text or base64 payload when action=write"},"base64":{"type":"boolean","description":"treat content as base64 on write or return base64 on read"}}`, "action", "session"),
	}, h.files)

	srv.AddTool(&mcp.Tool{
		Name:        "colab_stop",
		Description: "Stop and unassign an active Colab Pro+ session (or all=true to stop every active runtime) to release compute units, or set restart_kernel=true to reset Python state while keeping the VM.",
		InputSchema: mcpSchema(`{"session":{"type":"string","description":"session alias or endpoint id"},"account":{"type":"string","description":"optional account filter"},"all":{"type":"boolean","description":"stop all active sessions across enrolled accounts"},"restart_kernel":{"type":"boolean","description":"restart the Python kernel without unassigning the VM"}}`),
	}, h.stop)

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

func mcpJSON(v any) *mcp.CallToolResult {
	b, err := json.Marshal(v)
	if err != nil {
		return mcpErr(errors.New("serialization failed"))
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

func mcpErr(err error) *mcp.CallToolResult {
	msg := "colab operation failed"
	switch {
	case errors.Is(err, ErrBadInput), errors.Is(err, ErrNotFound), errors.Is(err, ErrQuota), errors.Is(err, ErrUnauthorized):
		msg = err.Error()
	case err != nil:
		msg = err.Error()
	}
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: msg}},
	}
}

func (h *mcpHandler) accounts(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct{}
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	st, err := h.svc.Status(ctx)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(st), nil
}

func (h *mcpHandler) sessions(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct{}
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	st, err := h.svc.Status(ctx)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(map[string]any{"sessions": st.Sessions, "active_sessions": len(st.Sessions)}), nil
}

func (h *mcpHandler) newSession(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct {
		Session string `json:"session"`
		Account string `json:"account"`
		Region  string `json:"region"`
		GPU     string `json:"gpu"`
		TPU     string `json:"tpu"`
		HighMem bool   `json:"high_mem"`
	}
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	sv, err := h.svc.Assign(ctx, AssignRequest{
		Session: a.Session,
		Account: a.Account,
		Region:  a.Region,
		GPU:     a.GPU,
		TPU:     a.TPU,
		HighMem: a.HighMem,
	})
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(sv), nil
}

func (h *mcpHandler) probe(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a ProbeRequest
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	res, err := h.svc.ProbeGPUs(ctx, a)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(res), nil
}

func (h *mcpHandler) regions(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct {
		Action   string `json:"action"`
		ID       string `json:"id"`
		Label    string `json:"label"`
		ProxyURL string `json:"proxy_url"`
	}
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	switch strings.ToLower(strings.TrimSpace(a.Action)) {
	case "list":
		list, err := h.svc.ListRegions()
		if err != nil {
			return mcpErr(err), nil
		}
		return mcpJSON(map[string]any{"regions": list}), nil
	case "put":
		rv, err := h.svc.UpsertRegion(a.ID, a.Label, a.ProxyURL)
		if err != nil {
			return mcpErr(err), nil
		}
		return mcpJSON(map[string]any{"region": rv}), nil
	case "rm":
		if err := h.svc.RemoveRegion(a.ID); err != nil {
			return mcpErr(err), nil
		}
		return mcpJSON(map[string]any{"ok": true, "removed": a.ID}), nil
	default:
		return mcpErr(ErrBadInput), nil
	}
}

func (h *mcpHandler) execCode(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct {
		Session    string            `json:"session"`
		Code       string            `json:"code"`
		Env        map[string]string `json:"env"`
		TimeoutSec int               `json:"timeout_sec"`
	}
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	res, err := h.svc.ExecCode(ctx, a.Session, a.Code, a.Env, time.Duration(a.TimeoutSec)*time.Second)
	if err != nil {
		return mcpErr(err), nil
	}
	out := mcpJSON(res)
	if !res.OK {
		out.IsError = true
	}
	return out, nil
}

func (h *mcpHandler) execShell(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct {
		Session    string            `json:"session"`
		Command    string            `json:"command"`
		Workdir    string            `json:"workdir"`
		Env        map[string]string `json:"env"`
		TimeoutSec int               `json:"timeout_sec"`
	}
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	res, err := h.svc.ExecShell(ctx, a.Session, a.Command, a.Workdir, a.Env, time.Duration(a.TimeoutSec)*time.Second)
	if err != nil {
		return mcpErr(err), nil
	}
	out := mcpJSON(res)
	if !res.OK {
		out.IsError = true
	}
	return out, nil
}

func (h *mcpHandler) runOneShot(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct {
		Code       string `json:"code"`
		Session    string `json:"session"`
		Account    string `json:"account"`
		Region     string `json:"region"`
		GPU        string `json:"gpu"`
		TPU        string `json:"tpu"`
		HighMem    bool   `json:"high_mem"`
		Keep       bool   `json:"keep"`
		TimeoutSec int    `json:"timeout_sec"`
	}
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	res, err := h.svc.RunOneShot(ctx, AssignRequest{
		Session: a.Session,
		Account: a.Account,
		Region:  a.Region,
		GPU:     a.GPU,
		TPU:     a.TPU,
		HighMem: a.HighMem,
	}, a.Code, a.Keep, time.Duration(a.TimeoutSec)*time.Second)
	if err != nil {
		return mcpErr(err), nil
	}
	out := mcpJSON(res)
	if !res.OK {
		out.IsError = true
	}
	return out, nil
}

func (h *mcpHandler) install(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct {
		Session    string   `json:"session"`
		Packages   []string `json:"packages"`
		TimeoutSec int      `json:"timeout_sec"`
	}
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	res, err := h.svc.InstallPackages(ctx, a.Session, a.Packages, time.Duration(a.TimeoutSec)*time.Second)
	if err != nil {
		return mcpErr(err), nil
	}
	out := mcpJSON(res)
	if !res.OK {
		out.IsError = true
	}
	return out, nil
}

func (h *mcpHandler) files(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct {
		Action  string `json:"action"`
		Session string `json:"session"`
		Path    string `json:"path"`
		Content string `json:"content"`
		Base64  bool   `json:"base64"`
	}
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	switch strings.ToLower(strings.TrimSpace(a.Action)) {
	case "ls":
		entries, err := h.svc.ListFiles(ctx, a.Session, a.Path)
		if err != nil {
			return mcpErr(err), nil
		}
		return mcpJSON(map[string]any{"entries": entries}), nil
	case "read":
		data, err := h.svc.ReadFile(ctx, a.Session, a.Path, a.Base64)
		if err != nil {
			return mcpErr(err), nil
		}
		return mcpJSON(map[string]any{"path": a.Path, "content": data, "base64": a.Base64}), nil
	case "write":
		entry, err := h.svc.WriteFile(ctx, a.Session, a.Path, a.Content, a.Base64)
		if err != nil {
			return mcpErr(err), nil
		}
		return mcpJSON(entry), nil
	case "rm":
		if err := h.svc.RemoveFile(ctx, a.Session, a.Path); err != nil {
			return mcpErr(err), nil
		}
		return mcpJSON(map[string]any{"ok": true, "deleted": a.Path}), nil
	default:
		return mcpErr(ErrBadInput), nil
	}
}

func (h *mcpHandler) stop(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct {
		Session       string `json:"session"`
		Account       string `json:"account"`
		All           bool   `json:"all"`
		RestartKernel bool   `json:"restart_kernel"`
	}
	if err := mcpParse(req, &a); err != nil {
		return mcpErr(ErrBadInput), nil
	}
	if a.RestartKernel {
		if err := h.svc.RestartKernel(ctx, a.Session); err != nil {
			return mcpErr(err), nil
		}
		return mcpJSON(map[string]any{"ok": true, "restarted_kernel": a.Session}), nil
	}
	if !a.All && strings.TrimSpace(a.Session) == "" {
		return mcpErr(errors.New("bad input: specify session or set all=true")), nil
	}
	stopped, err := h.svc.StopSession(ctx, a.Session, a.Account, a.All)
	if err != nil {
		return mcpErr(err), nil
	}
	return mcpJSON(map[string]any{"ok": true, "stopped": stopped}), nil
}
