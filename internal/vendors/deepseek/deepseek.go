package deepseek

import (
	"os"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/text/generic"
	pub_models "github.com/baalimago/clai/pkg/text/models"
)

var Default = Deepseek{
	Model:       "deepseek-flash",
	Temperature: 1.0,
	TopP:        1.0,
	URL:         ChatURL,
}

type Deepseek struct {
	generic.StreamCompleter
	Model            string  `json:"model"`
	ReasoningEffort  string  `json:"reasoning_effort"`
	FrequencyPenalty float64 `json:"frequency_penalty"`
	MaxTokens        *int    `json:"max_tokens"` // Use a pointer to allow null value
	PresencePenalty  float64 `json:"presence_penalty"`
	Temperature      float64 `json:"temperature"`
	TopP             float64 `json:"top_p"`
	URL              string  `json:"url"`
}

const ChatURL = "https://api.deepseek.com/chat/completions"

func (g *Deepseek) Setup() error {
	if os.Getenv("DEEPSEEK_API_KEY") == "" {
		os.Setenv("DEEPSEEK_API_KEY", "deepseek")
	}
	url := g.URL
	if url == "" {
		url = ChatURL
	}
	err := g.StreamCompleter.Setup("DEEPSEEK_API_KEY", url, "DEEPSEEK_DEBUG")
	if err != nil {
		return diag.Errorf("failed to setup stream completer: %w", err)
	}
	// Vendor decoder for both decode points (non-OK body and error frame at
	// HTTP 200), per worklog 2026-09-05-error-propagation D11/D12.
	g.StreamCompleter.DecodeError = decodeError
	g.StreamCompleter.Model = g.Model
	g.StreamCompleter.ReasoningEffort = g.ReasoningEffort
	g.StreamCompleter.FrequencyPenalty = &g.FrequencyPenalty
	g.StreamCompleter.MaxTokens = g.MaxTokens
	g.StreamCompleter.Temperature = &g.Temperature
	g.StreamCompleter.TopP = &g.TopP
	toolChoice := "auto"
	g.ToolChoice = &toolChoice
	g.StreamCompleter.Vendor = "deepseek"
	g.StreamCompleter.Images = g.ImageCapabilities()
	return nil
}

func (g *Deepseek) RegisterTool(tool pub_models.LLMTool) {
	g.InternalRegisterTool(tool)
}

// ImageCapabilities is the deepseek row of Local fact P5-1 (worklog 2026-10-21-image-support).
func (g *Deepseek) ImageCapabilities() models.ImageCapabilities {
	return models.ImageCapabilities{
		Input:      models.ImageInputInline,
		ToolResult: models.ToolResultFallback,
		MIMEs:      []string{"image/png", "image/jpeg", "image/gif", "image/webp"},
	}
}
