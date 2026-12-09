import { useCallback, useEffect, useRef, useState, type FormEvent } from "react"
import {
  api,
  ApiError,
  type AgentRunAccountsResp,
  type CohortRun,
  type ColabProbeResp,
  type ColabStatusResp,
  type LaneSpec,
  type LLMModel,
  type LLMPreset,
  type LLMProfile,
  type LLMProvider,
  type LLMQualState,
  type LLMRole,
  type LLMRoutePreview,
  type LLMUsage,
  type OrchestratorStatusResp,
} from "../api"
import { Banner, type BannerStatus } from "../components/Banner"
import { PlusIcon } from "../components/icons"
import { Button, Confirm, CopyField, Dialog, Hint, Menu, Note, PageHead, Pick, Seg, Status, Switch, Tag, TextArea, TextInput } from "../kit"

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")
const idRe = /^[a-z0-9][a-z0-9-]{0,31}$/
const money = (n: number) => "$" + (Math.round(n * 1e6) / 1e6).toString()
const priceText = (m: LLMModel) => (m.price_in_usd_per_m === null || m.price_out_usd_per_m === null ? "Unknown" : `${m.price_in_usd_per_m} / ${m.price_out_usd_per_m}`)
const contextText = (ctx: number) => {
  if (!ctx || ctx <= 0) return "—"
  if (ctx >= 1_000_000) return `${(ctx / 1_000_000).toFixed(ctx === 1_000_000 ? 0 : 2)}M (${ctx.toLocaleString("en-US")})`
  return ctx.toLocaleString("en-US")
}

type Tab = "providers" | "models" | "roles" | "routing" | "compute" | "usage"
const tabs: { value: Tab; label: string }[] = [
  { value: "providers", label: "Providers" },
  { value: "models", label: "Models" },
  { value: "roles", label: "Roles" },
  { value: "routing", label: "Routing" },
  { value: "compute", label: "Compute" },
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

const effortOptions: { value: string; label: string }[] = [
  { value: "", label: "Caller default" },
  { value: "minimal", label: "Minimal" },
  { value: "low", label: "Low" },
  { value: "medium", label: "Medium" },
  { value: "high", label: "High" },
  { value: "xhigh", label: "Extra High (xhigh)" },
]

const effortFloorOptions: { value: string; label: string }[] = [
  { value: "", label: "No minimum floor" },
  { value: "low", label: "Low floor" },
  { value: "medium", label: "Medium floor" },
  { value: "high", label: "High floor" },
]

const maxTokensFieldOptions: { value: string; label: string }[] = [
  { value: "", label: "Provider default" },
  { value: "max_tokens", label: "max_tokens" },
  { value: "max_completion_tokens", label: "max_completion_tokens" },
]

const stageHintOptions: { value: string; label: string }[] = [
  { value: "", label: "Automatic" },
  { value: "cyber-cli", label: "cyber-cli" },
  { value: "cyber-triage", label: "cyber-triage" },
  { value: "cyber-audit", label: "cyber-audit" },
  { value: "cyber-judge", label: "cyber-judge" },
  { value: "assistant", label: "assistant" },
]

const sandboxBackendOptions: { value: "colab" | "islo" | "agentrun"; label: string }[] = [
  { value: "colab", label: "Colab" },
  { value: "islo", label: "Islo" },
  { value: "agentrun", label: "AgentRun" },
]

const gpuOptions: { value: string; label: string }[] = [
  { value: "G4", label: "G4" },
  { value: "A100", label: "A100" },
  { value: "H100", label: "H100" },
  { value: "L4", label: "L4" },
  { value: "T4", label: "T4" },
  { value: "CPU", label: "CPU" },
]

const stageRows: { role: string; summary: string }[] = [
  { role: "cyber-cli", summary: "Short commands, CLI flags, and quick lookups." },
  { role: "cyber-triage", summary: "Static scan slices, AST sinks, and checklist triage." },
  { role: "cyber-audit", summary: "Deep vulnerability analysis, invariants, and exploit reproduction." },
  { role: "cyber-judge", summary: "Independent cross-family disprover and false-positive check." },
  { role: "assistant", summary: "General fallback chain when a specialized stage has no target." },
]

function shortProbeDetail(raw?: string): string {
  if (!raw) return "—"
  if (raw.includes("HTTP 503") || raw.includes("503")) return "No capacity (503)"
  if (raw.includes("HTTP 412")) return "Session limit (412)"
  if (raw.includes("HTTP 400")) return "Unsupported shape (400)"
  if (raw.includes("HTTP 429")) return "Rate limit (429)"
  if (raw.includes("deadline exceeded") || raw.toLowerCase().includes("timeout")) return "Timeout"
  return raw.length > 48 ? raw.slice(0, 48) + "..." : raw
}

function hostOf(raw: string): string {
  try {
    return new URL(raw).hostname
  } catch {
    return ""
  }
}

function profileBadges(p?: LLMProfile): string[] {
  if (!p) return []
  const out: string[] = []
  if (p.reasoning_effort) out.push(`effort:${p.reasoning_effort}`)
  if (p.reasoning_effort_floor) out.push(`floor:${p.reasoning_effort_floor}`)
  if (p.temperature !== undefined && p.temperature !== null) out.push(`temp:${p.temperature}`)
  if (p.top_p !== undefined && p.top_p !== null) out.push(`top_p:${p.top_p}`)
  if (p.compact_tool_output) out.push("compact-tools")
  if (p.drop_sampling) out.push("no-sampling")
  return out
}

function parseLaneLines(raw: string): LaneSpec[] {
  return raw
    .split("\n")
    .map((ln) => ln.trim())
    .filter(Boolean)
    .map((ln, idx) => {
      const pipe = ln.indexOf("|")
      if (pipe > 0) {
        return { label: ln.slice(0, pipe).trim() || `lane-${idx + 1}`, command: ln.slice(pipe + 1).trim() }
      }
      return { label: `lane-${idx + 1}`, command: ln }
    })
    .filter((l) => l.command.length > 0)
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
    setPriv(p.id === "agy" || p.id === "redroom" || p.id === "arc-gateway" || p.base_url.startsWith("http://127.0.0.1"))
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

// ---- per-model settings dialog ----

function ModelSettingsDialog({ m, onClose, onDone }: { m: LLMModel | null; onClose: () => void; onDone: (text: string) => void }) {
  const [label, setLabel] = useState("")
  const [context, setContext] = useState("")
  const [effort, setEffort] = useState("")
  const [effortFloor, setEffortFloor] = useState("")
  const [temp, setTemp] = useState("")
  const [topP, setTopP] = useState("")
  const [maxTokensParam, setMaxTokensParam] = useState("")
  const [compactTools, setCompactTools] = useState(false)
  const [dropSampling, setDropSampling] = useState(false)
  const [stripEffort, setStripEffort] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (m) {
      const p = m.profile ?? {}
      setLabel(m.label || m.model)
      setContext(m.context > 0 ? String(m.context) : "")
      setEffort(p.reasoning_effort ?? "")
      setEffortFloor(p.reasoning_effort_floor ?? "")
      setTemp(p.temperature !== undefined && p.temperature !== null ? String(p.temperature) : "")
      setTopP(p.top_p !== undefined && p.top_p !== null ? String(p.top_p) : "")
      setMaxTokensParam(p.max_tokens_param ?? "")
      setCompactTools(Boolean(p.compact_tool_output))
      setDropSampling(Boolean(p.drop_sampling))
      setStripEffort(Boolean(p.strip_reasoning_effort))
      setError("")
    }
  }, [m])

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!m) return
    setError("")
    const ctxNum = context.trim() === "" ? 0 : Number(context.trim())
    if (!Number.isFinite(ctxNum) || ctxNum < 0 || !Number.isInteger(ctxNum)) {
      return setError("Context window must be a whole non-negative number of tokens.")
    }
    let parsedTemp: number | undefined
    if (temp.trim() !== "") {
      parsedTemp = Number(temp.trim())
      if (!Number.isFinite(parsedTemp) || parsedTemp < 0 || parsedTemp > 2) {
        return setError("Temperature must be between 0 and 2.")
      }
    }
    let parsedTopP: number | undefined
    if (topP.trim() !== "") {
      parsedTopP = Number(topP.trim())
      if (!Number.isFinite(parsedTopP) || parsedTopP <= 0 || parsedTopP > 1) {
        return setError("Top-P must be greater than 0 and at most 1.")
      }
    }
    const profile: LLMProfile = {
      max_tokens_param: maxTokensParam || undefined,
      reasoning_effort: effort || undefined,
      reasoning_effort_floor: effortFloor || undefined,
      temperature: parsedTemp,
      top_p: parsedTopP,
      compact_tool_output: compactTools,
      drop_sampling: dropSampling,
      strip_reasoning_effort: stripEffort,
    }
    setBusy(true)
    try {
      await api.llm.patchModel(m.provider, m.model, {
        label: label.trim() || m.model,
        context: ctxNum,
        profile,
      })
      onDone(`Settings for ${m.provider}/${m.model} saved.`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={m !== null} title={m ? `Settings for ${m.provider}/${m.model}` : "Model settings"} onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <TextInput label="Display label" value={label} onChange={setLabel} />
        <div className="cm-stack">
          <TextInput label="Context window (tokens)" value={context} onChange={setContext} mono line="Set 0 or leave blank when unknown." />
          <div className="cm-actions">
            <Button size="sm" onClick={() => setContext("131072")}>
              128k
            </Button>
            <Button size="sm" onClick={() => setContext("262144")}>
              256k
            </Button>
            <Button size="sm" onClick={() => setContext("1048576")}>
              1M
            </Button>
          </div>
        </div>
        <div className="cm-grid2">
          <Pick label="Reasoning effort" value={effort} options={effortOptions} onChange={setEffort} />
          <Pick label="Reasoning effort floor" value={effortFloor} options={effortFloorOptions} onChange={setEffortFloor} />
        </div>
        <div className="cm-grid2">
          <TextInput label="Temperature (0 to 2)" value={temp} onChange={setTemp} mono />
          <TextInput label="Top-P (0 to 1)" value={topP} onChange={setTopP} mono />
        </div>
        <Pick label="Output token field" value={maxTokensParam} options={maxTokensFieldOptions} onChange={setMaxTokensParam} />
        <label className="cm-check">
          <input type="checkbox" checked={compactTools} onChange={(e) => setCompactTools(e.target.checked)} />
          <span>Compact verbose tool outputs above 4 KB with SHA-256 digest and error highlights</span>
        </label>
        <label className="cm-check">
          <input type="checkbox" checked={dropSampling} onChange={(e) => setDropSampling(e.target.checked)} />
          <span>Drop temperature and top_p parameters for strict reasoning endpoints</span>
        </label>
        <label className="cm-check">
          <input type="checkbox" checked={stripEffort} onChange={(e) => setStripEffort(e.target.checked)} />
          <span>Strip reasoning_effort before sending upstream</span>
        </label>
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Save settings
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

// ---- one-click role promotion dialog ----

function PromoteRoleDialog({ m, roles, onClose, onDone }: { m: LLMModel | null; roles: LLMRole[]; onClose: () => void; onDone: (text: string) => void }) {
  const assignable = roles.filter((r) => r.role !== "direct")
  const [targetRole, setTargetRole] = useState("")
  const [unqual, setUnqual] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (m) {
      const def = assignable.find((r) => r.role === "cyber-audit")?.role ?? assignable[0]?.role ?? "assistant"
      setTargetRole(def)
      setUnqual("")
      setError("")
    }
  }, [m]) // eslint-disable-line react-hooks/exhaustive-deps

  const roleOpts =
    assignable.length > 0
      ? assignable.map((r) => ({ value: r.role, label: `${r.role}${r.chain[0] ? ` (current: ${r.chain[0]})` : ""}` }))
      : [
          { value: "cyber-audit", label: "cyber-audit" },
          { value: "assistant", label: "assistant" },
        ]

  async function promote(force: boolean) {
    if (!m || !targetRole) return
    setError("")
    setUnqual("")
    setBusy(true)
    try {
      if (!m.enabled) {
        await api.llm.patchModel(m.provider, m.model, { enabled: true })
      }
      await api.llm.promoteRole(targetRole, { provider: m.provider, model: m.model, force })
      onDone(`${m.provider}/${m.model} promoted to primary of ${targetRole}.`)
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) setUnqual(e.message)
      else setError(msg(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={m !== null} title={m ? `Switch ${m.provider}/${m.model} into role` : "Switch role"} onClose={onClose}>
      <div className="cm-form">
        {error ? <Banner title={error} /> : null}
        {unqual ? (
          <Note kind="warn" title={unqual}>
            <div className="cm-under">
              <Button size="sm" busy={busy} onClick={() => void promote(true)}>
                Promote anyway
              </Button>
            </div>
          </Note>
        ) : null}
        <Pick label="Target role" value={targetRole} options={roleOpts} onChange={setTargetRole} line="Places this model first in the chain and keeps previous entries as fallbacks." />
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" busy={busy} onClick={() => void promote(false)}>
            Set as primary
          </Button>
        </div>
      </div>
    </Dialog>
  )
}

// ---- add regional egress proxy dialog ----

function RegionDialog({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone: (text: string) => void }) {
  const [id, setId] = useState("")
  const [label, setLabel] = useState("")
  const [proxyUrl, setProxyUrl] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (!open) {
      setId("")
      setLabel("")
      setProxyUrl("")
      setError("")
    }
  }, [open])

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError("")
    const cleanId = id.trim().toLowerCase()
    if (!cleanId) return setError("Give a short region id, for example eu-west or us-east.")
    if (!proxyUrl.trim()) return setError("Give a socks5:// or http:// proxy address.")
    const sentProxy = proxyUrl.trim()
    setProxyUrl("")
    setBusy(true)
    try {
      const res = await api.colab.putRegion(cleanId, { label: label.trim() || cleanId, proxy_url: sentProxy })
      onDone(`Region ${res.region.id} stored in Vault.`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} title="Add region" onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <div className="cm-grid2">
          <TextInput label="Region id" value={id} onChange={setId} mono placeholder="eu-west" required />
          <TextInput label="Label" value={label} onChange={setLabel} placeholder="Europe West" />
        </div>
        <TextInput
          label="Proxy URL"
          type="password"
          value={proxyUrl}
          onChange={setProxyUrl}
          mono
          placeholder="socks5://host:1080"
          line="Sealed in Vault. Used only when allocating Colab runtimes from that region."
          required
        />
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Save region
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

// ---- Islo secret vault dialog ----

function IsloKeyDialog({ open, secretName, controlUrl, onClose, onDone }: { open: boolean; secretName: string; controlUrl: string; onClose: () => void; onDone: (text: string) => void }) {
  const [key, setKey] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const host = hostOf(controlUrl) || "api.islo.dev"

  useEffect(() => {
    if (!open) {
      setKey("")
      setError("")
    }
  }, [open])

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError("")
    if (!key.trim()) return setError("Paste your Islo access key first.")
    const val = key.trim()
    setKey("")
    setBusy(true)
    try {
      await api.secrets.put(secretName || "ISLO_API_KEY", val, {
        purpose: "mcp-upstream-bearer",
        hosts: [host],
      })
      onDone(`Secret ${secretName || "ISLO_API_KEY"} stored in Vault for ${host}.`)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} title="Islo key" onClose={onClose}>
      <form onSubmit={submit} className="cm-form">
        {error ? <Banner title={error} /> : null}
        <TextInput
          label="Access key"
          type="password"
          value={key}
          onChange={setKey}
          line={`Sealed in Vault and pinned to ${host}.`}
        />
        <div className="cm-actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Save key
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
    if (!v.includes("/")) return setErr("Write provider/model.")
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
              <div className="cm-field grow">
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
  const [editingSettings, setEditingSettings] = useState<LLMModel | null>(null)
  const [promoting, setPromoting] = useState<LLMModel | null>(null)
  const [busy, setBusy] = useState("")
  const [newModelProvider, setNewModelProvider] = useState("")
  const [newModel, setNewModel] = useState("")
  const [qual, setQual] = useState<Record<string, LLMQualState["results"]>>({})
  const polls = useRef<Record<string, number>>({})

  // Routing check state (no hardcoded sample text)
  const [previewPrompt, setPreviewPrompt] = useState("")
  const [previewHint, setPreviewHint] = useState("")
  const [previewResult, setPreviewResult] = useState<LLMRoutePreview | null>(null)
  const [snippetCopied, setSnippetCopied] = useState(false)

  // Live real-time pinged compute & sandbox state
  const [colabLive, setColabLive] = useState<ColabStatusResp | null>(null)
  const [agentRunLive, setAgentRunLive] = useState<AgentRunAccountsResp | null>(null)
  const [orchStatus, setOrchStatus] = useState<OrchestratorStatusResp | null>(null)
  const [pingMs, setPingMs] = useState<number | null>(null)
  const [pinging, setPinging] = useState(false)

  const [launchAccount, setLaunchAccount] = useState("auto")
  const [launchRegion, setLaunchRegion] = useState("auto")
  const [launchGpu, setLaunchGpu] = useState("G4")
  const [keepProbe, setKeepProbe] = useState(true)
  const [probeResult, setProbeResult] = useState<ColabProbeResp | null>(null)
  const [regionOpen, setRegionOpen] = useState(false)
  const [isloKeyOpen, setIsloKeyOpen] = useState(false)

  const [cohortTarget, setCohortTarget] = useState("")
  const [cohortBackend, setCohortBackend] = useState<"colab" | "islo" | "agentrun">("colab")
  const [cohortLanesText, setCohortLanesText] = useState("")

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

  const loadRouting = useCallback(async () => {
    try {
      const st = await api.orchestrator.status()
      setOrchStatus(st)
      if (st?.config?.default_backend) {
        setCohortBackend(st.config.default_backend)
      }
    } catch {
      // Routing tab works even when orchestrator telemetry is offline.
    }
  }, [])

  const pingCompute = useCallback(async (signal?: AbortSignal) => {
    setPinging(true)
    const t0 = performance.now()
    const [colabRes, arRes, orchRes] = await Promise.allSettled([
      api.colab.status(signal),
      api.agentrun.accounts(signal),
      api.orchestrator.status(),
    ])
    if (signal?.aborted) return
    if (colabRes.status === "fulfilled" && colabRes.value) {
      setColabLive(colabRes.value)
    }
    if (arRes.status === "fulfilled" && arRes.value) {
      setAgentRunLive(arRes.value)
    }
    if (orchRes.status === "fulfilled" && orchRes.value) {
      setOrchStatus(orchRes.value)
      if (orchRes.value.colab && colabRes.status !== "fulfilled") {
        setColabLive(orchRes.value.colab)
      }
    }
    setPingMs(Math.max(1, Math.round(performance.now() - t0)))
    setPinging(false)
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    if (tab === "routing") {
      void loadRouting()
    }
  }, [tab, loadRouting])

  useEffect(() => {
    if (tab !== "compute") return
    const ctrl = new AbortController()
    void pingCompute(ctrl.signal)
    const timer = window.setInterval(() => {
      void pingCompute(ctrl.signal)
    }, 15_000)
    return () => {
      ctrl.abort()
      window.clearInterval(timer)
    }
  }, [tab, pingCompute])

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
      if (tab === "routing") void loadRouting()
      if (tab === "compute") void pingCompute()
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

  async function quickSwitchStageModel(roleName: string, ref: string) {
    if (!ref.includes("/")) return
    const slash = ref.indexOf("/")
    const provider = ref.slice(0, slash)
    const model = ref.slice(slash + 1)
    await run("switch:" + roleName, async () => {
      await api.llm.promoteRole(roleName, { provider, model, force: true })
      saveNote("success", `${ref} is now primary for ${roleName}.`)
    })
  }

  async function runRoutePreview(e: FormEvent) {
    e.preventDefault()
    if (!previewPrompt.trim() && !previewHint) {
      saveNote("danger", "Enter a prompt or pick a stage header first.")
      return
    }
    setBusy("route-preview")
    try {
      const res = await api.llm.routePreview({ prompt: previewPrompt, stage_hint: previewHint || undefined })
      setPreviewResult(res)
    } catch (err) {
      saveNote("danger", msg(err))
    } finally {
      setBusy("")
    }
  }

  async function launchRuntime() {
    await run("colab-launch", async () => {
      const res = await api.colab.createSession({
        account: launchAccount,
        region: launchRegion,
        gpu: launchGpu === "CPU" ? "" : launchGpu,
      })
      const s = res.session
      saveNote("success", `Runtime ${s.session} active on ${s.account || s.account_id} (${s.hardware}${s.zone ? ", " + s.zone : ""}).`)
    })
  }

  async function probeAllGPUs() {
    setBusy("colab-probe")
    try {
      const res = await api.colab.probe({
        gpus: ["G4", "A100", "H100"],
        regions: launchRegion !== "auto" ? [launchRegion] : undefined,
        accounts: launchAccount !== "auto" ? [launchAccount] : undefined,
        keep_first: keepProbe,
      })
      setProbeResult(res)
      if (res.claimed) {
        saveNote("success", `Claimed ${res.claimed.hardware} on ${res.claimed.account} (${res.claimed.zone || res.claimed.endpoint}).`)
      } else {
        const okCount = res.attempts.filter((a) => a.ok).length
        saveNote(okCount > 0 ? "success" : "warning", `Probe finished: ${okCount}/${res.attempts.length} checks available.`)
      }
      await pingCompute()
    } catch (err) {
      saveNote("danger", msg(err))
    } finally {
      setBusy("")
    }
  }

  async function stopColabSession(session: string, accountId?: string) {
    await run("colab-stop:" + session, async () => {
      await api.colab.stopSession(session, accountId)
      saveNote("success", `Stopped runtime ${session}.`)
    })
  }

  async function removeRegion(id: string) {
    await run("region-rm:" + id, async () => {
      await api.colab.removeRegion(id)
      if (launchRegion === id) setLaunchRegion("auto")
      saveNote("success", `Removed region ${id}.`)
    })
  }

  async function spawnParallelCohort(e: FormEvent) {
    e.preventDefault()
    const lanes = parseLaneLines(cohortLanesText)
    if (!cohortTarget.trim() || lanes.length === 0) {
      saveNote("danger", "Give a target name and at least one command line.")
      return
    }
    await run("cohort-run", async () => {
      const runRes = await api.orchestrator.runCohort({
        target: cohortTarget.trim(),
        backend: cohortBackend,
        lanes,
      })
      saveNote(runRes.status === "completed" ? "success" : "warning", `${runRes.id}: ${runRes.summary}`)
    })
  }

  async function setCohortGate(c: CohortRun, gate: string, status: "verified" | "failed" | "blocked") {
    const noteText = gate === "G5" && status === "verified" ? "Owner confirmed findings and scope." : `Set to ${status} in Console.`
    await run(`gate:${c.id}:${gate}`, async () => {
      await api.orchestrator.updateGate(c.id, { gate, status, note: noteText })
      saveNote("success", `${c.id} ${gate} set to ${status}.`)
    })
  }

  const suggestions = (models ?? []).filter((m) => m.enabled).map((m) => m.provider + "/" + m.model)
  const providerOptions = (providers ?? []).map((p) => ({ value: p.id, label: p.id }))
  const totals = usage ? Object.entries(usage.totals).sort(([a], [b]) => a.localeCompare(b)) : []
  const roleMap = new Map((roles ?? []).map((r) => [r.role, r]))

  const attach = orchStatus?.arc_harness_attach
  const baseUrl = attach?.openai_base_url ?? `${window.location.origin}/v1/llm`
  const autoModel = attach?.auto_model ?? "auto"
  const scopesText = attach?.required_scopes?.join(", ") ?? "llm/role/auto"

  const liveColab = colabLive ?? orchStatus?.colab ?? null
  const liveAccounts = liveColab?.accounts ?? []
  const liveSessions = liveColab?.sessions ?? []
  const liveRegions = liveColab?.regions ?? [{ id: "direct", label: "Direct", direct: true }]
  const liveArPool = agentRunLive?.pool ?? orchStatus?.agentrun_pool ?? null

  const accountPickOptions = [
    { value: "auto", label: "Auto" },
    ...liveAccounts.map((a) => ({
      value: a.id,
      label: `${a.label || a.id} (${a.ccu_balance.toFixed(2)} CU)`,
    })),
  ]

  const regionPickOptions = [
    { value: "auto", label: "Auto" },
    ...liveRegions.map((r) => ({
      value: r.id,
      label: r.label || r.id,
    })),
  ]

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
                        {busy === "disc:" + p.id ? <Status kind="warn">Discovering</Status> : `${p.rpm}/min, ${p.max_concurrent} max`}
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
            <TextInput label="Model id" value={newModel} onChange={setNewModel} mono placeholder="provider-model-id" />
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
                      <th scope="col" className="num">
                        Context
                      </th>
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
                      const badges = profileBadges(m.profile)
                      return (
                        <tr key={key}>
                          <th scope="row" className="name" data-l="Model">
                            <span className="mono cm-small">{key}</span>
                            {m.label && m.label !== m.model ? <span className="sub">{m.label}</span> : null}
                            {badges.length > 0 ? (
                              <div className="cm-chips">
                                {badges.map((b) => (
                                  <Tag key={b}>{b}</Tag>
                                ))}
                              </div>
                            ) : null}
                          </th>
                          <td className="num nw mono cm-small" data-l="Context">
                            {contextText(m.context)}
                          </td>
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
                                { label: "Edit settings", onSelect: () => setEditingSettings(m) },
                                { label: "Switch into role", onSelect: () => setPromoting(m) },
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

      {tab === "routing" ? (
        <>
          <section className="cm-card" aria-label="Stages">
            <div className="cm-cardh">
              <h2>Stages</h2>
              <Status kind="ok">model: auto</Status>
            </div>
            {stageRows.map((st) => {
              const ro = roleMap.get(st.role)
              const primary = ro?.chain[0] ?? ""
              const switchOpts = [
                ...(primary ? [] : [{ value: "", label: "Fallback chain" }]),
                ...suggestions.map((s) => ({ value: s, label: s })),
              ]
              return (
                <div key={st.role} className="cm-rowline">
                  <span className="k mono strong">{st.role}</span>
                  <span className="v cm-small cm-muted">{st.summary}</span>
                  {suggestions.length > 0 ? (
                    <Pick
                      label={`Primary for ${st.role}`}
                      value={primary}
                      options={switchOpts}
                      onChange={(val) => {
                        if (val && val !== primary) void quickSwitchStageModel(st.role, val)
                      }}
                    />
                  ) : (
                    <span className="cm-small cm-muted">No enabled models</span>
                  )}
                </div>
              )
            })}
          </section>

          <section className="cm-card" aria-label="Route check">
            <div className="cm-cardh">
              <h2>Route check</h2>
            </div>
            <div className="cm-body">
              <form onSubmit={runRoutePreview} className="cm-form">
                <Pick label="Stage header" value={previewHint} options={stageHintOptions} onChange={setPreviewHint} />
                <TextArea
                  label="Prompt"
                  rows={3}
                  value={previewPrompt}
                  onChange={setPreviewPrompt}
                  placeholder="Enter a prompt to see which stage and model chain will answer it."
                />
                <div className="cm-actions">
                  <Button type="submit" variant="primary" busy={busy === "route-preview"}>
                    Check route
                  </Button>
                </div>
              </form>
              {previewResult ? (
                <div className="cm-card">
                  <div className="cm-body cm-stack">
                    <div className="cm-chips">
                      <Tag>{`Stage: ${previewResult.stage}`}</Tag>
                      <Tag>{`Role: ${previewResult.resolved_role || "none"}`}</Tag>
                      <Tag>{`${previewResult.est_tokens} tokens`}</Tag>
                      <Status kind={previewResult.usable ? "ok" : "warn"}>{previewResult.usable ? "Ready" : "Empty chain"}</Status>
                    </div>
                    <p className="cm-small">{previewResult.reason}</p>
                    <p className="cm-small mono">{`Chain: ${previewResult.chain.length > 0 ? previewResult.chain.join(" -> ") : "empty"}`}</p>
                  </div>
                </div>
              ) : null}
            </div>
          </section>

          <section className="cm-card" aria-label="Endpoint">
            <div className="cm-cardh">
              <h2>Endpoint</h2>
            </div>
            <div className="cm-body cm-stack">
              <div className="cm-grid2">
                <CopyField label="Base URL" value={baseUrl} />
                <CopyField label="Model" value={autoModel} />
              </div>
              <CopyField label="Token scopes" value={scopesText} />
              {attach?.cordis_snippet ? (
                <div className="cm-field">
                  <span className="lab">Arc Harness profile</span>
                  <pre className="cm-code mono">{attach.cordis_snippet}</pre>
                  <div className="cm-actions">
                    <Button
                      size="sm"
                      onClick={() => {
                        void navigator.clipboard?.writeText(attach.cordis_snippet).then(
                          () => setSnippetCopied(true),
                          () => setSnippetCopied(false),
                        )
                      }}
                    >
                      {snippetCopied ? "Copied" : "Copy profile"}
                    </Button>
                  </div>
                </div>
              ) : null}
            </div>
          </section>
        </>
      ) : null}

      {tab === "compute" ? (
        <>
          <section className="cm-card" aria-label="Pool">
            <div className="cm-cardh">
              <h2>Pool</h2>
              <div className="cm-chips">
                {liveColab ? (
                  <Status kind="ok">{`${liveColab.pool.total_ccu_balance.toFixed(2)} CU (${liveColab.pool.total_burn_hourly.toFixed(2)} CU/h)`}</Status>
                ) : (
                  <Status kind="idle">Pinging</Status>
                )}
                {liveArPool ? <Tag>{`AgentRun ${money(liveArPool.total_usd)}`}</Tag> : null}
                {pingMs !== null ? <Tag>{`${pingMs} ms`}</Tag> : null}
                <Button size="sm" busy={pinging} onClick={() => void pingCompute()}>
                  Ping
                </Button>
              </div>
            </div>

            {liveAccounts.length > 0 ? (
              <div className="cm-scroll">
                <table className="cm-tbl" aria-label="Colab accounts">
                  <thead>
                    <tr>
                      <th scope="col">Account</th>
                      <th scope="col" className="num">
                        Balance
                      </th>
                      <th scope="col" className="num">
                        Burn
                      </th>
                      <th scope="col">GPUs</th>
                      <th scope="col" className="r">
                        State
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {liveAccounts.map((a) => (
                      <tr key={a.id}>
                        <th scope="row" className="name" data-l="Account">
                          {a.label || a.id}
                          <span className="sub">{a.email || a.id}</span>
                        </th>
                        <td className="num mono cm-small" data-l="Balance">
                          {`${a.ccu_balance.toFixed(2)} CU`}
                        </td>
                        <td className="num mono cm-small" data-l="Burn">
                          {`${a.burn_rate_hourly.toFixed(2)} CU/h`}
                        </td>
                        <td className="cm-small wrap" data-l="GPUs">
                          {a.eligible_gpus && a.eligible_gpus.length > 0 ? a.eligible_gpus.join(", ") : `${a.assignments_count} active`}
                        </td>
                        <td className="r" data-l="State">
                          <Status kind={a.status === "online" ? "ok" : "bad"}>{a.status}</Status>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : null}

            <div className="cm-body cm-stack">
              {liveSessions.length > 0 ? (
                <div className="cm-card">
                  {liveSessions.map((s) => (
                    <div key={s.session} className="cm-rowline">
                      <span className="k mono strong">{s.session}</span>
                      <span className="v cm-small">
                        {`${s.account || s.account_id}, ${s.hardware}${s.zone ? `, ${s.zone}` : ""}`}
                      </span>
                      <Button size="sm" busy={busy === "colab-stop:" + s.session} onClick={() => void stopColabSession(s.session, s.account_id)}>
                        Stop
                      </Button>
                    </div>
                  ))}
                </div>
              ) : null}

              <div className="cm-bar">
                <Pick label="Account" value={launchAccount} options={accountPickOptions} onChange={setLaunchAccount} />
                <Pick label="Region" value={launchRegion} options={regionPickOptions} onChange={setLaunchRegion} />
                <Pick label="GPU" value={launchGpu} options={gpuOptions} onChange={setLaunchGpu} />
                <Button variant="primary" busy={busy === "colab-launch"} onClick={() => void launchRuntime()}>
                  Launch
                </Button>
                <Button busy={busy === "colab-probe"} onClick={() => void probeAllGPUs()}>
                  Probe GPUs
                </Button>
              </div>

              <label className="cm-check">
                <input type="checkbox" checked={keepProbe} onChange={(e) => setKeepProbe(e.target.checked)} />
                <span>Keep the first available GPU during a probe</span>
              </label>

              {probeResult && probeResult.attempts.length > 0 ? (
                <div className="cm-card">
                  <div className="cm-scroll">
                    <table className="cm-tbl" aria-label="GPU probe results">
                      <thead>
                        <tr>
                          <th scope="col">Account</th>
                          <th scope="col">Region</th>
                          <th scope="col">GPU</th>
                          <th scope="col">Zone</th>
                          <th scope="col">State</th>
                          <th scope="col">Detail</th>
                        </tr>
                      </thead>
                      <tbody>
                        {probeResult.attempts.map((at, idx) => (
                          <tr key={`${at.account_id}-${at.region}-${at.gpu}-${idx}`}>
                            <td data-l="Account">{at.account || at.account_id}</td>
                            <td className="mono cm-small" data-l="Region">
                              {at.region}
                            </td>
                            <td className="mono cm-small" data-l="GPU">
                              {at.gpu}
                            </td>
                            <td className="mono cm-small" data-l="Zone">
                              {at.zone || "—"}
                            </td>
                            <td data-l="State">
                              <Status kind={at.ok ? "ok" : "warn"}>
                                {at.ok ? (at.active ? "Active" : at.kept ? "Claimed" : "Available") : "Unavailable"}
                              </Status>
                            </td>
                            <td className="cm-small cm-muted wrap" data-l="Detail">
                              {shortProbeDetail(at.detail)}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </div>
              ) : null}
            </div>
          </section>

          <section className="cm-card" aria-label="Regions">
            <div className="cm-cardh">
              <h2>Regions</h2>
              <div className="cm-chips">
                <Status kind={orchStatus?.islo.configured ? "ok" : "idle"}>{orchStatus?.islo.configured ? "Islo set" : "Islo not set"}</Status>
                <Button size="sm" onClick={() => setIsloKeyOpen(true)}>
                  Islo key
                </Button>
                <Button size="sm" onClick={() => setRegionOpen(true)}>
                  <PlusIcon />
                  Add region
                </Button>
              </div>
            </div>
            {liveRegions.map((r) => (
              <div key={r.id} className="cm-rowline">
                <span className="k mono">{r.id}</span>
                <span className="v cm-small">{r.direct ? "Direct server egress" : `${r.label} (${r.scheme ?? "proxy"}://${r.host ?? ""})`}</span>
                {!r.direct ? (
                  <Button size="sm" variant="ghost" busy={busy === "region-rm:" + r.id} onClick={() => void removeRegion(r.id)}>
                    Remove
                  </Button>
                ) : (
                  <Tag>Built-in</Tag>
                )}
              </div>
            ))}
          </section>

          <section className="cm-card" aria-label="Sandboxes">
            <div className="cm-cardh">
              <h2>Sandboxes</h2>
              {orchStatus?.bridges.arxloit_ready ? <Status kind="ok">Redaction active</Status> : null}
            </div>
            <div className="cm-body cm-stack">
              <form onSubmit={spawnParallelCohort} className="cm-form">
                <div className="cm-grid2">
                  <TextInput label="Target" value={cohortTarget} onChange={setCohortTarget} mono placeholder="audit-target" />
                  <Pick label="Backend" value={cohortBackend} options={sandboxBackendOptions} onChange={setCohortBackend} />
                </div>
                <TextArea
                  label="Commands"
                  rows={4}
                  value={cohortLanesText}
                  onChange={setCohortLanesText}
                  placeholder="One isolated lane per line: label | command"
                />
                <div className="cm-actions">
                  <Button type="submit" variant="primary" busy={busy === "cohort-run"}>
                    Run
                  </Button>
                </div>
              </form>

              {(orchStatus?.cohorts ?? []).map((c) => (
                <div key={c.id} className="cm-card">
                  <div className="cm-cardh">
                    <h2>
                      <span className="mono">{c.id}</span>
                      <span>{c.target}</span>
                    </h2>
                    <div className="cm-chips">
                      <Tag>{c.backend}</Tag>
                      <Tag warn={!c.anti_cheese_ok}>{c.anti_cheese_ok ? "Clean" : "Flagged"}</Tag>
                      <Status kind={c.status === "completed" ? "ok" : "warn"}>{c.status}</Status>
                    </div>
                  </div>
                  <div className="cm-body cm-stack">
                    <p className="cm-small">{`${c.summary} (secrets redacted: ${c.secrets_redacted}, cards masked: ${c.pans_masked})`}</p>
                    {c.lanes.map((ln) => (
                      <div key={ln.lane} className="cm-stack">
                        <span className="cm-small mono">
                          {`Lane ${ln.lane} (${ln.label}) [${ln.sandbox_id || ln.backend}] exit=${ln.exit_code} ${ln.duration_ms} ms sha256=${ln.raw_sha256.slice(0, 16)}`}
                        </span>
                        <pre className="cm-code mono">{ln.compacted_output || ln.error || "(empty output)"}</pre>
                      </div>
                    ))}
                    <div className="cm-chips">
                      {c.gates.map((g) => (
                        <Tag key={g.gate} warn={g.status === "failed" || g.status === "blocked"}>
                          {`${g.gate}: ${g.status}${g.actor ? ` (${g.actor})` : ""}`}
                        </Tag>
                      ))}
                    </div>
                    <div className="cm-actions">
                      <Button size="sm" onClick={() => void setCohortGate(c, "G0", "verified")}>
                        G0
                      </Button>
                      <Button size="sm" onClick={() => void setCohortGate(c, "G2", "verified")}>
                        G2
                      </Button>
                      {c.gates.some((g) => g.gate === "G3A") ? (
                        <>
                          <Button size="sm" onClick={() => void setCohortGate(c, "G3A", "verified")}>
                            G3A
                          </Button>
                          <Button size="sm" onClick={() => void setCohortGate(c, "G3B", "verified")}>
                            G3B
                          </Button>
                        </>
                      ) : (
                        <Button size="sm" onClick={() => void setCohortGate(c, "G3", "verified")}>
                          G3
                        </Button>
                      )}
                      <Button size="sm" onClick={() => void setCohortGate(c, "G4", "verified")}>
                        G4
                      </Button>
                      <Button size="sm" variant="primary" onClick={() => void setCohortGate(c, "G5", "verified")}>
                        Sign off G5
                      </Button>
                    </div>
                  </div>
                </div>
              ))}
            </div>
          </section>
        </>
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
      <ModelSettingsDialog
        m={editingSettings}
        onClose={() => setEditingSettings(null)}
        onDone={(text) => {
          setEditingSettings(null)
          saveNote("success", text)
          void load()
        }}
      />
      <PromoteRoleDialog
        m={promoting}
        roles={roles ?? []}
        onClose={() => setPromoting(null)}
        onDone={(text) => {
          setPromoting(null)
          saveNote("success", text)
          void load()
        }}
      />
      <RegionDialog
        open={regionOpen}
        onClose={() => setRegionOpen(false)}
        onDone={(text) => {
          setRegionOpen(false)
          saveNote("success", text)
          void pingCompute()
        }}
      />
      <IsloKeyDialog
        open={isloKeyOpen}
        secretName={orchStatus?.islo.secret_name || "ISLO_API_KEY"}
        controlUrl={orchStatus?.islo.control_url || "https://api.islo.dev"}
        onClose={() => setIsloKeyOpen(false)}
        onDone={(text) => {
          setIsloKeyOpen(false)
          saveNote("success", text)
          void pingCompute()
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
