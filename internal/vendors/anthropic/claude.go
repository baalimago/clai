package anthropic

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/text/generic"
	pub_models "github.com/baalimago/clai/pkg/text/models"
)

// Claude is the Anthropic text model configuration.
//
// Sampling rule: models of major version 5 and above reject `temperature`
// (HTTP 400), so it is omitted for them; older models get the configured value.
// The major version is the first dash-separated token of the model id that is
// a 1-2 digit number (e.g. claude-sonnet-5-5 -> 5, claude-3-5-sonnet -> 3);
// 8-digit date suffixes are not versions. An id with no parseable version also
// omits it, since the parameter is optional but a rejected one fails the request.
//
// This is a version rule and not a model list because a list goes stale at the
// vendor's next release and silently brings the 400 back (as gpt-6 did for OpenAI).
type Claude struct {
	Model            string   `json:"model"`
	MaxTokens        int      `json:"max_tokens"`
	URL              string   `json:"url"`
	AnthropicVersion string   `json:"anthropic-version"`
	AnthropicBeta    string   `json:"anthropic-beta"`
	Temperature      float64  `json:"temperature"`
	TopP             float64  `json:"top_p"`
	TopK             int      `json:"top_k"`
	StopSequences    []string `json:"stop_sequences"`
	// ReasoningEffort is output_config.effort; empty uses the API default.
	ReasoningEffort    string       `json:"reasoning_effort"`
	PrintInputCount    bool         `json:"print_input_count"`
	client             *http.Client `json:"-"`
	apiKey             string       `json:"-"`
	debugFullStreamMsg string       `json:"-"`
	summary            *generic.StreamSummary
	tools              []pub_models.Specification `json:"-"`
	functionName       string                     `json:"-"`
	functionID         string                     `json:"-"`
	functionJSON       string                     `json:"-"`
	contentBlockType   string                     `json:"-"`
	thinkingText       string                     `json:"-"`
	thinkingSignature  string                     `json:"-"`
	thinkingItems      []pub_models.ReasoningItem `json:"-"`
	amInputTokens      int                        `json:"-"`
	amCachedTokens     int                        `json:"-"`
	amOutputTokens     int                        `json:"-"`
	responseFormat     *generic.ResponseFormat    `json:"-"`
}

var Default = Claude{
	Model:            "claude-sonnet-5-5",
	URL:              ClaudeURL,
	AnthropicVersion: "2023-06-01",
	AnthropicBeta:    "",
	Temperature:      0.5,
	MaxTokens:        8192,
	StopSequences:    make([]string, 0),
}

const temperatureRejectedFromMajor = 5

// ImageCapabilities is the anthropic row of Local fact P5-1 (worklog 2026-10-21-image-support).
func (c *Claude) ImageCapabilities() models.ImageCapabilities {
	return models.ImageCapabilities{
		Input:      models.ImageInputInline,
		ToolResult: models.ToolResultNative,
		MIMEs:      []string{"image/png", "image/jpeg", "image/gif", "image/webp"},
	}
}

// claudeMessages checks the chat's images, then converts its messages.
func (c *Claude) claudeMessages(chat pub_models.Chat) ([]ClaudeConvMessage, error) {
	if err := models.CheckImageParts(c.ImageCapabilities(), "anthropic", c.Model, chat.Messages); err != nil {
		return nil, err
	}
	msgCopy := make([]pub_models.Message, len(chat.Messages))
	copy(msgCopy, chat.Messages)
	return claudifyMessages(msgCopy), nil
}

func (c *Claude) omitsTemperature() bool {
	major, ok := claudeMajorVersion(c.Model)
	return !ok || major >= temperatureRejectedFromMajor
}

func claudeMajorVersion(model string) (int, bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndexByte(m, '/'); idx >= 0 {
		m = m[idx+1:]
	}
	for tok := range strings.SplitSeq(m, "-") {
		digits := 0
		for digits < len(tok) && tok[digits] >= '0' && tok[digits] <= '9' {
			digits++
		}
		if digits == 0 || digits > 2 || (digits < len(tok) && tok[digits] != '.') {
			continue
		}
		major, err := strconv.Atoi(tok[:digits])
		if err != nil {
			continue
		}
		return major, true
	}
	return 0, false
}

type claudeReq struct {
	Model         string                     `json:"model"`
	Messages      []ClaudeConvMessage        `json:"messages"`
	MaxTokens     int                        `json:"max_tokens,omitempty"`
	Stream        bool                       `json:"stream,omitempty"`
	System        string                     `json:"system,omitempty"`
	Temperature   float64                    `json:"temperature,omitempty"`
	TopP          float64                    `json:"top_p,omitempty"`
	TopK          int                        `json:"top_k,omitempty"`
	StopSequences []string                   `json:"stop_sequences,omitempty"`
	Tools         []pub_models.Specification `json:"tools,omitempty"`
	OutputConfig  *outputConfig              `json:"output_config,omitempty"`

	// CacheControl turns on Anthropic's automatic prompt caching (worklog 2026-11-19-chat-forks P1).
	CacheControl *cacheControl `json:"cache_control,omitempty"`
}

// cacheControl is {"type":"ephemeral"}: the 5-minute TTL.
type cacheControl struct {
	Type string `json:"type"`
}

func ephemeralCache() *cacheControl {
	return &cacheControl{Type: "ephemeral"}
}

type outputConfig struct {
	Format *outputFormat `json:"format,omitempty"`
	Effort string        `json:"effort,omitempty"`
}

type outputFormat struct {
	Type   string          `json:"type"`
	Schema json.RawMessage `json:"schema"`
}

// SetResponseFormat configures structured output. Only json_schema maps onto
// Anthropic structured outputs; other non-text types fail the request.
func (c *Claude) SetResponseFormat(rf *generic.ResponseFormat) {
	c.responseFormat = rf
}

func (c *Claude) outputConfig() (*outputConfig, error) {
	format, err := c.outputFormat()
	if err != nil {
		return nil, err
	}
	if format == nil && c.ReasoningEffort == "" {
		return nil, nil
	}
	return &outputConfig{Format: format, Effort: c.ReasoningEffort}, nil
}

func (c *Claude) outputFormat() (*outputFormat, error) {
	rf := c.responseFormat
	if rf == nil || rf.Type == "" || rf.Type == "text" {
		return nil, nil
	}
	if rf.Type != "json_schema" {
		return nil, diag.Errorf("anthropic: %w: type %q, use \"json_schema\" with a schema", generic.ErrResponseFormatUnsupported, rf.Type)
	}
	if rf.JSONSchema == nil {
		return nil, diag.Errorf("anthropic: %w: json_schema without json_schema.schema", generic.ErrResponseFormatUnsupported)
	}
	schema, err := rf.JSONSchema.SchemaJSON()
	if err != nil {
		return nil, diag.Errorf("anthropic: %w: %w", generic.ErrResponseFormatUnsupported, err)
	}
	return &outputFormat{Type: "json_schema", Schema: schema}, nil
}

// claudifyMessages converts from 'normal' openai chat format into a format which claud prefers
// this is especially important in order to make tooling work, probably reasoning too
func claudifyMessages(msgs []pub_models.Message) []ClaudeConvMessage {
	var ret []ClaudeConvMessage
	if len(msgs) == 0 {
		return ret
	}

	// Start from the second message if the first is a system message
	start := 0
	if msgs[0].Role == "system" {
		start = 1
	}
	loopStart := currentToolLoopStart(msgs)

	for i := start; i < len(msgs); i++ {
		msg := msgs[i]
		role := msg.Role
		if role == "system" {
			role = "assistant"
		}

		var blocks []any

		switch {
		case len(msg.ToolCalls) > 0:
			if i > loopStart {
				blocks = thinkingBlocks(msg.ReasoningItems)
			}
			for _, toolCallMsg := range msg.ToolCalls {
				tmp := make(map[string]any)
				if toolCallMsg.Inputs != nil {
					maps.Copy(tmp, *toolCallMsg.Inputs)
				}
				blocks = append(blocks, ToolUseContentBlock{
					Type:  "tool_use",
					ID:    toolCallMsg.ID,
					Name:  toolCallMsg.Name,
					Input: &tmp,
				})
			}
		case msg.Role == "tool" && len(msg.Parts) > 0:
			role = "user"
			blocks = []any{ToolResultPartsBlock{
				Type:      "tool_result",
				ToolUseID: msg.ToolCallID,
				Content:   claudeParts(msg.Parts),
			}}
		case msg.Role == "tool":
			role = "user"
			blocks = []any{ToolResultContentBlock{
				Type:      "tool_result",
				ToolUseID: msg.ToolCallID,
				Content:   msg.Content,
			}}
		case len(msg.Parts) > 0:
			blocks = claudeParts(msg.Parts)
		default:
			blocks = []any{TextContentBlock{
				Type: "text",
				Text: strings.TrimSpace(msg.Content),
			}}
		}

		if len(ret) > 0 && ret[len(ret)-1].Role == role {
			ret[len(ret)-1].Content = append(ret[len(ret)-1].Content, blocks...)
		} else {
			ret = append(ret, ClaudeConvMessage{
				Role:    role,
				Content: blocks,
			})
		}
	}

	return ret
}

// currentToolLoopStart is the index of the last user message. Thinking is
// replayed only for the turns after it: text-only turns keep none, and the API
// accepts a history that drops thinking blocks oldest first but not one with a gap.
func currentToolLoopStart(msgs []pub_models.Message) int {
	for i, msg := range slices.Backward(msgs) {
		if msg.Role == "user" {
			return i
		}
	}
	return -1
}

func thinkingBlocks(items []pub_models.ReasoningItem) []any {
	var blocks []any
	for _, item := range items {
		switch item.Type {
		case thinkingBlock:
			blocks = append(blocks, ThinkingContentBlock{Type: thinkingBlock, Thinking: strings.Join(item.Summary, ""), Signature: item.EncryptedContent})
		case redactedThinkingBlock:
			blocks = append(blocks, RedactedThinkingContentBlock{Type: redactedThinkingBlock, Data: item.EncryptedContent})
		}
	}
	return blocks
}

// claudeParts expects parts to have passed models.CheckImageParts.
func claudeParts(parts []pub_models.Part) []any {
	out := make([]any, 0, len(parts))
	for _, p := range parts {
		switch part := p.(type) {
		case pub_models.TextPart:
			out = append(out, TextContentBlock{Type: "text", Text: strings.TrimSpace(part.Text)})
		case pub_models.ImagePart:
			out = append(out, ImageContentBlock{
				Type:   "image",
				Source: ImageSource{Type: "base64", MediaType: part.MIME, Data: base64.StdEncoding.EncodeToString(part.Data)},
			})
		}
	}
	return out
}
