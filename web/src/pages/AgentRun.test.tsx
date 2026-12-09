import { act, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router-dom"
import { beforeEach, describe, expect, it, vi } from "vitest"
import {
  api,
  type AgentRunComputersResp,
  type AgentRunDetailResp,
  type AgentRunLookupResp,
} from "../api"
import { AgentRun } from "./AgentRun"

const lookupData: AgentRunLookupResp = {
  accounts: [
    {
      name: "acct1",
      base_url: "https://api.agentrun.ai/v2",
      secret_name: "AGENTRUN_API_KEY",
      secret_set: true,
      enabled: true,
      status: "ok",
      partner_quotas: { openai_usd: 500, particle_usd: 100, groundbox_usd: 100, firecrawl_usd: 100, cash_usd: 10 },
      balance_usd: 8.76,
      spent_usd: 1.24,
    },
    {
      name: "acct2",
      base_url: "https://api.agentrun.ai/v2",
      secret_name: "AGENTRUN_API_KEY_2",
      secret_set: true,
      enabled: true,
      status: "ok",
      partner_quotas: { openai_usd: 500, particle_usd: 100, groundbox_usd: 100, firecrawl_usd: 100, cash_usd: 10 },
      balance_usd: 10.0,
      spent_usd: 0,
    },
  ],
  pool: {
    openai_usd: 1000,
    particle_usd: 200,
    groundbox_usd: 200,
    firecrawl_usd: 200,
    cash_usd: 20,
    total_usd: 1620,
    active_accounts: 2,
    online_accounts: 2,
    max_accounts: 5,
  },
  agents: [
    { id: "w90cd-cammut-ru-narrator", agent_id: "w90cd-cammut-ru-narrator", name: "Code Agent", account: "acct1", harness: "pi", model: "gpt-5" },
    { id: "w90cd-web-agent", agent_id: "w90cd-web-agent", name: "Web Agent", account: "acct2", harness: "browser", model: "gpt-5-mini" },
  ],
  runs: [
    { run_id: "run-101", agent_id: "w90cd-cammut-ru-narrator", account: "acct1", kind: "agentic", status: "working", cost_usd: 0.1234, duration_ms: 4200 },
    { run_id: "run-102", agent_id: "w90cd-web-agent", account: "acct2", kind: "agentic", status: "completed", cost_usd: 0.05, duration_ms: 1500 },
  ],
  workflows: [
    {
      id: "w90cd-bio-wf",
      name: "Bio Pipeline",
      account: "acct1",
      kind: "workflow",
      status: "ready",
      definition: { start: "fetch", steps: { fetch: { kind: "agent" } } },
    },
  ],
  sandboxes: [
    { run_id: "run-101", agent_id: "w90cd-cammut-ru-narrator", account: "acct1", kind: "desktop", provider: "groundbox", state: "ready" },
  ],
}

const computersData: AgentRunComputersResp = {
  running: [{ run_id: "run-101", agent_id: "w90cd-cammut-ru-narrator", account: "acct1", kind: "desktop", provider: "groundbox", state: "ready" }],
  catalog: [],
  providers: [
    { id: "groundbox", label: "Groundbox", kind: "sandbox", status: "ready", quota_usd: 200 },
    { id: "daytona", label: "Daytona", kind: "sandbox", status: "unavailable", quota_usd: 0, reason: "quota exhausted" },
    { id: "render", label: "Render", kind: "service", status: "unknown", quota_usd: 0 },
    { id: "browserbase", label: "Browserbase", kind: "browser", status: "ready", quota_usd: 0 },
  ],
}

function renderPage() {
  return render(
    <MemoryRouter>
      <AgentRun />
    </MemoryRouter>,
  )
}

beforeEach(() => {
  vi.restoreAllMocks()
  vi.spyOn(api.agentrun, "lookup").mockResolvedValue(lookupData)
  vi.spyOn(api.agentrun, "computers").mockResolvedValue(computersData)
})

describe("AgentRun page (Cammut kit)", () => {
  it("renders partner credit pool totals, live account usage, agents, runs, workflows, and honest provider statuses without native selects", async () => {
    const { container } = renderPage()
    expect(await screen.findByText("Code Agent")).toBeInTheDocument()
    expect(container.querySelector("select")).toBeNull()
    expect(document.body.textContent).not.toContain(String.fromCharCode(0xb7))

    const pool = screen.getByLabelText("Partner credit pool")
    expect(pool).toHaveTextContent("$1,000")
    expect(pool).toHaveTextContent("$200")
    expect(pool).toHaveTextContent("$20")
    expect(pool).toHaveTextContent("2/2 accounts online")

    const acctsTable = screen.getByLabelText("Enrolled AgentRun accounts")
    expect(acctsTable).toHaveTextContent("$8.76")
    expect(acctsTable).toHaveTextContent("$1.24")

    expect(screen.getByText("Bio Pipeline")).toBeInTheDocument()
    const provGrid = screen.getByLabelText("Compute providers")
    expect(provGrid).toHaveTextContent("Groundbox (sandbox)")
    expect(provGrid).toHaveTextContent("Daytona (sandbox)")
    expect(provGrid).toHaveTextContent("quota exhausted")
    expect(provGrid).toHaveTextContent("Render (service)")
    expect(provGrid).toHaveTextContent("Unknown")
    expect(provGrid).toHaveTextContent("Browserbase (browser)")
  })

  it("shows a guided setup card with cammut-secret command when no AGENTRUN_API_KEY is vaulted", async () => {
    vi.spyOn(api.agentrun, "lookup").mockResolvedValue({
      accounts: [
        {
          name: "acct1",
          base_url: "https://api.agentrun.ai/v2",
          secret_name: "AGENTRUN_API_KEY",
          secret_set: false,
          enabled: false,
          status: "disabled",
          partner_quotas: { openai_usd: 0, particle_usd: 0, groundbox_usd: 0, firecrawl_usd: 0, cash_usd: 0 },
          balance_usd: null,
          spent_usd: null,
        },
      ],
      pool: { openai_usd: 0, particle_usd: 0, groundbox_usd: 0, firecrawl_usd: 0, cash_usd: 0, total_usd: 0, active_accounts: 0, online_accounts: 0, max_accounts: 5 },
      agents: [],
      runs: [],
      workflows: [],
      sandboxes: [],
    })
    renderPage()
    const setup = await screen.findByLabelText("AgentRun setup")
    expect(setup).toHaveTextContent("/opt/cammut/deploy/cammut-secret AGENTRUN_API_KEY")
    expect(within(setup).getByRole("link", { name: "Open Servers" })).toHaveAttribute("href", "/servers")
  })

  it("filters lookup by kind tab, account pick, status pick, and query", async () => {
    const user = userEvent.setup()
    renderPage()
    await screen.findByText("Code Agent")

    await user.click(screen.getByRole("tab", { name: "Runs" }))
    await waitFor(() => expect(api.agentrun.lookup).toHaveBeenLastCalledWith(expect.objectContaining({ kind: "runs" }), expect.anything()))

    await user.click(screen.getByRole("combobox", { name: "Account" }))
    await user.click(screen.getByRole("option", { name: /acct2/ }))
    await waitFor(() => expect(api.agentrun.lookup).toHaveBeenLastCalledWith(expect.objectContaining({ account: "acct2", kind: "runs" }), expect.anything()))

    await user.click(screen.getByRole("combobox", { name: "Status" }))
    await user.click(screen.getByRole("option", { name: "Working" }))
    await waitFor(() => expect(api.agentrun.lookup).toHaveBeenLastCalledWith(expect.objectContaining({ status: "working" }), expect.anything()))
  })

  it("rejects max_cost_usd <= 0 in Start run dialog and submits valid runs", async () => {
    const start = vi.spyOn(api.agentrun, "startRun").mockResolvedValue({ account: "acct1", run: { run_id: "run-999", status: "queued" } })
    const user = userEvent.setup()
    renderPage()
    await screen.findByText("Code Agent")

    const agentsSection = screen.getByLabelText("Agents")
    await user.click(within(agentsSection).getAllByRole("button", { name: "Start run" })[0])
    const dlg = screen.getByRole("dialog", { name: "Start run on Code Agent" })
    expect(dlg).toHaveTextContent(/Minimum \$1\.00 for effort low/i)

    await user.type(within(dlg).getByLabelText("Prompt"), "Verify test suite")
    const costInput = within(dlg).getByLabelText("Max cost (USD)")
    await user.clear(costInput)
    await user.type(costInput, "0")
    await user.click(within(dlg).getByRole("button", { name: "Start run" }))
    expect(await within(dlg).findByText(/greater than 0/i)).toBeInTheDocument()
    expect(start).not.toHaveBeenCalled()

    await user.clear(costInput)
    await user.type(costInput, "2.50")
    await user.click(within(dlg).getByRole("button", { name: "Start run" }))

    await waitFor(() =>
      expect(start).toHaveBeenCalledWith({
        account: "acct1",
        agent_id: "w90cd-cammut-ru-narrator",
        prompt: "Verify test suite",
        max_cost_usd: 2.5,
      }),
    )
    expect(await screen.findByText(/Started run run-999/)).toBeInTheDocument()
  })

  it("inspects a run, ignores stale responses on target switch, reads a file, sends a message, and cancels via confirmation", async () => {
    let resolveSlow!: (v: AgentRunDetailResp) => void
    vi.spyOn(api.agentrun, "runDetail").mockImplementation((id) => {
      if (id === "run-101") {
        return new Promise<AgentRunDetailResp>((res) => {
          resolveSlow = res
        })
      }
      return Promise.resolve({
        account: "acct2",
        run: { run_id: "run-102", status: "completed" },
        files: { files: [{ path: "reports/out.txt" }] },
        timeline: { events: [{ type: "finished" }] },
      })
    })
    const readFile = vi.spyOn(api.agentrun, "runFile").mockResolvedValue({
      account: "acct2",
      path: "reports/out.txt",
      content_type: "text/plain",
      size_bytes: 12,
      text: "build green!",
    })
    const ctrl = vi.spyOn(api.agentrun, "controlRun").mockResolvedValue({ ok: true, account: "acct2", action: "message", result: {} })
    const cancel = vi.spyOn(api.agentrun, "cancelRun").mockResolvedValue({ ok: true, account: "acct1", result: {} })

    const user = userEvent.setup()
    renderPage()
    await screen.findByText("Code Agent")

    const runsSection = screen.getByLabelText("Runs")
    const inspectBtns = within(runsSection).getAllByRole("button", { name: "Inspect" })
    // Open run-101 (slow), close, then open run-102 (fast), then resolve stale run-101
    await user.click(inspectBtns[0])
    const dlg1 = await screen.findByRole("dialog", { name: "Run run-101" })
    await user.click(within(dlg1).getByRole("button", { name: "Close" }))

    await user.click(inspectBtns[1])
    const dlg2 = await screen.findByRole("dialog", { name: "Run run-102" })
    await within(dlg2).findByRole("button", { name: "reports/out.txt" })

    await act(async () => {
      resolveSlow({
        account: "acct1",
        run: { run_id: "run-101", status: "STALE_SHOULD_NOT_APPEAR" },
        files: { files: [] },
        timeline: null,
      })
    })
    expect(dlg2).not.toHaveTextContent("STALE_SHOULD_NOT_APPEAR")

    await user.click(within(dlg2).getByRole("button", { name: "reports/out.txt" }))
    expect(await within(dlg2).findByText("build green!")).toBeInTheDocument()
    expect(readFile).toHaveBeenCalledWith("run-102", "reports/out.txt", "acct2", expect.anything())

    await user.type(within(dlg2).getByLabelText("Follow-up message"), "Proceed")
    await user.click(within(dlg2).getByRole("button", { name: "Send message" }))
    await waitFor(() => expect(ctrl).toHaveBeenCalledWith("run-102", { account: "acct2", action: "message", content: "Proceed" }))

    await user.click(within(dlg2).getByRole("button", { name: "Close" }))
    await user.click(within(runsSection).getByRole("button", { name: "More actions for run-101" }))
    await user.click(screen.getByRole("menuitem", { name: "Cancel run" }))
    const confirmDlg = await screen.findByRole("dialog", { name: "Cancel run run-101?" })
    expect(cancel).not.toHaveBeenCalled()
    await user.click(within(confirmDlg).getByRole("button", { name: "Cancel run" }))
    await waitFor(() => expect(cancel).toHaveBeenCalledWith("run-101", "acct1"))
  })

  it("previews workflows, shows error banner on ok=false validation, and preserves edits across parent refresh", async () => {
    const val = vi
      .spyOn(api.agentrun, "validateWorkflow")
      .mockResolvedValueOnce({
        account: "acct1",
        valid: false,
        status: 200,
        validation: { ok: false, issues: [{ path: "steps", code: "empty", message: "steps required" }], warnings: [] },
      })
      .mockResolvedValueOnce({
        account: "acct1",
        valid: true,
        status: 200,
        validation: { ok: true, issues: [], warnings: [] },
      })
    const user = userEvent.setup()
    renderPage()
    await screen.findByText("Bio Pipeline")

    const wfSection = screen.getByLabelText("Workflows")
    await user.click(within(wfSection).getByRole("button", { name: "Preview" }))
    expect(within(wfSection).getByText(/"start"/)).toBeInTheDocument()

    await user.click(within(wfSection).getByRole("button", { name: "Validate" }))
    const dlg = await screen.findByRole("dialog", { name: "Validate workflow definition" })
    await user.click(within(dlg).getByRole("button", { name: "Validate" }))
    await waitFor(() =>
      expect(val).toHaveBeenCalledWith({
        account: "acct1",
        definition: { start: "fetch", steps: { fetch: { kind: "agent" } } },
      }),
    )
    expect(await within(dlg).findByText("Workflow validation reported issues.")).toBeInTheDocument()
    expect(within(dlg).getByText(/steps required/)).toBeInTheDocument()

    // Edit text and trigger a parent Refresh while dialog stays open: edits and result must NOT be wiped!
    const ta = within(dlg).getByLabelText("Workflow JSON") as HTMLTextAreaElement
    await user.clear(ta)
    await user.type(ta, '{{"start":"ok"}')
    // Close not clicked; trigger parent Refresh to re-deliver fresh accounts array
    await user.click(screen.getByRole("button", { name: "Refresh" }))
    await waitFor(() => expect(api.agentrun.lookup).toHaveBeenCalledTimes(2))
    expect(ta.value).toBe('{"start":"ok"}')
  })
})
