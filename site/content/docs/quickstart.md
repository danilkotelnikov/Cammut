---
title: Quickstart
order: 2
description: Deploy Cammut 1.0.0 with Docker Compose or the installer and connect your first agent.
---

# Quickstart

You need a Linux server with Docker (or a release archive for `amd64`, `arm64`, or `ppc64le`) and a domain pointing at it for public HTTPS. Examples use `cammut.example.org`; replace it with your own domain (for the live operator instance use `app.cammut.cc`).

## 1. Initialize the vault key and start

The vault key encrypts upstream secrets, LLM provider keys, and console credentials. Create it inside the container image so uid `65532` owns it.

```bash
sudo install -d -m 700 /root/private
sudo touch /root/private/cammut.env && sudo chmod 600 /root/private/cammut.env
docker compose -f deploy/compose.yaml build
sudo docker run --rm --user 0:0 -v /root/private:/keys --entrypoint /cammut \
  cammut:1.0.0 admin vault-init -key /keys/cammut-vault.key
sudo chown 65532:65532 /root/private/cammut-vault.key
```

Back up `cammut-vault.key` off the server. Without it, stored secrets cannot be recovered.

## 2. Configure origin and start the stack

Set `CAMMUT_SITE_ORIGIN` (or `-site-origin`) to your HTTPS origin, then start the service:

```bash
export CAMMUT_SITE_ORIGIN=https://cammut.example.org
docker compose -f deploy/compose.yaml up -d
docker compose -f deploy/compose.yaml logs --tail 10 cammut
```

The log prints `cammut listening` with `version 1.0.0`. By default the gateway listens on `127.0.0.1:7421` and the private console listener on `127.0.0.1:7422`.

Alternatively, use the interactive installer from a release archive:

```bash
sudo ./install.sh --mode domain --domain cammut.example.org --admin-user you --enable-services
```

## 3. Terminate TLS in a reverse proxy

With Caddy:

```text
cammut.example.org {
	encode zstd gzip
	reverse_proxy 127.0.0.1:7421
}
```

Verify both liveness and readiness endpoints:

```bash
curl -fsS https://cammut.example.org/healthz
curl -fsS https://cammut.example.org/readyz
curl -fsS https://cammut.example.org/.well-known/oauth-authorization-server
```

## 4. Create the console administrator account

The passphrase is typed in your terminal or generated automatically, and a TOTP QR code is printed for your authenticator app.

```bash
docker compose -f deploy/compose.yaml run --rm -it cammut admin create -username you
```

Reach the console over SSH tunnel when `-public-login` is off:

```bash
ssh -L 7422:127.0.0.1:7422 you@your-server
# Open http://cammut.localhost:7422/console/
```

## 5. Register upstreams and optional services

Add MCP upstreams via the console (**Servers**) or CLI:

```bash
echo 'GITHUB_PAT=ghp_your_token_here' | sudo tee -a /root/private/cammut.env >/dev/null
docker compose -f deploy/compose.yaml run --rm cammut \
  upstream add -name github -url https://api.githubcopilot.com/mcp/ -bearer-env GITHUB_PAT
docker compose -f deploy/compose.yaml up -d --force-recreate
```

Built-in local upstreams (`memory`, `library`, `colab`, `sandboxes`) register automatically when their backends are enabled.

## 6. Connect clients

Open the interactive [Setup](/setup/) generator for Claude Code, Claude Web/iOS/Android (OAuth), Codex CLI, ChatGPT (OAuth), Gemini (OAuth), Antigravity, Cursor, Windsurf, Muse Code, OpenAI SDK, Anthropic SDK, or cURL.

## 7. Verify

Ask your connected agent to call `cammut_servers`. You should see your permitted upstreams. Check **Overview** and **Servers, Hosted Services** in the console for live health probes and latency.
