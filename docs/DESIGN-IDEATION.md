# Cammut site design ideation

Date: 1.I.2027. Source: Muse Wonder Full site review (effort max) plus the live measurements in [docs/AUDIT.md](AUDIT.md). Constraints stay fixed: zero cookies, zero external requests, zero inline scripts, CSS at or below 15,000 B, each script at or below 10,000 B, HTML at or below 60,000 B per page.

## Shipped in this branch

1. **Console token alignment.** The site now uses the console palette (cream paper `#faf9f6`, brown accent `#54453c`, Geist and Geist Mono), 1 px borders, 10 px radii, 38 px controls, light and dark themes. Evidence: measured from `web/src/kit.css`.
2. **Docs command palette (Ctrl K).** A native `<dialog>` searches page titles, descriptions, and on-page headings and navigates with Enter or arrows. Evidence: architecture.
3. **Quick-connect client tabs.** Claude Code, Codex CLI, cURL, and OpenAI SDK snippets with copy buttons and progressive enhancement (all panels visible without script). Evidence: architecture.
4. **Recent milestones timeline.** Home page and `/docs/achievements/` list the 19.XII.2026 to 1.I.2027 milestones with a level chip on each entry. Evidence: measured.
5. **Table-of-contents scroll spy.** The active section link gets `aria-current` through `IntersectionObserver`. Evidence: architecture.
6. **Mobile docs drawer.** `aria-expanded`, `aria-controls`, Escape close, and focus return. Evidence: architecture.
7. **Evidence chips on footprint numbers.** The 13 MB, 17 MB, and 32 ms figures now show `measured, 0.1`, and the SQLite tile shows `architecture`. Evidence: measured.
8. **security.txt and build gates.** `/.well-known/security.txt` ships in `dist`; `site/check.mjs` now fails on inline scripts or handlers, missing skip link or `h1`, missing `lang` or viewport, and WCAG contrast below 4.5 for ten token pairs in both themes. Evidence: measured by the build.

## Ranked next features

| Rank | Feature | Value | Effort | Evidence | Notes |
|---|---|---|---|---|---|
| 1 | Live status strip from same-origin `/readyz` | High | Medium | target | Needs `connect-src 'self'` on the site host, a 3 s abort timeout, and a text label beside the dot. Fails silent to an idle label. |
| 2 | Build-time docs search index (`/search-index.json`) | High | Medium | architecture | The current palette searches the sidebar and this page. A JSON index adds cross-page section hits and loads on first open. |
| 3 | Setup wizard persistence | Medium | Low | architecture | Save endpoint, client, auth, and scopes in `localStorage` under one versioned key with a Reset button. `setup.js` is at 9,578 B, so trim option tables first. |
| 4 | Token scope explorer page | Medium | Medium | architecture | Generate a static table from scope rules: scope chip, accepted tools, example client. Removes guesswork from setup. |
| 5 | Architecture map on the home page | Medium | Medium | architecture | Reuse the inline SVG map already embedded in docs overview. It ships same-origin markup with text labels. |
| 6 | Trust posture panel | Medium | Low | measured | State the measured controls: strict site CSP, zero cookies, zero external requests, one static binary, security.txt. Link the security and limits pages. |
| 7 | Release timeline with checksum copy | Low | Low | measured | Show version, Roman date, platform links, checksum with copy, and notes; collapse older releases in `<details>`. |
| 8 | Keyboard shortcuts | Low | Low | architecture | `g d` Docs, `g s` Setup, `g h` Home, listed in the palette footer. |
| 9 | Print stylesheet | Low | Low | architecture | Hide header actions, sidebar, palette, and copy buttons; print URLs after links. |
| 10 | Capability tabs on the home page | Low | Medium | architecture | Deeper facts per subsystem behind segmented tabs; wait until the palette and drawer ship. |
| 11 | Migration guides | Medium | High | target | Short docs pages for client moves with copy-ready configs. |
| 12 | Per-programme OG images for arcscience.app | Medium | Medium | measured | 1200 x 630 below 200,000 B, doubling as the molecule poster. |
| 13 | arcscience.app PDF diet | Medium | Medium | measured | Label size, pages, and date; add HTML abstracts; subset fonts and linearize; split the 9.3 MB supplement. |
| 14 | arcscience.app route-split JavaScript | Medium | Medium | measured | Load one molecule module per page behind `IntersectionObserver`; target 100,000 B gzip initial JS. |

## Design rules kept

- One primary action per section; `Open Console` is the single filled button in the header.
- No image or web font from another origin; fonts come from the single `web/src/assets/fonts` copy.
- Every metric shows its evidence level and release label.
- Status dots always carry text beside them; pale `idle` color never carries body text.
- Focus ring 2 px in the focus token; reduced motion disables transitions; skip link first in tab order.
- The 900, 860, 620, and 520 px breakpoints handle the header, docs drawer, grids, and palette.

## Pitfalls

- CSS budget is tight: new rules must delete old rules or the build fails.
- Inline theme code breaks the strict CSP; theme boot stays in same-origin `app.js`, loaded without `defer` in the head.
- Theme selection: `data-theme` is set before first paint from `localStorage`, else from `prefers-color-scheme`; without script the page renders the light theme.
- Do not copy metrics without their version and date.
