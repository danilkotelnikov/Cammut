import { render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { beforeEach, describe, expect, it, vi } from "vitest"
import { api, ApiError, type LLMModel, type LLMPreset, type LLMProvider, type LLMRole, type LLMUsage } from "../api"
import { LLM } from "./LLM"

const presets: LLMPreset[] = [
  {
    id: "agy",
    label: "Antigravity CLI bridge (agy subscription quota)",
    kind: "openai",
    base_url: "http://172.18.0.1:18889/v1",
    secret_name: "AGY_BRIDGE_TOKEN",
    key_prefix: "agy-",
    rpm: 30,
    max_concurrent: 2,
    notes: "Local OpenAI-compatible bridge backed by agy CLI.",
  },
  {
    id: "nvidia-nim",
    label: "NVIDIA NIM",
    kind: "openai",
    base_url: "https://integrate.api.nvidia.com/v1",
    secret_name: "NVIDIA_API_KEY",
    key_prefix: "nvapi-",
    rpm: 30,
    max_concurrent: 2,
    notes: "Free tier about 40 rpm: UNVERIFIED.",
  },
]

const providers: LLMProvider[] = [
  {
    id: "gc",
    label: "General Compute",
    kind: "openai",
    preset: "openai-compatible",
    base_url: "https://api.generalcompute.com/v1",
    host: "api.generalcompute.com",
    secret_name: "GENERALCOMPUTE_API_KEY",
    secret_set: true,
    key_policy_ok: true,
    enabled: true,
    allow_private: false,
    rpm: 60,
    max_concurrent: 4,
    profile: {},
    models: 1,
    models_enabled: 1,
  },
]

const models: LLMModel[] = [
  {
    provider: "gc",
    model: "minimax-m2.7",
    label: "minimax-m2.7",
    context: 0,
    price_in_usd_per_m: null,
    price_out_usd_per_m: null,
    enabled: true,
    available: true,
    source: "seed",
    quals: [],
    ready: { "hindsight-retain": false },
  },
]

const roles: LLMRole[] = [
  {
    role: "hindsight-retain",
    chain: ["gc/minimax-m2.7"],
    max_concurrent: 2,
    rpm: 30,
    daily_budget_usd: 3,
    default_max_tokens: 4096,
    max_output_tokens: 16384,
    replay: false,
    spent_today_usd: 0.12,
    reserved_usd: 0,
    needs: ["plain", "json_schema|json_object"],
    unqualified: ["gc/minimax-m2.7"],
  },
]

const usage: LLMUsage = {
  totals: { "hindsight-retain": { calls: 4, ok: 4, tokens_in: 1200, tokens_out: 300, usage_unknown: 0, cost_micro: 120000 } },
  budgets: { "hindsight-retain": { budget_micro: 3000000, committed_micro: 120000, reserved_micro: 0 } },
  rows: [{ id: 1, ts: "2026-10-17T10:00:00Z", role: "hindsight-retain", provider: "gc", model: "minimax-m2.7", ok: true, outcome: "ok", err_kind: "", ms: 420, translated: false, tokens_in: 300, tokens_out: 80, cost_micro: 30000, caller: "hindsight" }],
}

beforeEach(() => {
  vi.restoreAllMocks()
  vi.spyOn(api.llm, "presets").mockResolvedValue(presets)
  vi.spyOn(api.llm, "providers").mockResolvedValue(providers)
  vi.spyOn(api.llm, "models").mockResolvedValue(models)
  vi.spyOn(api.llm, "roles").mockResolvedValue(roles)
  vi.spyOn(api.llm, "usage").mockResolvedValue(usage)
})

describe("LLM page (Cammut kit)", () => {
  it("renders providers, models, roles and usage across tabs without native selects", async () => {
    const user = userEvent.setup()
    const { container } = render(<LLM />)
    expect(await screen.findByText("https://api.generalcompute.com/v1")).toBeInTheDocument()
    expect(container.querySelector("select")).toBeNull()

    await user.click(screen.getByRole("tab", { name: "Models" }))
    expect(await screen.findByText("gc/minimax-m2.7")).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Price of gc/minimax-m2.7" })).toHaveTextContent("Unknown")

    await user.click(screen.getByRole("tab", { name: "Roles" }))
    expect(await screen.findByText("hindsight-retain")).toBeInTheDocument()

    await user.click(screen.getByRole("tab", { name: "Usage" }))
    expect(await screen.findByText("1200 / 300")).toBeInTheDocument()
  })

  it("adds a provider via Pick preset, requires host confirmation, and clears the key on error", async () => {
    const user = userEvent.setup()
    const add = vi.spyOn(api.llm, "addProvider").mockRejectedValueOnce(new ApiError(400, "wrong key")).mockResolvedValueOnce(providers[0])
    render(<LLM />)
    await screen.findByText("https://api.generalcompute.com/v1")

    await user.click(screen.getByRole("button", { name: /Add provider/i }))
    const dlg = screen.getByRole("dialog")
    await user.click(within(dlg).getByRole("combobox", { name: "Preset" }))
    await user.click(within(dlg).getByRole("option", { name: "NVIDIA NIM" }))
    const keyInput = within(dlg).getByLabelText("API key")
    await user.type(keyInput, "nvapi-SECRET-KEY-123")
    await user.click(within(dlg).getByRole("button", { name: "Add provider" }))
    expect(await within(dlg).findByText(/Type the host integrate.api.nvidia.com exactly/)).toBeInTheDocument()
    expect(add).not.toHaveBeenCalled()

    await user.type(within(dlg).getByLabelText("Type integrate.api.nvidia.com to confirm"), "integrate.api.nvidia.com")
    await user.click(within(dlg).getByRole("button", { name: "Add provider" }))
    await waitFor(() => expect(add).toHaveBeenCalledTimes(1))
    expect((within(dlg).getByLabelText("API key") as HTMLInputElement).value).toBe("")
    expect(await within(dlg).findByText(/wrong key/)).toBeInTheDocument()

    await user.type(within(dlg).getByLabelText("API key"), "nvapi-SECRET-KEY-123")
    await user.click(within(dlg).getByRole("button", { name: "Add provider" }))
    await waitFor(() => expect(add).toHaveBeenCalledTimes(2))
    expect(add).toHaveBeenLastCalledWith(
      expect.objectContaining({
        id: "nvidia-nim",
        base_url: "https://integrate.api.nvidia.com/v1",
        confirm_host: "integrate.api.nvidia.com",
        key: "nvapi-SECRET-KEY-123",
      }),
    )
  })

  it("auto-enables allow_private when selecting the agy preset", async () => {
    const user = userEvent.setup()
    render(<LLM />)
    await screen.findByText("https://api.generalcompute.com/v1")

    await user.click(screen.getByRole("button", { name: /Add provider/i }))
    await user.click(screen.getByRole("combobox", { name: "Preset" }))
    await user.click(screen.getByRole("option", { name: /Antigravity CLI bridge/i }))
    const priv = screen.getByLabelText(/Allow a private address/i) as HTMLInputElement
    expect(priv.checked).toBe(true)
    expect((screen.getByLabelText("Base URL") as HTMLInputElement).value).toBe("http://172.18.0.1:18889/v1")
  })

  it("edits provider limits and discovers models from the row menu", async () => {
    const user = userEvent.setup()
    const patch = vi.spyOn(api.llm, "patchProvider").mockResolvedValue(undefined)
    const disc = vi.spyOn(api.llm, "discover").mockResolvedValue({ found: 5, added: 3, skipped: 2, truncated: false, error: "" })
    render(<LLM />)
    await screen.findByText("https://api.generalcompute.com/v1")

    await user.click(screen.getByRole("button", { name: "More actions for gc" }))
    await user.click(screen.getByRole("menuitem", { name: "Discover models" }))
    expect(await screen.findByText(/found 5, added 3 disabled models/)).toBeInTheDocument()
    expect(disc).toHaveBeenCalledWith("gc")

    await user.click(screen.getByRole("button", { name: "More actions for gc" }))
    await user.click(screen.getByRole("menuitem", { name: "Edit limits" }))
    const rpm = screen.getByLabelText("Requests per minute")
    await user.clear(rpm)
    await user.type(rpm, "45")
    await user.click(screen.getByRole("button", { name: "Save limits" }))
    await waitFor(() => expect(patch).toHaveBeenCalledWith("gc", { rpm: 45, max_concurrent: 4 }))
  })

  it("tests, qualifies, and prices a model from the Models tab", async () => {
    const user = userEvent.setup()
    vi.spyOn(api.llm, "test").mockResolvedValue({ ok: true, ms: 180, provider: "gc", model: "minimax-m2.7", tokens_in: 5, tokens_out: 2, error: "" })
    vi.spyOn(api.llm, "qualify").mockResolvedValue({ state: "running" })
    vi.spyOn(api.llm, "qualifyState").mockResolvedValue({
      state: "done",
      results: [
        { capability: "plain", pass: true, detail: "ok", ms: 100 },
        { capability: "json_schema", pass: false, detail: "invalid json", ms: 150 },
      ],
    })
    const patch = vi.spyOn(api.llm, "patchModel").mockResolvedValue(undefined)

    render(<LLM />)
    await screen.findByText("https://api.generalcompute.com/v1")
    await user.click(screen.getByRole("tab", { name: "Models" }))
    await screen.findByText("gc/minimax-m2.7")

    await user.click(screen.getByRole("button", { name: "More actions for gc/minimax-m2.7" }))
    await user.click(screen.getByRole("menuitem", { name: "Test call" }))
    expect(await screen.findByText(/ok in 180 ms/)).toBeInTheDocument()

    await user.click(screen.getByRole("button", { name: "More actions for gc/minimax-m2.7" }))
    await user.click(screen.getByRole("menuitem", { name: "Qualify" }))
    expect(await screen.findByText("PASS plain")).toBeInTheDocument()
    expect(screen.getByText("FAIL json_schema")).toBeInTheDocument()

    await user.click(screen.getByRole("button", { name: "Price of gc/minimax-m2.7" }))
    await user.type(screen.getByLabelText("Input (USD / 1M)"), "0.25")
    await user.type(screen.getByLabelText("Output (USD / 1M)"), "1.0")
    await user.click(screen.getByRole("button", { name: "Save price" }))
    await waitFor(() => expect(patch).toHaveBeenCalledWith("gc", "minimax-m2.7", { price: { in: 0.25, out: 1 } }))
  })

  it("edits a role chain and handles qualification refusal with Use anyway", async () => {
    const user = userEvent.setup()
    const put = vi
      .spyOn(api.llm, "putRole")
      .mockRejectedValueOnce(new ApiError(409, "agy/gemini-3.8-flash-medium is not qualified for hindsight-retain"))
      .mockResolvedValueOnce(undefined)

    render(<LLM />)
    await screen.findByText("https://api.generalcompute.com/v1")
    await user.click(screen.getByRole("tab", { name: "Roles" }))
    await screen.findByText("hindsight-retain")

    await user.type(screen.getByLabelText("Add model to hindsight-retain"), "agy/gemini-3.8-flash-medium")
    await user.click(screen.getByRole("button", { name: "Add" }))
    await user.click(screen.getByRole("button", { name: "Save role" }))
    expect(await screen.findByText(/is not qualified for hindsight-retain/)).toBeInTheDocument()
    expect(put).toHaveBeenCalledWith("hindsight-retain", expect.objectContaining({ force: false, chain: ["gc/minimax-m2.7", "agy/gemini-3.8-flash-medium"] }))

    await user.click(screen.getByRole("button", { name: "Use anyway" }))
    await waitFor(() => expect(put).toHaveBeenLastCalledWith("hindsight-retain", expect.objectContaining({ force: true })))
  })

  it("displays 1M context token windows clearly on the Models tab", async () => {
    vi.spyOn(api.llm, "models").mockResolvedValue([
      {
        provider: "agy",
        model: "gemini-4-neon-high",
        label: "Gemini 4 Neon (High)",
        context: 1_048_576,
        price_in_usd_per_m: 0,
        price_out_usd_per_m: 0,
        enabled: true,
        available: true,
        source: "manual",
        quals: [],
        ready: {},
      },
    ])
    const user = userEvent.setup()
    render(<LLM />)
    await user.click(await screen.findByRole("tab", { name: "Models" }))
    expect(await screen.findByText("agy/gemini-4-neon-high")).toBeInTheDocument()
    expect(screen.getByText("1.05M (1,048,576)")).toBeInTheDocument()
  })

  it("edits per-model settings and promotes a model into a stage role", async () => {
    const user = userEvent.setup()
    const patch = vi.spyOn(api.llm, "patchModel").mockResolvedValue(undefined)
    const promote = vi.spyOn(api.llm, "promoteRole").mockResolvedValue(undefined)

    render(<LLM />)
    await screen.findByText("https://api.generalcompute.com/v1")
    await user.click(screen.getByRole("tab", { name: "Models" }))
    await screen.findByText("gc/minimax-m2.7")

    await user.click(screen.getByRole("button", { name: "More actions for gc/minimax-m2.7" }))
    await user.click(screen.getByRole("menuitem", { name: "Edit settings" }))
    const dlg = screen.getByRole("dialog")
    const labelInput = within(dlg).getByLabelText("Display label")
    await user.clear(labelInput)
    await user.type(labelInput, "MiniMax Audit Fast")
    await user.click(within(dlg).getByRole("button", { name: "1M" }))
    await user.click(within(dlg).getByRole("combobox", { name: "Reasoning effort" }))
    await user.click(within(dlg).getByRole("option", { name: "High" }))
    await user.type(within(dlg).getByLabelText("Temperature (0 to 2)"), "0.15")
    await user.click(within(dlg).getByLabelText(/Compact verbose tool outputs/i))
    await user.click(within(dlg).getByRole("button", { name: "Save settings" }))

    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith(
        "gc",
        "minimax-m2.7",
        expect.objectContaining({
          label: "MiniMax Audit Fast",
          context: 1048576,
          profile: expect.objectContaining({
            reasoning_effort: "high",
            temperature: 0.15,
            compact_tool_output: true,
          }),
        }),
      ),
    )

    await user.click(screen.getByRole("button", { name: "More actions for gc/minimax-m2.7" }))
    await user.click(screen.getByRole("menuitem", { name: "Switch into role" }))
    const promoteDlg = screen.getByRole("dialog")
    await user.click(within(promoteDlg).getByRole("button", { name: "Set as primary" }))
    await waitFor(() => expect(promote).toHaveBeenCalledWith("hindsight-retain", { provider: "gc", model: "minimax-m2.7", force: false }))
  })

  it("checks routing and pings real-time Colab and AgentRun compute balances with multi-region GPU probing", async () => {
    const user = userEvent.setup()
    const previewSpy = vi.spyOn(api.llm, "routePreview").mockResolvedValue({
      stage: "cyber-audit",
      resolved_role: "cyber-audit",
      reason: "deep audit stage",
      est_tokens: 24,
      fallback_roles: ["cyber-audit", "assistant"],
      chain: ["gc/minimax-m2.7"],
      usable: true,
    })
    const colabStatusMock = {
      pool: { total_accounts: 3, online_accounts: 3, total_ccu_balance: 7497.15, total_burn_hourly: 12.35, active_sessions: 1 },
      accounts: [
        {
          id: "acct3",
          label: "Compute-3",
          email: "c3@example.com",
          status: "online" as const,
          ccu_balance: 2497.97,
          burn_rate_hourly: 12.35,
          assignments_count: 1,
          eligible_gpus: ["T4", "L4", "G4", "A100", "H100"],
        },
      ],
      sessions: [
        {
          session: "cyber-compute3",
          account_id: "acct3",
          account: "Compute-3",
          endpoint: "gpu-g4-s-euw4a0-1ava3i2px35k5",
          zone: "europe-west4-a",
          variant: "GPU",
          accelerator: "G4",
          high_mem: false,
          hardware: "G4",
        },
      ],
      regions: [
        { id: "direct", label: "Direct", direct: true },
        { id: "eu-west", label: "Europe West", scheme: "socks5", host: "proxy.eu.example:1080", has_auth: true },
      ],
    }
    const colabPingSpy = vi.spyOn(api.colab, "status").mockResolvedValue(colabStatusMock)
    const arPingSpy = vi.spyOn(api.agentrun, "accounts").mockResolvedValue({
      base_url: "https://api.agentrun.ai/v2",
      accounts: [],
      pool: {
        openai_usd: 45,
        particle_usd: 120,
        groundbox_usd: 80,
        firecrawl_usd: 20,
        cash_usd: 0,
        total_usd: 265,
        active_accounts: 2,
        online_accounts: 2,
        max_accounts: 2,
      },
    })
    const statusMock = {
      config: {
        default_backend: "colab" as const,
        colab_account: "auto",
        colab_region: "auto",
        colab_gpu: "G4",
        colab_high_mem: false,
        colab_session: "",
        parallel_lanes: 4,
        agentrun_account: "auto",
        agentrun_base_url: "https://api.agentrun.ai/v2",
        agentrun_fast_agent: "",
        agentrun_judge_agent: "",
        agentrun_max_cost_usd: 2,
        islo_control_url: "https://api.islo.dev",
        islo_compute_url: "https://ca.compute.islo.dev",
        islo_secret_name: "ISLO_API_KEY",
        islo_image: "python:3.12-slim",
        islo_memory_mb: 2048,
        islo_vcpus: 2,
        islo_internet: false,
        redroom_url: "",
        arc_gateway_url: "",
        arxloit_masking: true,
        compact_max_chars: 4000,
      },
      islo: {
        configured: true,
        secret_name: "ISLO_API_KEY",
        control_url: "https://api.islo.dev",
        compute_url: "https://ca.compute.islo.dev",
        image: "python:3.12-slim",
        internet_enabled: false,
      },
      bridges: {
        arxloit_ready: true,
        dialplans_count: 248,
        bins_count: 45120,
        redroom_url: "",
        arc_gateway_url: "",
      },
      colab: colabStatusMock,
      agentrun_pool: null,
      arc_harness_attach: {
        openai_base_url: "https://cammut.example/v1/llm",
        local_base_url: "http://127.0.0.1:7421/v1/llm",
        anthropic_base_url: "https://cammut.example/v1/llm",
        auto_model: "auto",
        stage_models: ["auto", "role:cyber-audit"],
        required_scopes: ["llm/role/auto", "llm/role/cyber-audit"],
        cordis_snippet: "cammut-router:\n  baseURL: https://cammut.example/v1/llm",
      },
      cohorts: [
        {
          id: "coh-ab12cd",
          target: "audit-target",
          backend: "colab",
          parallel_lanes: 1,
          status: "completed",
          summary: "1/1 parallel colab sandbox lanes succeeded",
          lanes: [
            {
              lane: 1,
              label: "check",
              backend: "colab",
              sandbox_id: "Compute-3:cyber-compute3",
              ok: true,
              exit_code: 0,
              duration_ms: 140,
              compacted_output: "ok",
              raw_sha256: "0123456789abcdef0123456789abcdef",
              raw_bytes: 2,
              anti_cheese_ok: true,
              secrets_redacted: 0,
              pans_masked: 0,
            },
          ],
          gates: [
            { gate: "G0", title: "Dedup", status: "pending" as const, note: "" },
            { gate: "G1", title: "Sandbox", status: "verified" as const, note: "1/1 ok" },
            { gate: "G5", title: "Human", status: "pending" as const, note: "" },
          ],
          anti_cheese_ok: true,
          secrets_redacted: 0,
          pans_masked: 0,
          created_at: "2026-12-08T00:00:00Z",
        },
      ],
    }
    vi.spyOn(api.orchestrator, "status").mockResolvedValue(statusMock)
    const probeSpy = vi.spyOn(api.colab, "probe").mockResolvedValue({
      attempts: [
        {
          account: "Compute-3",
          account_id: "acct3",
          region: "active",
          gpu: "G4",
          ok: true,
          active: true,
          kept: true,
          session: "cyber-compute3",
          zone: "europe-west4-a",
          hardware: "G4",
          duration_ms: 0,
          detail: "Active",
        },
        {
          account: "Compute-1",
          account_id: "acct1",
          region: "eu-west",
          gpu: "G4",
          ok: false,
          duration_ms: 31200,
          detail: "quota or entitlement exceeded: G4 unavailable on Compute-1 (HTTP 503); if this is a newly entitled Colab account, open https://colab.research.google.com/ once in a browser",
        },
      ],
    })
    const gateSpy = vi.spyOn(api.orchestrator, "updateGate").mockResolvedValue(statusMock.cohorts[0])

    const { container } = render(<LLM />)
    await screen.findByText("https://api.generalcompute.com/v1")
    expect(screen.getByText("Model providers, catalog, role chains and daily budgets. Role changes take effect on the next call.")).toBeInTheDocument()

    await user.click(screen.getByRole("tab", { name: "Routing" }))
    expect(await screen.findByText("https://cammut.example/v1/llm")).toBeInTheDocument()
    expect(container.querySelector("select")).toBeNull()

    // Prompt field starts clean and empty (zero hardcoded sample prompts)
    const promptBox = screen.getByLabelText("Prompt") as HTMLTextAreaElement
    expect(promptBox.value).toBe("")
    await user.type(promptBox, "Verify invariant")
    await user.click(screen.getByRole("button", { name: "Check route" }))
    await waitFor(() => expect(previewSpy).toHaveBeenCalledTimes(1))
    expect(await screen.findByText("Stage: cyber-audit")).toBeInTheDocument()

    await user.click(screen.getByRole("tab", { name: "Compute" }))
    await waitFor(() => expect(colabPingSpy).toHaveBeenCalled())
    await waitFor(() => expect(arPingSpy).toHaveBeenCalled())
    expect(await screen.findByText("7497.15 CU (12.35 CU/h)")).toBeInTheDocument()
    expect(screen.getByText("AgentRun $265")).toBeInTheDocument()
    expect(screen.getByText(/europe-west4-a/)).toBeInTheDocument()
    expect(container.querySelector("select")).toBeNull()

    await user.click(screen.getByRole("button", { name: "Probe GPUs" }))
    await waitFor(() => expect(probeSpy).toHaveBeenCalledWith(expect.objectContaining({ gpus: ["G4", "A100", "H100"], keep_first: true })))
    expect(await screen.findByText("No capacity (503)")).toBeInTheDocument()
    expect(screen.queryByText(/newly entitled Colab account/i)).toBeNull()

    await user.click(screen.getByRole("button", { name: "Sign off G5" }))
    await waitFor(() => expect(gateSpy).toHaveBeenCalledWith("coh-ab12cd", expect.objectContaining({ gate: "G5", status: "verified" })))
  })
})
