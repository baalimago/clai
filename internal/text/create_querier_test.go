package text

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/baalimago/clai/internal/vendors/anthropic"
	"github.com/baalimago/clai/internal/vendors/deepseek"
	"github.com/baalimago/clai/internal/vendors/gemini"
	"github.com/baalimago/clai/internal/vendors/huggingface"
	"github.com/baalimago/clai/internal/vendors/inception"
	"github.com/baalimago/clai/internal/vendors/jev"
	"github.com/baalimago/clai/internal/vendors/mistral"
	"github.com/baalimago/clai/internal/vendors/novita"
	"github.com/baalimago/clai/internal/vendors/ollama"
	"github.com/baalimago/clai/internal/vendors/openai"
	"github.com/baalimago/clai/internal/vendors/openrouter"
	"github.com/baalimago/clai/internal/vendors/xai"
	"github.com/baalimago/clai/pkg/claierr"
	"github.com/baalimago/go_away_boilerplate/pkg/debug"
	"github.com/baalimago/go_away_boilerplate/pkg/testboil"
)

func TestCreateQuerier(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "key")

	conf := Configurations{
		Model:     "gpt-4",
		ConfigDir: tmp,
	}
	writeModelPriceFixture(t, conf, openai.GptDefault)
	q, err := CreateQuerier(t.Context(), conf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if q == nil {
		t.Fatal("expected querier")
	}
	waitForQuerierCosts(t, q)

	_, err = CreateQuerier(
		t.Context(),
		Configurations{
			Model:     "unknown",
			ConfigDir: tmp,
		},
	)
	if err == nil {
		t.Error("expected error for unknown model")
	}
}

func TestSelectTextQuerier_AllVendors(t *testing.T) {
	cases := []struct {
		name     string
		model    string
		env      map[string]string
		defaults any
	}{
		{
			name:     "huggingface",
			defaults: huggingface.DefaultChat,
			model:    "hf:Qwen/Qwen2.5-72B-Instruct:novita",
			env:      map[string]string{"HF_API_KEY": "k"},
		},
		{
			name:     "anthropic",
			defaults: anthropic.Default,
			model:    "claude-3-opus",
			env:      map[string]string{"ANTHROPIC_API_KEY": "k"},
		},
		{
			name:     "openai",
			defaults: openai.GptDefault,
			model:    "gpt-4.1",
			env:      map[string]string{"OPENAI_API_KEY": "k"},
		},
		{
			name:     "openrouter",
			defaults: openrouter.Default,
			model:    "or:openai/gpt-5.2",
			env:      map[string]string{"OPENROUTER_API_KEY": "k"},
		},
		{
			name:     "deepseek",
			defaults: deepseek.Default,
			model:    "deepseek-chat",
			env:      nil,
		},
		{
			name:     "jev",
			defaults: jev.Default,
			model:    "jev-latest",
			env:      map[string]string{"TYPESAFE_API_KEY": "k"},
		},
		{
			name:     "inception",
			defaults: inception.Default,
			model:    "mercury-pro",
			env:      map[string]string{"INCEPTION_API_KEY": "k"},
		},
		{
			name:     "xai",
			defaults: xai.Default,
			model:    "grok-beta",
			env:      nil,
		},
		{
			name:     "mistral",
			defaults: mistral.Default,
			model:    "mistral-large",
			env:      map[string]string{"MISTRAL_API_KEY": "k"},
		},
		{
			name:     "gemini",
			defaults: gemini.Default,
			model:    "gemini-2.0",
			env:      nil,
		},
		{
			name:     "ollama-pref",
			defaults: ollama.Default,
			model:    "ollama:phi",
			env:      nil,
		},
		{
			name:     "ollama-bare",
			defaults: ollama.Default,
			model:    "ollama",
			env:      nil,
		},
		{
			name:     "novita-pref",
			defaults: novita.Default,
			model:    "novita:orgx/fixture-model",
			env:      nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// isolate config directories per vendor case (some models include "/" which
			// becomes part of the config filename and would require nested dirs).
			tmp := t.TempDir()

			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			conf := Configurations{
				Model:     tc.model,
				ConfigDir: tmp,
			}
			writeModelPriceFixture(t, conf, tc.defaults)
			q, err := selectTextQuerier(
				t.Context(),
				conf,
			)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if q == nil {
				t.Fatal("expected querier")
			}
			waitForQuerierCosts(t, q)
		})
	}
}

func TestSelectTextQuerier_OpenRouterPrefix(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("OPENROUTER_API_KEY", "k")
	t.Setenv("CLAI_CONFIG_DIR", tmp)

	conf := Configurations{
		Model:     "or:openai/gpt-5.2",
		ConfigDir: tmp,
	}
	writeModelPriceFixture(t, conf, openrouter.Default)
	q, err := selectTextQuerier(t.Context(), conf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if q == nil {
		t.Fatal("expected querier")
	}
	waitForQuerierCosts(t, q)
	typed, ok := q.(*Querier[*openrouter.OpenRouter])
	if !ok {
		t.Fatalf("expected openrouter querier, got: %T", q)
	}
	if configDir := typed.Model.URL; configDir == "" {
		t.Fatal("expected openrouter model url to be set")
	}
}

func TestSelectTextQuerier_OpenRouterCatalogUsesConfiguredEndpoint(t *testing.T) {
	t.Setenv("CLAI_DISABLE_COST_ERR_LOG_GOROUTINE", "1")
	t.Setenv("OPENROUTER_API_KEY", "k")
	var catalogs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models" {
			t.Errorf("request path = %q, want /api/v1/models", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		catalogs.Add(1)
		fmt.Fprint(w, `{"data":[{"id":"fixture/model","pricing":{"prompt":"0.1","completion":"0.2","input_cache_read":"0.01"}}]}`)
	}))
	defer srv.Close()

	confDir := t.TempDir()
	conf := Configurations{Model: "or:fixture/model", ConfigDir: confDir, Out: &strings.Builder{}}
	defaults := openrouter.Default
	defaults.Model = conf.Model
	defaults.URL = srv.URL + "/api/v1/chat/completions"
	writeModelPriceFixture(t, conf, defaults)
	configPath := filepath.Join(confDir, "openrouter_chat_fixture_model.json")
	b, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(b, &config); err != nil {
		t.Fatal(err)
	}
	delete(config, "price")
	b, err = json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, b, 0o600); err != nil {
		t.Fatal(err)
	}

	q, err := selectTextQuerier(t.Context(), conf)
	if err != nil {
		t.Fatalf("selectTextQuerier: %v", err)
	}
	waitForQuerierCosts(t, q)
	if got := catalogs.Load(); got != 1 {
		t.Fatalf("catalog requests = %d, want 1 through the configured endpoint", got)
	}
	typed := q.(*Querier[*openrouter.OpenRouter])
	if typed.Model.StreamCompleter.URL != defaults.URL {
		t.Fatalf("chat URL = %q, want %q", typed.Model.StreamCompleter.URL, defaults.URL)
	}
}

func TestSelectTextQuerier_OpenRouterInvalidCatalogURLDegradesCost(t *testing.T) {
	t.Setenv("CLAI_DISABLE_COST_ERR_LOG_GOROUTINE", "1")
	t.Setenv("OPENROUTER_API_KEY", "k")
	confDir := t.TempDir()
	configPath := filepath.Join(confDir, "openrouter_chat_fixture_model.json")
	config := `{"model":"or:fixture/model","URL":"http://127.0.0.1:9999/api/v1/chat/completions","url":"not a url"}`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	warnings := make(chan string, 2)
	conf := Configurations{
		Model:     "or:fixture/model",
		ConfigDir: confDir,
		Out:       &strings.Builder{},
		CostWarnf: func(format string, args ...any) {
			warnings <- fmt.Sprintf(format, args...)
		},
	}

	q, err := selectTextQuerier(t.Context(), conf)
	if err != nil {
		t.Fatalf("selectTextQuerier: %v", err)
	}
	waitForQuerierCosts(t, q)
	if len(warnings) != 1 {
		t.Fatalf("warnings = %d, want the catalog construction warning", len(warnings))
	}
	if warning := <-warnings; !strings.Contains(warning, "failed to init catalog fetcher") {
		t.Fatalf("warning = %q, want the catalog construction failure", warning)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if _, found := fields["price_unavailable_at"]; found {
		t.Fatalf("a failed catalog construction reached the price lookup: %s", data)
	}
}

func TestSelectTextQuerier_OpenRouterPrefixBeatsProviderSubstring(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("OPENROUTER_API_KEY", "k")
	t.Setenv("CLAI_CONFIG_DIR", tmp)

	conf := Configurations{
		Model:     "or:deepseek/deepseek-v4-pro",
		ConfigDir: tmp,
	}
	writeModelPriceFixture(t, conf, openrouter.Default)
	q, err := selectTextQuerier(t.Context(), conf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if q == nil {
		t.Fatal("expected querier")
	}
	waitForQuerierCosts(t, q)
	typed, ok := q.(*Querier[*openrouter.OpenRouter])
	if !ok {
		t.Fatalf("expected openrouter querier, got: %T", q)
	}
	if typed.Model.Model != "or:deepseek/deepseek-v4-pro" {
		t.Fatalf("expected prefixed openrouter model, got: %q", typed.Model.Model)
	}
}

// An OpenRouter-routed model whose name holds a vendor word must not be built
// for that vendor first: "or:anthropic/claude-haiku-5.5" needs no
// ANTHROPIC_API_KEY, and asking for one refuses a run that would have worked.
func TestSelectTextQuerier_OpenRouterPrefixBeatsEarlierProviderSubstring(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("OPENROUTER_API_KEY", "k")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAI_CONFIG_DIR", tmp)

	conf := Configurations{
		Model:     "or:anthropic/claude-haiku-5.5",
		ConfigDir: tmp,
	}
	writeModelPriceFixture(t, conf, openrouter.Default)
	q, err := selectTextQuerier(t.Context(), conf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	waitForQuerierCosts(t, q)
	typed, ok := q.(*Querier[*openrouter.OpenRouter])
	if !ok {
		t.Fatalf("expected openrouter querier, got: %T", q)
	}
	if typed.Model.Model != "or:anthropic/claude-haiku-5.5" {
		t.Fatalf("expected prefixed openrouter model, got: %q", typed.Model.Model)
	}
}

func TestSelectTextQuerier_ErrorPropagation(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ANTHROPIC_API_KEY", "")

	conf := Configurations{
		Model:     "claude-3-opus",
		ConfigDir: tmp,
	}
	q, err := selectTextQuerier(
		t.Context(),
		conf,
	)
	if err == nil {
		t.Fatal("expected error")
	}
	if errors.Is(err, claierr.ErrModelNotFound) {
		t.Errorf("err = %v, want vendor setup error, not ErrModelNotFound", err)
	}
	if q != nil {
		t.Error("expected nil querier")
	}
}

func TestSelectTextQuerier_Unknown(t *testing.T) {
	tmp := t.TempDir()
	conf := Configurations{
		Model:     "not-a-vendor",
		ConfigDir: tmp,
	}
	q, err := selectTextQuerier(
		t.Context(),
		conf,
	)
	if !errors.Is(err, claierr.ErrModelNotFound) {
		t.Fatalf("err = %v, want ErrModelNotFound", err)
	}
	if q != nil {
		t.Fatalf("expected nil querier")
	}
}

// TestCreateQuerier_UnknownModelKeepsTheWordingAndOffersAReason pins the two
// audiences of the routing failure: the final error keeps its wording, while a
// fallback notice gets one phrase (architecture/model-aliases.md).
func TestCreateQuerier_UnknownModelKeepsTheWordingAndOffersAReason(t *testing.T) {
	conf := Configurations{Model: "not-a-vendor", ConfigDir: t.TempDir()}
	_, err := CreateQuerier(t.Context(), conf)
	if err == nil {
		t.Fatal("CreateQuerier: no error, want the routing failure")
	}
	if want := "failed to find text querier for model: not-a-vendor"; err.Error() != want {
		t.Fatalf("err = %q, want %q", err, want)
	}
	if !errors.Is(err, claierr.ErrModelNotFound) || !claierr.ModelUnavailable(err) {
		t.Fatalf("err = %v, want errors.Is(err, claierr.ErrModelNotFound) and ModelUnavailable(err)", err)
	}
}

func TestSelectTextQuerier_OllamaDeepseekPrefersOllama(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "")
	warnings := make(chan string, 4)
	tmp := t.TempDir()
	conf := Configurations{
		Model:     "ollama:deepseek-r1:8b",
		ConfigDir: tmp,
		CostWarnf: func(format string, args ...any) { warnings <- fmt.Sprintf(format, args...) },
	}
	q, err := selectTextQuerier(
		t.Context(),
		conf,
	)
	t.Logf("%T,\nd: %v", q, debug.IndentedJsonFmt(q))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if q == nil {
		t.Fatal("expected querier")
	}
	waitForQuerierCosts(t, q)
	if !strings.Contains(fmt.Sprintf("%T", q), "ollama.Ollama") {
		t.Fatalf("expected model of type ollama.Ollama, got: %T ", q)
	}
	typed, ok := q.(*Querier[*ollama.Ollama])
	if !ok {
		t.Fatalf("expected text.Querier, got: %T ", q)
	}

	testboil.FailTestIfDiff(t, typed.Model.Model, conf.Model)
	testboil.FailTestIfDiff(t, typed.Model.URL, "http://localhost:11434/v1/chat/completions")
}
