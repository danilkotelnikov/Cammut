---
title: Operations
order: 9
description: Backups, health checks, live service probes, upgrades with rollback, and troubleshooting.
---

# Operations

## Backups

| Asset | Purpose | Command |
|---|---|---|
| Vault key | Decrypts stored secrets | Copy `cammut-vault.key` offline |
| SQLite database | Tokens, OAuth clients/grants, upstreams, notes, audit | `cammut admin db-snapshot -out PATH [-keep N]` |
| Encrypted archive | Transcript ciphertext | `deploy/replicate-archive REMOTE:PATH` |
| `age` private keys | Archive recovery | Store offline away from the server |

## Health and readiness checks

```bash
curl -fsS https://app.cammut.cc/healthz
curl -fsS https://app.cammut.cc/readyz
curl -fsS https://app.cammut.cc/.well-known/oauth-authorization-server
cammut version
```

`/readyz` returns HTTP `200` when core subsystems are healthy (or `503` when degraded) along with JSON status for `store`, `vault`, `memory_vectors`, `archive`, `llm`, `upstreams_total`, `upstreams_healthy`, `version`, and `web_hash`.

Authenticated operators can inspect live concurrent probes for every hosted service via `GET /api/v1/services` (add `?refresh=1` to bypass the 10-second cache) or in the console under **Servers, Hosted Services**.

## Upgrade and rollback

1. Snapshot the database with `cammut admin db-snapshot`.
2. Tag the running container image for rollback before building.
3. Rebuild and restart: `docker compose -f deploy/compose.yaml build && docker compose -f deploy/compose.yaml up -d`.
4. Confirm `cammut listening` prints `version 1.0.0` and run `curl -fsS .../readyz`.
5. Roll back by restoring the previous image tag and compose file; additive migrations leave older tables intact.

## Troubleshooting

| Symptom | Likely cause and fix |
|---|---|
| Client receives `401` | Token wrong, revoked, or expired. Check **Connect, Tokens** or re-authorize OAuth |
| `cammut_servers` returns empty | Token scopes do not include any upstream; update with `cammut token scopes` or in the console |
| Library status shows degraded | Verify `CAMMUT_TEI_URL` and `CAMMUT_RERANK_URL` reachability in **Servers, Hosted Services** |
| Console disabled at startup | `vault.key` missing or unreadable by uid `65532` |
| Recall stays full-text only | `CAMMUT_TEI_URL` is unset or unreachable; check logs for TEI probe errors |
| Hooks print nothing | Hooks fail open; run `node ~/.claude/scripts/shared-memory/sm.mjs status` |
