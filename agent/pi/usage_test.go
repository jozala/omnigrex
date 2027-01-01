package piresources_test

// M9 slice U7 "Usage and cost" (M9 plan section 2.6; design record UI-Q34;
// decisions 0039 and 0112), at the boundary between the owned runner and the
// orchestrator. m9_u7_test.go of internal/scenario/configurabletarget covers what
// Omnigrex stores and answers.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/pi"
)

// projection is the RPC subscription of the runner on a Session that emits the
// recorded events of the file that its second argument names. The first line of
// the file is the Session's model, and each other line one event. The RPC mode of
// Pi writes no partial message (toJsonEvent), so the projection leaves it to Pi.
const projection = `
import { readFileSync } from 'node:fs';
const [module, recording] = process.argv.slice(1);
const { controlRuntime } = await import(module);
const [model, ...events] = readFileSync(recording, 'utf8').trim().split('\n').map(line => JSON.parse(line));
let emit;
const session = { model, subscribe(listener) { emit = listener; return () => {}; } };
controlRuntime({ session, services: {} }, ['get_work_item']).session.subscribe(
  event => process.stdout.write(JSON.stringify(event, (key, value) => key === 'partial' ? undefined : value) + '\n'));
for (const event of events) emit(event);
`

// projected is what the real event projection of the runner puts on the wire for
// the recording name.
func projected(t *testing.T, name string) []byte {
	t.Helper()
	module, err := filepath.Abs("control-events.mjs")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "node", "--input-type=module", "-e", projection, module, filepath.Join("testdata", name))
	command.Stderr = os.Stderr
	wire, err := command.Output()
	if err != nil {
		t.Fatalf("project the events of %s with Node: %v", name, err)
	}
	return wire
}

type eventSink func(agentevent.AgentEvent)

func (sink eventSink) Emit(_ context.Context, event agentevent.AgentEvent) error {
	sink(event)
	return nil
}

// prompted runs one prompt of the Pi adapter whose runner answers with wire, and
// returns its outcome and the model calls that it observed.
func prompted(t *testing.T, wire []byte) (agent.Outcome, []agentevent.ModelUsage) {
	t.Helper()
	client, runner := net.Pipe()
	connection := pi.Connect(client, pi.Options{})
	t.Cleanup(func() { _ = runner.Close(); _ = connection.Close() })
	go func() {
		commands := bufio.NewScanner(runner)
		for commands.Scan() {
			var command struct{ ID, Type string }
			_ = json.Unmarshal(commands.Bytes(), &command)
			data := map[string]any{"sessionId": "recorded", "isStreaming": false}
			if command.Type == "prompt" {
				data = map[string]any{"disposition": "started"}
			}
			response, _ := json.Marshal(map[string]any{"type": "response", "id": command.ID, "command": command.Type, "success": true, "data": data})
			_, _ = runner.Write(append(response, '\n'))
			if command.Type == "prompt" {
				_, _ = io.Copy(runner, bytes.NewReader(wire))
			}
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := connection.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	var used []agentevent.ModelUsage
	outcome, err := connection.Prompt(ctx, "Go on.", eventSink(func(event agentevent.AgentEvent) {
		if event.Metadata.ModelUsage != nil {
			used = append(used, *event.Metadata.ModelUsage)
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	return outcome, used
}

// decimal is a cost as the orchestrator takes it over: without an exponent.
var decimal = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// sameCost tells whether got is exactly the amount want, "" for none.
func sameCost(got, want string) bool {
	if got == "" || want == "" {
		return got == want
	}
	amount, valid := new(big.Rat).SetString(got)
	expected, _ := new(big.Rat).SetString(want)
	return valid && decimal.MatchString(got) && amount.Cmp(expected) == 0
}

// turn-usage-stored, in the runner (UI-Q34; decisions 0039 and 0112). The events
// are those that the Session of the pinned Pi 1.10.0 emitted for one prompt to a
// controlled provider. In usage-priced.jsonl the first call uses a tool, the
// provider refuses the second one because the context is too long, Pi summarizes
// it, and the last call goes on. The orchestrator observes the three calls that
// used something, each once, although Pi repeats a message in later events, with
// the model and exactly the cost that Pi reports. In usage-unpriced.jsonl the
// model has no price in Pi's list, for which Pi reports a cost of 0: the
// orchestrator observes its tokens without a cost. Nothing that anybody said,
// ran, or read is on the wire.
func TestTurnUsageStoredReportsEachModelCall(t *testing.T) {
	t.Parallel()
	const model = "recorded/controlled"
	for recording, want := range map[string][]agentevent.ModelUsage{
		"usage-priced.jsonl": {
			{StartedAt: new(time.UnixMilli(1798175865005).UTC()), DurationMS: new(int64(15)), Model: model, InputTokens: 200, OutputTokens: 40, CacheReadTokens: 1000, CostUSD: "0.000058"},
			{Model: model, InputTokens: 2100, OutputTokens: 310, CostUSD: "0.00042699999999999997"},
			{StartedAt: new(time.UnixMilli(1798175865040).UTC()), DurationMS: new(int64(2)), Model: model, InputTokens: 1, CostUSD: "0.00000010000000000000001"},
		},
		"usage-unpriced.jsonl": {{StartedAt: new(time.UnixMilli(1798175865624).UTC()), DurationMS: new(int64(14)), Model: model, InputTokens: 1}},
	} {
		t.Run(recording, func(t *testing.T) {
			t.Parallel()
			wire := projected(t, recording)
			if strings.Contains(string(wire), "SENTINEL") {
				t.Errorf("the projection passes on what was said (decision 0039):\n%s", wire)
			}
			outcome, used := prompted(t, wire)
			if outcome.Status != agent.Completed {
				t.Fatalf("the prompt ended with %+v, want it completed", outcome)
			}
			if len(used) != len(want) {
				t.Fatalf("the orchestrator observed the model calls %+v, want %d: %+v (UI-Q34)", used, len(want), want)
			}
			calls := map[string]bool{}
			for index, got := range used {
				if got.Call == "" || calls[got.Call] {
					t.Errorf("call %d has the identity %q, want one of its own", index+1, got.Call)
				}
				calls[got.Call] = true
				if !sameCost(got.CostUSD, want[index].CostUSD) {
					t.Errorf("call %d costs %q, want exactly %q as a decimal number", index+1, got.CostUSD, want[index].CostUSD)
				}
				got.Call, got.CostUSD = "", want[index].CostUSD
				if !reflect.DeepEqual(got, want[index]) {
					t.Errorf("call %d used %+v, want %+v", index+1, got, want[index])
				}
			}
		})
	}
}

// An older Agent Image, which a retained Participant keeps, reports no usage, and
// its Turns go on as before. It is a guard.
func TestAnAgentImageWithoutUsageKeepsWorking(t *testing.T) {
	t.Parallel()
	outcome, used := prompted(t, []byte(`{"type":"message_start","message":{"role":"assistant"}}
{"type":"message_end","message":{"role":"assistant","stopReason":"stop"}}
{"type":"compaction_end","reason":"threshold","aborted":false,"willRetry":false}
{"type":"agent_end","willRetry":false}
{"type":"agent_settled"}
`))
	if outcome.Status != agent.Completed || len(used) != 0 {
		t.Errorf("the prompt ended with %+v and the model calls %+v, want it completed without any", outcome, used)
	}
}
