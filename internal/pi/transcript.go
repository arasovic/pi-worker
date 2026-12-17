package pi

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// transcriptAccumulator is the worker's salvage record of assistant text and
// the stable terminal classification as they stream. It implements
// EventHandler, appending the delta of every text_delta message_update frame,
// and retaining an assistant message's stopReason and, for an error stop, the
// errorMessage beside it at message_end. A run that ends without a final text
// — timed out, cancelled, or failed before settlement — can therefore report
// text already produced, a stable assistant error, and Pi's own error text.
// The client calls OnEvent from its single driving goroutine,
// matching the client's single-flight contract, so the accumulator needs no
// locking.
//
// Unlike usageAccumulator it must name a subtype: usage is reported on
// whichever end frame carries numbers, so that accumulator deliberately names
// no subtype and an unobserved subtype cannot break it. Text is carried on one
// specific frame type, so this accumulator names text_delta by exact string
// instead. The consequence is stated plainly: a renamed or additional
// text-carrying subtype yields empty partial text, never wrong text — a frame
// whose subtype is not text_delta is skipped, never guessed at. thinking_delta
// also carries a delta and is deliberately not accumulated: reasoning is not
// the answer, and it is not the worker's to report.
//
// The snapshot is the text the run had produced up to the interruption, not
// the last message's identity: most recent text wins, in-flight text first.
// A real run interleaves output and tool calls, so the message in flight when
// a run ends early is usually the tool call and its text buffer is empty. On
// message_start the text the ending message carried is therefore remembered
// instead of discarded, and snapshot returns the in-flight message's text
// when it carries any, otherwise the most recent remembered text.
//
// Both retained messages share one MaxFrameBytes budget, measured in UTF-8
// bytes. When a delta would exceed the budget, the oldest retained text is
// evicted first; if the current message itself is too large, its oldest prefix
// is evicted as well. Excess text therefore never remains queued for later,
// and eviction is always on a UTF-8 boundary. One lazily grown byte store
// avoids repeated string concatenation and never allocates in proportion to
// the unbounded stream.
type transcriptAccumulator struct {
	// text is the in-flight message's accumulated text_delta content. It is
	// a view into storage, immediately following mostRecent.
	text []byte
	// mostRecent is the text of the most recent message that carried text
	// before the in-flight one, remembered at message_start. It is a view
	// into the same storage as text.
	mostRecent []byte
	// storage contains mostRecent followed by text and has at most
	// MaxFrameBytes bytes. It grows geometrically up to the aggregate budget,
	// so short streams do not pay for the full ceiling up front.
	storage []byte
	// hasAssistantError records only whether the latest assistant message
	// ended with the stable error stopReason. The stopReason text itself is
	// not retained; the errorMessage beside an error stop is kept verbatim
	// so the worker can report Pi's own failure text.
	hasAssistantError bool
	// assistantErrorText is the errorMessage of the latest assistant message
	// whose stopReason was "error", or "" when that message carried none. It
	// is Pi's own text, reported verbatim by the worker and never classified
	// or rewritten; a newer assistant message clears it exactly as it clears
	// hasAssistantError.
	assistantErrorText string
	// assistantWithoutText records whether the latest assistant message_end
	// had an array content with no non-blank text part.
	assistantWithoutText bool
	// assistantMessages counts every valid assistant message boundary observed
	// (one per assistant message_start). It is the worker's evidence that a
	// retried turn produced a newer assistant message: the count after a turn
	// is greater than the count recorded before the continuation prompt was
	// sent. Only the count is retained, never message content.
	assistantMessages int
	// textDeltas counts every non-empty text_delta frame retained. The worker
	// reads it before and after the wrap-up prompt: a rise proves the wrap-up
	// turn streamed report text even when comparing snapshot strings would be
	// ambiguous after eviction. Only the count is retained, never content.
	textDeltas int
}

// OnEvent tracks one message boundary, text-delivery frame, or assistant
// stopReason. It never returns an error: per the EventHandler contract an
// error is a protocol violation that fails the whole client, and a salvage
// feature must never fail a run that otherwise worked. message_start promotes
// the ending message's text into mostRecent when it carried any, then starts
// the new message's buffer empty. A message_update appends its delta only when
// the assistantMessageEvent type is exactly "text_delta", so thinking and
// tool-call deltas contribute nothing. A malformed, missing, null, or
// unparseable frame contributes nothing and returns nil.
func (a *transcriptAccumulator) OnEvent(event Event) error {
	switch event.Type {
	case "message_start":
		// Only a valid assistant boundary starts a newer assistant message.
		// Other message kinds must not erase an error classification that
		// still belongs to the latest assistant turn.
		var frame struct {
			Message json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal(event.Raw, &frame); err == nil {
			if assistant, _, _, _ := parseAssistantMessage(frame.Message); assistant {
				a.hasAssistantError = false
				a.assistantErrorText = ""
				a.assistantWithoutText = false
				a.assistantMessages++
			}
		}
		if len(a.text) > 0 {
			// Compact the current message to the beginning of the shared
			// store and make it the remembered message. Built-in copy handles
			// the overlapping source and destination without allocation.
			textLen := len(a.text)
			copy(a.storage[:textLen], a.text)
			a.storage = a.storage[:textLen]
			a.mostRecent = a.storage
			a.text = a.storage[textLen:textLen]
		} else {
			// Keep the last non-empty message when a tool or empty message
			// starts. The empty in-flight view remains at the store's end.
			a.text = a.storage[len(a.storage):len(a.storage)]
		}
	case "message_update":
		var frame struct {
			AssistantMessageEvent *struct {
				Type  string          `json:"type"`
				Delta json.RawMessage `json:"delta"`
			} `json:"assistantMessageEvent"`
		}
		if err := json.Unmarshal(event.Raw, &frame); err != nil {
			return nil
		}
		if frame.AssistantMessageEvent == nil || frame.AssistantMessageEvent.Type != "text_delta" {
			return nil
		}
		var delta string
		if err := json.Unmarshal(frame.AssistantMessageEvent.Delta, &delta); err != nil {
			return nil
		}
		a.appendDelta(delta)
	case "message_end":
		// message_end.message is Pi's authoritative complete assistant
		// message. Keep its stable stopReason classification and, when that
		// stop is an error, the errorMessage beside it: Pi's own failure text
		// is reported verbatim rather than classified or rewritten. A known
		// assistant message with a missing or malformed stopReason explicitly
		// clears the old classification rather than inheriting it.
		var frame struct {
			Message json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal(event.Raw, &frame); err != nil {
			return nil
		}
		if assistant, stopReason, validStopReason, errorMessage := parseAssistantMessage(frame.Message); assistant {
			a.hasAssistantError = validStopReason && stopReason == "error"
			a.assistantWithoutText = assistantContentHasNoText(frame.Message)
			if a.hasAssistantError {
				a.assistantErrorText = errorMessage
			} else {
				a.assistantErrorText = ""
			}
		}
	}
	return nil
}

// appendDelta appends one already-decoded text_delta while keeping the
// aggregate store bounded. It discards old retained bytes before current text,
// and only then discards a prefix of the incoming delta if that delta alone is
// larger than the budget. JSON decoding guarantees a valid UTF-8 string; the
// boundary helper also makes this invariant explicit.
func (a *transcriptAccumulator) appendDelta(delta string) {
	if delta == "" {
		return
	}
	a.textDeltas++
	if !utf8.ValidString(delta) {
		// encoding/json replaces invalid UTF-8 while decoding strings. Keep
		// this guard for callers that construct an Event with a custom
		// decoder: a salvage buffer must never expose invalid UTF-8.
		delta = string([]rune(delta))
	}
	if len(delta) >= MaxFrameBytes {
		// The incoming delta alone fills the budget. Drop all prior text
		// and retain its largest valid UTF-8 suffix.
		a.storage = a.storage[:0]
		a.mostRecent = a.storage
		a.text = a.storage
		delta = utf8Suffix(delta, MaxFrameBytes)
	} else if need := len(a.storage) + len(delta) - MaxFrameBytes; need > 0 {
		// Drop enough old text that the whole delta can be copied without
		// growing storage. dropPrefix may advance a little farther to
		// reach a UTF-8 boundary, leaving a few budget bytes unused.
		a.dropPrefix(need)
	}
	a.ensureCapacity(len(a.storage) + len(delta))
	a.storage = append(a.storage, delta...)
	a.setViews()
}

// ensureCapacity grows storage explicitly so append never selects a capacity
// beyond MaxFrameBytes. The initial allocation is exactly the first required
// length; subsequent allocations double geometrically, subject to the bound.
func (a *transcriptAccumulator) ensureCapacity(required int) {
	if required <= cap(a.storage) {
		return
	}
	newCap := cap(a.storage) * 2
	if newCap < required {
		newCap = required
	}
	if newCap > MaxFrameBytes {
		newCap = MaxFrameBytes
	}
	grown := make([]byte, len(a.storage), newCap)
	copy(grown, a.storage)
	a.storage = grown
	a.setViews()
}

// dropPrefix removes at least want bytes from the aggregate, advancing to a
// UTF-8 rune boundary. The aggregate is mostRecent followed by text, so this
// naturally evicts the remembered message before the in-flight message.
func (a *transcriptAccumulator) dropPrefix(want int) {
	if want <= 0 || len(a.storage) == 0 {
		return
	}
	if want > len(a.storage) {
		want = len(a.storage)
	}
	cut := want
	for cut < len(a.storage) && !utf8.RuneStart(a.storage[cut]) {
		cut++
	}
	recentLen := len(a.mostRecent)
	if cut < recentLen {
		recentLen -= cut
	} else {
		recentLen = 0
	}
	copy(a.storage, a.storage[cut:])
	a.storage = a.storage[:len(a.storage)-cut]
	a.mostRecent = a.storage[:recentLen]
	a.text = a.storage[recentLen:]
}

// setViews restores the two logical message slices after storage moves.
func (a *transcriptAccumulator) setViews() {
	mostRecentLen := len(a.mostRecent)
	if mostRecentLen > len(a.storage) {
		mostRecentLen = len(a.storage)
	}
	a.mostRecent = a.storage[:mostRecentLen]
	a.text = a.storage[mostRecentLen:]
}

// utf8Suffix returns the largest valid UTF-8 suffix no longer than max bytes.
// It never splits a rune, so a budget that falls inside a rune can leave a
// few bytes unused rather than returning invalid text.
func utf8Suffix(value string, max int) string {
	if len(value) <= max {
		return value
	}
	start := len(value) - max
	for start < len(value) && !utf8.RuneStart(value[start]) {
		start++
	}
	return value[start:]
}

// assistantContentHasNoText reports true only when the message has array
// content without a non-blank text part. Unknown content preserves existing behavior.
func assistantContentHasNoText(raw json.RawMessage) bool {
	var message struct {
		Content json.RawMessage `json:"content"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &message) != nil {
		return false
	}
	trimmed := strings.TrimSpace(string(message.Content))
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return false
	}
	var parts []json.RawMessage
	if json.Unmarshal(message.Content, &parts) != nil {
		return false
	}
	for _, part := range parts {
		var content struct {
			Type json.RawMessage `json:"type"`
			Text json.RawMessage `json:"text"`
		}
		if json.Unmarshal(part, &content) != nil {
			continue
		}
		var partType, text string
		if json.Unmarshal(content.Type, &partType) != nil || partType != "text" {
			continue
		}
		if json.Unmarshal(content.Text, &text) == nil && strings.TrimSpace(text) != "" {
			return false
		}
	}
	return true
}

// parseAssistantMessage accepts only an object whose role is the exact string
// "assistant". It separately reports whether stopReason was a string, so a
// missing or mistyped stopReason cannot preserve an older assistant error, and
// carries the errorMessage string when one is present. A missing, null, or
// mistyped errorMessage yields the empty string.
func parseAssistantMessage(raw json.RawMessage) (assistant bool, stopReason string, validStopReason bool, errorMessage string) {
	var message struct {
		Role         json.RawMessage `json:"role"`
		StopReason   json.RawMessage `json:"stopReason"`
		ErrorMessage json.RawMessage `json:"errorMessage"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &message) != nil {
		return false, "", false, ""
	}
	var role string
	if json.Unmarshal(message.Role, &role) != nil || role != "assistant" {
		return false, "", false, ""
	}
	if len(message.ErrorMessage) > 0 && string(message.ErrorMessage) != "null" {
		_ = json.Unmarshal(message.ErrorMessage, &errorMessage)
	}
	if len(message.StopReason) == 0 || string(message.StopReason) == "null" || json.Unmarshal(message.StopReason, &stopReason) != nil {
		return true, "", false, errorMessage
	}
	return true, stopReason, true, errorMessage
}

// assistantError reports the stable assistant stopReason that Pi uses when
// the model/provider turn fails.
func (a *transcriptAccumulator) assistantError() bool {
	return a.hasAssistantError
}

// latestAssistantWithoutText reports whether the latest assistant message_end
// carried known array content without non-blank text.
func (a *transcriptAccumulator) latestAssistantWithoutText() bool {
	return a.assistantWithoutText
}

// assistantErrorMessage reports the errorMessage Pi attached to the latest
// assistant message's stable error stop, or "" when that message carried
// none. It is Pi's own failure text, reported verbatim by the worker; a newer
// assistant message replaces it.
func (a *transcriptAccumulator) assistantErrorMessage() string {
	return a.assistantErrorText
}

// assistantMessageCount reports how many valid assistant messages have
// started. The worker records it before a continuation prompt and compares it
// afterwards: an unchanged count proves the retried turn produced no newer
// assistant message, so the run's stop is the earlier turn's. It exposes a
// count, never message content.
func (a *transcriptAccumulator) assistantMessageCount() int {
	return a.assistantMessages
}

// textDeltaCount reports how many non-empty text_delta frames have been
// retained. The worker records it before the wrap-up prompt and reads it again
// after that turn's settlement wait: any rise means the turn streamed report
// text, without comparing snapshot strings that eviction can rewrite.
func (a *transcriptAccumulator) textDeltaCount() int {
	return a.textDeltas
}

// snapshot returns the in-flight message's text when it carries any,
// and otherwise the most recent remembered text, or "" when no
// text_delta frame at all was observed. The empty string is the honest
// absence: no text was seen, so the caller reports none.
func (a *transcriptAccumulator) snapshot() string {
	if len(a.text) > 0 {
		return string(a.text)
	}
	return string(a.mostRecent)
}
