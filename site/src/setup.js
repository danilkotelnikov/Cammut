// Interactive Cammut 1.0.0 setup generator. Runs purely in the browser; zero network requests.
(function () {
  "use strict"
  var $ = function (id) { return document.getElementById(id) }
  var PH = ($("endpoint").getAttribute("placeholder") || "https://app.cammut.cc/mcp").trim()
  var NAME = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/
  var CL = {
    "claude-code": ["claude-code", "CAMMUT_TOKEN_CLAUDE", "bearer", "CLI agent with .mcp.json and memory hooks."],
    "claude-oauth": ["claude-web", "CAMMUT_TOKEN_MCP", "oauth", "Claude Web, iOS, and Android via OAuth 2.1 DCR."],
    "codex": ["codex", "CAMMUT_TOKEN_CODEX", "bearer", "Codex CLI using ~/.codex/config.toml."],
    "chatgpt": ["chatgpt", "CAMMUT_TOKEN_MCP", "oauth", "ChatGPT connector using OAuth 2.1 DCR."],
    "gemini": ["gemini", "CAMMUT_TOKEN_MCP", "oauth", "Gemini CLI or App via OAuth 2.1 PKCE or bearer."],
    "antigravity": ["antigravity", "CAMMUT_TOKEN_AGY", "bearer", "Antigravity IDE/CLI MCP config."],
    "cursor": ["cursor", "CAMMUT_TOKEN_CURSOR", "bearer", "Cursor config (~/.cursor/mcp.json)."],
    "windsurf": ["windsurf", "CAMMUT_TOKEN_WINDSURF", "bearer", "Windsurf config (~/.codeium/windsurf/mcp_config.json)."],
    "muse": ["muse-code", "CAMMUT_TOKEN_MUSE", "bearer", "Muse Code MCP endpoint config."],
    "openai-sdk": ["openai-sdk", "CAMMUT_LLM_TOKEN", "bearer", "OpenAI SDK pointed at /v1/llm/v1."],
    "anthropic-sdk": ["anthropic-sdk", "CAMMUT_LLM_TOKEN", "bearer", "Anthropic SDK pointed at /v1/llm."],
    "curl": ["curl-client", "CAMMUT_TOKEN_MCP", "bearer", "Direct HTTP checks against /mcp and /readyz."]
  }
  var esc = function (s) { return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;") }
  var radio = function (n) { var e = document.querySelector('input[name="' + n + '"]:checked'); return e ? e.value : "" }
  var setRadio = function (n, v) { var e = document.querySelector('input[name="' + n + '"][value="' + v + '"]'); if (e) e.checked = true }
  var block = function (l, c) { return '<figure class="code"><figcaption><span>' + esc(l) + '</span><button type="button" class="copy" data-copy>Copy</button></figcaption><pre><code>' + esc(c) + "</code></pre></figure>" }
  var step = function (n, t, b) { return '<section class="step-block"><div class="step"><span class="idx">' + String(n).padStart(2, "0") + "</span><h3>" + esc(t) + "</h3></div>" + b + "</section>" }

  function readEp() {
    var raw = $("endpoint").value.trim()
    if (!raw) return { url: PH, origin: PH.replace(/\/mcp$/, "") }
    var u
    try { u = new URL(raw) } catch (e) { return { err: "Enter a valid URL such as " + PH } }
    if (u.username || u.password) return { err: "Do not include credentials in the URL." }
    if (u.search || u.hash) return { err: "Query parameters and fragments are not allowed." }
    var loop = ["localhost", "127.0.0.1", "[::1]"].indexOf(u.hostname) >= 0
    if (u.protocol !== "https:" && !(u.protocol === "http:" && loop)) return { err: "Use HTTPS (HTTP allowed only on loopback)." }
    if (u.pathname !== "/mcp") return { err: "Endpoint must end in /mcp." }
    return { url: u.href, origin: u.origin }
  }

  function readScopes() {
    var list = [].slice.call(document.querySelectorAll("#srv-grid input[data-srv]:checked")).map(function (el) { return el.getAttribute("data-srv") })
    var extra = $("extra").value.split(",").map(function (s) { return s.trim() }).filter(Boolean)
    for (var i = 0; i < extra.length; i++) if (!NAME.test(extra[i])) return { err: "Invalid upstream name: " + extra[i] }
    var all = list.concat(extra).filter(function (v, k, a) { return a.indexOf(v) === k })
    var sc = all.map(function (n) { return n + "/*" })
    if ($("mem-rest").checked && all.indexOf("memory") < 0) sc.push("memory/brief", "memory/recall", "memory/remember")
    if ($("llm-role").checked) sc.push("llm/role/*")
    return { scopes: sc }
  }

  function envCmd(sh, vars) {
    if (sh === "ps") {
      return '$t = [Net.NetworkCredential]::new("", (Read-Host "Cammut token" -AsSecureString)).Password\n' +
        vars.map(function (v) { return '[Environment]::SetEnvironmentVariable("' + v + '", $t, "User")' }).join("\n") + "\nRemove-Variable t"
    }
    return 'read -rsp "Cammut token: " T; echo\n' + vars.map(function (v) { return "printf 'export " + v + "=%q\\n' \"$T\" >> ~/.profile" }).join("\n") + "\nunset T"
  }

  function snippet(id, ep, origin, env, auth) {
    var hdr = auth === "oauth" ? null : { Authorization: "Bearer ${" + env + "}" }
    if (id === "claude-code") {
      var s = { type: "http", url: ep }; if (hdr) s.headers = hdr
      return ["json", "Add to <code>.mcp.json</code>:", JSON.stringify({ mcpServers: { cammut: s } }, null, 2)]
    }
    if (id === "claude-oauth") return ["text", "Claude Web/iOS/Android Settings, Connectors, Add custom connector:", "Name:           Cammut\nRemote MCP URL: " + ep + "\nAuth:           OAuth 2.1 (auto-discovered)"]
    if (id === "chatgpt") return ["text", "ChatGPT Settings, Connectors (Developer mode):", "Name:           Cammut\nMCP Server URL: " + ep + "\nAuth:           OAuth 2.1 (RFC 7591 DCR)"]
    if (id === "gemini") return ["json", "Add to <code>~/.gemini/settings.json</code>:", JSON.stringify({ mcpServers: { cammut: auth === "oauth" ? { httpUrl: ep } : { httpUrl: ep, headers: hdr } } }, null, 2)]
    if (id === "codex") return ["toml", "Append to <code>~/.codex/config.toml</code>:", "[mcp_servers.cammut]\nurl = " + JSON.stringify(ep) + "\n" + (auth === "bearer" ? "bearer_token_env_var = " + JSON.stringify(env) + "\n" : "")]
    if (id === "openai-sdk") return ["python", "OpenAI SDK base URL:", "from openai import OpenAI\nimport os\nclient = OpenAI(base_url=\"" + origin + "/v1/llm/v1\", api_key=os.environ[\"" + env + "\"])\nprint(client.chat.completions.create(model=\"default\", messages=[{\"role\":\"user\",\"content\":\"ping\"}]).choices[0].message.content)"]
    if (id === "anthropic-sdk") return ["python", "Anthropic SDK base URL:", "import anthropic, os\nclient = anthropic.Anthropic(base_url=\"" + origin + "/v1/llm\", api_key=os.environ[\"" + env + "\"])\nprint(client.messages.create(model=\"default\", max_tokens=128, messages=[{\"role\":\"user\",\"content\":\"ping\"}]).content[0].text)"]
    if (id === "curl") return ["bash", "Verify endpoints with cURL:", auth === "oauth" ? "curl -fsS " + origin + "/.well-known/oauth-authorization-server\ncurl -fsS " + origin + "/readyz" : "curl -fsS -X POST " + ep + " \\\n  -H \"Authorization: Bearer $" + env + "\" \\\n  -H \"Content-Type: application/json\" \\\n  -d '{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}'"]
    var where = { antigravity: "Antigravity MCP config", cursor: "<code>~/.cursor/mcp.json</code>", windsurf: "<code>~/.codeium/windsurf/mcp_config.json</code>", muse: "Muse Code MCP config" }
    var e = id === "windsurf" ? { serverUrl: ep } : { type: "http", url: ep }; if (hdr) e.headers = hdr
    return ["json", "Add to " + where[id] + ":", JSON.stringify({ mcpServers: { cammut: e } }, null, 2)]
  }

  function render() {
    var cid = $("client").value, m = CL[cid] || CL.curl
    $("client-hint").textContent = m[3]
    var ep = readEp(), sc = readScopes(), auth = radio("auth"), sh = radio("shell")
    $("enderr").hidden = !ep.err; $("enderr").textContent = ep.err || ""
    $("uperr").hidden = !sc.err; $("uperr").textContent = sc.err || ""
    var out = $("out")
    if (ep.err || sc.err) { out.innerHTML = ""; return }
    if (!sc.scopes.length) { out.innerHTML = '<div class="callout"><h3>No scopes selected</h3><p>Enable at least one server, memory scope, or LLM role scope.</p></div>'; return }
    var n = 0, html = ""
    if (auth === "oauth") {
      html += step(++n, "Approve OAuth 2.1 consent",
        "<p>Clients register via <code>" + esc(ep.origin) + "/oauth/register</code> (RFC 7591). Approve or trim these scopes on the consent screen:</p>" +
        block("scopes", sc.scopes.join("\n")) +
        '<p class="hint">Manage dynamic apps under <strong>Connect, OAuth Apps</strong> in the console.</p>')
    } else {
      html += step(++n, "Create a scoped bearer token",
        "<p>Mint a token under <strong>Connect, Tokens</strong> or run on the server (shown once):</p>" +
        block("bash (server)", "docker compose -f deploy/compose.yaml run --rm cammut token create \\\n  -label " + m[0] + " \\\n  -scopes '" + sc.scopes.join(",") + "'"))
      var vars = [m[1]]; if ($("mem-rest").checked && (cid === "claude-code" || cid === "codex")) vars.push("CAMMUT_MEMORY_TOKEN")
      html += step(++n, "Store the token in your environment", "<p>Hidden prompt keeps secrets out of history. Open a new terminal afterwards.</p>" + block(sh === "ps" ? "powershell" : "bash", envCmd(sh, vars)))
    }
    var sn = snippet(cid, ep.url, ep.origin, m[1], auth)
    html += step(++n, "Configure the client", "<p>" + sn[1] + "</p>" + block(sn[0], sn[2]))
    html += step(++n, "Verify health", block("bash", "curl -fsS " + ep.origin + "/readyz\ncurl -fsS " + ep.origin + "/.well-known/oauth-authorization-server") + "<p>Confirm HTTP 200 and ask the agent to call <code>cammut_servers</code>.</p>")
    out.innerHTML = html
  }

  $("client").addEventListener("change", function () { var m = CL[$("client").value]; if (m) setRadio("auth", m[2]); render() })
  $("wform").addEventListener("input", render)
  $("wform").addEventListener("change", render)
  $("wform").addEventListener("submit", function (e) { e.preventDefault() })
  $("wiz").hidden = false
  render()
})()
