---
title: Overview
order: 1
description: What Cammut 1.0.0 is, how its components connect across IBM US and Advin hosts, and where to start.
---

# Cammut documentation

Cammut 1.0.0 is a self-hosted **MCP gateway**, **OAuth 2.1 authorization server**, **LLM router**, and **shared agent memory platform**. You register upstream servers once, connect clients through OAuth 2.1 dynamic registration or scoped bearer tokens, and expose everything through a single `/mcp` endpoint.

<figure class="arch-figure">
<svg class="arch-svg" viewBox="0 0 820 310" width="820" height="310" role="img" aria-label="Cammut 1.0.0 architecture connecting clients through edge OAuth and gateway to MCP upstreams, memory, LLM routing, compute pools, and encrypted archive">
<defs>
<marker id="arw" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
<path d="M1 2l7 3-7 3z" fill="var(--accent)"/>
</marker>
</defs>
<rect x="16" y="24" width="184" height="68" rx="8" fill="var(--surface)" stroke="var(--border-strong)" stroke-width="1.5"/>
<text x="108" y="51" text-anchor="middle" fill="var(--ink)" font-family="Geist, sans-serif" font-size="13" font-weight="600">Coding and CLI agents</text>
<text x="108" y="71" text-anchor="middle" fill="var(--muted)" font-family="Geist Mono, monospace" font-size="11">Claude, Codex, Cursor, Muse</text>

<rect x="16" y="121" width="184" height="68" rx="8" fill="var(--surface)" stroke="var(--border-strong)" stroke-width="1.5"/>
<text x="108" y="148" text-anchor="middle" fill="var(--ink)" font-family="Geist, sans-serif" font-size="13" font-weight="600">Web and mobile apps</text>
<text x="108" y="168" text-anchor="middle" fill="var(--muted)" font-family="Geist Mono, monospace" font-size="11">Claude, ChatGPT, Gemini</text>

<rect x="16" y="218" width="184" height="68" rx="8" fill="var(--surface)" stroke="var(--border-strong)" stroke-width="1.5"/>
<text x="108" y="245" text-anchor="middle" fill="var(--ink)" font-family="Geist, sans-serif" font-size="13" font-weight="600">SDKs and HTTP</text>
<text x="108" y="265" text-anchor="middle" fill="var(--muted)" font-family="Geist Mono, monospace" font-size="11">OpenAI, Anthropic, cURL</text>

<rect x="266" y="54" width="212" height="202" rx="10" fill="var(--accent-soft)" stroke="var(--accent)" stroke-width="2"/>
<text x="372" y="86" text-anchor="middle" fill="var(--accent)" font-family="Geist, sans-serif" font-size="14" font-weight="600">Cammut 1.0.0 Gateway</text>
<text x="372" y="106" text-anchor="middle" fill="var(--muted)" font-family="Geist Mono, monospace" font-size="11">app.cammut.cc (IBM US)</text>

<rect x="286" y="124" width="172" height="32" rx="6" fill="var(--panel)" stroke="var(--border)" stroke-width="1"/>
<text x="372" y="144" text-anchor="middle" fill="var(--ink)" font-family="Geist Mono, monospace" font-size="11">/mcp (lazy + direct)</text>

<rect x="286" y="166" width="172" height="32" rx="6" fill="var(--panel)" stroke="var(--border)" stroke-width="1"/>
<text x="372" y="186" text-anchor="middle" fill="var(--ink)" font-family="Geist Mono, monospace" font-size="11">/oauth/* + Ed25519 pass</text>

<rect x="286" y="208" width="172" height="32" rx="6" fill="var(--panel)" stroke="var(--border)" stroke-width="1"/>
<text x="372" y="228" text-anchor="middle" fill="var(--ink)" font-family="Geist Mono, monospace" font-size="11">/v1/llm + /console/</text>

<rect x="546" y="20" width="258" height="58" rx="8" fill="var(--panel)" stroke="var(--border-strong)" stroke-width="1.5"/>
<text x="675" y="45" text-anchor="middle" fill="var(--ink)" font-family="Geist, sans-serif" font-size="13" font-weight="600">MCP upstreams</text>
<text x="675" y="64" text-anchor="middle" fill="var(--muted)" font-family="Geist Mono, monospace" font-size="11">github, arc-crawler, arxloit, muse</text>

<rect x="546" y="92" width="258" height="58" rx="8" fill="var(--panel)" stroke="var(--border-strong)" stroke-width="1.5"/>
<text x="675" y="117" text-anchor="middle" fill="var(--ink)" font-family="Geist, sans-serif" font-size="13" font-weight="600">Memory and search (Advin)</text>
<text x="675" y="136" text-anchor="middle" fill="var(--muted)" font-family="Geist Mono, monospace" font-size="11">Hindsight, Library-1M, TEI, Rerank</text>

<rect x="546" y="164" width="258" height="58" rx="8" fill="var(--panel)" stroke="var(--border-strong)" stroke-width="1.5"/>
<text x="675" y="189" text-anchor="middle" fill="var(--ink)" font-family="Geist, sans-serif" font-size="13" font-weight="600">Models and compute</text>
<text x="675" y="208" text-anchor="middle" fill="var(--muted)" font-family="Geist Mono, monospace" font-size="11">LLM roles, sbx sandboxes, Colab GPUs</text>

<rect x="546" y="236" width="258" height="58" rx="8" fill="var(--panel)" stroke="var(--border-strong)" stroke-width="1.5"/>
<text x="675" y="261" text-anchor="middle" fill="var(--ink)" font-family="Geist, sans-serif" font-size="13" font-weight="600">Vault, SQLite, Archive</text>
<text x="675" y="280" text-anchor="middle" fill="var(--muted)" font-family="Geist Mono, monospace" font-size="11">WAL DB, vault.key, age ciphertext</text>

<path d="M200 58H234V140H264" fill="none" stroke="var(--accent)" stroke-width="1.8" marker-end="url(#arw)"/>
<path d="M200 155H234V182H264" fill="none" stroke="var(--accent)" stroke-width="1.8" marker-end="url(#arw)"/>
<path d="M200 252H234V224H264" fill="none" stroke="var(--accent)" stroke-width="1.8" marker-end="url(#arw)"/>

<path d="M478 138H512V49H544" fill="none" stroke="var(--accent)" stroke-width="1.8" marker-end="url(#arw)"/>
<path d="M478 155H512V121H544" fill="none" stroke="var(--accent)" stroke-width="1.8" marker-end="url(#arw)"/>
<path d="M478 182H512V193H544" fill="none" stroke="var(--accent)" stroke-width="1.8" marker-end="url(#arw)"/>
<path d="M478 214H512V265H544" fill="none" stroke="var(--accent)" stroke-width="1.8" marker-end="url(#arw)"/>
</svg>
<figcaption class="arch-cap">Clients connect to one HTTPS origin. Scopes, rate limits, vault keys, and audit writes happen at the gateway boundary.</figcaption>
</figure>

## Where to start

| Goal | Documentation |
|---|---|
| Deploy Cammut and connect your first client | [Quickstart](/docs/quickstart/) and [Setup](/setup/) |
| Understand upstreams, scopes, OAuth 2.1, and profiles | [Concepts](/docs/concepts/) |
| Review server flags, env vars, and console login | [Install and configure](/docs/install/) |
| Configure Claude, Codex, ChatGPT, Gemini, Cursor, SDKs | [Agents](/docs/agents/) |
| Use Hindsight HA, Library-1M, TEI, and reranking | [Memory](/docs/memory/) |
| Archive transcripts as `age` ciphertext | [Encrypted archive](/docs/archive/) |
| Check security controls and known limits | [Security](/docs/security/) and [Limits](/docs/limits/) |

## Design principles

- **One door.** Agents talk to one `/mcp` URL and four small meta-tools regardless of how many upstream servers sit behind it.
- **Least privilege.** Every bearer token and OAuth grant carries explicit scopes, supports revocation, and records audit entries.
- **Small core.** One static Go binary and one SQLite database run the gateway, console, OAuth server, and LLM proxy.
- **Fails open for hooks.** If the server is unreachable, client hooks log one line and exit 0 so your session continues.
