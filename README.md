<p align="center">
  <img src="web/public/favicon.svg" width="96" height="96" alt="Cammut logo">
</p>

# Cammut

Cammut is one door for all the tools an AI agent uses. You register your MCP servers once, give each agent its own token, and the agent reaches everything through one address. It sees four small tools instead of hundreds: `cammut_servers`, `cammut_search`, `cammut_describe` and `cammut_call`.

We built it because every agent had its own copy of every tool list and every secret. Now the secrets live in one place, each token sees only what it may use, and every call is logged.

## Tools

An agent first asks `cammut_servers` what is connected. It finds a tool with `cammut_search`, reads its inputs with `cammut_describe` and runs it with `cammut_call`. Tool lists load only when an agent asks, so a slow server never holds the others back.

Each token has scopes, for example `github/*` or `hindsight/recall`. A call outside its scopes is refused before it reaches the server.

## Memory

Cammut gives every agent one shared memory, kept in Hindsight. Agents save and recall notes through the same door. [docs/memory.md](docs/memory.md) explains how recall works and which parts run today.

## Console

The console is a small web page at `/console/` for tokens, servers, secrets and the call log. Sign-in uses a password and an authenticator code; GitHub sign-in is optional.

## Install

Every Cammut release ships generalized, symbol-obfuscated binaries (`cammut` and `cammut-upstreams`) with the web console embedded. During installation you choose either **Custom Domain on a VM** (automatic HTTPS configuration + systemd/Docker units) or **Localhost** (loopback-only workstation mode) running the exact same code.

### Option 1 — Linux VM (Custom Domain or Localhost) or macOS

Unpack the release archive for your architecture (`amd64`, `arm64`, or `ppc64le`) and run the interactive installer:

```bash
tar -xzf cammut-1.0.0-linux-amd64.tar.gz && cd cammut-1.0.0-linux-amd64
sudo ./install.sh
```

Or run non-interactively with your own domain or on localhost:

```bash
# Host on a VM under your own HTTPS domain (generates Caddyfile TLS + hardened systemd units)
sudo ./install.sh --mode domain --domain cammut.example.org --admin-user admin --enable-services --non-interactive

# Host on localhost only (127.0.0.1:7421 MCP door + http://cammut.localhost:7422/console/)
./install.sh --mode localhost --admin-user admin --non-interactive
```

### Option 2 — Windows Installer (Graphical Setup or PowerShell)

Run `Cammut-Setup-1.0.0-win-x64.exe` and select **Localhost** or **Custom Domain** in the Setup wizard, or unpack `cammut-1.0.0-windows-amd64.zip` and run:

```powershell
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

### Option 3 — Docker Compose

```bash
git clone <this repository> && cd cammut
export CAMMUT_SITE_ORIGIN=https://cammut.example
docker compose -f deploy/compose.yaml up -d --build
docker compose -f deploy/compose.yaml run --rm -it cammut admin create -username <your-name>
```

The admin setup step generates a high-entropy passphrase (or prompts without echo) and prints a QR code for your authenticator app. Secrets for upstream providers go into the encrypted Vault via the console or `deploy/cammut-secret NAME`.

## Connect

Create a token in the console, then point your app at `https://cammut.example/mcp` with `Authorization: Bearer <token>`. Apps that sign in by OAuth, such as Claude, ChatGPT and Gemini, use the front door in [edge/](edge/README.md).

## Documents

- [docs/CAMMUT-CORE.md](docs/CAMMUT-CORE.md): the design of the gateway
- [docs/PUBLIC-ENDPOINT.md](docs/PUBLIC-ENDPOINT.md): running Cammut on a public name
- [docs/memory.md](docs/memory.md) and [docs/MEMORY-GATES.md](docs/MEMORY-GATES.md): memory
- [docs/archive.md](docs/archive.md): the encrypted transcript archive
- [docs/HOOKS-AUTOTRIGGER.md](docs/HOOKS-AUTOTRIGGER.md): agent hooks
- [adapters/](adapters/): Claude Code, Codex and Warp

## Licence

See [LICENSE](LICENSE) and [NOTICE](NOTICE).
