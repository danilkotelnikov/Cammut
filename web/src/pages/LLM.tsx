import { useCallback, useEffect, useRef, useState, type FormEvent } from "react"
import { Button, Chip, Input, Label, Switch, Table, TextField } from "@heroui/react"
import { api, ApiError, type LLMModel, type LLMPreset, type LLMProvider, type LLMQualState, type LLMRole, type LLMUsage } from "../api"
import { Banner, type BannerStatus } from "../components/Banner"
import { Confirm, Dialog } from "../components/Dialog"

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")
const idRe = /^[a-z0-9][a-z0-9-]{0,31}$/
const money = (n: number) => "$" + (Math.round(n * 1e6) / 1e6).toString()
const priceText = (m: LLMModel) => (m.price_in_usd_per_m === null || m.price_out_usd_per_m === null ? "unknown (budget reserves high)" : `${m.price_in_usd_per_m} / ${m.price_out_usd_per_m}`)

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

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError("")
    if (!idRe.test(id)) return setError("Id: lowercase letters, digits and dashes, starting with a letter or digit (max 32).")
    if (!host) return setError("The base URL must be an absolute http(s) address.")
    if (confirm !== host) return setError(`Type the host ${host} exactly to confirm where the key will be sent.`)
    const sentKey = key
    setKey("") // the field is cleared the moment the form is submitted, success or not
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
      onDone(`Provider ${id} added.${sentKey ? " The key is stored and can only be sent to " + host + "." : " No key stored yet: add one with the CLI or the Servers page."}`)
    } catch (err) {
      setError(msg(err) + (sentKey ? " The key field was cleared: type it again." : ""))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} title="Add provider" onClose={onClose}>
      <form onSubmit={submit} className="flex flex-col gap-3">
        {error ? <Banner title={error} /> : null}
        <label className="flex flex-col gap-1 text-sm">
          <span>Start from</span>
          <select aria-label="Preset" className="rounded-md border border-current/30 bg-transparent px-2 py-1.5" value={preset} onChange={(e) => pick(e.target.value)}>
            <option value="">(custom)</option>
            {presets.map((p) => (
              <option key={p.id} value={p.id}>
                {p.label}
              </option>
            ))}
          </select>
        </label>
        {chosen?.notes ? <p className="text-xs opacity-70">{chosen.notes}</p> : null}
        <TextField isRequired value={id} onChange={setId}>
          <Label>Id</Label>
          <Input autoComplete="off" spellCheck={false} />
        </TextField>
        <label className="flex flex-col gap-1 text-sm">
          <span>Protocol</span>
          <select aria-label="Protocol" className="rounded-md border border-current/30 bg-transparent px-2 py-1.5" value={kind} onChange={(e) => setKind(e.target.value as "openai" | "anthropic")}>
            <option value="openai">OpenAI-compatible (/chat/completions)</option>
            <option value="anthropic">Anthropic-compatible (/v1/messages)</option>
          </select>
        </label>
        <TextField isRequired value={url} onChange={setUrl}>
          <Label>Base URL (the API root before /chat/completions)</Label>
          <Input autoComplete="off" spellCheck={false} placeholder="https://example.com/v1" />
        </TextField>
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={priv} onChange={(e) => setPriv(e.target.checked)} aria-label="Private address" />
          Private address (loopback, LAN or docker network; cleartext http allowed only there)
        </label>
        <TextField value={secretName} onChange={setSecretName}>
          <Label>Secret name in the vault</Label>
          <Input autoComplete="off" spellCheck={false} />
        </TextField>
        <TextField type="password" value={key} onChange={setKey}>
          <Label>API key (stored encrypted, never shown again)</Label>
          <Input autoComplete="new-password" />
        </TextField>
        <div className="grid grid-cols-2 gap-3">
          <TextField value={rpm} onChange={setRpm}>
            <Label>Requests per minute</Label>
            <Input inputMode="numeric" />
          </TextField>
          <TextField value={conc} onChange={setConc}>
            <Label>At a time</Label>
            <Input inputMode="numeric" />
          </TextField>
        </div>
        <div className="rounded-lg border border-current/20 px-3 py-2 text-sm">
          <p>
            The key will be sent only to <span className="mono font-medium">{host || "(enter a URL)"}</span>. Saving a key means the provider's operator receives it with every call, and
            Test and Discover send it too.
          </p>
          <TextField value={confirm} onChange={setConfirm}>
            <Label>Type the host to confirm</Label>
            <Input autoComplete="off" spellCheck={false} />
          </TextField>
        </div>
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onPress={onClose}>
            Cancel
          </Button>
          <Button type="submit" isPending={busy}>
            Add provider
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
  const [error, setError] = useState("")
  useEffect(() => {
    setPin(m && m.price_in_usd_per_m !== null ? String(m.price_in_usd_per_m) : "")
    setPout(m && m.price_out_usd_per_m !== null ? String(m.price_out_usd_per_m) : "")
    setError("")
  }, [m])
  async function save(e: FormEvent) {
    e.preventDefault()
    if (!m) return
    const unknown = pin.trim() === "" && pout.trim() === ""
    if (!unknown && (pin.trim() === "" || pout.trim() === "" || Number.isNaN(Number(pin)) || Number.isNaN(Number(pout)) || Number(pin) < 0 || Number(pout) < 0)) {
      return setError("Give both prices as non-negative numbers (0 = free), or leave both empty for unknown.")
    }
    try {
      await api.llm.patchModel(m.provider, m.model, { price: unknown ? { in: null, out: null } : { in: Number(pin), out: Number(pout) } })
      onDone(`Price of ${m.provider}/${m.model} saved.`)
    } catch (err) {
      setError(msg(err))
    }
  }
  return (
    <Dialog open={m !== null} title={m ? `Price of ${m.model}` : "Price"} onClose={onClose}>
      <form onSubmit={save} className="flex flex-col gap-3">
        <p className="text-sm opacity-70">US dollars per million tokens. Empty means unknown: budgets then reserve at a high ceiling price. 0 means free.</p>
        {error ? <Banner title={error} /> : null}
        <TextField value={pin} onChange={setPin}>
          <Label>Input price</Label>
          <Input inputMode="decimal" />
        </TextField>
        <TextField value={pout} onChange={setPout}>
          <Label>Output price</Label>
          <Input inputMode="decimal" />
        </TextField>
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onPress={onClose}>
            Cancel
          </Button>
          <Button type="submit">Save price</Button>
        </div>
      </form>
    </Dialog>
  )
}

// ---- roles ----

function RoleCard({ r, suggestions, onSaved, onNote }: { r: LLMRole; suggestions: string[]; onSaved: () => void; onNote: (status: BannerStatus, text: string) => void }) {
  const [chain, setChain] = useState(r.chain.join(", "))
  const [conc, setConc] = useState(String(r.max_concurrent))
  const [rpm, setRpm] = useState(String(r.rpm))
  const [budget, setBudget] = useState(String(r.daily_budget_usd))
  const [defMax, setDefMax] = useState(String(r.default_max_tokens))
  const [maxOut, setMaxOut] = useState(String(r.max_output_tokens))
  const [replay, setReplay] = useState(r.replay)
  const [force, setForce] = useState(false)
  const [error, setError] = useState("")
  const [busy, setBusy] = useState(false)
  const listId = "models-for-" + r.role

  useEffect(() => {
    setChain(r.chain.join(", "))
    setConc(String(r.max_concurrent))
    setRpm(String(r.rpm))
    setBudget(String(r.daily_budget_usd))
    setDefMax(String(r.default_max_tokens))
    setMaxOut(String(r.max_output_tokens))
    setReplay(r.replay)
  }, [r])

  async function save(e: FormEvent) {
    e.preventDefault()
    setError("")
    const entries = chain.split(",").map((s) => s.trim()).filter(Boolean)
    if (entries.some((s) => !s.includes("/"))) return setError("Chain entries look like provider/model, separated by commas. The first one is tried first.")
    const nums = [conc, rpm, budget, defMax, maxOut]
    if (nums.some((n) => n.trim() === "" || !Number.isFinite(Number(n)) || Number(n) < 0)) return setError("Every number must be filled in and not negative (a budget of 0 means no cap).")
    setBusy(true)
    try {
      await api.llm.putRole(r.role, {
        chain: entries,
        max_concurrent: Number(conc),
        rpm: Number(rpm),
        daily_budget_usd: Number(budget),
        default_max_tokens: Number(defMax),
        max_output_tokens: Number(maxOut),
        replay,
        force: force || undefined,
      })
      setForce(false)
      onNote("success", `Role ${r.role} now uses ${entries.join(" → ")}. No restart needed.`)
      onSaved()
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  const hindsight = r.needs !== null && r.needs.length > 0
  return (
    <form onSubmit={save} aria-label={`Role ${r.role}`} className="flex flex-col gap-2 rounded-lg border border-current/20 px-3 py-3">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h3 className="font-medium">{r.role}</h3>
        <span className="text-xs opacity-70">
          today {money(r.spent_today_usd)}
          {r.daily_budget_usd > 0 ? ` of ${money(r.daily_budget_usd)}` : " (no cap)"}
        </span>
      </div>
      {hindsight ? <p className="text-xs opacity-70">Needs: {r.needs?.join(", ").replace(/\|/g, " or ")}. A model that has not passed it is refused unless you tick "use anyway".</p> : null}
      {r.unqualified.length > 0 ? (
        <p className="text-xs text-amber-700 dark:text-amber-400">Not qualified in this chain: {r.unqualified.join(", ")}</p>
      ) : null}
      {error ? <Banner title={error} /> : null}
      <datalist id={listId}>
        {suggestions.map((s) => (
          <option key={s} value={s} />
        ))}
      </datalist>
      <label className="flex flex-col gap-1 text-sm">
        <span>Chain (first = primary)</span>
        <input aria-label={`Chain for ${r.role}`} list={listId} className="mono rounded-md border border-current/30 bg-transparent px-2 py-1.5" value={chain} onChange={(e) => setChain(e.target.value)} spellCheck={false} />
      </label>
      <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
        <TextField value={conc} onChange={setConc} aria-label={`In flight for ${r.role}`}>
          <Label>In flight</Label>
          <Input inputMode="numeric" />
        </TextField>
        <TextField value={rpm} onChange={setRpm} aria-label={`Requests per minute for ${r.role}`}>
          <Label>Per minute</Label>
          <Input inputMode="numeric" />
        </TextField>
        <TextField value={budget} onChange={setBudget} aria-label={`Daily budget for ${r.role}`}>
          <Label>Budget / day (USD)</Label>
          <Input inputMode="decimal" />
        </TextField>
        <TextField value={defMax} onChange={setDefMax} aria-label={`Default output tokens for ${r.role}`}>
          <Label>Default max tokens</Label>
          <Input inputMode="numeric" />
        </TextField>
        <TextField value={maxOut} onChange={setMaxOut} aria-label={`Output ceiling for ${r.role}`}>
          <Label>Output ceiling</Label>
          <Input inputMode="numeric" />
        </TextField>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-4 text-sm">
          <label className="flex items-center gap-2">
            <input type="checkbox" checked={replay} onChange={(e) => setReplay(e.target.checked)} aria-label={`Replay unanswered requests for ${r.role}`} />
            Replay requests that were sent but never answered (can double-charge)
          </label>
          {hindsight ? (
            <label className="flex items-center gap-2">
              <input type="checkbox" checked={force} onChange={(e) => setForce(e.target.checked)} aria-label={`Use anyway for ${r.role}`} />
              Use anyway (skip the qualification check)
            </label>
          ) : null}
        </div>
        <Button type="submit" size="sm" isPending={busy}>
          Save {r.role}
        </Button>
      </div>
    </form>
  )
}

// ---- the page ----

export function LLM() {
  const [providers, setProviders] = useState<LLMProvider[] | null>(null)
  const [models, setModels] = useState<LLMModel[] | null>(null)
  const [roles, setRoles] = useState<LLMRole[] | null>(null)
  const [presets, setPresets] = useState<LLMPreset[]>([])
  const [usage, setUsage] = useState<LLMUsage | null>(null)
  const [days, setDays] = useState(7)
  const [error, setError] = useState("")
  const [note, setNote] = useState<{ status: BannerStatus; text: string } | null>(null)
  const [adding, setAdding] = useState(false)
  const [pricing, setPricing] = useState<LLMModel | null>(null)
  const [removing, setRemoving] = useState<LLMProvider | null>(null)
  const [busy, setBusy] = useState("")
  const [qual, setQual] = useState<Record<string, LLMQualState["results"]>>({})
  const [newModel, setNewModel] = useState("")
  const [newModelProvider, setNewModelProvider] = useState("")
  const mounted = useRef(true)
  const saveNote = (status: BannerStatus, text: string) => setNote({ status, text })

  const load = useCallback(async () => {
    try {
      const [p, m, r, u] = await Promise.all([api.llm.providers(), api.llm.models(), api.llm.roles(), api.llm.usage(days)])
      if (!mounted.current) return
      setProviders(p)
      setModels(m)
      setRoles(r)
      setUsage(u)
      setError("")
    } catch (e) {
      if (mounted.current) setError(msg(e))
    }
  }, [days])

  useEffect(() => {
    mounted.current = true
    void api.llm.presets().then((p) => mounted.current && setPresets(p)).catch(() => {})
    return () => {
      mounted.current = false
    }
  }, [])
  useEffect(() => {
    void load()
  }, [load])

  async function run(key: string, fn: () => Promise<void>) {
    setBusy(key)
    try {
      await fn()
    } catch (e) {
      saveNote("danger", msg(e))
    } finally {
      if (mounted.current) setBusy("")
      void load()
    }
  }

  const discover = (p: LLMProvider) =>
    run("discover:" + p.id, async () => {
      const r = await api.llm.discover(p.id)
      saveNote(r.error ? "danger" : "success", r.error ? `${p.id}: ${r.error}` : `${p.id}: found ${r.found} models, added ${r.added} as disabled with unknown prices${r.skipped ? `, skipped ${r.skipped} unusable ids` : ""}.`)
    })

  const test = (m: LLMModel) =>
    run("test:" + m.provider + "/" + m.model, async () => {
      const r = await api.llm.test(m.provider, m.model)
      saveNote(r.ok ? "success" : "danger", r.ok ? `${m.provider}/${m.model}: ok in ${r.ms} ms${r.tokens_in !== null ? `, tokens ${r.tokens_in}+${r.tokens_out}` : ""}.` : `${m.provider}/${m.model}: ${r.error}`)
    })

  async function qualify(m: LLMModel) {
    const key = m.provider + "/" + m.model
    setBusy("qualify:" + key)
    setQual((q) => ({ ...q, [key]: [] }))
    try {
      await api.llm.qualify(m.provider, m.model)
      for (let i = 0; i < 600 && mounted.current; i++) {
        const s = await api.llm.qualifyState(m.provider, m.model)
        setQual((q) => ({ ...q, [key]: s.results }))
        if (s.state !== "running") break
        await new Promise((r) => setTimeout(r, 1500))
      }
      saveNote("success", `${key}: qualification finished.`)
    } catch (e) {
      saveNote("danger", `${key}: ${msg(e)}`)
    } finally {
      if (mounted.current) setBusy("")
      void load()
    }
  }

  const toggleModel = (m: LLMModel, enabled: boolean) => run("m:" + m.provider + m.model, () => api.llm.patchModel(m.provider, m.model, { enabled }))
  const toggleProvider = (p: LLMProvider, enabled: boolean) => run("p:" + p.id, () => api.llm.patchProvider(p.id, { enabled }))

  async function addModel(e: FormEvent) {
    e.preventDefault()
    const prov = newModelProvider || providers?.[0]?.id || ""
    if (!prov || !newModel.trim()) return saveNote("danger", "Pick a provider and type a model id.")
    await run("addmodel", async () => {
      await api.llm.addModel({ provider: prov, model: newModel.trim() })
      setNewModel("")
      saveNote("success", `Model ${prov}/${newModel.trim()} added (disabled, price unknown).`)
    })
  }

  const suggestions = (models ?? []).filter((m) => m.enabled).map((m) => m.provider + "/" + m.model)
  const totals = usage ? Object.entries(usage.totals).sort(([a], [b]) => a.localeCompare(b)) : []

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">LLM</h1>
          <p className="text-sm opacity-70">One place decides which model serves which job. Changing a role's chain takes effect at once; Hindsight needs no restart.</p>
        </div>
        <Button onPress={() => setAdding(true)}>Add provider</Button>
      </div>
      {error ? <Banner title={error} /> : null}
      {note ? <Banner status={note.status} title={note.text} /> : null}

      <section aria-label="Providers" className="flex flex-col gap-2">
        <h2 className="text-lg font-medium">Providers</h2>
        <Table>
          <Table.ScrollContainer>
            <Table.Content aria-label="Providers" className="min-w-[860px]">
              <Table.Header>
                <Table.Column isRowHeader>Provider</Table.Column>
                <Table.Column>Host</Table.Column>
                <Table.Column>Key</Table.Column>
                <Table.Column>Limits</Table.Column>
                <Table.Column>Models</Table.Column>
                <Table.Column>Actions</Table.Column>
              </Table.Header>
              <Table.Body items={providers ?? []} dependencies={[busy]}>
                {(p: LLMProvider) => (
                  <Table.Row id={p.id}>
                    <Table.Cell>
                      <div className="flex flex-col">
                        <span className="font-medium">{p.id}</span>
                        <span className="text-xs opacity-60">{p.kind}</span>
                      </div>
                    </Table.Cell>
                    <Table.Cell>
                      <span className="mono text-xs">{p.host}</span>
                    </Table.Cell>
                    <Table.Cell>
                      {p.secret_name === "" ? (
                        <span className="text-xs opacity-60">no key needed</span>
                      ) : !p.secret_set ? (
                        <Chip color="warning" variant="soft" size="sm">
                          {p.secret_name} missing
                        </Chip>
                      ) : p.key_policy_ok ? (
                        <Chip color="success" variant="soft" size="sm">
                          key stored, pinned to host
                        </Chip>
                      ) : (
                        <Chip color="danger" variant="soft" size="sm">
                          key not allowed for this host
                        </Chip>
                      )}
                    </Table.Cell>
                    <Table.Cell>
                      <LimitEditor p={p} onSaved={() => void load()} onNote={saveNote} />
                    </Table.Cell>
                    <Table.Cell>
                      {p.models_enabled}/{p.models}
                    </Table.Cell>
                    <Table.Cell>
                      <div className="flex flex-wrap items-center gap-2">
                        <Button size="sm" variant="secondary" isPending={busy === "discover:" + p.id} onPress={() => void discover(p)}>
                          Discover models
                        </Button>
                        <Switch isSelected={p.enabled} onChange={(v) => void toggleProvider(p, v)} aria-label={`Enable provider ${p.id}`}>
                          <Switch.Content>
                            <Switch.Control>
                              <Switch.Thumb />
                            </Switch.Control>
                          </Switch.Content>
                        </Switch>
                        <Button size="sm" variant="danger" onPress={() => setRemoving(p)}>
                          Remove
                        </Button>
                      </div>
                    </Table.Cell>
                  </Table.Row>
                )}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table>
      </section>

      <section aria-label="Models" className="flex flex-col gap-2">
        <h2 className="text-lg font-medium">Models</h2>
        <form onSubmit={addModel} className="flex flex-wrap items-end gap-2">
          <label className="flex flex-col gap-1 text-sm">
            <span>Provider</span>
            <select aria-label="Provider for a new model" className="rounded-md border border-current/30 bg-transparent px-2 py-1.5" value={newModelProvider} onChange={(e) => setNewModelProvider(e.target.value)}>
              {(providers ?? []).map((p) => (
                <option key={p.id} value={p.id}>
                  {p.id}
                </option>
              ))}
            </select>
          </label>
          <TextField value={newModel} onChange={setNewModel} aria-label="New model id">
            <Label>Model id</Label>
            <Input autoComplete="off" spellCheck={false} placeholder="meta/llama-3.3-70b-instruct" />
          </TextField>
          <Button type="submit" size="sm" variant="secondary">
            Add model
          </Button>
        </form>
        <Table>
          <Table.ScrollContainer>
            <Table.Content aria-label="Models" className="min-w-[980px]">
              <Table.Header>
                <Table.Column isRowHeader>Model</Table.Column>
                <Table.Column>Enabled</Table.Column>
                <Table.Column>Price (USD/M in / out)</Table.Column>
                <Table.Column>Qualification</Table.Column>
                <Table.Column>Actions</Table.Column>
              </Table.Header>
              <Table.Body items={models ?? []} dependencies={[busy, qual]}>
                {(m: LLMModel) => {
                  const key = m.provider + "/" + m.model
                  const live = qual[key]
                  return (
                    <Table.Row id={key}>
                      <Table.Cell>
                        <span className="mono text-xs">{key}</span>
                      </Table.Cell>
                      <Table.Cell>
                        <Switch isSelected={m.enabled} onChange={(v) => void toggleModel(m, v)} aria-label={`Enable model ${key}`}>
                          <Switch.Content>
                            <Switch.Control>
                              <Switch.Thumb />
                            </Switch.Control>
                          </Switch.Content>
                        </Switch>
                      </Table.Cell>
                      <Table.Cell>
                        <Button size="sm" variant="ghost" onPress={() => setPricing(m)} aria-label={`Price of ${key}`}>
                          {priceText(m)}
                        </Button>
                      </Table.Cell>
                      <Table.Cell>
                        <div className="flex max-w-[360px] flex-wrap gap-1">
                          {(live && live.length > 0 ? live.map((q) => ({ ...q, at: "" })) : m.quals).map((q) => (
                            <Chip key={q.capability} color={q.pass ? "success" : "danger"} variant="soft" size="sm">
                              <span title={q.detail}>
                                {q.pass ? "PASS" : "FAIL"} {q.capability}
                              </span>
                            </Chip>
                          ))}
                          {m.quals.length === 0 && !(live && live.length > 0) ? <span className="text-xs opacity-60">not qualified</span> : null}
                        </div>
                        {Object.entries(m.ready).length > 0 ? (
                          <p className="mt-1 text-xs opacity-70">ready for: {Object.entries(m.ready).filter(([, ok]) => ok).map(([r]) => r).join(", ") || "no Hindsight role yet"}</p>
                        ) : null}
                      </Table.Cell>
                      <Table.Cell>
                        <div className="flex flex-wrap gap-2">
                          <Button size="sm" variant="secondary" isPending={busy === "test:" + key} onPress={() => void test(m)}>
                            Test call
                          </Button>
                          <Button size="sm" variant="secondary" isPending={busy === "qualify:" + key} onPress={() => void qualify(m)}>
                            Qualify
                          </Button>
                        </div>
                      </Table.Cell>
                    </Table.Row>
                  )
                }}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table>
        <p className="text-xs opacity-70">
          Test call sends one tiny fixed prompt. Qualify sends fixed synthetic prompts (plain chat, structured output, tool calls, streaming, a long context) and keeps only the verdicts; it uses the provider's quota, and the key is sent to the provider you approved.
        </p>
      </section>

      <section aria-label="Roles" className="flex flex-col gap-2">
        <h2 className="text-lg font-medium">Roles</h2>
        {(roles ?? []).map((r) => (
          <RoleCard key={r.role} r={r} suggestions={suggestions} onSaved={() => void load()} onNote={saveNote} />
        ))}
      </section>

      <section aria-label="Usage" className="flex flex-col gap-2">
        <div className="flex items-center justify-between">
          <h2 className="text-lg font-medium">Usage and budget</h2>
          <label className="flex items-center gap-2 text-sm">
            <span>Period</span>
            <select aria-label="Usage period" className="rounded-md border border-current/30 bg-transparent px-2 py-1.5" value={days} onChange={(e) => setDays(Number(e.target.value))}>
              <option value={1}>1 day</option>
              <option value={7}>7 days</option>
              <option value={30}>30 days</option>
            </select>
          </label>
        </div>
        <Table>
          <Table.ScrollContainer>
            <Table.Content aria-label="Usage per role" className="min-w-[700px]">
              <Table.Header>
                <Table.Column isRowHeader>Role</Table.Column>
                <Table.Column>Calls</Table.Column>
                <Table.Column>OK</Table.Column>
                <Table.Column>Tokens in / out</Table.Column>
                <Table.Column>No usage reported</Table.Column>
                <Table.Column>Cost (priced calls)</Table.Column>
                <Table.Column>Today</Table.Column>
              </Table.Header>
              <Table.Body items={totals.map(([role, t]) => ({ id: role, role, ...t }))}>
                {(t) => {
                  const b = usage?.budgets[t.role]
                  return (
                    <Table.Row id={t.role}>
                      <Table.Cell>{t.role}</Table.Cell>
                      <Table.Cell>{t.calls}</Table.Cell>
                      <Table.Cell>{t.ok}</Table.Cell>
                      <Table.Cell>
                        {t.tokens_in} / {t.tokens_out}
                      </Table.Cell>
                      <Table.Cell>{t.usage_unknown}</Table.Cell>
                      <Table.Cell>{money(t.cost_micro / 1e6)}</Table.Cell>
                      <Table.Cell>{b ? `${money(b.committed_micro / 1e6)}${b.budget_micro > 0 ? " of " + money(b.budget_micro / 1e6) : ""}` : ""}</Table.Cell>
                    </Table.Row>
                  )
                }}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table>
        {usage && usage.rows.length > 0 ? (
          <details>
            <summary className="cursor-pointer text-sm">Newest calls</summary>
            <ul className="mono mt-2 flex flex-col gap-1 text-xs">
              {usage.rows.map((u) => (
                <li key={u.id}>
                  {u.ts} {u.role} → {u.provider}/{u.model} {u.ok ? "ok" : u.err_kind || u.outcome} {u.ms} ms {u.tokens_in === null ? "tokens unknown" : `tokens ${u.tokens_in}+${u.tokens_out}`}
                  {u.translated ? " translated" : ""}
                </li>
              ))}
            </ul>
          </details>
        ) : null}
      </section>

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
        danger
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
    </div>
  )
}

function LimitEditor({ p, onSaved, onNote }: { p: LLMProvider; onSaved: () => void; onNote: (s: BannerStatus, t: string) => void }) {
  const [rpm, setRpm] = useState(String(p.rpm))
  const [conc, setConc] = useState(String(p.max_concurrent))
  useEffect(() => {
    setRpm(String(p.rpm))
    setConc(String(p.max_concurrent))
  }, [p.rpm, p.max_concurrent])
  async function save() {
    try {
      await api.llm.patchProvider(p.id, { rpm: Number(rpm), max_concurrent: Number(conc) })
      onNote("success", `Limits of ${p.id} saved.`)
      onSaved()
    } catch (e) {
      onNote("danger", msg(e))
    }
  }
  const dirty = rpm !== String(p.rpm) || conc !== String(p.max_concurrent)
  return (
    <div className="flex items-end gap-2">
      <label className="flex flex-col text-xs">
        per minute
        <input aria-label={`Requests per minute for provider ${p.id}`} className="w-16 rounded-md border border-current/30 bg-transparent px-1.5 py-1" inputMode="numeric" value={rpm} onChange={(e) => setRpm(e.target.value)} />
      </label>
      <label className="flex flex-col text-xs">
        at a time
        <input aria-label={`Concurrency for provider ${p.id}`} className="w-14 rounded-md border border-current/30 bg-transparent px-1.5 py-1" inputMode="numeric" value={conc} onChange={(e) => setConc(e.target.value)} />
      </label>
      {dirty ? (
        <Button size="sm" variant="secondary" onPress={() => void save()}>
          Save limits
        </Button>
      ) : null}
    </div>
  )
}
