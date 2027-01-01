import assert from 'node:assert/strict';
import { test } from 'node:test';
import { controlEvent, controlRuntime } from '../control-events.mjs';

const transcript = 'synthetic transcript '.repeat(160000);
const message = { role: 'assistant', content: [{ type: 'text', text: transcript }], stopReason: 'stop' };

test('multi-megabyte agent_end is projected without even reading messages', () => {
  const source = { type: 'agent_end', willRetry: false, messages: [message] };
  assert.ok(Buffer.byteLength(JSON.stringify(source)) > 3 << 20);
  Object.defineProperty(source, 'messages', { get() { throw new Error('transcript accessed'); } });
  const wire = JSON.stringify(controlEvent(source));
  assert.equal(wire, '{"type":"agent_end","willRetry":false}');
  assert.ok(Buffer.byteLength(wire) < 64);
  assert.deepEqual(controlEvent({ type: 'agent_end', willRetry: true, messages: [message] }), { type: 'agent_end', willRetry: true });
});

test('only the RPC subscriber sees the projection; unsubscribe and rebind retain authority', () => {
  class Session {
    #listeners = new Set();
    subscribe(listener) { this.#listeners.add(listener); return () => this.#listeners.delete(listener); }
    emit(event) { for (const listener of this.#listeners) listener(event); }
    get count() { return this.#listeners.size; }
  }
  class Runtime {
    #session = new Session();
    get session() { return this.#session; }
    replace() { this.#session = new Session(); }
  }
  const runtime = new Runtime(), view = controlRuntime(runtime);
  const durable = [], wire = [];
  runtime.session.subscribe(event => durable.push(event));
  const unsubscribe = view.session.subscribe(event => wire.push(event));
  const source = { type: 'agent_end', willRetry: false, messages: [message] };
  runtime.session.emit(source);
  runtime.session.emit({ type: 'agent_settled' });
  assert.equal(durable[0], source);
  assert.equal(durable[0].messages[0].content[0].text, transcript);
  assert.deepEqual(wire, [{ type: 'agent_end', willRetry: false }, { type: 'agent_settled' }]);
  unsubscribe();
  assert.equal(runtime.session.count, 1);
  const old = view.session;
  view.replace();
  assert.notEqual(view.session, old);
  view.session.subscribe(event => wire.push(event));
  runtime.session.emit({ type: 'agent_settled' });
  assert.equal(wire.length, 3);
});

test('transcript-heavy activity has explicit compact projections without mutating source', () => {
  const sources = [
    { type: 'message_start', message }, { type: 'message_end', message },
    { type: 'turn_end', message, toolResults: [message] },
    { type: 'entry_appended', entry: { type: 'message', message } },
    { type: 'tool_execution_start', toolCallId: 'call', toolName: 'bash', args: { command: transcript } },
    { type: 'tool_execution_update', toolCallId: 'call', toolName: 'bash', partialResult: message },
    { type: 'tool_execution_end', toolCallId: 'call', toolName: 'bash', result: message, isError: true },
    { type: 'queue_update', steering: [transcript], followUp: [] },
    { type: 'bash_execution_update', delta: transcript },
    { type: 'compaction_end', reason: 'manual', result: { summary: transcript }, aborted: false, willRetry: false },
    { type: 'message_update', message, assistantMessageEvent: { type: 'text_delta', delta: transcript, partial: message } },
  ];
  for (const source of sources) {
    const before = JSON.stringify(source);
    const projected = controlEvent(source);
    assert.equal(projected.type, source.type);
    assert.ok(Buffer.byteLength(JSON.stringify(projected)) < 256, source.type);
    assert.equal(JSON.stringify(source), before);
  }
});

test('outcome evidence, retry and unknown required fields are not truncated', () => {
  const end = { type: 'message_end', message: { ...message, stopReason: 'error', errorMessage: 'Omnigrex subscription_auth', omnigrexProviderGeneration: 'generation' } };
  assert.deepEqual(controlEvent(end).message, { role: 'assistant', stopReason: 'error', errorMessage: 'Omnigrex subscription_auth', omnigrexProviderGeneration: 'generation', omnigrexProviderDiagnostic: undefined });
  for (const source of [
    { type: 'agent_settled' },
    { type: 'auto_retry_start', attempt: 1, maxAttempts: 2, delayMs: 10, errorMessage: 'temporary' },
    { type: 'auto_retry_end', success: false, attempt: 1, finalError: 'Retry cancelled' },
    { type: 'future_required_event', required: transcript },
  ]) assert.equal(controlEvent(source), source);
  assert.throws(() => controlEvent({ type: 'message_end', message: null }));
});

test('compaction failures and rejected-request starts cannot leak provider text', () => {
  const secret = 'synthetic-provider-secret';
  const start = controlEvent({ type: 'message_start', message: { role: 'assistant', stopReason: 'error', errorMessage: secret } });
  assert.deepEqual(start, { type: 'message_start', message: { role: 'assistant' } });
  const end = controlEvent({ type: 'compaction_end', reason: 'overflow', aborted: false, willRetry: false,
    errorMessage: `Context overflow recovery failed: ${secret}`, result: { summary: secret } });
  assert.deepEqual(end, { type: 'compaction_end', reason: 'overflow', aborted: false, willRetry: false, errorMessage: 'Omnigrex compaction_failed' });
  assert.equal(JSON.stringify(end).includes(secret), false);
});

test('request observations have a closed projection, including hostile metadata', () => {
  let reads = 0;
  const event = { type: 'omnigrex_provider_request_failed',
    get failureClass() { return reads++ === 0 ? 'subscription_temporary' : 'SENTINEL'; },
    diagnostic: { stage: 'provider_http', http_status: 502, code: 'SENTINEL', message: transcript },
    error: transcript, headers: { authorization: 'SENTINEL' } };
  const projected = controlEvent(event);
  assert.equal(projected.failureClass, 'subscription_temporary');
  assert.equal(projected.diagnostic.http_status, 502);
  assert.equal(projected.diagnostic.code, 'unknown');
  assert.ok(Buffer.byteLength(JSON.stringify(projected)) < 512);
  assert.ok(!JSON.stringify(projected).includes('SENTINEL'));
  assert.equal(controlEvent({ type: event.type, failureClass: 'SENTINEL', diagnostic: new Proxy({}, { get() { throw Error('SENTINEL'); } }) }).diagnostic.stage, 'unknown');
});

test('owned request subscriptions are isolated across rebinds and unsubscribe with the Session view', () => {
  const source = () => {
    const listeners = new Set();
    return { session: { subscribe() { return () => {}; } },
      services: { subscribeProviderFailures(listener) { listeners.add(listener); return () => listeners.delete(listener); } },
      emit() { for (const listener of listeners) listener({ type: 'omnigrex_provider_request_failed', failureClass: 'subscription_temporary', diagnostic: { stage: 'credential' } }); },
      get count() { return listeners.size; } };
  };
  const first = source(), second = source();
  const runtime = { session: first.session, services: first.services };
  const view = controlRuntime(runtime), old = view.session;
  const wire = [], replacement = [], late = [];
  const unsubscribe = old.subscribe(event => wire.push(event));
  runtime.session = second.session;
  runtime.services = second.services;
  const unsubscribeNew = view.session.subscribe(event => replacement.push(event));
  const unsubscribeOld = old.subscribe(event => late.push(event));
  first.emit();
  assert.equal(wire.length, 1);
  assert.equal(late.length, 1);
  assert.equal(replacement.length, 0);
  second.emit();
  assert.equal(replacement.length, 1);
  assert.equal(wire.length, 1);
  unsubscribe(); unsubscribeNew(); unsubscribeOld();
  assert.equal(first.count, 0);
  assert.equal(second.count, 0);
});

test('terminal tools preserve only bounded evidence and native duration, never payloads', () => {
  for (const name of ['read', 'edit', 'write', 'bash', 'grep', 'find', 'ls', 'omnigrex_get_work_item']) {
    const source = { type: 'tool_execution_end', toolName: name, toolCallId: 'call_1', isError: true, durationMs: 1.25,
      args: 'SENTINEL_SECRET', result: 'SENTINEL_SECRET', details: 'SENTINEL_SECRET' };
    const wire = controlEvent(source, ['get_work_item']);
    assert.equal(wire.toolName, name); assert.equal(wire.durationMs, 1.25); assert.equal(wire.isError, true);
    assert.ok(!JSON.stringify(wire).includes('SENTINEL_SECRET'));
  }
  for (const durationMs of [undefined, null, -1, NaN, Infinity, '1', {}, 86400001]) {
    const wire = controlEvent({ type: 'tool_execution_end', toolName: 'read', isError: false, durationMs });
    assert.equal(wire.durationMs, undefined);
  }
  const hostile = controlEvent({ type: 'tool_execution_end', toolName: 'SENTINEL_SECRET'.repeat(1000),
    toolCallId: 'SENTINEL_SECRET'.repeat(1000), parentToolCallId: {}, isError: 'SENTINEL_SECRET', durationMs: 0 });
  assert.equal(hostile.toolName, undefined); assert.equal(hostile.toolCallId, undefined);
  assert.equal(hostile.isError, undefined); assert.equal(hostile.durationMs, 0);
  assert.equal(controlEvent({ type: 'tool_execution_start', durationMs: 10 }).durationMs, undefined);
  assert.equal(controlEvent({ type: 'tool_execution_end', toolName: 'omnigrex_unregistered' }, ['get_work_item']).toolName, undefined);
});

test('entry_appended never reads transcript payloads emitted by session_start', () => {
  const event = { type: 'entry_appended' };
  Object.defineProperty(event, 'entry', { get() { throw new Error('transcript read'); } });
  assert.deepEqual(controlEvent(event), { type: 'entry_appended' });
});

test('usage of finished model calls has numbers and the model only, and is told once', () => {
  const usage = { input: 1, output: 2, cacheRead: 3, cacheWrite: 'SENTINEL_SECRET', cost: { total: 0.5, input: 'SENTINEL_SECRET' }, details: 'SENTINEL_SECRET' };
  const message = { role: 'assistant', provider: 'openai', model: 'gpt', stopReason: 'stop', content: 'SENTINEL_SECRET', usage };
  const told = (event, model) => controlEvent(event, [], model).usage;
  const { call, ...finished } = told({ type: 'message_end', message });
  assert.match(call, /^[0-9a-f-]{36}$/);
  assert.deepEqual(finished, { model: 'openai/gpt', input: 1, output: 2, cacheRead: 3, cacheWrite: undefined, cost: 0.5, startedAt: undefined, durationMs: undefined });
  const compaction = { type: 'compaction_end', reason: 'threshold', result: { summary: 'SENTINEL_SECRET', usage } };
  const { call: summary, ...summarized } = told(compaction, { provider: 'openai', id: 'small', name: 'SENTINEL_SECRET' });
  assert.notEqual(summary, call);
  assert.deepEqual(summarized, { model: 'openai/small', input: 1, output: 2, cacheRead: 3, cacheWrite: undefined, cost: 0.5 });
  const zero = { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, cost: { total: 0 } };
  for (const event of [
    { type: 'turn_end', message }, { type: 'agent_end', messages: [message] }, { type: 'message_start', message },
    { type: 'message_end', message: { ...message, usage: zero } }, { type: 'message_end', message: { ...message, usage: undefined } },
    { type: 'message_end', message: { ...message, role: 'toolResult' } }, { type: 'compaction_end', reason: 'threshold', aborted: true },
  ]) assert.ok(!('usage' in controlEvent(event, [], { provider: 'openai', id: 'small' })));
});

test('model call timing uses Pi measurements, not event arrival or message_start', () => {
  const message = { role: 'assistant', provider: 'p', model: 'm', timestamp: 1798175865005,
    durationMs: 1250, usage: { input: 1 }, content: 'SENTINEL_SECRET' };
  const wire = controlEvent({ type: 'message_end', message });
  assert.equal(wire.usage.startedAt, 1798175865005);
  assert.equal(wire.usage.durationMs, 1250);
  assert.ok(!JSON.stringify(wire).includes('SENTINEL_SECRET'));
  for (const value of [undefined, null, -1, NaN, Infinity, '1', {}, 1.5, 9007199254740992]) {
    const usage = controlEvent({ type: 'message_end', message: { ...message, timestamp: value, durationMs: value } }).usage;
    assert.equal(usage.startedAt, undefined);
    assert.equal(usage.durationMs, undefined);
    assert.equal(usage.input, 1);
  }
  assert.equal(controlEvent({ type: 'message_end', message: { ...message, durationMs: 0 } }).usage.durationMs, 0);
  const summary = controlEvent({ type: 'compaction_end', result: { usage: { input: 1 } } }, [], { provider: 'p', id: 'm' });
  assert.equal(summary.usage.startedAt, undefined);
  assert.equal(summary.usage.durationMs, undefined);
});
