import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const BRIDGE = path.join(HERE, 'agy-llm-bridge.py');
const PY = process.env.SM_PYTHON || 'python';

function makeFakeAgy(dir) {
  const isWin = process.platform === 'win32';
  const pyStub = path.join(dir, 'fake_agy.py');
  fs.writeFileSync(pyStub, `
import json, sys
args = sys.argv[1:]
if args and args[0] == 'models':
    print('Fetching available models...')
    print('gemini-3.8-flash-low\\tGemini 3.8 Flash (Low)')
    print('gemini-3.8-flash-medium\\tGemini 3.8 Flash (Medium)')
    print('gemini-4-hydrogen-medium\\tGemini 4 Hydrogen (Medium)')
    sys.exit(0)
model = ''
schema_path = None
prompt = ''
i = 0
while i < len(args):
    a = args[i]
    if a == '--model':
        model = args[i+1]; i += 2
    elif a == '--json-schema':
        schema_path = args[i+1]; i += 2
    elif a.startswith('-p='):
        prompt = a[3:]; i += 1
    else:
        i += 1
if schema_path:
    out = {
        'status': 'SUCCESS',
        'response': 'ignored',
        'structured_output': {'facts': ['Quokka uses Marigold'], 'model_seen': model},
        'usage': {'input_tokens': 12, 'output_tokens': 7, 'total_tokens': 19},
    }
elif 'valid JSON object only' in prompt or 'return json' in prompt:
    out = {
        'status': 'SUCCESS',
        'response': '\`\`\`json\\n{"ok": true, "model": "' + model + '"}\\n\`\`\`',
        'usage': {'input_tokens': 10, 'output_tokens': 5, 'total_tokens': 15},
    }
else:
    out = {
        'status': 'SUCCESS',
        'response': 'hello from ' + model,
        'usage': {'input_tokens': 8, 'output_tokens': 4, 'total_tokens': 12},
    }
print(json.dumps(out))
`, 'utf8');
  return `"${PY}" -X utf8 -B "${pyStub}"`;
}

async function waitHealth(base) {
  for (let i = 0; i < 40; i++) {
    try {
      const r = await fetch(base + '/healthz');
      if (r.status === 200) return r.json();
    } catch {}
    await new Promise(r => setTimeout(r, 100));
  }
  throw new Error('bridge did not become healthy');
}

test('agy-llm-bridge serves /healthz, auth, /v1/models, plain chat, json_object, and json_schema', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'agy-bridge-'));
  const token = 'agy-test-token-12345678';
  const tokenFile = path.join(tmp, 'tok.txt');
  fs.writeFileSync(tokenFile, token, 'utf8');
  const fakeAgy = makeFakeAgy(tmp);
  const port = 19800 + Math.floor(Math.random() * 500);
  const base = `http://127.0.0.1:${port}`;
  const proc = spawn(PY, ['-X', 'utf8', '-B', BRIDGE, '--host', '127.0.0.1', '--port', String(port),
    '--agy-bin', fakeAgy, '--default-model', 'gemini-3.8-flash-medium', '--token-file', tokenFile], {
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  try {
    const h = await waitHealth(base);
    assert.equal(h.ok, true);
    assert.equal(h.default_model, 'gemini-3.8-flash-medium');

    // Unauthorized request rejected
    const unauth = await fetch(base + '/v1/models');
    assert.equal(unauth.status, 401);

    // Authorized /v1/models
    const hdr = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' };
    const mods = await (await fetch(base + '/v1/models', { headers: hdr })).json();
    assert.ok(mods.data.some(m => m.id === 'gemini-3.8-flash-medium'));

    // Plain chat completion
    const plain = await (await fetch(base + '/v1/chat/completions', {
      method: 'POST', headers: hdr,
      body: JSON.stringify({ model: 'gemini-3.8-flash-low', messages: [{ role: 'user', content: 'hi' }] }),
    })).json();
    assert.equal(plain.choices[0].message.content, 'hello from gemini-3.8-flash-low');
    assert.equal(plain.usage.total_tokens, 12);

    // json_object strips markdown fences
    const jobj = await (await fetch(base + '/v1/chat/completions', {
      method: 'POST', headers: hdr,
      body: JSON.stringify({
        model: 'agy/gemini-3.8-flash-medium',
        messages: [{ role: 'user', content: 'return json' }],
        response_format: { type: 'json_object' },
      }),
    })).json();
    assert.deepEqual(JSON.parse(jobj.choices[0].message.content), { ok: true, model: 'gemini-3.8-flash-medium' });

    // json_schema uses --json-schema structured_output
    const jsch = await (await fetch(base + '/v1/chat/completions', {
      method: 'POST', headers: hdr,
      body: JSON.stringify({
        model: 'gemini-3.8-flash-medium',
        messages: [{ role: 'user', content: 'extract facts' }],
        response_format: {
          type: 'json_schema',
          json_schema: { name: 'facts', schema: { type: 'object', properties: { facts: { type: 'array' } } } },
        },
      }),
    })).json();
    assert.deepEqual(JSON.parse(jsch.choices[0].message.content), {
      facts: ['Quokka uses Marigold'],
      model_seen: 'gemini-3.8-flash-medium',
    });
  } finally {
    proc.kill();
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test('agy-llm-bridge fails over to --fallback-base-url when agy exits with location error', async () => {
  const http = await import('node:http');
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'agy-bridge-fb-'));
  const token = 'agy-test-token-fb';
  const tokenFile = path.join(tmp, 'tok.txt');
  const fbKeyFile = path.join(tmp, 'fb.txt');
  fs.writeFileSync(tokenFile, token, 'utf8');
  fs.writeFileSync(fbKeyFile, 'fb-secret-key', 'utf8');

  const brokenStub = path.join(tmp, 'broken_agy.py');
  fs.writeFileSync(brokenStub, `import sys\nsys.stderr.write("error: Eligibility check failed: not available in your location.\\n")\nsys.exit(1)\n`, 'utf8');
  const brokenAgy = `"${PY}" -X utf8 -B "${brokenStub}"`;

  let seenAuth = '';
  let seenModel = '';
  const fbSrv = http.createServer((req, res) => {
    seenAuth = req.headers.authorization || '';
    let raw = '';
    req.on('data', c => { raw += c; });
    req.on('end', () => {
      const body = JSON.parse(raw);
      seenModel = body.model;
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({
        id: 'chatcmpl-fb1',
        object: 'chat.completion',
        created: 1700000000,
        model: body.model,
        choices: [{ index: 0, message: { role: 'assistant', content: '{"recovered":true}' }, finish_reason: 'stop' }],
        usage: { prompt_tokens: 5, completion_tokens: 4, total_tokens: 9 },
      }));
    });
  });
  await new Promise(r => fbSrv.listen(0, '127.0.0.1', r));
  const fbPort = fbSrv.address().port;
  const port = 20350 + Math.floor(Math.random() * 400);
  const base = `http://127.0.0.1:${port}`;
  const proc = spawn(PY, ['-X', 'utf8', '-B', BRIDGE, '--host', '127.0.0.1', '--port', String(port),
    '--agy-bin', brokenAgy, '--token-file', tokenFile,
    '--fallback-base-url', `http://127.0.0.1:${fbPort}/v1`, '--fallback-key-file', fbKeyFile,
    '--fallback-model', 'claude-haiku-5-5'], { stdio: ['ignore', 'pipe', 'pipe'] });
  try {
    const h = await waitHealth(base);
    assert.equal(h.ok, true);
    assert.equal(h.fallback_configured, true);
    const hdr = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' };
    const r = await fetch(base + '/v1/chat/completions', {
      method: 'POST', headers: hdr,
      body: JSON.stringify({ messages: [{ role: 'user', content: 'ping' }], response_format: { type: 'json_object' } }),
    });
    assert.equal(r.status, 200);
    const j = await r.json();
    assert.deepEqual(JSON.parse(j.choices[0].message.content), { recovered: true });
    assert.equal(seenAuth, 'Bearer fb-secret-key');
    assert.equal(seenModel, 'claude-haiku-5-5');
    const h2 = await (await fetch(base + '/healthz')).json();
    assert.equal(h2.unrecovered_llm_error, false);
  } finally {
    proc.kill();
    fbSrv.close();
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});
