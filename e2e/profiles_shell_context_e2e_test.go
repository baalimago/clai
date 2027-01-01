package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baalimago/clai/e2e/e2etest"
)

// stubClaiProfiles puts a `clai` stub first on PATH whose `profiles` call
// prints one profile line.
func stubClaiProfiles(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf 'profile /x/orchestrate.json: name=orchestrate model=strong\\n'\n"
	if err := os.WriteFile(filepath.Join(dir, "clai"), []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile(clai stub): %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func savedSystemPrompt(t *testing.T, confDir string) string {
	t.Helper()
	path := e2etest.FindSavedConversationFile(t, confDir)
	var saved struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(e2etest.ReadStringFile(t, path)), &saved); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	for _, msg := range saved.Messages {
		if msg.Role == "system" {
			return msg.Content
		}
	}
	t.Fatalf("%s has no system message", path)
	return ""
}

func Test_e2e_query_shell_context_lists_profiles_with_a_command_tool(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	stubClaiProfiles(t)

	stdout, stderr, status := harness.RunOneStreams(t, confDir, "-cm test -asc default -t cmd q hello")
	if status != 0 {
		t.Fatalf("expected zero status, got %d. stdout=%q stderr=%q", status, stdout, stderr)
	}
	got := savedSystemPrompt(t, confDir)
	if want := "name=orchestrate"; !strings.Contains(got, want) {
		t.Fatalf("system prompt lacks the profiles listing %q:\n%s", want, got)
	}
}

func Test_e2e_query_shell_context_omits_profiles_without_a_command_tool(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	stubClaiProfiles(t)

	stdout, stderr, status := harness.RunOneStreams(t, confDir, "-cm test -asc default q hello")
	if status != 0 {
		t.Fatalf("expected zero status, got %d. stdout=%q stderr=%q", status, stdout, stderr)
	}
	got := savedSystemPrompt(t, confDir)
	if contain := "name=orchestrate"; strings.Contains(got, contain) {
		t.Fatalf("system prompt carries the profiles listing %q without a command tool:\n%s", contain, got)
	}
}
