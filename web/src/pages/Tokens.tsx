import { useCallback, useEffect, useReducer, useState, type FormEvent } from "react"
import { api, ApiError, type TokenRow } from "../api"
import { parseScopes, relativeTime, scopeProblem, tokenState } from "../format"
import { Banner, type BannerStatus } from "../components/Banner"
import { PlusIcon } from "../components/icons"
import { Button, Confirm, Dialog, Menu, PageHead, Pick, Scopes, Status, TextArea, TextInput, type StatusKind } from "../kit"

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")

type Reveal = { token: string; label: string } | null
type RevealAction = { type: "created"; token: string; label: string } | { type: "close" }

/** The plaintext of a new token exists in state only between creation and closing the reveal dialog. */
export function revealReducer(_state: Reveal, a: RevealAction): Reveal {
  return a.type === "created" ? { token: a.token, label: a.label } : null
}

const expiries = [
  { label: "Never", value: "0" },
  { label: "24 hours", value: "24" },
  { label: "7 days", value: String(24 * 7) },
  { label: "30 days", value: String(24 * 30) },
  { label: "90 days", value: String(24 * 90) },
  { label: "1 year", value: String(24 * 365) },
]

const labelRe = /^[A-Za-z0-9._-]{1,40}$/

export const tokenStates: Record<ReturnType<typeof tokenState>, { kind: StatusKind; text: string }> = {
  active: { kind: "ok", text: "Active" },
  expired: { kind: "warn", text: "Expired" },
  revoked: { kind: "idle", text: "Revoked" },
}

function NewToken({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (token: string, label: string) => void }) {
  const [label, setLabel] = useState("")
  const [scopes, setScopes] = useState("")
  const [hours, setHours] = useState("0")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError("")
    const list = parseScopes(scopes)
    if (!labelRe.test(label)) return setError("Label: letters, digits, . _ - (max 40).")
    const bad = scopeProblem(list)
    if (bad) return setError(bad)
    setBusy(true)
    try {
      const t = await api.tokens.create({ label, scopes: list, expires_in_hours: Number(hours) || undefined })
      onCreated(t.token, t.label)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} title="New token" onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <TextInput label="Label" value={label} onChange={setLabel} placeholder="Example: warp" />
        <TextArea
          label="Scopes"
          value={scopes}
          onChange={setScopes}
          placeholder="Example: github/*, hindsight/recall"
          hint="The form is server/tool, with * as a wildcard. Separate scopes with commas, spaces or new lines. A token with no scopes has no access."
        />
        <Pick label="Expires" value={hours} onChange={setHours} options={expiries} up />
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Create token
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

function EditScopes({ t, onClose, onDone }: { t: TokenRow | null; onClose: () => void; onDone: (text: string) => void }) {
  const [text, setText] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    setText(t ? t.scopes.join("\n") : "")
    setError("")
  }, [t])

  async function save(e: FormEvent) {
    e.preventDefault()
    if (!t) return
    const list = parseScopes(text)
    const bad = scopeProblem(list)
    if (bad) return setError(bad)
    setBusy(true)
    try {
      await api.tokens.setScopes(t.label, list)
      onDone(`Scopes of ${t.label} updated.`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={t !== null} title={t ? `Scopes of ${t.label}` : "Scopes"} onClose={onClose}>
      <form onSubmit={save} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <TextArea label="Scopes" value={text} onChange={setText} rows={5} />
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Save
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

function RevealDialog({ reveal, onClose }: { reveal: Reveal; onClose: () => void }) {
  const [copied, setCopied] = useState(false)
  useEffect(() => setCopied(false), [reveal])
  async function copy() {
    if (!reveal) return
    try {
      await navigator.clipboard.writeText(reveal.token)
      setCopied(true)
    } catch {
      setCopied(false)
    }
  }
  return (
    <Dialog
      open={reveal !== null}
      title={reveal ? `Token ${reveal.label}` : "Token"}
      onClose={onClose}
      footer={
        <>
          <Button onClick={() => void copy()}>{copied ? "Copied" : "Copy"}</Button>
          <Button variant="primary" onClick={onClose}>
            I have saved it
          </Button>
        </>
      }
    >
      <Banner status="warning" title="This is the only time the token is shown.">
        Cammut keeps only a hash. If you lose it, revoke it and create another.
      </Banner>
      <code className="cm-secret mono" data-testid="token-plaintext">
        {reveal?.token}
      </code>
    </Dialog>
  )
}

export function Tokens() {
  const [rows, setRows] = useState<TokenRow[] | null>(null)
  const [error, setError] = useState("")
  const [note, setNote] = useState<{ status: BannerStatus; text: string } | null>(null)
  const [creating, setCreating] = useState(false)
  const [reveal, dispatch] = useReducer(revealReducer, null)
  const [editing, setEditing] = useState<TokenRow | null>(null)
  const [revoking, setRevoking] = useState<TokenRow | null>(null)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      setRows(await api.tokens.list())
      setError("")
    } catch (e) {
      setError(msg(e))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  async function revoke() {
    if (!revoking) return
    setBusy(true)
    try {
      await api.tokens.revoke(revoking.label)
      setNote({ status: "success", text: `${revoking.label} revoked. It stops working at once.` })
    } catch (e) {
      setNote({ status: "danger", text: `${revoking.label}: ${msg(e)}` })
    } finally {
      setBusy(false)
      setRevoking(null)
      void load()
    }
  }

  return (
    <>
      <PageHead
        title="Tokens"
        line="Credentials for agents and scripts. Each one reaches only what its scopes allow."
        action={
          <Button variant="primary" onClick={() => setCreating(true)}>
            <PlusIcon />
            New token
          </Button>
        }
      />

      {error ? <Banner title={error} /> : null}
      {note ? <Banner status={note.status} title={note.text} /> : null}

      {rows !== null && rows.length === 0 ? (
        <div className="cm-card">
          <p className="cm-empty">Create your first token with New token.</p>
        </div>
      ) : (
        <div className="cm-card">
          <div className="cm-scroll">
            <table className="cm-tbl" aria-label="Tokens">
              <thead>
                <tr>
                  <th scope="col">Label</th>
                  <th scope="col">Scopes</th>
                  <th scope="col">State</th>
                  <th scope="col">Expires</th>
                  <th scope="col">Last used</th>
                  <th scope="col" className="r">
                    <span className="cm-sr">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {(rows ?? []).map((t) => {
                  const state = tokenState(t)
                  return (
                    <tr key={t.id}>
                      <th scope="row" className="name" data-l="Label">
                        {t.label}
                      </th>
                      <td className="wide" data-l="Scopes">
                        <Scopes list={t.scopes} />
                      </td>
                      <td data-l="State">
                        <Status kind={tokenStates[state].kind}>{tokenStates[state].text}</Status>
                      </td>
                      <td className="when" data-l="Expires">
                        {t.expires_at ? relativeTime(t.expires_at) : "never"}
                      </td>
                      <td className="when" data-l="Last used">
                        {relativeTime(t.last_used_at)}
                      </td>
                      <td className="r">
                        {state === "revoked" ? null : (
                          <Menu
                            name={t.label}
                            items={[
                              { label: "Edit scopes", onSelect: () => setEditing(t) },
                              { label: "Revoke", onSelect: () => setRevoking(t) },
                            ]}
                          />
                        )}
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}

      <NewToken
        open={creating}
        onClose={() => setCreating(false)}
        onCreated={(token, label) => {
          setCreating(false)
          dispatch({ type: "created", token, label })
          void load()
        }}
      />
      <RevealDialog reveal={reveal} onClose={() => dispatch({ type: "close" })} />
      <EditScopes
        t={editing}
        onClose={() => setEditing(null)}
        onDone={(text) => {
          setEditing(null)
          setNote({ status: "success", text })
          void load()
        }}
      />
      <Confirm
        open={revoking !== null}
        title={revoking ? `Revoke ${revoking.label}?` : "Revoke token"}
        body="Every agent that uses it loses access at once. This cannot be undone."
        confirmLabel="Revoke"
        busy={busy}
        onClose={() => setRevoking(null)}
        onConfirm={() => void revoke()}
      />
    </>
  )
}
