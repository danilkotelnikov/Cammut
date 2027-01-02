<p align="center">
  <img src="web/public/favicon.svg" width="96" height="96" alt="Cammut logo">
</p>

# Cammut

Cammut is one door for all the tools an AI agent uses. You register your MCP servers once, give each agent its own token, and the agent reaches everything through one address. Every connected upstream catalog folds behind four small tools: `cammut_servers`, `cammut_search`, `cammut_describe` and `cammut_call`.

We built it because every agent had its own copy of every tool list and every secret. Now the secrets live in one place, each token sees only what it may use, and every call is logged.

## Tools

An agent first asks `cammut_servers` what is connected. It finds a tool with `cammut_search`, reads its inputs with `cammut_describe` and runs it with `cammut_call`. Tool lists load only when an agent asks, so a slow server never holds the others back.

Each token has scopes, for example `github/*` or `hindsight/recall`. A call outside its scopes is refused before it reaches the server.

## Memory

Cammut gives every agent one shared memory, kept in Hindsight. Agents save and recall notes through the same door. [docs/memory.md](docs/memory.md) explains how recall works and which parts run today.

## Console

The console at `/console/` serves the 1.0.0 enterprise view: Servers, Tokens, Memory, Sandboxes, Apps, LLM, Agent setup and Audit. It exposes live `/api/v1/services` probes, an `/api/v1/overview` summary and `/readyz`. Sign-in uses a password and an authenticator code; GitHub sign-in is optional. The static site in `site/` shares the console design tokens and builds with zero cookies and zero external requests.

## Platform 1.0.0

- **MCP gateway.** HTTP and in-process upstreams behind `/mcp` with `lazy` and `direct:UPSTREAM` profiles, response caps, and per-token scopes.
- **OAuth 2.1 and DCR.** RFC 7591 registration, PKCE `S256`, consent scope trimming, and Ed25519 edge passes.
- **Memory stack.** Hindsight HA, Library-1M, Cammuteur-R1 reranker, and TEI embeddings (`bge-m3`) with deterministic briefs and backfill.
- **LLM gateway.** OpenAI and Anthropic compatible endpoints at `/v1/llm` and `/v1/llm/v1`.
- **Compute pools.** Docker Sandboxes (`sbx`) and Colab Pro+ GPU pools exposed as scoped MCP tools.
- **Encrypted archive.** Transcripts stored as `age` ciphertext only; the server holds no private key and no decrypt code.

## Recent achievements

Window: 19.XII.2026 to 1.I.2027. Every number comes from a build, test or live header measured in this window.

- 21.XII.2026: Arc Harness 0.8.0 shipped on main (pure-Rust streaming gateway, Phase 8 HoH gates, single-directory compaction, CI overhaul, commit bf5a3f5).
- 26.XII.2026: the Cammut console refresh and the console-aligned cammut.cc site went live with cream C2 tokens and live service probes.
- 28.XII.2026: Arc Harness 1.0.0 merged through PR #56 (six-model routing: Astra, Muse, Laser Blue, Hinoki, Kimi, Ergo; Pi Roam parity; OffSec scope guards; three calibrated decision models).
- 30.XII.2026: 1.0.0 release verification passed 233 Rust tests, 954 Node tests, 35 Python crawler tests, 26 live doctor checks, 60 version-sync targets, 69 visual UI screens and 0 privacy leaks. The decision models reported 50/50 autonomous verified completion, 53.5% lower wall time and 35.6% lower token spend across a 50-scenario, 5-domain A/B benchmark.
- 1.I.2027: full code and defensive audit of cammut.cc, app.cammut.cc/console, mcp.cammut.cc and arcscience.app; site refresh with the Ctrl K docs palette, quick-connect tabs, recent milestones, security.txt, and build-time contrast and inline-script gates; gateway hardening for client IP throttling and security headers.

Full list: [docs/ACHIEVEMENTS.md](docs/ACHIEVEMENTS.md). Audit: [docs/AUDIT.md](docs/AUDIT.md). Design plan: [docs/DESIGN-IDEATION.md](docs/DESIGN-IDEATION.md).

## Install

Every Cammut release ships generalized, symbol-obfuscated binaries (`cammut` and `cammut-upstreams`) with the web console embedded. During installation you choose either **Custom Domain on a VM** (automatic HTTPS configuration + systemd/Docker units) or **Localhost** (loopback-only workstation mode) running the exact same code.

### Linux and macOS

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

### Windows

Run `Cammut-Setup-1.0.0-win-x64.exe` and select **Localhost** or **Custom Domain** in the Setup wizard, or unpack `cammut-1.0.0-windows-amd64.zip` and run:

```powershell
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

### Docker Compose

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
- [docs/AUDIT.md](docs/AUDIT.md): code review and defensive audit of 1.I.2027
- [docs/DESIGN-IDEATION.md](docs/DESIGN-IDEATION.md): site design features and next steps
- [docs/ACHIEVEMENTS.md](docs/ACHIEVEMENTS.md): verified milestones, 19.XII.2026 to 1.I.2027
- [adapters/](adapters/): Claude Code, Codex and Warp

## Licence

See [LICENSE](LICENSE) and [NOTICE](NOTICE).
