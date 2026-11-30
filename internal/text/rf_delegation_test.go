package text

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/jsonl"
	"github.com/baalimago/clai/internal/modelalias"
	"github.com/baalimago/clai/internal/runenv"
	"github.com/baalimago/clai/internal/stdio"
	"github.com/baalimago/clai/pkg/diagnostic"
	pub_models "github.com/baalimago/clai/pkg/text/models"
)

type rfNotices struct {
	mu   sync.Mutex
	seen []string
}

func (n *rfNotices) Report(_ context.Context, e diagnostic.Event) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.seen = append(n.seen, e.Message)
	return nil
}

func rfContext() (context.Context, *rfNotices) {
	n := &rfNotices{}
	streams := stdio.New(stdio.Config{Format: jsonl.FormatText, Stdin: strings.NewReader(""), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	return runenv.With(context.Background(), runenv.New(runenv.Config{Streams: streams, Reporter: n})), n
}

func rfSchema() *pub_models.ResponseFormat {
	return &pub_models.ResponseFormat{Type: "json_schema", Schema: &pub_models.JSONSchema{Name: "triage", Schema: map[string]any{"urgent": map[string]any{"type": "noul"}}}}
}

type delegated struct {
	model  string
	input  string
	images []decision.Image
	n      int
	calls  int
}

func (d *delegated) delegate(_ context.Context, model string, questions map[string]any, input string, images []decision.Image) error {
	d.model, d.input, d.images, d.n = model, input, images, len(questions)
	d.calls++
	return nil
}

func TestRfDelegationHandsAPlainJevRunToDecide(t *testing.T) {
	ctx, notices := rfContext()
	got := &delegated{}
	conf := &Configurations{Model: "jev-latest", ResponseFormat: rfSchema(), PostProccessedPrompt: "the state"}
	conf.InitialChat.Messages = []pub_models.Message{{Role: "user", Parts: []pub_models.Part{
		pub_models.ImagePart{MIME: "image/png", Data: []byte("png")},
		pub_models.ImagePart{MIME: "image/png", Asset: "stored.png"},
		pub_models.TextPart{Text: "the state"},
	}}}
	q := rfDelegation(ctx, conf, got.delegate)
	if q == nil {
		t.Fatal("jev-latest with -rf was not delegated")
	}
	if err := q.Query(context.Background()); err != nil {
		t.Fatalf("Query: %v", err)
	}
	if got.model != "jev-latest" || got.input != "the state" || got.n != 1 || len(got.images) != 1 || string(got.images[0].Data) != "png" {
		t.Fatalf("delegated %+v", got)
	}
	if !q.(delegatedQuestions).SuppressCompletionNotification() {
		t.Fatal("the delegated reply rings the bell")
	}
	if len(notices.seen) != 1 || !strings.Contains(notices.seen[0], "query -rf with jev-latest is deprecated and is removed in "+RfJevRemovalRelease) {
		t.Fatalf("notices = %q", notices.seen)
	}
}

func TestRfDelegationKeepsRunsWithMoreInputOnTheJevVendor(t *testing.T) {
	twoUsers := []pub_models.Message{{Role: "user", Content: "earlier"}, {Role: "assistant", Content: "ok"}, {Role: "user", Content: "now"}}
	for name, conf := range map[string]*Configurations{
		"glob":          {Glob: "files"},
		"reply":         {ReplyMode: true},
		"dir reply":     {DirReplyMode: true},
		"reply to chat": {ReplyChatID: "abc"},
		"history":       {InitialChat: pub_models.Chat{Messages: twoUsers}},
		"alias":         {Model: "decider", ModelAliases: modelalias.Table{"decider": {"gpt-6-luna", "jev-latest"}}},
	} {
		t.Run(name, func(t *testing.T) {
			if conf.Model == "" {
				conf.Model = "jev-latest"
			}
			conf.ResponseFormat = rfSchema()
			ctx, notices := rfContext()
			got := &delegated{}
			if q := rfDelegation(ctx, conf, got.delegate); q != nil {
				t.Fatal("delegated a run whose input is more than its prompt")
			}
			if len(notices.seen) != 1 || !strings.Contains(notices.seen[0], "query -rf with jev-latest is deprecated") {
				t.Fatalf("notices = %q, want the deprecation notice", notices.seen)
			}
		})
	}
}

func TestRfDelegationIgnoresOtherRuns(t *testing.T) {
	got := &delegated{}
	for name, conf := range map[string]*Configurations{
		"no -rf":     {Model: "jev-latest"},
		"chat model": {Model: "gpt-6-luna", ResponseFormat: rfSchema()},
		"chat alias": {Model: "strong", ResponseFormat: rfSchema(), ModelAliases: modelalias.Table{"strong": {"gpt-6-luna"}}},
	} {
		ctx, notices := rfContext()
		if q := rfDelegation(ctx, conf, got.delegate); q != nil || len(notices.seen) != 0 {
			t.Errorf("%s: delegated %t, notices %q", name, q != nil, notices.seen)
		}
	}
	ctx, notices := rfContext()
	if q := rfDelegation(ctx, &Configurations{Model: "jev-latest", ResponseFormat: rfSchema()}, nil); q != nil || len(notices.seen) != 1 {
		t.Fatalf("without a delegate: delegated %t, notices %q", q != nil, notices.seen)
	}
	if got.calls != 0 {
		t.Fatalf("the delegate ran %d times", got.calls)
	}
}
