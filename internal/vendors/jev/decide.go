package jev

import (
	"context"
	"strings"

	"github.com/baalimago/clai/internal/decision"
)

// DecisionPricePerInputToken is $0.042 per million input tokens, output free (https://docs.typesafe.ai/models).
const DecisionPricePerInputToken = 0.042 / 1e6

// imagesHeader opts a System One request into assets and box questions.
const imagesHeader = "TypeSafe-Danger-Zone-Images"

// DecisionRoute is the jev-* route of clai decide (architecture/decide.md).
func DecisionRoute() decision.Route {
	return decision.Route{
		Family:  "jev",
		Pattern: "jev-*",
		KeyEnv:  "TYPESAFE_API_KEY",
		Match: func(model string) (string, bool) {
			return model, strings.HasPrefix(model, "jev-")
		},
		Defaults: func(wire string) decision.VendorDefaults {
			price := *Default.Price
			return decision.VendorDefaults{File: decision.VendorConfigFile("typesafe", "jev", wire), URL: Default.URL, Price: &price}
		},
		Limits: func(string) decision.Limits { return DecisionLimits() },
		New: func(cfg decision.DeciderConfig) decision.Decider {
			return decider{cfg: cfg}
		},
	}
}

// DecisionLimits is the jev row of the route table: docs.typesafe.ai/api
// (choice 1–255, score 1–10, box with images, png and jpeg) and /models (64k
// tokens a request, 32k for the input and one question, no question count
// limit). Ids and option keys are undocumented, so any non-empty key passes.
func DecisionLimits() decision.Limits {
	return decision.Limits{
		Route:          "jev",
		ChoiceMin:      1,
		ChoiceMax:      255,
		ScoreMin:       1,
		ScoreMax:       10,
		Box:            decision.BoxWithImages,
		ImageMIMEs:     []string{"image/png", "image/jpeg"},
		RequestTokens:  64 << 10,
		QuestionTokens: 32 << 10,
	}
}

type decider struct {
	cfg decision.DeciderConfig
}

func (d decider) Decide(ctx context.Context, req decision.Request) (decision.Reply, error) {
	header := decision.BearerHeader(d.cfg.Key)
	if len(req.Images) > 0 || req.Questions.HasBox() {
		header.Set(imagesHeader, "true")
	}
	req.Model = d.cfg.Model
	return decision.SystemOneDecide(ctx, decision.Post{Vendor: "jev", URL: d.cfg.URL, Header: header, Client: d.cfg.Client}, req)
}
