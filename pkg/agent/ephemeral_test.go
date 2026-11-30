package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/baalimago/clai/pkg/text/models"
)

type verdict struct {
	Verdict string `json:"verdict"`
}

// TestEphemeral_persistsNoConversation pins Ephemeral: a typed query answers,
// leaves no file under the conversations dir and names no conversation path.
// The mock answers with the user message.
func TestEphemeral_persistsNoConversation(t *testing.T) {
	t.Setenv("CLAI_DISABLE_COST_ERR_LOG_GOROUTINE", "1")
	root := t.TempDir()
	querier := NewTypedMetadata[verdict](WithModel("mock_test"), WithConfigDir(root), Ephemeral())
	if err := querier.Setup(t.Context()); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	got, meta, err := querier.Query(t.Context(), models.Chat{ID: "unsaved", Messages: []models.Message{{Role: "user", Content: `{"verdict": "ship"}`}}})
	if err != nil || got.Verdict != "ship" {
		t.Fatalf("Query = %+v, %v; want the echoed verdict", got, err)
	}
	if meta.ConversationPath != "" {
		t.Fatalf("ConversationPath = %q, want empty: nothing was saved", meta.ConversationPath)
	}
	var files []string
	err = filepath.WalkDir(filepath.Join(root, "clai", "conversations"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return err
	})
	if err != nil || len(files) != 0 {
		t.Fatalf("conversations hold %v (%v), want none", files, err)
	}
}

func TestEphemeral_setsTheInternalConfig(t *testing.T) {
	saved := New()
	if conf := saved.asInternalConfig(); !conf.SaveReplyAsConv || conf.Ephemeral {
		t.Fatalf("default config saves = %t, ephemeral = %t", conf.SaveReplyAsConv, conf.Ephemeral)
	}
	unsaved := New(Ephemeral())
	if conf := unsaved.asInternalConfig(); !conf.SaveReplyAsConv || !conf.Ephemeral {
		t.Fatalf("Ephemeral config saves = %t, ephemeral = %t", conf.SaveReplyAsConv, conf.Ephemeral)
	}
}

func TestConversationPath(t *testing.T) {
	saved := New(WithConfigDir(t.TempDir()))
	if got := saved.conversationPath("c"); got != filepath.Join(saved.cfgDir, "conversations", "c.json") {
		t.Fatalf("conversationPath = %q", got)
	}
	ephemeral := New(Ephemeral())
	if got := ephemeral.conversationPath("c"); got != "" {
		t.Fatalf("ephemeral conversationPath = %q, want empty", got)
	}
}
