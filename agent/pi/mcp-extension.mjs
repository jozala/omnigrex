import { Client } from '@modelcontextprotocol/sdk/client/index.js';
import { StreamableHTTPClientTransport } from '@modelcontextprotocol/sdk/client/streamableHttp.js';

const operationFailure = 'Omnigrex MCP operation failed or was rejected';
// In bytes; agent/pi/refusal_test.go keeps it equal to MaxToolMessageLength of internal/mcp.
const refusalLimit = 1024;
const ciTools = new Set(['get_check_run_diagnostics', 'list_ci_runs', 'get_ci_run', 'get_ci_job_logs', 'search_ci_job_logs']);
// Keep this allowlist aligned with internal/mcp/ci.go. Gateway reasons remain
// untrusted; only a recognized code can become a canonical Session error.
const ciCodes = new Set(['pending', 'missing', 'expired', 'unavailable', 'unauthorized', 'rate_limited', 'transient',
  'scope_rejected', 'invalid_continuation', 'deadline_exceeded', 'resource_exhausted', 'step_filter_unsupported']);

function ciDiagnosticFailure(content) {
  if (!Array.isArray(content) || content.length !== 1 || content[0]?.type !== 'text') return operationFailure;
  const text = content[0].text;
  if (typeof text !== 'string' || Buffer.byteLength(text, 'utf8') > 256) return operationFailure;
  const match = /^ci diagnostics ([a-z_]+): [^\x00-\x1f\x7f]+$/.exec(text);
  if (!match || match[0] !== text || !ciCodes.has(match[1])) return operationFailure;
  return `ci diagnostics ${match[1]}: ${match[1]}`;
}

// What the agent reads when the gateway answered its call with an error. The
// gateway writes these texts itself (decision 0114), so one bounded line passes
// as it is. CI tools keep their stricter rule, and the credential of the Turn
// never passes.
function refusal(tool, content, credentials) {
  if (ciTools.has(tool)) return ciDiagnosticFailure(content);
  if (!Array.isArray(content) || content.length !== 1 || content[0]?.type !== 'text') return operationFailure;
  const text = content[0].text;
  if (typeof text !== 'string' || !text || Buffer.byteLength(text, 'utf8') > refusalLimit || /\p{Cc}/u.test(text)) return operationFailure;
  if (text.startsWith('ci diagnostics ') || credentials.some(credential => text.includes(credential))) return operationFailure;
  return text;
}

// This factory is loaded only by the owned runner. Project files cannot supply
// endpoints, headers, tools, extension paths, or MCP configuration.
export function mcpExtension(configuration) {
  return async function (pi) {
    const client = new Client({ name: 'omnigrex-pi', version: '1' });
    const headers = Object.fromEntries(configuration.mcp.headers.map(h => [h.name, h.value]));
    const credentials = configuration.mcp.headers.map(h => h.value.replace(/^Bearer /, ''));
    const endpoint = new URL(configuration.mcp.url);
    const transport = new StreamableHTTPClientTransport(endpoint, {
      requestInit: { headers, redirect: 'error' },
      // The SDK's SSE/reconnection path does not inherit requestInit.redirect.
      // Enforce the exact endpoint at every fetch, before credentials leave.
      fetch: (input, init) => {
        const requested = new URL(input instanceof Request ? input.url : String(input));
        if (requested.href !== endpoint.href) throw new Error('MCP endpoint change rejected');
        return fetch(input, { ...init, redirect: 'error' });
      },
    });
    try {
      const options = { timeout: 10000, signal: AbortSignal.timeout(10000) };
      await client.connect(transport, options);
      const tools = [];
      let cursor;
      let pages = 0;
      const cursors = new Set();
      do {
        const page = await client.listTools(cursor ? { cursor } : {}, options);
        tools.push(...page.tools);
        cursor = page.nextCursor;
        if (++pages > 64 || tools.length > 64 || cursor && cursors.has(cursor)) throw new Error('invalid discovery');
        cursors.add(cursor);
      } while (cursor);
      const expected = [...configuration.mcpTools].sort();
      const names = tools.map(tool => tool.name).sort();
      if (JSON.stringify(names) !== JSON.stringify(expected) || new Set(names).size !== names.length) {
        throw new Error('authority mismatch');
      }
      for (const tool of tools) {
        if (!/^[a-z][a-z0-9_]*$/.test(tool.name) || tool.inputSchema?.type !== 'object') throw new Error('invalid schema');
        pi.registerTool({
          name: `omnigrex_${tool.name}`, label: tool.name,
          description: tool.description ?? tool.name, parameters: tool.inputSchema,
          async execute(_id, args, signal) {
            let result;
            try {
              result = await client.callTool({ name: tool.name, arguments: args }, undefined, { signal, timeout: 7200000 });
            } catch {
              // Headers and upstream error bodies must not become Session data.
              throw new Error(operationFailure);
            }
            if (result.isError) throw new Error(refusal(tool.name, result.content, credentials));
            return { content: result.content, details: {} };
          },
        });
      }
      const allowed = new Set([...configuration.tools, ...names.map(name => `omnigrex_${name}`)]);
      pi.on('tool_call', async event => {
        if (!allowed.has(event.toolName)) return { block: true, reason: 'Tool is not authorized for this Agent Turn' };
      });
      pi.registerCommand('omnigrex-ready', { description: 'Authenticated per-Turn MCP discovery completed', handler: async () => {} });
      pi.on('session_shutdown', async () => { await client.close(); });
    } catch {
      await client.close().catch(() => {});
      throw new Error('Omnigrex MCP initialization failed');
    }
  };
}
