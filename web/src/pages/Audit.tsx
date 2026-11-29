import { useCallback, useEffect, useRef, useState, type FormEvent } from "react"
import { api, ApiError, type AuditQuery, type AuditRow, type TokenRow } from "../api"
import { formatTime } from "../format"
import { Banner } from "../components/Banner"
import { Button, PageHead, Pick, Status, TextInput } from "../kit"

const PAGE = 50
const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")

type Filters = { upstream: string; tool: string; ok: "" | "true" | "false"; token: string }
const empty: Filters = { upstream: "", tool: "", ok: "", token: "" }
const results: { value: Filters["ok"]; label: string }[] = [
  { value: "", label: "All" },
  { value: "true", label: "Succeeded" },
  { value: "false", label: "Failed" },
]

export function Audit() {
  const [draft, setDraft] = useState<Filters>(empty)
  const [applied, setApplied] = useState<Filters>(empty)
  const [rows, setRows] = useState<AuditRow[]>([])
  const [more, setMore] = useState(false)
  const [tokens, setTokens] = useState<Record<number, string>>({})
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState("")
  const card = useRef<HTMLDivElement>(null)

  useEffect(() => {
    api.tokens.list().then((list: TokenRow[]) => setTokens(Object.fromEntries(list.map((t) => [t.id, t.label])))).catch(() => {})
  }, [])

  const fetchPage = useCallback(async (f: Filters, offset: number): Promise<AuditRow[]> => {
    const q: AuditQuery = { ...f, limit: PAGE, offset }
    return api.audit(q)
  }, [])

  const reload = useCallback(
    async (f: Filters) => {
      setLoading(true)
      setError("")
      try {
        const page = await fetchPage(f, 0)
        setRows(page)
        setMore(page.length === PAGE)
      } catch (e) {
        setError(msg(e))
      } finally {
        setLoading(false)
      }
    },
    [fetchPage],
  )

  useEffect(() => {
    void reload(applied)
  }, [applied, reload])

  async function loadMore() {
    if (loading) return
    setLoading(true)
    try {
      const page = await fetchPage(applied, rows.length)
      setRows((r) => [...r, ...page])
      setMore(page.length === PAGE)
      // the button may be gone now; the list takes the keyboard focus
      if (page.length !== PAGE) card.current?.focus()
    } catch (e) {
      setError(msg(e))
    } finally {
      setLoading(false)
    }
  }

  function apply(e: FormEvent) {
    e.preventDefault()
    setApplied({ ...draft })
  }

  const who = (r: AuditRow) => r.actor || (r.token_id ? tokens[r.token_id] || `token #${r.token_id}` : "—")

  return (
    <>
      <PageHead title="Audit" line="Every tool call and every console change. Arguments and secrets are never recorded." />

      <form onSubmit={apply} className="cm-bar">
        <TextInput label="Server" value={draft.upstream} onChange={(v) => setDraft({ ...draft, upstream: v })} placeholder="Example: github, or admin" />
        <TextInput label="Tool contains" value={draft.tool} onChange={(v) => setDraft({ ...draft, tool: v })} />
        <TextInput label="Token label" value={draft.token} onChange={(v) => setDraft({ ...draft, token: v })} />
        <Pick label="Result" value={draft.ok} onChange={(v) => setDraft({ ...draft, ok: v })} options={results} />
        <Button type="submit" aria-busy={loading || undefined}>
          Apply
        </Button>
        <Button
          variant="ghost"
          onClick={() => {
            setDraft(empty)
            setApplied(empty)
          }}
        >
          Clear
        </Button>
      </form>

      {error ? <Banner title={error} /> : null}

      <div className="cm-card" ref={card} tabIndex={-1}>
        <div className="cm-scroll">
          <table className="cm-tbl" aria-label="Audit log">
            <thead>
              <tr>
                <th scope="col">Time</th>
                <th scope="col">Who</th>
                <th scope="col">Server</th>
                <th scope="col">Tool</th>
                <th scope="col">Result</th>
                <th scope="col" className="num">
                  ms
                </th>
                <th scope="col">Address</th>
                <th scope="col">Note</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r, i) => (
                <tr key={`${r.ts}-${i}`}>
                  <td className="when" data-l="Time">
                    {formatTime(r.ts)}
                  </td>
                  <td className="name nw" data-l="Who">
                    {who(r)}
                  </td>
                  <td data-l="Server">{r.upstream}</td>
                  <td data-l="Tool">
                    <span className="mono cm-small">{r.tool}</span>
                  </td>
                  <td data-l="Result">
                    <Status kind={r.ok ? "ok" : "bad"}>{r.ok ? "Succeeded" : "Failed"}</Status>
                  </td>
                  <td className="num" data-l="Time, ms">
                    {r.ms}
                  </td>
                  <td data-l="Address">
                    <span className="mono cm-small">{r.ip}</span>
                  </td>
                  <td className={r.note ? "wide note" : "wide cm-sr"} data-l="Note">
                    <span className="cm-muted cm-small">{r.note}</span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {!loading && rows.length === 0 && !error ? <p className="cm-empty">Nothing matches.</p> : null}
      </div>
      {more ? (
        <div>
          <Button aria-busy={loading || undefined} onClick={() => void loadMore()}>
            Load more
          </Button>
        </div>
      ) : null}
    </>
  )
}
