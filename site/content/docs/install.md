---
title: Install and configure
order: 4
description: Server flags, environment variables, volumes, console authentication, and upgrades.
---

# Install and configure

## Requirements

- Linux host with Docker Compose, or a Cammut 1.0.0 binary (`amd64`, `arm64`, or `ppc64le`). The container runs as uid `65532` with a read-only root filesystem, dropped capabilities, and `no-new-privileges`.
- 256 MB RAM is sufficient for the gateway alone. Co-hosted services (Hindsight, TEI embeddings, reranker) need additional memory according to model size.
- Reverse proxy (such as Caddy) terminating TLS in front of loopback port `7421`.

## Server flags (`cammut serve`)

| Flag | Default | Meaning |
|---|---|---|
| `-db` | `/var/lib/cammut/cammut.db` (env `CAMMUT_DB`) | SQLite database path |
| `-listen` | `127.0.0.1:7421` | Gateway HTTP listener (MCP, OAuth, REST, proxied console) |
| `-admin-listen` | empty | Private loopback-only console listener (SSH tunnel) |
| `-llm-listen` | empty | Restricted listener serving only `/healthz` and `/v1/llm/` |
| `-site-origin` | empty | Public HTTPS origin of the console and OAuth issuer |
| `-rate`, `-burst` | `20`, `40` | Per-token rate limit and burst allowance |
| `-vault-key` | default key path | Vault encryption key file |
| `-archive-dir` | `/data/archive` | Directory for `age`-encrypted archive segments |
| `-archive-max-bytes` | `21474836480` (20 GiB) | Archive storage quota |
| `-archive-min-free` | `5368709120` (5 GiB) | Minimum free disk space guard |
| `-tei-url` | env `CAMMUT_TEI_URL` | TEI embeddings server URL (key in `TEI_API_KEY`) |
| `-tei-model` | env `CAMMUT_TEI_MODEL` or `BAAI/bge-m3` when URL set | Vector model label stored in `mem_vectors` |
| `-public-login` | off | Enable password + GitHub console login on `-listen` |
| `-public-login-github-only` | off | Enable GitHub login without password form on `-listen` |

## Additional environment variables

| Variable | Purpose |
|---|---|
| `CAMMUT_EDGE_PUBKEY` | Ed25519 public keys (`kid=base64_pub`) verifying edge passes |
| `CAMMUT_EDGE_AUD` | Expected audience claim for Ed25519 edge passes |
| `CAMMUT_HINDSIGHT_URL` | Hindsight HA endpoint probed by `/api/v1/services` |
| `CAMMUT_RERANK_URL` | Cammuteur-R1 reranker base URL for Library-1M and health probes |
| `CAMMUT_AGY_URL` | AGY CLI bridge URL (default `http://127.0.0.1:18889`) |
| `CAMMUT_IBMCLOUD_URL` | Optional IBM Cloud MCP endpoint override |
| `CAMMUT_BLOODHOUND_URL` | BloodHound CE health probe URL (default `http://127.0.0.1:8080`) |
| `CAMMUT_DECEPTICON_URL` | Decepticon stack probe URL (default `http://127.0.0.1:12024`) |
| `CAMMUT_RECALL_GATE` | Optional comma-separated cosine gate thresholds (`base,short,long`) |

## Console authentication

The console at `/console/` requires a password plus six-digit TOTP authenticator code, with optional GitHub OAuth sign-in:

1. Create a GitHub OAuth App with callback `<origin>/auth/github/callback`.
2. Store credentials in the vault and link your user:

```bash
cammut admin secret set GITHUB_OAUTH_CLIENT_ID
cammut admin secret set GITHUB_OAUTH_CLIENT_SECRET
cammut admin github-link -username you -login YOUR_GITHUB_LOGIN
```

Recovery over SSH: `cammut admin passwd` and `cammut admin totp-reset`.

## Multi-host deployment (IBM US + Advin)

In the standard 1.0.0 topology, the gateway, console, OAuth server, Docker Sandboxes (`sbx`), and Colab Pro+ pool run on IBM US, while Hindsight HA, TEI (`bge-m3`), Cammuteur-R1 reranker, and AGY CLI Bridge run on Advin. `/api/v1/services` probes every configured service concurrently with a 2.5 s timeout and reports live host, status, and latency.
