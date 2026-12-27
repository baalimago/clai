package text

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baalimago/clai/internal/jsonl"
	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/runenv"
	"github.com/baalimago/clai/internal/stdio"
	pub_models "github.com/baalimago/clai/pkg/text/models"
)

func toolCallMessages() []pub_models.Message {
	call := func(id, name string) pub_models.Message {
		return pub_models.Message{Role: "assistant", ToolCalls: []pub_models.Call{{ID: id, Name: name}}}
	}
	result := func(id, content string) pub_models.Message {
		return pub_models.Message{Role: "tool", ToolCallID: id, Content: content}
	}
	return []pub_models.Message{
		{Role: "user", Content: "go"},
		call("a", "go"), result("a", "ERROR: tool \"go\" failed: exit status 1"),
		call("b", "cat"), result("b", "package main"),
		call("c", "cat"), result("c", "package main"),
		call("d", "apply_patch"), result("d", "patched"),
		call("e", "go"), result("e", "ok"),
		{Role: "assistant", Content: "done"},
	}
}

func TestLoopToolCalls(t *testing.T) {
	got := runToolCalls(toolCallMessages())
	want := []RunToolCall{
		{Name: "go", Failed: true},
		{Name: "cat"},
		{Name: "cat"},
		{Name: "apply_patch"},
		{Name: "go"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("runToolCalls = %+v, want %+v", got, want)
	}
}

func TestLoopToolCalls_unmatchedResultIsNamedUnknown(t *testing.T) {
	got := runToolCalls([]pub_models.Message{{Role: "tool", ToolCallID: "x", Content: "out"}})
	if want := []RunToolCall{{Name: "unknown"}}; !slices.Equal(got, want) {
		t.Fatalf("runToolCalls = %+v, want %+v", got, want)
	}
}

func TestLoopToolsLine(t *testing.T) {
	if got, want := loopToolsLine(runToolCalls(toolCallMessages())), "go ✗ · cat ×2 · apply_patch · go"; got != want {
		t.Fatalf("loopToolsLine = %q, want %q", got, want)
	}
	if got := loopToolsLine(nil); got != "" {
		t.Fatalf("loopToolsLine(nil) = %q, want empty", got)
	}
}

func TestLoopProgress_HeaderShowsToolsOnceSettled(t *testing.T) {
	p := LoopProgress{Iteration: 1, MaxIterations: 3, Phase: "plan", ToolCalls: []RunToolCall{{Name: "go", Failed: true}, {Name: "cat"}}}
	if lines := p.Header(); len(lines) != 1 {
		t.Fatalf("header lines before settle = %d, want 1", len(lines))
	}
	p.ShowTools = true
	lines := p.Header()
	if len(lines) != 2 {
		t.Fatalf("header lines after settle = %d, want 2", len(lines))
	}
	var row strings.Builder
	for _, s := range lines[1].Spans {
		row.WriteString(s.Text)
	}
	if got, want := row.String(), "↳ go ✗ · cat"; got != want {
		t.Fatalf("tools row = %q, want %q", got, want)
	}
}

func TestLoopSummary_Lines(t *testing.T) {
	s := LoopSummary{
		End:           LoopEndAchieved,
		Iterations:    3,
		MaxIterations: 10,
		Duration:      2*time.Minute + 14*time.Second + 300*time.Millisecond,
		RunTally:      sampleTally(),
	}
	want := []string{
		"▸ loop achieved after 3/10 iterations in 2m14s",
		"  tokens  41.2k in (12k cached) · 3.12k out",
		"  cost    ~$0.18",
		"  tools   6 calls, 1 failed: go ×3 · cat ×2 · apply_patch",
	}
	if got := s.Lines(); !slices.Equal(got, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestLoopSummary_LinesWithoutCostOrTools(t *testing.T) {
	s := LoopSummary{End: LoopEndStopped, Iterations: 1, Duration: 900 * time.Millisecond}
	want := []string{
		"▸ loop stopped after 1/∞ iterations in 0s",
		"  tokens  0 in · 0 out",
		"  cost    unknown (no price for this model)",
		"  tools   none",
	}
	if got := s.Lines(); !slices.Equal(got, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestLoopEnd_String(t *testing.T) {
	for end, want := range map[LoopEnd]string{
		LoopEndAchieved:  "achieved",
		LoopEndBlocked:   "blocked",
		LoopEndExhausted: "exhausted",
		LoopEndStopped:   "stopped",
		LoopEnd(99):      "unknown",
	} {
		if got := end.String(); got != want {
			t.Fatalf("LoopEnd(%d).String() = %q, want %q", end, got, want)
		}
	}
}

// The loop carries the conversation its last iteration saved to the end-of-run
// summary, so a -ro loop can name it on stderr.
func TestLoopRunner_SetsTheSavedChatIDOnTheSummary(t *testing.T) {
	recorder := NewCompletionRecorder("")
	fake := &recordingLoopQuerier{
		saved: "iteration-chat-id",
		handle: func(ctx context.Context, _ int, chat pub_models.Chat) (pub_models.Chat, error) {
			if _, err := recorder.CallWithContext(ctx, loopInput("achieved", "done")); err != nil {
				return pub_models.Chat{}, err
			}
			return chat, nil
		},
	}
	runner := NewLoopRunner(fake, recorder, LoopConfig{SeedChat: loopSeedChat(), MaxIterations: 1})

	if err := runner.Query(t.Context()); err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(fake.summaries) != 1 || fake.summaries[0].ChatID != "iteration-chat-id" {
		t.Fatalf("summaries = %+v, want the iteration's saved chat id", fake.summaries)
	}
}

// The reported id is the last iteration's: a continuing iteration's chat the
// loop moved away from is not the one named.
func TestLoopRunner_SavedChatIDFollowsTheLastIteration(t *testing.T) {
	recorder := NewCompletionRecorder("")
	fake := &recordingLoopQuerier{}
	fake.handle = func(ctx context.Context, iteration int, chat pub_models.Chat) (pub_models.Chat, error) {
		fake.saved = fmt.Sprintf("chat-%d", iteration)
		if iteration == 2 {
			if _, err := recorder.CallWithContext(ctx, loopInput("achieved", "done")); err != nil {
				return pub_models.Chat{}, err
			}
		}
		return chat, nil
	}
	runner := NewLoopRunner(fake, recorder, LoopConfig{SeedChat: loopSeedChat(), MaxIterations: 5})

	if err := runner.Query(t.Context()); err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(fake.summaries) != 1 || fake.summaries[0].ChatID != "chat-2" {
		t.Fatalf("summaries = %+v, want the last iteration's chat id", fake.summaries)
	}
}

// replyOnlyLoopQuerier is a -ro querier whose loop iterations save the chat
// they run on.
func replyOnlyLoopQuerier(t *testing.T, printed *strings.Builder) *Querier[*MockQuerier] {
	t.Helper()
	q := replyOnlyQuerier(t, printed)
	q.Model.streamFn = func(context.Context, pub_models.Chat) (chan models.CompletionEvent, error) {
		events := make(chan models.CompletionEvent, 2)
		events <- "The answer."
		events <- models.StopEvent{}
		close(events)
		return events, nil
	}
	return q
}

// Under -ro a loop ends with the chat id line on stderr: the loop summary has
// no chat row, so the loop names the chat the way a plain -ro query does.
func TestQuerier_ReplyOnlyLoopNamesTheSavedChat(t *testing.T) {
	var printed, errOut strings.Builder
	q := replyOnlyLoopQuerier(t, &printed)
	q.errOut = &errOut
	recorder := NewCompletionRecorder("")
	runner := NewLoopRunner(q, recorder, LoopConfig{SeedChat: loopSeedChat(), GoalPrompt: "g", MaxIterations: 1})

	if err := runner.Query(t.Context()); err == nil {
		t.Fatal("Query = nil, want the exhausted loop error")
	}
	saved := q.LastSavedChatID()
	if saved == "" {
		t.Fatal("the loop iteration saved no chat")
	}
	if got := strings.Count(errOut.String(), "chat "+saved+"\n"); got != 1 {
		t.Fatalf("-ro loop stderr carries %d chat id lines, want one: %q", got, errOut.String())
	}
	if want := "chat " + saved + "\n"; strings.TrimSpace(errOut.String()) != strings.TrimSpace(want) {
		t.Fatalf("-ro loop stderr = %q, want the one chat id line %q", errOut.String(), want)
	}
}

// Under -json the loop's chat record carries the id, so -ro adds no text line.
func TestQuerier_ReplyOnlyLoopJsonHasNoChatIDLine(t *testing.T) {
	var printed, errOut strings.Builder
	env := runenv.New(runenv.Config{
		Streams: stdio.New(stdio.Config{Format: jsonl.FormatJSON, Stdin: strings.NewReader(""), Stdout: &printed, Stderr: &errOut}),
		Format:  jsonl.FormatJSON,
	})
	q := replyOnlyLoopQuerier(t, &printed)
	q.json = newJSONDisplay(runenv.With(t.Context(), env))
	q.errOut = &errOut
	runner := NewLoopRunner(q, NewCompletionRecorder(""), LoopConfig{SeedChat: loopSeedChat(), GoalPrompt: "g", MaxIterations: 1})

	if err := runner.Query(t.Context()); err == nil {
		t.Fatal("Query = nil, want the exhausted loop error")
	}
	if saved := q.LastSavedChatID(); saved == "" || strings.Contains(errOut.String(), "chat "+saved+"\n") {
		t.Fatalf("-json -ro loop printed a chat id line (saved %q): %q", saved, errOut.String())
	}
	if !strings.Contains(errOut.String(), `"type":"chat"`) {
		t.Fatalf("-json -ro loop stderr lacks the chat record: %q", errOut.String())
	}
}

func sampleTally() RunTally {
	return RunTally{
		Usage: pub_models.Usage{
			PromptTokens:        41203,
			CompletionTokens:    3118,
			PromptTokensDetails: pub_models.PromptTokensDetails{CachedTokens: 12004},
		},
		CostUSD: 0.1834,
		HasCost: true,
		ToolCalls: []RunToolCall{
			{Name: "go", Failed: true}, {Name: "cat"}, {Name: "cat"}, {Name: "go"}, {Name: "go"}, {Name: "apply_patch"},
		},
	}
}
