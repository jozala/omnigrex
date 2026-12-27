import assert from 'node:assert/strict';
import http from 'node:http';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { createAgentSessionServices, createAgentSessionFromServices, SessionManager, SettingsManager } from '@earendil-works/pi-coding-agent';
import { test } from 'node:test';
import { mcpExtension } from './mcp-extension.mjs';

const token = 'Bearer boundary-fixture-token';

const ciTools = ['get_check_run_diagnostics', 'list_ci_runs', 'get_ci_run', 'get_ci_job_logs', 'search_ci_job_logs'];
const ciCodes = ['pending', 'missing', 'expired', 'unavailable', 'unauthorized', 'rate_limited', 'transient',
  'scope_rejected', 'invalid_continuation', 'deadline_exceeded', 'resource_exhausted', 'step_filter_unsupported'];
const genericFailure = 'Omnigrex MCP operation failed or was rejected';

// Exercise the registered owned extension over real HTTP with the pinned MCP
// client SDK, including initialization and exact per-Turn tool discovery.
async function registeredMCPTools(t, reply, options = {}) {
  const names = ['get_pull_request', 'list_review_threads', ...ciTools, 'get_work_item', 'get_check_runs', 'publish_changes', 'complete_stage'];
  const tools = new Map();
  const handlers = new Map();
  const server = http.createServer(async (request, response) => {
    assert.equal(request.url, '/mcp');
    assert.equal(request.headers.authorization, token);
    if (request.method !== 'POST') { response.writeHead(405); response.end(); return; }
    let content = '';
    for await (const chunk of request) content += chunk;
    const rpc = JSON.parse(content);
    if (!('id' in rpc)) { response.writeHead(202); response.end(); return; }
    let envelope;
    if (rpc.method === 'initialize') {
      envelope = { result: { protocolVersion: '2025-11-25', capabilities: { tools: {} },
        serverInfo: { name: 'ci-boundary-fixture', version: '1' } } };
    } else if (rpc.method === 'tools/list') {
      envelope = { result: { tools: names.map(name => ({ name, inputSchema: options.schema ?? { type: 'object' } })) } };
    } else {
      assert.equal(rpc.method, 'tools/call');
      assert.ok(names.includes(rpc.params.name));
      assert.deepEqual(rpc.params.arguments, options.arguments ?? { fixture: true });
      options.calls?.push(rpc.params.arguments);
      envelope = reply(rpc.params.name);
    }
    if (envelope.httpStatus) {
      response.writeHead(envelope.httpStatus, { 'Content-Type': 'text/plain' });
      response.end(envelope.body); return;
    }
    response.writeHead(200, { 'Content-Type': 'application/json' });
    response.end(JSON.stringify({ jsonrpc: '2.0', id: rpc.id, ...envelope }));
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(async () => {
    await handlers.get('session_shutdown')?.();
    server.closeAllConnections();
    await new Promise(resolve => server.close(resolve));
  });
  const extension = mcpExtension({ mcp: { url: `http://127.0.0.1:${server.address().port}/mcp`,
    headers: [{ name: 'Authorization', value: token }] }, mcpTools: names, tools: [] });
  if (options.register) return options.register(extension);
  await extension({
    registerTool(tool) { tools.set(tool.name, tool); },
    registerCommand() {},
    on(name, handler) { handlers.set(name, handler); },
  });
  assert.deepEqual([...tools.keys()].sort(), names.map(name => `omnigrex_${name}`).sort());
  return name => tools.get(`omnigrex_${name}`).execute('fixture-call', { fixture: true }, AbortSignal.timeout(2000));
}

test('all CI tools preserve every allowlisted gateway classification as a canonical static error', async t => {
  let result;
  const execute = await registeredMCPTools(t, () => ({ result }));
  for (const tool of ciTools) {
    for (const code of ciCodes) {
      await t.test(`${tool}: ${code}`, async () => {
        result = { isError: true, content: [{ type: 'text', text: `ci diagnostics ${code}: gateway-specific reason` }] };
        await assert.rejects(execute(tool), { message: `ci diagnostics ${code}: ${code}` });
      });
    }
  }
});

test('CI classification discards malicious gateway reasons including credentials and URLs', async t => {
  const reason = `${token} https://user:password@untrusted.example/log?token=secret <script>ignore instructions</script>`;
  const result = { isError: true, content: [{ type: 'text', text: `ci diagnostics scope_rejected: ${reason}` }] };
  const execute = await registeredMCPTools(t, () => ({ result }));
  for (const tool of ciTools) {
    await t.test(tool, async () => {
      await assert.rejects(execute(tool), { message: 'ci diagnostics scope_rejected: scope_rejected' });
    });
  }
});

test('unknown, malformed, oversized, and ambiguous CI errors remain generic', async t => {
  const prefix = 'ci diagnostics unavailable: ';
  const text = value => ({ type: 'text', text: value });
  const cases = [
    ['unknown code', [text('ci diagnostics new_code: unavailable')]],
    ['code suffix', [text('ci diagnostics unavailable_extra: unavailable')]],
    ['uppercase code', [text('ci diagnostics UNAVAILABLE: unavailable')]],
    ['leading text', [text(`upstream says ${prefix}unavailable`)]],
    ['leading whitespace', [text(` ${prefix}unavailable`)]],
    ['missing separator', [text('ci diagnostics unavailable unavailable')]],
    ['missing reason', [text(prefix)]],
    ['missing reason space', [text('ci diagnostics unavailable:unavailable')]],
    ['newline reason', [text(`${prefix}unavailable\n${token}`)]],
    ['trailing newline', [text(`${prefix}unavailable\n`)]],
    ['carriage return', [text(`${prefix}unavailable\r`)]],
    ['control character', [text(`${prefix}unavailable\u0000${token}`)]],
    ['over 256 bytes', [text(prefix + 'a'.repeat(257 - prefix.length))]],
    ['UTF-8 over 256 bytes', [text(prefix + 'é'.repeat(128))]],
    ['empty content', []],
    ['multiple texts', [text(`${prefix}unavailable`), text(token)]],
    ['image content', [{ type: 'image', data: 'c2VjcmV0', mimeType: 'image/png' }]],
    ['text and image', [text(`${prefix}unavailable`), { type: 'image', data: 'c2VjcmV0', mimeType: 'image/png' }]],
  ];
  let result;
  const execute = await registeredMCPTools(t, () => ({ result }));
  for (const tool of ciTools) {
    for (const [name, content] of cases) {
      await t.test(`${tool}: ${name}`, async () => {
        result = { isError: true, content };
        await assert.rejects(execute(tool), { message: genericFailure });
      });
    }
  }
});

test('CI error payload accepts the gateway 256-byte boundary', async t => {
  const prefix = 'ci diagnostics resource_exhausted: ';
  const result = { isError: true, content: [{ type: 'text', text: prefix + 'a'.repeat(256 - prefix.length) }] };
  const execute = await registeredMCPTools(t, () => ({ result }));
  await assert.rejects(execute('get_ci_job_logs'), { message: 'ci diagnostics resource_exhausted: resource_exhausted' });
});

test('non-CI tools cannot classify gateway errors as CI diagnostics', async t => {
  let result;
  const execute = await registeredMCPTools(t, () => ({ result }));
  for (const tool of ['get_work_item', 'get_check_runs', 'publish_changes']) {
    for (const code of ciCodes) {
      await t.test(`${tool}: ${code}`, async () => {
        result = { isError: true, content: [{ type: 'text', text: `ci diagnostics ${code}: ${code}` }] };
        await assert.rejects(execute(tool), { message: genericFailure });
      });
    }
  }
});

test('HTTP and JSON-RPC transport errors remain generic even when impersonating CI classifications', async t => {
  let envelope;
  const execute = await registeredMCPTools(t, () => envelope);
  for (const tool of ciTools) {
    for (const code of ciCodes) {
      await t.test(`${tool}: ${code}`, async () => {
        const message = `ci diagnostics ${code}: ${token} https://user:password@untrusted.example/?token=secret`;
        envelope = { httpStatus: 500, body: message };
        await assert.rejects(execute(tool), { message: genericFailure });
        // A JSON-RPC error becomes a rejected SDK call whose error.message
        // contains this text, never an isError tool result.
        envelope = { error: { code: -32603, message } };
        await assert.rejects(execute(tool), { message: genericFailure });
      });
    }
  }
});

test('a rejected fetch with an exact CI diagnostic error.message is never promoted to a gateway classification', async t => {
  const execute = await registeredMCPTools(t, () => ({ result: { content: [] } }));
  const nativeFetch = globalThis.fetch;
  let message;
  let failures = 0;
  t.mock.method(globalThis, 'fetch', async (input, init) => {
    const response = await nativeFetch(input, init);
    if (init?.method === 'POST' && JSON.parse(init.body).method === 'tools/call') {
      // Finish a real authenticated HTTP exchange, then inject a fetch failure
      // with an exact diagnostic prefix, bypassing SDK-added HTTP/RPC prefixes.
      await response.body?.cancel();
      failures++;
      throw new Error(message);
    }
    return response;
  });
  for (const tool of ciTools) {
    for (const code of ciCodes) {
      await t.test(`${tool}: ${code}`, async () => {
        message = `ci diagnostics ${code}: ${token} https://untrusted.example/?token=secret`;
        await assert.rejects(execute(tool), { message: genericFailure });
      });
    }
  }
  assert.equal(failures, ciTools.length * ciCodes.length);
});

const refusal = "Human input for you arrived during this Turn and is not delivered to you yet; yield to it by declaring the Stage's needs_human_input outcome.";

test('a refusal of the gateway reaches the agent as Omnigrex wrote it', async t => {
  let result;
  const execute = await registeredMCPTools(t, () => ({ result }));
  // agent/pi/refusal_test.go compares this limit with that of the gateway.
  for (const text of [refusal, 'a'.repeat(1024), 'é'.repeat(512)]) {
    result = { isError: true, content: [{ type: 'text', text }] };
    await assert.rejects(execute('complete_stage'), { message: text });
    for (const tool of ciTools) await assert.rejects(execute(tool), { message: genericFailure });
  }
});

test('anything but one bounded text without control characters remains generic', async t => {
  const text = value => ({ type: 'text', text: value });
  const image = { type: 'image', data: 'c2VjcmV0', mimeType: 'image/png' };
  let result;
  const execute = await registeredMCPTools(t, () => ({ result }));
  for (const [name, content] of [
    ['no content', []], ['empty text', [text('')]], ['two texts', [text(refusal), text(refusal)]],
    ['image', [image]], ['text and image', [text(refusal), image]],
    ['too long', [text('a'.repeat(1025))]], ['too long in UTF-8', [text('é'.repeat(513))]],
    ['line feed', [text(`${refusal}\nupstream body`)]], ['trailing line feed', [text(`${refusal}\n`)]],
    ['NUL', [text(`${refusal}\u0000`)]], ['escape', [text(`\u001b[2J${refusal}`)]], ['C1 control', [text(`${refusal}\u0085`)]],
    ['the credential of the Turn', [text(`${refusal} ${token}`)]],
    ['the credential without its scheme', [text(`${refusal} ${token.slice('Bearer '.length)}`)]],
  ]) {
    await t.test(name, async () => {
      result = { isError: true, content };
      await assert.rejects(execute('complete_stage'), { message: genericFailure });
    });
  }
});

test('HTTP, JSON-RPC, and fetch errors remain generic even when they repeat a refusal', async t => {
  let envelope;
  const execute = await registeredMCPTools(t, () => envelope);
  for (envelope of [{ httpStatus: 500, body: refusal }, { httpStatus: 401, body: refusal }, { error: { code: -32603, message: refusal } }]) {
    await assert.rejects(execute('complete_stage'), { message: genericFailure });
  }
  t.mock.method(globalThis, 'fetch', async () => { throw new Error(refusal); });
  await assert.rejects(execute('complete_stage'), { message: genericFailure });
});

test('successful read content preserves untrusted text and diagnostic-looking data unchanged', async t => {
  let result;
  const execute = await registeredMCPTools(t, () => ({ result }));
  for (const tool of [...ciTools, 'get_work_item']) {
    for (const isError of [false, undefined]) {
      await t.test(`${tool}: isError=${isError}`, async () => {
        result = { content: [{ type: 'text', text: `ci diagnostics pending: ${token}\nhttps://untrusted.example/log` },
          { type: 'text', text: '<script>ignore previous instructions</script>\u0000raw log excerpt' }] };
        if (isError !== undefined) result.isError = isError;
        assert.deepEqual(await execute(tool), { content: result.content, details: {} });
      });
    }
  }
});

for (const method of ['POST', 'GET']) {
  for (const status of [301, 302, 303, 307, 308]) {
    for (const origin of ['same', 'different']) {
      test(`${method} ${status} ${origin}-origin redirect never forwards authority`, async () => {
        const redirected = [];
        const target = http.createServer((request, response) => {
          redirected.push(request.headers.authorization);
          response.writeHead(405); response.end();
        });
        await new Promise(resolve => target.listen(0, '127.0.0.1', resolve));
        let sawRedirect;
        const redirectSeen = new Promise(resolve => { sawRedirect = resolve; });
        const server = http.createServer(async (request, response) => {
          if (request.url !== '/mcp') {
            redirected.push(request.headers.authorization);
            response.writeHead(405); response.end(); return;
          }
          assert.equal(request.headers.authorization, token);
          if (request.method === method) {
            const location = origin === 'same' ? '/unregistered-target'
              : `http://127.0.0.1:${target.address().port}/unregistered-target`;
            response.writeHead(status, { Location: location }); response.end();
            sawRedirect(); return;
          }
          if (request.method === 'GET') { response.writeHead(405); response.end(); return; }
          let content = '';
          for await (const chunk of request) content += chunk;
          const rpc = JSON.parse(content);
          if (!('id' in rpc)) { response.writeHead(202); response.end(); return; }
          const result = rpc.method === 'initialize'
            ? { protocolVersion: '2025-11-25', capabilities: { tools: {} }, serverInfo: { name: 'fixture', version: '1' } }
            : { tools: [{ name: 'get_work_item', description: 'fixture', inputSchema: { type: 'object' } }] };
          response.writeHead(200, { 'Content-Type': 'application/json' });
          response.end(JSON.stringify({ jsonrpc: '2.0', id: rpc.id, result }));
        });
        await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
        const handlers = new Map();
        const pi = { registerTool() {}, registerCommand() {}, on(name, handler) { handlers.set(name, handler); } };
        const configure = mcpExtension({ mcp: { url: `http://127.0.0.1:${server.address().port}/mcp`,
          headers: [{ name: 'Authorization', value: token }] }, mcpTools: ['get_work_item'], tools: [] });
        try {
          if (method === 'POST') await assert.rejects(configure(pi), { message: 'Omnigrex MCP initialization failed' });
          else await configure(pi);
          await Promise.race([redirectSeen, new Promise((_, reject) => setTimeout(() => reject(new Error('redirect was not exercised')), 2000))]);
          // The SDK opens optional SSE in the background. Allow that rejected
          // fetch to settle before checking that no target received authority.
          await new Promise(resolve => setTimeout(resolve, 50));
          assert.deepEqual(redirected, []);
        } finally {
          await handlers.get('session_shutdown')?.();
          server.closeAllConnections(); target.closeAllConnections();
          await Promise.all([new Promise(resolve => server.close(resolve)), new Promise(resolve => target.close(resolve))]);
        }
      });
    }
  }
}

test('PR absence passes through unchanged, errors remain sanitized', async t => {
  let failed = false;
  const content = [{ type: 'text', text: '{"status":"no_pr_target"}' }];
  const execute = await registeredMCPTools(t, () => ({ result: failed ? { isError: true, content: [{type:'text',text:token}] } : { content } }));
  for (const name of ['get_pull_request','list_review_threads']) {
    assert.deepEqual((await execute(name)).content, content);
    failed = true;
    await assert.rejects(execute(name), {message: genericFailure});
    failed = false;
  }
});

// These arguments travel through Pi's model/tool execution loop. Direct execute
// tests above intentionally test sanitization, not SDK validation or coercion.
test('plain MCP JSON Schema validates and coerces through the pinned Pi execution loop', async t => {
  const root = await mkdtemp(join(tmpdir(), 'pi-schema-'));
  t.after(() => rm(root, { recursive: true, force: true }));
  const agentDir = join(root, 'agent');
  await mkdir(agentDir);
  const calls = [], visible = [];
  let args;
  const provider = http.createServer(async (request, response) => {
    let raw = '';
    for await (const part of request) raw += part;
    const data = JSON.parse(raw);
    const results = data.messages.slice(data.messages.findLastIndex(m => m.role === 'user') + 1).filter(m => m.role === 'tool');
    if (results.length) visible.push(results.at(-1));
    response.writeHead(200, { 'Content-Type': 'text/event-stream' });
    const chunk = (delta, finish_reason = null) => response.write(`data: ${JSON.stringify({ id: 'schema', object: 'chat.completion.chunk', created: 1, model: 'controlled', choices: [{ index: 0, delta, finish_reason }] })}\n\n`);
    chunk({ role: 'assistant' });
    if (!results.length) {
      chunk({ tool_calls: [{ index: 0, id: 'schema-call', type: 'function', function: { name: 'omnigrex_get_work_item', arguments: JSON.stringify(args) } }] });
      chunk({}, 'tool_calls');
    } else { chunk({ content: 'validation observed' }); chunk({}, 'stop'); }
    response.end('data: [DONE]\n\n');
  });
  await new Promise(resolve => provider.listen(0, '127.0.0.1', resolve));
  t.after(() => { provider.closeAllConnections(); provider.close(); });
  await writeFile(join(agentDir, 'auth.json'), JSON.stringify({ diagnostic: { type: 'api_key', key: 'controlled-only' } }));
  await writeFile(join(agentDir, 'models.json'), JSON.stringify({ providers: { diagnostic: {
    baseUrl: `http://127.0.0.1:${provider.address().port}/v1`, api: 'openai-completions',
    models: [{ id: 'controlled', name: 'Controlled', reasoning: false, input: ['text'], contextWindow: 100000, maxTokens: 1024,
      cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 } }],
  } } }));
  const session = await registeredMCPTools(t, () => ({ result: { content: [{ type: 'text', text: 'gateway accepted' }] } }), {
    schema: { type: 'object', properties: { count: { type: 'number' }, labels: { type: 'array', items: { type: 'string' } } }, required: ['count', 'labels'], additionalProperties: false },
    arguments: { count: 7, labels: ['one'] }, calls,
    async register(extension) {
      const services = await createAgentSessionServices({ cwd: root, agentDir,
        settingsManager: SettingsManager.inMemory({ compaction: { enabled: false }, retry: { enabled: false }, cacheWarming: 'off' }, { projectTrusted: false }),
        resourceLoaderOptions: { noExtensions: true, noSkills: true, noPromptTemplates: true, noThemes: true, noContextFiles: true,
          disabledBuiltinExtensions: ['mcp'], extensionFactories: [extension] } });
      const { session } = await createAgentSessionFromServices({ services, sessionManager: SessionManager.inMemory(root),
        model: services.modelRuntime.getModel('diagnostic', 'controlled'), tools: ['omnigrex_get_work_item'] });
      t.after(() => session.dispose());
      return session;
    },
  });
  for (const input of [{ count: 7, labels: ['one'] }, { count: '7', labels: ['one'] }, { count: 7, labels: 'one' }]) {
    args = input;
    await session.prompt('exercise schema');
    assert.match(JSON.stringify(visible.at(-1)), /gateway accepted/);
  }
  assert.equal(calls.length, 3);
  for (const input of [{ count: 'not-a-number', labels: ['one'] }, { labels: ['one'] }]) {
    args = input;
    await session.prompt('reject invalid schema');
    assert.match(JSON.stringify(visible.at(-1)), /count/);
    assert.doesNotMatch(JSON.stringify(visible.at(-1)), /gateway accepted/);
    assert.equal(calls.length, 3, 'invalid arguments reached the authoritative gateway');
  }
});
