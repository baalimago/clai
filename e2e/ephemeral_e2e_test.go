package e2e

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baalimago/clai/e2e/e2etest"
	pkgtools "github.com/baalimago/clai/pkg/tools"
)

// conversationFiles is every file a saved conversation writes: everything
// under <config>/conversations, which holds the conversation files, the chat
// index, the previous-query record (state/), the directory bindings (dirs/),
// the reasoning sidecars (reasoning/) and the image assets (assets/). Each
// file maps to its modification time and contents, so a rewrite shows.
func conversationFiles(t *testing.T, confDir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := filepath.Join(confDir, "conversations")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		files[strings.TrimPrefix(p, root+string(filepath.Separator))] = fmt.Sprintf("%d %s", info.ModTime().UnixNano(), b)
		return err
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return files
}

func changedFiles(before, after map[string]string) []string {
	var changed []string
	for p, v := range after {
		if before[p] != v {
			changed = append(changed, p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			changed = append(changed, p)
		}
	}
	slices.Sort(changed)
	return changed
}

// Test_e2e_ephemeral_persists_no_conversation pins -ephemeral: the query
// answers and leaves no conversation file, previous-query record, directory
// binding, index entry, sidecar or asset. The same query without the flag
// writes them, which proves the snapshot would see them.
func Test_e2e_ephemeral_persists_no_conversation(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	work := e2etest.ChdirTemp(t)
	if _, status := harness.RunOne(t, work, "-r -cm test q warm up"); status != 0 {
		t.Fatalf("warm-up status = %d", status)
	}
	before := conversationFiles(t, confDir)

	stdout, stderr, status := harness.RunOneStreams(t, work, "-r -ephemeral -cm test q hello")
	if status != 0 || stdout != "hello\n" {
		t.Fatalf("status = %d, stdout = %q, stderr = %q", status, stdout, stderr)
	}
	if changed := changedFiles(before, conversationFiles(t, confDir)); len(changed) > 0 {
		t.Fatalf("-ephemeral changed %q", changed)
	}

	if _, status := harness.RunOne(t, work, "-r -cm test q hello"); status != 0 {
		t.Fatalf("saved run status = %d", status)
	}
	changed := changedFiles(before, conversationFiles(t, confDir))
	seen := map[string]bool{}
	for _, p := range changed {
		switch {
		case p == "state/previousQuery.json":
			seen[p] = true
		case strings.HasPrefix(p, "chat_index."):
			seen["chat index"] = true
		case strings.HasPrefix(p, "dirs/"):
			seen["dirs/"] = true
		case !strings.Contains(p, "/") && strings.HasSuffix(p, ".json"):
			seen["conversation"] = true
		}
	}
	for _, want := range []string{"conversation", "state/previousQuery.json", "dirs/", "chat index"} {
		if !seen[want] {
			t.Errorf("the saved run wrote no %s; changed %q", want, changed)
		}
	}
}

// Test_e2e_ephemeral_on_a_fresh_machine pins -ephemeral where clai never ran:
// configuration is created as on any first run, and no conversation is.
func Test_e2e_ephemeral_on_a_fresh_machine(t *testing.T) {
	e2etest.SetupMainTestConfigDir(t)
	fresh := filepath.Join(t.TempDir(), "fresh")
	t.Setenv("CLAI_CONFIG_DIR", fresh)
	work := e2etest.ChdirTemp(t)

	stdout, stderr, status := harness.RunOneStreams(t, work, "-r -ephemeral -cm test q hello")
	if status != 0 || stdout != "hello\n" {
		t.Fatalf("status = %d, stdout = %q, stderr = %q", status, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(fresh, "textConfig.json")); err != nil {
		t.Fatalf("stat textConfig.json: %v, want the first-run config", err)
	}
	if files := conversationFiles(t, fresh); len(files) > 0 {
		t.Fatalf("conversations hold %q, want none", slices.Sorted(maps.Keys(files)))
	}
}

// Test_e2e_ephemeral_is_inherited_by_a_worker pins the carrier: a clai
// started by an ephemeral run (EphemeralEnv set) persists no conversation,
// even without the flag.
func Test_e2e_ephemeral_is_inherited_by_a_worker(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	work := e2etest.ChdirTemp(t)
	if _, status := harness.RunOne(t, work, "-r -cm test q warm up"); status != 0 {
		t.Fatalf("warm-up status = %d", status)
	}
	before := conversationFiles(t, confDir)
	t.Setenv(pkgtools.EphemeralEnv, "1")

	stdout, stderr, status := harness.RunOneStreams(t, work, "-r -cm test q hello")
	if status != 0 || stdout != "hello\n" {
		t.Fatalf("status = %d, stdout = %q, stderr = %q", status, stdout, stderr)
	}
	if changed := changedFiles(before, conversationFiles(t, confDir)); len(changed) > 0 {
		t.Fatalf("a worker of an ephemeral run changed %q", changed)
	}
}
