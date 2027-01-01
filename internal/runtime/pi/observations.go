package pi

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

// toolID is the form of the identity of a tool call, and of a model call.
var toolID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// Optional measurements cannot turn malformed/missing fields into protocol
// failures. Raw fields isolate them from decoding of critical control evidence.
func terminalTool(content []byte) (*agentevent.ToolObservation, string) {
	var wire struct {
		Name     string          `json:"toolName"`
		ID       string          `json:"toolCallId"`
		Error    *bool           `json:"isError"`
		Duration json.RawMessage `json:"durationMs"`
	}
	if json.Unmarshal(content, &wire) != nil || wire.Error == nil {
		return nil, ""
	}
	layer, name := knownTool(wire.Name)
	if name == "" {
		return nil, ""
	}
	result := &agentevent.ToolObservation{Layer: layer, Name: name, Error: *wire.Error}
	var ms float64
	if len(wire.Duration) > 0 && string(wire.Duration) != "null" && json.Unmarshal(wire.Duration, &ms) == nil && !math.IsNaN(ms) && !math.IsInf(ms, 0) && ms >= 0 && ms <= 86400000 {
		duration := time.Duration(ms * float64(time.Millisecond))
		result.Duration = &duration
	}
	return result, knownCall(wire.ID)
}

// startedTool is the name of the tool that starts, as its end has it, and the ID of the
// call. Nothing else of the start is read: its arguments are the agent's
// (decision 0039).
func startedTool(content []byte) (string, string) {
	var wire struct {
		Name string `json:"toolName"`
		ID   string `json:"toolCallId"`
	}
	if json.Unmarshal(content, &wire) != nil {
		return "", ""
	}
	_, name := knownTool(wire.Name)
	if name == "" {
		return "", ""
	}
	return name, knownCall(wire.ID)
}

// knownTool is the layer and the name of the tool that Pi calls wire, or "" for one
// that Omnigrex does not know.
func knownTool(wire string) (layer, name string) {
	if name, ours := strings.CutPrefix(wire, "omnigrex_"); ours {
		if agentevent.KnownMCPToolName(name) {
			return "mcp_client", name
		}
	} else if agentevent.KnownNativeToolName(name) {
		return "native", name
	}
	return "", ""
}

// knownCall is id, or "" if it is none of a tool call.
func knownCall(id string) string {
	if !toolID.MatchString(id) {
		return ""
	}
	return id
}

// A finished model call uses far less than these bounds. Whatever exceeds them
// is no measurement and would spoil every sum that it is in.
const (
	maximumCallTokens  = 100_000_000
	maximumCallCostUSD = 10_000
)

var modelName = regexp.MustCompile(`^[!-~]{1,128}/[!-~]{1,128}$`)

// modelUsage reads the usage that the event of a finished model call carries. It
// is nil for an event without one, as an older Agent Image sends it, and valid is
// false when the runtime reported what cannot be.
func modelUsage(content json.RawMessage) (usage *agentevent.ModelUsage, valid bool) {
	if len(content) == 0 {
		return nil, true
	}
	var wire struct {
		Call       string          `json:"call"`
		Model      string          `json:"model"`
		Input      uint64          `json:"input"`
		Output     uint64          `json:"output"`
		CacheRead  uint64          `json:"cacheRead"`
		CacheWrite uint64          `json:"cacheWrite"`
		Cost       float64         `json:"cost"`
		StartedAt  json.RawMessage `json:"startedAt"`
		DurationMS json.RawMessage `json:"durationMs"`
	}
	if json.Unmarshal(content, &wire) != nil || !toolID.MatchString(wire.Call) || !modelName.MatchString(wire.Model) {
		return nil, false
	}
	if most := max(wire.Input, wire.Output, wire.CacheRead, wire.CacheWrite); most == 0 || most > maximumCallTokens ||
		wire.Cost < 0 || wire.Cost > maximumCallCostUSD {
		return nil, false
	}
	usage = &agentevent.ModelUsage{
		Call: wire.Call, Model: wire.Model, InputTokens: wire.Input, OutputTokens: wire.Output,
		CacheReadTokens: wire.CacheRead, CacheWriteTokens: wire.CacheWrite,
	}
	// Pi reports a cost of 0 for a model that its list has no price for. The
	// shortest decimal number of the float has the digits that Pi wrote.
	if wire.Cost > 0 {
		usage.CostUSD = strconv.FormatFloat(wire.Cost, 'f', -1, 64)
	}
	// Timing is optional and decoded separately: a malformed measurement loses
	// only that value, never the tokens or the other timing measurement.
	valid = true
	if ms, ok := callMilliseconds(wire.StartedAt, 253402300799999); ok {
		if ms != nil {
			started := time.UnixMilli(*ms).UTC()
			usage.StartedAt = &started
		}
	} else {
		valid = false
	}
	var ok bool
	usage.DurationMS, ok = callMilliseconds(wire.DurationMS, 9007199254740991)
	return usage, valid && ok
}

func temporaryFilesystems(data json.RawMessage) []agentevent.TemporaryFilesystem {
	if len(data) == 0 || len(data) > 2048 {
		return nil
	}
	var samples []agentevent.TemporaryFilesystem
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&samples) != nil || len(samples) != 2 {
		return nil
	}
	for i := range samples {
		s := &samples[i]
		if s.Resource != []string{"tmp", "run-pi-agent"}[i] || s.Status != "complete" && s.Status != "unavailable" {
			return nil
		}
		for _, field := range []**float64{&s.Capacity, &s.Used, &s.Free, &s.Available, &s.Inodes, &s.FreeInodes} {
			if s.Status == "unavailable" || *field != nil && (**field < 0 || **field > 9007199254740991 || math.IsNaN(**field) || math.IsInf(**field, 0)) {
				*field = nil
			}
		}
	}
	return samples
}

// callMilliseconds accepts Pi's integer milliseconds, bounded to exact JSON
// integers (and, for start times, the supported calendar years 1970-9999).
func callMilliseconds(raw json.RawMessage, maximum int64) (*int64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, true
	}
	var value int64
	if json.Unmarshal(raw, &value) != nil || value < 0 || value > maximum {
		return nil, false
	}
	return &value, true
}
