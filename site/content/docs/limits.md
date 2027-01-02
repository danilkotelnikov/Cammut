---
title: Limits
order: 11
description: Explicit design boundaries, security gaps, and unverified areas in Cammut 1.0.0.
---

# Limits

A gateway that handles credentials, memory, and model routing should state where it stops.

## Design boundaries

- **Single operator.** Scopes do not yet include a per-project dimension; a token granted `memory/remember` can modify notes in any project.
- **HTTP upstreams.** Remote upstreams must speak streamable HTTP MCP. Local stdio servers require an adapter or HTTP bridge.
- **Direct egress.** Cammut reaches registered upstreams directly from the host network.
- **No bundled SaaS marketplace.** Connect your own MCP servers, model keys, and compute pools.

## Search and retrieval

- `cammut_search` matches English tool descriptions when running keyword mode without vector indexing.
- Keyword tool search does not apply BM25 weighting.
- Note memory falls back to full-text search unless `CAMMUT_TEI_URL` is configured.

## Security gaps

See [Security](/docs/security/#known-gaps) for details on missing DNS-level SSRF checks, un-audited discovery calls, loopback source address sharing behind unforwarded proxies, and visible archive metadata.

## Items marked unverified

- Whether `claude --resume` accepts a transcript rebuilt from the redacted `age` archive.
- Whether every Codex CLI release emits the transcript path identically in Stop hook payloads.
- Warp memory relies on `AGENTS.md` instructions because Warp does not provide lifecycle hooks.
- Hindsight retain assumes the upstream honors client-supplied `operation_id` values.

## Planned work (unscheduled)

Project-scoped memory permissions, multilingual tool search embeddings, and native stdio upstream management.
