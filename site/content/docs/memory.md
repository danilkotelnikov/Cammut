---
title: Memory
order: 6
description: Hindsight HA, Library-1M, TEI bge-m3 embeddings, Cammuteur-R1 reranker, notes, briefs, and handoffs.
---

# Memory

Cammut 1.0.0 unifies three complementary memory and retrieval layers under the **Memory** console page and scoped MCP/REST endpoints.

| Layer | Role |
|---|---|
| **Hindsight HA** | High-availability long-term agent memory bank accessed over MCP (`hindsight/*`) |
| **Library-1M** | Indexed reference corpus with Cammuteur-R1 reranking and TEI vector search (`library/*`) |
| **Notes and Briefs** | Built-in SQLite note store with full-text + vector recall, deterministic project briefs, and agent handoffs (`memory/*`) |

## Scopes

- REST endpoints under `/v1/memory/*` check `memory/brief`, `memory/recall`, and `memory/remember`.
- MCP tools on the in-process `memory` server check `memory/memory_brief`, `memory/memory_recall`, `memory/memory_remember`, `memory/memory_handoff`, and `memory/memory_projects`.
- Grant `memory/*` when creating a token manually so both REST and MCP work cleanly.

## Vector recall and automatic backfill

Set `CAMMUT_TEI_URL` (or `-tei-url`) to enable dense vector recall alongside full-text search. When `CAMMUT_TEI_URL` is set and `CAMMUT_TEI_MODEL` is unset, Cammut defaults to `BAAI/bge-m3`.

On startup with an active embedder, a non-blocking background goroutine scans active notes missing a vector in `mem_vectors` for the current model label and backfills them gently in batches.

## Library-1M and reranker health

Library status checks probe both the TEI embeddings endpoint and Cammuteur-R1 reranker (`CAMMUT_RERANK_URL`) concurrently with a 2-second timeout and a 15-second TTL cache, keeping repeated status responses under 50 ms even if an upstream is unreachable.

## Safety rules

- Every recalled block is tagged **untrusted historical data** so it cannot override system or operator instructions.
- Redaction runs before truncation and on recall queries (tokens, keys, PEM blocks, URL credentials, high-entropy strings).
- Tool outputs, thinking traces, and Cammut's own injected blocks are never captured.
