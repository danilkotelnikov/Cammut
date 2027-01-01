---
title: Reference
order: 10
description: CLI commands, environment variables, HTTP routes, MCP tools, and adapter file locations in Cammut 1.0.0.
---

# Reference

## CLI commands

```text
usage: cammut <command>
  setup    [-mode localhost|domain] [-domain FQDN] [-tls-email ADDR] [-dir PATH] [-admin-user USER] [-token-label LABEL]
  serve    -db PATH -listen ADDR [-rate N] [-burst N]
  token    create -label L -scopes a/*,b/tool [-profile lazy|direct:UPSTREAM] | scopes -label L -scopes ... | list | revoke -label L
  upstream add -name N -url U [-bearer-env VAR] [-bearer-secret NAME] | list | rm -name N
  admin    vault-init | create -username U [-generate] | passwd | totp-reset | github-link | secret set|policy|list|delete | db-snapshot -out PATH [-keep N]
  archive  stats | verify [-sample N] [-project P] | list [-project P] [-limit N] | replica-record -remote NAME < manifest.json | pins [ack -project P]
  llm      presets | provider add|list|rm|discover|set | model add|list|enable|disable|price | role set|list|rm | test | qualify | usage
  version
```

## HTTP routes

| Route | Auth | Purpose |
|---|---|---|
| `POST /mcp` | Bearer or OAuth 2.1 | Streamable HTTP MCP gateway (lazy or direct profile) |
| `GET /healthz` | none | Process liveness check |
| `GET /readyz` | none | JSON readiness across store, vault, vectors, archive, LLM, upstreams |
| `GET /.well-known/oauth-authorization-server` | none | OAuth 2.1 metadata (PKCE, DCR, supported scopes) |
| `GET /.well-known/oauth-protected-resource` | none | Protected resource metadata (also `/mcp` suffix) |
| `POST /oauth/register` | none (rate limited) | RFC 7591 Dynamic Client Registration (10/hr per IP) |
| `POST /oauth/token` | PKCE or client secret | OAuth 2.1 token exchange and refresh rotation |
| `GET /` | none | Redirects `302` to `/console/` when console is enabled |
| `/console/` | session + TOTP | Web management console |
| `GET /api/v1/overview` | session | Aggregated dashboard snapshot |
| `GET /api/v1/services` | session | Live concurrent health probes (`?refresh=1` supported) |
| `POST /api/v1/oauth/requests/{id}/approve` | session | Approve OAuth consent with optional trimmed `scopes` |
| `/v1/llm/*` and `/v1/llm/v1/*` | Bearer / LLM scope | OpenAI and Anthropic compatible LLM proxy |
| `/v1/memory/*` | Bearer `memory/*` | Memory REST API (`brief`, `recall`, `remember`, `status`) |
| `/v1/archive/*` | Bearer `archive/*` | Encrypted transcript segments and coverage |

## Built-in MCP tools

- **Lazy profile:** `cammut_servers`, `cammut_search`, `cammut_describe`, `cammut_call`.
- **Memory server (`memory`):** `memory_brief`, `memory_recall`, `memory_remember`, `memory_handoff`, `memory_projects`.
- **Local compute/retrieval servers:** `library`, `colab`, `sandboxes` (registered when configured).

## Client adapter files

| Path | Purpose |
|---|---|
| `~/.claude/shared-memory.json` | Hook config (`cammut.url`, `cammut.tokenEnv`, `archive.*`) |
| `~/.claude/shared-memory-recipients.txt` | Public `age` recipients for encrypted archiving |
| `~/.claude/state/shared-memory/` | `hook.log`, `spool/`, `sessions/`, `outbox/`, `breaker.json` |
| `~/.claude/scripts/shared-memory/` | Installed adapter scripts (`node adapters/install.mjs`) |
