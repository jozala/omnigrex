// Qualification only: replace the HTTP model catalog, retaining production
// bootstrap, durable preparation, resources, RPC, permissions and MCP bridge.
import http from 'node:http';
import { isDeepStrictEqual } from 'node:util';
import { stat, writeFile } from 'node:fs/promises';
import { readBootstrap, run } from '../runner.mjs';
import { openDurableSession } from '../session-state.mjs';

const text = value => typeof value === 'string' ? value : Array.isArray(value) ? value.filter(b => b.type === 'text').map(b => b.text).join('') : '';
try {
  const configuration = await readBootstrap();
  const fault = process.env.OMNIGREX_PI_WORKFLOW_FAULT ?? '';
  const longFile = '/run/pi-agent/long-fixture.txt';
  await writeFile(longFile, 'Controlled long-Turn tool result.');
  let requestCount = 0;
  const server = http.createServer(async (request, response) => {
    let body = '';
    for await (const chunk of request) body += chunk;
    const data = JSON.parse(body);
    if (request.headers.authorization !== 'Bearer workflow-only-provider-key') throw new Error('fixture auth mismatch');
    const userIndex = data.messages.findLastIndex(m => m.role === 'user');
    const prompt = text(data.messages[userIndex].content);
    // The gate names the Turn only in a fault mode, whose environment it
    // rebinds; without a fault mode the Turn runs with exactly the
    // environment production binds.
    const named = process.env.OMNIGREX_PI_WORKFLOW_TURN;
    // The configurable coordinator renders the plain-text prompt of a Stage,
    // which names its outcomes; the test coordinator renders the JSON envelope.
    const stage = prompt.startsWith('Work on Stage ');
    const envelope = stage ? {} : JSON.parse(prompt);
    // A development Stage offers the published outcome and a review Stage
    // (V2) the approved outcome; which one names the Stage's Role.
    const reviewStage = stage && prompt.includes('\n- approved (review_approved)\n');
    // V7: the source Stage of the refresh gate (long-idle) offers a done
    // outcome instead, which needs no Change Proposal.
    const doneOutcome = stage ? /\n- (\S+) \(done\)\n/.exec(prompt)?.[1] : undefined;
    if (stage && !reviewStage && !doneOutcome && !prompt.includes('\n- published (change_proposal_published)\n')) throw new Error('missing Stage outcomes');
    // A Stage prompt names its Issue, which the envelope's issue_number names
    // for a test coordinator Turn.
    const issueNumber = stage ? Number(/ for Issue #(\d+) of /.exec(prompt)?.[1]) : envelope.issue_number;
    if (!issueNumber) throw new Error('missing Issue');
    if (!stage && (!envelope.agent_turn_id || !envelope.agent_session_id)) throw new Error('missing production envelope');
    if (!stage && named !== undefined && envelope.agent_turn_id !== named) throw new Error('Turn identity mismatch');
    const tools = '/home/omnigrex/.local/share/omnigrex-tool-data';
    // A Stage prompt names no Turn: unless the gate named it, the Turn-scoped
    // paths must name one Turn directory, whose binding to the Turn's identity
    // the launcher and workspace tests prove.
    const scoped = new RegExp(`^${tools.replaceAll(".", "\\.")}/turn/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/build-tmp$`).exec(process.env.TMPDIR ?? '')?.[1];
    const turnID = stage ? (named ?? scoped) : envelope.agent_turn_id;
    if (!turnID) throw new Error('Turn identity mismatch');
    const expectedPaths = { TMPDIR: `${tools}/turn/${turnID}/build-tmp`, GOTMPDIR: `${tools}/turn/${turnID}/build-tmp`, GOCACHE: `${tools}/assignment/go-build-cache`, GOPATH: `${tools}/assignment/go-modules` };
    for (const [name, path] of Object.entries(expectedPaths)) {
      if (process.env[name] !== path || !(await stat(path)).isDirectory()) throw new Error('admitted disk-backed path was not preserved');
    }
    // The configurable coordinator drives the Developer's development Stage
    // and, since V2, the Reviewer's review Stage.
    const role = stage ? (reviewStage ? 'REVIEWER' : 'DEVELOPER') : envelope.triggering_event.role;
    // A Stage ends by declaring its outcome; a test coordinator Turn hands off for review.
    const complete = (operation_id, summary) => stage
      ? ['omnigrex_complete_stage', { operation_id, outcome: reviewStage ? 'approved' : 'published', summary }]
      : ['omnigrex_request_review', { operation_id, summary }];
    if (['restart-during-prompt', 'lost-transport', 'lease-expiry', 'cleanup-failure'].includes(fault)) return;
    if (fault === 'runtime-exit-137') { process.exit(137); }
    if (fault === 'resource-exhaustion') {
      // Touch and retain real allocations beyond the bounded environment's
      // memory budget. A signal/code alone is never asserted to be OOM proof.
      const allocations = [];
      setInterval(() => allocations.push(Buffer.alloc(16 * 1024 * 1024, 1)), 10);
      return;
    }
    const results = data.messages.slice(userIndex + 1).filter(m => m.role === 'tool');
    const toolStep = results.length;
    const step = toolStep;
    const names = (data.tools ?? []).map(t => t.function.name);
    if (role === 'REVIEWER' && (names.includes('write') || names.includes('edit') || names.includes('omnigrex_publish_changes'))) throw new Error('Reviewer authority expanded');
    const result = index => JSON.parse(text(results[index].content));
    const failedResult = results.some(m => text(m.content).includes('"isError":true') || text(m.content).includes('Omnigrex MCP operation failed or was rejected'));
    const paddingCalls = data.messages.slice(userIndex + 1).filter(m => m.role === 'assistant')
      .flatMap(m => m.tool_calls ?? []).filter(t => t.function.name === 'read' && JSON.parse(t.function.arguments).path === longFile);
    let name, args;
    if (names.length === 0) {
      const system = data.messages.filter(m => m.role === 'system').map(m => text(m.content)).join('\n');
      if (!system.includes('An incomplete outcome is permitted')) throw new Error('missing reserved summary instruction');
    } else if (fault === 'concurrent-turns') {
      // V7: two Stage Turns of two Work Items on the configurable
      // coordinator; each names its Turn through the gate and its Issue in
      // its Stage prompt.
      const notify = phase => fetch(`${process.env.OMNIGREX_PI_WORKFLOW_CONTROL_URL}?turn=${turnID}&phase=${phase}&issue=${issueNumber}`);
      if (step > 0) {
        if (result(step - 1).number !== issueNumber) throw new Error('cross-Turn MCP authority');
        await notify(step === 1 ? 'first' : 'second');
      }
      if (step > 1) return;
      if (step === 1) await notify('continue');
      name = 'omnigrex_get_issue'; args = {};
    } else if ((fault === 'clarification' || fault === 'clarification-restart')) {
      // Fetch bounded projected records through the real production MCP bridge.
      // Historical fixture bodies need not be re-read to interpret this new answer.
      const projected = envelope.collaboration_projection;
      let fetchRequest;
      let fetched = 0;
      const collections = {};
      // V6: a Stage prompt of the configurable coordinator has no envelope.
      // The retained Session's earlier Stage prompts are the Role's earlier
      // Turns of the waiting activation, each of which asked one round, so a
      // continued Turn retrieves every delivered input and every round
      // through bounded get_collaboration_record reads from index 0,
      // following next_offset and next_index, whatever the prompt inlines.
      const earlier = stage ? data.messages.slice(0, userIndex).filter(m => m.role === 'user' && text(m.content).startsWith('Work on Stage ')).length : 0;
      const needsInput = stage ? /\n- (\S+) \(needs_human_input\)\n/.exec(prompt)?.[1] : undefined;
      if (stage && !needsInput) throw new Error('missing needs_human_input outcome');
      const retrieveAll = collection => {
        const records = [];
        let index = 0, offset = 0, content = '';
        while (true) {
          if (fetched >= results.length) { fetchRequest = { collection, index, offset }; return records; }
          const page = result(fetched++);
          if (page.index !== index || typeof page.content !== 'string') throw new Error('invalid collaboration retrieval');
          content += page.content;
          if (page.next_offset !== undefined) { offset = page.next_offset; continue; }
          records.push(JSON.parse(content));
          content = ''; offset = 0;
          if (page.next_index === undefined) return records;
          index = page.next_index;
        }
      };
      if (stage && earlier > 0) {
        for (const collection of ['human_input', 'clarification_history']) {
          collections[collection] = retrieveAll(collection);
          if (fetchRequest) break;
        }
      } else if (projected?.retrieval_required) {
        for (const collection of ['human_input', 'clarification_history']) {
          collections[collection] = [];
          for (let index = 0; index < projected.counts[collection]; index++) {
            let content = '', offset = 0;
            while (true) {
              if (fetched >= results.length) { fetchRequest = { collection, index, offset }; break; }
              const page = result(fetched++);
              if (page.index !== index || typeof page.content !== 'string') throw new Error('invalid collaboration retrieval');
              content += page.content;
              if (page.next_offset === undefined) break;
              offset = page.next_offset;
            }
            if (fetchRequest) break;
            collections[collection].push(JSON.parse(content));
          }
          if (fetchRequest) break;
        }
      }
      // A Stage Turn names no Participant: the Role's own rounds are those
      // whose questions carry the Role's fixture identities.
      const rounds = (collections.clarification_history ?? envelope.clarification_history ?? []).filter(r => stage ? r.questions?.[0]?.id?.startsWith(`${role}-`) : r.participant_id === envelope.agent_participant_id);
      const input = collections.human_input ?? envelope.human_input ?? [];
      if (stage && !fetchRequest && rounds.length !== earlier) throw new Error('fixture rounds do not match the Session\'s earlier Turns');
      if (fetchRequest) { name = 'omnigrex_get_collaboration_record'; args = fetchRequest; }
      else {
        // The calls after bounded retrieval, in order. Each is built lazily,
        // so it can first check the results of the calls before it.
        const calls = [];
        const add = (tool, value) => calls.push(() => ({ name: tool, args: typeof value === 'function' ? value() : value }));
        const at = index => result(fetched + index);
        // An identical-operation replay returns exactly the first result.
        const replayed = (first, valid, message) => {
          const a = at(first), b = at(first + 1);
          if (!valid(a) || !isDeepStrictEqual(a, b)) throw new Error(message);
        };
        // The clarification gate adds a rejection round in each Session: a
        // count mistake rejected by the Store's authoritative admission, a
        // durable request rejection and a durable resolution rejection, each
        // replayed deterministically, and an assessment correcting the first
        // round's answer, which the agent then reinterprets explicitly.
        const rejections = fault === 'clarification';
        const corrected = rejections && rounds.length === 2 ? rounds[0].resolutions?.at(-1)?.response_ids?.[0] : undefined;
        if (rejections && rounds.length === 2 && !corrected) throw new Error('missing the first round answer to correct');
        const correlated = () => {
          if (!input.length || input.some(i => !i.id || !i.actor?.id || !i.source?.id)) throw new Error('missing correlated human input');
        };
        if (input.length) add('omnigrex_assess_human_input', { operation_id: `assess-clarification-input-${turnID}`, assessments: input.map(i => ({ input_id: i.id, evidence_ids: corrected ? [corrected, i.id] : [i.id], ...(corrected ? { corrects: [corrected] } : {}), disposition: 'changed', explanation: corrected ? 'Explicit fixture answer considered for this round; it corrects the first round answer.' : 'Explicit fixture answer considered for this round.' })) });
        if (rounds.length > 0) {
          const round = rounds.at(-1);
          const resolve = { operation_id: `resolve-${round.id}`, round_id: round.id, resolutions: [{ question_id: round.questions[0].id, response_ids: input.map(i => i.id), explanation: 'The explicit fixture answer resolves this question.' }] };
          if (corrected) {
            // The first round's answer is history, not evidence for this round's question.
            const invalid = calls.length;
            const bad = { operation_id: 'invalid-resolution-evidence', round_id: round.id, resolutions: [{ question_id: round.questions[0].id, response_ids: [corrected], explanation: 'Deliberately invalid older-question evidence.' }] };
            add('omnigrex_resolve_clarification', () => { correlated(); return bad; });
            add('omnigrex_resolve_clarification', bad);
            add('omnigrex_resolve_clarification', () => {
              replayed(invalid, a => a.status === 'rejected' && a.recorded === false && a.application === 'not_applied' && a.reason === 'response_not_valid_for_question' && a.next_action === 'correct_arguments_new_operation', 'resolution rejection masked by Pi or not replayed');
              return resolve;
            });
            // The correction changed the first round's governing answer.
            add('omnigrex_resolve_clarification', { operation_id: `reinterpret-${rounds[0].id}`, round_id: rounds[0].id, resolutions: [{ question_id: rounds[0].questions[0].id, response_ids: input.map(i => i.id), explanation: 'The correcting answer replaces the first round answer for this question.' }] });
          } else add('omnigrex_resolve_clarification', () => { correlated(); return resolve; });
        }
        if (rounds.length < 2) {
          const ask = { operation_id: `ask-${rounds.length+1}`, questions: [{ id: `${role}-Q${rounds.length+1}`, body: 'Which fixture option should govern?' }] };
          if (rejections && rounds.length === 1) {
            // One more question than a round admits: the Store's admission
            // rejects the count, not Pi's schema validation.
            const limit = calls.length;
            const tooMany = { operation_id: 'too-many-questions', questions: Array.from({ length: 51 }, (_, i) => ({ id: `${role}-extra-${i}`, body: 'Which boundary?' })) };
            add('omnigrex_request_clarification', tooMany); add('omnigrex_request_clarification', tooMany);
            // A stable question identity never acquires different content.
            const changed = { operation_id: 'reword-immutable-question', questions: [{ id: rounds[0].questions[0].id, body: 'A materially different question under the same identity?' }] };
            add('omnigrex_request_clarification', () => {
              replayed(limit, a => a.status === 'rejected' && a.publication === 'not_applied' && a.reason === 'question_limit_exceeded' && a.question_index === 0 && a.next_action === 'correct_arguments_new_operation', 'count rejection intercepted by Pi schema instead of authoritative admission');
              return changed;
            });
            add('omnigrex_request_clarification', changed);
            add('omnigrex_request_clarification', () => {
              replayed(limit + 2, a => a.status === 'rejected' && a.publication === 'not_applied' && a.reason === 'question_identity_content_changed' && a.question_index === 1 && a.next_action === 'correct_arguments_new_operation' && !a.outcome && !a.round_id && !a.reference, 'request rejection masked by Pi or counted as waiting');
              return ask;
            });
          } else add('omnigrex_request_clarification', ask);
          // A Stage Turn that asked waits by declaring its needs_human_input
          // outcome, whose evidence is the round it just published (Q18).
          if (stage) {
            const asked = calls.length - 1;
            add('omnigrex_complete_stage', () => {
              if (at(asked).status === 'rejected') throw new Error('the question was not published');
              return { operation_id: `wait-${turnID}`, outcome: needsInput, summary: 'Waiting for the maintainer to choose the fixture option.' };
            });
          }
        } else if (role === 'DEVELOPER') {
          add('bash', { command: "printf 'clarified\\n' > feature.txt; git add feature.txt; git commit -m 'Implement clarified choice'" });
          add('omnigrex_publish_changes', { operation_id: 'controlled-publish' });
          add('omnigrex_open_pr', { operation_id: 'controlled-open', title: 'Clarified Change Proposal', body: 'Two clarification rounds completed.' });
          if (stage) add('omnigrex_complete_stage', { operation_id: `clarified-${turnID}`, outcome: 'published', summary: 'Two clarified choices verified.' });
          else add('omnigrex_request_review', { operation_id: 'controlled-handoff', summary: 'Two clarified choices verified.' });
        } else {
          add('omnigrex_get_check_runs', {});
          add('omnigrex_get_pull_request', {});
          add('omnigrex_submit_review', { operation_id: 'controlled-review', event: 'APPROVE', body: 'Current code reviewed after clarification.', comments: [] });
          if (stage) add('omnigrex_complete_stage', { operation_id: `clarified-${turnID}`, outcome: 'approved', summary: 'Current code reviewed after clarification.' });
        }
        if (step - fetched < calls.length) ({ name, args } = calls[step - fetched]());
      }
    } else if (fault === 'no-pr-target') {
      if (!stage && (envelope.schema_version !== 2 || envelope.triggering_event.turn_purpose !== 'INITIAL_DEVELOPMENT' || role !== 'DEVELOPER' || envelope.pull_request_context?.status !== 'none' || envelope.pull_request_number !== undefined)) throw new Error('missing explicit initial absence');
      // V2: the built-in Role Policy grants no get_handoff, which nothing
      // consumes under the configurable coordinator.
      const reads = ['get_pull_request','list_pull_request_reviews','list_review_threads'];
      for (let i=0; i<Math.min(step,3); i++) {
        if (result(i)?.status !== 'no_pr_target') throw new Error('absence was not a successful scoped response');
      }
      if (step < 3) { name = `omnigrex_${reads[step]}`; args = {}; }
      if (step === 3) { name = 'bash'; args = {command: "printf 'implemented\\n' > feature.txt; git add feature.txt; git commit -m 'Implement after explicit absence'"}; }
      if (step === 4) { name = 'omnigrex_publish_changes'; args = {operation_id:'controlled-publish'}; }
      if (step === 5) { if (!result(4).head) throw new Error('publication failed'); name='omnigrex_open_pr'; args={operation_id:'controlled-open',title:'Explicit absence continuation',body:'Scoped absence is normal.'}; }
      if (step >= 6 && step < 9) {
        if (step > 6 && result(step-1)?.status === 'no_pr_target') throw new Error('PR target did not advance');
        name=`omnigrex_${reads[step-6]}`; args={};
      }
      if (step === 9) {
        if (result(6).number !== result(5).number || result(7).head_sha !== result(4).head || result(8).head_sha !== result(4).head) throw new Error('post-open observations disagree');
        [name, args] = complete('controlled-handoff', 'Validated explicit absence and post-open scoped reads.');
      }
    } else if (fault === 'long-idle') {
      // A long retained transcript without any other tool: the source
      // Session of the refresh gate. V7: a Stage Turn then ends its Stage
      // with the done outcome, which needs no Change Proposal and emits the
      // event of the refresh Stage.
      if (stage) {
        if (!doneOutcome) throw new Error('missing done outcome');
        const declared = data.messages.slice(userIndex + 1).filter(m => m.role === 'assistant').flatMap(m => m.tool_calls ?? []).some(t => t.function.name === 'omnigrex_complete_stage');
        if (paddingCalls.length >= 6 && !declared) { name = 'omnigrex_complete_stage'; args = { operation_id: `studied-${turnID}`, outcome: doneOutcome, summary: 'Studied the controlled Work Item at length; no change is needed in this Stage.' }; }
      }
    } else if (fault === 'default-branch-refresh') {
      if (!names.includes('omnigrex_refresh_default_branch')) throw new Error('refresh missing from production MCP discovery');
      const check = index => {
        const snapshot = result(index);
        if (snapshot.status !== 'current' || !/^[0-9a-f]{40}$/.test(snapshot.sha) || !/^refs\/omnigrex\/default\/[0-9a-f]{64}$/.test(snapshot.ref)) throw new Error('missing fresh snapshot');
        return `git cat-file -e ${snapshot.sha}^{commit} && git merge-base HEAD ${snapshot.ref} && git merge-tree --write-tree HEAD ${snapshot.ref}`;
      };
      if (role === 'DEVELOPER') {
        if (step === 0) { name = 'bash'; args = { command: "printf 'one\n' > feature.txt; git add feature.txt; git commit -m 'Controlled change'" }; }
        if (step === 1) { name = 'omnigrex_refresh_default_branch'; args = { operation_id: 'initial-base' }; }
        if (step === 2) { name = 'bash'; args = { command: `${check(1)} && git merge --no-edit ${result(1).ref} && printf SNAPSHOT_VERIFIED` }; }
        if (step === 3) { if (!text(results[2].content).includes('SNAPSHOT_VERIFIED')) throw new Error('Developer local verification failed'); name = 'omnigrex_publish_changes'; args = { operation_id: 'controlled-publish' }; }
        if (step === 4) { name = 'omnigrex_open_pr'; args = { operation_id: 'controlled-open', title: 'Controlled refresh', body: 'Verified current default branch.' }; }
        if (step === 5) { name = 'omnigrex_refresh_default_branch'; args = { operation_id: 'final-base' }; }
        if (step === 6) { name = 'bash'; args = { command: `${check(5)} && printf SNAPSHOT_VERIFIED` }; }
        if (step === 7) { if (!text(results[6].content).includes('SNAPSHOT_VERIFIED')) throw new Error('final local verification failed'); [name, args] = complete('controlled-handoff', 'Acquired and locally checked current default snapshot.'); }
      } else {
        // V7: a review Stage prompt has no envelope head, so the Reviewer
        // reads the Change Proposal head first, and ends its Stage by
        // declaring approved on its native approval.
        const offset = stage ? 1 : 0;
        if (step === 0) { name = 'omnigrex_refresh_default_branch'; args = { operation_id: 'review-base' }; }
        if (stage && step === 1) { name = 'omnigrex_get_pull_request'; args = {}; }
        const head = stage ? (step > 1 ? result(1).head?.sha : undefined) : envelope.current_head_sha;
        if (step === 1 + offset) { if (!head) throw new Error('missing Change Proposal head'); name = 'bash'; args = { command: `test "$(git rev-parse HEAD)" = "${head}" && ${check(0)} && test -z "$(git status --porcelain)" && printf SNAPSHOT_VERIFIED` }; }
        if (step === 2 + offset) { if (!text(results[1 + offset].content).includes('SNAPSHOT_VERIFIED')) throw new Error('Reviewer local verification failed'); name = 'omnigrex_submit_review'; args = { operation_id: 'controlled-review', event: 'APPROVE', body: 'Current default snapshot verified locally.', comments: [] }; }
        if (stage && step === 4) { if (result(3).state !== 'APPROVED') throw new Error('native approval failed'); [name, args] = complete('controlled-approval', 'Current default snapshot verified locally.'); }
      }
    } else if (role === 'DEVELOPER' && prompt.startsWith('Work on Stage ci_fix ')) {
      // V4: the CI repair Stage continues the Developer's Session with the
      // failing checks as its triggering event input (carry-over 2): the
      // ci.failed event of the evaluated head, whose summary names the
      // failing selected check and its conclusion. It repairs and publishes
      // to the open Change Proposal, without opening another.
      const repair = /^- Event ci\.failed from Stage ci at head [0-9a-f]{40}, after outcome failed with the summary (.*)$/m.exec(prompt)?.[1] ?? '';
      if (!repair.includes('build') || !repair.includes('failure')) throw new Error('missing scoped CI repair context');
      if (!/- Change Proposal: Pull Request #\d+ at head [0-9a-f]{40}\./.test(prompt)) throw new Error('missing CI repair Change Proposal');
      if (step === 0) { name = 'bash'; args = { command: "printf 'repaired\\n' >> feature.txt; git add feature.txt; git commit -m 'Repair the failing build'" }; }
      if (step === 1) { name = 'omnigrex_publish_changes'; args = { operation_id: 'controlled-ci-repair-publish' }; }
      if (step === 2) {
        if (!(result(1).head_sha ?? result(1).head)) throw new Error('CI repair publication failed');
        [name, args] = complete('controlled-ci-repair', 'Repaired the failing build check.');
      }
    } else if (role === 'DEVELOPER') {
      if (step === 0) { name = 'bash'; args = { command: "printf 'one\\n' > feature.txt; git add feature.txt; git commit -m 'Add first change'; printf 'two\\n' >> feature.txt; git add feature.txt; git commit -m 'Complete change'" }; }
      if (step === 1) { name = 'omnigrex_publish_changes'; args = { operation_id: 'controlled-publish' }; }
      if (step === 2) { name = 'omnigrex_open_pr'; args = { operation_id: 'controlled-open', title: 'Controlled Pi Change Proposal', body: 'Ready for review.' }; }
      if (step === 3) {
        [name, args] = complete('controlled-handoff', 'Two committed changes are ready for review.');
        if (!stage) args.head_sha = result(1).head_sha;
      }
    } else if (role === 'REVIEWER') {
      // V4: the review Stage of the CI gate's Workflow, ci, gets the CI
      // result as its triggering event input (carry-over 3): its prompt must
      // carry the ci.passed event line of the head it reviews. A review
      // Stage of any other Workflow whose prompt has an event line must
      // carry that same ci.passed line: no review starts from another event.
      const ciPassed = /^- Event ci\.passed from Stage ci at head [0-9a-f]{40}, after outcome passed with the summary /m;
      if (stage && / of Workflow ci for Issue #\d+ /.test(prompt) && !ciPassed.test(prompt)) throw new Error('missing successful CI admission context');
      if (stage && prompt.includes('\n- Event ') && !ciPassed.test(prompt)) throw new Error('missing successful CI admission context');
      if (step === 0) { name = 'omnigrex_get_check_runs'; args = {}; }
      const ci = head => {
        const evidence = result(0);
        if (evidence.required_policy?.availability !== 'available' || evidence.targets?.[0]?.observation?.statuses?.[0]?.state !== 'success' || !head || evidence.head_sha !== head) throw new Error('missing scoped required-CI evidence');
      };
      // A Stage prompt has no envelope head: the review Stage checks CI
      // against the Change Proposal head that get_pull_request reads.
      if (step === 1) {
        if (!stage) ci(envelope.current_head_sha);
        name = 'omnigrex_get_pull_request'; args = {};
      }
      // V7: in lost-terminal-mutation-response a review Stage Turn reads the
      // native reviews before it reviews. The first Turn finds none and
      // loses its submit_review response; the coordinator's infrastructure
      // retry of the recovered Turn finds the reconciled approval of the
      // current head and declares approved on it without reviewing again.
      const reconciling = stage && fault === 'lost-terminal-mutation-response';
      const submitStep = reconciling ? 3 : 2;
      if (step === 2) {
        if (stage) ci(result(1).head?.sha);
        if (reconciling) { name = 'omnigrex_list_pull_request_reviews'; args = {}; }
      }
      const approved = reconciling && step >= 3 && !failedResult && (result(2).reviews ?? []).some(r => r.state === 'APPROVED' && r.commit_id === result(1).head?.sha && r.user?.login === 'omnigrex-reviewer[bot]');
      if (step === submitStep && !approved) { name = 'omnigrex_submit_review'; args = { operation_id: 'controlled-review', event: 'APPROVE', body: 'The controlled changes are correct.', comments: [] }; }
      // The review Stage ends by declaring approved, whose evidence is the
      // native approval of the current head (Q5).
      if (stage && step === submitStep && approved) [name, args] = complete('controlled-approval', 'The reconciled approval covers the current head and CI passed.');
      if (stage && step === submitStep + 1 && !approved && !failedResult) {
        if (result(submitStep).state !== 'APPROVED') throw new Error('native approval failed');
        [name, args] = complete('controlled-approval', 'The controlled changes are correct and CI passed.');
      }
    } else throw new Error('unexpected Workflow Role');
    if (failedResult) {
      if (!fault) throw new Error('controlled capability failed');
      name = undefined; args = undefined;
    }
    const longMessage = ['', 'long-idle'].includes(fault) && !name && paddingCalls.length < 6;
    if (longMessage) { name = 'read'; args = { path: longFile }; }
    response.writeHead(200, { 'Content-Type': 'text/event-stream' });
    const tool = name ? { id: `controlled-${++requestCount}`, type: 'function', function: { name, arguments: JSON.stringify(args) } } : null;
    const chunk = (delta, finish_reason) => response.write(`data: ${JSON.stringify({ id: 'controlled-workflow', object: 'chat.completion.chunk', created: 1, model: 'controlled', choices: [{ index: 0, delta, finish_reason }] })}\n\n`);
    // Several individually bounded assistant messages produce a multi-megabyte
    // agent_end without violating the separate durable Session entry limit.
    if (longMessage) chunk({ role: 'assistant', content: 'LONG_WORKFLOW_BODY'.repeat(32000) }, null);
    chunk(tool ? { role: 'assistant', tool_calls: [{ index: 0, ...tool }] } : { role: 'assistant', content: 'Controlled Turn complete.' }, null);
    chunk({}, tool ? 'tool_calls' : 'stop'); response.end('data: [DONE]\n\n');
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const models = { providers: { controlled: { baseUrl: `http://127.0.0.1:${server.address().port}/v1`, api: 'openai-completions', models: [{ id: 'workflow', name: 'Controlled workflow', reasoning: false, input: ['text'], contextWindow: 2000000, maxTokens: 1024, cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 } }] } } };
  const { manager, disposition } = await openDurableSession(configuration.session);
  process.stdout.write(JSON.stringify({ type: 'omnigrex_session_ready', sessionId: manager.getSessionId(), disposition, capabilities: { history_replay: true, session_continuation: true, state_format: 'pi-session/v3' } }) + '\n');
  await run(configuration, manager, models);
} catch {
  process.stdout.write('{"type":"omnigrex_configuration_error"}\n', () => process.exit(1));
}
