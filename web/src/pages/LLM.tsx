import { useCallback, useEffect, useRef, useState, type FormEvent } from "react"
import { api, ApiError, type LLMModel, type LLMPreset, type LLMProvider, type LLMQualState, type LLMRole, type LLMUsage } from "../api"
import { Banner, type BannerStatus } from "../components/Banner"
import { PlusIcon } from "../components/icons"
import { Button, Confirm, Dialog, Hint, Menu, Note, PageHead, Pick, Seg, Status, Switch, Tag, TextInput } from "../kit"

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")
const idRe = /^[a-z0-9][a-z0-9-]{0,31}$/
const money = (n: number) => "$" + (Math.round(n * 1e6) / 1e6).toString()
const priceText = (m: LLMModel) => (m.price_in_usd_per_m === null || m.price_out_usd_per_m === null ? "Unknown" : `${m.price_in_usd_per_m} / ${m.price_out_usd_per_m}`)

type Tab = "providers" | "models" | "roles" | "usage"
const tabs: { value: Tab; label: string }[] = [
  { value: "providers", label: "Providers" },
  { value: "models", label: "Models" },
  { value: "roles", label: "Roles" },
  { value: "usage", label: "Usage" },
]

const protocolOptions: { value: "openai" | "anthropic"; label: string }[] = [
  { value: "openai", label: "OpenAI-compatible (/chat/completions)" },
  { value: "anthropic", label: "Anthropic (/v1/messages)" },
]

const periodOptions: { value: "1" | "7" | "30"; label: string }[] = [
  { value: "1", label: "1 day" },
  { value: "7", label: "7 days" },
  { value: "30", label: "30 days" },
]

function hostOf(raw: string): string {
  try {
    return new URL(raw).hostname
  } catch {
    return ""
  }
}

// ---- add provider ----

function AddProvider({ open, presets, onClose, onDone }: { open: boolean; presets: LLMPreset[]; onClose: () => void; onDone: (text: string) => void }) {
  const [preset, setPreset] = useState("")
  const [id, setId] = useState("")
  const [kind, setKind] = useState<"openai" | "anthropic">("openai")
  const [url, setUrl] = useState("")
  const [secretName, setSecretName] = useState("")
  const [priv, setPriv] = useState(false)
  const [rpm, setRpm] = useState("30")
  const [conc, setConc] = useState("2")
  const [key, setKey] = useState("")
  const [confirm, setConfirm] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (!open) {
      setPreset("")
      setId("")
      setKind("openai")
      setUrl("")
      setSecretName("")
      setPriv(false)
      setRpm("30")
      setConc("2")
      setKey("")
      setConfirm("")
      setError("")
    }
  }, [open])

  function pick(pid: string) {
    setPreset(pid)
    const p = presets.find((x) => x.id === pid)
    if (!p) return
    setKind(p.kind)
    setUrl(p.base_url)
    setId(p.id.startsWith("openai-compatible") || p.id.startsWith("anthropic-compatible") ? "" : p.id)
    setSecretName(p.secret_name)
    setPriv(p.id === "agy")
    setRpm(String(p.rpm))
    setConc(String(p.max_concurrent))
  }

  const host = hostOf(url)
  const chosen = presets.find((x) => x.id === preset)
  const presetOptions = [{ value: "", label: "Custom" }, ...presets.map((p) => ({ value: p.id, label: p.label }))]

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError("")
    if (!idRe.test(id)) return setError("Id: lowercase letters, digits and dashes, starting with a letter or digit (max 32).")
    if (!host) return setError("The base URL must be an absolute http(s) address.")
    if (confirm !== host) return setError(`Type the host ${host} exactly to confirm where the key will be sent.`)
    const sentKey = key
    setKey("")
    setBusy(true)
    try {
      await api.llm.addProvider({
        id,
        kind,
        preset: preset || undefined,
        base_url: url,
        secret_name: secretName,
        allow_private: priv,
        rpm: Number(rpm),
        max_concurrent: Number(conc),
        key: sentKey || undefined,
        confirm_host: confirm,
      })
      onDone(`Provider ${id} added.${sentKey ? " The key is stored and can only be sent to " + host + "." : " No key stored yet."}`)
    } catch (err) {
      setError(msg(err) + (sentKey ? " The key field was cleared: type it again." : ""))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} title="Add provider" onClose={onClose}>
      <form onSubmit={submit} noValidate className="cm-form">
        {error ? <Banner title={error} /> : null}
        <Pick label="Preset" value={preset} options={presetOptions} onChange={pick} line={chosen?.notes} />
        <TextInput label="Id" value={id} onChange={setId} required mono placeholder="agy" />
        <Pick label="Protocol" value={kind} options={protocolOptions} onChange={setKind} />
        <TextInput label="Base URL" value={url} onChange={setUrl} required mono placeholder="https://api.example.com/v1" />
        <TextInput label="Key name" value={secretName} onChange={setSecretName} mono placeholder="PROVIDER_API_KEY" line="Leave empty to use an endpoint that needs no key." />
        <TextInput label="API key" value={key} onChange={setKey} type="password" placeholder={chosen?.key_prefix ? `${chosen.key_prefix}…` : ""} line="Stored in the vault, pinned to the host below, never shown again." />
        <TextInput label={`Type ${host || "the host"} to confirm`} value={confirm} onChange={setConfirm} required mono placeholder={host} />
        <div className="cm-grid2">
          <TextInput label="Requests per minute" value={rpm} onChange={setRpm} />
          <TextInput label="Concurrency" value={conc} onChange={setConc} />
        </div>
        <label className="cm-check">
          <input type="checkbox" checked={priv} onChange={(e) => setPriv(e.target.checked)} />
          <span>Allow a private address (loopback, LAN, Docker bridge)</span>
        </label>
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Add provider
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

// ---- edit provider limits ----

function LimitsDialog({ p, onClose, onDone }: { p: LLMProvider | null; onClose: () => void; onDone: (text: string) => void }) {
  const [rpm, setRpm] = useState("")
  const [conc, setConc] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (p) {
      setRpm(String(p.rpm))
      setConc(String(p.max_concurrent))
      setError("")
    }
  }, [p])

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!p) return
    setError("")
    const nRpm = Number(rpm)
    const nConc = Number(conc)
    if (!rpm.trim() || !Number.isFinite(nRpm) || nRpm < 0) return setError("Requests per minute must be a non-negative number.")
    if (!conc.trim() || !Number.isFinite(nConc) || nConc < 1) return setError("Concurrency must be at least 1.")
    setBusy(true)
    try {
      await api.llm.patchProvider(p.id, { rpm: nRpm, max_concurrent: nConc })
      onDone(`Limits of ${p.id} saved.`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={p !== null} title={p ? `Limits for ${p.id}` : "Limits"} onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <div className="cm-grid2">
          <TextInput label="Requests per minute" value={rpm} onChange={setRpm} />
          <TextInput label="Concurrency" value={conc} onChange={setConc} />
        </div>
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Save limits
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

// ---- price dialog ----

function PriceDialog({ m, onClose, onDone }: { m: LLMModel | null; onClose: () => void; onDone: (text: string) => void }) {
  const [pin, setPin] = useState("")
  const [pout, setPout] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (m) {
      setPin(m.price_in_usd_per_m === null ? "" : String(m.price_in_usd_per_m))
      setPout(m.price_out_usd_per_m === null ? "" : String(m.price_out_usd_per_m))
      setError("")
    }
  }, [m])

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!m) return
    setError("")
    const a = pin.trim()
    const b = pout.trim()
    if ((a === "") !== (b === "")) return setError("Give both prices, or leave both empty for unknown.")
    let price: { in: number | null; out: number | null } = { in: null, out: null }
    if (a !== "") {
      const ni = Number(a)
      const no = Number(b)
      if (!Number.isFinite(ni) || !Number.isFinite(no) || ni < 0 || no < 0) return setError("Prices must be non-negative numbers.")
      price = { in: ni, out: no }
    }
    setBusy(true)
    try {
      await api.llm.patchModel(m.provider, m.model, { price })
      onDone(`Price for ${m.provider}/${m.model} saved.`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={m !== null} title={m ? `Price for ${m.provider}/${m.model}` : "Price"} onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <p className="cm-small cm-muted">USD per million tokens. Leave both empty to keep the price unknown; budgeted roles reserve at a high ceiling until a price is set. Use 0 for a free tier.</p>
        <div className="cm-grid2">
          <TextInput label="Input (USD / 1M)" value={pin} onChange={setPin} />
          <TextInput label="Output (USD / 1M)" value={pout} onChange={setPout} />
        </div>
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Save price
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

// ---- role card ----

function RoleCard({ r, suggestions, onSaved, onNote }: { r: LLMRole; suggestions: string[]; onSaved: () => void; onNote: (s: BannerStatus, t: string) => void }) {
  const [chain, setChain] = useState<string[]>(r.chain)
  const [pick, setPick] = useState("")
  const [budget, setBudget] = useState(String(r.daily_budget_usd))
  const [rpm, setRpm] = useState(String(r.rpm))
  const [conc, setConc] = useState(String(r.max_concurrent))
  const [defTok, setDefTok] = useState(String(r.default_max_tokens))
  const [maxTok, setMaxTok] = useState(String(r.max_output_tokens))
  const [replay, setReplay] = useState(r.replay)
  const [busy, setBusy] = useState(false)
  const [unqual, setUnqual] = useState("")
  const [err, setErr] = useState("")

  useEffect(() => {
    setChain(r.chain)
    setBudget(String(r.daily_budget_usd))
    setRpm(String(r.rpm))
    setConc(String(r.max_concurrent))
    setDefTok(String(r.default_max_tokens))
    setMaxTok(String(r.max_output_tokens))
    setReplay(r.replay)
    setUnqual("")
    setErr("")
  }, [r])

  function addToChain() {
    const v = pick.trim()
    if (!v) return
    if (!v.includes("/")) return setErr("Write provider/model, for example agy/gemini-3.8-flash-medium.")
    if (chain.includes(v)) return setPick("")
    setErr("")
    setChain([...chain, v])
    setPick("")
  }

  function move(i: number, delta: number) {
    const j = i + delta
    if (j < 0 || j >= chain.length) return
    const next = [...chain]
    ;[next[i], next[j]] = [next[j], next[i]]
    setChain(next)
  }

  async function save(force: boolean) {
    setErr("")
    setUnqual("")
    const nums = [
      ["Daily budget", budget],
      ["Requests per minute", rpm],
      ["Concurrency", conc],
      ["Default max tokens", defTok],
      ["Max output tokens", maxTok],
    ] as const
    for (const [label, raw] of nums) {
      if (raw.trim() === "" || !Number.isFinite(Number(raw)) || Number(raw) < 0) return setErr(`${label} must be a non-negative number.`)
    }
    setBusy(true)
    try {
      await api.llm.putRole(r.role, {
        chain,
        daily_budget_usd: Number(budget),
        rpm: Number(rpm),
        max_concurrent: Number(conc),
        default_max_tokens: Number(defTok),
        max_output_tokens: Number(maxTok),
        replay,
        force,
      })
      onNote("success", `Role ${r.role} saved. The next call uses the new chain.`)
      onSaved()
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) setUnqual(e.message)
      else setErr(msg(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="cm-card" aria-label={`Role ${r.role}`}>
      <div className="cm-cardh">
        <h2>
          <span className="mono">{r.role}</span>
          {r.needs && r.needs.length > 0 ? <Tag>{`needs ${r.needs.join(", ")}`}</Tag> : null}
        </h2>
        <Status kind={r.daily_budget_usd > 0 && r.spent_today_usd >= r.daily_budget_usd ? "warn" : "ok"}>
          {`${money(r.spent_today_usd)}${r.daily_budget_usd > 0 ? " / " + money(r.daily_budget_usd) : ""} today`}
        </Status>
      </div>
      <div className="cm-body">
        {err ? <Banner title={err} /> : null}
        {unqual ? (
          <Note kind="warn" title={unqual}>
            <div className="cm-under">
              <Button size="sm" busy={busy} onClick={() => void save(true)}>
                Use anyway
              </Button>
            </div>
          </Note>
        ) : null}

        <div className="cm-stack">
          <span className="cm-small cm-muted">Fallback chain (first entry is primary)</span>
          {chain.length === 0 ? (
            <p className="cm-small cm-muted">{r.role === "direct" ? "Direct calls name their own model; this role only caps them." : "No model in this chain yet."}</p>
          ) : (
            <div className="cm-card">
              {chain.map((entry, i) => (
                <div key={entry} className="cm-rowline">
                  <span className="k">{i === 0 ? "Primary" : `Fallback ${i}`}</span>
                  <span className="v mono cm-small">{entry}</span>
                  <span className="cm-actions">
                    <Button size="sm" disabled={i === 0} onClick={() => move(i, -1)} aria-label={`Move ${entry} up`}>
                      Up
                    </Button>
                    <Button size="sm" disabled={i === chain.length - 1} onClick={() => move(i, 1)} aria-label={`Move ${entry} down`}>
                      Down
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setChain(chain.filter((_, k) => k !== i))} aria-label={`Remove ${entry}`}>
                      Remove
                    </Button>
                  </span>
                </div>
              ))}
            </div>
          )}
          {r.role !== "direct" ? (
            <div className="cm-bar">
              <div className="cm-field" style={{ maxWidth: "360px" }}>
                <span className="lab">
                  <label htmlFor={`add-${r.role}`}>Add model to chain</label>
                </span>
                <input
                  id={`add-${r.role}`}
                  aria-label={`Add model to ${r.role}`}
                  list={`models-for-${r.role}`}
                  className="cm-input mono"
                  placeholder="provider/model"
                  value={pick}
                  onChange={(e) => setPick(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault()
                      addToChain()
                    }
                  }}
                />
                <datalist id={`models-for-${r.role}`}>
                  {suggestions.map((s) => (
                    <option key={s} value={s} />
                  ))}
                </datalist>
              </div>
              <Button size="sm" onClick={addToChain}>
                Add
              </Button>
            </div>
          ) : null}
        </div>

        <div className="cm-grid2">
          <TextInput label="Daily budget (USD)" value={budget} onChange={setBudget} />
          <TextInput label="Requests per minute" value={rpm} onChange={setRpm} />
          <TextInput label="Concurrency" value={conc} onChange={setConc} />
          <TextInput label="Default max tokens" value={defTok} onChange={setDefTok} />
          <TextInput label="Max output tokens" value={maxTok} onChange={setMaxTok} />
        </div>

        <div className="cm-actions split">
          <label className="cm-check">
            <input type="checkbox" checked={replay} onChange={(e) => setReplay(e.target.checked)} />
            <span>Replay calls that timed out without an answer</span>
          </label>
          <Button variant="primary" size="sm" busy={busy} onClick={() => void save(false)}>
            Save role
          </Button>
        </div>
      </div>
    </section>
  )
}

// ---- page ----

export function LLM() {
  const [tab, setTab] = useState<Tab>("providers")
  const [presets, setPresets] = useState<LLMPreset[]>([])
  const [providers, setProviders] = useState<LLMProvider[] | null>(null)
  const [models, setModels] = useState<LLMModel[] | null>(null)
  const [roles, setRoles] = useState<LLMRole[] | null>(null)
  const [usage, setUsage] = useState<LLMUsage | null>(null)
  const [days, setDays] = useState<"1" | "7" | "30">("7")
  const [error, setError] = useState("")
  const [note, setNote] = useState<{ status: BannerStatus; text: string } | null>(null)
  const [adding, setAdding] = useState(false)
  const [editingLimits, setEditingLimits] = useState<LLMProvider | null>(null)
  const [removing, setRemoving] = useState<LLMProvider | null>(null)
  const [pricing, setPricing] = useState<LLMModel | null>(null)
  const [busy, setBusy] = useState("")
  const [newModelProvider, setNewModelProvider] = useState("")
  const [newModel, setNewModel] = useState("")
  const [qual, setQual] = useState<Record<string, LLMQualState["results"]>>({})
  const polls = useRef<Record<string, number>>({})

  const load = useCallback(async () => {
    try {
      const [pr, pv, mo, ro, us] = await Promise.all([api.llm.presets(), api.llm.providers(), api.llm.models(), api.llm.roles(), api.llm.usage(Number(days))])
      setPresets(pr)
      setProviders(pv)
      setModels(mo)
      setRoles(ro)
      setUsage(us)
      setNewModelProvider((cur) => cur || pv[0]?.id || "")
      setError("")
    } catch (e) {
      setError(msg(e))
    }
  }, [days])

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    return () => {
      Object.values(polls.current).forEach((id) => window.clearInterval(id))
    }
  }, [])

  const saveNote = useCallback((status: BannerStatus, text: string) => setNote({ status, text }), [])

  async function run(tag: string, fn: () => Promise<void>) {
    setBusy(tag)
    try {
      await fn()
    } catch (e) {
      saveNote("danger", msg(e))
    } finally {
      setBusy("")
      void load()
    }
  }

  async function discover(p: LLMProvider) {
    await run("disc:" + p.id, async () => {
      const r = await api.llm.discover(p.id)
      if (r.error) saveNote("danger", `${p.id}: ${r.error}`)
      else saveNote("success", `${p.id}: found ${r.found}, added ${r.added} disabled models.${r.truncated ? " List truncated." : ""}`)
    })
  }

  async function toggleProvider(p: LLMProvider, enabled: boolean) {
    await run("pv:" + p.id, async () => {
      await api.llm.patchProvider(p.id, { enabled })
    })
  }

  async function toggleModel(m: LLMModel, enabled: boolean) {
    await run("mo:" + m.provider + "/" + m.model, async () => {
      await api.llm.patchModel(m.provider, m.model, { enabled })
    })
  }

  async function addModel(e: FormEvent) {
    e.preventDefault()
    if (!newModelProvider || !newModel.trim()) return
    await run("add-model", async () => {
      await api.llm.addModel({ provider: newModelProvider, model: newModel.trim(), enabled: true })
      setNewModel("")
      saveNote("success", `Model ${newModelProvider}/${newModel.trim()} added.`)
    })
  }

  async function test(m: LLMModel) {
    const key = m.provider + "/" + m.model
    await run("test:" + key, async () => {
      const r = await api.llm.test(m.provider, m.model)
      if (r.ok) saveNote("success", `${key}: ok in ${r.ms} ms (${r.tokens_in ?? "?"} in / ${r.tokens_out ?? "?"} out).`)
      else saveNote("danger", `${key}: ${r.error || "failed"}`)
    })
  }

  async function qualify(m: LLMModel) {
    const key = m.provider + "/" + m.model
    setBusy("qualify:" + key)
    try {
      await api.llm.qualify(m.provider, m.model)
      if (polls.current[key]) window.clearInterval(polls.current[key])
      const poll = async () => {
        try {
          const st = await api.llm.qualifyState(m.provider, m.model)
          setQual((q) => ({ ...q, [key]: st.results }))
          if (st.state !== "running") {
            window.clearInterval(polls.current[key])
            delete polls.current[key]
            setBusy((cur) => (cur === "qualify:" + key ? "" : cur))
            void load()
          }
        } catch {
          window.clearInterval(polls.current[key])
          delete polls.current[key]
          setBusy((cur) => (cur === "qualify:" + key ? "" : cur))
        }
      }
      void poll()
      polls.current[key] = window.setInterval(() => void poll(), 1000)
    } catch (e) {
      saveNote("danger", msg(e))
      setBusy("")
    }
  }

  const suggestions = (models ?? []).filter((m) => m.enabled).map((m) => m.provider + "/" + m.model)
  const providerOptions = (providers ?? []).map((p) => ({ value: p.id, label: p.id }))
  const totals = usage ? Object.entries(usage.totals).sort(([a], [b]) => a.localeCompare(b)) : []

  return (
    <>
      <PageHead
        title="LLM"
        line="Model providers, catalog, role chains and daily budgets. Role changes take effect on the next call."
        action={
          <Button variant="primary" onClick={() => setAdding(true)}>
            <PlusIcon />
            Add provider
          </Button>
        }
      />

      {error ? <Banner title={error} /> : null}
      {note ? <Banner status={note.status} title={note.text} /> : null}

      <Seg label="LLM views" value={tab} options={tabs} onChange={setTab} tabs />

      {tab === "providers" ? (
        providers !== null && providers.length === 0 ? (
          <div className="cm-card">
            <p className="cm-empty">Add your first model provider, for example the Antigravity CLI bridge (agy) or OpenRouter.</p>
          </div>
        ) : (
          <div className="cm-card">
            <div className="cm-scroll">
              <table className="cm-tbl" aria-label="LLM providers">
                <thead>
                  <tr>
                    <th scope="col">Provider</th>
                    <th scope="col">Address</th>
                    <th scope="col">Key</th>
                    <th scope="col" className="num">
                      Models
                    </th>
                    <th scope="col">Limits</th>
                    <th scope="col" className="r">
                      Enabled<span className="cm-sr">, and more actions</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {(providers ?? []).map((p) => (
                    <tr key={p.id}>
                      <th scope="row" className="name" data-l="Provider">
                        {p.id}
                        <span className="sub">{p.kind}</span>
                      </th>
                      <td className="addrcell" data-l="Address">
                        <span className="addr" title={p.base_url}>
                          {p.base_url}
                        </span>
                      </td>
                      <td data-l="Key">
                        {p.secret_name ? (
                          <>
                            <span className="mono cm-small">{p.secret_name}</span>
                            <br />
                            <Status kind={p.secret_set && p.key_policy_ok ? "ok" : "warn"}>{!p.secret_set ? "Not set" : p.key_policy_ok ? "Set" : "Host mismatch"}</Status>
                          </>
                        ) : (
                          <span className="cm-muted cm-small">No key</span>
                        )}
                      </td>
                      <td className="num" data-l="Models">
                        {p.models_enabled}/{p.models}
                      </td>
                      <td className="nw cm-small" data-l="Limits">
                        {busy === "disc:" + p.id ? <Status kind="warn">Discovering</Status> : `${p.rpm}/min · ${p.max_concurrent} max`}
                      </td>
                      <td className="r">
                        <Switch checked={p.enabled} onChange={(v) => void toggleProvider(p, v)} label={`Enable provider ${p.id}`} />
                        <Menu
                          name={p.id}
                          items={[
                            { label: "Discover models", onSelect: () => void discover(p) },
                            { label: "Edit limits", onSelect: () => setEditingLimits(p) },
                            { label: "Remove", onSelect: () => setRemoving(p) },
                          ]}
                        />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )
      ) : null}

      {tab === "models" ? (
        <>
          <form onSubmit={addModel} className="cm-bar">
            {providerOptions.length > 0 ? <Pick label="Provider" value={newModelProvider} options={providerOptions} onChange={setNewModelProvider} /> : null}
            <TextInput label="Model id" value={newModel} onChange={setNewModel} mono placeholder="gemini-3.8-flash-medium" />
            <Button type="submit" busy={busy === "add-model"}>
              <PlusIcon />
              Add model
            </Button>
          </form>

          {models !== null && models.length === 0 ? (
            <div className="cm-card">
              <p className="cm-empty">No models yet. Add one above or run Discover models from a provider menu.</p>
            </div>
          ) : (
            <div className="cm-card">
              <div className="cm-scroll">
                <table className="cm-tbl" aria-label="Models">
                  <thead>
                    <tr>
                      <th scope="col">Model</th>
                      <th scope="col">Price (USD/M)</th>
                      <th scope="col">
                        Qualification{" "}
                        <Hint
                          label="model qualification"
                          text="Test call sends one small fixed prompt. Qualify runs fixed synthetic probes (chat, JSON schema, tools, streaming, long context) and stores only pass or fail verdicts."
                        />
                      </th>
                      <th scope="col" className="r">
                        Enabled<span className="cm-sr">, and more actions</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {(models ?? []).map((m) => {
                      const key = m.provider + "/" + m.model
                      const live = qual[key]
                      const quals = live && live.length > 0 ? live.map((q) => ({ ...q, at: "" })) : m.quals
                      const readyRoles = Object.entries(m.ready)
                        .filter(([, ok]) => ok)
                        .map(([r]) => r)
                      return (
                        <tr key={key}>
                          <th scope="row" className="name" data-l="Model">
                            <span className="mono cm-small">{key}</span>
                          </th>
                          <td className="nw cm-small" data-l="Price (USD/M)">
                            <Button size="sm" variant="ghost" onClick={() => setPricing(m)} aria-label={`Price of ${key}`}>
                              {priceText(m)}
                            </Button>
                          </td>
                          <td data-l="Qualification">
                            {busy === "test:" + key ? (
                              <Status kind="warn">Testing</Status>
                            ) : busy === "qualify:" + key ? (
                              <Status kind="warn">Qualifying</Status>
                            ) : quals.length === 0 ? (
                              <Status kind="idle">Not qualified</Status>
                            ) : (
                              <div className="cm-chips">
                                {quals.map((q) => (
                                  <Tag key={q.capability} warn={!q.pass}>
                                    <span title={q.detail}>
                                      {q.pass ? "PASS" : "FAIL"} {q.capability}
                                    </span>
                                  </Tag>
                                ))}
                              </div>
                            )}
                            {readyRoles.length > 0 ? <span className="sub">{`Ready: ${readyRoles.join(", ")}`}</span> : null}
                          </td>
                          <td className="r">
                            <Switch checked={m.enabled} onChange={(v) => void toggleModel(m, v)} label={`Enable model ${key}`} />
                            <Menu
                              name={key}
                              items={[
                                { label: "Test call", onSelect: () => void test(m) },
                                { label: "Qualify", onSelect: () => void qualify(m) },
                                { label: "Set price", onSelect: () => setPricing(m) },
                              ]}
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
        </>
      ) : null}

      {tab === "roles" ? (
        roles !== null && roles.length === 0 ? (
          <div className="cm-card">
            <p className="cm-empty">No roles configured yet.</p>
          </div>
        ) : (
          (roles ?? []).map((r) => <RoleCard key={r.role} r={r} suggestions={suggestions} onSaved={() => void load()} onNote={saveNote} />)
        )
      ) : null}

      {tab === "usage" ? (
        <>
          <div className="cm-bar">
            <Pick label="Period" value={days} options={periodOptions} onChange={setDays} />
          </div>
          <div className="cm-card">
            <div className="cm-scroll">
              <table className="cm-tbl" aria-label="Usage per role">
                <thead>
                  <tr>
                    <th scope="col">Role</th>
                    <th scope="col" className="num">
                      Calls
                    </th>
                    <th scope="col" className="num">
                      OK
                    </th>
                    <th scope="col" className="num">
                      Tokens in / out
                    </th>
                    <th scope="col" className="num">
                      Cost
                    </th>
                    <th scope="col">Today</th>
                  </tr>
                </thead>
                <tbody>
                  {totals.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="cm-empty">
                        No LLM calls recorded in this period.
                      </td>
                    </tr>
                  ) : (
                    totals.map(([role, t]) => {
                      const b = usage?.budgets[role]
                      return (
                        <tr key={role}>
                          <th scope="row" className="name mono" data-l="Role">
                            {role}
                          </th>
                          <td className="num" data-l="Calls">
                            {t.calls}
                          </td>
                          <td className="num" data-l="OK">
                            {t.ok}
                          </td>
                          <td className="num" data-l="Tokens in / out">
                            {t.tokens_in} / {t.tokens_out}
                          </td>
                          <td className="num" data-l="Cost">
                            {money(t.cost_micro / 1e6)}
                          </td>
                          <td className="nw cm-small" data-l="Today">
                            {b ? `${money(b.committed_micro / 1e6)}${b.budget_micro > 0 ? " / " + money(b.budget_micro / 1e6) : ""}` : "—"}
                          </td>
                        </tr>
                      )
                    })
                  )}
                </tbody>
              </table>
            </div>
          </div>

          {usage && usage.rows.length > 0 ? (
            <section className="cm-card" aria-label="Newest calls">
              <div className="cm-cardh">
                <h2>Newest calls</h2>
              </div>
              <div className="cm-body">
                <pre className="cm-code mono">
                  {usage.rows
                    .map(
                      (u) =>
                        `${u.ts}  ${u.role} -> ${u.provider}/${u.model}  ${u.ok ? "ok" : u.err_kind || u.outcome}  ${u.ms} ms  ${u.tokens_in === null ? "tokens unknown" : `${u.tokens_in}+${u.tokens_out}`}${u.translated ? "  translated" : ""}`,
                    )
                    .join("\n")}
                </pre>
              </div>
            </section>
          ) : null}
        </>
      ) : null}

      <AddProvider
        open={adding}
        presets={presets}
        onClose={() => setAdding(false)}
        onDone={(text) => {
          setAdding(false)
          saveNote("success", text)
          void load()
        }}
      />
      <LimitsDialog
        p={editingLimits}
        onClose={() => setEditingLimits(null)}
        onDone={(text) => {
          setEditingLimits(null)
          saveNote("success", text)
          void load()
        }}
      />
      <PriceDialog
        m={pricing}
        onClose={() => setPricing(null)}
        onDone={(text) => {
          setPricing(null)
          saveNote("success", text)
          void load()
        }}
      />
      <Confirm
        open={removing !== null}
        title="Remove provider"
        body={removing ? `Remove ${removing.id}? It is refused while a role chain still names it. Its stored key stays in the vault.` : ""}
        confirmLabel="Remove"
        busy={busy === "remove"}
        onClose={() => setRemoving(null)}
        onConfirm={() => {
          if (!removing) return
          const p = removing
          setRemoving(null)
          void run("remove", async () => {
            await api.llm.removeProvider(p.id)
            saveNote("success", `${p.id} removed.`)
          })
        }}
      />
    </>
  )
}
