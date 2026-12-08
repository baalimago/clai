package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	pub_models "github.com/baalimago/clai/pkg/text/models"
)

func sse(event, data string) string {
	return "event: " + event + "\ndata: " + data + "\n\n"
}

func streamCalls(t *testing.T, frames ...string) []pub_models.Call {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, strings.Join(frames, ""))
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	c := Claude{URL: server.URL}
	t.Setenv("ANTHROPIC_API_KEY", "somekey")
	if err := c.Setup(); err != nil {
		t.Fatalf("setup: %v", err)
	}
	out, err := c.StreamCompletions(ctx, pub_models.Chat{Messages: []pub_models.Message{{Role: "user", Content: "go"}}})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	var calls []pub_models.Call
	for evt := range out {
		switch cast := evt.(type) {
		case pub_models.Call:
			calls = append(calls, cast)
		case error:
			if !errors.Is(cast, io.EOF) {
				t.Fatalf("stream error: %v", cast)
			}
		}
	}
	return calls
}

func toolUseFrames(index, id, name, args string) string {
	return sse("content_block_start", `{"type":"content_block_start","index":`+index+`,"content_block":{"type":"tool_use","id":"`+id+`","name":"`+name+`","input":{}}}`) +
		sse("content_block_delta", `{"type":"content_block_delta","index":`+index+`,"delta":{"type":"input_json_delta","partial_json":`+args+`}}`) +
		sse("content_block_stop", `{"type":"content_block_stop","index":`+index+`}`)
}

const (
	messageStartFrame = `{"type":"message_start","message":{"usage":{"input_tokens":3,"output_tokens":1}}}`
	toolUseStopFrame  = `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`
)

func Test_stream_thinkingBlocksRideOnFirstCall(t *testing.T) {
	calls := streamCalls(t,
		sse("message_start", messageStartFrame),
		sse("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`),
		sse("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan "}}`),
		sse("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"it"}}`),
		sse("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}}`),
		sse("content_block_stop", `{"type":"content_block_stop","index":0}`),
		sse("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"SEALED"}}`),
		sse("content_block_stop", `{"type":"content_block_stop","index":1}`),
		sse("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"thinking","thinking":"","signature":"HIDDEN"}}`),
		sse("content_block_stop", `{"type":"content_block_stop","index":2}`),
		toolUseFrames("3", "t1", "ls", `"{\"dir\":\".\"}"`),
		toolUseFrames("4", "t2", "cat", `"{\"file\":\"a.go\"}"`),
		sse("message_delta", toolUseStopFrame),
		sse("message_stop", `{"type":"message_stop"}`),
	)
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2: %#v", len(calls), calls)
	}
	if calls[0].ID != "t1" || calls[1].ID != "t2" || calls[1].Name != "cat" {
		t.Fatalf("calls out of order or mangled: %#v", calls)
	}
	want := []pub_models.ReasoningItem{
		{Type: thinkingBlock, EncryptedContent: "SIG", Summary: []string{"plan it"}},
		{Type: redactedThinkingBlock, EncryptedContent: "SEALED"},
		{Type: thinkingBlock, EncryptedContent: "HIDDEN"},
	}
	if !reflect.DeepEqual(calls[0].ReasoningItems, want) {
		t.Fatalf("first call reasoning items = %#v, want %#v", calls[0].ReasoningItems, want)
	}
	if len(calls[1].ReasoningItems) != 0 {
		t.Fatalf("second call carries reasoning items: %#v", calls[1].ReasoningItems)
	}
}

func Test_stream_unsignedThinkingIsNotKept(t *testing.T) {
	calls := streamCalls(t,
		sse("message_start", messageStartFrame),
		sse("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`),
		sse("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`),
		sse("content_block_stop", `{"type":"content_block_stop","index":0}`),
		toolUseFrames("1", "t1", "ls", `"{}"`),
		sse("message_delta", toolUseStopFrame),
		sse("message_stop", `{"type":"message_stop"}`),
	)
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if len(calls[0].ReasoningItems) != 0 {
		t.Fatalf("a thinking block without a signature cannot be replayed, got %#v", calls[0].ReasoningItems)
	}
}

func thinkingChat() pub_models.Chat {
	return pub_models.Chat{Messages: []pub_models.Message{
		{Role: "system", Content: "be brief"},
		{Role: "user", Content: "first"},
		{
			Role:           "assistant",
			ToolCalls:      []pub_models.Call{{Name: "ls", ID: "old", Inputs: &pub_models.Input{"dir": "."}}},
			ReasoningItems: []pub_models.ReasoningItem{{Type: thinkingBlock, EncryptedContent: "OLDSIG"}},
		},
		{Role: "tool", ToolCallID: "old", Content: "a.go"},
		{Role: "assistant", Content: "a.go"},
		{Role: "user", Content: "second"},
		{
			Role: "assistant",
			ToolCalls: []pub_models.Call{
				{Name: "ls", ID: "t1", Inputs: &pub_models.Input{"dir": "."}},
				{Name: "cat", ID: "t2", Inputs: &pub_models.Input{"file": "a.go"}},
			},
			ReasoningItems: []pub_models.ReasoningItem{
				{Type: thinkingBlock, EncryptedContent: "SIG", Summary: []string{"plan it"}},
				{Type: redactedThinkingBlock, EncryptedContent: "SEALED"},
				{Type: thinkingBlock, EncryptedContent: "HIDDEN"},
				{ID: "rs_1", EncryptedContent: "OPENAI"},
			},
		},
		{Role: "tool", ToolCallID: "t1", Content: "a.go"},
		{Role: "tool", ToolCallID: "t2", Content: "package a"},
	}}
}

func Test_claudifyMessages_replaysThinkingOfTheCurrentToolLoop(t *testing.T) {
	got, err := json.Marshal(claudifyMessages(thinkingChat().Messages))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `[` +
		`{"role":"user","content":[{"type":"text","text":"first"}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"old","name":"ls","input":{"dir":"."}}]},` +
		`{"role":"user","content":[{"type":"tool_result","content":"a.go","tool_use_id":"old"}]},` +
		`{"role":"assistant","content":[{"type":"text","text":"a.go"}]},` +
		`{"role":"user","content":[{"type":"text","text":"second"}]},` +
		`{"role":"assistant","content":[` +
		`{"type":"thinking","thinking":"plan it","signature":"SIG"},` +
		`{"type":"redacted_thinking","data":"SEALED"},` +
		`{"type":"thinking","thinking":"","signature":"HIDDEN"},` +
		`{"type":"tool_use","id":"t1","name":"ls","input":{"dir":"."}},` +
		`{"type":"tool_use","id":"t2","name":"cat","input":{"file":"a.go"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","content":"a.go","tool_use_id":"t1"},{"type":"tool_result","content":"package a","tool_use_id":"t2"}]}` +
		`]`
	if string(got) != want {
		t.Fatalf("claudified messages:\n got %s\nwant %s", got, want)
	}
}

func Test_claudifyMessages_isStableAcrossSteps(t *testing.T) {
	chat := thinkingChat()
	before, err := json.Marshal(claudifyMessages(chat.Messages))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	chat.Messages = append(chat.Messages,
		pub_models.Message{
			Role:           "assistant",
			ToolCalls:      []pub_models.Call{{Name: "ls", ID: "t3", Inputs: &pub_models.Input{}}},
			ReasoningItems: []pub_models.ReasoningItem{{Type: thinkingBlock, EncryptedContent: "NEXT"}},
		},
		pub_models.Message{Role: "tool", ToolCallID: "t3", Content: "b.go"},
	)
	after, err := json.Marshal(claudifyMessages(chat.Messages))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	prefix := strings.TrimSuffix(string(before), "]")
	if !strings.HasPrefix(string(after), prefix) {
		t.Fatalf("a later step rewrote earlier turns:\nbefore %s\n after %s", before, after)
	}
}

func Test_constructRequest_reasoningEffort(t *testing.T) {
	hi := pub_models.Chat{Messages: []pub_models.Message{{Role: "user", Content: "hi"}}}
	withFormat := &Claude{Model: "claude-sonnet-5-5", URL: "http://localhost/v1/messages", ReasoningEffort: "low"}
	withFormat.SetResponseFormat(cacheSchemaFormat())
	tests := []struct {
		name       string
		c          *Claude
		wantEffort any
		wantFormat bool
		wantConfig bool
	}{
		{"unset keeps the API default", &Claude{Model: "claude-sonnet-5-5", URL: "http://localhost/v1/messages"}, nil, false, false},
		{"set", &Claude{Model: "claude-sonnet-5-5", URL: "http://localhost/v1/messages", ReasoningEffort: "medium"}, "medium", false, true},
		{"set with a response format", withFormat, "low", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got map[string]any
			if err := json.Unmarshal(rawBody(t, tt.c, hi), &got); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			cfg, hasConfig := got["output_config"].(map[string]any)
			if hasConfig != tt.wantConfig {
				t.Fatalf("output_config present = %v, want %v: %#v", hasConfig, tt.wantConfig, got["output_config"])
			}
			if cfg["effort"] != tt.wantEffort {
				t.Fatalf("effort = %#v, want %#v", cfg["effort"], tt.wantEffort)
			}
			if _, hasFormat := cfg["format"]; hasFormat != tt.wantFormat {
				t.Fatalf("format present = %v, want %v", hasFormat, tt.wantFormat)
			}
		})
	}
}
