package openrouter

import (
	"context"
	"strings"

	"github.com/baalimago/clai/internal/decision"
)

// DecisionsURL is OpenRouter's alpha decisions endpoint
// (https://openrouter.ai/docs/api/api-reference/alphadecisions/submit-a-decisions-request).
const DecisionsURL = "https://openrouter.ai/api/alpha/decisions"

// DecisionRoute is the or:<slug> route of clai decide (architecture/decide.md).
// OpenRouter takes the System One shape verbatim. It is unpriced by default:
// its usage.cost is credits, and only OpenRouter's fee under BYOK.
func DecisionRoute() decision.Route {
	return decision.Route{
		Family:  "openrouter",
		Pattern: "or:<slug>",
		KeyEnv:  "OPENROUTER_API_KEY",
		Match: func(model string) (string, bool) {
			slug, ok := strings.CutPrefix(model, "or:")
			return slug, ok && slug != ""
		},
		Defaults: func(wire string) decision.VendorDefaults {
			return decision.VendorDefaults{File: decision.VendorConfigFile("openrouter", "decision", wire), URL: DecisionsURL}
		},
		Limits: DecisionLimits,
		New: func(cfg decision.DeciderConfig) decision.Decider {
			return decider{cfg: cfg}
		},
	}
}

// DecisionLimits is the openrouter row of the route table, from the
// Decisions guide and API reference: question keys of 1–64
// [A-Za-z0-9_-], a choice of at least one option, a score of at least one
// level, png and jpeg assets, and box only on TypeSafe Jev (other
// providers answer 400). Counts and token bounds are undocumented.
func DecisionLimits(slug string) decision.Limits {
	limits := decision.Limits{
		Route:       "openrouter " + slug,
		ChoiceMin:   1,
		ScoreMin:    1,
		Box:         decision.BoxUnsupported,
		ImageMIMEs:  []string{"image/png", "image/jpeg"},
		QuestionKey: decision.KeyRule{Charset: decision.WordCharset, MaxRunes: 64},
	}
	if strings.Contains(slug, "typesafe/jev") {
		limits.Box = decision.BoxWithImages
	}
	return limits
}

type decider struct {
	cfg decision.DeciderConfig
}

func (d decider) Decide(ctx context.Context, req decision.Request) (decision.Reply, error) {
	req.Model = d.cfg.Model
	return decision.SystemOneDecide(ctx, decision.Post{
		Vendor:      "openrouter",
		URL:         d.cfg.URL,
		Header:      decision.BearerHeader(d.cfg.Key),
		Client:      d.cfg.Client,
		DecodeError: decodeError,
	}, req)
}
