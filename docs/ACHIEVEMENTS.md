# Recent achievements

Window: 19.XII.2026 to 1.I.2027. Each entry cites its source.

## 21.XII.2026: Arc Harness 0.8.0

Commit `bf5a3f5` on `danilkotelnikov/Arc-Science` shipped the pure-Rust streaming gateway, Phase 8 HoH SOTA gates, single-directory compaction, and a CI overhaul. Source: GitHub commits list.

## 26.XII.2026: Cammut console and site refresh

The live `app.cammut.cc/console/` serves the enterprise console built from `index-CpBzYNoi.js` (498,336 B) with views for Servers, Tokens, Memory, Sandboxes, Apps, LLM, Agent setup, and Audit, plus `/api/v1/services`, `/api/v1/overview`, and `/readyz`. The static site at cammut.cc lists release 1.0.0 at 26.XII.2026. Source: live headers and `site/versions.json`.

## 28.XII.2026: Arc Harness 1.0.0 merged

PR #56 merged to main as `580c8c1` (feature commit `8ea56810`): six-model routing (Astra, Muse, Laser Blue, Hinoki, Kimi, Ergo), Pi Roam parity, OffSec and ARTEX scope guards, three embedded zero-dependency decision and memory models under 250 KiB, and hardened installer, Donut, and SIM paths from cross-family reviews. Source: GitHub PRs and commits.

## 30.XII.2026: Arc Harness 1.0.0 release verification

- 233/233 Rust workspace tests, 954/954 Node tests, 35/35 Python crawler tests, 26/26 live doctor checks, 60/60 version-sync targets, 69/69 visual UI crawl screens across first-run, dark, and light modes, 0 privacy leaks.
- Local install and live health gate: 9 compiled and 10 staged pure-Rust 1.0.0 binaries, 41 profile plugin copies across 11 plugins, loopback `arc-gateway-rs` 1.0.0 on port 7424.
- Decision-model benchmark: 50/50 autonomous verified completion, 53.5% lower wall time, and 35.6% lower token spend across a 50-scenario, 5-domain counterbalanced live A/B run; tournament models lowered Brier scores by 51.6%, 71.8%, and 78.6%.
- Sources: Cammut Hindsight notes dated 29-30.XII.2026 (`project:Omniverso`) and GitHub commits.

## 1.I.2027: Cammut audit and site refresh

- Code review and defensive audit of cammut.cc, app.cammut.cc/console, mcp.cammut.cc, and arcscience.app recorded in [docs/AUDIT.md](AUDIT.md).
- Worktree fixes: fail-closed throttle for unparseable client IPs; console CSP `object-src 'none'`, Permissions-Policy, and COOP; edge response hardening and error headers; conditional Caddy headers; gateway, edge, and site `security.txt`; single-quote escaping in `setup.js`; single font source shared with the console.
- Site redesign on the console design system with the Ctrl K docs palette, quick-connect tabs, milestones timeline, TOC scroll spy, mobile docs drawer, and build-time contrast, inline-script, and semantics gates.
- Verified locally: `go test ./internal/gateway ./internal/web ./cmd/cammut` pass; web suite 20 files, 167 tests pass; site build 26 files, 282.0 KiB, all checks pass.

## Open maintenance items

- Cammut PR #5 (Memory empty state, branch `cursor/memory-empty-status-5c8f`) and PR #2 (CI budget, base from 14.XI.2026) remain open.
- Arc-Science dependabot PRs #57 to #60 opened on 1.I.2027 for `actions/upload-artifact`, `actions/download-artifact`, `actions/setup-node`, and `anthropics/claude-code-action`.
- GitHub `main` of Cammut still holds the 0.4.0 site and lags the live 1.0.0 console by the uncommitted 110-file working tree in `Cammut-public`; the console sync needs a verified commit.
