import { useCallback, useEffect, useRef, useState, type FormEvent } from "react"
import { api, ApiError, type ArchiveAlerts, type MemBrief, type MemNote, type MemProject, type MemReview, type MemStatus } from "../api"
import { relativeTime } from "../format"
import { Banner } from "../components/Banner"
import { Button, Confirm, Hint, Menu, Note, PageHead, Pick, Scopes, Seg, Status, Tag, TextInput, type MenuItem } from "../kit"

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")
const kinds = ["decision", "finding", "codemap", "howto", "error_fix", "task", "state", "preference"]
const kindOptions = [{ value: "", label: "All kinds" }, ...kinds.map((k) => ({ value: k, label: k }))]
const plural = (n: number, one: string, many = one + "s") => `${n} ${n === 1 ? one : many}`
const word = (s: string) => (s ? s[0].toUpperCase() + s.slice(1) : s)

type Tab = "notes" | "brief"
const tabs: { value: Tab; label: string }[] = [
  { value: "notes", label: "Notes" },
  { value: "brief", label: "Brief" },
]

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

export function Memory() {
  const [projects, setProjects] = useState<MemProject[] | null>(null)
  const [project, setProject] = useState("")
  const [kind, setKind] = useState("")
  const [draft, setDraft] = useState("")
  const [q, setQ] = useState("")
  const [tab, setTab] = useState<Tab>("notes")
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
  const loadVersion = useRef(0)

  useEffect(() => {
    api.memory
      .projects()
      .then((list) => {
        setProjects(list)
        if (list.length > 0) setProject((p) => p || list[0].name)
      })
      .catch((e) => {
        setProjects([])
        setError(msg(e))
      })
    // a missing archive (or a server without the route) just leaves the line out
    api.archiveAlerts().then(setAlerts).catch(() => setAlerts(null))
  }, [])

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
    return () => { loadVersion.current++ }
  }, [load])

  useEffect(() => {
    if (tab !== "brief" || !project) return
    let active = true
    setBrief(null)
    api.memory
      .brief(project)
      .then((result) => { if (active) setBrief(result) })
      .catch((e) => { if (active) setError(msg(e)) })
    return () => { active = false }
  }, [tab, project])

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

  const empty = projects !== null && projects.length === 0

  return (
    <>
      <PageHead title="Memory" line="Notes your agents saved, and the brief built from them." hint="A connection or a stored brief does not prove automatic capture, injection or recovery after compaction." />

      {error ? <Banner title={error} /> : null}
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
          <p className="cm-empty">Agents save notes with memory_remember and memory_handoff. Saved notes appear here.</p>
        </div>
      ) : (
        <>
          <form onSubmit={apply} className="cm-bar">
            <Pick label="Project" value={project} onChange={setProject} options={(projects ?? []).map((p) => ({ value: p.name, label: p.name }))} />
            <Pick label="Kind" value={kind} onChange={setKind} options={kindOptions} />
            <TextInput label="Search" value={draft} onChange={setDraft} />
            <Button type="submit">Apply</Button>
          </form>

          <Seg label="Memory views" tabs value={tab} onChange={setTab} options={tabs} />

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
                        <NoteRow key={n.id} n={n} open={openId === n.id} onToggle={() => setOpenId(openId === n.id ? "" : n.id)} onRetract={() => setRetracting(n)} onHistory={() => void showHistory(n.key ?? "")} onConfirm={() => void confirm(n)} />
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
