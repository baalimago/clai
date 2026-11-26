package decidecmd

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/utils"
)

// ConfigFile is decide's mode config in the config dir.
const ConfigFile = "decisionConfig.json"

// Configurations is decisionConfig.json: the default model, the ladder a
// missing key walks before anything is sent, and the models known to be
// decision models.
type Configurations struct {
	Model       string   `json:"model"`
	Ladder      []string `json:"ladder"`
	KnownModels []string `json:"known-models"`
}

// DefaultConfig is decisionConfig.json before the user edits it. The known
// models come from the providers' docs and model lists on 2026-11-26:
// TypeSafe's GET /v1/models and docs.typesafe.ai/models, the Gemini and
// OpenAI Decisions guides, and OpenRouter's GET
// /api/v1/models?output_modalities=decisions.
func DefaultConfig() Configurations {
	return Configurations{
		Model:  "jev-latest",
		Ladder: []string{"jev-latest", "gemini-decision-1", "gpt-6-luna"},
		KnownModels: []string{
			"jev-latest", "jev-preview", "jev-1.14.0", "jev-1.13.0",
			"gemini-decision-1",
			"gpt-6-luna",
			"or:~typesafe/jev-latest", "or:typesafe/jev-1.14", "or:typesafe/jev-1.13",
			"or:google/gemini-decision-1", "or:openai/gpt-6-luna-decisions",
			"or:baseten/bison-1", "or:baseten/elephant-1", "or:baseten/groundhog-1", "or:baseten/joey-1", "or:baseten/mammoth-1",
			"or:cloudflare/clairic", "or:cloudflare/clef", "or:cloudflare/clef-flash", "or:cloudflare/clef-omni",
			"or:heygen/heygen-decision-1", "or:heygen/heygen-decision-1-turbo",
			"or:jaredpalmer/kev-4b",
			"or:liquid/d1-ultra", "or:liquid/d1.2", "or:liquid/d1.2-ultra", "or:~liquid/d1-latest", "or:~liquid/d1-ultra-latest",
			"or:microsoft/microsoft-decision-1", "or:microsoft/microsoft-decision-1.1",
			"or:morph/reflex",
			"or:nace-ai/drex-max", "or:nace-ai/drex-max-finance", "or:nace-ai/drex-v1.5", "or:nace-ai/drex-v2.0",
			"or:parallel/decisions-fast",
			"or:perplexity/pplx-decider-flash-v1.2", "or:perplexity/pplx-decider-flash-v1.3:free", "or:perplexity/pplx-decider-v1.2",
			"or:perplexity/pplx-decider-v1.3:free", "or:~perplexity/pplx-decider-flash-latest", "or:~perplexity/pplx-decider-latest",
			"or:respan/span-01", "or:respan/span-01-lite", "or:respan/span-01-lite:free", "or:respan/span-02",
			"or:scaledown/classify-1",
			"or:togethercomputer/tev1-4b-experimental",
			"or:upstage/solar-decide", "or:upstage/solar-decide-flash",
		},
	}
}

func (c Configurations) knows(model string) bool { return slices.Contains(c.KnownModels, model) }

func loadConfig(ctx context.Context, confDir string) (Configurations, error) {
	dflt := DefaultConfig()
	conf, err := utils.LoadConfigFromFile(ctx, confDir, ConfigFile, nil, &dflt)
	if err != nil {
		return Configurations{}, decision.Fail(decision.CodeConfig, diag.Errorf("decide: load %s: %w", ConfigFile, err))
	}
	return conf, nil
}

// vendorConfig is the part of a vendor config decide reads: the endpoint
// and the cost manager's price key.
type vendorConfig struct {
	URL   string
	Price *decision.Price
}

// loadVendorConfig reads the model's vendor config, creating it from the
// route's defaults. A file missing the url or a default price gets them
// added, every other key kept as it is; a readonly run adds nothing.
func loadVendorConfig(confDir, wire string, d decision.VendorDefaults) (vendorConfig, error) {
	if d.File == "" || filepath.Base(d.File) != d.File || strings.Contains(d.File, "..") || strings.Contains(d.File, `\`) {
		// A model name that would read or create a file outside the config
		// dir, and send the key to the url it holds (architecture/decide.md).
		return vendorConfig{}, decision.Fail(decision.CodeUnknownModel, diag.Errorf("decide: decision model %q: its vendor config %q is not a file name in the config dir", wire, d.File))
	}
	path := filepath.Join(confDir, d.File)
	fail := func(err error) (vendorConfig, error) {
		return vendorConfig{}, decision.Fail(decision.CodeConfig, diag.Errorf("decide: vendor config %s: %w", path, err))
	}
	fields := map[string]json.RawMessage{}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		model, _ := json.Marshal(wire)
		fields["model"] = model
	case err != nil:
		return fail(err)
	default:
		if err := json.Unmarshal(b, &fields); err != nil {
			return fail(err)
		}
	}
	added := false
	if _, ok := fields["url"]; !ok {
		fields["url"], _ = json.Marshal(d.URL)
		added = true
	}
	if _, ok := fields["price"]; !ok && d.Price != nil {
		fields["price"], _ = json.Marshal(d.Price)
		added = true
	}
	var out vendorConfig
	if err := json.Unmarshal(fields["url"], &out.URL); err != nil {
		return fail(diag.Errorf("url: %w", err))
	}
	if raw, ok := fields["price"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &out.Price); err != nil {
			return fail(diag.Errorf("price: %w", err))
		}
	}
	if out.URL == "" {
		out.URL = d.URL
	}
	if added && !utils.ReadonlyConfig {
		updated, err := json.MarshalIndent(fields, "", "  ")
		if err != nil {
			return fail(err)
		}
		if err := utils.WriteFileAtomic(path, updated, 0o644); err != nil {
			return fail(err)
		}
	}
	return out, nil
}
