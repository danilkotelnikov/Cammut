import { useCallback, useEffect, useState, type FormEvent } from "react"
import { api, ApiError, type ColabAccount, type ColabSession, type ColabStatusResp, type OAuthClient, type OAuthGrant } from "../api"
import { parseScopes, relativeTime, scopeProblem } from "../format"
import { Banner, type BannerStatus } from "../components/Banner"
import { PlusIcon } from "../components/icons"
import { Button, Confirm, CopyField, Dialog, Hint, Menu, PageHead, Pick, Scopes, Status, Switch, Tag, TextArea, TextInput, type Option } from "../kit"

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")

/** Splits a pasted list of web addresses (commas, spaces or new lines). */
export const parseUris = (text: string): string[] => text.split(/[\s,]+/).filter(Boolean)

type Created = { name: string; id: string; secret: string }

const ACCEL_OPTIONS: Option<string>[] = [
  { value: "gpu:G4", label: "NVIDIA G4 GPU" },
  { value: "gpu:A100", label: "NVIDIA A100 GPU" },
  { value: "gpu:H100", label: "NVIDIA H100 GPU" },
  { value: "gpu:L4", label: "NVIDIA L4 GPU" },
  { value: "gpu:T4", label: "NVIDIA T4 GPU" },
  { value: "tpu:v6e1", label: "Google TPU v6e1" },
  { value: "tpu:v5e1", label: "Google TPU v5e1" },
  { value: "cpu:", label: "CPU" },
]

function AddColabAccount({ open, onClose, onConnected }: { open: boolean; onClose: () => void; onConnected: (a: ColabAccount) => void }) {
  const [label, setLabel] = useState("")
  const [auth, setAuth] = useState<{ auth_url: string; state: string } | null>(null)
  const [code, setCode] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (!open) {
      setLabel("")
      setAuth(null)
      setCode("")
      setError("")
      setBusy(false)
    }
  }, [open])

  async function requestLink(e: FormEvent) {
    e.preventDefault()
    setError("")
    setBusy(true)
    try {
      const r = await api.colab.startAuth(label.trim())
      setAuth({ auth_url: r.auth_url, state: r.state })
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  async function finishAuth(e: FormEvent) {
    e.preventDefault()
    if (!auth) return
    if (!code.trim()) return setError("Paste the authorization code from Google.")
    setError("")
    setBusy(true)
    try {
      const r = await api.colab.completeAuth({ state: auth.state, code: code.trim(), label: label.trim() })
      onConnected(r.account)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} title="Add Colab Pro+ account" onClose={onClose}>
      {!auth ? (
        <form onSubmit={requestLink} className="cm-form">
          {error ? <Banner title={error} /> : null}
          <TextInput
            label="Account label (optional)"
            value={label}
            onChange={setLabel}
            placeholder="Example: pro-1"
            hint="Short name agents can pick explicitly; leave empty to assign acct1, acct2 automatically."
          />
          <div className="cm-actions">
            <Button onClick={onClose}>Cancel</Button>
            <Button type="submit" variant="primary" busy={busy}>
              Get authorization link
            </Button>
          </div>
        </form>
      ) : (
        <form onSubmit={finishAuth} className="cm-form">
          {error ? <Banner title={error} /> : null}
          <CopyField label="Authorization link" value={auth.auth_url} testId="colab-auth-url" />
          <p className="cm-small cm-muted">
            <a href={auth.auth_url} target="_blank" rel="noreferrer noopener">
              Open Google sign-in
            </a>{" "}
            in a new tab, approve access, and paste the code below.
          </p>
          <TextInput label="Authorization code" value={code} onChange={setCode} mono placeholder="Paste code or callback URL" required />
          <div className="cm-actions">
            <Button onClick={() => setAuth(null)}>Back</Button>
            <Button type="submit" variant="primary" busy={busy}>
              Connect account
            </Button>
          </div>
        </form>
      )}
    </Dialog>
  )
}

function NewColabRuntime({
  open,
  accounts,
  onClose,
  onStarted,
}: {
  open: boolean
  accounts: ColabAccount[]
  onClose: () => void
  onStarted: (s: ColabSession) => void
}) {
  const [account, setAccount] = useState("auto")
  const [accel, setAccel] = useState("gpu:G4")
  const [highMem, setHighMem] = useState(false)
  const [session, setSession] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (!open) {
      setAccount("auto")
      setAccel("gpu:G4")
      setHighMem(false)
      setSession("")
      setError("")
      setBusy(false)
    }
  }, [open])

  const accountOpts: Option<string>[] = [
    { value: "auto", label: "Auto (highest compute units)" },
    ...accounts.map((a) => ({ value: a.id, label: `${a.label} (${a.ccu_balance.toFixed(1)} CU)` })),
  ]

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError("")
    setBusy(true)
    const [kind, val] = accel.split(":")
    try {
      const r = await api.colab.createSession({
        session: session.trim() || undefined,
        account,
        gpu: kind === "gpu" ? val : undefined,
        tpu: kind === "tpu" ? val : undefined,
        high_mem: highMem,
      })
      onStarted(r.session)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} title="New Colab runtime" onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <Pick label="Account" value={account} options={accountOpts} onChange={setAccount} />
        <Pick label="Hardware" value={accel} options={ACCEL_OPTIONS} onChange={setAccel} />
        <div className="cm-rowline">
          <span className="k">High-RAM</span>
          <span className="v">
            <Switch checked={highMem} onChange={setHighMem} label="High-RAM machine shape" />
          </span>
          <span />
        </div>
        <TextInput label="Session name (optional)" value={session} onChange={setSession} mono placeholder="Example: train-a100" />
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Start runtime
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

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
  const [colab, setColab] = useState<ColabStatusResp | null>(null)
  const [error, setError] = useState("")
  const [note, setNote] = useState<{ status: BannerStatus; text: string } | null>(null)
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<Created | null>(null)
  const [editing, setEditing] = useState<OAuthClient | null>(null)
  const [removing, setRemoving] = useState<OAuthClient | null>(null)
  const [ending, setEnding] = useState<{ app: OAuthClient; grant: OAuthGrant } | null>(null)
  const [addingColab, setAddingColab] = useState(false)
  const [startingColab, setStartingColab] = useState(false)
  const [removingColab, setRemovingColab] = useState<ColabAccount | null>(null)
  const [stoppingSession, setStoppingSession] = useState("")
  const [busy, setBusy] = useState(false)

  const loadColab = useCallback(async () => {
    try {
      setColab(await api.colab.status())
    } catch {
      // Leave Colab card in default state if unconfigured.
    }
  }, [])

  const load = useCallback(async () => {
    void loadColab()
    try {
      setRows(await api.oauth.clients())
      setError("")
    } catch (e) {
      setError(msg(e))
    }
  }, [loadColab])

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

  async function removeColabAccount() {
    if (!removingColab) return
    setBusy(true)
    try {
      await api.colab.removeAccount(removingColab.id)
      setNote({ status: "success", text: `Colab account ${removingColab.label} removed.` })
    } catch (e) {
      setNote({ status: "danger", text: msg(e) })
    } finally {
      setBusy(false)
      setRemovingColab(null)
      void loadColab()
    }
  }

  async function stopRuntime(s: ColabSession) {
    setStoppingSession(s.session)
    try {
      await api.colab.stopSession(s.session, s.account_id)
      setNote({ status: "success", text: `Stopped Colab runtime ${s.session}.` })
      void loadColab()
    } catch (e) {
      setNote({ status: "danger", text: msg(e) })
    } finally {
      setStoppingSession("")
    }
  }

  const colabAccounts = colab?.accounts ?? []
  const colabSessions = colab?.sessions ?? []
  const poolLine =
    colab && colab.pool.total_accounts > 0
      ? `${colab.pool.online_accounts}/${colab.pool.total_accounts} accounts, ${colab.pool.total_ccu_balance.toFixed(1)} CU, ${colab.pool.active_sessions} active`
      : "Multi-account GPU & TPU pool for agents"

  return (
    <>
      <PageHead
        title="Apps"
        line="AI apps and cloud compute connected to your tools and memory. You can end a connection any time."
        action={
          <Button variant="primary" onClick={() => setCreating(true)}>
            <PlusIcon />
            New app
          </Button>
        }
      />

      {error ? <Banner title={error} /> : null}
      {note ? <Banner status={note.status} title={note.text} /> : null}

      <section className="cm-card" aria-label="Colab Pro+ CLI">
        <div className="cm-cardh">
          <h2>
            <span className="cm-tile" aria-hidden="true">
              C
            </span>
            <span>
              <span>Colab Pro+ CLI</span>
              <br />
              <span className="cm-small cm-muted">{poolLine}</span>
            </span>
          </h2>
          <div className="cm-actions">
            {colabAccounts.length > 0 ? (
              <Button size="sm" onClick={() => setStartingColab(true)}>
                New runtime
              </Button>
            ) : null}
            <Button size="sm" variant="primary" onClick={() => setAddingColab(true)}>
              <PlusIcon />
              Add account
            </Button>
          </div>
        </div>
        <div className="cm-rowline">
          <span className="k">Agent scope</span>
          <span className="v">
            <Scopes list={["colab/*"]} />
          </span>
          <span />
        </div>
        {colabAccounts.length === 0 ? (
          <div className="cm-rowline">
            <span className="k">Accounts</span>
            <span className="v">
              <span className="cm-muted">No Colab accounts connected</span>
            </span>
            <span />
          </div>
        ) : (
          colabAccounts.map((a, i) => (
            <div key={a.id} className="cm-rowline">
              <span className="k">{i === 0 ? "Accounts" : ""}</span>
              <span className="v">
                <Status kind={a.status === "online" ? "ok" : "bad"}>{a.label}</Status>{" "}
                <span className="cm-muted cm-small">
                  {a.email} ({a.ccu_balance.toFixed(1)} CU{a.burn_rate_hourly > 0 ? `, ${a.burn_rate_hourly.toFixed(1)}/h` : ""})
                  {a.error ? ` — ${a.error}` : ""}
                </span>
              </span>
              <Button size="sm" aria-label={`Remove Colab account ${a.label}`} onClick={() => setRemovingColab(a)}>
                Remove
              </Button>
            </div>
          ))
        )}
        {colabSessions.map((s, i) => (
          <div key={`${s.account_id}-${s.endpoint}`} className="cm-rowline">
            <span className="k">{i === 0 ? "Runtimes" : ""}</span>
            <span className="v">
              <Tag>{s.hardware}</Tag> <code className="mono cm-small cm-plain">{s.session}</code>{" "}
              <span className="cm-muted cm-small">on {s.account}</span>
            </span>
            <Button
              size="sm"
              aria-label={`Stop runtime ${s.session}`}
              busy={stoppingSession === s.session}
              onClick={() => void stopRuntime(s)}
            >
              Stop
            </Button>
          </div>
        ))}
      </section>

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

      <AddColabAccount
        open={addingColab}
        onClose={() => setAddingColab(false)}
        onConnected={(acct) => {
          setAddingColab(false)
          setNote({ status: "success", text: `Colab Pro+ account ${acct.email || acct.label} connected.` })
          void loadColab()
        }}
      />
      <NewColabRuntime
        open={startingColab}
        accounts={colabAccounts}
        onClose={() => setStartingColab(false)}
        onStarted={(sess) => {
          setStartingColab(false)
          setNote({ status: "success", text: `Started Colab runtime ${sess.session} (${sess.hardware}) on ${sess.account}.` })
          void loadColab()
        }}
      />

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
        open={removingColab !== null}
        title={removingColab ? `Remove Colab account ${removingColab.label}?` : "Remove Colab account"}
        body="Agents can no longer allocate runtimes on this Google account until you connect it again."
        confirmLabel="Remove account"
        busy={busy}
        onClose={() => setRemovingColab(null)}
        onConfirm={() => void removeColabAccount()}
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
