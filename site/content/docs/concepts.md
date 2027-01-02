---
title: Concepts
order: 3
description: Upstreams, scoped tokens, OAuth 2.1 DCR, lazy and direct profiles, LLM roles, and audit logging.
---

# Concepts

## Upstreams

An **upstream** is an MCP server exposed behind Cammut. Remote HTTP upstreams are registered with a name, URL, and optional secret reference (`-bearer-env` or `-bearer-secret` from the encrypted vault). In-process upstreams (`memory`, `library`, `colab`, `sandboxes`) are mounted directly when configured.

- Upstream bearer secrets are attached **only** to that upstream's own host; redirects are never followed.
- Response bodies are capped at 8 MiB and network waits are bounded.
- Stale cached tool lists are served immediately while one background refresh runs.

## Tokens, scopes, and OAuth 2.1

Every client authenticates with either a scoped **bearer token** or an **OAuth 2.1 access token** (24-hour lifetime with rotating refresh tokens and reuse detection).

- **Scopes** use `upstream/tool` notation with `*` wildcards (for example `github/*`, `hindsight/recall`, `memory/brief`, `llm/role/*`). A token with no scopes cannot access any resource.
- **RFC 7591 Dynamic Client Registration** (`POST /oauth/register`) allows Claude Web/iOS/Android, ChatGPT, and Gemini to register automatically as public PKCE clients without manual secret copy-paste.
- **Consent scope trimming** lets the operator uncheck requested scopes on the console consent screen before approving an OAuth grant.
- **Ed25519 edge passes** allow a front-door edge worker to forward short-lived signed passes (`<= 120s`, `jti` replay protection) verified by Cammut against `CAMMUT_EDGE_PUBKEY`.

```bash
cammut token create -label claude-code -scopes 'github/*,hindsight/*,memory/*'
cammut token scopes -label claude-code -scopes 'github/*,memory/*,llm/role/*'
cammut token list
cammut token revoke -label claude-code
```

## Profiles: lazy and direct

| Profile | Tools exposed | Best for |
|---|---|---|
| `lazy` (default) | `cammut_servers`, `cammut_search`, `cammut_describe`, `cammut_call` | Multi-server setups where prompt context budget matters |
| `direct:UPSTREAM` | Native tool schemas of that single upstream | Single-server clients or clients that cannot search tools |

## LLM gateway

Cammut exposes OpenAI and Anthropic compatible routes under `/v1/llm` and `/v1/llm/v1`. Providers, pricing, model qualification, and routing roles are managed via `cammut llm` or the **Models** console page.

## Rate limits and audit

Each token is limited to `-rate` requests/second (default 20) with `-burst` (default 40). One HTTP POST carries exactly one JSON-RPC message; batch arrays return `400` and oversized payloads return `413`.

Every tool call writes an audit row storing token label, upstream, tool name (clipped to 64 chars), and fixed outcome word. Raw upstream errors stay in structured logs rather than the database.
