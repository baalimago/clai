package berget

import (
	"strings"

	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/text/generic"

	"github.com/baalimago/clai/internal/diag"
	pub_models "github.com/baalimago/clai/pkg/text/models"
)

var Default = Berget{
	Model:       "google/gemma-4-31B-it",
	Temperature: 0.7,
	TopP:        1.0,
	URL:         ChatURL,
}

type Berget struct {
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

const ChatURL = "https://api.berget.ai/v1/chat/completions"

func (g *Berget) Setup() error {
	err := g.StreamCompleter.Setup("BERGET_API_KEY", ChatURL, "BERGET_DEBUG")
	if err != nil {
		return diag.Errorf("failed to setup stream completer: %w", err)
	}

	modelName := strings.TrimPrefix(g.Model, "berget:")
	g.StreamCompleter.Model = modelName
	g.StreamCompleter.ReasoningEffort = g.ReasoningEffort
	g.StreamCompleter.FrequencyPenalty = &g.FrequencyPenalty
	g.StreamCompleter.MaxTokens = g.MaxTokens
	g.StreamCompleter.Temperature = &g.Temperature
	g.StreamCompleter.TopP = &g.TopP
	toolChoice := "auto"
	g.ToolChoice = &toolChoice
	g.StreamCompleter.Vendor = "berget"
	g.StreamCompleter.Images = g.ImageCapabilities()
	return nil
}

func (g *Berget) RegisterTool(tool pub_models.LLMTool) {
	g.InternalRegisterTool(tool)
}

// ImageCapabilities is the berget row of Local fact P5-1 (worklog 2026-10-21-image-support).
func (g *Berget) ImageCapabilities() models.ImageCapabilities {
	return models.ImageCapabilities{
		Input:      models.ImageInputInline,
		ToolResult: models.ToolResultFallback,
		MIMEs:      []string{"image/png", "image/jpeg", "image/webp"},
	}
}
