// Package route is the production route table of clai decide: one
// decision.Route per vendor family. The composition root hands it to the
// command (architecture/decide.md).
package route

import (
	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/vendors/gemini"
	"github.com/baalimago/clai/internal/vendors/jev"
	"github.com/baalimago/clai/internal/vendors/openai"
	"github.com/baalimago/clai/internal/vendors/openrouter"
)

// Routes returns the families in match order: or:<slug>, jev-*, gemini*,
// gpt*.
func Routes() []decision.Route {
	return []decision.Route{
		openrouter.DecisionRoute(),
		jev.DecisionRoute(),
		gemini.DecisionRoute(),
		openai.DecisionRoute(),
	}
}
