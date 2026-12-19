package openrouter

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"testing"
)

func TestSetupConfigMapping(t *testing.T) {
	v := Default
	v.Model = "or:openai/gpt-5.2"
	fp := 0.21
	v.FrequencyPenalty = fp
	mt := 4096
	v.MaxTokens = &mt
	v.PresencePenalty = 0.11
	v.Temperature = 0.55
	v.TopP = 0.66

	t.Setenv("OPENROUTER_API_KEY", "key")
	if err := v.Setup(); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if v.StreamCompleter.Model != "openai/gpt-5.2" {
		t.Fatalf("model: got %q want %q", v.StreamCompleter.Model, "openai/gpt-5.2")
	}
	if v.StreamCompleter.ExtraHeaders["HTTP-Referer"] != "clai" {
		t.Fatalf("http-referer header mismatch: got %q want %q", v.StreamCompleter.ExtraHeaders["HTTP-Referer"], "clai")
	}
	if v.StreamCompleter.ExtraHeaders["X-OpenRouter-Title"] != "clai" {
		t.Fatalf("x-openrouter-title header mismatch: got %q want %q", v.StreamCompleter.ExtraHeaders["X-OpenRouter-Title"], "clai")
	}
}

func TestSetupUsesConfiguredURL(t *testing.T) {
	v := Default
	v.URL = "http://127.0.0.1:9999/api/v1/chat/completions"
	t.Setenv("OPENROUTER_API_KEY", "any-key")
	if err := v.Setup(); err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	if v.StreamCompleter.URL != v.URL {
		t.Fatalf("request URL = %q, want the configured %q", v.StreamCompleter.URL, v.URL)
	}
}

func TestSetupDefaultsToChatURL(t *testing.T) {
	v := Default
	v.URL = ""
	t.Setenv("OPENROUTER_API_KEY", "any-key")
	if err := v.Setup(); err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	if v.StreamCompleter.URL != ChatURL {
		t.Fatalf("request URL = %q, want %q", v.StreamCompleter.URL, ChatURL)
	}
}

func TestConfigJSONRoundTripUsesCanonicalURL(t *testing.T) {
	const configured = "https://configured.example/api/v1/chat/completions"
	original := Default
	original.URL = configured
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("unmarshal config fields: %v", err)
	}
	if _, found := fields["URL"]; found {
		t.Fatalf("config contains the legacy URL key: %s", data)
	}
	var decoded OpenRouter
	if err := jsonv2.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("round-trip config: %v", err)
	}
	if decoded.URL != configured {
		t.Fatalf("round-trip URL = %q, want %q", decoded.URL, configured)
	}
	var decodedV1 OpenRouter
	if err := json.Unmarshal(data, &decodedV1); err != nil {
		t.Fatalf("round-trip config through encoding/json: %v", err)
	}
	if decodedV1.URL != configured {
		t.Fatalf("round-trip URL through encoding/json = %q, want %q", decodedV1.URL, configured)
	}
}

func TestConfigJSONAcceptsLegacyURL(t *testing.T) {
	const (
		legacy    = "https://legacy.example/api/v1/chat/completions"
		canonical = "https://canonical.example/api/v1/chat/completions"
	)
	for _, row := range []struct {
		name  string
		input string
		want  string
	}{
		{name: "legacy only", input: `{"URL":"` + legacy + `"}`, want: legacy},
		{name: "canonical wins", input: `{"URL":"` + legacy + `","url":"` + canonical + `"}`, want: canonical},
	} {
		t.Run(row.name, func(t *testing.T) {
			var decoded OpenRouter
			if err := jsonv2.Unmarshal([]byte(row.input), &decoded); err != nil {
				t.Fatalf("unmarshal config: %v", err)
			}
			if decoded.URL != row.want {
				t.Fatalf("URL = %q, want %q", decoded.URL, row.want)
			}
		})
	}
}

func TestConfigJSONPreservesFieldsAndOmitsRuntimeState(t *testing.T) {
	maxTokens := 123
	original := Default
	original.Model = "or:fixture/model"
	original.ReasoningEffort = "high"
	original.MaxTokens = &maxTokens
	original.StreamCompleter.URL = "https://runtime.example/api/v1/chat/completions"
	original.StreamCompleter.ExtraHeaders = map[string]string{"X-Test": "runtime"}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var decoded OpenRouter
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Model != original.Model || decoded.ReasoningEffort != original.ReasoningEffort || decoded.MaxTokens == nil || *decoded.MaxTokens != maxTokens {
		t.Fatalf("round trip lost config fields: %+v", decoded)
	}
	if decoded.StreamCompleter.URL != "" || decoded.StreamCompleter.ExtraHeaders != nil {
		t.Fatalf("round trip restored runtime state: %+v", decoded.StreamCompleter)
	}
}
