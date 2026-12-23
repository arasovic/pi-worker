package pi

import (
	"encoding/json"
	"reflect"
	"testing"
)

const zeroUsage = `{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}`

func event(typ string) rpcEvent {
	return rpcEvent{Type: typ, Raw: json.RawMessage(`{"type":"` + typ + `"}`)}
}

func messageUpdate(usage, subtype string) rpcEvent {
	return rpcEvent{Type: "message_update", Raw: json.RawMessage(`{"type":"message_update","usage":` + usage + `,"assistantMessageEvent":{"type":"` + subtype + `"}}`)}
}

// warmEntry is the frame pi 0.84 appends for one cache-warm request.
func warmEntry(usage string) rpcEvent {
	return rpcEvent{Type: "entry_appended", Raw: json.RawMessage(`{"type":"entry_appended","entry":{"type":"usage","id":"a1","parentId":"e5","timestamp":"2026-09-23T10:00:00.000Z","kind":"cache_warm","provider":"acme","model":"m-1","usage":` + usage + `}}`)}
}

func intPtr(value int) *int { return &value }

func TestUsageAccumulator(t *testing.T) {
	// The costs are binary fractions, so that their sums compare exactly.
	first := `{"input":2239,"output":63,"reasoning":19,"totalTokens":2302,"cost":{"input":0.25,"output":0.125,"cacheRead":0.5,"cacheWrite":0.25,"total":1.125}}`
	second := `{"input":268,"output":13,"cacheRead":2048,"cacheWrite":4,"reasoning":0,"totalTokens":2333,"cost":{"input":0.5,"output":0.25,"cacheRead":0.125,"cacheWrite":0.0625,"total":0.9375}}`
	small := `{"input":9,"output":2,"totalTokens":11}`
	start, end := event("message_start"), event("message_end")

	unusable := []rpcEvent{start, messageUpdate(small, "text_delta")}
	for _, usage := range []string{
		`{}`, `null`, `42`, `"x"`,
		`{"input":999,"output":999}`,
		`{"input":"999","output":1,"totalTokens":1}`,
		`{"input":-5,"output":0,"totalTokens":0}`,
		`{"input":0,"output":0,"totalTokens":0,"cost":{"input":-0.5}}`,
		`{"input":1,"output":1,"totalTokens":2,"reasoning":-1}`,
	} {
		unusable = append(unusable, messageUpdate(usage, "text_end"))
	}
	unusable = append(unusable, event("message_update"), rpcEvent{Type: "message_update", Raw: json.RawMessage(`{"usage":`)}, end)

	tests := []struct {
		name   string
		stream []rpcEvent
		want   *Usage
	}{
		{
			name:   "a provider that reports only zeros has no usage",
			stream: []rpcEvent{start, messageUpdate(zeroUsage, "thinking_start"), messageUpdate(zeroUsage, "text_end"), end},
		},
		{
			// The shape of a measured tool run: pi repeats a message's figure.
			name: "each message adds its latest figure once",
			stream: []rpcEvent{
				start, end,
				start, messageUpdate(zeroUsage, "thinking_delta"), messageUpdate(first, "thinking_end"), messageUpdate(first, "toolcall_end"), end,
				start, messageUpdate(zeroUsage, "text_start"), messageUpdate(small, "text_delta"), messageUpdate(second, "text_end"), end,
				warmEntry(second), // counted apart
			},
			want: &Usage{
				Input: 2507, Output: 76, CacheRead: 2048, CacheWrite: 4, TotalTokens: 4635, Reasoning: intPtr(19),
				Cost: UsageCost{Input: 0.75, Output: 0.375, CacheRead: 0.625, CacheWrite: 0.3125, Total: 2.0625},
			},
		},
		{
			name: "a message without an end still counts",
			stream: []rpcEvent{
				start, messageUpdate(small, "text_delta"),
				start, messageUpdate(`{"input":12,"output":4,"totalTokens":16}`, "text_delta"),
			},
			want: &Usage{Input: 21, Output: 6, TotalTokens: 27},
		},
		{name: "an unusable frame keeps the earlier figure", stream: unusable, want: &Usage{Input: 9, Output: 2, TotalTokens: 11}},
		{
			name: "optional figures are summed over the messages that have them",
			stream: []rpcEvent{
				start, messageUpdate(`{"input":1,"output":1,"cacheWrite1h":5,"reasoning":7,"totalTokens":2}`, "text_end"), end,
				start, messageUpdate(`{"input":1,"output":1,"cacheWrite1h":2,"reasoning":3,"totalTokens":2}`, "text_end"), end,
				start, messageUpdate(`{"input":1,"output":1,"totalTokens":2}`, "text_end"), end,
			},
			want: &Usage{Input: 3, Output: 3, TotalTokens: 6, CacheWrite1h: intPtr(7), Reasoning: intPtr(10)},
		},
		{
			name:   "an optional figure alone is a measurement",
			stream: []rpcEvent{start, messageUpdate(`{"input":0,"output":0,"cacheWrite1h":1,"totalTokens":0}`, "text_end"), end},
			want:   &Usage{CacheWrite1h: intPtr(1)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &usageAccumulator{}
			feed(t, a, tt.stream...)
			if got := a.snapshot(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("snapshot = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestCacheWarmAccumulator(t *testing.T) {
	first := `{"input":245,"output":1,"cacheRead":2048,"cacheWrite":0,"totalTokens":2294,"cost":{"input":0.5,"output":0.25,"cacheRead":0.125,"cacheWrite":0,"total":0.875}}`
	second := `{"input":100,"output":2,"cacheRead":1024,"cacheWrite":4,"totalTokens":1130,"cost":{"input":0.25,"output":0.0625,"cacheRead":0.0625,"cacheWrite":0.125,"total":0.5}}`
	frame := func(raw string) rpcEvent { return rpcEvent{Type: "entry_appended", Raw: json.RawMessage(raw)} }
	onlyFirst := &Usage{
		Input: 245, Output: 1, CacheRead: 2048, TotalTokens: 2294,
		Cost: UsageCost{Input: 0.5, Output: 0.25, CacheRead: 0.125, Total: 0.875},
	}

	other := []rpcEvent{
		warmEntry(first),
		messageUpdate(second, "text_end"),
		frame(`{"entry":{"type":"message","kind":"cache_warm","usage":` + second + `}}`),
		frame(`{"entry":{"type":"usage","kind":"other","usage":` + second + `}}`),
		frame(`{"entry":{"type":"usage","kind":"cache_warm"}}`),
		frame(`{"entry":`),
	}
	for _, usage := range []string{`null`, `"x"`, `{}`, `{"input":5,"output":0}`, `{"input":-1,"output":1,"totalTokens":0}`} {
		other = append(other, warmEntry(usage))
	}

	tests := []struct {
		name   string
		stream []rpcEvent
		want   *Usage
	}{
		{
			name: "warm requests add up",
			stream: []rpcEvent{
				warmEntry(first),
				frame(`{"entry":{"type":"usage","kind":"cache_warm","note":"extension override","usage":` + second + `}}`),
			},
			want: &Usage{
				Input: 345, Output: 3, CacheRead: 3072, CacheWrite: 4, TotalTokens: 3424,
				Cost: UsageCost{Input: 0.75, Output: 0.3125, CacheRead: 0.1875, CacheWrite: 0.125, Total: 1.375},
			},
		},
		{name: "anything else adds nothing", stream: other, want: onlyFirst},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &cacheWarmAccumulator{}
			feed(t, a, tt.stream...)
			if got := a.snapshot(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("snapshot = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// Usage goes into the result document, which leaves out what pi never sent.
func TestUsageDocument(t *testing.T) {
	got, err := json.Marshal(Usage{Input: 1, Output: 2, TotalTokens: 3})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"input":1,"output":2,"cacheRead":0,"cacheWrite":0,"totalTokens":3,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}`
	if string(got) != want {
		t.Errorf("document = %s, want %s", got, want)
	}
}
