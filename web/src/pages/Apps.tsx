import { useCallback, useEffect, useState, type FormEvent } from "react"
import { api, ApiError, type OAuthClient, type OAuthGrant } from "../api"
import { parseScopes, relativeTime, scopeProblem } from "../format"
import { Banner, type BannerStatus } from "../components/Banner"
import { PlusIcon } from "../components/icons"
import { Button, Confirm, CopyField, Dialog, Hint, Menu, PageHead, Scopes, Status, TextArea, TextInput } from "../kit"

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")

/** Splits a pasted list of web addresses (commas, spaces or new lines). */
export const parseUris = (text: string): string[] => text.split(/[\s,]+/).filter(Boolean)

type Created = { name: string; id: string; secret: string }

function NewApp({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (c: Created) => void }) {
  const [name, setName] = useState("")
  const [scopes, setScopes] = useState("")
  const [uris, setUris] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError("")
    const list = parseScopes(scopes)
    const bad = list.length === 0 ? "Choose at least one scope." : scopeProblem(list)
    if (bad) return setError(bad)
    setBusy(true)
    try {
      const r = await api.oauth.create({ name: name.trim(), redirect_uris: parseUris(uris), scopes: list })
      onCreated({ name: name.trim(), id: r.client_id, secret: r.client_secret })
      setName("")
      setScopes("")
      setUris("")
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} title="New app" onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <TextInput label="Name" value={name} onChange={setName} placeholder="Example: Gemini" required />
        <TextArea label="Scopes" value={scopes} onChange={setScopes} placeholder="Example: hindsight/recall, hindsight/retain" hint="The same form as a token: server/tool, with * as a wildcard." />
        <TextArea
          label="Redirect addresses (optional now)"
          value={uris}
          onChange={setUris}
          rows={2}
          placeholder="Example: https://app.example.com/callback"
          hint="The app shows its own address when you connect it. If you do not have it yet, leave this empty and add it later."
        />
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Create app
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

function Reveal({ c, onClose }: { c: Created | null; onClose: () => void }) {
  const origin = window.location.origin
  return (
    <Dialog
      open={c !== null}
      title={c ? `App ${c.name}` : "App"}
      onClose={onClose}
      footer={
        <Button variant="primary" onClick={onClose}>
          I have saved it
        </Button>
      }
    >
      <Banner status="warning" title="The client secret is shown only once.">
        Cammut keeps only a hash. If you lose it, remove the app and make a new one.
      </Banner>
      <CopyField label="Client ID" value={c?.id ?? ""} />
      <CopyField label="Client secret" value={c?.secret ?? ""} testId="client-secret" />
      <CopyField label="MCP server address" value={`${origin}/mcp`} />
      <CopyField label="Authorization URL (if asked)" value={`${origin}/oauth/authorize`} />
      <CopyField label="Token URL (if asked)" value={`${origin}/oauth/token`} />
    </Dialog>
  )
}

function EditUris({ c, onClose, onDone }: { c: OAuthClient | null; onClose: () => void; onDone: (text: string) => void }) {
  const [text, setText] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  useEffect(() => {
    setText(c ? c.redirect_uris.join("\n") : "")
    setError("")
  }, [c])
  async function save(e: FormEvent) {
    e.preventDefault()
    if (!c) return
    setBusy(true)
    try {
      await api.oauth.setRedirects(c.id, parseUris(text))
      onDone(`Redirect addresses of ${c.name} updated.`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open={c !== null} title={c ? `Redirect addresses of ${c.name}` : "Redirect addresses"} onClose={onClose}>
      <form onSubmit={save} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <TextArea
          label="Redirect addresses"
          value={text}
          onChange={setText}
          rows={4}
          placeholder="Example: https://app.example.com/callback"
          hint="One per line. An address must start with https:// and match what the app sends, character for character."
        />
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

export function Apps() {
  const [rows, setRows] = useState<OAuthClient[] | null>(null)
  const [error, setError] = useState("")
  const [note, setNote] = useState<{ status: BannerStatus; text: string } | null>(null)
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<Created | null>(null)
  const [editing, setEditing] = useState<OAuthClient | null>(null)
  const [removing, setRemoving] = useState<OAuthClient | null>(null)
  const [ending, setEnding] = useState<{ app: OAuthClient; grant: OAuthGrant } | null>(null)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      setRows(await api.oauth.clients())
      setError("")
    } catch (e) {
      setError(msg(e))
    }
  }, [])
  useEffect(() => {
    void load()
  }, [load])

  async function remove() {
    if (!removing) return
    setBusy(true)
    try {
      await api.oauth.remove(removing.id)
      setNote({ status: "success", text: `${removing.name} removed. Its tokens stop working at once.` })
    } catch (e) {
      setNote({ status: "danger", text: `${removing.name}: ${msg(e)}` })
    } finally {
      setBusy(false)
      setRemoving(null)
      void load()
    }
  }

  async function disconnect() {
    if (!ending) return
    setBusy(true)
    try {
      await api.oauth.removeGrant(ending.grant.id)
      setNote({ status: "success", text: "Connection ended. The app has to be approved again to reconnect." })
    } catch (e) {
      setNote({ status: "danger", text: msg(e) })
    } finally {
      setBusy(false)
      setEnding(null)
      void load()
    }
  }

  return (
    <>
      <PageHead
        title="Apps"
        line="AI apps connected to your tools and memory. You can end a connection any time."
        action={
          <Button variant="primary" onClick={() => setCreating(true)}>
            <PlusIcon />
            New app
          </Button>
        }
      />

      {error ? <Banner title={error} /> : null}
      {note ? <Banner status={note.status} title={note.text} /> : null}

      {rows?.map((c) => (
        <section key={c.id} className="cm-card" aria-label={c.name}>
          <div className="cm-cardh">
            <h2>
              <span className="cm-tile" aria-hidden="true">
                {c.name.slice(0, 1).toUpperCase()}
              </span>
              <span>
                <span>{c.name}</span>
                <br />
                <code className="mono cm-small cm-muted cm-plain">{c.id}</code>
              </span>
            </h2>
            <Menu
              name={c.name}
              items={[
                { label: "Edit addresses", onSelect: () => setEditing(c) },
                { label: "Remove app", onSelect: () => setRemoving(c) },
              ]}
            />
          </div>
          <div className="cm-rowline">
            <span className="k">May use</span>
            <span className="v">
              <Scopes list={c.scopes} />
            </span>
            <span />
          </div>
          <div className="cm-rowline">
            <span className="k">Redirect addresses</span>
            <span className="v">
              {c.redirect_uris.length === 0 ? (
                <>
                  <span className="cm-muted">None yet</span> <Hint label={`the redirect address of ${c.name}`} text="Connect the app once. Its error page names the address to add here." />
                </>
              ) : (
                <ul className="mono cm-small">
                  {c.redirect_uris.map((u) => (
                    <li key={u}>{u}</li>
                  ))}
                </ul>
              )}
            </span>
            <span />
          </div>
          {c.grants.length === 0 ? (
            <div className="cm-rowline">
              <span className="k">Connections</span>
              <span className="v">
                <Status kind="idle">Not connected</Status>
              </span>
              <span />
            </div>
          ) : (
            c.grants.map((g, i) => (
              <div key={g.id} className="cm-rowline">
                <span className="k">{i === 0 ? "Connections" : ""}</span>
                <span className="v">
                  <Status kind="ok">Connected</Status>{" "}
                  <span className="cm-muted cm-small">
                    since {relativeTime(g.created_at)}, last used {relativeTime(g.last_used_at)}
                  </span>
                </span>
                <Button size="sm" aria-label={`Disconnect ${c.name}`} onClick={() => setEnding({ app: c, grant: g })}>
                  Disconnect
                </Button>
              </div>
            ))
          )}
        </section>
      ))}
      {rows !== null && rows.length === 0 ? (
        <div className="cm-card">
          <p className="cm-empty">Add your first app with New app.</p>
        </div>
      ) : null}

      <NewApp
        open={creating}
        onClose={() => setCreating(false)}
        onCreated={(c) => {
          setCreating(false)
          setCreated(c)
          void load()
        }}
      />
      <Reveal c={created} onClose={() => setCreated(null)} />
      <EditUris
        c={editing}
        onClose={() => setEditing(null)}
        onDone={(text) => {
          setEditing(null)
          setNote({ status: "success", text })
          void load()
        }}
      />
      <Confirm
        open={removing !== null}
        title={removing ? `Remove ${removing.name}?` : "Remove app"}
        body="It is disconnected, and every token it holds stops working at once."
        confirmLabel="Remove app"
        busy={busy}
        onClose={() => setRemoving(null)}
        onConfirm={() => void remove()}
      />
      <Confirm
        open={ending !== null}
        title={ending ? `Disconnect ${ending.app.name}?` : "Disconnect"}
        body="The app can no longer use your tools or memory until you approve it again."
        confirmLabel="Disconnect"
        busy={busy}
        onClose={() => setEnding(null)}
        onConfirm={() => void disconnect()}
      />
    </>
  )
}
