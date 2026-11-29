#!/usr/bin/env node
// Proves, from usage rows, that Hindsight really calls the model a Cammut role says it calls, and that swapping the role's
// chain changes the provider with no change to Hindsight. It prints names, counts and booleans only: never a fact, a prompt
// or a key.
//
//   --plan                      print the procedure and the Hindsight environment block (read-only, no network)
//   --verify [--expect P/M]     canary on a scratch bank: retain, recall, reflect, then compare the usage rows
//   --swap-proof P/M            the same canary, after you changed the chain; passes only if P/M served it
//   --cycle-report              reads the journal: were the last three passing runs A, B, A?
//   --journal FILE              where runs are recorded (default ./llm-swap-journal.json)
//   --no-reflect                skip the reflect leg (the reflect endpoint path is UNVERIFIED)
//   --allow-traffic             run although other Hindsight calls were seen in the quiet window (the proof is weaker)
//
// Environment: SHARED_MEMORY_HINDSIGHT_API_KEY (Hindsight), CAMMUT_LLM_USAGE_TOKEN (a Cammut token with scope llm/usage),
// SM_CAMMUT_URL (default http://127.0.0.1:7421), SM_HS_URL (default http://127.0.0.1:8888).
//
// Correlation: Cammut's usage rows carry a monotonic id, the role, the provider and model, the route revision and whether
// usage was reported, but not who asked. The proof therefore relies on isolation: ingestion is paused, a quiet window shows
// no other Hindsight traffic, and only rows with an id above the baseline are read. Sentinel facts (stored, then recalled)
// show the calls produced a result, so a higher call count alone never passes.
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { hs as defaultHs, makeClient } from './hs-client.mjs';

export const ROLES = { retain: 'hindsight-retain', reflect: 'hindsight-reflect', consolidate: 'hindsight-consolidate' };
const HINDSIGHT_ROLES = Object.values(ROLES);
const ok = (r) => r && r.status >= 200 && r.status < 300;
const target = (row) => `${row.provider}/${row.model}`;
const bankPath = (b) => `/v1/default/banks/${encodeURIComponent(b)}`;

export const defaultCm = (method, p, body, ms) => makeClient({ urlEnv: 'SM_CAMMUT_URL', urlDefault: 'http://127.0.0.1:7421', keyEnv: 'CAMMUT_LLM_USAGE_TOKEN' })(method, p, body, ms);

// The row with the highest id (ids only grow).
export function newestRow(rows) {
  let best = null;
  for (const r of rows || []) if (best === null || r.id > best.id) best = r;
  return best;
}

const maxId = (doc) => (newestRow(doc?.rows)?.id ?? 0);

// What happened between two usage documents: rows with an id above the baseline, grouped by role.
export function diffUsage(before, after) {
  const floor = maxId(before);
  const out = {};
  for (const r of after?.rows || []) {
    if (r.id <= floor) continue;
    const g = (out[r.role] ||= { calls: 0, ok: 0, failed: 0, targets: new Set(), okTargets: new Set(), routeRevs: new Set(), usageComplete: true, tokensIn: 0, tokensOut: 0, newest: null });
    g.calls++;
    if (r.ok) { g.ok++; g.okTargets.add(target(r)); } else g.failed++;
    g.targets.add(target(r));
    g.routeRevs.add(r.route_rev);
    if (r.tokens_in === null || r.tokens_in === undefined) g.usageComplete = false; else { g.tokensIn += r.tokens_in; g.tokensOut += r.tokens_out || 0; }
    if (!g.newest || r.id > g.newest.id) g.newest = r;
  }
  return out;
}

// One leg (retain or reflect): did the expected target serve it, and only it?
export function judgeLeg(group, expect) {
  if (!group || group.ok === 0) return { pass: false, why: 'no successful call was recorded for this role' };
  const others = [...group.okTargets].filter((t) => t !== expect);
  if (!group.okTargets.has(expect)) return { pass: false, why: `served by ${[...group.okTargets].join(', ')}, not ${expect}` };
  if (others.length) return { pass: false, why: `also served by ${others.join(', ')}` };
  return { pass: true, why: 'served by the expected target' };
}

const pendingOps = (j) => {
  const list = Array.isArray(j) ? j : j?.operations ?? j?.items ?? [];
  return list.filter((o) => ['pending', 'queued', 'processing', 'running', 'in_progress'].includes(String(o?.status || '').toLowerCase())).length;
};

const syntheticText = (sentinel) => {
  const s = [
    `Marta Kowal calibrates the Orchid-${sentinel} spectrometer every Thursday at the Zeta laboratory.`,
    'The calibration log is reviewed by Henrik Dahl on Friday mornings and filed in the quality binder.',
    `If the Orchid-${sentinel} drift exceeds two percent, Marta Kowal opens a maintenance ticket with the vendor.`,
  ];
  let t = s.join(' ');
  for (let i = 0; t.length < 1200; i++) t += ` Follow-up ${i + 1}: the Zeta laboratory confirmed the Orchid-${sentinel} schedule is unchanged.`;
  return t.slice(0, 1200);
};

export function plan() {
  return [
    'LLM swap check: procedure (read-only; nothing here touches production)',
    '1. Pause ingestion on the PC (setx SHARED_MEMORY_BYPASS 1) and wait until GET /operations on Hindsight shows nothing pending.',
    '2. Hindsight environment (compose.4gb.yaml, hindsight service; back the file up first and inventory every HINDSIGHT_API_*LLM* variable):',
    '     HINDSIGHT_API_LLM_PROVIDER: openai',
    '     HINDSIGHT_API_LLM_BASE_URL: http://<llm bridge gateway>:7423/v1/llm',
    '     HINDSIGHT_API_LLM_MODEL: role:hindsight-retain',
    '     HINDSIGHT_API_LLM_API_KEY: ${HINDSIGHT_LLM_TOKEN}      # a Cammut token with llm/role/hindsight-retain, -reflect, -consolidate',
    '     HINDSIGHT_API_LLM_MAX_RETRIES: "0"                      # Cammut owns transport retries',
    '3. node adapters/tools/llm-swap-check.mjs --verify                      (expects the first entry of the hindsight-retain chain)',
    '4. cammut llm role set -role hindsight-retain -chain <provider/model B>,gc/minimax-m2.7   (B must have passed `cammut llm qualify`)',
    '5. node adapters/tools/llm-swap-check.mjs --swap-proof <provider/model B>',
    '6. cammut llm role set -role hindsight-retain -chain gc/minimax-m2.7  then  --swap-proof gc/minimax-m2.7   (A, B, A)',
    '7. node adapters/tools/llm-swap-check.mjs --cycle-report   then resume ingestion (setx SHARED_MEMORY_BYPASS "").',
    'Environment: SHARED_MEMORY_HINDSIGHT_API_KEY, CAMMUT_LLM_USAGE_TOKEN (scope llm/usage), SM_CAMMUT_URL, SM_HS_URL.',
  ];
}

function readJournal(file) {
  try { const j = JSON.parse(fs.readFileSync(file, 'utf8')); return Array.isArray(j) ? j : []; } catch { return []; }
}

export function cycleReport(journal) {
  const passing = journal.filter((e) => e.pass);
  const last = passing.slice(-3).map((e) => e.target);
  if (last.length < 3) return { proven: false, why: `need three passing runs, have ${passing.length}`, last };
  const [a, b, c] = last;
  if (a === b || b === c || a !== c) return { proven: false, why: `the last three passing runs were ${last.join(' -> ')}, not A -> B -> A`, last };
  return { proven: true, why: `${a} -> ${b} -> ${c}`, last };
}

const sleepReal = (ms) => new Promise((r) => setTimeout(r, ms));

export async function canary({ hs = defaultHs, cm = defaultCm, say = console.log, expect, doReflect = true, allowTraffic = false, quietMs = 3000, waitOpsMs = 90000, sleep = sleepReal, journal = null, now = () => Date.now() } = {}) {
  const res = { pass: false, retain: null, reflect: null, recall: false, bank: null, notes: [] };
  const base = await cm('GET', '/v1/llm/usage?limit=50&days=1');
  if (!ok(base)) { say(`cannot read Cammut usage (status ${base.status}); needs a token with scope llm/usage`); return res; }
  const chains = base.json?.chains || {};
  const want = expect || (chains[ROLES.retain] || [])[0];
  if (!want) { say(`no expected target: the role ${ROLES.retain} has no chain; pass --expect provider/model`); return res; }
  if (expect && chains[ROLES.retain] && chains[ROLES.retain][0] !== expect) {
    say(`the first entry of ${ROLES.retain} is ${chains[ROLES.retain][0]}, not ${expect}: change it first (cammut llm role set), this check never changes routing`);
    return res;
  }
  res.target = want;
  say(`expected target for ${ROLES.retain}: ${want} (route revision ${base.json?.route_rev ?? '?'})`);
  // quiet window: other Hindsight traffic would make the rows ambiguous
  await sleep(quietMs);
  const quiet = await cm('GET', '/v1/llm/usage?limit=50&days=1');
  const noise = Object.entries(diffUsage(base.json, quiet.json)).filter(([role]) => HINDSIGHT_ROLES.includes(role));
  if (noise.length && !allowTraffic) { say(`other Hindsight traffic during the quiet window (${noise.map(([r, g]) => `${r}:${g.calls}`).join(', ')}): pause ingestion, or pass --allow-traffic (weaker proof)`); return res; }
  if (noise.length) res.notes.push('proof weakened: other traffic was present');
  const baseline = quiet.ok === false || !quiet.json ? base.json : quiet.json;

  const sentinel = crypto.randomBytes(3).toString('hex');
  const bank = `llm-swap-${Math.floor(now() / 1000)}-${crypto.randomBytes(2).toString('hex')}`;
  res.bank = bank;
  try {
    say(`scratch bank: ${bank}`);
    const created = await hs('PUT', bankPath(bank), {});
    say(`create_bank status=${created.status}`);
    if (!ok(created)) return res;
    const retain = await hs('POST', `${bankPath(bank)}/memories`, { async: false, items: [{ content: syntheticText(sentinel), document_id: 'llm-swap-check' }] }, 300000);
    say(`retain status=${retain.status}`);
    const recall = await hs('POST', `${bankPath(bank)}/memories/recall`, { query: 'Who calibrates the Orchid spectrometer and when?' }, 120000);
    const texts = (recall.json?.results || []).map((r) => String(r?.text || '').toLowerCase());
    res.recall = ok(recall) && texts.some((t) => t.includes('kowal') || t.includes(sentinel));
    say(`recall status=${recall.status} results=${texts.length} sentinel_found=${res.recall}`);
    let reflectOk = null;
    if (doReflect) {
      const reflect = await hs('POST', `${bankPath(bank)}/reflect`, { query: 'Who calibrates the Orchid spectrometer, and what happens when it drifts?' }, 300000);
      const answer = reflect.json?.text ?? reflect.json?.answer ?? reflect.json?.response ?? '';
      reflectOk = ok(reflect) && String(answer).length > 0;
      say(`reflect status=${reflect.status} answer_chars=${String(answer).length}${reflect.status === 404 || reflect.status === 405 ? ' (the reflect path is UNVERIFIED for this Hindsight version)' : ''}`);
    }
    res.retainStatus = retain.status;
    res.reflectOk = reflectOk;
  } finally {
    // delete only after the scratch bank's own operations ended, also on failure paths
    let waited = 0;
    for (; waited <= waitOpsMs; waited += 3000) {
      const ops = await hs('GET', `${bankPath(bank)}/operations`);
      if (!ok(ops) || pendingOps(ops.json) === 0) break;
      await sleep(3000);
    }
    const del = await hs('DELETE', bankPath(bank));
    say(ok(del) ? `scratch bank deleted (status=${del.status})` : `WARNING: scratch bank ${bank} NOT deleted (status=${del.status}); delete it by hand`);
    if (waited > waitOpsMs) res.notes.push('operations were still pending when the bank was deleted');
  }

  // let the gateway write its last rows, then compare
  await sleep(500);
  const after = await cm('GET', '/v1/llm/usage?limit=100&days=1');
  const d = diffUsage(baseline, after.json);
  const retainLeg = judgeLeg(d[ROLES.retain], want);
  res.retain = retainLeg;
  const g = d[ROLES.retain];
  if (g) say(`retain: calls to role ${ROLES.retain} +${g.calls} (ok ${g.ok}, failed ${g.failed}) · ${[...g.targets].join(', ')} · tokens ${g.usageComplete ? `${g.tokensIn}+${g.tokensOut}` : 'usage not reported by the provider'} · route revision ${[...g.routeRevs].join(',')}`);
  else say(`retain: no usage row for role ${ROLES.retain} appeared (Hindsight did not call the gateway, or used another role)`);
  say(`retain verdict: ${retainLeg.pass ? 'PASS' : 'FAIL'} - ${retainLeg.why}`);
  let reflectLeg = { pass: true, why: 'not run' };
  if (doReflect) {
    const expectReflect = (chains[ROLES.reflect] || [])[0] || want;
    reflectLeg = judgeLeg(d[ROLES.reflect], expectReflect);
    const r = d[ROLES.reflect];
    say(`reflect: ${r ? `calls to role ${ROLES.reflect} +${r.calls} (ok ${r.ok}) · ${[...r.targets].join(', ')}` : `no usage row for role ${ROLES.reflect}`}`);
    say(`reflect verdict: ${reflectLeg.pass ? 'PASS' : 'FAIL'} - ${reflectLeg.why}`);
  }
  res.reflect = reflectLeg;
  const cons = d[ROLES.consolidate];
  if (cons) say(`consolidation also called the gateway: ${cons.calls} call(s) via ${[...cons.targets].join(', ')} (informational)`);
  res.pass = Boolean(retainLeg.pass && res.recall && res.retainStatus === 200 && reflectLeg.pass && (!doReflect || res.reflectOk));
  say(`result: ${res.pass ? 'PASS' : 'FAIL'}${res.notes.length ? ' (' + res.notes.join('; ') + ')' : ''}`);
  if (journal) {
    const all = readJournal(journal);
    all.push({ at: new Date(now()).toISOString(), target: want, route_rev: [...(g?.routeRevs || [])], pass: res.pass });
    fs.writeFileSync(journal, JSON.stringify(all, null, 2));
  }
  return res;
}

const flag = (args, name) => { const i = args.indexOf(name); return i < 0 ? undefined : args[i + 1]; };

export async function main(args, say = console.log) {
  if (args.includes('--plan')) { plan().forEach((l) => say(l)); return 0; }
  const journal = path.resolve(flag(args, '--journal') || 'llm-swap-journal.json');
  if (args.includes('--cycle-report')) {
    const r = cycleReport(readJournal(journal));
    say(r.proven ? `A -> B -> A proven: ${r.why}` : `not proven: ${r.why}`);
    return r.proven ? 0 : 1;
  }
  const mode = args.includes('--verify') ? 'verify' : args.includes('--swap-proof') ? 'swap' : null;
  if (!mode) { say('usage: llm-swap-check.mjs --plan | --verify [--expect P/M] | --swap-proof P/M | --cycle-report [--journal FILE] [--no-reflect] [--allow-traffic]'); return 2; }
  for (const k of ['SHARED_MEMORY_HINDSIGHT_API_KEY', 'CAMMUT_LLM_USAGE_TOKEN']) {
    const have = Boolean(process.env[k]);
    say(`${k}=${have ? 'set' : 'MISSING'}`);
    if (!have) return 2;
  }
  const expect = mode === 'swap' ? flag(args, '--swap-proof') : flag(args, '--expect');
  if (mode === 'swap' && (!expect || !expect.includes('/'))) { say('--swap-proof needs provider/model'); return 2; }
  const r = await canary({ expect, doReflect: !args.includes('--no-reflect'), allowTraffic: args.includes('--allow-traffic'), journal });
  return r.pass ? 0 : 1;
}

if (process.argv[1] && import.meta.url === pathToFileURL(path.resolve(process.argv[1])).href) {
  process.exitCode = await main(process.argv.slice(2));
}
