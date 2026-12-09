package api

import (
	"sort"
	"strings"
)


const usageEventType = "usage"

const subagentEventPrefix = "subagent."

type usageTotals struct {
	input  int
	output int
	cached int

	fallbackInput  int
	fallbackOutput int
	fallbackCached int
}

func (t usageTotals) withEvent(eventType string, input, output, cached int) usageTotals {
	if strings.HasPrefix(eventType, subagentEventPrefix) {
		return t
	}
	if eventType == usageEventType {
		t.fallbackInput += input
		t.fallbackOutput += output
		t.fallbackCached += cached
		return t
	}
	if input > 0 {
		t.input += input
	}
	if output > 0 {
		t.output += output
	}
	if cached > 0 {
		t.cached += cached
	}
	return t
}

func (t usageTotals) settled() usageTotals {
	if t.input > 0 || t.output > 0 || t.cached > 0 {
		return usageTotals{input: t.input, output: t.output, cached: t.cached}
	}
	return usageTotals{
		input:  t.fallbackInput,
		output: t.fallbackOutput,
		cached: t.fallbackCached,
	}
}

type modelUsage struct {
	Model string `json:"model"`
	usageTotals
}

type modelLedger struct {
	entries map[string]usageTotals
}

func (l *modelLedger) add(model string, input, output, cached int) {
	if input == 0 && output == 0 && cached == 0 {
		return
	}
	if l.entries == nil {
		l.entries = make(map[string]usageTotals)
	}
	key := strings.TrimSpace(model)
	cur := l.entries[key]
	if input > 0 {
		cur.input += input
	}
	if output > 0 {
		cur.output += output
	}
	if cached > 0 {
		cur.cached += cached
	}
	l.entries[key] = cur
}

func (l *modelLedger) settle(total usageTotals, fallbackModel string) []modelUsage {
	sum := usageTotals{}
	for _, e := range l.entries {
		sum.input += e.input
		sum.output += e.output
		sum.cached += e.cached
	}

	keys := make([]string, 0, len(l.entries))
	for k := range l.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	fallback := strings.TrimSpace(fallbackModel)

	if len(keys) == 0 {
		if total.input == 0 && total.output == 0 && total.cached == 0 {
			return nil
		}
		return []modelUsage{{Model: fallback, usageTotals: total}}
	}

	gap := usageTotals{
		input:  total.input - sum.input,
		output: total.output - sum.output,
		cached: total.cached - sum.cached,
	}
	if gap.input < 0 || gap.output < 0 || gap.cached < 0 {
		return []modelUsage{{Model: fallback, usageTotals: total}}
	}

	out := make([]modelUsage, 0, len(keys)+1)
	for _, k := range keys {
		entry := l.entries[k]
		label := k
		if label == "" && fallback != "" {
			label = fallback
		}
		merged := false
		for i := range out {
			if out[i].Model == label {
				out[i].input += entry.input
				out[i].output += entry.output
				out[i].cached += entry.cached
				merged = true
				break
			}
		}
		if merged {
			continue
		}
		out = append(out, modelUsage{Model: label, usageTotals: entry})
	}
	if gap.input > 0 || gap.output > 0 || gap.cached > 0 {
		merged := false
		for i := range out {
			if out[i].Model == fallback {
				out[i].input += gap.input
				out[i].output += gap.output
				out[i].cached += gap.cached
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, modelUsage{
				Model:       fallback,
				usageTotals: gap,
			})
		}
	}
	return out
}
