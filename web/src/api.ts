export class ApiError extends Error {
  status: number
  retryAfter?: number
  constructor(status: number, message: string, retryAfter?: number) {
    super(message)
    this.status = status
    this.retryAfter = retryAfter
  }
}

export type Upstream = {
  name: string
  url: string
  bearer_env: string
  bearer_secret: string
  auth_header: string
  secret_set: boolean
  enabled: boolean
  builtin?: boolean
  status: "ok" | "unreachable" | "checking" | "disabled"
  tools: number
  last_error: string
}
export type TestResult = { ok: boolean; tools: string[]; millis: number; error: string }
export type TokenRow = {
  id: number
  label: string
  scopes: string[]
  revoked: boolean
  created_at: string | null
  last_used_at: string | null
  expires_at: string | null
  profile: string
}
export type CreatedToken = { label: string; scopes: string[]; expires_at: string | null; token: string }
export type SecretPolicy = { purpose: string; hosts: string[] }
export type SecretMeta = { name: string; updated_at: string | null; purpose: string; hosts: string[] }
export type OAuthGrant = { id: number; created_at: string | null; last_used_at: string | null }
export type OAuthClient = { id: string; name: string; redirect_uris: string[]; scopes: string[]; created_at: string | null; grants: OAuthGrant[] }
export type OAuthRequest = { client_name: string; scopes: string[]; redirect_host: string }
export type AuditRow = {
  ts: string | null
  token_id: number
  upstream: string
  tool: string
  ok: boolean
  ms: number
  note: string
  ip: string
  actor: string
}
export type MemProject = { name: string; notes: number; last_activity: string | null; brief_version: number }
export type MemNote = {
  id: string
  ref?: string
  project: string
  kind: string
  key?: string
  epistemic: "observed" | "inferred" | "speculative"
  title: string
  body: string
  tags: string[]
  status: string
  importance: number
  source_agent: string
  created_at: string
  updated_at: string
}
export type MemReview = { id: number; project: string; cosine: number; note: MemNote; candidate: MemNote }
export type MemQuery = { project?: string; kind?: string; status?: string; q?: string; limit?: number }
export type MemBrief = {
  project: string
  version: number
  generator: string
  stale: boolean
  tier: string
  tokens: number
  generated_at: string
  body: string
  accounting: { active: number; full: number; gist: number; index: number; paged: number }
}
export type MemDelivery = { agent: string; last_session: string; at: string; brief_version: number; delivered: string[]; not_delivered: string[] }
export type MemStatus = {
  projects: number
  notes: number
  briefs: number
  queue: number
  failures_24h: number
  last_ingest: string
  last_consolidation: string
  delivery?: MemDelivery
}
export type ArchiveAlerts = { segments: number; recipient_changes: number; replica_last_run_at: string | null; replica_stale: boolean; unreplicated: number }
export type HindsightBudget = "low" | "mid" | "high"
export type HindsightTagCount = { tag: string; count: number }
export type HindsightStatus = {
  configured: boolean
  connected: boolean
  source: string
  upstream?: string
  bank_id: string
  banks: string[]
  note_count: number | null
  tags: HindsightTagCount[]
  error?: string
}
export type HindsightItem = {
  id: string
  text: string
  date: string
  type: string
  score: number | null
  tags: string[]
  context?: string
}
export type HindsightRecallIn = {
  query: string
  budget?: HindsightBudget
  tags?: string[]
  bank_id?: string
  limit?: number
}
export type HindsightRecallResp = {
  bank_id: string
  source: string
  mode: "recall" | "browse"
  total: number
  items: HindsightItem[]
}
export type HindsightRetainIn = {
  content: string
  context?: string
  tags?: string[]
  bank_id?: string
}
export type HindsightRetainResp = { ok: boolean; bank_id: string; source: string; operation_id?: string }

export type ColabAccount = {
  id: string
  label: string
  email: string
  status: "online" | "error"
  ccu_balance: number
  burn_rate_hourly: number
  assignments_count: number
  eligible_gpus?: string[]
  eligible_tpus?: string[]
  created_at?: string
  error?: string
}
export type ColabSession = {
  session: string
  account_id: string
  account: string
  email?: string
  endpoint: string
  zone?: string
  variant: string
  accelerator: string
  high_mem: boolean
  hardware: string
  created_at?: string
}
export type ColabRegion = {
  id: string
  label: string
  direct?: boolean
  scheme?: string
  host?: string
  has_auth?: boolean
}
export type ColabProbeAttempt = {
  account: string
  account_id: string
  region: string
  gpu: string
  ok: boolean
  active?: boolean
  kept?: boolean
  session?: string
  zone?: string
  hardware?: string
  duration_ms: number
  detail?: string
}
export type ColabProbeResp = {
  attempts: ColabProbeAttempt[]
  claimed?: ColabSession
}
export type ColabPoolSummary = {
  total_accounts: number
  online_accounts: number
  total_ccu_balance: number
  total_burn_hourly: number
  active_sessions: number
}
export type ColabStatusResp = {
  pool: ColabPoolSummary
  accounts: ColabAccount[]
  sessions: ColabSession[]
  regions?: ColabRegion[]
}

export type PartnerQuotas = { openai_usd: number; particle_usd: number; groundbox_usd: number; firecrawl_usd: number; cash_usd: number }
export type AgentRunPoolSummary = {
  openai_usd: number
  particle_usd: number
  groundbox_usd: number
  firecrawl_usd: number
  cash_usd: number
  total_usd: number
  active_accounts: number
  online_accounts: number
  max_accounts: number
}
export type AgentRunAccount = {
  name: string
  base_url: string
  secret_name: string
  secret_set: boolean
  enabled: boolean
  status: "ok" | "error" | "disabled" | "policy_blocked" | "skipped"
  partner_quotas: PartnerQuotas
  balance_usd: number | null
  spent_usd: number | null
  usage?: unknown
  error?: string
}
export type AgentRunAgent = {
  id: string
  agent_id?: string
  name?: string
  account: string
  kind?: string
  harness?: string
  model?: string
  definition?: Record<string, unknown>
}
export type AgentRunRun = {
  run_id: string
  agent_id: string
  account: string
  kind?: string | null
  status?: string | null
  cost_usd?: number | null
  duration_ms?: number | null
  console_url?: string
}
export type AgentRunWorkflow = {
  id: string
  name?: string
  account: string
  kind?: string
  status?: string
  cost_usd?: number | null
  duration_ms?: number | null
  definition?: unknown
  source?: string
}
export type AgentRunSandbox = {
  run_id: string
  agent_id?: string
  account: string
  kind?: string | null
  provider?: string | null
  state?: string | null
}
export type AgentRunComputerProvider = {
  id: string
  label: string
  kind: string
  status: string
  quota_usd: number
  reason?: string
}
export type AgentRunAccountsResp = { base_url: string; accounts: AgentRunAccount[]; pool: AgentRunPoolSummary }
export type AgentRunLookupQuery = { q?: string; account?: string; kind?: string; status?: string }
export type AgentRunLookupResp = {
  accounts: AgentRunAccount[]
  pool: AgentRunPoolSummary
  agents: AgentRunAgent[]
  runs: AgentRunRun[]
  workflows: AgentRunWorkflow[]
  sandboxes: AgentRunSandbox[]
}
export type AgentRunComputersResp = {
  running: AgentRunSandbox[]
  catalog: Record<string, unknown>[]
  providers: AgentRunComputerProvider[]
}
export type AgentRunDetailResp = { account: string; run: unknown; files: unknown; timeline: unknown }
export type AgentRunValidateResp = { account: string; valid: boolean; status: number; validation: unknown; error?: string }
export type LLMPreset = {
  id: string
  label: string
  kind: "openai" | "anthropic"
  base_url: string
  secret_name: string
  key_prefix: string
  rpm: number
  max_concurrent: number
  notes: string
}
export type LLMProfile = {
  max_tokens_param?: string
  drop_sampling?: boolean
  reasoning_effort?: string
  reasoning_effort_floor?: string
  strip_reasoning_effort?: boolean
  temperature?: number | null
  top_p?: number | null
  compact_tool_output?: boolean
}
export type LLMProvider = {
  id: string
  label: string
  kind: "openai" | "anthropic"
  preset: string
  base_url: string
  host: string
  secret_name: string
  secret_set: boolean
  key_policy_ok: boolean
  enabled: boolean
  allow_private: boolean
  rpm: number
  max_concurrent: number
  profile: LLMProfile
  models: number
  models_enabled: number
}
export type LLMQual = { capability: string; pass: boolean; detail: string; at: string }
export type LLMModel = {
  provider: string
  model: string
  label: string
  context: number
  price_in_usd_per_m: number | null
  price_out_usd_per_m: number | null
  enabled: boolean
  available: boolean
  source: string
  profile?: LLMProfile
  quals: LLMQual[]
  ready: Record<string, boolean>
}
export type LLMRoutePreview = {
  stage: string
  resolved_role: string
  reason: string
  est_tokens: number
  fallback_roles: string[]
  chain: string[]
  usable: boolean
  error?: string
}
export type OrchestratorConfig = {
  default_backend: "colab" | "islo" | "agentrun"
  colab_account: string
  colab_region: string
  colab_gpu: string
  colab_high_mem: boolean
  colab_session: string
  parallel_lanes: number
  agentrun_account: string
  agentrun_base_url: string
  agentrun_fast_agent: string
  agentrun_judge_agent: string
  agentrun_max_cost_usd: number
  islo_control_url: string
  islo_compute_url: string
  islo_secret_name: string
  islo_image: string
  islo_memory_mb: number
  islo_vcpus: number
  islo_internet: boolean
  redroom_url: string
  arc_gateway_url: string
  arxloit_masking: boolean
  compact_max_chars: number
}
export type IsloStatus = {
  configured: boolean
  secret_name: string
  control_url: string
  compute_url: string
  image: string
  internet_enabled: boolean
}
export type BridgeStatus = {
  arxloit_ready: boolean
  dialplans_count: number
  bins_count: number
  redroom_url: string
  arc_gateway_url: string
}
export type ArcHarnessAttach = {
  openai_base_url: string
  local_base_url: string
  anthropic_base_url: string
  auto_model: string
  stage_models: string[]
  required_scopes: string[]
  cordis_snippet: string
}
export type GateStatus = {
  gate: string
  title: string
  status: "pending" | "verified" | "failed" | "blocked"
  note: string
  actor?: string
  updated_at?: string
}
export type LaneSpec = {
  label: string
  command: string
}
export type LaneResult = {
  lane: number
  label: string
  backend: string
  sandbox_id: string
  ok: boolean
  exit_code: number
  duration_ms: number
  compacted_output: string
  raw_sha256: string
  raw_bytes: number
  anti_cheese_ok: boolean
  cheese_flags?: string[]
  secrets_redacted: number
  pans_masked: number
  cves?: string[]
  error?: string
}
export type CohortRun = {
  id: string
  target: string
  backend: string
  parallel_lanes: number
  status: string
  summary: string
  lanes: LaneResult[]
  gates: GateStatus[]
  anti_cheese_ok: boolean
  secrets_redacted: number
  pans_masked: number
  created_at: string
  finished_at?: string
}
export type OrchestratorStatusResp = {
  config: OrchestratorConfig
  islo: IsloStatus
  bridges: BridgeStatus
  colab: ColabStatusResp | null
  agentrun_pool: AgentRunPoolSummary | null
  arc_harness_attach: ArcHarnessAttach
  cohorts: CohortRun[]
}
export type LLMRole = {
  role: string
  chain: string[]
  max_concurrent: number
  rpm: number
  daily_budget_usd: number
  default_max_tokens: number
  max_output_tokens: number
  replay: boolean
  spent_today_usd: number
  reserved_usd: number
  needs: string[] | null
  unqualified: string[]
}
export type LLMUsage = {
  totals: Record<string, { calls: number; ok: number; tokens_in: number; tokens_out: number; usage_unknown: number; cost_micro: number }>
  budgets: Record<string, { budget_micro: number; committed_micro: number; reserved_micro: number }>
  rows: { id: number; ts: string; role: string; provider: string; model: string; ok: boolean; outcome: string; err_kind: string; ms: number; translated: boolean; tokens_in: number | null; tokens_out: number | null; cost_micro: number | null; caller: string }[]
}
export type LLMTestResult = { ok: boolean; ms: number; provider: string; model: string; tokens_in: number | null; tokens_out: number | null; error: string }
export type LLMQualState = { state: "none" | "running" | "done"; results: { capability: string; pass: boolean; detail: string; ms: number }[] }
export type LLMProviderIn = {
  id: string
  label?: string
  kind?: string
  preset?: string
  base_url: string
  secret_name?: string
  allow_private?: boolean
  rpm?: number
  max_concurrent?: number
  key?: string
  confirm_host: string
}
export type LLMRoleIn = {
  chain: string[]
  max_concurrent: number
  rpm: number
  daily_budget_usd: number
  default_max_tokens: number
  max_output_tokens: number
  replay: boolean
  force?: boolean
}
export type AuditQuery = { upstream?: string; tool?: string; ok?: "" | "true" | "false"; token?: string; limit?: number; offset?: number }

export type LibraryStatus = {
  total_cards: number
  total_figures: number
  active_sim_rules: number
  campaigns: string[]
  reranker_online: boolean
  reranker_model: string
  tei_online: boolean
  tei_model: string
}
export type LibraryCard = {
  id: string
  campaign: string
  concept: string
  title: string
  year: number
  venue: string
  verdict: string
  reason: string
  tree_score: number
  posterior_q: number
  chain_tree: { h_to_m: number; m_to_r: number; r_to_fig_si: number; fraud_clean: number; reproducible: number }
}
export type LibraryFigure = {
  id: string
  campaign: string
  paper_id: string
  figure_num: string
  archetype: string
  panel_layout: string
  visual_traits: string
  what_works: string
  linked_claim: string
}
export type LibraryCampaign = {
  campaign: string
  total_sources: number
  total_figures: number
  min_sources_required: number
  min_per_concept: number
  min_per_archetype: number
  concept_counts: Record<string, number>
  archetype_counts: Record<string, number>
  verdict_counts: Record<string, number>
  mean_posterior_q: number
  ready: boolean
  missing: string[]
}
export type LibrarySimEntry = {
  id: string
  rule_key: string
  domain: string
  root_cause: string
  directive: string
  salience: number
  validity: number
  score: number
  status: string
  supersedes?: string
  updated_at: string
}
export type LibraryRerankResp = {
  query: string
  campaign: string
  reranker_engine: string
  calibration: { samples: number; platt_a: number; platt_b: number; brier_score: number; brier_skill_score: number; calibrated: boolean }
  items: (LibraryCard & { neural_relevance: number; combined_score: number })[]
  judge_synthesis?: string
}

let onUnauthorized: () => void = () => {}
export function setOnUnauthorized(fn: () => void): void {
  onUnauthorized = fn
}

const isLogin = (path: string) => path === "/login" || path === "/login/github"

async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const headers: Record<string, string> = { "X-Requested-With": "cammut" }
  if (body !== undefined) headers["Content-Type"] = "application/json"
  let res: Response
  try {
    const init: RequestInit = {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      credentials: "same-origin",
    }
    if (signal !== undefined) init.signal = signal
    res = await fetch("/api/v1" + path, init)
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") throw err
    throw new ApiError(0, "Could not reach the server.")
  }
  if (res.status === 204) return undefined as T
  const text = await res.text()
  let data: unknown
  try {
    data = text ? JSON.parse(text) : undefined
  } catch {
    data = undefined
  }
  if (!res.ok) {
    if (res.status === 401 && !isLogin(path)) onUnauthorized()
    const msg = (data as { error?: string } | undefined)?.error
    const retry = Number(res.headers.get("Retry-After")) || undefined
    throw new ApiError(res.status, msg || `Request failed (${res.status}).`, retry)
  }
  return data as T
}

const enc = encodeURIComponent

export const api = {
  methods: () => request<{ password: boolean; github: boolean }>("GET", "/auth/methods"),
  me: () => request<{ username: string; github_linked: boolean; site_origin: string }>("GET", "/me"),
  login: (username: string, password: string, code: string) => request<{ ok: boolean }>("POST", "/login", { username, password, code }),
  loginGithub: (code: string) => request<{ ok: boolean }>("POST", "/login/github", { code }),
  logout: () => request<{ ok: boolean }>("POST", "/logout"),

  upstreams: {
    list: () => request<Upstream[]>("GET", "/upstreams"),
    add: (u: { name: string; url: string; bearer_secret?: string; auth_header?: string; enabled?: boolean }) => request<{ name: string }>("POST", "/upstreams", u),
    patch: (name: string, p: { url?: string; bearer_secret?: string; auth_header?: string; enabled?: boolean }) => request<void>("PATCH", `/upstreams/${enc(name)}`, p),
    remove: (name: string) => request<void>("DELETE", `/upstreams/${enc(name)}`),
    test: (name: string) => request<TestResult>("POST", `/upstreams/${enc(name)}/test`),
  },
  tokens: {
    list: () => request<TokenRow[]>("GET", "/tokens"),
    create: (t: { label: string; scopes: string[]; expires_in_hours?: number }) => request<CreatedToken>("POST", "/tokens", t),
    setScopes: (label: string, scopes: string[]) => request<void>("PATCH", `/tokens/${enc(label)}`, { scopes }),
    revoke: (label: string) => request<void>("DELETE", `/tokens/${enc(label)}`),
  },
  oauth: {
    clients: () => request<OAuthClient[]>("GET", "/oauth/clients"),
    create: (c: { name: string; redirect_uris: string[]; scopes: string[] }) =>
      request<{ client: OAuthClient; client_id: string; client_secret: string }>("POST", "/oauth/clients", c),
    setRedirects: (id: string, redirect_uris: string[]) => request<void>("PATCH", `/oauth/clients/${enc(id)}`, { redirect_uris }),
    remove: (id: string) => request<void>("DELETE", `/oauth/clients/${enc(id)}`),
    removeGrant: (id: number) => request<void>("DELETE", `/oauth/grants/${id}`),
    request: (id: string) => request<OAuthRequest>("GET", `/oauth/requests/${enc(id)}`),
    approve: (id: string) => request<{ redirect: string }>("POST", `/oauth/requests/${enc(id)}/approve`, {}),
    deny: (id: string) => request<{ redirect: string }>("POST", `/oauth/requests/${enc(id)}/deny`, {}),
  },
  colab: {
    status: (signal?: AbortSignal) => request<ColabStatusResp>("GET", "/colab/status", undefined, signal),
    startAuth: (label: string) => request<{ auth_url: string; state: string; label: string }>("POST", "/colab/auth/start", { label }),
    completeAuth: (in_: { state: string; code: string; label?: string }) => request<{ account: ColabAccount }>("POST", "/colab/auth/complete", in_),
    removeAccount: (id: string) => request<void>("DELETE", `/colab/accounts/${enc(id)}`),
    createSession: (in_: { session?: string; account?: string; region?: string; gpu?: string; tpu?: string; high_mem?: boolean }) =>
      request<{ session: ColabSession }>("POST", "/colab/sessions", in_),
    stopSession: (session: string, account?: string) =>
      request<void>("DELETE", `/colab/sessions/${enc(session)}` + (account ? `?account=${enc(account)}` : "")),
    regions: () => request<{ regions: ColabRegion[] }>("GET", "/colab/regions"),
    putRegion: (id: string, body: { label?: string; proxy_url: string }) => request<{ region: ColabRegion }>("PUT", `/colab/regions/${enc(id)}`, body),
    removeRegion: (id: string) => request<void>("DELETE", `/colab/regions/${enc(id)}`),
    probe: (body: { gpus?: string[]; accounts?: string[]; regions?: string[]; keep_first?: boolean; session?: string }) =>
      request<ColabProbeResp>("POST", "/colab/probe", body),
  },
  secrets: {
    list: () => request<SecretMeta[]>("GET", "/secrets"),
    put: (name: string, value: string, policy?: SecretPolicy) => request<void>("PUT", `/secrets/${enc(name)}`, { value, ...policy }),
    setPolicy: (name: string, policy: SecretPolicy, confirm: string) => request<void>("PUT", `/secrets/${enc(name)}/policy`, { ...policy, confirm }),
    remove: (name: string) => request<void>("DELETE", `/secrets/${enc(name)}`),
  },
  llm: {
    presets: () => request<LLMPreset[]>("GET", "/llm/presets"),
    providers: () => request<LLMProvider[]>("GET", "/llm/providers"),
    addProvider: (p: LLMProviderIn) => request<LLMProvider>("POST", "/llm/providers", p),
    patchProvider: (id: string, p: Partial<{ enabled: boolean; rpm: number; max_concurrent: number; label: string; base_url: string; confirm_host: string }>) =>
      request<void>("PATCH", `/llm/providers/${enc(id)}`, p),
    removeProvider: (id: string) => request<void>("DELETE", `/llm/providers/${enc(id)}`),
    discover: (id: string) => request<{ found: number; added: number; skipped: number; truncated: boolean; error: string }>("POST", `/llm/providers/${enc(id)}/discover`),
    models: () => request<LLMModel[]>("GET", "/llm/models"),
    addModel: (m: { provider: string; model: string; label?: string; context?: number; enabled?: boolean; price?: { in: number | null; out: number | null }; profile?: LLMProfile }) =>
      request<void>("POST", "/llm/models", m),
    patchModel: (provider: string, model: string, p: { enabled?: boolean; label?: string; context?: number; price?: { in: number | null; out: number | null }; profile?: LLMProfile }) =>
      request<void>("PATCH", `/llm/models/${enc(provider)}/${model.split("/").map(enc).join("/")}`, p),
    roles: () => request<LLMRole[]>("GET", "/llm/roles"),
    putRole: (role: string, r: LLMRoleIn) => request<void>("PUT", `/llm/roles/${enc(role)}`, r),
    promoteRole: (role: string, body: { provider: string; model: string; force?: boolean }) => request<void>("POST", `/llm/roles/${enc(role)}/promote`, body),
    routePreview: (body: { prompt: string; stage_hint?: string }) => request<LLMRoutePreview>("POST", "/llm/route-preview", body),
    removeRole: (role: string) => request<void>("DELETE", `/llm/roles/${enc(role)}`),
    test: (provider: string, model: string) => request<LLMTestResult>("POST", "/llm/test", { provider, model }),
    qualify: (provider: string, model: string) => request<{ state: string }>("POST", "/llm/qualify", { provider, model }),
    qualifyState: (provider: string, model: string) => request<LLMQualState>("GET", `/llm/qualify?provider=${enc(provider)}&model=${enc(model)}`),
    usage: (days: number) => request<LLMUsage>("GET", `/llm/usage?days=${days}&limit=30`),
  },
  orchestrator: {
    status: () => request<OrchestratorStatusResp>("GET", "/orchestrator/status"),
    putConfig: (cfg: OrchestratorConfig) => request<{ config: OrchestratorConfig }>("PUT", "/orchestrator/config", cfg),
    prelaunchColab: (body: { session?: string; account?: string; region?: string; gpu?: string; high_mem?: boolean }) =>
      request<{ session: ColabSession; probe: string; config: OrchestratorConfig }>("POST", "/orchestrator/colab/prelaunch", body),
    listCohorts: () => request<CohortRun[]>("GET", "/orchestrator/cohorts"),
    runCohort: (body: { target: string; backend?: string; lanes: LaneSpec[] }) => request<CohortRun>("POST", "/orchestrator/cohorts", body),
    updateGate: (id: string, body: { gate: string; status: string; note: string }) => request<CohortRun>("POST", `/orchestrator/cohorts/${enc(id)}/gate`, body),
  },
  memory: {
    projects: () => request<MemProject[]>("GET", "/memory/projects"),
    notes: (q: MemQuery) => {
      const p = new URLSearchParams()
      for (const [k, v] of Object.entries(q)) if (v !== undefined && v !== "") p.set(k, String(v))
      const s = p.toString()
      return request<MemNote[]>("GET", "/memory/notes" + (s ? "?" + s : ""))
    },
    brief: (project: string, tier?: "core" | "full") => request<MemBrief>("GET", `/memory/brief/${enc(project)}` + (tier ? `?tier=${tier}` : "")),
    status: (project?: string) => request<MemStatus>("GET", "/memory/status" + (project ? `?project=${enc(project)}` : "")),
    retract: (id: string) => request<void>("PATCH", `/memory/notes/${enc(id)}`, { status: "retracted" }),
    confirm: (id: string, epistemic: "inferred" | "observed") => request<MemNote>("POST", `/memory/notes/${enc(id)}/confirm`, { epistemic }),
    review: (project?: string) => request<MemReview[]>("GET", "/memory/review" + (project ? `?project=${enc(project)}` : "")),
    resolveReview: (id: number, action: "apply" | "dismiss") => request<void>("POST", `/memory/review/${id}/${action}`),
    history: (project: string, key: string) => request<MemNote[]>("GET", `/memory/history?project=${enc(project)}&key=${enc(key)}`),
    hindsightStatus: () => request<HindsightStatus>("GET", "/memory/hindsight/status"),
    hindsightRecall: (body: HindsightRecallIn, signal?: AbortSignal) => request<HindsightRecallResp>("POST", "/memory/hindsight/recall", body, signal),
    hindsightRetain: (body: HindsightRetainIn) => request<HindsightRetainResp>("POST", "/memory/hindsight/retain", body),
  },
  agentrun: {
    accounts: (signal?: AbortSignal) => request<AgentRunAccountsResp>("GET", "/agentrun/accounts", undefined, signal),
    lookup: (q: AgentRunLookupQuery = {}, signal?: AbortSignal) => {
      const p = new URLSearchParams()
      if (q.q) p.set("q", q.q)
      if (q.account) p.set("account", q.account)
      if (q.kind) p.set("kind", q.kind)
      if (q.status) p.set("status", q.status)
      const s = p.toString()
      return request<AgentRunLookupResp>("GET", "/agentrun/lookup" + (s ? "?" + s : ""), undefined, signal)
    },
    computers: (q: { account?: string; q?: string } = {}, signal?: AbortSignal) => {
      const p = new URLSearchParams()
      if (q.account) p.set("account", q.account)
      if (q.q) p.set("q", q.q)
      const s = p.toString()
      return request<AgentRunComputersResp>("GET", "/agentrun/computers" + (s ? "?" + s : ""), undefined, signal)
    },
    startRun: (in_: { account?: string; agent_id: string; prompt: string; max_cost_usd?: number }) =>
      request<{ account: string; run: Record<string, unknown> }>("POST", "/agentrun/runs", in_),
    runDetail: (id: string, account?: string, signal?: AbortSignal) =>
      request<AgentRunDetailResp>("GET", `/agentrun/runs/${enc(id)}` + (account ? `?account=${enc(account)}` : ""), undefined, signal),
    runFile: (id: string, relPath: string, account?: string, signal?: AbortSignal) => {
      const encodedPath = relPath.split("/").filter(Boolean).map(enc).join("/")
      return request<{ account: string; path: string; content_type: string; size_bytes: number; text: string }>(
        "GET",
        `/agentrun/runs/${enc(id)}/files/${encodedPath}` + (account ? `?account=${enc(account)}` : ""),
        undefined,
        signal,
      )
    },
    cancelRun: (id: string, account?: string) =>
      request<{ ok: boolean; account: string; result: unknown }>("POST", `/agentrun/runs/${enc(id)}/cancel`, account ? { account } : {}),
    controlRun: (id: string, body: { account?: string; action: "pause" | "resume" | "stop" | "cancel" | "message"; content?: string }) =>
      request<{ ok: boolean; account: string; action: string; result: unknown }>("POST", `/agentrun/runs/${enc(id)}/control`, body),
    validateWorkflow: (body: { account?: string; definition: unknown }) =>
      request<AgentRunValidateResp>("POST", "/agentrun/workflows/validate", body),
  },
  archiveAlerts: () => request<ArchiveAlerts>("GET", "/archive/alerts"),
  library: {
    status: () => request<LibraryStatus>("GET", "/library/status"),
    campaign: (campaign = "default") => request<LibraryCampaign>("GET", `/library/campaign?campaign=${enc(campaign)}`),
    cards: (q: { campaign?: string; concept?: string; q?: string; limit?: number } = {}) => {
      const p = new URLSearchParams()
      if (q.campaign) p.set("campaign", q.campaign)
      if (q.concept) p.set("concept", q.concept)
      if (q.q) p.set("q", q.q)
      if (q.limit) p.set("limit", String(q.limit))
      const s = p.toString()
      return request<LibraryCard[]>("GET", "/library/cards" + (s ? "?" + s : ""))
    },
    figures: (q: { campaign?: string; archetype?: string; q?: string; limit?: number } = {}) => {
      const p = new URLSearchParams()
      if (q.campaign) p.set("campaign", q.campaign)
      if (q.archetype) p.set("archetype", q.archetype)
      if (q.q) p.set("q", q.q)
      if (q.limit) p.set("limit", String(q.limit))
      const s = p.toString()
      return request<LibraryFigure[]>("GET", "/library/figures" + (s ? "?" + s : ""))
    },
    sim: (domain = "") => request<LibrarySimEntry[]>("GET", "/library/sim" + (domain ? `?domain=${enc(domain)}` : "")),
    rerank: (body: { query: string; campaign?: string; concept?: string; limit?: number; with_llm_judge?: boolean }) =>
      request<LibraryRerankResp>("POST", "/library/rerank", body),
  },
  audit: (q: AuditQuery) => {
    const p = new URLSearchParams()
    if (q.upstream) p.set("upstream", q.upstream)
    if (q.tool) p.set("tool", q.tool)
    if (q.ok) p.set("ok", q.ok)
    if (q.token) p.set("token", q.token)
    if (q.limit) p.set("limit", String(q.limit))
    if (q.offset) p.set("offset", String(q.offset))
    const s = p.toString()
    return request<AuditRow[]>("GET", "/audit" + (s ? "?" + s : ""))
  },
}
