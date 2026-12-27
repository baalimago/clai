package models

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestChatQueriesBackwardCompatibleUnmarshal(t *testing.T) {
	raw := `{"created":"2026-01-02T03:04:05Z","id":"chat-1","messages":[{"role":"user","content":"hello"}]}`
	var got Chat
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal old chat json: %v", err)
	}
	if got.ID != "chat-1" {
		t.Fatalf("id mismatch: got %q", got.ID)
	}
	if len(got.Queries) != 0 {
		t.Fatalf("expected no queries, got %d", len(got.Queries))
	}
	if got.HasCostEstimates() {
		t.Fatal("expected HasCostEstimates to be false")
	}
	if got.Model != "" || got.Tools != nil {
		t.Fatalf("old chat shaping = model %q tools %v, want absent", got.Model, got.Tools)
	}
}

func TestChatContinuationShapingRoundTrip(t *testing.T) {
	off := ""
	b, err := json.Marshal(Chat{ID: "c", Model: "gpt-worker", Tools: &off})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"model":"gpt-worker"`) || !strings.Contains(string(b), `"tools":""`) {
		t.Fatalf("shaping not persisted: %s", b)
	}
	var got Chat
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Model != "gpt-worker" || got.Tools == nil || *got.Tools != "" {
		t.Fatalf("round trip = model %q tools %v", got.Model, got.Tools)
	}
}

func TestChatQueriesRoundTrip(t *testing.T) {
	chat := Chat{
		Created: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		ID:      "chat-1",
		Messages: []Message{
			{Role: "user", Content: "hello"},
		},
		Queries: []QueryCost{
			{
				CreatedAt: time.Date(2026, 1, 2, 3, 5, 5, 0, time.UTC),
				CostUSD:   0.12,
				Model:     "openai/gpt-4.1-mini",
				Usage: Usage{
					PromptTokens:     10,
					CompletionTokens: 2,
					TotalTokens:      12,
				},
			},
		},
	}
	b, err := json.Marshal(chat)
	if err != nil {
		t.Fatalf("marshal chat: %v", err)
	}
	var roundTripped Chat
	if err := json.Unmarshal(b, &roundTripped); err != nil {
		t.Fatalf("unmarshal chat: %v", err)
	}
	if len(roundTripped.Queries) != 1 {
		t.Fatalf("queries length mismatch: got %d", len(roundTripped.Queries))
	}
	if roundTripped.Queries[0].Model != "openai/gpt-4.1-mini" {
		t.Fatalf("query model mismatch: got %q", roundTripped.Queries[0].Model)
	}
	if !roundTripped.Queries[0].CreatedAt.Equal(chat.Queries[0].CreatedAt) {
		t.Fatalf("query created_at mismatch: got %v want %v", roundTripped.Queries[0].CreatedAt, chat.Queries[0].CreatedAt)
	}
}

func TestChatTotalCostUSD(t *testing.T) {
	chat := Chat{
		Queries: []QueryCost{{CostUSD: 0.10}, {CostUSD: 1.25}, {CostUSD: 0.005}},
	}
	got := chat.TotalCostUSD()
	want := 1.355
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("total cost mismatch: got %v want %v", got, want)
	}
}

func TestChatHasCostEstimates(t *testing.T) {
	if (Chat{}).HasCostEstimates() {
		t.Fatal("expected empty chat to not have cost estimates")
	}
	if !(Chat{Queries: []QueryCost{{CostUSD: 0}}}).HasCostEstimates() {
		t.Fatal("expected chat with queries to have cost estimates")
	}
}

func TestMessageJSON(t *testing.T) {
	// Test round-trip with simple string content
	simpleMsg := Message{Role: "user", Content: "hello world"}
	data, err := json.Marshal(simpleMsg)
	if err != nil {
		t.Fatalf("failed to marshal simple message: %v", err)
	}
	var decodedSimple Message
	if err := json.Unmarshal(data, &decodedSimple); err != nil {
		t.Fatalf("failed to unmarshal simple message: %v", err)
	}
	if decodedSimple.Role != simpleMsg.Role || decodedSimple.Content != simpleMsg.Content {
		t.Errorf("simple message roundtrip mismatch. got: %+v, want: %+v", decodedSimple, simpleMsg)
	}
	if len(decodedSimple.Parts) != 0 {
		t.Errorf("expected nil/empty Parts, got %v", decodedSimple.Parts)
	}

	// A legacy content array decodes into Parts.
	data = []byte(`{"content":[{"text":"describe this image","type":"text"},{"type":"image_url","image_url":{"url":"data:image/png;base64,` + onePixelPNG + `","detail":"high"}}],"role":"user"}`)
	var decodedParts Message
	if err := json.Unmarshal(data, &decodedParts); err != nil {
		t.Fatalf("failed to unmarshal parts message: %v", err)
	}
	if decodedParts.Role != "user" {
		t.Errorf("parts message role mismatch. got: %v, want: user", decodedParts.Role)
	}
	if decodedParts.Content != "" {
		t.Errorf("expected only Parts, got Content %q", decodedParts.Content)
	}
	want := []Part{
		TextPart{Text: "describe this image"},
		ImagePart{Origin: OriginUser, MIME: "image/png", Data: pngBytes(t)},
	}
	if !reflect.DeepEqual(decodedParts.Parts, want) {
		t.Fatalf("Parts mismatch:\nwant: %#v\n got: %#v", want, decodedParts.Parts)
	}
}

func TestMessageJSONReasoningContentRoundTrip(t *testing.T) {
	msg := Message{
		Role:             "assistant",
		Content:          "I will call a tool.",
		ReasoningContent: "Need current files.",
		ToolCalls:        []Call{{ID: "call-1", Name: "ls", Type: "function"}},
	}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("failed to marshal message: %v", err)
	}

	var encoded map[string]any
	if err := json.Unmarshal(data, &encoded); err != nil {
		t.Fatalf("failed to unmarshal encoded message: %v", err)
	}
	if got, _ := encoded["reasoning_content"].(string); got != msg.ReasoningContent {
		t.Fatalf("reasoning_content missing from json: got %q", got)
	}

	var decoded Message
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal message: %v", err)
	}
	if decoded.ReasoningContent != msg.ReasoningContent {
		t.Fatalf("reasoning_content roundtrip mismatch: got %q", decoded.ReasoningContent)
	}
}

func TestMessageJSONPreservesMultiLineSystemContentAsString(t *testing.T) {
	msg := Message{
		Role:    "system",
		Content: "<shell context>\ncwd: /tmp/project\n\nhost: box\n</shell context>\nSYSTEM",
	}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("failed to marshal message: %v", err)
	}

	var encoded map[string]any
	if err := json.Unmarshal(data, &encoded); err != nil {
		t.Fatalf("failed to unmarshal encoded message: %v", err)
	}
	content, ok := encoded["content"].(string)
	if !ok {
		t.Fatalf("expected content to encode as string, got %T", encoded["content"])
	}
	if content != msg.Content {
		t.Fatalf("content mismatch:\nwant: %q\n got: %q", msg.Content, content)
	}

	var decoded Message
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal message: %v", err)
	}
	if decoded.Content != msg.Content {
		t.Fatalf("roundtrip content mismatch:\nwant: %q\n got: %q", msg.Content, decoded.Content)
	}
	if len(decoded.Parts) != 0 {
		t.Fatalf("expected no content parts, got %d", len(decoded.Parts))
	}
}

func TestChatHelpers(t *testing.T) {
	c := Chat{
		Created: time.Now(),
		ID:      "id1",
		Messages: []Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "u1"},
			{Role: "assistant", Content: "a"},
			{Role: "user", Content: "u2"},
		},
	}

	// First system
	if m, err := c.FirstSystemMessage(); err != nil || m.Content != "sys" {
		t.Fatalf("FirstSystemMessage unexpected: %v, %v", m, err)
	}
	// First user
	if m, err := c.FirstUserMessage(); err != nil || m.Content != "u1" {
		t.Fatalf("FirstUserMessage unexpected: %v, %v", m, err)
	}
	// Last of role
	m, idx, err := c.LastOfRole("user")
	if err != nil || m.Content != "u2" || idx != 3 {
		t.Fatalf("LastOfRole unexpected: %v, %v, %d", m, err, idx)
	}
	// Missing role
	if _, _, err := c.LastOfRole("none"); err == nil {
		t.Fatalf("expected error for missing role")
	}
}

func TestMessageString(t *testing.T) {
	// Test with Content field set
	msg := Message{Role: "user", Content: "hello"}
	if msg.String() != "hello" {
		t.Errorf("expected 'hello', got %q",
			msg.String())
	}

	// Test with Parts text
	msg = Message{
		Role:  "user",
		Parts: []Part{TextPart{Text: "from parts"}},
	}
	if msg.String() != "from parts" {
		t.Errorf("expected 'from parts', got %q",
			msg.String())
	}

	// Test with image only in Parts
	msg = Message{
		Role:  "user",
		Parts: []Part{ImagePart{Asset: "abcdef.png"}},
	}
	if msg.String() != "" {
		t.Errorf("expected empty string, got %q",
			msg.String())
	}

	// Test with decoded Parts (image first)
	msg = Message{
		Role:  "user",
		Parts: []Part{ImagePart{Asset: "abcdef.png"}, TextPart{Text: "from decoded parts"}},
	}
	if msg.String() != "from decoded parts" {
		t.Errorf("expected 'from decoded parts', got %q",
			msg.String())
	}

	// Test empty message
	msg = Message{Role: "user"}
	if msg.String() != "" {
		t.Errorf("expected empty string, got %q",
			msg.String())
	}

	// Test Content takes precedence over Parts
	msg = Message{
		Role:    "user",
		Content: "content text",
		Parts:   []Part{TextPart{Text: "parts text"}},
	}
	if msg.String() != "content text" {
		t.Errorf("expected 'content text', got %q",
			msg.String())
	}
}

// TestQueryCost_purposeRoundTrip pins the QueryCost.Purpose contract: the key
// is omitted for cost-manager rows and round-trips for summarizer rows.
func TestQueryCost_purposeRoundTrip(t *testing.T) {
	plain, err := json.Marshal(QueryCost{Model: "m"})
	if err != nil {
		t.Fatalf("marshal plain row: %v", err)
	}
	if strings.Contains(string(plain), `"purpose"`) {
		t.Fatalf("empty purpose must be omitted, got %s", plain)
	}

	b, err := json.Marshal(QueryCost{Model: "m", Purpose: "summary"})
	if err != nil {
		t.Fatalf("marshal summary row: %v", err)
	}
	if !strings.Contains(string(b), `"purpose":"summary"`) {
		t.Fatalf("purpose not serialized, got %s", b)
	}
	var got QueryCost
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal summary row: %v", err)
	}
	if got.Purpose != "summary" {
		t.Fatalf("purpose = %q, want summary", got.Purpose)
	}
}

func TestChat_titleSummaryRoundTrip(t *testing.T) {
	at := time.Date(2026, 9, 9, 10, 0, 0, 0, time.UTC)
	b, err := json.Marshal(Chat{ID: "c", Title: "T", Summary: "S", SummaryAt: at})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{`"title":"T"`, `"summary":"S"`, `"summary_at":"2026-09-09T10:00:00Z"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("missing %s in %s", want, b)
		}
	}
	var got Chat
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Title != "T" || got.Summary != "S" || !got.SummaryAt.Equal(at) {
		t.Fatalf("round trip mismatch: %+v", got)
	}
}

func TestChat_summaryAtOmittedWhenZero(t *testing.T) {
	b, err := json.Marshal(Chat{ID: "c"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, key := range []string{`"title"`, `"summary"`, `"summary_at"`} {
		if strings.Contains(string(b), key) {
			t.Fatalf("zero %s must be omitted, got %s", key, b)
		}
	}
}
