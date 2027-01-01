---
title: Recent achievements
order: 12
description: Verified project milestones for 19.XII.2026 to 1.I.2027 across Cammut and Arc Harness.
---

# Recent achievements

The window 19.XII.2026 to 1.I.2027 closed two release arcs. Every number below comes from a build, test, or live header measured in this window.

## Arc Harness 0.8.0 (21.XII.2026)

- Pure-Rust streaming gateway, Phase 8 HoH SOTA gates, single-directory compaction, and a CI overhaul shipped on main (commit bf5a3f5).

## Cammut console refresh (26.XII.2026)

- The 1.0.0 enterprise console serves cream C2 design tokens and views for Servers, Tokens, Memory, Sandboxes, Apps, LLM, Agent setup, and Audit, with live `/api/v1/services` probes, an `/api/v1/overview` summary, and `/readyz`.
- The static site at cammut.cc shares the console tokens, self-hosted Geist fonts, zero cookies, and zero external requests.

## Arc Harness 1.0.0 (28.XII.2026 to 30.XII.2026)

- PR #56 merged six-model routing (Astra, Muse, Laser Blue, Hinoki, Kimi, Ergo), Pi Roam parity, OffSec scope guards, and three calibrated decision and memory models.
- Release verification passed 233 Rust workspace tests, 954 Node tests, 35 Python crawler tests, 26 live doctor checks, 60 version-sync targets, 69 visual UI crawl screens, and 0 privacy leaks.
- A 50-scenario, 5-domain counterbalanced live A/B benchmark reported 50/50 autonomous verified completion, 53.5% less wall time, and 35.6% less token spend with the decision models.
- The public documentation site ships zero CDN requests.

## Cammut audit and site refresh (1.I.2027)

- A full code review and defensive audit of cammut.cc, app.cammut.cc/console, mcp.cammut.cc, and arcscience.app is recorded in [docs/AUDIT.md](https://github.com/danilkotelnikov/Cammut/blob/main/docs/AUDIT.md).
- New site features: Ctrl K documentation palette, quick-connect client tabs, table-of-contents scroll spy, recent milestones timeline, security.txt, and build-time contrast and inline-script gates.
- Gateway hardening: unparseable client addresses stay in the failed-token throttle; console CSP adds `object-src 'none'`, Permissions-Policy, and Cross-Origin-Opener-Policy; edge 401 responses add HSTS and nosniff; duplicate X-Content-Type-Options ownership leaves the Caddy template.
