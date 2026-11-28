# LLM gateway (Cammut 0.4.0): deploy, qualify, repoint Hindsight

Nothing in this file has been run on the VDS. Every step that touches production is yours; the commands are paste-ready, use `<placeholders>` for what only you know, and never contain a key. Read `Verified and UNVERIFIED` first.

## What this adds

One endpoint on the VDS decides which model and which provider serve each job. Hindsight (and later the scribe and the assistant) call a **role** (`role:hindsight-retain`, `role:hindsight-reflect`, `role:hindsight-consolidate`, `role:scribe`, `role:assistant`); the role is an ordered chain of `provider/model`. Changing the chain is `cammut llm role set` or a click on the console's **LLM** page. **Hindsight is not restarted and no compose file changes.**

Providers you can add today: NVIDIA NIM, the Gemini API (OpenAI-compatible endpoint), OpenRouter, Anthropic, and any other OpenAI-compatible or Anthropic-compatible endpoint (base URL, key, model ids). "Merge" and "Radium cloud" are added through the generic **OpenAI-compatible** preset: ask each provider for the API root that precedes `/chat/completions`, whether it takes a bearer key, and the exact model ids. There is no code specific to either. Google Vertex is not supported.

Keys live in the vault with a **purpose** (`llm-provider-key`) and the **one host** you confirmed; a key can never be sent anywhere else, and never as an MCP bearer. Every call is metered: counts, latency, cost where the price is known, and a daily budget reserved **before** the call.

## Verified and UNVERIFIED

| Item | State |
|---|---|
| Gemini OpenAI-compatible base `https://generativelanguage.googleapis.com/v1beta/openai/`, bearer key, `reasoning_effort` values `none/minimal/low/medium/high`, function calling, structured output | verified in Google's documentation, 2026-10-17 |
| A report that `gemini-3.8-flash` rejects `reasoning_effort: minimal` | UNVERIFIED (Google's page does not say so). The preset raises `minimal` to `low` anyway. |
| NVIDIA NIM base `https://integrate.api.nvidia.com/v1`, `POST /v1/chat/completions` | verified in NVIDIA's documentation |
| NIM `GET /v1/models`, the `nvapi-` key prefix, "about 40 requests per minute for the whole free account, not for production", structured-output and tool support per model | UNVERIFIED (community reports; NVIDIA's pages checked give none of it). The default limiter is therefore 30 per minute and 2 at a time, editable per provider. **Run `cammut llm qualify` per model.** |
| OpenRouter chat URL `https://openrouter.ai/api/v1/chat/completions` | verified; the model-list route is UNVERIFIED (add models by hand if Discover finds none) |
| Anthropic `POST /v1/messages`, `anthropic-version: 2023-06-01`, `output_config.format` JSON schema (GA), `tool_choice`, `GET /v1/models` | verified in Anthropic's documentation |
| Hindsight accepts `model: role:...` and a non-`sk-` bearer; a retain base-URL override; its startup LLM verification against the gateway | UNVERIFIED until the canary below passes |
| Hindsight's own retry behaviour (operation retries, worker rescheduling) | UNVERIFIED: read it from `GET /operations` during the canary |
| `rate_limit_429` in qualification | Cammut never provokes a 429 (free-tier quotas are shared); it reports whether one occurred and was handled |

## Stage A: deploy 0.4.0 without touching the memory stack

The gateway starts on the existing loopback listener only. `-llm-listen` is not set yet.

```bash
# on the VDS, as root
mem-backup                                   # fresh encrypted backup first (see deploy/mem-backup.md)
cd /opt/cammut && git fetch && git checkout <the branch you deploy>
docker compose -f deploy/compose.yaml build
docker compose -f deploy/compose.yaml up -d
docker logs --tail 30 cammut-cammut-1        # expect: "cammut listening ... version 0.4.0" and "secret policy backfill done"
```

The log line **secret policy backfill done** lists, by name, the purpose and host list each existing secret received (a bearer used by an upstream becomes `mcp-upstream-bearer` for that upstream's host; a secret named by two purposes is quarantined as `other`, which nothing transmits). Tighten any you dislike: `docker compose -f deploy/compose.yaml run --rm -it cammut admin secret policy NAME -purpose mcp-upstream-bearer -hosts the.host.name` (it asks you to type the secret's name).

Rollback: `image: cammut:0.3.0` (or the tag you ran before). The migration-4 tables stay and do no harm.

## Stage B: add providers (keys at a hidden prompt) and qualify models

The key is typed at a hidden prompt; there is no flag that takes it. You must type the host the key will be sent to.

```bash
# NVIDIA NIM (preset: base URL, 30 requests/min, 2 at a time)
docker compose -f /opt/cammut/deploy/compose.yaml run --rm -it cammut llm provider add -id nvidia-nim -preset nvidia-nim
docker compose -f /opt/cammut/deploy/compose.yaml run --rm -it cammut llm provider discover -id nvidia-nim
docker compose -f /opt/cammut/deploy/compose.yaml run --rm cammut llm model list -provider nvidia-nim | head -50

# a generic endpoint (Merge, Radium cloud, a vLLM, ...)
docker compose -f /opt/cammut/deploy/compose.yaml run --rm -it cammut llm provider add -id merge -preset openai-compatible -url https://<their API root>
docker compose -f /opt/cammut/deploy/compose.yaml run --rm cammut llm model add -provider merge -id <their model id> -enable

# the Gemini API
docker compose -f /opt/cammut/deploy/compose.yaml run --rm -it cammut llm provider add -id gemini -preset gemini
```

Discovered models arrive **disabled** with an **unknown** price (never zero). Enable the ones you want and set prices, or `0 0` for a free tier: `llm model price -provider nvidia-nim -id <model> -in 0 -out 0`. A role with a daily budget reserves at a high ceiling price for a model whose price is unknown, so an unpriced paid model cannot look free.

**Set the General Compute prices before you repoint Hindsight.** The seeded `gc` models have an unknown price, and the seeded Hindsight roles have daily budgets ($3 retain, $2 reflect, $2 consolidate). A call to an unpriced model reserves at a deliberately high ceiling ($10 in / $40 out per million tokens), so the budget runs out after a few dozen calls a day. Take the real prices from your invoice: `llm model price -provider gc -id minimax-m2.7 -in <usd per M in> -out <usd per M out>`. Until a role's head model is priced, `llm role list` budgets are only a rough guard.

**Calls that name a model instead of a role** (a token with `llm/provider/<id>`) are capped by the role called `direct` ($1/day, 2 at a time by default; edit it like any role; its chain stays empty). `*` and `*/*` scopes never grant the LLM routes: give a token `llm/role/<name>` scopes explicitly. The MCP upstream name `llm` is reserved.

Test, then qualify. `qualify` sends fixed synthetic prompts (nothing you wrote), stores only the verdicts, and prints PASS or FAIL per capability: plain chat, `json_schema` (validated against the schema), `json_object`, forced and automatic tool calls with a result round trip, streaming, a long-context echo, and 429 handling.

```bash
docker compose -f /opt/cammut/deploy/compose.yaml run --rm cammut llm test -provider nvidia-nim -model <model id>
docker compose -f /opt/cammut/deploy/compose.yaml run --rm cammut llm qualify -provider nvidia-nim -model <model id>
```

The same buttons exist on the console's **LLM** page (Test call, Qualify). A model qualifies for a Hindsight role only if it passed what the role needs: `hindsight-retain` and `hindsight-consolidate` need plain chat plus `json_schema` or `json_object`; `hindsight-reflect` needs plain chat plus both tool modes. `llm role set` and the console **refuse** a Hindsight chain entry that has not qualified (use `-force` / "Use anyway" only knowingly; it is audited).

CLI limits are per process: `llm test` and `llm qualify` run in their own process, so their per-minute window does not share a counter with the running server (they count against the provider's quota all the same). Provider and model edits made with the CLI take effect in the running server on its next call (the routing revision lives in the database).

Free-tier note: `qualify` sends about a dozen requests (more for tool round trips). Cammut's own limiter keeps them under the provider's configured per-minute limit.

## Stage C: the pinned LLM bridge network (so containers can reach Cammut)

Cammut runs with `network_mode: host`, so a container reaches it through a host address, not loopback. Do **not** renumber the existing memory network. Create a second, pinned bridge and attach only Hindsight to it.

```bash
# pick a subnet that overlaps nothing; look first
ip -4 route; docker network ls -q | xargs docker network inspect --format '{{.Name}} {{range .IPAM.Config}}{{.Subnet}} {{end}}'
LLM_SUBNET=172.31.77.0/24; LLM_GW=172.31.77.1      # change both if the list above shows an overlap
docker network create --driver bridge --subnet "$LLM_SUBNET" --gateway "$LLM_GW" -o com.docker.network.bridge.name=br-cammut-llm cammut-llm
```

In `/opt/shared-memory/deployment/compose.4gb.yaml`, add the network to the `hindsight` service only (back the file up first):

```yaml
services:
  hindsight:
    networks: [memory, cammut-llm]
networks:
  cammut-llm:
    external: true
```

Bind the restricted listener to the bridge address only, and allow exactly that interface, source and port:

```bash
# in deploy/compose.yaml add to the cammut command list:  - -llm-listen   - 172.31.77.1:7423
ufw allow in on br-cammut-llm from 172.31.77.0/24 to 172.31.77.1 port 7423 proto tcp
docker compose -f /opt/cammut/deploy/compose.yaml up -d
docker logs --tail 5 cammut-cammut-1          # "llm listener up" (or "waiting for the address", retried every 30 s: Cammut itself is unaffected)
```

Verify four ways, and again after a reboot:

```bash
docker exec <hindsight container> python -c "import urllib.request as u;print(u.urlopen('http://172.31.77.1:7423/healthz',timeout=3).read())"   # expect ok
docker run --rm alpine wget -qO- -T 3 http://172.31.77.1:7423/healthz            # an unauthorized container: expect it to FAIL
curl -m 3 http://<the VDS public address>:7423/healthz                            # expect it to FAIL
docker exec <hindsight container> python -c "import urllib.request as u;print(u.urlopen('http://172.31.77.1:7423/mcp',timeout=3))"   # expect 404: only /healthz and /v1/llm/ exist there
```

## Stage D: rehearse, snapshot, repoint (ERRATA 6: the order matters)

Do not recreate the production stack before the pieces are proven. This stage changes Hindsight's environment; it never re-ingests facts and never restores an old database over newer data.

1. **Rehearse restoration** on a scratch stack: restore the newest `hindsight-data` backup into a scratch volume, start a scratch Hindsight on another port, recall a fact you know is stored. (`deploy/mem-backup.md`)
2. **Snapshot** the effective configuration, the image ids and the data: `docker compose ... config > /root/private/snapshots/memory-config-$(date -u +%Y%m%dT%H%M%SZ).yaml`, `docker image ls --digests`, a fresh `mem-backup`.
3. **Pause ingestion** on the PC (new shells and agents: `setx SHARED_MEMORY_BYPASS 1`), wait until `GET /operations` on Hindsight shows nothing pending.
4. **Create the token** and put it in `/root/private/shared-memory.env` yourself: `docker compose -f /opt/cammut/deploy/compose.yaml run --rm cammut token create -label hindsight-llm -scopes llm/role/hindsight-retain,llm/role/hindsight-reflect,llm/role/hindsight-consolidate`, stored as `HINDSIGHT_LLM_TOKEN`. It can use those three roles and nothing else: not a direct model, not `llm/usage`.
5. **Repoint first to the UNCHANGED General Compute route.** The three roles ship with `gc/minimax-m2.7`, so Hindsight keeps the model it has now, only the road changes. In `compose.4gb.yaml`, hindsight `environment:` (back it up first; **inventory every `HINDSIGHT_API_*LLM*` variable first**, per-operation overrides win over the global ones):

   ```yaml
   HINDSIGHT_API_LLM_PROVIDER: openai
   HINDSIGHT_API_LLM_BASE_URL: http://172.31.77.1:7423/v1/llm
   HINDSIGHT_API_LLM_MODEL: role:hindsight-retain
   HINDSIGHT_API_LLM_API_KEY: ${HINDSIGHT_LLM_TOKEN:?set the Cammut token}
   HINDSIGHT_API_LLM_MAX_RETRIES: "0"        # Cammut owns transport retries (one owner, at most 4 attempts per call)
   HINDSIGHT_API_LLM_TIMEOUT: "120"          # must stay above Cammut's 110 s total for a non-streaming call
   # per-operation roles (names UNVERIFIED until the canary shows them in the usage rows):
   HINDSIGHT_API_REFLECT_LLM_MODEL: role:hindsight-reflect
   HINDSIGHT_API_CONSOLIDATION_LLM_MODEL: role:hindsight-consolidate
   ```

   Keep `provider: openai` for every operation and bank override (a direct-provider override would bypass the gateway). Leave Hindsight's startup LLM verification **on**: if it rejects the gateway, diagnose it with `cammut llm qualify`, the usage rows and Hindsight's log; do not skip it. Recreate only Hindsight (`up -d --no-deps hindsight`).
6. **Canary**: `node adapters\tools\llm-swap-check.mjs --verify` (needs `SHARED_MEMORY_HINDSIGHT_API_KEY` and a token with `llm/usage`; it makes a scratch bank, runs one synchronous retain and one recall, correlates the usage rows by a unique marker and deletes the scratch bank afterwards).
7. **A, then B, then A again** on a scratch bank: `llm role set -role hindsight-retain -chain nvidia-nim/<qualified model>,gc/minimax-m2.7`, then `node adapters\tools\llm-swap-check.mjs --swap-proof nvidia-nim/<model>`; swap back and prove it again. Only now **resume ingestion** (`setx SHARED_MEMORY_BYPASS ""`).

Reading the proof: a row names the provider and model that served it, the **route revision**, and whether usage was reported. A higher call count alone proves nothing (retries and zero-fact answers raise it); the tool matches by sentinel facts and checks recall and reflect.

## Outage behaviour (what Hindsight sees)

Cammut tries the chain in order; a 429/5xx answer is retried once on the same entry (a `Retry-After` up to 30 s is honoured, a longer one pauses that provider and moves on), then the next entry. A request that was **sent** but never answered is **not** repeated on any provider (it may have been billed), unless the role has `replay` on; Hindsight gets `502 provider_indeterminate`. If every entry fails, Hindsight gets `503 provider_unavailable` with `Retry-After: 30`. Hindsight has three retry layers of its own (synchronous call, extraction validation, background worker rescheduling); `MAX_RETRIES` of 1 means two provider attempts. After an outage, reconcile pending operations in `GET /operations` and do not assume a failed call extracted zero facts.

## Rollback (routing only)

Restore the three environment lines from your backup and `up -d --no-deps hindsight`, or just set the role chains back to `gc/minimax-m2.7` (no restart). Never restore an old database over newer data.

**Legacy provider key (7-day window, decision U30).** Until you finish stage D, the General Compute key is still in `/root/private/shared-memory.env`. Keep it there for at most 7 days after the repoint, then rotate the key at General Compute, store the new one with `llm provider add` (hidden prompt) and remove the reference from the memory env file and compose.

## Console and CLI summary

`cammut llm presets | provider add|list|rm|discover|set | model add|list|enable|disable|price | role set|list|rm | test | qualify | usage`. Console: **LLM** page. Token scopes: `llm/role/<name>`, `llm/provider/<id>`, `llm/usage`, `llm/*`.
