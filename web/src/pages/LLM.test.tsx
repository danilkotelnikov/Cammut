import { render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { beforeEach, describe, expect, it, vi } from "vitest"

vi.mock("../api", async (orig) => {
  const real = await orig<typeof import("../api")>()
  return {
    ...real,
    api: {
      ...real.api,
      llm: {
        presets: vi.fn(),
        providers: vi.fn(),
        addProvider: vi.fn(),
        patchProvider: vi.fn(),
        removeProvider: vi.fn(),
        discover: vi.fn(),
        models: vi.fn(),
        addModel: vi.fn(),
        patchModel: vi.fn(),
        roles: vi.fn(),
        putRole: vi.fn(),
        removeRole: vi.fn(),
        test: vi.fn(),
        qualify: vi.fn(),
        qualifyState: vi.fn(),
        usage: vi.fn(),
      },
    },
  }
})

import { api, ApiError, type LLMModel, type LLMProvider, type LLMRole, type LLMUsage } from "../api"
import { LLM } from "./LLM"

const SECRET = "nvapi-TOP-SECRET-1234"

const provider = (over: Partial<LLMProvider> = {}): LLMProvider => ({
  id: "nvidia-nim",
  label: "NVIDIA NIM",
  kind: "openai",
  preset: "nvidia-nim",
  base_url: "https://integrate.api.nvidia.com/v1",
  host: "integrate.api.nvidia.com",
  secret_name: "NVIDIA_API_KEY",
  secret_set: true,
  key_policy_ok: true,
  enabled: true,
  allow_private: false,
  rpm: 30,
  max_concurrent: 2,
  profile: {},
  models: 2,
  models_enabled: 1,
  ...over,
})

const model = (over: Partial<LLMModel> = {}): LLMModel => ({
  provider: "nvidia-nim",
  model: "meta/llama-3.3-70b-instruct",
  label: "",
  context: 0,
  price_in_usd_per_m: null,
  price_out_usd_per_m: null,
  enabled: true,
  available: true,
  source: "discovered",
  quals: [{ capability: "plain_chat", pass: true, detail: "ok", at: "2026-10-17T10:00:00Z" }],
  ready: { "hindsight-retain": false, "hindsight-reflect": false, "hindsight-consolidate": false },
  ...over,
})

const role = (over: Partial<LLMRole> = {}): LLMRole => ({
  role: "hindsight-retain",
  chain: ["gc/minimax-m2.7"],
  max_concurrent: 2,
  rpm: 60,
  daily_budget_usd: 3,
  default_max_tokens: 8192,
  max_output_tokens: 16384,
  replay: false,
  spent_today_usd: 0.25,
  reserved_usd: 0,
  needs: ["plain_chat", "json_schema|json_object"],
  unqualified: [],
  ...over,
})

const usage: LLMUsage = {
  totals: { "hindsight-retain": { calls: 12, ok: 11, tokens_in: 3000, tokens_out: 900, usage_unknown: 1, cost_micro: 1500000 } },
  budgets: { "hindsight-retain": { budget_micro: 3000000, committed_micro: 250000, reserved_micro: 0 } },
  rows: [{ id: 1, ts: "2026-10-17T10:00:00Z", role: "hindsight-retain", provider: "gc", model: "minimax-m2.7", ok: true, outcome: "ok", err_kind: "", ms: 812, translated: false, tokens_in: 10, tokens_out: 4, cost_micro: 30, caller: "x" }],
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.llm.presets).mockResolvedValue([
    { id: "nvidia-nim", label: "NVIDIA NIM (build.nvidia.com)", kind: "openai", base_url: "https://integrate.api.nvidia.com/v1", secret_name: "NVIDIA_API_KEY", key_prefix: "nvapi-", rpm: 30, max_concurrent: 2, notes: "UNVERIFIED free tier" },
    { id: "openai-compatible", label: "Other OpenAI-compatible endpoint", kind: "openai", base_url: "", secret_name: "", key_prefix: "", rpm: 30, max_concurrent: 2, notes: "" },
  ])
  vi.mocked(api.llm.providers).mockResolvedValue([provider()])
  vi.mocked(api.llm.models).mockResolvedValue([model()])
  vi.mocked(api.llm.roles).mockResolvedValue([role()])
  vi.mocked(api.llm.usage).mockResolvedValue(usage)
})

describe("LLM page", () => {
  it("shows providers, models, roles and usage, with unknown prices called unknown", async () => {
    render(<LLM />)
    expect(await screen.findByText("integrate.api.nvidia.com")).toBeInTheDocument()
    expect(screen.getByText("key stored, pinned to host")).toBeInTheDocument()
    expect(screen.getByText("nvidia-nim/meta/llama-3.3-70b-instruct")).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Price of nvidia-nim/meta/llama-3.3-70b-instruct" })).toHaveTextContent("unknown")
    expect(screen.getByText(/PASS plain_chat/)).toBeInTheDocument()
    expect(screen.getByRole("form", { name: "Role hindsight-retain" })).toBeInTheDocument()
    expect(screen.getByText("12")).toBeInTheDocument()
    expect(screen.getByText(/today \$0.25 of \$3/)).toBeInTheDocument()
  })

  it("flags a key that is not allowed for the provider's host", async () => {
    vi.mocked(api.llm.providers).mockResolvedValue([provider({ key_policy_ok: false })])
    render(<LLM />)
    expect(await screen.findByText("key not allowed for this host")).toBeInTheDocument()
  })

  it("adds a provider only after the host is typed, sends the key once and clears the field even when the server refuses", async () => {
    const user = userEvent.setup()
    vi.mocked(api.llm.addProvider).mockRejectedValueOnce(new ApiError(400, "base URL must be https"))
    render(<LLM />)
    await user.click(await screen.findByRole("button", { name: "Add provider" }))
    await user.selectOptions(await screen.findByLabelText("Preset"), "nvidia-nim")
    expect(screen.getByLabelText(/^Base URL/)).toHaveValue("https://integrate.api.nvidia.com/v1")
    expect(screen.getByLabelText("Requests per minute")).toHaveValue("30")
    expect(screen.getByText(/UNVERIFIED free tier/)).toBeInTheDocument()
    const keyBox = screen.getByLabelText(/^API key/)
    expect(keyBox).toHaveAttribute("type", "password")
    await user.type(keyBox, SECRET)
    // without the host typed, nothing is sent
    await user.click(screen.getByRole("button", { name: "Add provider", hidden: false, description: "" }))
    expect(api.llm.addProvider).not.toHaveBeenCalled()
    expect(screen.getByText(/Type the host integrate.api.nvidia.com exactly/)).toBeInTheDocument()
    await user.type(screen.getByLabelText("Type the host to confirm"), "integrate.api.nvidia.com")
    await user.click(screen.getByRole("button", { name: "Add provider" }))
    await waitFor(() => expect(api.llm.addProvider).toHaveBeenCalledTimes(1))
    expect(vi.mocked(api.llm.addProvider).mock.calls[0][0]).toMatchObject({ id: "nvidia-nim", key: SECRET, confirm_host: "integrate.api.nvidia.com", base_url: "https://integrate.api.nvidia.com/v1", rpm: 30, max_concurrent: 2 })
    expect(await screen.findByText(/base URL must be https/)).toBeInTheDocument()
    expect(screen.getByLabelText(/^API key/)).toHaveValue("")
    expect(document.body.innerHTML).not.toContain("TOP-SECRET")
    // retry succeeds
    vi.mocked(api.llm.addProvider).mockResolvedValueOnce(provider())
    await user.type(screen.getByLabelText(/^API key/), SECRET)
    await user.click(screen.getByRole("button", { name: "Add provider" }))
    expect(await screen.findByText(/Provider nvidia-nim added/)).toBeInTheDocument()
    expect(document.body.innerHTML).not.toContain("TOP-SECRET")
  })

  it("edits a role chain in place and sends it as a list, with the numbers; no restart wording needed", async () => {
    const user = userEvent.setup()
    vi.mocked(api.llm.putRole).mockResolvedValue(undefined)
    render(<LLM />)
    const chain = await screen.findByLabelText("Chain for hindsight-retain")
    await user.clear(chain)
    await user.type(chain, "nvidia-nim/meta/llama-3.3-70b-instruct, gc/minimax-m2.7")
    await user.click(screen.getByRole("button", { name: "Save hindsight-retain" }))
    await waitFor(() => expect(api.llm.putRole).toHaveBeenCalled())
    expect(api.llm.putRole).toHaveBeenCalledWith(
      "hindsight-retain",
      expect.objectContaining({ chain: ["nvidia-nim/meta/llama-3.3-70b-instruct", "gc/minimax-m2.7"], max_concurrent: 2, rpm: 60, daily_budget_usd: 3, replay: false }),
    )
    expect(await screen.findByText(/now uses nvidia-nim\/meta\/llama-3.3-70b-instruct → gc\/minimax-m2.7. No restart needed/)).toBeInTheDocument()
    const call = vi.mocked(api.llm.putRole).mock.calls[0][1]
    expect(call.force).toBeUndefined()
  })

  it("shows the qualification refusal and only forces when asked to", async () => {
    const user = userEvent.setup()
    vi.mocked(api.llm.putRole).mockRejectedValueOnce(new ApiError(400, "nvidia-nim/x has not passed qualification for hindsight-retain (missing: plain_chat)"))
    render(<LLM />)
    const chain = await screen.findByLabelText("Chain for hindsight-retain")
    await user.clear(chain)
    await user.type(chain, "nvidia-nim/x")
    await user.click(screen.getByRole("button", { name: "Save hindsight-retain" }))
    expect(await screen.findByText(/has not passed qualification/)).toBeInTheDocument()
    vi.mocked(api.llm.putRole).mockResolvedValueOnce(undefined)
    await user.click(screen.getByLabelText("Use anyway for hindsight-retain"))
    await user.click(screen.getByRole("button", { name: "Save hindsight-retain" }))
    await waitFor(() => expect(api.llm.putRole).toHaveBeenCalledTimes(2))
    expect(vi.mocked(api.llm.putRole).mock.calls[1][1].force).toBe(true)
  })

  it("refuses a blank number instead of silently sending 0 (which would remove the budget cap)", async () => {
    const user = userEvent.setup()
    render(<LLM />)
    const budget = await screen.findByLabelText("Daily budget for hindsight-retain")
    await user.clear(budget)
    await user.click(screen.getByRole("button", { name: "Save hindsight-retain" }))
    expect(await screen.findByText(/Every number must be filled in/)).toBeInTheDocument()
    expect(api.llm.putRole).not.toHaveBeenCalled()
  })

  it("rejects a chain entry without a provider before calling the server", async () => {
    const user = userEvent.setup()
    render(<LLM />)
    const chain = await screen.findByLabelText("Chain for hindsight-retain")
    await user.clear(chain)
    await user.type(chain, "justamodel")
    await user.click(screen.getByRole("button", { name: "Save hindsight-retain" }))
    expect(await screen.findByText(/look like provider\/model/)).toBeInTheDocument()
    expect(api.llm.putRole).not.toHaveBeenCalled()
  })

  it("tests a model, discovers models and shows only fixed results", async () => {
    const user = userEvent.setup()
    vi.mocked(api.llm.test).mockResolvedValue({ ok: true, ms: 412, provider: "nvidia-nim", model: "meta/llama-3.3-70b-instruct", tokens_in: 9, tokens_out: 4, error: "" })
    vi.mocked(api.llm.discover).mockResolvedValue({ found: 3, added: 2, skipped: 0, truncated: false, error: "" })
    render(<LLM />)
    await user.click(await screen.findByRole("button", { name: "Test call" }))
    expect(await screen.findByText(/ok in 412 ms, tokens 9\+4/)).toBeInTheDocument()
    expect(api.llm.test).toHaveBeenCalledWith("nvidia-nim", "meta/llama-3.3-70b-instruct")
    await user.click(screen.getByRole("button", { name: "Discover models" }))
    expect(await screen.findByText(/found 3 models, added 2 as disabled with unknown prices/)).toBeInTheDocument()
    vi.mocked(api.llm.test).mockResolvedValue({ ok: false, ms: 9, provider: "nvidia-nim", model: "m", tokens_in: null, tokens_out: null, error: "the provider rejected the key or does not know the model" })
    await user.click(screen.getByRole("button", { name: "Test call" }))
    expect(await screen.findByText(/rejected the key or does not know the model/)).toBeInTheDocument()
  })

  it("runs qualification and shows pass or fail per capability", async () => {
    const user = userEvent.setup()
    vi.mocked(api.llm.qualify).mockResolvedValue({ state: "running" })
    vi.mocked(api.llm.qualifyState).mockResolvedValue({
      state: "done",
      results: [
        { capability: "json_schema", pass: false, detail: "the answer is not valid JSON for the schema", ms: 900 },
        { capability: "tool_forced", pass: true, detail: "ok", ms: 1200 },
      ],
    })
    render(<LLM />)
    await user.click(await screen.findByRole("button", { name: "Qualify" }))
    expect(await screen.findByText(/FAIL json_schema/)).toBeInTheDocument()
    expect(screen.getByText(/PASS tool_forced/)).toBeInTheDocument()
    expect(api.llm.qualify).toHaveBeenCalledWith("nvidia-nim", "meta/llama-3.3-70b-instruct")
  })

  it("saves a price, keeping empty as unknown", async () => {
    const user = userEvent.setup()
    vi.mocked(api.llm.patchModel).mockResolvedValue(undefined)
    render(<LLM />)
    await user.click(await screen.findByRole("button", { name: /Price of nvidia-nim/ }))
    await user.type(await screen.findByLabelText("Input price"), "0.5")
    await user.click(screen.getByRole("button", { name: "Save price" }))
    expect(await screen.findByText(/Give both prices/)).toBeInTheDocument()
    await user.type(screen.getByLabelText("Output price"), "1.5")
    await user.click(screen.getByRole("button", { name: "Save price" }))
    await waitFor(() => expect(api.llm.patchModel).toHaveBeenCalledWith("nvidia-nim", "meta/llama-3.3-70b-instruct", { price: { in: 0.5, out: 1.5 } }))
  })

  it("edits a provider's limits", async () => {
    const user = userEvent.setup()
    vi.mocked(api.llm.patchProvider).mockResolvedValue(undefined)
    render(<LLM />)
    const rpm = await screen.findByLabelText("Requests per minute for provider nvidia-nim")
    await user.clear(rpm)
    await user.type(rpm, "20")
    await user.click(screen.getByRole("button", { name: "Save limits" }))
    await waitFor(() => expect(api.llm.patchProvider).toHaveBeenCalledWith("nvidia-nim", { rpm: 20, max_concurrent: 2 }))
  })

  it("explains a refused provider removal", async () => {
    const user = userEvent.setup()
    vi.mocked(api.llm.removeProvider).mockRejectedValue(new ApiError(400, 'provider "nvidia-nim" is in the chain of role "hindsight-retain"'))
    render(<LLM />)
    await user.click(await screen.findByRole("button", { name: "Remove" }))
    const dlg = await screen.findByRole("dialog")
    await user.click(within(dlg).getByRole("button", { name: "Remove" }))
    expect(await screen.findByText(/is in the chain of role/)).toBeInTheDocument()
  })
})
