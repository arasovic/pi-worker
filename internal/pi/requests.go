package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/arasovic/pi-worker/internal/piversion"
)

// query sends req and returns the data of a successful response. A rejection
// means Pi is not ready.
func (c *rpcClient) query(ctx context.Context, req request) (json.RawMessage, error) {
	response, err := c.roundTrip(ctx, req)
	if err != nil {
		return nil, err
	}
	if !*response.Success {
		return nil, &ReadinessError{Message: req.Type + ": " + responseDetail(response)}
	}
	return response.Data, nil
}

// command sends req and returns the data of a successful response. A rejection
// fails the task.
func (c *rpcClient) command(ctx context.Context, req request) (json.RawMessage, error) {
	response, err := c.roundTrip(ctx, req)
	if err != nil {
		return nil, err
	}
	if !*response.Success {
		return nil, typedRequestRejection(req.Type, response)
	}
	return response.Data, nil
}

// typedRequestRejection is the task failure for a rejected command.
func typedRequestRejection(kind string, response *wireResponse) error {
	return &TaskError{Message: kind + ": " + responseDetail(response)}
}

func responseDetail(response *wireResponse) string {
	if response.Error != "" {
		return response.Error
	}
	return "pi returned no error detail"
}

// GetAvailableModels requests the current available-model catalog. Entries
// this build cannot name are returned as they are, for the caller to skip.
func (c *rpcClient) GetAvailableModels(ctx context.Context) ([]ModelProjection, error) {
	data, err := c.query(ctx, request{Type: requestGetAvailableModels})
	var transportErr *transportError
	if errors.As(err, &transportErr) {
		return nil, &ReadinessError{Message: fmt.Sprintf("pi exited before returning the model catalog; verify Pi %s compatibility and provider login", piversion.VerifiedVersion)}
	}
	if err != nil {
		return nil, err
	}
	return parseModels(data)
}

// SetModel activates the exact catalog model and checks Pi confirms that one.
func (c *rpcClient) SetModel(ctx context.Context, provider, modelID string) error {
	data, err := c.query(ctx, request{Type: requestSetModel, Provider: provider, ModelID: modelID})
	if err != nil {
		return err
	}
	return checkConfirmedModel(data, ModelProjection{Provider: provider, ID: modelID})
}

// GetAvailableThinkingLevels returns the thinking levels of the active model.
func (c *rpcClient) GetAvailableThinkingLevels(ctx context.Context) ([]ThinkingLevel, error) {
	data, err := c.query(ctx, request{Type: requestGetAvailableThinkingLevels})
	if err != nil {
		return nil, err
	}
	return parseThinkingLevels(data)
}

// SetThinkingLevel asks Pi to apply one level. A rejection is its own error
// type, so the worker can keep Pi's default.
func (c *rpcClient) SetThinkingLevel(ctx context.Context, level ThinkingLevel) error {
	if _, ok := ParseThinkingLevel(string(level)); !ok {
		return fmt.Errorf("invalid thinking level %q", level)
	}
	response, err := c.roundTrip(ctx, request{Type: requestSetThinkingLevel, Level: level})
	if err != nil {
		return err
	}
	if !*response.Success {
		return &thinkingLevelRejectedError{Level: level}
	}
	return nil
}

// GetState returns the active model, its thinking level, and the session file
// if Pi reports one.
func (c *rpcClient) GetState(ctx context.Context) (sessionState, error) {
	data, err := c.query(ctx, request{Type: requestGetState})
	if err != nil {
		return sessionState{}, err
	}
	return parseState(data)
}

// Prompt submits one message. Success only means Pi accepted it. The turn ends
// with the agent_settled event.
func (c *rpcClient) Prompt(ctx context.Context, message string) error {
	c.awaitingSettled, c.settled = true, false
	_, err := c.command(ctx, request{Type: requestPrompt, Message: message})
	if err != nil {
		c.awaitingSettled = false
	}
	return err
}

// Abort stops the running turn.
func (c *rpcClient) Abort(ctx context.Context) error {
	_, err := c.command(ctx, request{Type: requestAbort})
	return err
}

// GetLastAssistantText returns the final assistant text, or "" when there is none.
func (c *rpcClient) GetLastAssistantText(ctx context.Context) (string, error) {
	data, err := c.command(ctx, request{Type: requestGetLastAssistantText})
	if err != nil {
		return "", err
	}
	return parseAssistantText(data)
}

// The parsers below are strict. Anything Pi does not document is a protocol
// violation.

func parseModels(data json.RawMessage) ([]ModelProjection, error) {
	if isAbsent(data) {
		return nil, newProtocolError("get_available_models data must be an object with a models array")
	}
	var object struct {
		Models []ModelProjection `json:"models"`
	}
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, newProtocolError("malformed get_available_models data: %v", err)
	}
	if object.Models == nil {
		return nil, newProtocolError("get_available_models data missing models array")
	}
	return object.Models, nil
}

func checkConfirmedModel(data json.RawMessage, want ModelProjection) error {
	if isAbsent(data) {
		return newProtocolError("set_model data must be an object with provider and id")
	}
	var got ModelProjection
	if err := json.Unmarshal(data, &got); err != nil {
		return newProtocolError("malformed set_model data: %v", err)
	}
	if got != want {
		return newProtocolError("set_model confirmed %q/%q, expected %q/%q", got.Provider, got.ID, want.Provider, want.ID)
	}
	return nil
}

func parseThinkingLevels(data json.RawMessage) ([]ThinkingLevel, error) {
	if isAbsent(data) {
		return nil, newProtocolError("get_available_thinking_levels data must be an object with a levels array")
	}
	var object struct {
		Levels json.RawMessage `json:"levels"`
	}
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, newProtocolError("malformed get_available_thinking_levels data: %v", err)
	}
	if isAbsent(object.Levels) {
		return nil, newProtocolError("get_available_thinking_levels data missing levels array")
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(object.Levels, &entries); err != nil {
		return nil, newProtocolError("malformed get_available_thinking_levels levels: %v", err)
	}
	levels := make([]ThinkingLevel, 0, len(entries))
	seen := make(map[ThinkingLevel]bool, len(entries))
	for i, entry := range entries {
		var value string
		if err := json.Unmarshal(entry, &value); err != nil {
			return nil, newProtocolError("thinking level %d must be a string", i)
		}
		level, ok := ParseThinkingLevel(value)
		if !ok {
			return nil, newProtocolError("thinking level %d is unknown", i)
		}
		if seen[level] {
			return nil, newProtocolError("thinking level %d is duplicated", i)
		}
		seen[level] = true
		levels = append(levels, level)
	}
	return levels, nil
}

func parseState(data json.RawMessage) (sessionState, error) {
	var none sessionState
	if isAbsent(data) {
		return none, newProtocolError("get_state data must be an object with model and thinkingLevel")
	}
	var object struct {
		Model         json.RawMessage `json:"model"`
		ThinkingLevel json.RawMessage `json:"thinkingLevel"`
		SessionFile   json.RawMessage `json:"sessionFile"`
	}
	if err := json.Unmarshal(data, &object); err != nil {
		return none, newProtocolError("malformed get_state data: %v", err)
	}
	var state sessionState
	if len(object.SessionFile) > 0 {
		if err := json.Unmarshal(object.SessionFile, &state.SessionFile); err != nil {
			return none, newProtocolError("malformed get_state sessionFile: %v", err)
		}
	}
	if isAbsent(object.Model) {
		return none, newProtocolError("get_state data missing model object")
	}
	if err := json.Unmarshal(object.Model, &state.Model); err != nil {
		return none, newProtocolError("malformed get_state model: %v", err)
	}
	if _, ok := ExactModelSelector(state.Model.Provider, state.Model.ID); !ok {
		return none, newProtocolError("get_state model has invalid provider or id")
	}
	if isAbsent(object.ThinkingLevel) {
		return none, newProtocolError("get_state data missing thinkingLevel")
	}
	var value string
	if err := json.Unmarshal(object.ThinkingLevel, &value); err != nil {
		return none, newProtocolError("malformed get_state thinkingLevel: %v", err)
	}
	level, ok := ParseThinkingLevel(value)
	if !ok {
		return none, newProtocolError("get_state thinkingLevel is unknown")
	}
	state.ThinkingLevel = level
	return state, nil
}

// parseAssistantText treats a missing text like a null one, because Pi drops the
// key when there is no assistant text.
func parseAssistantText(data json.RawMessage) (string, error) {
	if isAbsent(data) {
		return "", newProtocolError("get_last_assistant_text data must be an object")
	}
	var object struct {
		Text json.RawMessage `json:"text"`
	}
	if err := json.Unmarshal(data, &object); err != nil {
		return "", newProtocolError("malformed get_last_assistant_text data: %v", err)
	}
	if isAbsent(object.Text) {
		return "", nil
	}
	var text string
	if err := json.Unmarshal(object.Text, &text); err != nil {
		return "", newProtocolError("malformed get_last_assistant_text text: %v", err)
	}
	return text, nil
}

// isAbsent reports whether raw is missing or the JSON null.
func isAbsent(raw json.RawMessage) bool {
	return len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
