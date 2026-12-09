import { useCallback, useEffect, useRef, useState, type FormEvent } from "react"
import { Link } from "react-router-dom"
import {
  api,
  ApiError,
  type AgentRunAccount,
  type AgentRunAgent,
  type AgentRunComputersResp,
  type AgentRunDetailResp,
  type AgentRunLookupResp,
  type AgentRunRun,
  type AgentRunWorkflow,
} from "../api"
import { Banner, type BannerStatus } from "../components/Banner"
import { Button, Confirm, CopyField, Dialog, Hint, Menu, Note, PageHead, Pick, Seg, Status, Tag, TextArea, TextInput, type StatusKind } from "../kit"

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")

type KindTab = "all" | "agents" | "runs" | "workflows" | "sandboxes"
const kindTabs: { value: KindTab; label: string }[] = [
  { value: "all", label: "All" },
  { value: "agents", label: "Agents" },
  { value: "runs", label: "Runs" },
  { value: "workflows", label: "Workflows" },
  { value: "sandboxes", label: "Sandboxes" },
]

const statusOptions = [
  { value: "", label: "Any status" },
  { value: "working", label: "Working" },
  { value: "queued", label: "Queued" },
  { value: "input_required", label: "Input required" },
  { value: "paused", label: "Paused" },
  { value: "completed", label: "Completed" },
  { value: "failed", label: "Failed" },
  { value: "cancelled", label: "Cancelled" },
]

function statusKind(s?: string | null): StatusKind {
  const k = String(s ?? "unknown").toLowerCase()
  if (["ok", "online", "completed", "ready"].includes(k)) return "ok"
  if (["working", "queued", "paused", "input_required", "starting"].includes(k)) return "warn"
  if (["disabled", "skipped", "unknown", "unconfigured", "cancelled"].includes(k)) return "idle"
  return "bad"
}

function statusWord(s?: string | null): string {
  const k = String(s ?? "unknown").toLowerCase()
  if (k === "ok") return "Online"
  if (k === "policy_blocked") return "Policy blocked"
  if (k === "input_required") return "Input required"
  return k ? k[0].toUpperCase() + k.slice(1) : "Unknown"
}

function fmtUSD(n?: number | null, digits = 2): string {
  if (n === null || n === undefined || !Number.isFinite(Number(n))) return "n/a"
  return `$${Number(n).toFixed(digits)}`
}

function fmtDuration(ms?: number | null): string {
  if (ms === null || ms === undefined || !Number.isFinite(Number(ms))) return "n/a"
  const n = Number(ms)
  if (n < 1000) return `${Math.round(n)} ms`
  const sec = n / 1000
  if (sec < 60) return `${sec.toFixed(1)} s`
  const min = Math.floor(sec / 60)
  const rem = Math.round(sec % 60)
  return `${min}m ${rem}s`
}

function extractFilePaths(files: unknown): string[] {
  if (!files) return []
  const arr = Array.isArray(files)
    ? files
    : typeof files === "object" && files !== null && Array.isArray((files as { files?: unknown[] }).files)
      ? (files as { files: unknown[] }).files
      : []
  const out: string[] = []
  for (const it of arr) {
    if (typeof it === "string" && it) out.push(it)
    else if (it && typeof it === "object") {
      const p = (it as { path?: string; name?: string }).path || (it as { name?: string }).name
      if (p) out.push(p)
    }
  }
  return out
}

function StartRunDialog({
  agent,
  onClose,
  onStarted,
}: {
  agent: AgentRunAgent | null
  onClose: () => void
  onStarted: (text: string) => void
}) {
  const [prompt, setPrompt] = useState("")
  const [maxCost, setMaxCost] = useState("2.00")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (!agent) {
      setPrompt("")
      setMaxCost("2.00")
      setError("")
    }
  }, [agent])

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!agent) return
    setError("")
    const trimmed = prompt.trim()
    if (!trimmed) return setError("Enter a prompt for the run.")
    let cost: number | undefined
    if (maxCost.trim()) {
      const parsed = Number(maxCost.trim())
      if (!Number.isFinite(parsed) || parsed <= 0 || parsed > 10000) {
        return setError("Max cost must be greater than 0 and at most 10000.")
      }
      cost = parsed
    }
    const agentId = agent.id || agent.agent_id || ""
    setBusy(true)
    try {
      const res = await api.agentrun.startRun({
        account: agent.account,
        agent_id: agentId,
        prompt: trimmed,
        max_cost_usd: cost,
      })
      const runId = String((res.run as { run_id?: string; id?: string })?.run_id || (res.run as { id?: string })?.id || "queued")
      onStarted(`Started run ${runId} on ${agentId} (${res.account}).`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  const agentId = agent ? agent.id || agent.agent_id || "" : ""
  return (
    <Dialog open={agent !== null} title={agent ? `Start run on ${agent.name || agentId}` : "Start run"} onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {agent ? (
          <p className="cm-small cm-muted">
            Account <code className="cm-inl mono">{agent.account}</code>, agent <code className="cm-inl mono">{agentId}</code>
          </p>
        ) : null}
        {error ? <Banner title={error} /> : null}
        <TextArea label="Prompt" value={prompt} onChange={setPrompt} rows={4} placeholder="Describe the task for this agent run..." required />
        <TextInput
          label="Max cost (USD)"
          value={maxCost}
          onChange={setMaxCost}
          mono
          placeholder="2.00"
          line="Leave empty to use the workspace default cap. Minimum $1.00 for effort low."
        />
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Start run
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

function ValidateWorkflowDialog({
  open,
  accounts,
  initialJSON,
  onClose,
}: {
  open: boolean
  accounts: AgentRunAccount[]
  initialJSON: string
  onClose: () => void
}) {
  const active = accounts.filter((a) => a.enabled && a.secret_set)
  const defaultAccountRef = useRef(active[0]?.name || "acct1")
  defaultAccountRef.current = active[0]?.name || "acct1"
  const [account, setAccount] = useState(defaultAccountRef.current)
  const [definition, setDefinition] = useState(initialJSON)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const [result, setResult] = useState<{ valid: boolean; detail: string; error?: string } | null>(null)
  const wasOpen = useRef(false)
  const lastInitial = useRef(initialJSON)

  useEffect(() => {
    const justOpened = open && !wasOpen.current
    const initialChanged = open && initialJSON !== lastInitial.current
    wasOpen.current = open
    lastInitial.current = initialJSON
    if (justOpened || initialChanged) {
      setAccount(defaultAccountRef.current)
      setDefinition(initialJSON || '{\n  "name": "sample-workflow",\n  "steps": []\n}')
      setError("")
      setResult(null)
    }
  }, [open, initialJSON])

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError("")
    setResult(null)
    let parsed: unknown
    try {
      parsed = JSON.parse(definition)
    } catch {
      return setError("Definition must be valid JSON.")
    }
    setBusy(true)
    try {
      const res = await api.agentrun.validateWorkflow({ account, definition: parsed })
      setResult({ valid: res.valid, detail: JSON.stringify(res.validation, null, 2), error: res.error })
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} title="Validate workflow definition" onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {error ? <Banner title={error} /> : null}
        {active.length > 1 ? (
          <Pick label="Account" value={account} onChange={setAccount} options={active.map((a) => ({ value: a.name, label: a.name }))} />
        ) : null}
        <TextArea label="Workflow JSON" value={definition} onChange={setDefinition} rows={7} required />
        {result ? (
          <>
            <Note kind={result.valid ? "ok" : "err"}>
              {result.valid ? "Workflow definition is valid." : result.error || "Workflow validation reported issues."}
            </Note>
            <pre className="cm-code">{result.detail}</pre>
          </>
        ) : null}
        <div className="cm-actions">
          <Button onClick={onClose}>Close</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Validate
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

function RunInspectDialog({
  target,
  onClose,
  onChanged,
}: {
  target: { runId: string; account: string } | null
  onClose: () => void
  onChanged: (text: string) => void
}) {
  const [detail, setDetail] = useState<AgentRunDetailResp | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState("")
  const [reply, setReply] = useState("")
  const [sending, setSending] = useState(false)
  const [filePreview, setFilePreview] = useState<{ path: string; text: string } | null>(null)
  const refreshSeq = useRef(0)
  const fileSeq = useRef(0)
  const detailAbort = useRef<AbortController | null>(null)
  const fileAbort = useRef<AbortController | null>(null)

  const refresh = useCallback(async (runId: string, account: string) => {
    detailAbort.current?.abort()
    const ctrl = new AbortController()
    detailAbort.current = ctrl
    const seq = ++refreshSeq.current
    setLoading(true)
    setError("")
    try {
      const res = await api.agentrun.runDetail(runId, account, ctrl.signal)
      if (seq !== refreshSeq.current) return
      setDetail(res)
    } catch (e) {
      if (e instanceof DOMException && e.name === "AbortError") return
      if (seq !== refreshSeq.current) return
      setError(msg(e))
    } finally {
      if (seq === refreshSeq.current) setLoading(false)
    }
  }, [])

  useEffect(() => {
    refreshSeq.current++
    fileSeq.current++
    detailAbort.current?.abort()
    fileAbort.current?.abort()
    setDetail(null)
    setReply("")
    setError("")
    setFilePreview(null)
    if (!target) return
    void refresh(target.runId, target.account)
    return () => {
      refreshSeq.current++
      fileSeq.current++
      detailAbort.current?.abort()
      fileAbort.current?.abort()
    }
  }, [target, refresh])

  async function sendReply(e: FormEvent) {
    e.preventDefault()
    if (!target || !reply.trim()) return
    setSending(true)
    setError("")
    try {
      await api.agentrun.controlRun(target.runId, { account: target.account, action: "message", content: reply.trim() })
      setReply("")
      await refresh(target.runId, target.account)
    } catch (err) {
      setError(msg(err))
    } finally {
      setSending(false)
    }
  }

  async function cancelHere() {
    if (!target) return
    setSending(true)
    setError("")
    try {
      await api.agentrun.cancelRun(target.runId, target.account)
      onChanged(`Cancelled run ${target.runId}.`)
      await refresh(target.runId, target.account)
    } catch (err) {
      setError(msg(err))
    } finally {
      setSending(false)
    }
  }

  async function openFile(relPath: string) {
    if (!target) return
    fileAbort.current?.abort()
    const ctrl = new AbortController()
    fileAbort.current = ctrl
    const seq = ++fileSeq.current
    setError("")
    try {
      const f = await api.agentrun.runFile(target.runId, relPath, target.account, ctrl.signal)
      if (seq !== fileSeq.current) return
      setFilePreview({ path: f.path, text: f.text })
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return
      if (seq !== fileSeq.current) return
      setError(msg(err))
    }
  }

  const filePaths = extractFilePaths(detail?.files)

  return (
    <Dialog open={target !== null} title={target ? `Run ${target.runId}` : "Run"} onClose={onClose}>
      {target ? (
        <div className="cm-form">
          {error ? <Banner title={error} /> : null}
          {loading && !detail ? <p className="cm-small cm-muted">Loading run details, files, and timeline...</p> : null}
          {filePaths.length > 0 ? (
            <div className="cm-field">
              <span className="lab">Run files</span>
              <div className="cm-chips">
                {filePaths.map((fp) => (
                  <Button key={fp} size="sm" onClick={() => void openFile(fp)}>
                    {fp}
                  </Button>
                ))}
              </div>
            </div>
          ) : null}
          {filePreview ? (
            <div className="cm-field">
              <span className="lab mono">{filePreview.path}</span>
              <pre className="cm-code">{filePreview.text}</pre>
            </div>
          ) : null}
          <form onSubmit={sendReply} className="cm-form">
            <TextInput label="Follow-up message" value={reply} onChange={setReply} placeholder="Send a reply or instruction to this run" />
            <div className="cm-actions split">
              <Button busy={sending} onClick={() => void cancelHere()}>
                Cancel run
              </Button>
              <span className="cm-chips">
                <Button onClick={onClose}>Close</Button>
                <Button type="submit" variant="primary" busy={sending}>
                  Send message
                </Button>
              </span>
            </div>
          </form>
          {detail ? <pre className="cm-code">{JSON.stringify({ run: detail.run, timeline: detail.timeline, files: detail.files }, null, 2)}</pre> : null}
        </div>
      ) : null}
    </Dialog>
  )
}

export function AgentRun() {
  const [query, setQuery] = useState("")
  const [accountFilter, setAccountFilter] = useState("")
  const [statusFilter, setStatusFilter] = useState("")
  const [kind, setKind] = useState<KindTab>("all")
  const [data, setData] = useState<AgentRunLookupResp | null>(null)
  const [computers, setComputers] = useState<AgentRunComputersResp | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const [notice, setNotice] = useState<{ status: BannerStatus; text: string } | null>(null)
  const [startingAgent, setStartingAgent] = useState<AgentRunAgent | null>(null)
  const [inspectTarget, setInspectTarget] = useState<{ runId: string; account: string } | null>(null)
  const [cancelling, setCancelling] = useState<AgentRunRun | null>(null)
  const [cancelBusy, setCancelBusy] = useState(false)
  const [wfOpenKey, setWfOpenKey] = useState("")
  const [validatingDef, setValidatingDef] = useState<string | null>(null)
  const abortRef = useRef<AbortController | null>(null)

  const load = useCallback(async () => {
    abortRef.current?.abort()
    const ctrl = new AbortController()
    abortRef.current = ctrl
    setBusy(true)
    setError("")
    try {
      const [lookupRes, compRes] = await Promise.all([
        api.agentrun.lookup(
          {
            q: query.trim() || undefined,
            account: accountFilter || undefined,
            kind: kind === "all" ? undefined : kind,
            status: statusFilter || undefined,
          },
          ctrl.signal,
        ),
        api.agentrun
          .computers({ account: accountFilter || undefined, q: query.trim() || undefined }, ctrl.signal)
          .catch(() => null),
      ])
      if (abortRef.current !== ctrl) return
      setData(lookupRes)
      setComputers(compRes)
    } catch (e) {
      if (e instanceof DOMException && e.name === "AbortError") return
      if (abortRef.current === ctrl) setError(msg(e))
    } finally {
      if (abortRef.current === ctrl) setBusy(false)
    }
  }, [query, accountFilter, kind, statusFilter])

  useEffect(() => {
    const timer = window.setTimeout(() => {
      void load()
    }, 200)
    return () => {
      window.clearTimeout(timer)
      abortRef.current?.abort()
    }
  }, [load])

  async function confirmCancel() {
    if (!cancelling) return
    setCancelBusy(true)
    setError("")
    try {
      await api.agentrun.cancelRun(cancelling.run_id, cancelling.account)
      setNotice({ status: "success", text: `Cancelled run ${cancelling.run_id}.` })
      setCancelling(null)
      await load()
    } catch (e) {
      setError(msg(e))
      setCancelling(null)
    } finally {
      setCancelBusy(false)
    }
  }

  async function quickControl(r: AgentRunRun, action: "pause" | "resume") {
    setError("")
    try {
      await api.agentrun.controlRun(r.run_id, { account: r.account, action })
      setNotice({ status: "success", text: `Sent ${action} to run ${r.run_id}.` })
      await load()
    } catch (e) {
      setError(msg(e))
    }
  }

  const accounts = data?.accounts ?? []
  const activeAccounts = accounts.filter((a) => a.enabled && a.secret_set && a.status !== "policy_blocked")
  const pool = data?.pool ?? {
    openai_usd: 0,
    particle_usd: 0,
    groundbox_usd: 0,
    firecrawl_usd: 0,
    cash_usd: 0,
    total_usd: 0,
    active_accounts: activeAccounts.length,
    online_accounts: activeAccounts.filter((a) => a.status === "ok").length,
    max_accounts: 5,
  }
  const agents = data?.agents ?? []
  const runs = data?.runs ?? []
  const workflows = data?.workflows ?? []
  const sandboxes = data?.sandboxes ?? computers?.running ?? []
  const providers = computers?.providers ?? []
  const hasActive = activeAccounts.length > 0

  const accountOptions = [
    { value: "", label: `All accounts (${activeAccounts.length} active)` },
    ...accounts.map((a) => ({ value: a.name, label: `${a.name} (${statusWord(a.status)})` })),
  ]

  const showAgents = kind === "all" || kind === "agents"
  const showRuns = kind === "all" || kind === "runs"
  const showWorkflows = kind === "all" || kind === "workflows"
  const showSandboxes = kind === "all" || kind === "sandboxes"

  return (
    <>
      <PageHead
        title="AgentRun"
        line="Multi-account agent runs, workflows, sandboxes and partner credit pools."
        hint="Supports up to five enrolled AgentRun accounts via AGENTRUN_API_KEY through AGENTRUN_API_KEY_5. Secrets stay on the server and are never sent to the browser."
        action={
          <Button onClick={() => void load()} busy={busy}>
            {busy ? "Refreshing" : "Refresh"}
          </Button>
        }
      />

      {error ? <Banner title={error} /> : null}
      {notice ? <Banner status={notice.status} title={notice.text} /> : null}

      <section aria-label="Partner credit pool" className="cm-metrics">
        <div className="cm-metric">
          <span className="k">OpenAI pool</span>
          <span className="v">${pool.openai_usd.toLocaleString("en-US")}</span>
          <span className="s">$500 per active account</span>
        </div>
        <div className="cm-metric">
          <span className="k">Particle-1 pool</span>
          <span className="v">${pool.particle_usd.toLocaleString("en-US")}</span>
          <span className="s">$100 per active account</span>
        </div>
        <div className="cm-metric">
          <span className="k">Groundbox pool</span>
          <span className="v">${pool.groundbox_usd.toLocaleString("en-US")}</span>
          <span className="s">$100 per active account</span>
        </div>
        <div className="cm-metric">
          <span className="k">Firecrawl pool</span>
          <span className="v">${pool.firecrawl_usd.toLocaleString("en-US")}</span>
          <span className="s">$100 per active account</span>
        </div>
        <div className="cm-metric">
          <span className="k">Cash pool</span>
          <span className="v">${pool.cash_usd.toLocaleString("en-US")}</span>
          <span className="s">
            {pool.online_accounts}/{pool.active_accounts} accounts online
          </span>
        </div>
      </section>

      {data !== null && !hasActive ? (
        <section className="cm-card" aria-label="AgentRun setup">
          <div className="cm-cardh">
            <h2>Connect your first AgentRun account</h2>
            <Tag>$810 partner credits per account</Tag>
          </div>
          <div className="cm-body">
            <p className="cm-text">
              Store <code className="cm-inl mono">AGENTRUN_API_KEY</code> (and optionally <code className="cm-inl mono">AGENTRUN_API_KEY_2</code> through <code className="cm-inl mono">AGENTRUN_API_KEY_5</code>) on your Cammut host, or add the AgentRun Cloud server preset on the Servers page.
            </p>
            <CopyField label="Store key on VDS" value="/opt/cammut/deploy/cammut-secret AGENTRUN_API_KEY" />
            <div className="cm-actions split">
              <span className="cm-small cm-muted">Vault secrets must use purpose mcp-upstream-bearer for api.agentrun.ai.</span>
              <Link to="/servers" className="cm-btn primary">
                Open Servers
              </Link>
            </div>
          </div>
        </section>
      ) : null}

      {accounts.length > 0 ? (
        <section className="cm-card" aria-label="Enrolled accounts">
          <div className="cm-cardh">
            <h2>
              Enrolled accounts <Hint label="enrolled accounts" text="Accounts are resolved from vault secrets or environment variables AGENTRUN_API_KEY through AGENTRUN_API_KEY_5." />
            </h2>
            <Tag>${pool.total_usd.toLocaleString("en-US")} combined pool</Tag>
          </div>
          <div className="cm-scroll">
            <table className="cm-tbl" aria-label="Enrolled AgentRun accounts">
              <thead>
                <tr>
                  <th scope="col">Account</th>
                  <th scope="col">Status</th>
                  <th scope="col" className="num">
                    Balance
                  </th>
                  <th scope="col" className="num">
                    Spent
                  </th>
                  <th scope="col">Endpoint</th>
                  <th scope="col">Vault secret</th>
                </tr>
              </thead>
              <tbody>
                {accounts.map((a) => (
                  <tr key={a.name}>
                    <th scope="row" className="name mono" data-l="Account">
                      {a.name}
                    </th>
                    <td data-l="Status">
                      <Status kind={statusKind(a.status)}>{statusWord(a.status)}</Status>
                      {a.error ? (
                        <span className="sub" title={a.error}>
                          {a.error}
                        </span>
                      ) : null}
                    </td>
                    <td className="num mono" data-l="Balance">
                      {fmtUSD(a.balance_usd)}
                    </td>
                    <td className="num mono" data-l="Spent">
                      {fmtUSD(a.spent_usd)}
                    </td>
                    <td className="addrcell" data-l="Endpoint">
                      <span className="addr" title={a.base_url}>
                        {a.base_url}
                      </span>
                    </td>
                    <td data-l="Vault secret">
                      <span className="mono cm-small">{a.secret_name}</span>{" "}
                      <Tag warn={!a.secret_set || a.status === "policy_blocked"}>
                        {a.status === "policy_blocked" ? "policy blocked" : a.secret_set ? "set" : "missing"}
                      </Tag>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ) : null}

      {hasActive ? (
        <>
          <div className="cm-bar">
            <div className="cm-field grow">
              <TextInput
                label="Enterprise lookup"
                value={query}
                onChange={setQuery}
                placeholder="Search agents, runs, workflows, groundbox, models..."
                mono
              />
            </div>
            <Pick label="Account" value={accountFilter} onChange={setAccountFilter} options={accountOptions} />
            <Pick label="Status" value={statusFilter} onChange={setStatusFilter} options={statusOptions} />
            <Button onClick={() => setValidatingDef('{\n  "name": "sample-workflow",\n  "steps": []\n}')}>Validate workflow</Button>
          </div>

          <Seg label="AgentRun views" tabs value={kind} onChange={setKind} options={kindTabs} />

          {showAgents ? (
            <section className="cm-card" aria-label="Agents">
              <div className="cm-cardh">
                <h2>
                  Agents <Tag>{agents.length}</Tag>
                </h2>
              </div>
              <div className="cm-scroll">
                <table className="cm-tbl" aria-label="AgentRun agents">
                  <thead>
                    <tr>
                      <th scope="col">Agent</th>
                      <th scope="col">Account</th>
                      <th scope="col">Harness</th>
                      <th scope="col">Model</th>
                      <th scope="col" className="r">
                        <span className="cm-sr">Actions</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {agents.map((ag) => {
                      const aid = ag.id || ag.agent_id || ""
                      return (
                        <tr key={`${ag.account}:${aid}`}>
                          <th scope="row" className="wide" data-l="Agent">
                            <span className="name">{ag.name || aid}</span>
                            <span className="sub mono">{aid}</span>
                          </th>
                          <td className="mono" data-l="Account">
                            {ag.account}
                          </td>
                          <td className="mono" data-l="Harness">
                            {ag.harness || "default"}
                          </td>
                          <td className="mono" data-l="Model">
                            {ag.model || "default"}
                          </td>
                          <td className="r">
                            <Button size="sm" variant="primary" onClick={() => setStartingAgent(ag)}>
                              Start run
                            </Button>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
              {agents.length === 0 ? <p className="cm-empty">No agents matched the current filter.</p> : null}
            </section>
          ) : null}

          {showRuns ? (
            <section className="cm-card" aria-label="Runs">
              <div className="cm-cardh">
                <h2>
                  Runs <Tag>{runs.length}</Tag>
                </h2>
              </div>
              <div className="cm-scroll">
                <table className="cm-tbl" aria-label="AgentRun runs">
                  <thead>
                    <tr>
                      <th scope="col">Run</th>
                      <th scope="col">Account</th>
                      <th scope="col">Agent</th>
                      <th scope="col">Kind</th>
                      <th scope="col">Status</th>
                      <th scope="col" className="num">
                        Cost
                      </th>
                      <th scope="col" className="num">
                        Duration
                      </th>
                      <th scope="col" className="r">
                        <span className="cm-sr">Actions</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {runs.map((r) => (
                      <tr key={`${r.account}:${r.run_id}`}>
                        <th scope="row" className="name mono" data-l="Run">
                          {r.run_id}
                        </th>
                        <td className="mono" data-l="Account">
                          {r.account}
                        </td>
                        <td className="mono" data-l="Agent">
                          {r.agent_id}
                        </td>
                        <td data-l="Kind">
                          <Tag>{r.kind || "agentic"}</Tag>
                        </td>
                        <td data-l="Status">
                          <Status kind={statusKind(r.status)}>{statusWord(r.status)}</Status>
                        </td>
                        <td className="num mono" data-l="Cost">
                          {fmtUSD(r.cost_usd, 4)}
                        </td>
                        <td className="num mono" data-l="Duration">
                          {fmtDuration(r.duration_ms)}
                        </td>
                        <td className="r">
                          <Button size="sm" onClick={() => setInspectTarget({ runId: r.run_id, account: r.account })}>
                            Inspect
                          </Button>
                          <Menu
                            name={r.run_id}
                            items={[
                              { label: "Pause", onSelect: () => void quickControl(r, "pause") },
                              { label: "Resume", onSelect: () => void quickControl(r, "resume") },
                              { label: "Cancel run", onSelect: () => setCancelling(r) },
                            ]}
                          />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {runs.length === 0 ? <p className="cm-empty">No runs matched the current filter.</p> : null}
            </section>
          ) : null}

          {showWorkflows ? (
            <section className="cm-card" aria-label="Workflows">
              <div className="cm-cardh">
                <h2>
                  Workflows <Tag>{workflows.length}</Tag>
                </h2>
                <Button size="sm" onClick={() => setValidatingDef('{\n  "name": "sample-workflow",\n  "steps": []\n}')}>
                  Validate definition
                </Button>
              </div>
              <div className="cm-scroll">
                <table className="cm-tbl" aria-label="AgentRun workflows">
                  <thead>
                    <tr>
                      <th scope="col">Workflow</th>
                      <th scope="col">Account</th>
                      <th scope="col">Status</th>
                      <th scope="col" className="r">
                        <span className="cm-sr">Actions</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {workflows.map((wf: AgentRunWorkflow) => {
                      const key = `${wf.account}:${wf.id}`
                      const open = wfOpenKey === key
                      return (
                        <tr key={key}>
                          <th scope="row" className="wide" data-l="Workflow">
                            <span className="name">{wf.name || wf.id}</span>
                            <span className="sub mono">{wf.id}</span>
                            {open ? (
                              <pre className="cm-code cm-under">
                                {JSON.stringify(wf.definition ?? wf, null, 2)}
                              </pre>
                            ) : null}
                          </th>
                          <td className="mono" data-l="Account">
                            {wf.account}
                          </td>
                          <td data-l="Status">
                            <Status kind={statusKind(wf.status)}>{statusWord(wf.status)}</Status>
                          </td>
                          <td className="r">
                            <Button size="sm" aria-expanded={open} onClick={() => setWfOpenKey(open ? "" : key)}>
                              {open ? "Hide" : "Preview"}
                            </Button>{" "}
                            <Button
                              size="sm"
                              onClick={() => setValidatingDef(JSON.stringify(wf.definition ?? { name: wf.name || wf.id }, null, 2))}
                            >
                              Validate
                            </Button>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
              {workflows.length === 0 ? <p className="cm-empty">No workflows matched the current filter.</p> : null}
            </section>
          ) : null}

          {showSandboxes ? (
            <section className="cm-card" aria-label="Sandboxes and computers">
              <div className="cm-cardh">
                <h2>
                  Sandboxes and computers <Tag>{sandboxes.length} active</Tag>
                </h2>
              </div>
              {providers.length > 0 ? (
                <div className="cm-body">
                  <div className="cm-metrics" aria-label="Compute providers">
                    {providers.map((p) => (
                      <div key={p.id} className="cm-metric">
                        <span className="k">
                          {p.label} ({p.kind})
                        </span>
                        <Status kind={statusKind(p.status)}>{statusWord(p.status)}</Status>
                        {p.quota_usd > 0 ? <span className="s">${p.quota_usd} partner quota</span> : null}
                        {p.reason ? <span className="s">{p.reason}</span> : null}
                      </div>
                    ))}
                  </div>
                </div>
              ) : null}
              <div className="cm-scroll">
                <table className="cm-tbl" aria-label="Running sandboxes">
                  <thead>
                    <tr>
                      <th scope="col">Run</th>
                      <th scope="col">Account</th>
                      <th scope="col">Kind</th>
                      <th scope="col">Provider</th>
                      <th scope="col">State</th>
                      <th scope="col" className="r">
                        <span className="cm-sr">Actions</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {sandboxes.map((s) => (
                      <tr key={`${s.account}:${s.run_id}`}>
                        <th scope="row" className="name mono" data-l="Run">
                          {s.run_id}
                        </th>
                        <td className="mono" data-l="Account">
                          {s.account}
                        </td>
                        <td data-l="Kind">
                          <Tag>{s.kind || "unknown"}</Tag>
                        </td>
                        <td className="mono" data-l="Provider">
                          {s.provider || "unknown"}
                        </td>
                        <td data-l="State">
                          <Status kind={statusKind(s.state)}>{statusWord(s.state)}</Status>
                        </td>
                        <td className="r">
                          <Button size="sm" onClick={() => setInspectTarget({ runId: s.run_id, account: s.account })}>
                            Inspect
                          </Button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {sandboxes.length === 0 ? <p className="cm-empty">No running sandboxes or desktops right now.</p> : null}
            </section>
          ) : null}
        </>
      ) : null}

      <StartRunDialog
        agent={startingAgent}
        onClose={() => setStartingAgent(null)}
        onStarted={(text) => {
          setStartingAgent(null)
          setNotice({ status: "success", text })
          void load()
        }}
      />

      <ValidateWorkflowDialog
        open={validatingDef !== null}
        accounts={accounts}
        initialJSON={validatingDef ?? ""}
        onClose={() => setValidatingDef(null)}
      />

      <RunInspectDialog
        target={inspectTarget}
        onClose={() => setInspectTarget(null)}
        onChanged={(text) => {
          setNotice({ status: "success", text })
          void load()
        }}
      />

      <Confirm
        open={cancelling !== null}
        title={cancelling ? `Cancel run ${cancelling.run_id}?` : "Cancel run"}
        body="This stops the running agent and marks the run as cancelled."
        confirmLabel="Cancel run"
        busy={cancelBusy}
        onClose={() => setCancelling(null)}
        onConfirm={() => void confirmCancel()}
      />
    </>
  )
}
