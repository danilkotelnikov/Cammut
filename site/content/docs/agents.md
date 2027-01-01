---
title: Agents
order: 5
description: Connect Claude, Codex, ChatGPT, Gemini, Antigravity, Cursor, Windsurf, Muse Code, SDKs, and cURL to Cammut 1.0.0.
---

# Agents

Use the interactive [Setup](/setup/) page to generate customized snippets with your exact endpoint, authentication mode, and scopes. This page summarizes the supported client configurations.

## OAuth 2.1 clients (web, mobile, CLI)

Cammut advertises `/.well-known/oauth-authorization-server`, `/.well-known/oauth-protected-resource`, and RFC 7591 Dynamic Client Registration at `/oauth/register`. Public clients use PKCE (`S256`) and native app redirect schemes.

- **Claude Web, iOS, and Android:** Settings, Connectors, Add custom connector, URL `https://app.cammut.cc/mcp`. Approve and trim scopes on the console consent page.
- **ChatGPT:** Settings, Connectors (Developer mode), MCP URL `https://app.cammut.cc/mcp` with OAuth 2.1.
- **Gemini CLI / App:** Add `httpUrl` in `~/.gemini/settings.json` (omit headers for automatic OAuth discovery, or pass a bearer header).

## Claude Code

```json
{
  "mcpServers": {
    "cammut": {
      "type": "http",
      "url": "https://app.cammut.cc/mcp",
      "headers": { "Authorization": "Bearer ${CAMMUT_TOKEN_CLAUDE}" }
    }
  }
}
```

Memory hooks install via `node adapters/install.mjs` and read `~/.claude/shared-memory.json`:

```json
{ "cammut": { "url": "https://app.cammut.cc", "tokenEnv": "CAMMUT_MEMORY_TOKEN" } }
```

## Codex CLI

```toml
[mcp_servers.cammut]
url = "https://app.cammut.cc/mcp"
bearer_token_env_var = "CAMMUT_TOKEN_CODEX"
```

## Antigravity, Cursor, Windsurf, and Muse Code

- **Antigravity and Muse Code:** Configure an HTTP MCP server at `https://app.cammut.cc/mcp` with `Authorization: Bearer ${TOKEN}`.
- **Cursor (`~/.cursor/mcp.json`):** Use `"type": "http"`, `"url": "https://app.cammut.cc/mcp"`, and `"headers": { "Authorization": "Bearer ${CAMMUT_TOKEN_CURSOR}" }`.
- **Windsurf (`~/.codeium/windsurf/mcp_config.json`):** Use `"serverUrl": "https://app.cammut.cc/mcp"` and `"headers": { "Authorization": "Bearer ${CAMMUT_TOKEN_WINDSURF}" }`.

## OpenAI and Anthropic SDKs

Cammut exposes compatible LLM routes at both `/v1/llm` and `/v1/llm/v1`:

```python
from openai import OpenAI
import os

client = OpenAI(base_url="https://app.cammut.cc/v1/llm/v1", api_key=os.environ["CAMMUT_LLM_TOKEN"])
```

```python
import anthropic, os

client = anthropic.Anthropic(base_url="https://app.cammut.cc/v1/llm", api_key=os.environ["CAMMUT_LLM_TOKEN"])
```

## Hook controls

- Disable hooks for one shell: `SHARED_MEMORY_BYPASS=1`.
- Disable hooks for one project: place an empty `.no-memory` file in the directory tree.
- Hooks **fail open**: if the gateway is down, they log one line and exit `0`.
