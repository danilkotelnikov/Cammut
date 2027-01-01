---
title: Encrypted archive
order: 7
description: Keep complete agent transcripts as age ciphertext that the server cannot decrypt.
---

# Encrypted archive

Cammut can archive complete Claude Code and Codex transcripts strictly as **age ciphertext whose private key never resides on the server**. The gateway validates the `age-encryption.org/v1` header, payload size, and ciphertext SHA-256, records plaintext metadata (agent, project, session ID, byte range, sizes, timestamps), and contains **no identity, no key-encryption key, and no decrypt code**.

Archiving is off until enabled with `{"archive": {"enabled": true}}` in `~/.claude/shared-memory.json`.

## Key model

Hold two keys off the server: a passphrase-protected daily key and a recovery key on offline media. Only the public recipients (`age1...`) live in `~/.claude/shared-memory-recipients.txt`. The server pins the recipient set first seen per project and flags changes in `cammut archive pins` and the console warning banner.

## Tokens

- Upload client token: `archive/put` and `archive/verify` only.
- Read/verify token: `archive/get`, `archive/list`, and `archive/verify` with an explicit expiry.

## Server CLI and quotas

```bash
cammut archive stats
cammut archive verify -sample 50
cammut archive list -project my-project -limit 20
cammut archive pins
cammut archive pins ack -project my-project
```

Defaults: `-archive-max-bytes` 20 GiB, `-archive-min-free` 5 GiB.

## Offsite replica and retention

`deploy/replicate-archive REMOTE:PATH` replicates ciphertext via `rclone` and verifies both sides. The optional two-phase retention sweeper (`sweep.mjs`) moves a local transcript into `.cammut-quarantine` only after proving exact byte coverage, offsite replication, and a recent restore audit, then unlinks 48 hours later once re-verified.

## Rollback

Disable new uploads with `{"archive": {"enabled": false}}`, halt deletion with `retention disable`, and restore quarantined files using `quarantine restore --id ID`.
