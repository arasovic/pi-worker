package pi

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// transcriptAccumulator keeps the assistant text as it streams and how the
// latest assistant message ended, so a run that ends without a final answer can
// still report both.
//
// Only text_delta is text. thinking_delta is not the answer, and a renamed
// subtype costs the partial text but can never produce a wrong one. A run is
// often cut off during a tool call, when the current message is empty, so the
// previous message that had text is kept too. Both share one maxFrameBytes
// budget, and the oldest bytes go first.
type transcriptAccumulator struct {
	// storage holds mostRecent followed by text, and both are views into it.
	storage    []byte
	mostRecent []byte // the last earlier message that had text
	text       []byte // the message in flight

	// The latest assistant message. These record whether it ended with stopReason
	// "error", Pi's errorMessage for that, and whether it had content but no text.
	hasAssistantError    bool
	assistantErrorText   string
	assistantWithoutText bool

	// Counts that show whether a later turn produced anything.
	assistantMessages int
	textDeltas        int
}

// OnEvent never returns an error. An unreadable frame adds nothing.
func (a *transcriptAccumulator) OnEvent(event rpcEvent) error {
	switch event.Type {
	case "message_start":
		a.startMessage(event.Raw)
	case "message_update":
		a.updateMessage(event.Raw)
	case "message_end":
		a.endMessage(event.Raw)
	}
	return nil
}

func (a *transcriptAccumulator) startMessage(raw json.RawMessage) {
	var frame struct {
		Message json.RawMessage `json:"message"`
	}
	// Only a new assistant message replaces how the last one ended.
	if json.Unmarshal(raw, &frame) == nil {
		if assistant, _, _, _ := parseAssistantMessage(frame.Message); assistant {
			a.hasAssistantError = false
			a.assistantErrorText = ""
			a.assistantWithoutText = false
			a.assistantMessages++
		}
	}
	// A message without text, such as a tool call, keeps the remembered one.
	if len(a.text) == 0 {
		a.text = a.storage[len(a.storage):len(a.storage)]
		return
	}
	// The finished message moves to the front and becomes the remembered one.
	length := copy(a.storage, a.text)
	a.storage = a.storage[:length]
	a.mostRecent = a.storage
	a.text = a.storage[length:length]
}

func (a *transcriptAccumulator) updateMessage(raw json.RawMessage) {
	var frame struct {
		AssistantMessageEvent *struct {
			Type  string          `json:"type"`
			Delta json.RawMessage `json:"delta"`
		} `json:"assistantMessageEvent"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return
	}
	update := frame.AssistantMessageEvent
	if update == nil || update.Type != "text_delta" {
		return
	}
	var delta string
	if json.Unmarshal(update.Delta, &delta) == nil {
		a.appendDelta(delta)
	}
}

// endMessage records how a complete assistant message ended. Pi's error text
// is kept as it is. A missing stopReason clears an older error.
func (a *transcriptAccumulator) endMessage(raw json.RawMessage) {
	var frame struct {
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return
	}
	assistant, stopReason, validStopReason, errorMessage := parseAssistantMessage(frame.Message)
	if !assistant {
		return
	}
	a.hasAssistantError = validStopReason && stopReason == "error"
	a.assistantWithoutText = assistantContentHasNoText(frame.Message)
	a.assistantErrorText = ""
	if a.hasAssistantError {
		a.assistantErrorText = errorMessage
	}
}

// appendDelta adds streamed text within the byte budget, dropping the oldest
// text first.
func (a *transcriptAccumulator) appendDelta(delta string) {
	if delta == "" {
		return
	}
	a.textDeltas++
	// encoding/json already repairs invalid UTF-8. This covers other callers.
	if !utf8.ValidString(delta) {
		delta = string([]rune(delta))
	}
	if len(delta) >= maxFrameBytes {
		a.storage = a.storage[:0]
		a.mostRecent = a.storage
		a.text = a.storage
		delta = utf8Suffix(delta, maxFrameBytes)
	} else if need := len(a.storage) + len(delta) - maxFrameBytes; need > 0 {
		a.dropPrefix(need)
	}
	a.ensureCapacity(len(a.storage) + len(delta))
	a.storage = append(a.storage, delta...)
	a.setViews()
}

// ensureCapacity grows storage by doubling. append alone could allocate past
// maxFrameBytes.
func (a *transcriptAccumulator) ensureCapacity(required int) {
	if required <= cap(a.storage) {
		return
	}
	newCap := cap(a.storage) * 2
	if newCap < required {
		newCap = required
	}
	if newCap > maxFrameBytes {
		newCap = maxFrameBytes
	}
	grown := make([]byte, len(a.storage), newCap)
	copy(grown, a.storage)
	a.storage = grown
	a.setViews()
}

// dropPrefix removes at least want bytes, up to the next rune boundary.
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

// utf8Suffix returns the longest suffix within max bytes that splits no rune.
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

// assistantContentHasNoText reports whether the message has a content array
// without any non-blank text part. Any other shape of content reports false.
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

// parseAssistantMessage reads a message whose role is "assistant".
// validStopReason tells a missing or mistyped stopReason apart.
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

func (a *transcriptAccumulator) assistantError() bool {
	return a.hasAssistantError
}

func (a *transcriptAccumulator) latestAssistantWithoutText() bool {
	return a.assistantWithoutText
}

func (a *transcriptAccumulator) assistantErrorMessage() string {
	return a.assistantErrorText
}

// assistantMessageCount counts the assistant messages that have started.
func (a *transcriptAccumulator) assistantMessageCount() int {
	return a.assistantMessages
}

// textDeltaCount counts the text deltas taken in. Unlike the text itself it
// cannot be rewritten by eviction.
func (a *transcriptAccumulator) textDeltaCount() int {
	return a.textDeltas
}

// snapshot returns the text of the message in flight, or else the last earlier
// text, or "".
func (a *transcriptAccumulator) snapshot() string {
	if len(a.text) > 0 {
		return string(a.text)
	}
	return string(a.mostRecent)
}
