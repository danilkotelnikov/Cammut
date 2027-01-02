---
title: Security
order: 8
description: Security controls enforced by Cammut 1.0.0, operator responsibilities, and known gaps.
---

# Security

Read this page together with [Limits](/docs/limits/).

## Controls enforced by Cammut

| Property | Mechanism |
|---|---|
| Token secrecy | 256-bit random bearer tokens; SHA-256 hash stored only; plain token printed once |
| OAuth 2.1 safety | PKCE (`S256`), RFC 8252 redirect validation, 24 h access tokens, rotating refresh tokens with reuse detection, consent scope trimming |
| Edge pass verification | Ed25519 compact JWS (`iss == "cammut-edge"`, `aud`, `<= 120s` clock window, `jti` replay cache) |
| Least privilege | Explicit `upstream/tool` scopes and `llm/role/*` checks; empty scopes grant zero access |
| Secret isolation | Upstream bearer headers attached strictly to the upstream's own host; redirects are never followed |
| Vault encryption | Provider keys, upstream tokens, and OAuth secrets encrypted at rest with `vault.key` |
| Strict CSP compatibility | The static site allows only same-origin scripts and styles. The console avoids inline scripts and external CDN requests; inline style attributes remain allowed. |
| Bounded traffic | Per-token rate limits, single JSON-RPC message per POST (batches return `400`), 8 MiB upstream response cap |
| Ciphertext-only archive | `age` ciphertext only; zero decryption key or code in the binary |
| Hardened container | Read-only root filesystem, uid `65532`, dropped capabilities, `no-new-privileges` |

## Operator responsibilities

- Back up `cammut-vault.key` and your `age` private keys off the server.
- Terminate TLS in your reverse proxy and keep the gateway bound to loopback.
- Review requested scopes carefully before approving dynamic OAuth 2.1 registrations.
- Do not paste raw secrets into agent prompts; client-side redaction lowers risk and sets a safety floor.

## Prompt injection

Recalled notes and library snippets are tagged **untrusted historical data**. Review and retract suspicious entries in the console under **Memory**.

## Known gaps

- No DNS-based SSRF checks on registered upstream URLs; register only trusted upstreams.
- Failed bearer authentication behind a proxy without real client IP forwarding shares a loopback source address.
- Search and describe metadata calls are not individually audited; tool invocations are audited.
- Archive metadata (project names, session IDs, byte sizes, timestamps) is visible to the server host.

## Reporting a problem

Private reports are accepted through [GitHub security advisories](https://github.com/danilkotelnikov/Cammut/security/advisories/new). The machine-readable contact and expiry live in [/.well-known/security.txt](https://cammut.cc/.well-known/security.txt).
