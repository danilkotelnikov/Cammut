// Static site generator for the Cammut site (console-aligned enterprise design).
// Markdown (content/docs) + pages (src/pages) + self-hosted fonts (shared with the console) -> dist/.
// Zero runtime framework, zero inline scripts, zero external CDN requests.
import { createHash } from "node:crypto"
import { readFileSync, writeFileSync, mkdirSync, rmSync, readdirSync, copyFileSync, existsSync } from "node:fs"
import { join, dirname } from "node:path"
import { fileURLToPath } from "node:url"
import { Marked } from "marked"

const root = dirname(fileURLToPath(import.meta.url))
const out = join(root, "dist")
const ORIGIN = process.env.SITE_ORIGIN || "https://cammut.cc"
const cfg = JSON.parse(readFileSync(join(root, "site.json"), "utf8"))
const versions = JSON.parse(readFileSync(join(root, "versions.json"), "utf8"))
const recent = existsSync(join(root, "recent.json")) ? JSON.parse(readFileSync(join(root, "recent.json"), "utf8")) : { window: "", items: [] }

const esc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;")
const slug = (s) => s.toLowerCase().replace(/<[^>]+>/g, "").replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "")

// Monochrome Arc Science cube emblem (currentColor on page, black/white in favicon).
const MARK_SVG = `<svg class="brand-mark" viewBox="0 0 256 256" width="22" height="22" fill="currentColor" role="img" aria-label="Cammut"><path d="M128.00 18.80L220.15 72.00L128.00 125.20L35.85 72.00Z"/><path d="M33.43 76.20L125.58 129.40L125.58 235.80L33.43 182.60ZM43.61 161.18L54.83 115.85L65.30 121.90L76.51 180.17L67.54 174.99L64.92 161.40L55.20 155.78L52.59 166.36ZM60.06 136.14L63.05 151.68L57.07 148.23ZM82.49 131.83L109.41 147.37L115.39 157.73L115.39 161.18L91.47 147.37L91.47 157.73L115.39 171.54L115.39 202.62L88.47 187.08L82.49 176.72L82.49 173.27L106.42 187.08L106.42 176.72L82.49 162.91Z" fill-rule="evenodd"/><path d="M130.42 129.40L222.57 76.20L222.57 182.60L130.42 235.80Z"/></svg>`
const MARK_FAVICON = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 256 256" width="256" height="256"><title>AS cube</title><style>path{fill:#000}@media (prefers-color-scheme:dark){path{fill:#fff}}</style><path d="M128.00 18.80L220.15 72.00L128.00 125.20L35.85 72.00Z"/><path d="M33.43 76.20L125.58 129.40L125.58 235.80L33.43 182.60ZM43.61 161.18L54.83 115.85L65.30 121.90L76.51 180.17L67.54 174.99L64.92 161.40L55.20 155.78L52.59 166.36ZM60.06 136.14L63.05 151.68L57.07 148.23ZM82.49 131.83L109.41 147.37L115.39 157.73L115.39 161.18L91.47 147.37L91.47 157.73L115.39 171.54L115.39 202.62L88.47 187.08L82.49 176.72L82.49 173.27L106.42 187.08L106.42 176.72L82.49 162.91Z" fill-rule="evenodd"/><path d="M130.42 129.40L222.57 76.20L222.57 182.60L130.42 235.80Z"/></svg>\n`

const SUN_SVG = `<svg class="ico ico-sun" viewBox="0 0 20 20" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="10" cy="10" r="3.5"/><path d="M10 2.5v1.8M10 15.7v1.8M2.5 10h1.8M15.7 10h1.8M4.7 4.7l1.3 1.3M14 14l1.3 1.3M15.3 4.7L14 6M6 14l-1.3 1.3"/></svg>`
const MOON_SVG = `<svg class="ico ico-moon" viewBox="0 0 20 20" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M16.5 12.2A6.8 6.8 0 0 1 7.8 3.5a6.8 6.8 0 1 0 8.7 8.7Z"/></svg>`
const SEARCH_SVG = `<svg class="ico" viewBox="0 0 20 20" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true"><circle cx="9" cy="9" r="5.5"/><path d="M13.2 13.2L17 17"/></svg>`

const PALETTE_HTML = `<dialog class="palette" id="palette" aria-label="Search documentation">
<div class="palette-bar">${SEARCH_SVG}<input type="search" id="palette-input" placeholder="Search docs and this page" autocomplete="off" spellcheck="false" aria-label="Search docs and this page" aria-controls="palette-list"><kbd class="kbd">Esc</kbd></div>
<ul class="palette-list" id="palette-list" role="listbox" aria-label="Results"></ul>
<p class="palette-foot">Enter opens, arrows move, Ctrl K toggles</p>
</dialog>`

function frontMatter(src) {
  const m = src.replace(/\r\n/g, "\n").match(/^---\n([\s\S]*?)\n---\n?/)
  if (!m) return [{}, src.replace(/\r\n/g, "\n")]
  const meta = {}
  for (const line of m[1].split("\n")) {
    const i = line.indexOf(":")
    if (i > 0) meta[line.slice(0, i).trim()] = line.slice(i + 1).trim()
  }
  return [meta, src.replace(/\r\n/g, "\n").slice(m[0].length)]
}

// ---- markdown -> html -------------------------------------------------------------------------------------------
const marked = new Marked({
  renderer: {
    heading({ tokens, depth }) {
      const text = this.parser.parseInline(tokens)
      const id = slug(text)
      return `<h${depth} id="${id}">${text}${depth > 1 ? ` <a class="anchor" href="#${id}" aria-label="Link to this section">#</a>` : ""}</h${depth}>\n`
    },
    code({ text, lang }) {
      const label = esc(lang || "text")
      return `<figure class="code"><figcaption><span>${label}</span><button type="button" class="copy" data-copy>Copy</button></figcaption><pre><code>${esc(text)}</code></pre></figure>\n`
    },
    table(token) {
      const head = token.header.map((c) => `<th>${this.parser.parseInline(c.tokens)}</th>`).join("")
      const rows = token.rows.map((r) => `<tr>${r.map((c) => `<td>${this.parser.parseInline(c.tokens)}</td>`).join("")}</tr>`).join("")
      return `<div class="tbl"><table><thead><tr>${head}</tr></thead><tbody>${rows}</tbody></table></div>\n`
    },
    link({ href, title, tokens }) {
      const text = this.parser.parseInline(tokens)
      const ext = /^https?:\/\//.test(href) && !href.startsWith(ORIGIN)
      return `<a href="${esc(href)}"${title ? ` title="${esc(title)}"` : ""}${ext ? ' rel="noopener noreferrer"' : ""}>${text}</a>`
    },
  },
})

// ---- page shell -------------------------------------------------------------------------------------------------
const NAV = [
  ["/docs/", "Docs"],
  ["/setup/", "Setup"],
  ["/download/", "Download"],
]

const assetHash = (name) => createHash("sha256").update(readFileSync(join(root, "src", name))).digest("hex").slice(0, 8)
const ASSET_VER = {
  "style.css": assetHash("style.css"),
  "app.js": assetHash("app.js"),
  "setup.js": assetHash("setup.js"),
}
const assetURL = (name) => `/assets/${name}?v=${ASSET_VER[name] || "1"}`

function shell({ title, desc, path, body, scripts = [], active = "" }) {
  const full = path === "/" ? "Cammut: one MCP endpoint for every agent" : `${title} | Cammut`
  const nav = NAV.map(([href, label]) => `<a href="${href}"${active === href ? ' aria-current="page"' : ""}>${label}</a>`).join("")
  const js = scripts.map((s) => `<script src="${s}" defer></script>`).join("")
  const consoleUrl = esc(cfg.console_url || "https://app.cammut.cc/console/")
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>${esc(full)}</title>
<meta name="description" content="${esc(desc)}">
<link rel="canonical" href="${ORIGIN}${path}">
<meta property="og:title" content="${esc(full)}">
<meta property="og:description" content="${esc(desc)}">
<meta property="og:type" content="website">
<meta property="og:url" content="${ORIGIN}${path}">
<meta name="color-scheme" content="light dark">
<meta name="theme-color" content="#faf9f6" media="(prefers-color-scheme: light)">
<meta name="theme-color" content="#171614" media="(prefers-color-scheme: dark)">
<link rel="icon" type="image/svg+xml" href="/favicon.svg">
<link rel="stylesheet" href="${assetURL("style.css")}">
<script src="${assetURL("app.js")}"></script>
</head>
<body>
<a class="skip" href="#main">Skip to content</a>
<header class="top"><div class="wrap bar">
<a class="brand" href="/">${MARK_SVG}<span class="brand-text">Cammut</span><span class="brand-ver">v${esc(versions.latest)}</span></a>
<nav class="nav" aria-label="Main">
${nav}
<button type="button" class="navbtn nav-search" data-palette-open aria-label="Search documentation">${SEARCH_SVG}<span>Search</span><kbd class="kbd">Ctrl K</kbd></button>
<a class="nav-console" href="${consoleUrl}" rel="noopener noreferrer">Open Console</a>
<button type="button" id="theme" class="navbtn" aria-label="Toggle color theme" aria-pressed="false" title="Toggle light or dark theme">${SUN_SVG}${MOON_SVG}<span id="theme-label">Theme</span></button>
</nav>
</div></header>
<main id="main">
${body}
</main>
<footer class="foot"><div class="wrap foot-inner">
<div class="foot-brand">${MARK_SVG}<div><strong>Cammut ${esc(versions.latest)}</strong><p>Self-hosted MCP gateway, OAuth 2.1 server, LLM router, and shared agent memory.</p></div></div>
<nav class="foot-links" aria-label="Footer">
<a href="/docs/">Docs</a>
<a href="/setup/">Setup</a>
<a href="/download/">Download</a>
<a href="/docs/achievements/">Achievements</a>
<a href="/docs/security/">Security</a>
<a href="/docs/limits/">Limits</a>
<a href="${consoleUrl}" rel="noopener noreferrer">Open Console</a>
</nav>
<p class="foot-note">Static HTML, self-hosted Geist fonts, zero cookies, zero trackers, zero external requests.</p>
</div></footer>
${PALETTE_HTML}
${js}
</body>
</html>
`
}

function write(path, html) {
  const dir = join(out, path)
  mkdirSync(dir, { recursive: true })
  writeFileSync(join(dir, "index.html"), html)
}

// ---- build ------------------------------------------------------------------------------------------------------
rmSync(out, { recursive: true, force: true })
mkdirSync(join(out, "assets"), { recursive: true })
mkdirSync(join(out, "fonts"), { recursive: true })

for (const f of readdirSync(join(root, "src"))) {
  if (/\.(css|js)$/.test(f)) copyFileSync(join(root, "src", f), join(out, "assets", f))
}
// One copy of the fonts lives with the console assets; the site build reuses it instead of duplicating binaries.
const fontsSrc = join(root, "..", "web", "src", "assets", "fonts")
if (!existsSync(fontsSrc)) throw new Error(`font source missing: ${fontsSrc}`)
for (const f of readdirSync(fontsSrc)) {
  if (/\.woff2?$/.test(f)) copyFileSync(join(fontsSrc, f), join(out, "fonts", f))
}
writeFileSync(join(out, "favicon.svg"), MARK_FAVICON)

// docs
const docsDir = join(root, "content", "docs")
const docs = readdirSync(docsDir)
  .filter((f) => f.endsWith(".md"))
  .map((f) => {
    const [meta, md] = frontMatter(readFileSync(join(docsDir, f), "utf8"))
    const name = f.replace(/\.md$/, "")
    return { name, meta, md, path: name === "index" ? "/docs/" : `/docs/${name}/` }
  })
  .sort((a, b) => Number(a.meta.order ?? 99) - Number(b.meta.order ?? 99))

const sidebar = (cur) =>
  `<aside class="side" aria-label="Documentation navigation"><button type="button" class="side-search" data-palette-open aria-label="Search documentation">${SEARCH_SVG}<span>Search docs</span><kbd class="kbd">Ctrl K</kbd></button><button type="button" class="side-toggle" id="side-toggle" aria-expanded="true" aria-controls="docs-nav"><span>Documentation</span><svg class="chev" viewBox="0 0 20 20" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 8l5 5 5-5"/></svg></button><nav id="docs-nav" class="side-nav"><ol>${docs
    .map((d) => `<li><a href="${d.path}"${d.path === cur ? ' aria-current="page"' : ""} data-d="${esc(d.meta.description || d.meta.title || "")}">${esc(d.meta.title || d.name)}</a></li>`)
    .join("")}</ol></nav></aside>`

docs.forEach((d, i) => {
  const html = marked.parse(d.md)
  const heads = [...html.matchAll(/<h2 id="([^"]+)">(.*?) <a class="anchor"/g)]
  const toc = heads.length > 2 ? `<nav class="toc" aria-label="On this page"><div class="toc-title">On this page</div><ul>${heads.map((h) => `<li><a href="#${h[1]}">${h[2]}</a></li>`).join("")}</ul></nav>` : ""
  const prev = docs[i - 1], next = docs[i + 1]
  const pager = `<div class="pager">${prev ? `<a class="pager-prev" href="${prev.path}"><span class="pager-dir">Previous</span><span>${esc(prev.meta.title)}</span></a>` : "<span></span>"}${next ? `<a class="pager-next" href="${next.path}"><span class="pager-dir">Next</span><span>${esc(next.meta.title)}</span></a>` : ""}</div>`
  const body = `<div class="wrap docs">${sidebar(d.path)}<article class="doc-article">${toc}${html}${pager}</article></div>`
  write(d.path, shell({ title: d.meta.title || d.name, desc: d.meta.description || cfg.description, path: d.path, body, active: "/docs/" }))
})

// hand-written pages: src/pages/<name>.html with {{placeholder}} tokens
const fill = (s) =>
  s
    .replaceAll("{{latest}}", esc(versions.latest))
    .replaceAll("{{latest_date}}", esc(versions.versions[0]?.date || ""))
    .replaceAll("{{endpoint_placeholder}}", esc(cfg.endpoint_placeholder))
    .replaceAll("{{console_url}}", esc(cfg.console_url || "https://app.cammut.cc/console/"))
    .replaceAll("{{measured}}", esc(cfg.measured))
    .replaceAll("{{recent_window}}", esc(recent.window || ""))
    .replaceAll("{{recent}}", recentHtml())
    .replaceAll("{{changelog}}", changelogHtml())
    .replaceAll("{{downloads}}", downloadsHtml())

function recentHtml() {
  if (!recent.items || !recent.items.length) return ""
  return `<ol class="milestones">${recent.items.map((m) => `<li class="ms"><time class="ms-date tabular">${esc(m.date)}</time><div><h3>${esc(m.title)}</h3><p>${esc(m.text)}</p><span class="chip">${esc(m.level || "measured")}</span></div></li>`).join("")}</ol>`
}

function changelogHtml() {
  return versions.versions
    .map((v) => `<article class="rel"><div class="rel-head"><h3>${esc(v.version)}</h3><span class="rel-date">${esc(v.date)}</span></div><ul>${v.notes.map((n) => `<li>${esc(n)}</li>`).join("")}</ul></article>`)
    .join("")
}

function downloadsHtml() {
  const files = (versions.downloads || []).filter((d) => existsSync(join(root, "public", d.file)))
  if (!files.length) {
    return `<div class="callout"><h3>Release packages and self-hosting</h3><p>Cammut ${esc(versions.latest)} builds cleanly from source and runs via Docker Compose, Linux packages (<code>amd64</code>, <code>arm64</code>, <code>ppc64le</code>), or the Windows installer. Attached binary archives and SHA-256 digests are listed here when published to this host. For the live deployment, open the <a href="${esc(cfg.console_url || "https://app.cammut.cc/console/")}" rel="noopener noreferrer">Cammut Console</a> or follow the <a href="/docs/quickstart/">quickstart</a>.</p></div>`
  }
  return `<div class="tbl"><table><thead><tr><th>File</th><th>Version</th><th>Size</th><th>SHA-256</th></tr></thead><tbody>${files
    .map((d) => `<tr><td><a href="/${esc(d.file)}">${esc(d.file.split("/").pop())}</a></td><td class="num-cell">${esc(d.version)}</td><td class="num-cell">${esc(d.size)}</td><td><code>${esc(d.sha256)}</code></td></tr>`)
    .join("")}</tbody></table></div>`
}

const pages = [
  { src: "home.html", path: "/", title: "Cammut", desc: cfg.description, scripts: [], active: "" },
  { src: "setup.html", path: "/setup/", title: "Setup", desc: "Interactive setup generator for Claude Code, Claude OAuth, Codex CLI, ChatGPT, Gemini, Antigravity, Cursor, Windsurf, Muse Code, OpenAI SDK, Anthropic SDK, and cURL.", scripts: [assetURL("setup.js")], active: "/setup/" },
  { src: "download.html", path: "/download/", title: "Download", desc: "Cammut 1.0.0 release notes, self-hosting options, Docker Compose instructions, and checksum verification.", scripts: [], active: "/download/" },
]
for (const p of pages) {
  write(p.path, shell({ title: p.title, desc: p.desc, path: p.path, body: fill(readFileSync(join(root, "src", "pages", p.src), "utf8")), scripts: p.scripts, active: p.active }))
}

// 404, robots, sitemap, versions.json
writeFileSync(join(out, "404.html"), shell({ title: "Not found", desc: "Page not found.", path: "/404.html", body: `<div class="wrap prose"><h1>404</h1><p>This page does not exist. Go back to <a href="/">Home</a> or browse the <a href="/docs/">Documentation</a>.</p></div>` }))
const urls = ["/", "/setup/", "/download/", ...docs.map((d) => d.path)]
writeFileSync(join(out, "sitemap.xml"), `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${urls.map((u) => `<url><loc>${ORIGIN}${u}</loc></url>`).join("\n")}\n</urlset>\n`)
writeFileSync(join(out, "robots.txt"), `User-agent: *\nAllow: /\nSitemap: ${ORIGIN}/sitemap.xml\n`)
writeFileSync(join(out, "versions.json"), JSON.stringify({ latest: versions.latest, versions: versions.versions.map(({ version, date }) => ({ version, date })) }, null, 2) + "\n")
if (existsSync(join(root, "public"))) {
  const walk = (dir, rel = "") => {
    for (const e of readdirSync(join(dir, rel), { withFileTypes: true })) {
      const r = rel ? `${rel}/${e.name}` : e.name
      if (e.isDirectory()) walk(dir, r)
      else {
        mkdirSync(dirname(join(out, r)), { recursive: true })
        copyFileSync(join(dir, r), join(out, r))
      }
    }
  }
  walk(join(root, "public"))
}
console.log(`built ${docs.length} doc pages + ${pages.length} pages + 404 + fonts into dist/`)
