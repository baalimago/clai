package anthropic

import (
	pub_models "github.com/baalimago/clai/pkg/text/models"
)

type ClaudeResponse struct {
	Content      []ClaudeMessage `json:"content"`
	ID           string          `json:"id"`
	Model        string          `json:"model"`
	Role         string          `json:"role"`
	StopReason   string          `json:"stop_reason"`
	StopSequence any             `json:"stop_sequence"`
	Type         string          `json:"type"`
	Usage        TokenInfo       `json:"usage"`
}

type ClaudeMessage struct {
	ID    string            `json:"id,omitempty"`
	Input *pub_models.Input `json:"input,omitempty"`
	Name  string            `json:"name,omitempty"`
	Text  string            `json:"text,omitempty"`
	Type  string            `json:"type"`
}

type TokenInfo struct {
	InputTokens              int `json:"input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

type Delta struct {
	Type        string `json:"type"`
	Text        string `json:"text,omitempty"`
	PartialJSON string `json:"partial_json,omitempty"`
	Thinking    string `json:"thinking,omitempty"`
	Signature   string `json:"signature,omitempty"`
}

type ContentBlockDelta struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
	Delta Delta  `json:"delta"`
}

type ContentBlockSuper struct {
	Type             string            `json:"type"`
	Index            int               `json:"index"`
	ToolContentBlock StartContentBlock `json:"content_block"`
}

// StartContentBlock is the content_block of a content_block_start event.
type StartContentBlock struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Signature string `json:"signature"`
	Data      string `json:"data"`
}

const (
	thinkingBlock         = "thinking"
	redactedThinkingBlock = "redacted_thinking"
)

// ThinkingContentBlock is sent back as received: an omitted display leaves Thinking empty.
type ThinkingContentBlock struct {
	Type      string `json:"type"`
	Thinking  string `json:"thinking"`
	Signature string `json:"signature"`
}

type RedactedThinkingContentBlock struct {
	Type string `json:"type"`
	Data string `json:"data"`
}

type ToolUseContentBlock struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input *map[string]any `json:"input,omitempty"`
}

type ToolResultContentBlock struct {
	Type      string `json:"type"`
	Content   string `json:"content"`
	ToolUseID string `json:"tool_use_id"`
}

type TextContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ToolResultPartsBlock is a tool_result whose content is text and image blocks.
type ToolResultPartsBlock struct {
	Type      string `json:"type"`
	Content   []any  `json:"content"`
	ToolUseID string `json:"tool_use_id"`
}

type ImageContentBlock struct {
	Type   string      `json:"type"`
	Source ImageSource `json:"source"`
}

type ImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type Root struct {
	Type         string              `json:"type"`
	Index        int                 `json:"index"`
	ContentBlock ToolUseContentBlock `json:"content_block"`
}

type ClaudeConvMessage struct {
	Role string `json:"role"`
	// Content may be either ToolContentBlock or TextContentBlock
	Content []any `json:"content"`
}
