package openrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/baalimago/clai/internal/cost"
	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/runenv"
)

const modelsPath = "/api/v1/models"

func catalogURL(chatURL string) (string, error) {
	base, found := strings.CutSuffix(chatURL, chatPath)
	if !found {
		return "", diag.Errorf("%w: %q does not end in %s", errNoCatalogURL, chatURL, chatPath)
	}
	return strings.TrimSuffix(base, "/") + modelsPath, nil
}

type OpenRouterModelCatalog struct {
	// keyLength is all a trace shows of the api key: diagnostics reach
	// callers' Reporters, so no part of the key is in them.
	keyLength   int
	modelsURL   string
	fetchModels func(context.Context) ([]Model, error)
}

func NewModelCatalog(apiKey, chatURL string) (OpenRouterModelCatalog, error) {
	modelsURL, err := catalogURL(chatURL)
	if err != nil {
		return OpenRouterModelCatalog{}, err
	}
	cat := OpenRouterModelCatalog{
		keyLength: len(apiKey),
		modelsURL: modelsURL,
	}
	cat.fetchModels = cat.liveFetchModels
	return cat, nil
}

func (c OpenRouterModelCatalog) liveFetchModels(
	ctx context.Context,
) ([]Model, error) {
	return fetchCatalog(ctx, http.DefaultClient, c.modelsURL)
}

// decodeCatalog reads and closes a GET /api/v1/models response.
func decodeCatalog(resp *http.Response) ([]Model, error) {
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, diag.Errorf("read openrouter models body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(
			"fetch openrouter models: status %d: %s",
			resp.StatusCode,
			string(body),
		)
	}
	var payload struct {
		Data []Model `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, diag.Errorf("unmarshal openrouter models body: %w", err)
	}

	return payload.Data, nil
}

func (c OpenRouterModelCatalog) FetchModel(ctx context.Context, model string) (cost.ModelPriceScheme, error) {
	runenv.Debugf(ctx, runenv.SubsystemOpenrouterModelCatalog, "fetching openrouter model catalog with an api key of %d characters", c.keyLength)
	d, err := c.fetchModels(ctx)
	if err != nil {
		return cost.ModelPriceScheme{}, diag.Errorf("failed to fetch models: %w", err)
	}
	for _, entry := range d {
		// This is turbo inefficient, but good enough for now. Ideally we store price snapshot for all models here
		if !strings.Contains(entry.ID, model) {
			continue
		}
		prompt, err := parseOpenRouterPrice(entry.Pricing.Prompt)
		if err != nil {
			return cost.ModelPriceScheme{}, diag.Errorf("parse prompt price for model %q: %w", model, err)
		}
		completion, err := parseOpenRouterPrice(entry.Pricing.Completion)
		if err != nil {
			return cost.ModelPriceScheme{}, diag.Errorf("parse completion price for model %q: %w", model, err)
		}
		cachedPrompt, err := parseOpenRouterPrice(entry.Pricing.InputCacheRead)
		if err != nil {
			return cost.ModelPriceScheme{}, diag.Errorf("parse cached prompt price for model %q: %w", model, err)
		}
		return cost.ModelPriceScheme{
			InputUSDPerToken:       prompt,
			OutputUSDPerToken:      completion,
			InputCachedUSDPerToken: cachedPrompt,
		}, nil
	}
	return cost.ModelPriceScheme{}, diag.Errorf("find price for model %q: %w", model, cost.ErrModelNotInCatalog)
}

func parseOpenRouterPrice(raw string) (float64, error) {
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, diag.Errorf("parse price %q: %w", raw, err)
	}
	return v, nil
}
