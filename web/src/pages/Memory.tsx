import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react"
import {
  api,
  ApiError,
  type ArchiveAlerts,
  type HindsightBudget,
  type HindsightItem,
  type HindsightRecallResp,
  type HindsightStatus,
  type MemBrief,
  type MemNote,
  type MemProject,
  type MemReview,
  type MemStatus,
} from "../api"
import { relativeTime } from "../format"
import { Banner, type BannerStatus } from "../components/Banner"
import { PlusIcon } from "../components/icons"
import { Button, Confirm, Dialog, Hint, Menu, Note, PageHead, Pick, Scopes, Seg, Status, Tag, TextArea, TextInput, type MenuItem } from "../kit"
import { LibraryPanel } from "./LibraryPanel"

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")
const kinds = ["decision", "finding", "codemap", "howto", "error_fix", "task", "state", "preference"]
const kindOptions = [{ value: "", label: "All kinds" }, ...kinds.map((k) => ({ value: k, label: k }))]
const budgetOptions: { value: HindsightBudget; label: string }[] = [
  { value: "low", label: "Low (fast)" },
  { value: "mid", label: "Medium" },
  { value: "high", label: "High (deep)" },
]
const plural = (n: number, one: string, many = one + "s") => `${n} ${n === 1 ? one : many}`
const word = (s: string) => (s ? s[0].toUpperCase() + s.slice(1) : s)

type Tab = "hindsight" | "library" | "notes" | "brief"
const tabs: { value: Tab; label: string }[] = [
  { value: "hindsight", label: "Hindsight" },
  { value: "library", label: "Library-1M & SIM" },
  { value: "notes", label: "Cammut Notes" },
  { value: "brief", label: "Briefs" },
]

function shortDate(raw: string): string {
  if (!raw) return "Unknown"
  if (/^\d{4}-\d{2}-\d{2}/.test(raw)) return raw.slice(0, 10)
  return raw
}

function previewText(text: string, max = 190): string {
  const flat = text.replace(/\s+/g, " ").trim()
  if (flat.length <= max) return flat
  return flat.slice(0, max - 1).trimEnd() + "…"
}

function parseTagInput(raw: string): string[] {
  const out: string[] = []
  for (const part of raw.split(/[,\n]+/)) {
    const t = part.trim()
    if (t && !out.includes(t)) out.push(t)
  }
  return out
}

function StatusCard({ status, alerts }: { status: MemStatus | null; alerts: ArchiveAlerts | null }) {
  const archiveAlert = alerts !== null && (alerts.recipient_changes > 0 || alerts.replica_stale)
  const d = status?.delivery
  return (
    <section className="cm-card" aria-label="Memory status" data-alert={archiveAlert ? "true" : "false"}>
      <div className="cm-rowline">
        <span className="k">Stored</span>
        <span className="v">{status ? `${plural(status.notes, "note")}, ${plural(status.briefs, "brief")}` : "Loading"}</span>
        <span />
      </div>
      {alerts ? (
        <div className="cm-rowline">
          <span className="k">Archive</span>
          <span className="v">
            {plural(alerts.segments, "segment")}, replica checked {alerts.replica_last_run_at ? relativeTime(alerts.replica_last_run_at) : "never"}
          </span>
          <Status kind={archiveAlert ? "bad" : "ok"}>{archiveAlert ? "Needs a look" : "In order"}</Status>
        </div>
      ) : null}
      {d ? (
        <div role="group" aria-label="Delivery">
          <div className="cm-rowline">
            <span className="k">Last brief read</span>
            <span className="v">
              {relativeTime(d.at)}, session {d.last_session || "(no session id)"}, {d.agent}, brief version {d.brief_version}{" "}
              <Hint label="the last brief read" text="The server recorded this brief read before the response finished. The client did not confirm it. Emission, injection and use by the agent stay unknown." />
            </span>
            <span />
          </div>
          <div className="cm-rowline">
            <span className="k">Server recorded</span>
            <span className="v">
              <Scopes list={d.delivered} none="Nothing" /> <span className="cm-muted cm-small">Not recorded:</span> <Scopes list={d.not_delivered} none="none" />
            </span>
            <span />
          </div>
        </div>
      ) : null}
    </section>
  )
}

function HindsightStatusCard({ hs }: { hs: HindsightStatus | null }) {
  const state = !hs ? "idle" : hs.connected ? "ok" : hs.configured ? "bad" : "idle"
  const stateLabel = !hs ? "Checking" : hs.connected ? "Connected" : hs.configured ? "Offline" : "Not configured"
  const sourceLabel = !hs
    ? "Checking Hindsight"
    : hs.source === "mcp"
      ? `MCP upstream (${hs.upstream || "hindsight"})`
      : hs.source === "http"
        ? "Loopback HTTP API"
        : "No Hindsight upstream or HINDSIGHT_URL configured"

  return (
    <section className="cm-card" aria-label="Hindsight status">
      <div className="cm-rowline">
        <span className="k">Hindsight</span>
        <span className="v">{sourceLabel}</span>
        <Status kind={state}>{stateLabel}</Status>
      </div>
      {hs && hs.configured ? (
        <div className="cm-rowline">
          <span className="k">Bank</span>
          <span className="v">
            <span className="mono">{hs.bank_id || "default"}</span>
            {hs.note_count !== null && hs.note_count !== undefined ? ` (${hs.note_count.toLocaleString("en-US")} memories)` : ""}
          </span>
          <span />
        </div>
      ) : null}
      {hs && hs.error ? (
        <div className="cm-rowline">
          <span className="k">Details</span>
          <span className="v cm-err">{hs.error}</span>
          <span />
        </div>
      ) : null}
    </section>
  )
}

function NoteRow({ n, open, onToggle, onRetract, onHistory, onConfirm }: { n: MemNote; open: boolean; onToggle: () => void; onRetract: () => void; onHistory: () => void; onConfirm: () => void }) {
  const items: MenuItem[] = []
  if (n.status === "active" && n.epistemic !== "observed") items.push({ label: "Confirm as observed", onSelect: onConfirm })
  if (n.key) items.push({ label: "History", onSelect: onHistory })
  if (n.status === "active") items.push({ label: "Retract", onSelect: onRetract })
  return (
    <tr>
      <td data-l="Kind">
        <Tag>{n.kind}</Tag>
      </td>
      <th scope="row" className="wide" data-l="Title">
        <span className="name">{n.title}</span>
        {n.key ? <span className="sub mono">{n.key}</span> : null}
        {open ? (
          <>
            <p className="body">{n.body}</p>
            <span className="cm-chips">
              {n.tags.map((t) => (
                <Tag key={t}>{t}</Tag>
              ))}
            </span>
          </>
        ) : null}
      </th>
      <td className="when" data-l="Updated">
        {relativeTime(n.updated_at)}
      </td>
      <td className="nw" data-l="Source">{n.source_agent}</td>
      <td data-l="Status">
        <Status kind={n.status === "active" ? "ok" : "idle"}>{word(n.status)}</Status>
        {n.epistemic !== "observed" ? (
          <>
            <br />
            <Tag className="cm-under" warn={n.epistemic === "speculative"}>
              {n.epistemic}
            </Tag>
          </>
        ) : null}
      </td>
      <td className="r">
        <Button size="sm" aria-expanded={open} aria-label={`${open ? "Hide" : "Show"} ${n.title}`} onClick={onToggle}>
          {open ? "Hide" : "Show"}
        </Button>
        {items.length > 0 ? <Menu name={n.title} items={items} /> : null}
      </td>
    </tr>
  )
}

function HindsightRow({
  item,
  open,
  copied,
  onToggle,
  onCopy,
}: {
  item: HindsightItem
  open: boolean
  copied: boolean
  onToggle: () => void
  onCopy: () => void
}) {
  return (
    <tr>
      <td data-l="Type">
        <Tag>{item.type || "memory"}</Tag>
      </td>
      <th scope="row" className="wide" data-l="Memory">
        {open ? (
          <>
            <p className="body">{item.text}</p>
            {item.context ? <p className="cm-small cm-muted">Context: {item.context}</p> : null}
            <p className="cm-small cm-muted mono">ID: {item.id}</p>
            {item.tags.length > 0 ? (
              <span className="cm-chips cm-under">
                {item.tags.map((t) => (
                  <Tag key={t}>{t}</Tag>
                ))}
              </span>
            ) : null}
          </>
        ) : (
          <>
            <span className="cm-text">{previewText(item.text)}</span>
            {item.tags.length > 0 ? (
              <span className="cm-chips cm-under">
                {item.tags.slice(0, 4).map((t) => (
                  <Tag key={t}>{t}</Tag>
                ))}
                {item.tags.length > 4 ? <span className="cm-small cm-muted">+{item.tags.length - 4} more</span> : null}
              </span>
            ) : null}
          </>
        )}
      </th>
      <td className="when" data-l="Date">
        {shortDate(item.date)}
      </td>
      <td className="num nw" data-l="Match">
        {item.score !== null && item.score !== undefined ? item.score.toFixed(2) : <span className="cm-muted">Recent</span>}
      </td>
      <td className="r">
        <Button size="sm" aria-expanded={open} aria-label={`${open ? "Hide" : "Show"} memory ${item.id}`} onClick={onToggle}>
          {open ? "Hide" : "Show"}
        </Button>{" "}
        <Button size="sm" aria-label={`Copy memory ${item.id}`} onClick={onCopy}>
          {copied ? "Copied" : "Copy"}
        </Button>
      </td>
    </tr>
  )
}

function SaveMemoryDialog({
  open,
  banks,
  defaultBank,
  onClose,
  onSaved,
}: {
  open: boolean
  banks: string[]
  defaultBank: string
  onClose: () => void
  onSaved: (message: string) => void
}) {
  const [content, setContent] = useState("")
  const [context, setContext] = useState("cammut-console")
  const [tagsRaw, setTagsRaw] = useState("project:default")
  const [bank, setBank] = useState(defaultBank)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (!open) {
      setContent("")
      setContext("cammut-console")
      setTagsRaw("project:default")
      setBank(defaultBank)
      setError("")
    } else {
      setBank(defaultBank)
    }
  }, [open, defaultBank])

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError("")
    const trimmed = content.trim()
    if (!trimmed) return setError("Enter the verified memory content to save.")
    setBusy(true)
    try {
      const res = await api.memory.hindsightRetain({
        content: trimmed,
        context: context.trim() || undefined,
        tags: parseTagInput(tagsRaw),
        bank_id: bank || undefined,
      })
      onSaved(`Saved memory to Hindsight bank ${res.bank_id}.`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  const bankOptions = (banks.length > 0 ? banks : [defaultBank || "default"]).map((b) => ({ value: b, label: b }))

  return (
    <Dialog open={open} title="Save memory" onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <TextArea
          label="Memory content"
          value={content}
          onChange={setContent}
          rows={5}
          placeholder="Record a verified decision, preference, path, or fact."
          required
        />
        <TextInput label="Context" value={context} onChange={setContext} placeholder="cammut-console" />
        <TextInput
          label="Tags"
          value={tagsRaw}
          onChange={setTagsRaw}
          mono
          placeholder="project:default, topic:console"
          line="Comma-separated tags for filtering and organization."
        />
        {bankOptions.length > 1 ? <Pick label="Bank" value={bank} onChange={setBank} options={bankOptions} /> : null}
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Save memory
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

export function Memory() {
  const [projects, setProjects] = useState<MemProject[] | null>(null)
  const [project, setProject] = useState("")
  const [kind, setKind] = useState("")
  const [draft, setDraft] = useState("")
  const [q, setQ] = useState("")
  const [tab, setTab] = useState<Tab>("notes")
  const userPickedTab = useRef(false)
  const [notes, setNotes] = useState<MemNote[] | null>(null)
  const [status, setStatus] = useState<MemStatus | null>(null)
  const [alerts, setAlerts] = useState<ArchiveAlerts | null>(null)
  const [brief, setBrief] = useState<MemBrief | null>(null)
  const [openId, setOpenId] = useState("")
  const [retracting, setRetracting] = useState<MemNote | null>(null)
  const [hist, setHist] = useState<{ key: string; notes: MemNote[] } | null>(null)
  const [reviews, setReviews] = useState<MemReview[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const [notice, setNotice] = useState<{ status: BannerStatus; text: string } | null>(null)
  const loadVersion = useRef(0)

  const [hsStatus, setHsStatus] = useState<HindsightStatus | null>(null)
  const [hsQuery, setHsQuery] = useState("")
  const [hsBudget, setHsBudget] = useState<HindsightBudget>("mid")
  const [hsBank, setHsBank] = useState("")
  const [hsTags, setHsTags] = useState<string[]>([])
  const [hsResp, setHsResp] = useState<HindsightRecallResp | null>(null)
  const [hsBusy, setHsBusy] = useState(false)
  const [hsError, setHsError] = useState("")
  const [hsOpenId, setHsOpenId] = useState("")
  const [copiedId, setCopiedId] = useState("")
  const [saving, setSaving] = useState(false)
  const hsAbort = useRef<AbortController | null>(null)
  const hsDebounce = useRef<number | null>(null)

  useEffect(() => {
    api.memory
      .projects()
      .then((list) => {
        setProjects(list)
        if (list.length > 0) setProject((p) => p || list[0].name)
        else {
          setNotes([])
          api.memory
            .status()
            .then(setStatus)
            .catch((e) => setError(msg(e)))
        }
      })
      .catch((e) => {
        setProjects([])
        setError(msg(e))
      })
    api.archiveAlerts().then(setAlerts).catch(() => setAlerts(null))
    if (typeof api.memory.hindsightStatus === "function") {
      api.memory
        .hindsightStatus()
        .then((st) => {
          setHsStatus(st)
          if (st.bank_id) setHsBank((b) => b || st.bank_id)
        })
        .catch(() => setHsStatus({ configured: false, connected: false, source: "", bank_id: "", banks: [], note_count: null, tags: [] }))
    }
  }, [])

  useEffect(() => {
    if (!userPickedTab.current && projects !== null && projects.length === 0 && hsStatus?.connected) {
      setTab("hindsight")
    }
  }, [projects, hsStatus])

  const selectTab = (next: Tab) => {
    userPickedTab.current = true
    setTab(next)
  }

  const load = useCallback(async () => {
    if (!project) return
    const version = ++loadVersion.current
    setNotes(null)
    setStatus(null)
    try {
      const [n, s, r] = await Promise.all([
        api.memory.notes({ project, kind, q, status: "any", limit: 200 }),
        api.memory.status(project),
        api.memory.review(project).catch(() => [] as MemReview[]),
      ])
      if (version !== loadVersion.current) return
      setNotes(n)
      setStatus(s)
      setReviews(r)
      setError("")
    } catch (e) {
      if (version !== loadVersion.current) return
      setError(msg(e))
    }
  }, [project, kind, q])

  useEffect(() => {
    void load()
    return () => {
      loadVersion.current++
    }
  }, [load])

  useEffect(() => {
    if (tab !== "brief" || !project) return
    let active = true
    setBrief(null)
    api.memory
      .brief(project)
      .then((result) => {
        if (active) setBrief(result)
      })
      .catch((e) => {
        if (active) setError(msg(e))
      })
    return () => {
      active = false
    }
  }, [tab, project])

  const runRecall = useCallback(
    async (queryText: string, budget: HindsightBudget, tags: string[], bankId: string) => {
      if (typeof api.memory.hindsightRecall !== "function") return
      if (hsStatus && !hsStatus.connected) return
      hsAbort.current?.abort()
      const ctrl = new AbortController()
      hsAbort.current = ctrl
      setHsBusy(true)
      setHsError("")
      try {
        const res = await api.memory.hindsightRecall(
          {
            query: queryText.trim(),
            budget,
            tags: tags.length > 0 ? tags : undefined,
            bank_id: bankId || undefined,
          },
          ctrl.signal,
        )
        if (hsAbort.current === ctrl) {
          setHsResp(res)
        }
      } catch (e) {
        if (e instanceof DOMException && e.name === "AbortError") return
        if (hsAbort.current === ctrl) setHsError(msg(e))
      } finally {
        if (hsAbort.current === ctrl) setHsBusy(false)
      }
    },
    [hsStatus],
  )

  useEffect(() => {
    if (tab !== "hindsight" || !hsStatus?.connected) return
    if (hsDebounce.current !== null) {
      window.clearTimeout(hsDebounce.current)
    }
    hsDebounce.current = window.setTimeout(() => {
      hsDebounce.current = null
      void runRecall(hsQuery, hsBudget, hsTags, hsBank)
    }, 200)
    return () => {
      if (hsDebounce.current !== null) {
        window.clearTimeout(hsDebounce.current)
        hsDebounce.current = null
      }
      hsAbort.current?.abort()
    }
  }, [tab, hsStatus?.connected, hsQuery, hsBudget, hsTags, hsBank, runRecall])

  const quickTags = useMemo(() => {
    const out: string[] = []
    const add = (t: string) => {
      if (t && !out.includes(t)) out.push(t)
    }
    for (const t of hsStatus?.tags ?? []) {
      if (t.tag.startsWith("lesson:")) add(t.tag)
    }
    for (const t of hsStatus?.tags ?? []) {
      if (out.length >= 10) break
      if (t.tag.startsWith("project:") || t.tag.startsWith("topic:") || t.tag.startsWith("date:")) add(t.tag)
    }
    for (const t of hsTags) add(t)
    return out.slice(0, 12)
  }, [hsStatus?.tags, hsTags])

  function toggleTag(tag: string) {
    setHsTags((cur) => (cur.includes(tag) ? cur.filter((x) => x !== tag) : [...cur, tag]))
  }

  async function copyMemory(item: HindsightItem) {
    try {
      await navigator.clipboard.writeText(item.text)
      setCopiedId(item.id)
      window.setTimeout(() => setCopiedId((cur) => (cur === item.id ? "" : cur)), 2000)
    } catch {
      setCopiedId("")
    }
  }

  async function showHistory(key: string) {
    try {
      setHist({ key, notes: await api.memory.history(project, key) })
    } catch (e) {
      setError(msg(e))
    }
  }

  async function resolveReview(id: number, action: "apply" | "dismiss") {
    try {
      await api.memory.resolveReview(id, action)
      await load()
    } catch (e) {
      setError(msg(e))
    }
  }

  async function confirm(n: MemNote) {
    try {
      await api.memory.confirm(n.id, "observed")
      await load()
    } catch (e) {
      setError(msg(e))
    }
  }

  async function retract() {
    if (!retracting) return
    setBusy(true)
    try {
      await api.memory.retract(retracting.id)
      setRetracting(null)
      await load()
    } catch (e) {
      setError(msg(e))
      setRetracting(null)
    } finally {
      setBusy(false)
    }
  }

  function apply(e: FormEvent) {
    e.preventDefault()
    setQ(draft)
  }

  function submitHindsight(e: FormEvent) {
    e.preventDefault()
    if (hsDebounce.current !== null) {
      window.clearTimeout(hsDebounce.current)
      hsDebounce.current = null
    }
    void runRecall(hsQuery, hsBudget, hsTags, hsBank)
  }

  const empty = projects !== null && projects.length === 0
  const bankOptions = (hsStatus?.banks?.length ? hsStatus.banks : [hsStatus?.bank_id || "default"]).map((b) => ({ value: b, label: b }))

  return (
    <>
      <PageHead
        title="Memory"
        line="Shared memories in Hindsight, Cammut project notes, and compiled briefs."
        hint="A connection or a stored brief does not prove automatic capture, injection or recovery after compaction."
        action={
          hsStatus?.connected ? (
            <Button variant="primary" onClick={() => setSaving(true)}>
              <PlusIcon />
              Save memory
            </Button>
          ) : undefined
        }
      />

      {error ? <Banner title={error} /> : null}
      {notice ? <Banner status={notice.status} title={notice.text} /> : null}
      {alerts && alerts.recipient_changes > 0 ? (
        <Note kind="err">
          The archive recipient set changed for {plural(alerts.recipient_changes, "project")}. If you made the change, confirm it with <code className="cm-inl">cammut archive pins ack</code>.
        </Note>
      ) : null}
      {alerts && alerts.replica_stale ? (
        <Note kind="err">
          The archive replica is missing or older than 36 h ({plural(alerts.unreplicated, "segment")} not copied). Transcripts on the PC will not be swept.
        </Note>
      ) : null}

      <Seg label="Memory views" tabs value={tab} onChange={selectTab} options={tabs} />

      {tab === "library" ? (
        <LibraryPanel />
      ) : tab === "hindsight" ? (
        <>
          <HindsightStatusCard hs={hsStatus} />

          {hsStatus && !hsStatus.connected ? (
            <div className="cm-card">
              <div className="cm-body">
                <Note kind={hsStatus.configured ? "err" : "warn"}>
                  {hsStatus.configured
                    ? "Hindsight is currently unreachable. Check the Hindsight service or MCP upstream on the Servers page."
                    : "Connect a Hindsight server on the Servers page (named hindsight) or set HINDSIGHT_URL to browse and search shared memories here."}
                </Note>
              </div>
            </div>
          ) : (
            <>
              <form onSubmit={submitHindsight} className="cm-bar">
                <div className="cm-field grow">
                  <TextInput
                    label="Semantic search"
                    value={hsQuery}
                    onChange={setHsQuery}
                    placeholder="Search memories by meaning, decision, or project..."
                  />
                </div>
                <Pick label="Budget" value={hsBudget} onChange={setHsBudget} options={budgetOptions} />
                {bankOptions.length > 0 ? <Pick label="Bank" value={hsBank || bankOptions[0].value} onChange={setHsBank} options={bankOptions} /> : null}
                <Button type="submit" busy={hsBusy}>
                  {hsBusy ? "Searching" : "Search"}
                </Button>
              </form>

              {quickTags.length > 0 ? (
                <div className="cm-chips" role="group" aria-label="Quick tag filters">
                  <span className="cm-small cm-muted">Tags</span>
                  {quickTags.map((t) => {
                    const active = hsTags.includes(t)
                    return (
                      <button
                        key={t}
                        type="button"
                        className="cm-chipbtn mono"
                        aria-pressed={active}
                        onClick={() => toggleTag(t)}
                      >
                        {t}
                      </button>
                    )
                  })}
                  {hsTags.length > 0 ? (
                    <Button size="sm" variant="ghost" onClick={() => setHsTags([])}>
                      Clear tags
                    </Button>
                  ) : null}
                </div>
              ) : null}

              {hsError ? <Banner title={hsError} /> : null}

              <div className="cm-card">
                <div className="cm-cardh">
                  <h2>
                    {hsResp?.mode === "browse" ? "Recent memories" : "Recall results"}
                    {hsResp ? <Tag>{plural(hsResp.items.length, "item")}</Tag> : null}
                  </h2>
                  {hsStatus?.connected ? (
                    <Button size="sm" onClick={() => void runRecall(hsQuery, hsBudget, hsTags, hsBank)} busy={hsBusy}>
                      Refresh
                    </Button>
                  ) : null}
                </div>
                <div className="cm-scroll">
                  <table className="cm-tbl" aria-label="Hindsight memories">
                    <thead>
                      <tr>
                        <th scope="col">Type</th>
                        <th scope="col">Memory</th>
                        <th scope="col">Date</th>
                        <th scope="col" className="num">
                          Match
                        </th>
                        <th scope="col" className="r">
                          <span className="cm-sr">Actions</span>
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {(hsResp?.items ?? []).map((item) => (
                        <HindsightRow
                          key={item.id}
                          item={item}
                          open={hsOpenId === item.id}
                          copied={copiedId === item.id}
                          onToggle={() => setHsOpenId(hsOpenId === item.id ? "" : item.id)}
                          onCopy={() => void copyMemory(item)}
                        />
                      ))}
                    </tbody>
                  </table>
                </div>
                {hsBusy && hsResp === null ? <p className="cm-empty">Searching Hindsight memories...</p> : null}
                {!hsBusy && hsResp !== null && hsResp.items.length === 0 ? (
                  <p className="cm-empty">No Hindsight memories matched this query.</p>
                ) : null}
              </div>
            </>
          )}
        </>
      ) : (
        <>
          <StatusCard status={status} alerts={alerts} />
          {reviews.length > 0 ? (
            <section className="cm-card" aria-label="Suggested replacements">
              <div className="cm-cardh">
                <h2>
                  Suggested replacements ({reviews.length}) <Hint label="suggested replacements" text="A newer note looks like an update of an older one. Nothing changes until you choose." />
                </h2>
              </div>
              {reviews.map((r) => (
                <div key={r.id} role="group" aria-label={`Suggestion for ${r.note.title}`}>
                  <div className="cm-rowline">
                    <span className="k">New</span>
                    <span className="v">
                      {r.note.title}. {r.note.body}
                    </span>
                    <span />
                  </div>
                  <div className="cm-rowline">
                    <span className="k">Old</span>
                    <span className="v">
                      {r.candidate.title}. {r.candidate.body}
                    </span>
                    <span />
                  </div>
                  <div className="cm-rowline">
                    <span className="k">Similarity</span>
                    <span className="v">{r.cosine.toFixed(2)}</span>
                    <span className="cm-chips">
                      <Button size="sm" onClick={() => void resolveReview(r.id, "apply")}>
                        Replace the old note
                      </Button>
                      <Button size="sm" onClick={() => void resolveReview(r.id, "dismiss")}>
                        Keep both
                      </Button>
                    </span>
                  </div>
                </div>
              ))}
            </section>
          ) : null}

          {empty ? (
            <div className="cm-card">
              <p className="cm-empty">
                {tab === "brief"
                  ? "No brief yet. A brief appears after a project has notes."
                  : "Agents save notes with memory_remember and memory_handoff. Saved notes appear here."}
              </p>
            </div>
          ) : (
            <>
              <form onSubmit={apply} className="cm-bar">
                <Pick label="Project" value={project} onChange={setProject} options={(projects ?? []).map((p) => ({ value: p.name, label: p.name }))} />
                <Pick label="Kind" value={kind} onChange={setKind} options={kindOptions} />
                <TextInput label="Search" value={draft} onChange={setDraft} />
                <Button type="submit">Apply</Button>
              </form>

              {tab === "notes" ? (
                <>
                  <div className="cm-card">
                    <div className="cm-scroll">
                      <table className="cm-tbl" aria-label="Notes">
                        <thead>
                          <tr>
                            <th scope="col">Kind</th>
                            <th scope="col">Title</th>
                            <th scope="col">Updated</th>
                            <th scope="col">Source</th>
                            <th scope="col">Status</th>
                            <th scope="col" className="r">
                              <span className="cm-sr">Actions</span>
                            </th>
                          </tr>
                        </thead>
                        <tbody>
                          {(notes ?? []).map((n) => (
                            <NoteRow
                              key={n.id}
                              n={n}
                              open={openId === n.id}
                              onToggle={() => setOpenId(openId === n.id ? "" : n.id)}
                              onRetract={() => setRetracting(n)}
                              onHistory={() => void showHistory(n.key ?? "")}
                              onConfirm={() => void confirm(n)}
                            />
                          ))}
                        </tbody>
                      </table>
                    </div>
                    {notes !== null && notes.length === 0 ? <p className="cm-empty">Nothing matches.</p> : null}
                  </div>
                  {hist ? (
                    <section className="cm-card" aria-label={`History of ${hist.key}`}>
                      <div className="cm-cardh">
                        <h2>
                          History of <span className="mono">{hist.key}</span>, newest first
                        </h2>
                        <Button size="sm" onClick={() => setHist(null)}>
                          Close
                        </Button>
                      </div>
                      {hist.notes.map((h) => (
                        <div key={h.id} className="cm-rowline">
                          <span className="k">{relativeTime(h.created_at)}</span>
                          <span className="v">{h.body}</span>
                          <Status kind={h.status === "active" ? "ok" : "idle"}>{word(h.status)}</Status>
                        </div>
                      ))}
                    </section>
                  ) : null}
                </>
              ) : brief ? (
                <section className="cm-card" aria-label="Brief">
                  <div className="cm-rowline">
                    <span className="k">Brief</span>
                    <span className="v">
                      version {brief.version}, made by {brief.generator}, about {brief.tokens} tokens (estimate){" "}
                      <Hint label="the brief" text="A brief can summarize notes or point to left-out detail by index or page. Open those references before you rely on them. The counts do not prove that the meaning is complete." />
                    </span>
                    <Status kind={brief.stale ? "warn" : "ok"}>{brief.stale ? "Stale" : "Current"}</Status>
                  </div>
                  <div className="cm-rowline">
                    <span className="k">Notes in it</span>
                    <span className="v">
                      {brief.accounting.active} active = {brief.accounting.full} full + {brief.accounting.gist} gist + {brief.accounting.index} index + {brief.accounting.paged} paged
                    </span>
                    <span />
                  </div>
                  <div className="cm-body">
                    <pre className="cm-code tall" tabIndex={0} aria-label="Brief text">
                      {brief.body}
                    </pre>
                  </div>
                </section>
              ) : (
                <div className="cm-card">
                  <p className="cm-empty">Loading the brief</p>
                </div>
              )}
            </>
          )}
        </>
      )}

      <SaveMemoryDialog
        open={saving}
        banks={hsStatus?.banks ?? []}
        defaultBank={hsBank || hsStatus?.bank_id || "default"}
        onClose={() => setSaving(false)}
        onSaved={(message) => {
          setSaving(false)
          setNotice({ status: "success", text: message })
          if (tab === "hindsight") {
            void runRecall(hsQuery, hsBudget, hsTags, hsBank)
          }
        }}
      />

      <Confirm
        open={retracting !== null}
        title="Retract this note?"
        body={retracting ? `“${retracting.title}” leaves recall and the next brief. The note itself is kept.` : ""}
        confirmLabel="Retract note"
        busy={busy}
        onClose={() => setRetracting(null)}
        onConfirm={() => void retract()}
      />
    </>
  )
}
