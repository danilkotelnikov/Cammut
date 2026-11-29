import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react"
import { api, ApiError, type TokenRow } from "../api"
import { Banner } from "../components/Banner"
import { parseScopes, scopeProblem, tokenState } from "../format"
import { Button, Confirm, Hint, Note, PageHead, Pick, Scopes, Seg, Status, TextArea, TextInput } from "../kit"
import { endpointFromConsole, previewConfig, tokenEnvName, type Client } from "./setupPreview"
import { tokenStates } from "./Tokens"

// Two spellings of the same grants: the hooks call the REST API (memory/brief|recall|remember, see internal/memoryapi),
// agents call the MCP tools (memory/memory_*, see internal/memorymcp). A token needs both to serve both.
export const readScopes = ["memory/brief", "memory/recall", "memory/memory_projects", "memory/memory_brief", "memory/memory_recall", "memory/memory_history"]
export const writeScopes = ["memory/remember", "memory/memory_remember", "memory/memory_handoff", "memory/memory_confirm"]
const expiries = [
  { label: "30 days", value: String(24 * 30) },
  { label: "90 days", value: String(24 * 90) },
  { label: "1 year", value: String(24 * 365) },
  { label: "Never", value: "0" },
]
const labelRe = /^[A-Za-z0-9._-]{1,40}$/
const clients: { key: Client; label: string; file: string; reference: string; note: string }[] = [
  {
    key: "claude", label: "Claude Code", file: ".mcp.json (project scope)",
    reference: "https://code.claude.com/docs/en/mcp#environment-variable-expansion-in-mcp-json",
    note: "Requires a Claude Code version supporting remote HTTP servers and ${VAR} expansion in .mcp.json headers. Check claude --version and claude mcp get cammut; approve the project server when prompted.",
  },
  {
    key: "codex", label: "Codex CLI", file: "~/.codex/config.toml (or a trusted project's .codex/config.toml)",
    reference: "https://developers.openai.com/codex/mcp",
    note: "Requires a Codex CLI version supporting Streamable HTTP and bearer_token_env_var. Check codex --version, then /mcp; project config is loaded only for a trusted project.",
  },
  {
    key: "generic", label: "Warp or other MCP client", file: "Your client's MCP settings",
    reference: "https://modelcontextprotocol.io/specification/",
    note: "Requires a client that supports Streamable HTTP MCP with a bearer Authorization header. Warp: see adapters/warp/mcp.json.example and AGENTS.memory.md in the repo. Check the client's own version and docs; there is no universal lifecycle-hook schema.",
  },
]
const clientOptions = clients.map((c) => ({ value: c.key, label: c.label }))
// What a working connection does not prove. Each stage stays "Not verified" until a real run of the client is checked.
const stages = [
  ["Tools", "Run a read-only call to verify."],
  ["Capture", "The adapters install the hooks. This page does not."],
  ["Recall injection", "Ask for the brief by hand until a real run is checked."],
  ["Compaction", "No real client was checked."],
]

const errorText = (e: unknown) => e instanceof ApiError || e instanceof Error ? e.message : "Unexpected setup error."

export function AgentSetup() {
  const [client, setClient] = useState<Client>("claude")
  const [endpoint, setEndpoint] = useState(() => endpointFromConsole(window.location.origin))
  const endpointTouched = useRef(false)
  const [existing, setExisting] = useState("{}")
  const [rows, setRows] = useState<TokenRow[] | null>(null)
  const [label, setLabel] = useState("")
  const [writes, setWrites] = useState(false)
  const [extra, setExtra] = useState("")
  const [hours, setHours] = useState(String(24 * 30))
  const [reveal, setReveal] = useState<string | null>(null)
  const [revoking, setRevoking] = useState<TokenRow | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const [notice, setNotice] = useState("")
  const selected = clients.find((x) => x.key === client)!
  const scopes = useMemo(() => [...readScopes, ...(writes ? writeScopes : []), ...parseScopes(extra)], [writes, extra])

  const load = useCallback(async () => {
    try {
      setRows(await api.tokens.list())
    } catch (e) {
      setError(`Cannot list credentials: ${errorText(e)}`)
    }
  }, [])
  useEffect(() => { void load() }, [load])
  useEffect(() => {
    // On the private tunnel the page origin is loopback; the server tells us the public origin it was started with.
    api.me().then((m) => { if (!endpointTouched.current) setEndpoint(endpointFromConsole(window.location.origin, m.site_origin)) }, () => {})
  }, [])

  const preview = useMemo(() => {
    try {
      return { result: previewConfig(client, endpoint, existing), problem: "" }
    } catch (e) {
      return { result: null, problem: errorText(e) }
    }
  }, [client, endpoint, existing])

  function selectClient(value: Client) {
    setClient(value)
    setExisting(value === "codex" || value === "generic" ? "" : "{}")
    setReveal(null) // never carry a plaintext credential to another client's setup
    setError("")
    setNotice("")
  }

  async function createToken(e: FormEvent) {
    e.preventDefault()
    setError("")
    setNotice("")
    if (!labelRe.test(label)) return setError("Token label must be 1–40 letters, digits, . _ or -.")
    const bad = scopeProblem(scopes)
    if (bad) return setError(bad)
    setBusy(true)
    try {
      const h = Number(hours)
      const created = await api.tokens.create({ label, scopes: [...new Set(scopes)], ...(h > 0 ? { expires_in_hours: h } : {}) })
      setReveal(created.token)
      setLabel("")
      await load()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  async function revoke() {
    if (!revoking) return
    setBusy(true)
    try {
      await api.tokens.revoke(revoking.label)
      setRows((current) => current?.map((t) => t.id === revoking.id ? { ...t, revoked: true } : t) ?? null)
      setNotice(`${revoking.label} revoked on the server. Remove only its Cammut client entry; other servers and hooks remain untouched.`)
      setRevoking(null)
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <PageHead title="Agent setup" line="Connect one client at a time." hint="A working MCP connection grants tools. It does not install capture hooks or prove memory restoration." />
      {error ? <Banner title={error} /> : null}
      {notice ? <Banner status="success" title={notice} /> : null}
      <Note kind="warn" title="MCP access alone is not automatic memory.">
        <Hint
          label="automatic memory"
          text="Explicit notes and handoffs belong to Cammut. Inferred long-term extraction belongs to Hindsight. The Claude Code and Codex adapters inject the project brief at session start. Warp has no hooks, so it relies on the instructions in adapters/warp/AGENTS.memory.md. Until a real run of each client is checked, ask for the project brief when you resume."
        />
      </Note>
      <section className="cm-card" aria-label="Client capabilities">
        {stages.map(([name, how]) => (
          <div key={name} className="cm-rowline">
            <span className="k">{name}</span>
            <span className="v cm-muted">{how}</span>
            <Status kind="idle">Not verified</Status>
          </div>
        ))}
      </section>

      <section className="cm-card" aria-label="Client connection">
        <div className="cm-body">
          <Seg label="Choose client" wide value={client} onChange={selectClient} options={clientOptions} />
          <p className="cm-text">
            {selected.note}{" "}
            <a className="cm-link" href={selected.reference} target="_blank" rel="noreferrer noopener">
              Official configuration reference
            </a>
          </p>
          <TextInput
            label="MCP endpoint"
            mono
            value={endpoint}
            onChange={(v) => { endpointTouched.current = true; setEndpoint(v) }}
            hint="This is the public address, and the private console listener is a different one. The private SSH-tunnel console on port 7422 does not serve /mcp. Use the public HTTPS endpoint, or a separately verified MCP tunnel to port 7421."
          />
        </div>
      </section>

      <section className="cm-card" aria-label="Step 1">
        <div className="cm-cardh">
          <h2>
            <span className="cm-step">Step 1</span>{" "}
            Create a credential for {selected.label}{" "}
            <Hint label="the credential" text="The default is read-only memory (brief, recall, projects) for both the hooks and the MCP tools. Optional writes and additional scopes must be chosen explicitly. Scope controls tools, not project isolation." />
          </h2>
        </div>
        <form className="cm-body" onSubmit={(e) => void createToken(e)}>
          <TextInput label="Token label" value={label} onChange={setLabel} maxLength={40} placeholder={`Example: ${client}-owner`} />
          <label className="cm-check">
            <input type="checkbox" checked={writes} onChange={(e) => setWrites(e.target.checked)} />
            Permit explicit note and handoff writes
          </label>
          <TextArea
            label="Additional scopes (optional)"
            value={extra}
            onChange={setExtra}
            rows={2}
            placeholder="Example: server/one_tool"
            hint="One server/tool per scope, separated by spaces or commas. A wildcard may permit writes; inspect the actual tool before granting it."
          />
          <Pick label="Token expires after" value={hours} onChange={setHours} options={expiries} line="After that date hooks and tools get 403 and memory stops without a notice." />
          <div className="cm-field">
            <span className="lab">Grant</span>
            <span className="cm-chips">
              <Scopes list={scopes} />
            </span>
          </div>
          <div>
            <Button type="submit" variant="primary" busy={busy} disabled={reveal !== null}>
              Create token
            </Button>
          </div>
          {reveal !== null ? (
            <Note kind="warn" label="One-time token" quiet>
              <span className="cm-stack">
                <b>One-time credential. Save it privately now.</b>
                <code className="cm-secret mono" data-testid="setup-token-plaintext">
                  {reveal}
                </code>
                <span>
                  Set <code className="cm-inl">{tokenEnvName(client)}</code> in the client process environment. Do not paste the token into a config file, URL, command history or ticket. Cammut stores only a hash.
                </span>
                <span>
                  <Button size="sm" onClick={() => setReveal(null)}>
                    I saved the token
                  </Button>
                </span>
              </span>
            </Note>
          ) : null}
        </form>
      </section>

      <section className="cm-card" aria-label="Step 2">
        <div className="cm-cardh">
          <h2>
            <span className="cm-step">Step 2</span>{" "}
            Preview, then install by hand{" "}
            <Hint label="the preview" text="Back up the original file yourself. This page only calculates a local preview; it reads no file and writes no hooks or config. Avoid pasting an existing file containing secrets." />
          </h2>
        </div>
        <div className="cm-body">
          <div className="cm-field">
            <span className="lab">Target</span>
            <span>{selected.file}</span>
          </div>
          {preview.problem ? <Banner title={preview.problem} /> : null}
          {client === "generic" ? (
            <p className="cm-text">
              Configure Streamable HTTP to the endpoint above and an <code className="cm-inl">Authorization: Bearer &lt;token from {tokenEnvName(client)}&gt;</code> header using your client's supported secure secret mechanism. No generic config or lifecycle hook can be installed safely.
            </p>
          ) : (
            <>
              <TextArea label="Existing config (local preview only)" value={existing} onChange={setExisting} rows={5} />
              {preview.result ? (
                <div className="cm-grid2">
                  <div className="cm-field">
                    <span className="lab">Install preview</span>
                    <pre aria-label="Install preview" tabIndex={0} className="cm-code">
                      {preview.result.install}
                    </pre>
                  </div>
                  <div className="cm-field">
                    <span className="lab">
                      Uninstall preview (original input)
                      <Hint
                        right
                        label="installing and uninstalling"
                        text="Install only after reviewing a diff and preserving a backup. Codex previews append a block and do not validate the entire TOML document; validate it with your installed client before use. Uninstall later by removing just the cammut MCP entry (for Codex, the marked block); do not restore a stale whole-file preview after unrelated edits. Revoke its token separately."
                      />
                    </span>
                    <pre aria-label="Uninstall preview" tabIndex={0} className="cm-code">
                      {preview.result.uninstall || "(empty file)"}
                    </pre>
                  </div>
                </div>
              ) : null}
            </>
          )}
        </div>
      </section>

      <section className="cm-card" aria-label="Step 3">
        <div className="cm-cardh">
          <h2>
            <span className="cm-step">Step 3</span>{" "}
            Verify tools, then memory
          </h2>
        </div>
        <div className="cm-body cm-text">
          <p>
            In the client, inspect its MCP connection and call the read-only <code className="cm-inl">cammut_call</code> tool with <code className="cm-inl">{'{"tool":"memory/memory_projects","arguments":{}}'}</code>. A successful response verifies that one read-only tool call. It does not verify capture or recall injection.
          </p>
          <p className="cm-muted">
            Manual continuation: call <code className="cm-inl">cammut_call</code> for <code className="cm-inl">memory/memory_brief</code> with the explicit project argument and check that the brief matches the current project before acting.
          </p>
        </div>
      </section>

      <section className="cm-card" aria-label="Credentials">
        <div className="cm-cardh">
          <h2>Credentials</h2>
        </div>
        {rows === null ? (
          <p className="cm-empty">Checking credentials</p>
        ) : rows.length === 0 ? (
          <p className="cm-empty">Client tokens appear here after you create one.</p>
        ) : (
          rows.map((t) => {
            const state = tokenState(t)
            return (
              <div key={t.id} className="cm-rowline">
                <span className="k strong">{t.label}</span>
                <span className="v">
                  <Status kind={tokenStates[state].kind}>{tokenStates[state].text}</Status> <Scopes list={t.scopes} none="No scopes" />
                </span>
                {state !== "revoked" ? (
                  <Button size="sm" aria-label={`Revoke ${t.label}`} onClick={() => setRevoking(t)}>
                    Revoke
                  </Button>
                ) : (
                  <span />
                )}
              </div>
            )
          })
        )}
      </section>
      <Confirm
        open={revoking !== null}
        title={revoking ? `Revoke ${revoking.label}?` : "Revoke client token"}
        body="The client loses access immediately. Other tokens, MCP servers and hooks remain unchanged."
        confirmLabel="Revoke"
        busy={busy}
        onClose={() => setRevoking(null)}
        onConfirm={() => void revoke()}
      />
    </>
  )
}
