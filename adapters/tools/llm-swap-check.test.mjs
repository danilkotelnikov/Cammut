import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { newestRow, diffUsage, judgeLeg, plan, cycleReport, canary, ROLES } from './llm-swap-check.mjs';
import { makeClient } from './hs-client.mjs';
import { fakeServer } from '../test-helpers.mjs';

const row = (id, role, provider, model, over = {}) => ({ id, ts: '2026-10-17T10:00:00Z', role, provider, model, ok: true, route_rev: 5, tokens_in: 10, tokens_out: 4, usage_status: 'complete', ...over });

test('newestRow takes the highest id and diffUsage reads only rows above the baseline, grouped by role', () => {
  assert.equal(newestRow([]), null);
  assert.equal(newestRow([row(3, 'a', 'p', 'm'), row(9, 'a', 'p', 'm'), row(4, 'a', 'p', 'm')]).id, 9);
  const before = { rows: [row(5, ROLES.retain, 'gc', 'minimax')] };
  const after = { rows: [row(9, ROLES.retain, 'nim', 'llama', { tokens_in: null, tokens_out: null }), row(8, ROLES.retain, 'nim', 'llama', { ok: false }), row(7, ROLES.reflect, 'nim', 'llama'), row(5, ROLES.retain, 'gc', 'minimax')] };
  const d = diffUsage(before, after);
  assert.equal(d[ROLES.retain].calls, 2);
  assert.equal(d[ROLES.retain].ok, 1);
  assert.equal(d[ROLES.retain].failed, 1);
  assert.deepEqual([...d[ROLES.retain].okTargets], ['nim/llama']);
  assert.equal(d[ROLES.retain].usageComplete, false, 'a row without token counts is flagged, not counted as zero');
  assert.equal(d[ROLES.reflect].calls, 1);
  assert.equal(Object.keys(diffUsage(after, after)).length, 0, 'nothing new means nothing reported');
});

test('judgeLeg needs the expected target to have served it, and nobody else', () => {
  const g = (ok, targets) => ({ ok, okTargets: new Set(targets) });
  assert.equal(judgeLeg(g(1, ['nim/llama']), 'nim/llama').pass, true);
  assert.equal(judgeLeg(g(0, []), 'nim/llama').pass, false);
  assert.equal(judgeLeg(undefined, 'nim/llama').pass, false);
  assert.match(judgeLeg(g(1, ['gc/minimax']), 'nim/llama').why, /gc\/minimax/);
  assert.match(judgeLeg(g(2, ['nim/llama', 'gc/minimax']), 'nim/llama').why, /also served by gc\/minimax/);
});

test('plan prints the procedure and the environment block without any token, key or address', () => {
  const text = plan().join('\n');
  assert.match(text, /HINDSIGHT_API_LLM_BASE_URL/);
  assert.match(text, /--swap-proof/);
  assert.ok(!/cmt_[0-9a-f]{8,}|sk-[A-Za-z0-9]{8,}|nvapi-[A-Za-z0-9]|\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b/.test(text), 'no secret or address in the plan');
});

test('cycleReport proves only A -> B -> A over passing runs', () => {
  const e = (target, pass = true) => ({ target, pass });
  assert.equal(cycleReport([e('gc/m'), e('nim/l'), e('gc/m')]).proven, true);
  assert.equal(cycleReport([e('gc/m'), e('nim/l'), e('nim/l')]).proven, false);
  assert.equal(cycleReport([e('gc/m'), e('nim/l', false), e('gc/m')]).proven, false, 'a failed run does not count');
  assert.equal(cycleReport([e('gc/m'), e('gc/m'), e('gc/m')]).proven, false);
  assert.equal(cycleReport([]).proven, false);
});

// ---- stand-ins for Hindsight and for Cammut's usage API ----

function world({ chainHead = 'gc/minimax-m2.7', servedBy = chainHead, retainStatus = 200, reflectStatus = 200, recallTexts = ['Marta Kowal calibrates the spectrometer on Thursdays'], pendingBeforeDelete = 2, noiseOnQuiet = false, usageStatus = 200, failed = false } = {}) {
  const st = { rows: [row(1, ROLES.retain, 'gc', 'minimax-m2.7')], nextId: 2, pending: pendingBeforeDelete, order: [], quietReads: 0 };
  const push = (role, ok = true) => { const [p, m] = servedBy.split('/'); st.rows.unshift(row(st.nextId++, role, p, m, { ok, route_rev: 7 })); };
  const cammut = fakeServer((c) => {
    if (c.url.startsWith('/v1/llm/usage')) {
      st.quietReads++;
      if (noiseOnQuiet && st.quietReads === 2) push(ROLES.retain);
      return { status: usageStatus, json: { rows: st.rows, chains: { [ROLES.retain]: [chainHead, 'gc/minimax-m2.7'], [ROLES.reflect]: [chainHead] }, route_rev: 7 } };
    }
    return { status: 404, json: {} };
  });
  const hindsight = fakeServer((c) => {
    st.order.push(`${c.method} ${c.url.replace(/^\/v1\/default\/banks\/[^/]+/, '')}`);
    if (c.method === 'PUT') return { status: 200, json: {} };
    if (c.url.endsWith('/memories') && c.method === 'POST') { push(ROLES.retain, !failed); return { status: retainStatus, json: {} }; }
    if (c.url.endsWith('/memories/recall')) return { status: 200, json: { results: recallTexts.map((text) => ({ text })) } };
    if (c.url.endsWith('/reflect')) { if (reflectStatus === 200) push(ROLES.reflect); return { status: reflectStatus, json: reflectStatus === 200 ? { text: 'Marta Kowal, who opens a ticket with the vendor' } : {} }; }
    if (c.url.endsWith('/operations')) { const n = st.pending; st.pending = Math.max(0, st.pending - 1); return { status: 200, json: { operations: n > 0 ? [{ status: 'processing' }] : [{ status: 'completed' }] } }; }
    if (c.method === 'DELETE') return { status: 200, json: {} };
    return { status: 404, json: {} };
  });
  return { st, cammut, hindsight };
}

const clients = async (w) => {
  const cm = await w.cammut, h = await w.hindsight;
  return {
    cm: makeClient({ urlEnv: 'X_URL', urlDefault: cm.url, keyEnv: 'K', env: { K: 'cmt_test' } }),
    hs: makeClient({ urlEnv: 'Y_URL', urlDefault: h.url, keyEnv: 'K', env: { K: 'hs_test' } }),
    stop: () => { cm.srv.close(); h.srv.close(); },
    cmCalls: cm.calls, hsCalls: h.calls,
  };
};
const run = (c, opts = {}) => { const out = []; return canary({ hs: c.hs, cm: c.cm, say: (l) => out.push(l), sleep: async () => {}, quietMs: 0, ...opts }).then((r) => ({ r, out })); };

test('the canary passes when the expected target served retain and reflect, recall found the sentinel, and the bank is deleted last', async () => {
  const w = world();
  const c = await clients(w);
  const journal = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'lsc-')), 'j.json');
  const { r, out } = await run(c, { journal });
  assert.equal(r.pass, true, out.join('\n'));
  assert.equal(r.target, 'gc/minimax-m2.7', 'the expected target is the first entry of the retain chain');
  const text = out.join('\n');
  assert.match(text, /retain: calls to role hindsight-retain \+1 \(ok 1, failed 0\) · gc\/minimax-m2\.7 · tokens 10\+4 · route revision 7/);
  assert.ok(!/Kowal|Orchid|spectrometer/.test(text), 'no fact text is printed');
  assert.ok(!text.includes('cmt_test') && !text.includes('hs_test'), 'no key is printed');
  const bankCalls = w.st.order;
  assert.equal(bankCalls.at(-1), 'DELETE ', 'the scratch bank is deleted last');
  assert.ok(bankCalls.lastIndexOf('GET /operations') < bankCalls.length - 1, 'only after its operations were checked');
  assert.equal(w.st.pending, 0, 'the bank was not deleted while an operation was still pending');
  assert.equal(JSON.parse(fs.readFileSync(journal, 'utf8')).length, 1);
  c.stop();
});

test('a higher call count is not a pass: a failed call, the wrong provider or an empty recall each fail', async () => {
  for (const [name, opts, why] of [
    ['failed call', { failed: true }, /no successful call/],
    ['wrong provider', { chainHead: 'nvidia-nim/llama', servedBy: 'gc/minimax-m2.7' }, /served by gc\/minimax-m2\.7, not nvidia-nim\/llama/],
  ]) {
    const w = world(opts);
    const c = await clients(w);
    const { r, out } = await run(c);
    assert.equal(r.pass, false, name);
    assert.match(out.join('\n'), why, name);
    assert.equal(w.st.order.at(-1), 'DELETE ', `${name}: the bank is still deleted`);
    c.stop();
  }
  const w = world({ recallTexts: [] });
  const c = await clients(w);
  const { r } = await run(c);
  assert.equal(r.pass, false, 'rows without a recalled sentinel fact do not pass');
  c.stop();
});

test('swap-proof refuses before touching Hindsight when the chain head is not the target you named', async () => {
  const w = world({ chainHead: 'gc/minimax-m2.7' });
  const c = await clients(w);
  const { r, out } = await run(c, { expect: 'nvidia-nim/llama' });
  assert.equal(r.pass, false);
  assert.match(out.join('\n'), /first entry of hindsight-retain is gc\/minimax-m2\.7, not nvidia-nim\/llama/);
  assert.equal(c.hsCalls.length, 0, 'no Hindsight call was made');
  c.stop();
  const w2 = world({ chainHead: 'nvidia-nim/llama', servedBy: 'nvidia-nim/llama' });
  const c2 = await clients(w2);
  const { r: r2, out: out2 } = await run(c2, { expect: 'nvidia-nim/llama' });
  assert.equal(r2.pass, true, out2.join('\n'));
  c2.stop();
});

test('other Hindsight traffic during the quiet window stops the run unless explicitly allowed', async () => {
  const w = world({ noiseOnQuiet: true });
  const c = await clients(w);
  const { r, out } = await run(c);
  assert.equal(r.pass, false);
  assert.match(out.join('\n'), /other Hindsight traffic/);
  assert.equal(c.hsCalls.length, 0);
  c.stop();
  const w2 = world({ noiseOnQuiet: true });
  const c2 = await clients(w2);
  const { r: r2 } = await run(c2, { allowTraffic: true });
  assert.ok(r2.notes.some((n) => /weakened/.test(n)));
  c2.stop();
});

test('an unverified reflect path is reported, and --no-reflect skips only that leg', async () => {
  const w = world({ reflectStatus: 404 });
  const c = await clients(w);
  const { r, out } = await run(c);
  assert.equal(r.pass, false);
  assert.match(out.join('\n'), /reflect path is UNVERIFIED/);
  c.stop();
  const w2 = world({ reflectStatus: 404 });
  const c2 = await clients(w2);
  const { r: r2 } = await run(c2, { doReflect: false });
  assert.equal(r2.pass, true);
  assert.ok(!w2.st.order.some((o) => o.endsWith('/reflect')));
  c2.stop();
});

test('an unreadable usage API ends the run without touching Hindsight', async () => {
  const w = world({ usageStatus: 403 });
  const c = await clients(w);
  const { r, out } = await run(c);
  assert.equal(r.pass, false);
  assert.match(out.join('\n'), /llm\/usage/);
  assert.equal(c.hsCalls.length, 0);
  c.stop();
});
