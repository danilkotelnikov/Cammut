// Post-build checks: links, anchors, zero external requests, zero inline scripts or handlers, semantic gates,
// WCAG contrast pairs from the design tokens, design floor, and size budgets.
import { readdirSync, readFileSync, existsSync, statSync } from "node:fs"
import { join } from "node:path"
import { fileURLToPath } from "node:url"

const root = fileURLToPath(new URL(".", import.meta.url))
const dist = join(root, "dist")
const BUDGET = { html: 60_000, css: 15_000, js: 10_000 }
const walk = (d) => readdirSync(d, { withFileTypes: true }).flatMap((e) => (e.isDirectory() ? walk(join(d, e.name)) : [join(d, e.name)]))
const files = walk(dist)
const rel = (f) => f.slice(dist.length).replace(/\\/g, "/")
const pageOf = (url) => {
  const p = url.split("#")[0].split("?")[0]
  const f = join(dist, p)
  if (existsSync(f) && statSync(f).isFile()) return f
  const idx = join(dist, p, "index.html")
  return existsSync(idx) ? idx : null
}
let bad = 0
const fail = (m) => { console.log("FAIL", m); bad++ }

for (const font of ["Geist.woff2", "GeistMono.woff2"]) {
  if (!existsSync(join(dist, "fonts", font))) fail(`missing self-hosted font /fonts/${font}`)
}
if (!existsSync(join(dist, ".well-known", "security.txt"))) fail("missing /.well-known/security.txt")
for (const p of ["/", "/setup/", "/download/", "/docs/", "/docs/achievements/", "/docs/security/", "/docs/limits/"]) {
  if (!pageOf(p)) fail(`missing page ${p}`)
}

// ---- contrast gate: parse the light and dark token blocks from the stylesheet ----
const css = readFileSync(join(dist, "assets", "style.css"), "utf8")
const tokenBlock = (re) => {
  const m = css.match(re)
  const out = {}
  if (!m) return out
  for (const v of m[1].matchAll(/--([a-z0-9-]+)\s*:\s*(#[0-9a-fA-F]{3,8})/g)) out[v[1]] = v[2]
  return out
}
const light = tokenBlock(/:root\{([^}]+)\}/)
const dark = tokenBlock(/:root\[data-theme="dark"\]\{([^}]+)\}/)
const rgb = (s) => {
  s = s.replace("#", "")
  if (s.length === 3) s = [...s].map((c) => c + c).join("")
  return [0, 2, 4].map((i) => parseInt(s.slice(i, i + 2), 16) / 255)
}
const lum = (c) => {
  const a = c.map((v) => (v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4)))
  return 0.2126 * a[0] + 0.7152 * a[1] + 0.0722 * a[2]
}
const ratio = (a, b) => {
  const la = lum(rgb(a)), lb = lum(rgb(b))
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05)
}
const PAIRS = [["ink", "bg"], ["ink", "panel"], ["i2", "bg"], ["muted", "bg"], ["muted", "panel"], ["muted", "surface"], ["ai", "accent"], ["wi", "ws"], ["ei", "es"], ["ink", "cb"]]
for (const [scheme, t] of [["light", light], ["dark", dark]]) {
  for (const [fg, bg] of PAIRS) {
    if (!t[fg] || !t[bg]) { fail(`${scheme}: missing token pair --${fg}/--${bg}`); continue }
    const r = ratio(t[fg], t[bg])
    if (r < 4.5) fail(`${scheme}: --${fg} on --${bg} contrast ${r.toFixed(2)} below 4.5`)
  }
}

const ids = new Map()
for (const f of files.filter((x) => x.endsWith(".html"))) ids.set(f, new Set([...readFileSync(f, "utf8").matchAll(/\sid="([^"]+)"/g)].map((m) => m[1])))

for (const f of files) {
  const ext = f.split(".").pop()
  const size = statSync(f).size
  if (BUDGET[ext] && size > BUDGET[ext]) fail(`${rel(f)} is ${size} bytes, budget ${BUDGET[ext]}`)
  if (ext === "css") {
    const text = readFileSync(f, "utf8")
    if (/100vw/.test(text)) fail(`${rel(f)} contains 100vw`)
    if (/transition\s*:\s*all\b/.test(text)) fail(`${rel(f)} contains transition: all`)
  }
  if (ext !== "html") continue
  const html = readFileSync(f, "utf8")
  for (const m of html.matchAll(/<script\b([^>]*)>/gi)) {
    if (!/\bsrc=/.test(m[1])) fail(`${rel(f)} has inline <script> tag`)
  }
  if (/<[a-z][^>]*\son[a-z]+\s*=/i.test(html)) fail(`${rel(f)} has an inline event handler`)
  if (!/<html[^>]*\blang="en"/.test(html)) fail(`${rel(f)} has no lang="en"`)
  if (!/name="viewport"/.test(html)) fail(`${rel(f)} has no viewport meta`)
  if (!/name="description"/.test(html)) fail(`${rel(f)} has no description meta`)
  if (!/id="main"/.test(html) || !/class="skip"/.test(html)) fail(`${rel(f)} lacks skip link or main landmark`)
  if (([...html.matchAll(/<h1\b/g)]).length !== 1) fail(`${rel(f)} must contain exactly one h1`)
  if (/class="[^"]*\bkicker\b/.test(html)) fail(`${rel(f)} contains deprecated kicker class`)
  if (/\u00b7/.test(html)) fail(`${rel(f)} contains middle-dot U+00B7`)
  if (/\u2014/.test(html)) fail(`${rel(f)} contains prose em-dash U+2014`)
  for (const m of html.matchAll(/<(?:link|script|img|source)\b[^>]*?\s(?:src|href)="(https?:)?\/\/[^"]+"/g)) {
    if (!/rel="canonical"/.test(m[0])) fail(`${rel(f)} requests an external resource: ${m[0].slice(0, 90)}`)
  }
  for (const m of html.matchAll(/\s(?:href|src)="([^"]+)"/g)) {
    const u = m[1]
    if (/^(https?:|mailto:|data:|javascript:)/.test(u)) continue
    const target = u.startsWith("#") ? f : pageOf(u.startsWith("/") ? u : "/" + u)
    if (!target) { fail(`${rel(f)} links to missing ${u}`); continue }
    const hash = u.includes("#") ? u.split("#")[1] : ""
    if (hash && target.endsWith(".html") && !ids.get(target)?.has(hash)) fail(`${rel(f)} links to missing anchor ${u}`)
  }
}
const total = files.reduce((n, f) => n + statSync(f).size, 0)
console.log(`${files.length} files, ${(total / 1024).toFixed(1)} KiB total, ${bad ? bad + " problems" : "all checks passed"}`)
process.exit(bad ? 1 : 0)
