package openrouter

import (
	"encoding/json"

	"github.com/baalimago/clai/internal/diag"
)

// UnmarshalJSON accepts the legacy "URL" emitted by the embedded
// StreamCompleter. The canonical "url" wins when both keys exist.
func (o *OpenRouter) UnmarshalJSON(data []byte) error {
	type config OpenRouter
	var decoded config
	if err := json.Unmarshal(data, &decoded); err != nil {
		return diag.Errorf("decode openrouter config: %w", err)
	}
	var legacy struct {
		URL string `json:"URL"`
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return diag.Errorf("decode legacy openrouter URL: %w", err)
	}
	*o = OpenRouter(decoded)
	if o.URL == "" {
		o.URL = legacy.URL
	}
	return nil
}
