package gemini

import (
	"os"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/text/generic"
	pub_models "github.com/baalimago/clai/pkg/text/models"
)

var Default = Gemini{
	Model:       "gemini-3.8-flash",
	Temperature: 1.0,
	TopP:        1.0,
	URL:         ChatURL,
}

type Gemini struct {
	generic.StreamCompleter
	Model           string  `json:"model"`
	ReasoningEffort string  `json:"reasoning_effort"`
	MaxTokens       *int    `json:"max_tokens"` // Use a pointer to allow null value
	PresencePenalty float64 `json:"presence_penalty"`
	Temperature     float64 `json:"temperature"`
	TopP            float64 `json:"top_p"`
	URL             string  `json:"url"`
}

const ChatURL = "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions"

func (g *Gemini) Setup() error {
	if os.Getenv("GEMINI_API_KEY") == "" {
		os.Setenv("GEMINI_API_KEY", "gemini")
	}
	err := g.StreamCompleter.Setup("GEMINI_API_KEY", ChatURL, "GEMINI_DEBUG")
	if err != nil {
		return diag.Errorf("failed to setup stream completer: %w", err)
	}
	g.StreamCompleter.Model = g.Model
	g.StreamCompleter.ReasoningEffort = g.ReasoningEffort
	g.StreamCompleter.MaxTokens = g.MaxTokens
	g.StreamCompleter.Temperature = &g.Temperature
	g.StreamCompleter.TopP = &g.TopP
	toolChoice := "auto"
	g.ToolChoice = &toolChoice
	g.StreamCompleter.Vendor = "gemini"
	g.StreamCompleter.Images = g.ImageCapabilities()
	return nil
}

func (g *Gemini) RegisterTool(tool pub_models.LLMTool) {
	g.InternalRegisterTool(tool)
}

// ImageCapabilities is the gemini row of Local fact P5-1 (worklog 2026-10-21-image-support).
func (g *Gemini) ImageCapabilities() models.ImageCapabilities {
	return models.ImageCapabilities{
		Input:      models.ImageInputInline,
		ToolResult: models.ToolResultFallback,
		MIMEs:      []string{"image/png", "image/jpeg", "image/webp"},
	}
}
