// Cammut site script: theme boot before first paint (no inline scripts), theme toggle, docs drawer,
// quick-connect tabs, table-of-contents spy, docs command palette (Ctrl K), and copy buttons.
(function () {
  "use strict"
  var root = document.documentElement
  var $ = function (s, c) { return (c || document).querySelector(s) }
  var $$ = function (s, c) { return [].slice.call((c || document).querySelectorAll(s)) }
  var stored = null
  try { stored = localStorage.getItem("theme") } catch (e) {}
  if (stored === "light" || stored === "dark") root.dataset.theme = stored
  else root.dataset.theme = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light"

  function isDark() {
    if (root.dataset.theme === "dark") return true
    if (root.dataset.theme === "light") return false
    return !!(window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches)
  }
  function paintTheme() {
    var lbl = $("#theme-label"), btn = $("#theme"), d = isDark()
    if (lbl) lbl.textContent = d ? "Light" : "Dark"
    if (btn) btn.setAttribute("aria-pressed", d ? "true" : "false")
  }
  function initTheme() {
    paintTheme()
    var btn = $("#theme")
    if (btn) btn.addEventListener("click", function () {
      var next = isDark() ? "light" : "dark"
      root.dataset.theme = next
      try { localStorage.setItem("theme", next) } catch (e) {}
      paintTheme()
    })
    if (window.matchMedia) {
      var mq = window.matchMedia("(prefers-color-scheme: dark)")
      var on = function () {
        var chosen = null
        try { chosen = localStorage.getItem("theme") } catch (e) {}
        if (!chosen) { root.dataset.theme = mq.matches ? "dark" : "light"; paintTheme() }
      }
      if (mq.addEventListener) mq.addEventListener("change", on)
      else if (mq.addListener) mq.addListener(on)
    }
  }

  function initSide() {
    var toggle = $("#side-toggle"), nav = $("#docs-nav")
    if (!toggle || !nav) return
    var mq = window.matchMedia ? window.matchMedia("(max-width: 860px)") : null
    function sync(open) { toggle.setAttribute("aria-expanded", open ? "true" : "false"); nav.hidden = !open }
    sync(!(mq && mq.matches))
    toggle.addEventListener("click", function () { sync(toggle.getAttribute("aria-expanded") !== "true") })
    if (mq) {
      var on = function (e) { sync(!e.matches) }
      if (mq.addEventListener) mq.addEventListener("change", on)
      else if (mq.addListener) mq.addListener(on)
    }
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && mq && mq.matches && toggle.getAttribute("aria-expanded") === "true") { sync(false); toggle.focus() }
    })
  }

  function initTabs() {
    $$("[data-tabs]").forEach(function (box) {
      var btns = $$("[data-tab]", box), panels = $$("[data-panel]", box)
      if (!btns.length) return
      function pick(i, move) {
        btns.forEach(function (b, k) {
          var on = k === i
          b.setAttribute("aria-selected", on ? "true" : "false")
          b.tabIndex = on ? 0 : -1
        })
        panels.forEach(function (p) { p.hidden = p.getAttribute("data-panel") !== btns[i].getAttribute("data-tab") })
        if (move) btns[i].focus()
      }
      btns.forEach(function (b, i) {
        b.addEventListener("click", function () { pick(i) })
        b.addEventListener("keydown", function (e) {
          var n = e.key === "ArrowRight" ? i + 1 : e.key === "ArrowLeft" ? i - 1 : e.key === "Home" ? 0 : e.key === "End" ? btns.length - 1 : -1
          if (n >= 0) { e.preventDefault(); pick((n + btns.length) % btns.length, true) }
        })
      })
      pick(0)
    })
  }

  function initSpy() {
    var links = $$(".toc a[href^='#']")
    if (!links.length || !window.IntersectionObserver) return
    var byId = {}
    links.forEach(function (a) { byId[a.getAttribute("href").slice(1)] = a })
    var obs = new IntersectionObserver(function (entries) {
      entries.forEach(function (en) {
        if (!en.isIntersecting) return
        links.forEach(function (a) { a.removeAttribute("aria-current") })
        if (byId[en.target.id]) byId[en.target.id].setAttribute("aria-current", "true")
      })
    }, { rootMargin: "-20% 0px -70% 0px" })
    Object.keys(byId).forEach(function (id) { var h = document.getElementById(id); if (h) obs.observe(h) })
  }

  function initPalette() {
    var dlg = $("#palette"), inp = $("#palette-input"), list = $("#palette-list")
    if (!dlg || !inp || !list) return
    var items = [], active = 0, hits = []
    function collect() {
      var seen = {}
      items = []
      function add(title, href, meta) {
        if (!title || !href || seen[href]) return
        seen[href] = 1
        items.push({ title: title, href: href, meta: meta || "" })
      }
      $$("nav.side a").forEach(function (a) { add(a.textContent.trim(), a.getAttribute("href"), a.getAttribute("data-d") || "Docs") })
      $$(".toc a").forEach(function (a) { add(a.textContent.trim(), location.pathname + a.getAttribute("href"), "On this page") })
      $$("article h2[id], article h3[id]").forEach(function (h) { add(h.textContent.replace(/#$/, "").trim(), location.pathname + "#" + h.id, "Heading") })
      $$("header .nav a").forEach(function (a) { add(a.textContent.trim(), a.getAttribute("href"), "Page") })
      add("Setup", "/setup/", "Page")
      add("Download", "/download/", "Page")
    }
    function render(q) {
      var s = q.trim().toLowerCase()
      hits = items.filter(function (it) { return !s || (it.title + " " + it.meta).toLowerCase().indexOf(s) >= 0 })
      if (active >= hits.length) active = Math.max(0, hits.length - 1)
      list.textContent = ""
      if (!hits.length) {
        var empty = document.createElement("li")
        empty.className = "palette-empty"
        empty.textContent = "No matches"
        list.appendChild(empty)
        return
      }
      hits.forEach(function (it, i) {
        var li = document.createElement("li")
        var b = document.createElement("button")
        b.type = "button"
        b.className = "palette-opt"
        b.setAttribute("role", "option")
        b.setAttribute("aria-selected", i === active ? "true" : "false")
        var t = document.createElement("span"); t.textContent = it.title
        var m = document.createElement("span"); m.className = "palette-meta"; m.textContent = it.meta
        b.appendChild(t); b.appendChild(m)
        b.addEventListener("click", function () { go(it.href) })
        li.appendChild(b); list.appendChild(li)
      })
    }
    function go(href) {
      if (dlg.close) dlg.close(); else dlg.removeAttribute("open")
      location.href = href
    }
    function open() {
      collect(); active = 0; inp.value = ""; render("")
      if (dlg.showModal) { if (!dlg.open) dlg.showModal() } else dlg.setAttribute("open", "")
      inp.focus(); inp.select()
    }
    $$("[data-palette-open]").forEach(function (b) { b.addEventListener("click", open) })
    document.addEventListener("keydown", function (e) {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault()
        if (dlg.open) dlg.close(); else open()
      }
    })
    inp.addEventListener("input", function () { active = 0; render(inp.value) })
    inp.addEventListener("keydown", function (e) {
      if (e.key === "ArrowDown") { e.preventDefault(); active = Math.min(active + 1, hits.length - 1); render(inp.value) }
      else if (e.key === "ArrowUp") { e.preventDefault(); active = Math.max(active - 1, 0); render(inp.value) }
      else if (e.key === "Enter" && hits[active]) { e.preventDefault(); go(hits[active].href) }
    })
    dlg.addEventListener("click", function (e) { if (e.target === dlg && dlg.close) dlg.close() })
  }

  function initCopy() {
    document.addEventListener("click", function (e) {
      var t = e.target && e.target.closest ? e.target.closest("[data-copy]") : null
      if (!t) return
      var fig = t.closest("figure"), pre = fig ? fig.querySelector("code") : null
      var text = pre ? pre.textContent : ""
      var done = function () { var o = t.textContent; t.textContent = "Copied"; setTimeout(function () { t.textContent = o }, 1200) }
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(done, function () {})
      } else {
        var ta = document.createElement("textarea")
        ta.value = text; document.body.appendChild(ta); ta.select()
        try { document.execCommand("copy"); done() } catch (x) {}
        document.body.removeChild(ta)
      }
    })
  }

  function init() { initTheme(); initSide(); initTabs(); initSpy(); initPalette(); initCopy() }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", init)
  else init()
})()
