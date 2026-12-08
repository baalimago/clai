package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/runenv"
	pub_models "github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/go_away_boilerplate/pkg/debug"
)

func (c *Claude) handleContentBlockStart(blockStart string) models.CompletionEvent {
	var blockSuper ContentBlockSuper
	blockStart = trimDataPrefix(blockStart)
	if err := json.Unmarshal([]byte(blockStart), &blockSuper); err != nil {
		return diag.Errorf("failed to unmarshal blockStart with content: %v, error: %w", blockStart, err)
	}
	block := blockSuper.ToolContentBlock
	c.contentBlockType = block.Type
	switch block.Type {
	case "tool_use":
		c.functionName = block.Name
		c.functionID = block.ID
	case thinkingBlock:
		c.thinkingText = ""
		c.thinkingSignature = block.Signature
	case redactedThinkingBlock:
		c.thinkingItems = append(c.thinkingItems, pub_models.ReasoningItem{Type: redactedThinkingBlock, EncryptedContent: block.Data})
	}
	return models.NoopEvent{}
}

// handleContentBlockDelta processes a delta token to generate a CompletionEvent.
// It converts the delta token into a structured format and evaluates the type of
// delta to determine the appropriate action. The function handles "text_delta"
// types by checking if the text content is empty, and returns an error if so.
// For "input_json_delta" types, it delegates processing to handleInputJSONDelta.
// Returns an error for unexpected delta types. JSON data is printed if debugging
// is enabled.
//
// Parameters:
// - deltaToken: A string representing the delta token to be processed.
//
// Returns:
// - models.CompletionEvent: A response event generated from the delta token.
// - error: An error is returned if the delta type is unexpected or the text is empty.
func (c *Claude) handleContentBlockDelta(ctx context.Context, deltaToken string) models.CompletionEvent {
	delta, err := c.stringFromDeltaToken(ctx, deltaToken)
	if err != nil {
		return diag.Errorf("failed to convert string to delta token: %w", err)
	}
	if runenv.TraceEnabled(ctx, runenv.SubsystemVendorAnthropic) {
		runenv.Tracef(ctx, runenv.SubsystemVendorAnthropic, "deltaStruct: '%v'", debug.IndentedJsonFmt(delta))
	}
	switch delta.Type {
	case "text_delta":
		if delta.Text == "" {
			return errors.New("unexpected empty response")
		}
		return delta.Text
	case "input_json_delta":
		return c.handleInputJSONDelta(delta)
	case "thinking_delta":
		c.thinkingText += delta.Thinking
		return models.ReasoningEvent{Content: delta.Thinking}
	case "signature_delta":
		c.thinkingSignature += delta.Signature
		return models.NoopEvent{}
	default:
		return fmt.Errorf("unexpected delta type: %v", delta.Type)
	}
}

// handleInputJSONDelta buffers a tool call's arguments until its block
// stops. They are not reply text, so nothing is emitted for them.
func (c *Claude) handleInputJSONDelta(delta Delta) models.CompletionEvent {
	c.functionJSON += delta.PartialJSON
	return models.NoopEvent{}
}

func (c *Claude) handleContentBlockStop(blockStop string) models.CompletionEvent {
	defer func() {
		c.debugFullStreamMsg = ""
		c.functionJSON = ""
	}()
	var block ToolUseContentBlock
	blockStop = trimDataPrefix(blockStop)
	if err := json.Unmarshal([]byte(blockStop), &block); err != nil {
		return diag.Errorf("failed to unmarshal blockStop: %w", err)
	}

	switch c.contentBlockType {
	case thinkingBlock:
		c.keepThinkingBlock()
	case "tool_use":
		var inputs pub_models.Input
		// A tool_use block without input deltas takes no arguments.
		problem := ""
		if c.functionJSON != "" {
			if problem = pub_models.ArgumentsProblem(c.functionName, c.functionJSON); problem == "" {
				if err := json.Unmarshal([]byte(c.functionJSON), &inputs); err != nil {
					return diag.Errorf("failed to unmarshal functionJSON: %v, error is: %w", c.functionJSON, err)
				}
			}
		}
		return pub_models.Call{
			Name:         c.functionName,
			Inputs:       &inputs,
			ID:           c.functionID,
			ArgumentsErr: problem,
		}
	}
	return models.NoopEvent{}
}

// keepThinkingBlock stores a finished thinking block for replay. The API only
// accepts a block back with its signature, so an unsigned one is dropped.
func (c *Claude) keepThinkingBlock() {
	if c.thinkingSignature != "" {
		item := pub_models.ReasoningItem{Type: thinkingBlock, EncryptedContent: c.thinkingSignature}
		if c.thinkingText != "" {
			item.Summary = []string{c.thinkingText}
		}
		c.thinkingItems = append(c.thinkingItems, item)
	}
	c.thinkingText, c.thinkingSignature = "", ""
}
