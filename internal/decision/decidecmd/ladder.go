package decidecmd

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/baalimago/clai/internal/apikey"
	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/runenv"
)

// ModelSource is where the run's model came from, which decides whether the
// ladder may be walked.
type ModelSource int

const (
	// Named is a model the caller chose: -dm, or a delegated -rf model.
	Named ModelSource = iota
	// ConfigDefault is decisionConfig.json's model.
	ConfigDefault
)

// choose picks the model to ask, at compose time only. The model itself must
// route: a chat:, unknown-family or known non-decision model exits 2. A named
// model is asked or refused: a missing key exits 2 naming the key. Only the
// config's default model walks the ladder when its key is missing, trying
// the ladder's later entries in order (those after it when it is on the
// ladder) and skipping one that does not route or has no key. Nothing has
// been sent yet, and nothing is retried once a request is
// (architecture/decide.md).
func (d CommandDeps) choose(ctx context.Context, conf Configurations, model string, source ModelSource) (decision.Resolved, string, error) {
	router := decision.NewRouter(d.Routes)
	first, err := d.resolve(router, conf, model)
	if err != nil {
		return decision.Resolved{}, "", err
	}
	getenv := d.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	candidates := []string{model}
	if source == ConfigDefault {
		candidates = ladderFrom(model, conf.Ladder)
	}
	var skipped []string
	for _, name := range candidates {
		candidate := first
		if name != model {
			if candidate, err = d.resolve(router, conf, name); err != nil {
				skipped = append(skipped, err.Error())
				continue
			}
		}
		key := getenv(candidate.Route.KeyEnv)
		if key == "" {
			skipped = append(skipped, fmt.Sprintf("%s: %s is not set", name, candidate.Route.KeyEnv))
			continue
		}
		if name != model {
			runenv.Noticef(ctx, runenv.SubsystemDecide, "%s; asking %s, the next model of %s's ladder", strings.Join(skipped, "; "), name, ConfigFile)
		}
		if !conf.knows(name) {
			runenv.Noticef(ctx, runenv.SubsystemDecide, "%s is not in %s's known-models; sending it to %s anyway", name, ConfigFile, candidate.Route.Family)
		}
		return candidate, key, nil
	}
	message := fmt.Sprintf("decide: no model can be asked: %s", strings.Join(skipped, "; "))
	if source == Named {
		message = fmt.Sprintf("decide: %s needs %s, which is not set; a model named with -dm or -rf never falls back to another", model, first.Route.KeyEnv)
	}
	missing := &apikey.MissingError{Env: first.Route.KeyEnv, Message: message}
	return decision.Resolved{}, "", decision.Fail(decision.CodeMissingKey, missing)
}

func (d CommandDeps) resolve(router decision.Router, conf Configurations, model string) (decision.Resolved, error) {
	r, err := router.Resolve(model)
	if err != nil {
		return decision.Resolved{}, err
	}
	if conf.knows(model) {
		return r, nil
	}
	if err := r.NotDecisionModel(); err != nil {
		return decision.Resolved{}, err
	}
	return r, nil
}

// ladderFrom is model followed by the ladder's entries after it, or by the
// whole ladder when model is not on it.
func ladderFrom(model string, ladder []string) []string {
	if i := slices.Index(ladder, model); i >= 0 {
		ladder = ladder[i+1:]
	}
	out := []string{model}
	for _, name := range ladder {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}
