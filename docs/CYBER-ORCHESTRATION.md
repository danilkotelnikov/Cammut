# Cammut Multi-Stage Vulnerability Auditing and Sandbox Orchestration

## System Topology

Cammut unifies model routing, persistent Hindsight memory, defensive data masking, and isolated sandbox execution behind one authenticated HTTP and MCP gateway. Arc Harness connects directly to Cammut's OpenAI-compatible gateway route (`/v1/llm/chat/completions` and `/v1/llm/models`) using a scoped bearer token (`llm/role/*` and `llm/provider/*`). Every incoming completion request with `model: "auto"` or `model: "role:auto"` passes through a deterministic stage classifier that selects one of four specialized role chains (`cyber-cli`, `cyber-triage`, `cyber-audit`, `cyber-judge`) or the general `assistant` chain.

Parallel verification workers execute inside isolated sandboxes across three configurable compute backends: Cammut's multi-account Google Colab Pro+ pool pinned to `Compute-3` (`acct3`, `2500.0` CCU balance), AgentRun Groundbox containers (`acct1` and `acct2` partner credit pools), and Islo microVM sandboxes (`api.islo.dev` control plane and `ca.compute.islo.dev` compute plane). Before any trace enters a remote prompt or persistent memory note, ArXloit Core (`internal/arxloit`) scrubs credentials (`[REDACTED:R007]`), masks 12-to-19-digit payment identifiers to `6+4` format, and extracts defanged indicators. Raw analyzer outputs from Slither, Foundry, Semgrep, and Python AST scripts are archived by SHA-256 digest while Cammut returns compact profiler summaries to the model context.

## Arc Harness Quarantine Diagnosis

Forensic inspection of Windows 11 desktop deployments identified two coupled defects that caused `Arc Harness.exe` to vanish from `%LOCALAPPDATA%\Programs\Arc Harness\`:

1. **Behavioral quarantine of unsigned runtime binary extraction**: On `03.XII.2026` at `03:16:32`–`03:17:47` local time, Microsoft Defender logged Events `1116` and `1117` (`Behavior:Win32/LummaStealer.CI!MTB`, Threat ID `2147936893`) against `Arc Harness.exe` (`PID 34664`). The trigger occurred when `plugins/arc-web-crawler/lib/runner.js` materialized a 121 MB unsigned PyInstaller executable (`arc-crawler-engine.exe`) from `app.asar` into `~/.arc/cache/arc-web-crawler/bin/7b3de123edafaa6c5e2c34bf2e5382ebdeadf445abb594d28f77e73d094b84e3.exe`, launched it hidden (`windowsHide: true`), unpacked `_MEI` runtime files into `%TEMP%`, drove headless Chromium, and wrote `~/.arc/cache/arc-web-crawler/cookies.json`. Defender quarantined `Arc Harness.exe`, its Start Menu and Taskbar `.lnk` shortcuts, and its `HKCU` uninstall registry key, scheduling final file deletion for the next operating system reboot. When Windows rebooted on `07.XII.2026` at `16:28:22`, Session Manager completed the pending deletion at `16:28:24`, leaving Electron `44.7.0` support DLLs and `resources/app.asar` without the host executable.
2. **Stale installer target path**: `ArcHarnessApp/tools/install.mjs` defaulted to `%LOCALAPPDATA%\Programs\DeepSeek Harness\resources`, a folder removed on `07.XI.2026`. Subsequent archive builds in `ArcHarnessApp/build/app.asar` remained unapplied unless `ARC_RESOURCES` was overridden explicitly.

The engineering repair updates `runner.js` on Windows to execute plain `.py` crawler modules through the signed Python runtime (`arc-primary-runtime\dependencies\python\python.exe` or `miniforge3\python.exe`) with zero `.exe` cache extraction, and updates `install.mjs` to auto-detect `Programs\Arc Harness\resources` and verify host executable presence.

## Literature Appraisal

Seven primary studies and four open-source security harnesses anchor the architecture. Journal and institutional prestige carry zero weight; each source is evaluated on methods-to-results parity and reproducible execution (`arXiv:2611.18856`).

| Source | Identifier | Core Empirical Finding | Architectural Consequence |
| --- | --- | --- | --- |
| Dong / Ding et al. (2026) | `arXiv:2608.25667` | Surveys AI slop in vulnerability triage; HackerOne valid submission rates fell near 5% as models confabulate tool outputs, hallucinate CWEs on safe code, and repackage silent historical commits. | Prohibits prose-only vulnerability claims; enforces active neuro-symbolic execution and prior-art deduplication at Gate G0 and Gate G1. |
| Shi et al. (2026) | `arXiv:2606.04460` | Introduces CyberGym-E2E across 920 real OSS-Fuzz vulnerabilities in 139 repositories (median 613,227 LOC); end-to-end discovery and PoC synthesis drop sharply without sandboxed build parity or tamper-proof test scripts. | Runs parallel workers inside immutable container sandboxes with read-only test harnesses and post-patch regression checks. |
| Wang et al. (2025) | `arXiv:2506.02548` | Evaluates 1,507 real-world vulnerabilities across 188 projects in CyberGym; single-shot static prompting misses multi-file dataflow invariants. | Pairs repository-level static slicing with iterative multi-lane hypothesis testing. |
| Nie et al. (2025) | `arXiv:2512.07533` | Trains `VulnLLM-R-7B` with program-state reasoning and CodeQL call-path retrieval across 50+ CWEs, outperforming pattern-matching classifiers and discovering 15 zero-day flaws. | Dedicates Stage 1 (`cyber-triage`) to fast 7B–30B reasoning models fed by deterministic AST and call-graph slices. |
| Yan et al. (2026) | `arXiv:2609.01481` | Formalizes Harness-of-Harness separation between read-only planners, bounded implementers, and independent fresh-context evaluators linked by a persistent evidence index. | Isolates Stage 2 audit lanes from Stage 3 cross-family disprovers and stores SHA-256 receipts per gate. |
| Xu et al. (2026) | `arXiv:2610.14224` | Introduces Propose-Probe-Compose loops with cross-task memory carry-over across heterogeneous tool environments. | Drives cohort ideation from Cammut Hindsight notes and losing-lane profiler traces before composing verified primitives. |
| Paradigm & OpenAI (2026) | `https://github.com/paradigmxyz/evmbench` | Benchmarks smart-contract detection, patching, and pinned-chain verification across isolated container workers with opaque RPC credentials. | Keeps RPC and API keys inside Cammut Vault outside worker sandboxes and requires multi-block deterministic reproduction. |
| S1N6H (2026) | `https://github.com/S1N6H/pentest-harness` | Implements hot-swappable provider cards, tool-output pruning, and durable background job queues for authorized security assessments. | Inspires Cammut's per-model profile controls, stdout compactor, and rotating Colab worker registration. |
| m14r41 (2026) | `https://github.com/m14r41/PentestingChecklist` | Structures 1,000+ security checks across 23–26 platforms (`Platform -> Category -> Technology -> Check`). | Seeds deterministic checklist coverage states (`open`, `in_test`, `verified`, `closed`, `na`) so cohorts cover authorization and boundary invariants systematically. |

## Stage Routing and Model Roster

Every model active in Cammut's stage chains is verified against `shared/models.tsv` (`2026` current tier) or primary dated publication (`VulnLLM-R-7B`, `arXiv:2512.07533`, Dec 2025). Wholesale Colab Compute Units (`30`–`45` USDT for `5,000`–`7,500` CCU, `$0.0060`/CCU midpoint) allow bulk repository triage and 4-lane sandbox verification on `Compute-3` (`2500.0` CCU) for under `$10` per two billion tokens, reserving partner-credit or hosted frontier calls strictly for surviving candidates.

| Stage Role | Cammut Role ID | Recommended Current Models (`models.tsv` / Verified) | Hardware / Upstream Target | Workload Routing Trigger |
| --- | --- | --- | --- | --- |
| Stage 0 CLI & Config | `cyber-cli` | `Inkling-2-Mini` (`2026-11`), `GLM-5.3-Flash` (`2026-08`), `Gemini-4-Hydrogen` (`2026`) | Colab `L4`/`G4` on `Compute-3` or `agy` bridge | Short terminal flag synthesis, Semgrep/Slither CLI arguments, JSON/YAML schema extraction (`< 4,000` input tokens). |
| Stage 1 Triage | `cyber-triage` | `VulnLLM-R-7B` (`arXiv:2512.07533`, `2025-12`), `Qwen3.8-Flash-Next` (`2026-08`), `Particle-1` (AgentRun fast tier) | Colab `A100`/`G4` on `Compute-3` or AgentRun `acct1`/`acct2` | Bulk AST sink filtering, call-graph pre-screening, and checklist state sweeps across repository shards. |
| Stage 2 Deep Audit | `cyber-audit` | `Qwen3.8-27B` (`2026-08`), `DeepSeek-V4.1-Flash` (`2026-10`), `Gemini-4-Carbon` (`2026`), `Kimi-K3.1-Pro` (`2026-11`) | Colab `G4` 96 GB / `H100` 80 GB on `Compute-3`, RedRoom (`127.0.0.1:7425`), or Cammut providers | Cross-file taint analysis, smart-contract accounting invariants, and local sandbox verification test authoring. |
| Stage 3 Disprover & Judge | `cyber-judge` | `GPT-6.2-Sol` (`2026-11`), `GPT-6-Astra` (`2026-11`), `Claude-Opus-5.5` (`2026-09`), `Claude-Fable-5.2` (`2026-11`), `OrcaCyber-Zero-1.5` (`2026-10`) | AgentRun `cybersec-openai` (`gpt-6.2-sol`) / `arc-astra-auditor` (`gpt-6-astra`), `agy` 1M bridge, or Arcee-Trinity ZDR | Adversarial false-positive disproof (Gate G2) and cross-family impact arbitration (Gate G3a/G3b) on surviving sandbox-reproduced findings. |

When a client calls `POST /v1/llm/chat/completions` with `model: "auto"` or `model: "role:auto"`, Cammut inspects:
1. Explicit `X-Cammut-Stage` header override when supplied by an automated workflow.
2. Verification and disproof markers (`gate g2`, `gate g3`, `disprove`, `cross-family`, `cybersec.report/1`, `arc.audit/1`) which route to `role:cyber-judge`.
3. Multi-file code, Solidity/Foundry invariants, CWE trace blocks, or large context payloads (`>= 12,000` estimated tokens or code fences with security audit keywords) which route to `role:cyber-audit`.
4. Bulk AST triage, sink scanning, or checklist classification markers which route to `role:cyber-triage`.
5. Compact CLI command, tool-flag, or config requests (`< 3,500` tokens with shell/tool syntax markers) which route to `role:cyber-cli`.
6. General queries, which fall back cleanly through `role:assistant` and `role:scribe`.

When a stage role chain is empty, the resolver cascades deterministically (`cyber-cli -> cyber-triage -> cyber-audit -> assistant -> scribe`) so Arc Harness requests always resolve to a live chain.

## Verification Ledger Gates

Every candidate vulnerability hypothesis progresses through six sequential gates (`G0` through `G5`) stored in Cammut's orchestrator SQLite tables:

1. **Gate G0 — Prior-Art and Scope Deduplication**: Queries repository documentation, audit disclosures, Cammut Hindsight notes, and public advisories via Arc Crawler to discard known issues and out-of-scope components.
2. **Gate G1 — Deterministic Sandbox Reproduction**: Runs isolated verification tests inside `Compute-3` Colab, AgentRun Groundbox, or Islo sandboxes. Solidity tests undergo static cheatcode inspection rejecting unauthorized state overrides (`vm.prank` on privileged admin addresses, `vm.store` on target vaults, or `vm.deal` inside tested frames) across multiple historical block heights. Application targets reproduce strictly inside isolated container fixtures.
3. **Gate G2 — Intended-Design Disprover**: Dispatches an adversarial disprover prompt to `role:cyber-judge` tasked with refuting the finding under documented trust assumptions, role permissions, fee parameters, and economic gas bounds.
4. **Gate G3 — Cross-Family Second Opinion**: Evaluates surviving findings on an independent model family (`GPT-6.2-Sol` on AgentRun when Gemini or Qwen authored the candidate) to verify root-cause arithmetic and severity classification.
5. **Gate G4 — Concrete Impact Quantification**: Measures affected state or locked value against programme thresholds using read-only state queries.
6. **Gate G5 — Mandatory Owner Confirmation**: Locks external network probing, report export, and bounty submission behind an explicit human sign-off queue in Cammut and Arc Harness. No automated worker can mark `G5` passed on its own.

## Parallel Sandbox Plane

Cammut's `internal/orchestrator` package coordinates parallel worker cohorts across three sandbox providers plus two local security bridges:

- **Colab Pro+ (`Compute-3` Default)**: Connects through `internal/colab` (`acct3`, label `Compute-3`, `2500.0` CCU). Operators can tweak accelerator shape (`G4`, `A100`, `H100`, `L4`, `T4`, `CPU`), toggle `High-RAM`, pre-launch persistent sessions manually from the Cammut UI before an audit session, run parallel Python/shell verification tasks, and unassign runtimes immediately when queues drain.
- **AgentRun Partner Sandboxes**: Connects through `AGENTRUN_API_KEY` (`acct1`) and `AGENTRUN_API_KEY_2` (`acct2`), utilizing configured OpenAI, Particle-1, Groundbox, and Firecrawl partner credit pools per account. Parallel fast lanes execute on `cybersec-particle` (`particle-1`) while cross-verification runs on `arc-astra-auditor` (`gpt-6-astra`) or `cybersec-openai` (`gpt-6.2-sol`) under configurable per-run USD caps (`$2.00` default).
- **Islo MicroVM Sandboxes**: Speaks Islo's OpenAPI 3.1 protocol natively over `internal/netguard`. It exchanges `ISLO_API_KEY` at `POST https://api.islo.dev/auth/token` for a cached session JWT and provisions isolated sandboxes (`internet_enabled: false`) via `POST https://ca.compute.islo.dev/sandboxes`. Parallel verification commands run through `POST /sandboxes/{name}/exec`, poll `GET /sandboxes/{name}/exec/{exec_id}`, and clean up via `DELETE /sandboxes/{name}`.
- **ArXloit and RedRoom Bridges**: Applies `arxloit.RedactAndMask` and `arxloit.ExtractIOCs` across every sandbox stdout/stderr stream and compacts raw logs exceeding `4,000` characters into structured head/tail + error/revert frames paired with a content-addressed SHA-256 digest. Connects optional local `RedRoom` (`127.0.0.1:7425/v1`) and `Arc Gateway` (`127.0.0.1:7424`) routes as first-class presets in the Cammut provider registry with health checks and private-address policy guards.

## Cammut Console Interface

The Cammut Console (`/console/llm`) provides five integrated views styled with the Cammut `kit.css` C2 design system:

1. **Providers**: One-click presets for Antigravity CLI bridge (`agy`), Colab Pro+ Tunnel (`Compute-3`), RedRoom Local Door (`127.0.0.1:7425`), Arc Local Gateway (`127.0.0.1:7424`), OpenRouter, Gemini API, NVIDIA NIM, and Anthropic, with Vault host-pinning confirmation.
2. **Models**: Inline toggle switches, human-readable labels, context window badges, per-model settings dialog (`Temperature`, `Top-P`, `Reasoning effort`, `Reasoning floor`, `Max tokens field`, `Drop sampling`, `Compact tool outputs`), one-click **"Set primary for role"** quick switcher, and synthetic qualification badges.
3. **Roles & Auto-Router**: Visual fallback chain builder for `cyber-cli`, `cyber-triage`, `cyber-audit`, `cyber-judge`, `assistant`, and Hindsight roles, paired with an interactive **Auto-Router Preview** and a copy-ready **Attach to Arc Harness** configuration card (`/v1/llm`, `model: auto`, and `cordis.patch.yml` snippet).
4. **Sandboxes & Compute**: Unified control panel for pinning `Compute-3`, selecting GPU and High-RAM shapes, and manually pre-launching or stopping Colab Pro+ runtimes. The same view configures Islo (`ISLO_API_KEY`) and AgentRun Groundbox sandboxes, checks ArXloit and RedRoom health, and launches parallel verification cohorts with `G0–G5` gate tracking.
5. **Usage**: Per-role call counts, token accounting, latency, and daily USD spend against role caps.

## Live Verification and Hardening

Runtime checks on `07.XII.2026` validated `Compute-3` (`acct3`, `2500.0` CCU balance) across accelerator shapes. Because Google Colab returned regional HTTP 503 capacity refusal on `G4`, `Compute-3` defaults to `NVIDIA L4` High-RAM (`23,034 MiB` VRAM, `52 GiB` system RAM, `Linux 6.6.159+`, `Python 3.13.16`), which passed a 4-lane concurrent workspace test in `1,244 ms` and incorporates automatic failover (`L4 -> T4 -> CPU`) before clean unassignment.

Independent cross-family verification ran on AgentRun `cybersec-openai` (`GPT-6.2-Sol`) and `arc-astra-auditor` (`GPT-6-Astra`) and produced five concrete security hardenings implemented in the codebase:
1. **Islo bearer origin binding (`G3-01`)**: Enforces matching HTTPS registrable trust domains between `islo_control_url` and `islo_compute_url`, hashes both endpoints into the JWT cache key, and blocks HTTP redirects on authenticated requests.
2. **Per-cohort Colab directory isolation (`G3-02`)**: Scopes each shared-session lane under `/content/cammut-lanes/<cohort-id>/lane-<n>` with an `EXIT` cleanup trap so concurrent cohorts do not overwrite sibling files.
3. **Principal entitlement filtering on `auto` (`G3-03`)**: Filters candidate stages through the caller's token scopes (`ResolveAutoFor`) and restricts `llm/role/auto` strictly to the declared stage bundle, excluding `hindsight-*` and `direct`.
4. **UTF-8 rune-safe log compaction (`G3-05`)**: Cuts multi-byte logs strictly on valid UTF-8 rune boundaries while keeping total compacted bytes within `maxChars`.
5. **Cryptographic `Gate G5` evidence binding and runtime isolation (`G3-07`, `G3-08`)**: Appends the cohort's combined lane SHA-256 digest to authenticated owner `G5` sign-off records, passes `-s -B` to bundled Arc Python runtimes, and refuses silent fallback to unsigned Windows binaries in `auto` mode.

