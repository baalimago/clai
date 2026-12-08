package xai

import (
	"os"

	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/text/generic"

	"github.com/baalimago/clai/internal/diag"
	pub_models "github.com/baalimago/clai/pkg/text/models"
)

var Default = XAI{
	Model:       "grok-code-fast-1",
	Temperature: 0,
	TopP:        1.0,
	URL:         ChatURL,
}

type XAI struct {
	generic.StreamCompleter
	Model           string  `json:"model"`
	ReasoningEffort string  `json:"reasoning_effort"`
	MaxTokens       *int    `json:"max_tokens"` // Use a pointer to allow null value
	PresencePenalty float64 `json:"presence_penalty"`
	Temperature     float64 `json:"temperature"`
	TopP            float64 `json:"top_p"`
	URL             string  `json:"url"`
}

const ChatURL = "https://api.x.ai/v1/chat/completions"

func (g *XAI) Setup() error {
	if os.Getenv("XAI_API_KEY") == "" {
		os.Setenv("XAI_API_KEY", "xai")
	}
	err := g.StreamCompleter.Setup("XAI_API_KEY", ChatURL, "XAI_DEBUG")
	if err != nil {
		return diag.Errorf("failed to setup stream completer: %w", err)
	}
	// Vendor decoder for both decode points (non-OK body and error frame at
	// HTTP 200), per worklog 2026-09-05-error-propagation D11/D12.
	g.StreamCompleter.DecodeError = decodeError
	g.StreamCompleter.Model = g.Model
	g.StreamCompleter.ReasoningEffort = g.ReasoningEffort
	g.StreamCompleter.MaxTokens = g.MaxTokens
	g.StreamCompleter.Temperature = &g.Temperature
	g.StreamCompleter.TopP = &g.TopP
	toolChoice := "auto"
	g.ToolChoice = &toolChoice
	g.StreamCompleter.Vendor = "xai"
	g.StreamCompleter.Images = g.ImageCapabilities()
	return nil
}

func (g *XAI) RegisterTool(tool pub_models.LLMTool) {
	g.InternalRegisterTool(tool)
}

// ImageCapabilities is the xai row of Local fact P5-1 (worklog 2026-10-21-image-support).
func (g *XAI) ImageCapabilities() models.ImageCapabilities {
	return models.ImageCapabilities{
		Input:      models.ImageInputInline,
		ToolResult: models.ToolResultFallback,
		MIMEs:      []string{"image/png", "image/jpeg"},
	}
}
