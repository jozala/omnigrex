package repository

import (
	"context"
	"math/big"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Usage is what model calls used (UI-Q34). No token is in two of the counts.
type Usage struct {
	InputTokens, OutputTokens, CacheReadTokens, CacheWriteTokens uint64
	// CostUSD is the estimate of the agent runtime in US dollars, as an exact
	// decimal number such as 0.0123, or "" when no call had a price.
	CostUSD string
}

// Plus is the exact sum of usage and other. Calls without a price add nothing to
// the cost of the others.
func (usage Usage) Plus(other Usage) Usage {
	sum := Usage{
		InputTokens: usage.InputTokens + other.InputTokens, OutputTokens: usage.OutputTokens + other.OutputTokens,
		CacheReadTokens: usage.CacheReadTokens + other.CacheReadTokens, CacheWriteTokens: usage.CacheWriteTokens + other.CacheWriteTokens,
		CostUSD: usage.CostUSD + other.CostUSD,
	}
	if usage.CostUSD != "" && other.CostUSD != "" {
		left, _ := new(big.Rat).SetString(usage.CostUSD)
		right, _ := new(big.Rat).SetString(other.CostUSD)
		left.Add(left, right)
		digits, _ := left.FloatPrec()
		sum.CostUSD = left.FloatString(digits)
	}
	return sum
}

// ModelCall is one finished model call: Call identifies it within Turn, which ran
// Stage of the Work Item WorkItem, and Model is the model with its provider.
type ModelCall struct {
	WorkItem, Stage, Turn, Call, Model string
	Usage                              Usage
	// Nil timing is unknown (older images, retained calls, or summary calls).
	StartedAt  *time.Time
	DurationMS *int64
}

// ModelUsage is what all calls of Model in the Turns of Stage used, in all
// Attempts of the Work Item with the number WorkItem.
type ModelUsage struct {
	WorkItem     int64
	Stage, Model string
	Usage        Usage
}

// ModelCalls stores the finished model calls of all Turns forever (UI-Q46), and
// each by itself, so that one that is recorded again counts once (decision 0112).
type ModelCalls interface {
	// Record stores call, whatever became of its Turn. One that is stored already
	// stays as it is. A call of an unknown Work Item is an error.
	Record(ctx context.Context, call ModelCall) error
	// Sum adds up the calls of the Work Items with the numbers workItems, by Work
	// Item, Stage, and model, in this order. What has no call is not in it.
	Sum(ctx context.Context, workItems []int64) ([]ModelUsage, error)
}

var decimalNumber = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// ValidateModelCall checks call before a binding stores it.
func ValidateModelCall(call ModelCall) error {
	for _, text := range []string{call.WorkItem, call.Stage, call.Turn, call.Call, call.Model} {
		if text == "" || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return invalid("a model call names its Work Item, its Stage, its Turn, itself, and its model")
		}
	}
	if call.Usage.CostUSD != "" && !decimalNumber.MatchString(call.Usage.CostUSD) {
		return invalid("the cost of a model call is a decimal number")
	}
	return nil
}
