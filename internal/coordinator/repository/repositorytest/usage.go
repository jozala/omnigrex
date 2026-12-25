package repositorytest

import (
	"errors"
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runModelCalls checks the finished model calls and their sums (UI-Q34).
func runModelCalls(t *testing.T, binding Binding) {
	record := func(t *testing.T, repositories repository.Repositories, call repository.ModelCall) {
		t.Helper()
		if err := repositories.ModelCalls.Record(t.Context(), call); err != nil {
			t.Fatalf("Record(%+v) error = %v", call, err)
		}
	}
	used := func(input uint64, cost string) repository.Usage {
		return repository.Usage{InputTokens: input, OutputTokens: 2 * input, CacheReadTokens: 3 * input, CacheWriteTokens: 4 * input, CostUSD: cost}
	}

	t.Run("ModelCallsAreSummedExactlyAndCountOnce", func(t *testing.T) {
		repositories := binding.Open(t)
		first, second := create(t, repositories, "work-item-1"), create(t, repositories, "work-item-2")
		call := func(item repository.WorkItem, stage, turn, id, model string, usage repository.Usage) repository.ModelCall {
			return repository.ModelCall{WorkItem: item.ID, Stage: stage, Turn: turn, Call: id, Model: model, Usage: usage}
		}
		for _, call := range []repository.ModelCall{
			call(first, "review", "turn-2", "call-1", "p/a", used(5, "")),
			call(first, "develop", "turn-1", "call-1", "p/a", used(1, "0.1")),
			// The same call again, whatever it says now.
			call(first, "develop", "turn-1", "call-1", "p/a", used(1, "0.1")),
			call(first, "develop", "turn-1", "call-1", "p/b", used(900, "900")),
			call(first, "develop", "turn-1", "call-2", "p/a", used(1, "0.2")),
			call(first, "develop", "turn-1", "call-3", "p/a", used(1, "0.00000000000000000001")),
			call(first, "develop", "turn-1", "call-4", "p/a", used(1, "")),
			call(first, "develop", "turn-1", "call-5", "p/B", used(7, "")),
			call(second, "develop", "turn-3", "call-1", "p/a", used(9, "3")),
		} {
			record(t, repositories, call)
		}
		firstSums := []repository.ModelUsage{
			{WorkItem: first.Number, Stage: "develop", Model: "p/B", Usage: used(7, "")},
			{WorkItem: first.Number, Stage: "develop", Model: "p/a", Usage: used(4, "0.30000000000000000001")},
			{WorkItem: first.Number, Stage: "review", Model: "p/a", Usage: used(5, "")},
		}
		both := append(firstSums[:3:3], repository.ModelUsage{WorkItem: second.Number, Stage: "develop", Model: "p/a", Usage: used(9, "3")})
		for _, tc := range []struct {
			workItems []int64
			want      []repository.ModelUsage
		}{
			{[]int64{first.Number}, firstSums}, {[]int64{second.Number, first.Number}, both}, {nil, nil}, {[]int64{second.Number + 1}, nil},
		} {
			got, err := repositories.ModelCalls.Sum(t.Context(), tc.workItems)
			if err != nil || len(got) != len(tc.want) || len(got) > 0 && !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Sum(%v) = (%+v, %v), want %+v", tc.workItems, got, err, tc.want)
			}
		}
	})

	t.Run("AModelCallIsComplete", func(t *testing.T) {
		repositories := binding.Open(t)
		item := create(t, repositories, "work-item-1")
		whole := repository.ModelCall{WorkItem: item.ID, Stage: "develop", Turn: "turn-1", Call: "call-1", Model: "p/a", Usage: used(1, "1")}
		for name, spoil := range map[string]func(*repository.ModelCall){
			"no Work Item":    func(call *repository.ModelCall) { call.WorkItem = "" },
			"no Stage":        func(call *repository.ModelCall) { call.Stage = "" },
			"no Turn":         func(call *repository.ModelCall) { call.Turn = "" },
			"no identity":     func(call *repository.ModelCall) { call.Call = "" },
			"a zero byte":     func(call *repository.ModelCall) { call.Model = "p/\x00" },
			"a negative cost": func(call *repository.ModelCall) { call.Usage.CostUSD = "-1" },
			"an exponent":     func(call *repository.ModelCall) { call.Usage.CostUSD = "1e-7" },
			"no number":       func(call *repository.ModelCall) { call.Usage.CostUSD = "NaN" },
		} {
			call := whole
			spoil(&call)
			if err := repositories.ModelCalls.Record(t.Context(), call); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Record() of a call with %s error = %v, want ErrInvalid", name, err)
			}
		}
		unknown := whole
		unknown.WorkItem = "work-item-9"
		if err := repositories.ModelCalls.Record(t.Context(), unknown); err == nil {
			t.Error("Record() of a call of an unknown Work Item succeeded")
		}
	})
}
