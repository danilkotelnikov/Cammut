# Cammut and arcscience.app audit

Date: 1.I.2027. Scope: `https://cammut.cc`, `https://app.cammut.cc/console/`, `https://mcp.cammut.cc/mcp`, and `https://arcscience.app` (11 sitemap pages). The request spelled the research site as `arcsience.app`; DNS returned no records for that spelling, so the audited host is `arcscience.app` and the typo domain is recorded as finding A-06.

## Method

- Live evidence: passive HTTP and TLS audit (`cybersec_blue_triage http_tls_audit`), DNS resolution, response headers, compressed transfer sizes with `curl`, per-page semantic HTML audit over both sitemaps, `robots.txt`, `sitemap.xml`, and `/.well-known/security.txt` probes.
- Source evidence: `go test ./...` and the web vitest suite, `cybersec_blue_triage static_audit` and `secret_scan`, and targeted reads of the gateway, client IP, web handler, vault, auth, OAuth, admin CSRF guard, Caddy template, edge Worker, site generator and browser scripts.
- Independent model review: three Muse Wonder Full runs (`muse-wonder-full-1.0`, reasoning effort `max`) covering Cammut security and code, site design, and arcscience.app.

## Verdict

Cammut 1.0.0 holds a strong baseline: strict CSP on the static site, OAuth 2.1 with PKCE `S256` and exact redirect matching, vault encryption with HKDF-separated keys, Argon2id passwords with constant-time comparison, a CSRF guard on the console API, and audit rows without bodies. The confirmed defects sit at the edges: an unknown client IP skipped the failed-token throttle, the edge 401 responses carried no hardening headers, the Caddy template duplicated `X-Content-Type-Options` with the Go console handler, the console CSP lacked `object-src 'none'`, no host served `security.txt`, and the repository lagged production. arcscience.app has no high or critical issue on the live surface; its urgent work is copy accuracy, JavaScript weight, PDF weight, and CSP tightening.

## Findings: Cammut platform

| ID | Severity | Area | Status | Evidence | Smallest fix |
|---|---|---|---|---|---|
| C-01 | Medium | Safety | Fixed in worktree | `internal/gateway/gateway.go` `isLoopback` returned true when `net.ParseIP` failed, so `checkToken` skipped `Throttle.Check` and `Throttle.Fail` for an unparseable address. | `isLoopback` now returns true only for a parsed loopback IP; test `internal/gateway/loopback_test.go` covers `""`, `not-an-ip`, `127.0.0.1`, `::1`, `::ffff:127.0.0.1`, `203.0.113.7`. |
| C-02 | Low | Consistency, safety | Fixed in worktree | Live `app.cammut.cc/console/` returned `X-Content-Type-Options: nosniff; nosniff`; the Go handler sets it and the generated Caddyfile set it again. | Caddy template (`cmd/cammut/setup.go`) now uses conditional `?` headers for `X-Content-Type-Options`, `Referrer-Policy`, `Cross-Origin-Opener-Policy`, and `Permissions-Policy`. Redeploy or regenerate the Caddyfile. |
| C-03 | Medium | Safety | Fixed in worktree | Live 401 from `mcp.cammut.cc/mcp` carried only `server: cloudflare`; no HSTS, `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, or CSP. | `edge/src/index.ts` hardens every response (HSTS, nosniff, frame deny, referrer, HTML CSP) including error and OAuth pages. |
| C-04 | Low | Safety | Fixed in worktree | Console CSP lacked `object-src 'none'`, `Permissions-Policy`, and `Cross-Origin-Opener-Policy`. | `internal/web/web.go` adds `object-src 'none'`, `Permissions-Policy`, and `COOP: same-origin`; `internal/web/web_test.go` asserts them. |
| C-05 | Info | Safety | Fixed in worktree | `/.well-known/security.txt` returned 404 on cammut.cc, app.cammut.cc, and mcp.cammut.cc. | Added `site/public/.well-known/security.txt`, a gateway route in `internal/gateway/gateway.go`, and an edge route in `edge/src/index.ts`. |
| C-06 | Low | Safety | Fixed in worktree | `site/src/setup.js` escaped `& < > "` but not `'`; every `innerHTML` sink receives constants, regex-validated names, or URL-serialized values, so the context was safe. | `esc()` now escapes `'` as `&#39;`. |
| C-07 | Low | Safety | Open, accepted | `internal/crawler/py/crawler_engine.py` retries a robots.txt fetch with `verify=False` after a certificate error when `ARC_TLS_RELAX` is set. | Preferred: delete the insecure retry and fail closed. Current state is an explicit operator opt-in. |
| C-08 | Low | Consistency | Open | GitHub `main` `site/versions.json` is 0.4.0; live cammut.cc reports 1.0.0 (26.XII.2026). The local `Cammut-public` working tree holds the 1.0.0 site and a 110-file console diff whose build (`index-CpBzYNoi.js`, 498,336 B) matches the live console. | This branch brings `site/`, `README.md`, and `docs/` to 1.0.0. The console tree sync needs its own verified commit and release. |
| C-09 | Low | Consistency | Open | GitHub release `v1.0.0` was published 9.XII.2026; the site changelog lists 1.0.0 at 26.XII.2026. | Use one release date, or label 26.XII.2026 as the console and site refresh. |
| C-10 | Info | Performance | Open | Console JS is 498,336 B raw and 147,492 B gzip (2.44 s transfer from Moscow in one sample); CSS 30,074 B and 6,513 B gzip; HTML shell 546 B. | Split routes with dynamic import; keep the first-load bundle under 100,000 B gzip. |
| C-11 | Info | Load balance | Open | `cammut.cc` and `app.cammut.cc` resolve to one IPv4 address `130.12.44.137` (Caddy, no IPv6, no CDN); `mcp.cammut.cc` sits on Cloudflare anycast (`104.21.16.1`, `104.21.32.1`) in front of one origin through Tunnel; site assets use `max-age=3600` and HTML `no-cache`. | Proxy apex and app through Cloudflare, publish AAAA records, serve hashed assets with a one-year immutable cache, and keep a one-page restore runbook. |
| C-12 | Low | Quality | Open | Two tests flaked under cold parallel load: `TestHindsightHTTPFallbackValidationRedactionAndSSRF` in `internal/admin` (netguard dial timeout) and `TestRawLifecycleInitializeListCallPingAndErrors` in `internal/gateway` (10.02 s client timeout); each passed alone (2.35 s and 0.30 s) and on suite rerun (10.8 s). | Run both at `-count=20` in CI and fix the nondeterminism at their seams. |

### Verified controls and false positives

- LLM body cap: the review flagged `authenticateLLM` for having no `MaxBytesReader`. `internal/llmapi/api.go` caps the body at `maxRequestBody` and `internal/llmapi/api_test.go:305` asserts HTTP 413. No change.
- SQL string concatenation: every `static_audit` hit concatenates a compile-time column list (`SELECT ` + `provCols` ...) or formats a static PRAGMA number; all request values are bound parameters.
- Password hashing: Argon2id (`m=19 MiB`, `t=2`, `p=1`) with constant-time comparison and bounded hashing slots. Unknown users verify against a dummy hash.
- CSRF: `internal/admin/admin.go` `guard` requires `X-Requested-With: cammut`, an allowlisted `Origin`, and `application/json` for every non-GET request.
- Cookies: public session cookie is `Secure`, `HttpOnly`, `SameSite=Strict`; the SSH-only loopback listener uses a non-Secure cookie name by design; GitHub OAuth cookies use the `__Host-` prefix with `Secure` and `HttpOnly`.
- Token verification: SHA-256 lookup, constant-time compare, expiry and revocation checks.
- Secret scan: 38 hits, all redacted test fixtures or documentation strings; no live credential found.

### Needs-validation register (Cammut)

| ID | Missing fact | Check |
|---|---|---|
| NV-01 | Client IP recorded through the edge Worker and Tunnel | Send `/mcp` calls from two external addresses and read `X-Cammut-Client-IP` in gateway logs and audit rows. |
| NV-02 | Live login `Set-Cookie` flags | After deploy, `curl -sI` a login response and confirm `Secure; HttpOnly; SameSite=Strict`. |
| NV-03 | OAuth DCR abuse and refresh reuse | Edge limits registration to 10 per IP per hour (`edge/src/index.ts`); Cammut OAuth limits token calls 5 per 30 s and authorize 2 per 20 s (`internal/oauth/http.go`); confirm refresh reuse revokes the token family with a test. |
| NV-04 | Non-POST caps on archive and memory routes | Enumerate methods and confirm request and response caps plus timeouts. |
| NV-05 | Console path traversal probes | Probe `/console/../`, `%2e%2e%2f`, double slashes, and backslashes; confirm no source map ships. |
| NV-06 | Dependency vulnerability scan | Run `go list -m all` with a vulnerability database and a locked web install, then compare a clean rebuild of embedded assets. |

## Findings: arcscience.app

| ID | Severity | Area | Status | Evidence | Smallest fix |
|---|---|---|---|---|---|
| A-01 | Medium | Consistency | Open | Homepage meta, `og:description`, and `twitter:description` read "around advanced harness-gated approach where the environment make our results humanely acceptable"; `humanely` appears 5 times on the home page. | Replace with: "We build AI tools for computational biology and chemistry. A harness checks each result so a person can verify the result before use." Run the same check across all 11 pages. |
| A-02 | Medium | Performance | Open | Known JS modules sum to 324,774 B raw (`arcstyle` 206,310 B and 73,486 B gzip, `diagrams` 49,796 B, `motion` 28,407 B, `mol-antibody` 40,261 B, six more molecule modules); CSS 48,026 B and 14,506 B gzip; `arcstyle` loads on text-only pages too. | Split `arcstyle` by route, load molecule modules with dynamic `import()` behind an `IntersectionObserver`, add static posters, enforce 100,000 B gzip initial JS. |
| A-03 | Medium | Performance, UX | Open | Five PDFs total 21.0 MB; the supplement alone is 9.3 MB; links carry no page count or HTML abstract. | Label size, pages, and date; add an HTML abstract per report; subset fonts, linearize, and split the supplement when it stays above 5 MB. |
| A-04 | Medium | Safety | Open | CSP allows `unsafe-inline` for scripts and styles and the Cloudflare Insights host. | Inventory inline blocks, move them to hashed files, run a seven-day report-only policy, then enforce the strict header. |
| A-05 | Low | Availability | Open | No AAAA records; two Cloudflare anycast IPv4 addresses (`104.21.42.95`, `172.67.204.187`). | Enable IPv6 in Cloudflare and verify AAAA publication. |
| A-06 | Low | Brand | Open | `arcsience.app` returned no DNS records. | Register the typo domain and close variants, then 301 to `https://arcscience.app`. |
| A-07 | Info | Safety | Verified | HSTS preload (2 years), TLS 1.3, `security.txt` with Contact and Expires, COOP `same-origin`, Permissions-Policy, `X-Frame-Options: DENY`, zero cookies, one `h1` per page, skip links, `aria-current`, no external anchor without `rel`. | Keep the baseline and add automated checks per deploy. |
| A-08 | Info | Consistency | Open | Sitemap `lastmod` is 2026-12-25 on all 11 URLs. | Emit `lastmod` per source file or front-matter date. |
| A-09 | Info | Privacy | Needs validation | Cloudflare Insights is the only third-party script; the privacy page may not name it. | Name the tool, data, purpose, processor, and retention. |
| A-10 | Medium | UX, access | Needs validation | Motion module plus six molecule modules suggests animated canvases; reduced-motion behavior and canvas text alternatives need a manual pass. | Respect `prefers-reduced-motion`, pause offscreen and hidden-tab loops, cap DPR at 2, add figure captions and a visible pause control. |

## Performance measurements

Single-sample timings from Moscow on 1.I.2027.

| Resource | Raw bytes | Compressed | Cache | Notes |
|---|---|---|---|---|
| cammut.cc HTML | 10,328 | 3,730 | `no-cache` | TTFB 0.88 s to one origin IPv4 |
| cammut.cc `style.css` | 14,886 | 4,142 | `public, max-age=3600` | ETag present |
| cammut.cc `app.js` | 3,175 | 1,134 | `public, max-age=3600` | |
| Console HTML shell | 546 | n/a | `no-cache` | TTFB 0.53 s |
| Console JS | 498,336 | 147,492 | `immutable` | 2.44 s transfer |
| Console CSS | 30,074 | 6,513 | `immutable` | |
| arcscience.app HTML | 22,551 | n/a | `max-age=300, stale-while-revalidate=3600` | TTFB 0.69 s |
| arcscience.app CSS | 48,026 | 14,506 | `max-age=31536000, immutable` | |
| arcscience.app `arcstyle.js` | 206,310 | 73,486 | `max-age=31536000, immutable` | |
| arcscience.app `mol-antibody.js` | 40,261 | 24,570 | `max-age=31536000, immutable` | |

## Load balance and availability

`arcscience.app` sits on Cloudflare anycast and has the strongest availability shape. `mcp.cammut.cc` also has a Cloudflare anycast front door, but the edge Worker forwards through a Tunnel to one origin. `cammut.cc` and `app.cammut.cc` have no CDN and no IPv6; both resolve to a single IPv4 host running Caddy. None of the three hosts publishes a second origin or a health-checked failover. For a single-operator deployment this is an accepted design fact; document the restore steps and put the static site behind the same Cloudflare zone for caching and IPv6.

## UI/UX from the user standpoint

`cammut.cc` before this change was a black-and-white brutalist monospace page: uppercase Arial Black headings, 3 px borders, 6 px offset shadows, an `INVERT` toggle, and five peer actions in the top bar (Docs, Setup guide, Download, Open Console, theme). The hero line did not say what Cammut is in one sentence, the runtime numbers carried no release label, and the page's voice did not match the cream C2 console.

The site in this branch uses the console tokens (cream paper `#faf9f6`, brown accent `#54453c`, Geist and Geist Mono), one primary button in the header (`Open Console`), a `Search` control with `Ctrl K`, a quick-connect block with four client tabs (Claude Code, Codex CLI, cURL, OpenAI SDK), evidence chips on the 0.1 baseline footprint numbers, a recent-milestones timeline with levels, a `security.txt`, and build gates for contrast and inline scripts. Docs pages get a console-style sidebar (`244 px`, sidebar cream), a `Ctrl K` palette over page titles, descriptions, and headings, a table-of-contents scroll spy, and a mobile drawer with `aria-expanded` and Escape close.

`arcscience.app` keeps a strong baseline (one `h1`, skip link, aria labels, zero images). Its user-visible gaps are the repeated copy typo in previews, heavy JS on text pages, large PDFs without HTML abstracts, and unverified motion and canvas behaviors.

## Legacy content and consistency

- The worktree site was 0.4.0-era while live cammut.cc served 1.0.0. This branch syncs the 1.0.0 site content and adds the console-aligned design.
- `web/src/components/Scene.tsx`, `pictures.tsx`, `park.js`, `palettes.ts`, `lookD.ts`, and `scenes.ts` are legacy from the earlier animated look. `Layout.tsx` comments that the earlier picture and palette are not shown. Delete them after confirming nothing imports them.
- `site/content/docs/security.md` had a stale severity note and no reporting section; both are updated.
- Site fonts were duplicated in `site/src/fonts`; the build now reads the single copy in `web/src/assets/fonts`.
- Release date mismatch C-09 and GitHub drift C-08 remain open.

## Muse Wonder Full review record

Three max-effort reviews ran on 1.I.2027: security and code review (confirmed C-01 to C-06, C-07 partial, flagged LLM body cap and setup.js for validation), site design review (critique, component map, 14 feature ideas, pitfalls, token block), and arcscience.app audit (performance, consistency, safety, availability, UX, content edits, 12 needs-validation rows).

False positives reconciled against source: LLM body cap already enforced with a 413 test; SQL concatenation hits are static column lists; `setup.js` escapes quotes in the 1.0.0 body and now also escapes apostrophes; cookie `Secure` follows the public-versus-private listener split by design.

## Verification record

| Command | Result |
|---|---|
| `go test ./internal/gateway ./internal/web ./cmd/cammut -count=1` | ok: gateway 52.0 s, web 5.1 s, cmd/cammut 14.0 s |
| `go test ./...` | 24 packages ok; 2 load flakes (admin Hindsight, gateway conformance), each passed alone and on rerun |
| `npm test` in `web/` | 20 files, 167 tests passed in 89.6 s |
| `node site/build.mjs && node site/check.mjs` | 26 files, 282.0 KiB, all checks passed; CSS 14,800 B, app.js 8,827 B, setup.js 9,578 B |
| `http_tls_audit` on four hosts | recorded; re-run after deploy to confirm new headers |
| `secret_scan` on worktree | 38 hits, all redacted fixtures; no live secret |
| `static_audit` on worktree | 27 hits; triaged as false positives except `verify=False` behind `ARC_TLS_RELAX` |

## Limits

- The fixes live in this branch. They are not deployed to cammut.cc, app.cammut.cc, or mcp.cammut.cc.
- No authenticated probing ran against production; live cookie flags and DPR paths are checked from source and listed in the needs-validation register.
- The arcscience.app source is not in this repository, so its audit rests on the live surface and the page list in the sitemap.
- Timings are one sample from Moscow and not a Lighthouse lab run.
