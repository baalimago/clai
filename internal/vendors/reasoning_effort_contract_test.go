package vendors_test

import (
	"encoding/json"
	"testing"

	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/text/generic"
	"github.com/baalimago/clai/internal/vendors/berget"
	"github.com/baalimago/clai/internal/vendors/deepseek"
	"github.com/baalimago/clai/internal/vendors/gemini"
	"github.com/baalimago/clai/internal/vendors/huggingface"
	"github.com/baalimago/clai/internal/vendors/inception"
	"github.com/baalimago/clai/internal/vendors/mistral"
	"github.com/baalimago/clai/internal/vendors/novita"
	"github.com/baalimago/clai/internal/vendors/ollama"
	"github.com/baalimago/clai/internal/vendors/openrouter"
	"github.com/baalimago/clai/internal/vendors/xai"
)

func effortCases(effort string) []encoderCase {
	return []encoderCase{
		{
			name:  "berget",
			fresh: func() models.ImageEncoder { return &berget.Berget{Model: "m", ReasoningEffort: effort} },
			aim:   aimEmbedded(func(v *berget.Berget) *generic.StreamCompleter { return &v.StreamCompleter }),
		},
		{
			name:  "deepseek",
			fresh: func() models.ImageEncoder { return &deepseek.Deepseek{Model: "m", ReasoningEffort: effort} },
			aim:   aimEmbedded(func(v *deepseek.Deepseek) *generic.StreamCompleter { return &v.StreamCompleter }),
		},
		{
			name:  "gemini",
			fresh: func() models.ImageEncoder { return &gemini.Gemini{Model: "m", ReasoningEffort: effort} },
			aim:   aimEmbedded(func(v *gemini.Gemini) *generic.StreamCompleter { return &v.StreamCompleter }),
		},
		{
			name: "huggingface",
			fresh: func() models.ImageEncoder {
				return &huggingface.HuggingFaceChat{Model: "m", ReasoningEffort: effort}
			},
			aim: aimEmbedded(func(v *huggingface.HuggingFaceChat) *generic.StreamCompleter { return &v.StreamCompleter }),
		},
		{
			name:  "inception",
			fresh: func() models.ImageEncoder { return &inception.Inception{Model: "m", ReasoningEffort: effort} },
			aim:   aimEmbedded(func(v *inception.Inception) *generic.StreamCompleter { return &v.StreamCompleter }),
		},
		{
			name:  "mistral",
			fresh: func() models.ImageEncoder { return &mistral.Mistral{Model: "m", ReasoningEffort: effort} },
			aim:   aimEmbedded(func(v *mistral.Mistral) *generic.StreamCompleter { return &v.StreamCompleter }),
		},
		{
			name:  "novita",
			fresh: func() models.ImageEncoder { return &novita.Novita{Model: "m", ReasoningEffort: effort} },
			aim:   aimEmbedded(func(v *novita.Novita) *generic.StreamCompleter { return &v.StreamCompleter }),
		},
		{
			name:  "ollama",
			fresh: func() models.ImageEncoder { return &ollama.Ollama{Model: "m", ReasoningEffort: effort} },
			aim:   aimEmbedded(func(v *ollama.Ollama) *generic.StreamCompleter { return &v.StreamCompleter }),
		},
		{
			name: "openrouter",
			fresh: func() models.ImageEncoder {
				return &openrouter.OpenRouter{Model: "google/gemini-2.5-flash", ReasoningEffort: effort}
			},
			aim: aimEmbedded(func(v *openrouter.OpenRouter) *generic.StreamCompleter { return &v.StreamCompleter }),
		},
		{
			name:  "xai",
			fresh: func() models.ImageEncoder { return &xai.XAI{Model: "m", ReasoningEffort: effort} },
			aim:   aimEmbedded(func(v *xai.XAI) *generic.StreamCompleter { return &v.StreamCompleter }),
		},
	}
}

func sentEffort(t *testing.T, c encoderCase) (any, bool) {
	t.Helper()
	c.wire = wireChatCompletions
	res := exchange(t, c, textChat())
	if res.err != nil {
		t.Fatalf("stream: %v", res.err)
	}
	for _, body := range res.bodies {
		var got map[string]any
		if json.Unmarshal(body, &got) != nil || got["messages"] == nil {
			continue
		}
		effort, ok := got["reasoning_effort"]
		return effort, ok
	}
	t.Fatalf("no chat request among %d requests", len(res.bodies))
	return nil, false
}

func TestReasoningEffortContract(t *testing.T) {
	setVendorKeys(t)
	for _, c := range effortCases("low") {
		t.Run(c.name+" set", func(t *testing.T) {
			if got, _ := sentEffort(t, c); got != "low" {
				t.Fatalf("reasoning_effort = %#v, want low", got)
			}
		})
	}
	for _, c := range effortCases("") {
		t.Run(c.name+" unset", func(t *testing.T) {
			if got, ok := sentEffort(t, c); ok {
				t.Fatalf("reasoning_effort sent as %#v, want it absent", got)
			}
		})
	}
}
