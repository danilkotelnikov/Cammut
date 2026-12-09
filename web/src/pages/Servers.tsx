import { useCallback, useEffect, useState, type FormEvent } from "react"
import { api, ApiError, type Upstream } from "../api"
import { secretNameFor } from "../format"
import { Banner, type BannerStatus } from "../components/Banner"
import { PlusIcon } from "../components/icons"
import { Button, Confirm, Dialog, Menu, PageHead, Status, Switch, Tag, TextInput, type StatusKind } from "../kit"

const presets = [
  { label: "GitHub", name: "github", url: "https://api.githubcopilot.com/mcp/", secret: "GITHUB_PAT", header: "" },
  // Composio gives each MCP server its own address (…/v3/mcp/<server id>?user_id=…); finish it from the Composio dashboard.
  { label: "Composio", name: "composio", url: "https://backend.composio.dev/v3/mcp/", secret: "COMPOSIO_API_KEY", header: "x-api-key" },
  { label: "AgentRun Cloud", name: "agentrun", url: "https://api.agentrun.ai/v2/mcp", secret: "AGENTRUN_API_KEY", header: "" },
  { label: "Arc Crawler", name: "arc-crawler", url: "http://127.0.0.1:8766/mcp", secret: "ARC_CRAWLER_UPSTREAM_KEY", header: "" },
  { label: "ArXloit", name: "arxloit", url: "http://127.0.0.1:8767/mcp", secret: "ARXLOIT_UPSTREAM_KEY", header: "" },
]

const headerRe = /^[A-Za-z][A-Za-z0-9-]{0,63}$/

const nameRe = /^[a-z0-9][a-z0-9-]{0,31}$/
const secretRe = /^[A-Z_][A-Z0-9_]{0,63}$/

// A secret typed here may only ever be sent to the host of the server it belongs to; the host is fixed at creation.
const safeHost = (raw: string) => {
  try {
    return new URL(raw).hostname
  } catch {
    return ""
  }
}
const bearerPolicy = (rawUrl: string) => {
  const h = safeHost(rawUrl)
  return h ? { purpose: "mcp-upstream-bearer", hosts: [h] } : undefined
}

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")

const headerHint = "Leave it empty for a standard sign-in key. Composio uses x-api-key."

const states: Record<Upstream["status"], { kind: StatusKind; text: string }> = {
  ok: { kind: "ok", text: "Online" },
  unreachable: { kind: "bad", text: "Offline" },
  checking: { kind: "warn", text: "Checking" },
  disabled: { kind: "idle", text: "Off" },
}

function AddServer({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone: (name: string) => void }) {
  const [name, setName] = useState("")
  const [url, setUrl] = useState("")
  const [secretName, setSecretName] = useState("")
  const [secretValue, setSecretValue] = useState("")
  const [header, setHeader] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  // The component outlives the dialog, so a typed secret would survive a cancel and come back on reopen.
  useEffect(() => {
    if (!open) {
      setName("")
      setUrl("")
      setHeader("")
      setSecretName("")
      setSecretValue("")
      setError("")
    }
  }, [open])

  function usePreset(p: (typeof presets)[number]) {
    setName(p.name)
    setUrl(p.url)
    setSecretName(p.secret)
    setHeader(p.header)
  }

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError("")
    if (!nameRe.test(name)) return setError("Name: lowercase letters, digits and dashes, starting with a letter or digit (max 32).")
    if (!/^https?:\/\//.test(url)) return setError("Address must start with http:// or https://")
    if (secretName && !secretRe.test(secretName)) return setError("Secret name looks like GITHUB_PAT: capital letters, digits, underscore.")
    if (secretValue && !secretName) return setError("Give the secret a name to store the value under.")
    if (header && !headerRe.test(header)) return setError("Key header: letters, digits and dashes, for example x-api-key.")
    setBusy(true)
    try {
      if (secretValue) {
        const policy = bearerPolicy(url)
        if (!policy) return setError("The address is not a valid URL.")
        await api.secrets.put(secretName, secretValue, policy)
      }
      await api.upstreams.add({ name, url, bearer_secret: secretName || undefined, auth_header: header || undefined })
      onDone(name)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} title="Add server" onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        <div className="cm-chips">
          <span className="cm-small cm-muted">Start from</span>
          {presets.map((p) => (
            <Button key={p.name} size="sm" onClick={() => usePreset(p)}>
              {p.label}
            </Button>
          ))}
        </div>
        {error ? <Banner title={error} /> : null}
        <TextInput label="Name" value={name} onChange={setName} placeholder="Example: github" />
        <TextInput label="Address (MCP endpoint)" value={url} onChange={setUrl} placeholder="Example: https://example.com/mcp" mono />
        <TextInput label="Secret name (optional)" value={secretName} onChange={setSecretName} placeholder="Example: GITHUB_PAT" mono />
        <TextInput label="Key header (optional)" value={header} onChange={setHeader} placeholder="Example: x-api-key" mono hint={headerHint} />
        <TextInput label="Secret value (optional)" type="password" value={secretValue} onChange={setSecretValue} hint="The value is stored encrypted and is never shown again. It can only be sent to the host of this server." />
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Add server
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

function SecretDialog({ u, onClose, onDone }: { u: Upstream | null; onClose: () => void; onDone: (text: string) => void }) {
  const [name, setName] = useState("")
  const [value, setValue] = useState("")
  const [header, setHeader] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    setName(u ? u.bearer_secret || secretNameFor(u.name) : "")
    setHeader(u?.auth_header ?? "")
    setValue("")
    setError("")
  }, [u])

  async function save(e: FormEvent) {
    e.preventDefault()
    if (!u) return
    if (!secretRe.test(name)) return setError("Secret name looks like GITHUB_PAT: capital letters, digits, underscore.")
    if (header && !headerRe.test(header)) return setError("Key header: letters, digits and dashes, for example x-api-key.")
    const headerChanged = header !== (u.auth_header ?? "")
    if (!value && !headerChanged) return setError("Paste the secret value.")
    setBusy(true)
    setError("")
    try {
      if (value) {
        // a brand-new secret is pinned to this server's host; rotating an existing one keeps its stored policy
        await api.secrets.put(name, value, u.secret_set && name === u.bearer_secret ? undefined : bearerPolicy(u.url))
      }
      const patch: { bearer_secret?: string; auth_header?: string } = {}
      if (value && name !== u.bearer_secret) patch.bearer_secret = name
      if (headerChanged) patch.auth_header = header
      if (Object.keys(patch).length) await api.upstreams.patch(u.name, patch)
      setValue("")
      onDone(value ? `Secret ${name} saved for ${u.name}.` : `Key header saved for ${u.name}.`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  async function remove() {
    if (!u?.bearer_secret) return
    setBusy(true)
    try {
      await api.secrets.remove(u.bearer_secret)
      onDone(`Secret ${u.bearer_secret} deleted.`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={u !== null} title={u ? `Key for ${u.name}` : "Key"} onClose={onClose}>
      <form onSubmit={save} className="cm-form">
        <p>
          The value is sent once over HTTPS, stored encrypted and never shown again. Saving a new value replaces the old one at once. The secret can only be sent to <code className="cm-inl">{u ? safeHost(u.url) : ""}</code>.
        </p>
        {u?.bearer_env ? (
          <p>
            This server can also use the environment variable <code className="cm-inl">{u.bearer_env}</code>. The stored secret wins.
          </p>
        ) : null}
        {error ? <Banner title={error} /> : null}
        <TextInput label="Secret name" value={name} onChange={setName} mono />
        <TextInput label="Key header (optional)" value={header} onChange={setHeader} placeholder="Example: x-api-key" mono hint={headerHint} />
        <TextInput label="Value" type="password" value={value} onChange={setValue} />
        <div className="cm-actions split">
          <span>
            {u?.secret_set && u.bearer_secret ? (
              <Button busy={busy} onClick={() => void remove()}>
                Delete stored secret
              </Button>
            ) : null}
          </span>
          <span className="cm-chips">
            <Button onClick={onClose}>Cancel</Button>
            <Button type="submit" variant="primary" busy={busy}>
              Save
            </Button>
          </span>
        </div>
      </form>
    </Dialog>
  )
}

export function Servers() {
  const [rows, setRows] = useState<Upstream[] | null>(null)
  const [error, setError] = useState("")
  const [note, setNote] = useState<{ status: BannerStatus; text: string } | null>(null)
  const [adding, setAdding] = useState(false)
  const [secretFor, setSecretFor] = useState<Upstream | null>(null)
  const [removing, setRemoving] = useState<Upstream | null>(null)
  const [testing, setTesting] = useState("")
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      setRows(await api.upstreams.list())
      setError("")
    } catch (e) {
      setError(msg(e))
    }
  }, [])

  useEffect(() => {
    void load()
    const t = setInterval(() => void load(), 10000)
    return () => clearInterval(t)
  }, [load])

  async function test(name: string) {
    setTesting(name)
    try {
      const r = await api.upstreams.test(name)
      setNote(r.ok ? { status: "success", text: `${name}: connected, ${r.tools.length} tools in ${r.millis} ms.` } : { status: "danger", text: `${name}: ${r.error || "failed"}` })
    } catch (e) {
      setNote({ status: "danger", text: `${name}: ${msg(e)}` })
    } finally {
      setTesting("")
      void load()
    }
  }

  async function toggle(u: Upstream, enabled: boolean) {
    try {
      await api.upstreams.patch(u.name, { enabled })
    } catch (e) {
      setNote({ status: "danger", text: `${u.name}: ${msg(e)}` })
    }
    void load()
  }

  async function remove() {
    if (!removing) return
    setBusy(true)
    try {
      await api.upstreams.remove(removing.name)
      setNote({ status: "success", text: `${removing.name} removed.` })
      setRemoving(null)
    } catch (e) {
      setNote({ status: "danger", text: `${removing.name}: ${msg(e)}` })
      setRemoving(null)
    } finally {
      setBusy(false)
      void load()
    }
  }

  return (
    <>
      <PageHead
        title="Servers"
        line="MCP servers Cammut connects to. Agents reach them through one address."
        action={
          <Button variant="primary" onClick={() => setAdding(true)}>
            <PlusIcon />
            Add server
          </Button>
        }
      />

      {error ? <Banner title={error} /> : null}
      {note ? <Banner status={note.status} title={note.text} /> : null}

      {rows !== null && rows.length === 0 ? (
        <div className="cm-card">
          <p className="cm-empty">Add your first server, for example GitHub.</p>
        </div>
      ) : (
        <div className="cm-card">
          <div className="cm-scroll">
            <table className="cm-tbl" aria-label="MCP servers">
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Address</th>
                  <th scope="col" className="num">
                    Tools
                  </th>
                  <th scope="col">Key</th>
                  <th scope="col">Status</th>
                  <th scope="col" className="r">
                    Enabled<span className="cm-sr">, and more actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {(rows ?? []).map((u) => {
                  const key = u.bearer_secret || u.bearer_env
                  return (
                    <tr key={u.name}>
                      <th scope="row" className="name" data-l="Name">
                        {u.name}
                      </th>
                      <td className="addrcell" data-l="Address">
                        <span className="addr" title={u.url}>
                          {u.url}
                        </span>
                      </td>
                      <td className="num" data-l="Tools">
                        {u.tools}
                      </td>
                      <td data-l="Key">
                        {u.builtin ? (
                          <Tag>Built-in</Tag>
                        ) : key ? (
                          <>
                            <span className="mono cm-small">{key}</span>
                            <br />
                            <Status kind={u.secret_set ? "ok" : "warn"}>{u.secret_set ? "Set" : "Not set"}</Status>
                          </>
                        ) : (
                          <span className="cm-muted cm-small">No key</span>
                        )}
                      </td>
                      <td data-l="Status">
                        {testing === u.name ? <Status kind="warn">Checking</Status> : <Status kind={states[u.status].kind}>{states[u.status].text}</Status>}
                        {u.status === "unreachable" && u.last_error ? (
                          <span className="sub" title={u.last_error}>
                            {u.last_error}
                          </span>
                        ) : null}
                      </td>
                      <td className="r">
                        {u.builtin ? (
                          <Tag>Always on</Tag>
                        ) : (
                          <Switch checked={u.enabled} onChange={(v) => void toggle(u, v)} label={`Enable ${u.name}`} />
                        )}
                        <Menu
                          name={u.name}
                          items={
                            u.builtin
                              ? [{ label: "Test connection", onSelect: () => void test(u.name) }]
                              : [
                                  { label: "Test connection", onSelect: () => void test(u.name) },
                                  { label: "Edit key", onSelect: () => setSecretFor(u) },
                                  { label: "Remove", onSelect: () => setRemoving(u) },
                                ]
                          }
                        />
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}

      <AddServer
        open={adding}
        onClose={() => setAdding(false)}
        onDone={(name) => {
          setAdding(false)
          void load()
          void test(name)
        }}
      />
      <SecretDialog
        u={secretFor}
        onClose={() => setSecretFor(null)}
        onDone={(text) => {
          setSecretFor(null)
          setNote({ status: "success", text })
          void load()
        }}
      />
      <Confirm
        open={removing !== null}
        title={removing ? `Remove ${removing.name}?` : "Remove server"}
        body="Agents lose its tools at once. Its stored secret is kept."
        confirmLabel="Remove"
        busy={busy}
        onClose={() => setRemoving(null)}
        onConfirm={() => void remove()}
      />
    </>
  )
}
