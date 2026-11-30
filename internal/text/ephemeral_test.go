package text

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baalimago/clai/internal"
	"github.com/baalimago/clai/internal/asset"
	"github.com/baalimago/clai/internal/asset/assettest"
	"github.com/baalimago/clai/internal/imagegen/route"
	"github.com/baalimago/clai/internal/vendors"
	pub_models "github.com/baalimago/clai/pkg/text/models"
	pkgtools "github.com/baalimago/clai/pkg/tools"
)

// conversationEntries is every file under the config dir's conversations
// dir: conversation files, the index, the previous-query record, directory
// bindings, reasoning sidecars and image assets.
func conversationEntries(t *testing.T, confDir string) []string {
	t.Helper()
	var entries []string
	for _, entry := range configDirEntries(t, confDir) {
		if strings.HasPrefix(entry, "/conversations/") {
			entries = append(entries, entry)
		}
	}
	return entries
}

// TestNewQuerier_ephemeralPersistsNoConversation pins Ephemeral below the
// CLI: the run persists no conversation even though SaveReplyAsConv asks for
// one, while configuration is set up as in any run.
func TestNewQuerier_ephemeralPersistsNoConversation(t *testing.T) {
	conf := responseFormatConf(t)
	conf.ResponseFormat = nil
	conf.SaveReplyAsConv = true
	conf.Ephemeral = true
	q, err := NewQuerier(t.Context(), conf, &vendors.Mock{})
	if err != nil {
		t.Fatalf("NewQuerier: %v", err)
	}
	if q.shouldSaveReply {
		t.Fatal("shouldSaveReply = true under Ephemeral")
	}
	if _, err := q.TextQuery(t.Context(), pub_models.Chat{ID: "unsaved", Messages: []pub_models.Message{{Role: "user", Content: "hello"}}}); err != nil {
		t.Fatalf("TextQuery: %v", err)
	}
	if got := conversationEntries(t, conf.ConfigDir); len(got) != 0 {
		t.Fatalf("conversation files = %v, want none", got)
	}
	if _, err := os.Stat(filepath.Join(conf.ConfigDir, "mock_test_test.json")); err != nil {
		t.Fatalf("stat the vendor config: %v, want it created as in any run", err)
	}
}

func TestApplyFlagOverrides_ephemeral(t *testing.T) {
	var conf Configurations
	ApplyFlagOverrides(&conf, tfWith(t, func(tf *internal.TextFlags) { mustSet(t, &tf.QueryText.Ephemeral, "true") }))
	if !conf.Ephemeral {
		t.Fatal("Ephemeral = false after -ephemeral")
	}
	conf = Configurations{}
	ApplyFlagOverrides(&conf, tfWith(t, nil))
	if conf.Ephemeral {
		t.Fatal("Ephemeral = true without -ephemeral")
	}
	if QueryCommand(QueryCommandDeps{}).Flagset().Lookup("ephemeral") == nil {
		t.Fatal("query registers no -ephemeral flag")
	}
}

func pngRef(png []byte) string {
	sum := sha256.Sum256(png)
	return hex.EncodeToString(sum[:]) + ".png"
}

func imageChat(t *testing.T, shade uint8) (pub_models.Chat, string) {
	t.Helper()
	png, err := assettest.PNG(shade)
	if err != nil {
		t.Fatalf("PNG: %v", err)
	}
	image := pub_models.ImagePart{MIME: "image/png", Origin: pub_models.OriginUser, Data: png}
	return pub_models.Chat{ID: "unsaved", Messages: []pub_models.Message{{Role: "user", Parts: []pub_models.Part{image, pub_models.TextPart{Text: "what is it?"}}}}}, pngRef(png)
}

// TestNewQuerier_ephemeralKeepsImagesInMemory pins the image wiring NewQuerier
// chooses for Ephemeral: one memory store over the config dir's assets, used
// by the default turn and the query command's alike, images not presented,
// and the default image progress in place.
func TestNewQuerier_ephemeralKeepsImagesInMemory(t *testing.T) {
	conf := responseFormatConf(t)
	conf.ResponseFormat = nil
	conf.Ephemeral = true
	q, err := NewQuerier(t.Context(), conf, &vendors.Mock{})
	if err != nil {
		t.Fatalf("NewQuerier: %v", err)
	}
	if q.memoryImages == nil || q.imageWiring().Store != q.memoryImages || q.assetStore() != q.memoryImages {
		t.Fatalf("store = %v, want the memory store for every wiring", q.imageWiring().Store)
	}
	if q.presentsImages() || q.imageProgress() == nil || !q.workersEphemeral {
		t.Fatalf("presentsImages = %t, progress = %v, workersEphemeral = %t", q.presentsImages(), q.imageProgress(), q.workersEphemeral)
	}
	turn, err := newImageTurn(t.Context(), conf.ConfigDir, &conf, internal.NewTextFlags(), QueryCommandDeps{}, route.OtherVendor, q.assetStore())
	if err != nil || turn.Store != q.memoryImages {
		t.Fatalf("query command turn store = %v (%v), want the memory store", turn, err)
	}
	chat, ref := imageChat(t, 3)
	if _, err := q.TextQuery(t.Context(), chat); err != nil {
		t.Fatalf("TextQuery: %v", err)
	}
	if _, err := q.memoryImages.Load(ref); err != nil {
		t.Fatalf("Load the attached image: %v", err)
	}
	if _, err := q.memoryImages.Path(ref); !errors.Is(err, asset.ErrInMemory) {
		t.Fatalf("Path err = %v, want the image kept in memory", err)
	}
	if got := conversationEntries(t, conf.ConfigDir); len(got) != 0 {
		t.Fatalf("conversation files = %v, want none", got)
	}
	normal, err := NewQuerier(t.Context(), responseFormatConf(t), &vendors.Mock{})
	if err != nil {
		t.Fatalf("NewQuerier: %v", err)
	}
	if normal.memoryImages != nil || normal.workersEphemeral {
		t.Fatal("a normal querier must keep its images on disk and its workers normal")
	}
}

// TestTextQuery_ephemeralForgetsTheImagesOfEarlierQueries pins a querier
// reused for many queries (pkg/agent): each query holds the images of the
// chat it answers, so a fresh chat frees the ones before it, and a chat
// passed back keeps its own.
func TestTextQuery_ephemeralForgetsTheImagesOfEarlierQueries(t *testing.T) {
	conf := responseFormatConf(t)
	conf.ResponseFormat = nil
	conf.Ephemeral = true
	q, err := NewQuerier(t.Context(), conf, &vendors.Mock{})
	if err != nil {
		t.Fatalf("NewQuerier: %v", err)
	}
	var refs []string
	var last pub_models.Chat
	for shade := range uint8(10) {
		chat, ref := imageChat(t, shade+1)
		refs = append(refs, ref)
		if last, err = q.TextQuery(t.Context(), chat); err != nil {
			t.Fatalf("TextQuery %d: %v", shade, err)
		}
	}
	held := func() []string {
		var out []string
		for _, ref := range refs {
			if _, err := q.memoryImages.Load(ref); err == nil {
				out = append(out, ref)
			}
		}
		return out
	}
	if got := held(); len(got) != 1 || got[0] != refs[len(refs)-1] {
		t.Fatalf("held = %v, want only the last query's image", got)
	}
	last.Messages = append(last.Messages, pub_models.Message{Role: "user", Content: "and its colour?"})
	if _, err := q.TextQuery(t.Context(), last); err != nil {
		t.Fatalf("TextQuery of the passed-back chat: %v", err)
	}
	if got := held(); len(got) != 1 || got[0] != refs[len(refs)-1] {
		t.Fatalf("held = %v, want the passed-back chat's image kept", got)
	}
}

// TestToolExecutor_handsEphemeralToWorkers pins the carrier: a command an
// ephemeral run starts gets EphemeralEnv, and one a normal run starts does not.
func TestToolExecutor_handsEphemeralToWorkers(t *testing.T) {
	for _, ephemeral := range []bool{false, true} {
		q := &Querier[*MockQuerier]{
			Raw:              true,
			out:              &strings.Builder{},
			workersEphemeral: ephemeral,
			tooling:          tooling{offered: offeredTools(map[string]pub_models.LLMTool{"cmd": pkgtools.Cmd})},
		}
		session := &QuerySession{}
		call := pub_models.Call{ID: "c1", Name: "cmd", Inputs: &pub_models.Input{"command": "echo mode=${" + pkgtools.EphemeralEnv + ":-none}"}}
		if err := (toolExecutor[*MockQuerier]{querier: q}).Execute(t.Context(), session, call); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		want := "mode=none"
		if ephemeral {
			want = "mode=1"
		}
		if out := toolResult(t, session.Chat); !strings.Contains(out, want) {
			t.Fatalf("ephemeral=%t: tool result = %q, want %q", ephemeral, out, want)
		}
	}
}
