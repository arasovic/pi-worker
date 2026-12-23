package pi

import (
	"encoding/json"
)

// Usage is Pi's own token and US dollar figures, passed through unchanged.
// CacheWrite1h and Reasoning appear only when a message reported them.
type Usage struct {
	Input        int       `json:"input"`
	Output       int       `json:"output"`
	CacheRead    int       `json:"cacheRead"`
	CacheWrite   int       `json:"cacheWrite"`
	CacheWrite1h *int      `json:"cacheWrite1h,omitempty"`
	Reasoning    *int      `json:"reasoning,omitempty"`
	TotalTokens  int       `json:"totalTokens"`
	Cost         UsageCost `json:"cost"`
}

// UsageCost is Pi's cost object.
type UsageCost struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Total      float64 `json:"total"`
}

// usageAccumulator sums the usage of the assistant messages.
//
// Pi repeats a message's cumulative figure on several frames, so the latest one
// replaces the earlier ones and is added once, at a message boundary. No
// message_update subtype is named, so a new one cannot break the count.
type usageAccumulator struct {
	total   Usage
	pending *Usage
}

// OnEvent never returns an error. A usage it cannot trust is skipped.
func (a *usageAccumulator) OnEvent(event rpcEvent) error {
	switch event.Type {
	case "message_start", "message_end":
		a.commit()
	case "message_update":
		var frame struct {
			Usage json.RawMessage `json:"usage"`
		}
		if err := json.Unmarshal(event.Raw, &frame); err != nil {
			return nil
		}
		if !usageWellFormed(frame.Usage) {
			return nil
		}
		var usage Usage
		if err := json.Unmarshal(frame.Usage, &usage); err != nil {
			return nil
		}
		if usageNegative(usage) {
			return nil
		}
		a.pending = &usage
	}
	return nil
}

// commit adds the pending figure. A message whose end never arrives is added by
// snapshot.
func (a *usageAccumulator) commit() {
	if a.pending == nil {
		return
	}
	a.add(*a.pending)
	a.pending = nil
}

// usageWellFormed requires the counts Pi always sends, so that an empty object
// cannot pass as zeros.
func usageWellFormed(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return false
	}
	for _, key := range [...]string{"input", "output", "totalTokens"} {
		if _, ok := fields[key]; !ok {
			return false
		}
	}
	return true
}

func usageNegative(usage Usage) bool {
	if usage.Input < 0 || usage.Output < 0 || usage.CacheRead < 0 || usage.CacheWrite < 0 || usage.TotalTokens < 0 {
		return true
	}
	if usage.CacheWrite1h != nil && *usage.CacheWrite1h < 0 {
		return true
	}
	if usage.Reasoning != nil && *usage.Reasoning < 0 {
		return true
	}
	return usage.Cost.Input < 0 || usage.Cost.Output < 0 || usage.Cost.CacheRead < 0 ||
		usage.Cost.CacheWrite < 0 || usage.Cost.Total < 0
}

// add keeps an optional field absent until a message reports it.
func (a *usageAccumulator) add(usage Usage) {
	a.total.Input += usage.Input
	a.total.Output += usage.Output
	a.total.CacheRead += usage.CacheRead
	a.total.CacheWrite += usage.CacheWrite
	a.total.TotalTokens += usage.TotalTokens
	a.total.Cost.Input += usage.Cost.Input
	a.total.Cost.Output += usage.Cost.Output
	a.total.Cost.CacheRead += usage.Cost.CacheRead
	a.total.Cost.CacheWrite += usage.Cost.CacheWrite
	a.total.Cost.Total += usage.Cost.Total
	if usage.CacheWrite1h != nil {
		if a.total.CacheWrite1h == nil {
			value := *usage.CacheWrite1h
			a.total.CacheWrite1h = &value
		} else {
			*a.total.CacheWrite1h += *usage.CacheWrite1h
		}
	}
	if usage.Reasoning != nil {
		if a.total.Reasoning == nil {
			value := *usage.Reasoning
			a.total.Reasoning = &value
		} else {
			*a.total.Reasoning += *usage.Reasoning
		}
	}
}

// isZero reports whether every token count and cost is zero and the optional
// fields are absent or zero.
func (u Usage) isZero() bool {
	return u.Input == 0 && u.Output == 0 && u.CacheRead == 0 && u.CacheWrite == 0 &&
		u.TotalTokens == 0 &&
		(u.CacheWrite1h == nil || *u.CacheWrite1h == 0) &&
		(u.Reasoning == nil || *u.Reasoning == 0) &&
		u.Cost.Input == 0 && u.Cost.Output == 0 && u.Cost.CacheRead == 0 &&
		u.Cost.CacheWrite == 0 && u.Cost.Total == 0
}

// snapshot returns the summed usage. It is nil when nothing or only zeros were
// reported. A run that sent a prompt cannot cost zero tokens, so the field must
// be absent. Optional fields appear only when a message reported them.
func (a *usageAccumulator) snapshot() *Usage {
	a.commit()
	if a.total.isZero() {
		return nil
	}
	total := a.total
	return &total
}

// cacheWarmAccumulator measures the cache-warm requests Pi sends on its
// own to keep the provider's prompt cache alive while a tool runs. Those
// requests cost money but carry no assistant message, so their reported
// usage is summed apart from usageAccumulator and never enters the
// assistant messages' total. It implements eventHandler.
type cacheWarmAccumulator struct {
	usageAccumulator
}

// OnEvent adds one completed cache-warm request, an entry_appended frame with a
// usage entry of kind cache_warm. Anything else, including unusable usage, is
// skipped without an error, because a measurement problem must not fail a run.
func (a *cacheWarmAccumulator) OnEvent(event rpcEvent) error {
	if event.Type != "entry_appended" {
		return nil
	}
	var frame struct {
		Entry struct {
			Type  string          `json:"type"`
			Kind  string          `json:"kind"`
			Usage json.RawMessage `json:"usage"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(event.Raw, &frame); err != nil {
		return nil
	}
	if frame.Entry.Type != "usage" || frame.Entry.Kind != "cache_warm" {
		return nil
	}
	if !usageWellFormed(frame.Entry.Usage) {
		return nil
	}
	var usage Usage
	if err := json.Unmarshal(frame.Entry.Usage, &usage); err != nil {
		return nil
	}
	if usageNegative(usage) {
		return nil
	}
	a.add(usage)
	return nil
}
