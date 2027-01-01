import { randomUUID } from 'node:crypto';
import { safeDiagnostic } from './provider-diagnostic.mjs';

const nativeNames = new Set(['read', 'edit', 'write', 'bash', 'grep', 'find', 'ls']);
// Registered wrapper names come from the trusted bootstrap catalog, not model input.
const safeID = value => typeof value === 'string' && /^[a-zA-Z0-9_-]{1,128}$/.test(value) ? value : undefined;

// The usage field of the event that finishes a model call: numbers and the
// model's name, never what was said (decision 0112). The identity is given once,
// so that the orchestrator counts the call once however often it reads the event.
// A call that used nothing, such as a rejected request, has no usage.
function usageOf(provider, model, usage, message = undefined) {
  const number = value => typeof value === 'number' ? value : undefined;
  const tokens = { input: number(usage?.input), output: number(usage?.output),
    cacheRead: number(usage?.cacheRead), cacheWrite: number(usage?.cacheWrite) };
  if (!Object.values(tokens).some(Boolean)) return {};
  // Pi creates the timestamp before the request and times the response stream
  // with a monotonic clock, including first-token wait. Do not time arrival here.
  const milliseconds = (value, maximum) => Number.isSafeInteger(value) && value >= 0 && value <= maximum ? value : undefined;
  return { usage: { call: randomUUID(), model: `${provider}/${model}`, ...tokens, cost: number(usage.cost?.total),
    ...(message ? { startedAt: milliseconds(message.timestamp, 253402300799999),
      durationMs: milliseconds(message.durationMs, Number.MAX_SAFE_INTEGER) } : {}) } };
}

// Pi's public Session subscription is the projection boundary. Only the
// RPC consumer sees this view; persistence, extensions and the agent keep the
// original events. Do not intercept stdout or replace Pi's RPC implementation.
// sessionModel is the model of the Session, which writes its summaries.
export function controlEvent(event, mcpTools = [], sessionModel = undefined) {
  switch (event.type) {
    case 'omnigrex_provider_request_failed': {
      const { diagnostic, failureClass } = event;
      return { type: event.type, diagnostic: safeDiagnostic(diagnostic),
        failureClass: ['subscription_quota', 'subscription_auth', 'subscription_configuration', 'subscription_temporary'].includes(failureClass) ? failureClass : 'provider_failure' };
    }
    case 'agent_end':
      return { type: event.type, willRetry: event.willRetry };
    case 'message_start':
      // Rejected requests can start with an already failed, unsanitized message.
      // Only finalized message_end has crossed pre-persistence sanitization.
      return { type: event.type, message: { role: event.message.role } };
    case 'message_end': {
      const { role, stopReason, errorMessage, omnigrexProviderGeneration, omnigrexProviderDiagnostic } = event.message;
      return { type: event.type, message: { role, stopReason, errorMessage, omnigrexProviderGeneration, omnigrexProviderDiagnostic },
        ...(role === 'assistant' ? usageOf(event.message.provider, event.message.model, event.message.usage, event.message) : {}) };
    }
    case 'message_update': {
      const update = event.assistantMessageEvent;
      // Stock toJsonEvent needs the selected tool identity for toolcall_start.
      // It removes partial before serialization. Other deltas are activity only
      // for Omnigrex, not a second transcript or a source of outcome evidence.
      return { type: event.type, message: { role: event.message.role }, assistantMessageEvent: {
        type: update.type, contentIndex: update.contentIndex,
        ...(update.type === 'toolcall_start' ? { partial: update.partial } : {}),
      } };
    }
    case 'turn_end':
    case 'entry_appended':
    case 'queue_update':
    case 'bash_execution_update':
      return { type: event.type };
    case 'tool_execution_start':
    case 'tool_execution_update':
    case 'tool_execution_end':
      return { type: event.type, toolCallId: safeID(event.toolCallId),
        toolName: nativeNames.has(event.toolName) || mcpTools.some(name => event.toolName === `omnigrex_${name}`) ? event.toolName : undefined,
        parentToolCallId: safeID(event.parentToolCallId),
        isError: typeof event.isError === 'boolean' ? event.isError : undefined,
        ...(event.type === 'tool_execution_end' && typeof event.durationMs === 'number' && Number.isFinite(event.durationMs) && event.durationMs >= 0 && event.durationMs <= 86400000 ? { durationMs: event.durationMs } : {}) };
    case 'compaction_start':
      return { type: event.type, reason: event.reason };
    case 'compaction_end':
      // Summary calls bypass conversational message_end sanitization. Neither
      // summary bodies nor arbitrary provider errors belong on the RPC wire.
      return { type: event.type, reason: event.reason, aborted: event.aborted,
        willRetry: event.willRetry,
        errorMessage: event.errorMessage ? 'Omnigrex compaction_failed' : undefined,
        // Pi exposes neither summary-call timestamps nor durations here; a
        // compaction may contain multiple calls. Keep timing unknown (decision
        // 2027-01-01-store-model-call-timing). Failed summaries have no usage.
        ...usageOf(sessionModel?.provider, sessionModel?.id, event.result?.usage) };
    default:
      // Required lifecycle/retry fields and unknown future events are never
      // silently discarded. The orchestrator's existing 1 MiB bound fails closed.
      return event;
  }
}

// Bind every ordinary method to its real SDK receiver (including private state).
// Cache session views so rebinds follow runtime.session without modifying the
// Session itself. subscribe's unsubscribe handle and synchronous ordering pass
// through unchanged; the agent's separate backpressure subscription is intact.
export function controlRuntime(runtime, mcpTools = []) {
  const sessions = new WeakMap();
  return new Proxy(runtime, {
    get(target, property) {
      if (property === 'session') {
        const session = target.session;
        if (!sessions.has(session)) {
          // Capture this Session's source, not whatever runtime.services might
          // point to after a rebind. Both subscriptions share one lifetime.
          const subscribeFailures = target.services?.subscribeProviderFailures;
          sessions.set(session, new Proxy(session, {
            get(owner, key) {
              if (key === 'subscribe') return listener => {
                const deliver = event => listener(controlEvent(event, mcpTools, owner.model));
                const unsubscribe = owner.subscribe(deliver);
                const unsubscribeFailures = subscribeFailures?.(deliver);
                return () => { unsubscribe(); unsubscribeFailures?.(); };
              };
              const value = Reflect.get(owner, key, owner);
              return typeof value === 'function' ? value.bind(owner) : value;
            },
          }));
        }
        return sessions.get(session);
      }
      const value = Reflect.get(target, property, target);
      return typeof value === 'function' ? value.bind(target) : value;
    },
  });
}
