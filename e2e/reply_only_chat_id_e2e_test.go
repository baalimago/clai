package e2e

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/baalimago/clai/e2e/e2etest"
)

func conversationIDs(t *testing.T, confDir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(confDir, "conversations", "*.json"))
	if err != nil {
		t.Fatalf("glob conversations: %v", err)
	}
	ids := make([]string, 0, len(files))
	for _, f := range files {
		ids = append(ids, strings.TrimSuffix(filepath.Base(f), ".json"))
	}
	return ids
}

// The -ro stderr chat id line: one "chat <id>" line, id first.
var replyOnlyChatIDLine = regexp.MustCompile(`(?m)^chat (\S+)$`)

func replyOnlyChatID(t *testing.T, stderr string) string {
	t.Helper()
	found := replyOnlyChatIDLine.FindAllStringSubmatch(stderr, -1)
	if len(found) != 1 {
		t.Fatalf("stderr carries %d chat id lines, want one: %q", len(found), stderr)
	}
	return found[0][1]
}

// A -ro worker names the chat it saved on stderr, in one line, even with the
// summary off; the id then continues the conversation through chat continue.
func Test_e2e_replyOnlyNamesTheChatAndChatContinueFollowsUp(t *testing.T) {
	env := setupForkE2E(t, "gpt-a", "gpt-a")

	stdout, stderr := env.mustRun(t, "-r -ro -qs=false q brief")
	if strings.Contains(stdout, "chat ") {
		t.Fatalf("-ro stdout holds the chat id: %q", stdout)
	}
	id := replyOnlyChatID(t, stderr)
	if got := readChatFile(t, env.confDir, id); got.ID != id {
		t.Fatalf("conversations/%s.json holds chat %q", id, got.ID)
	}
	seeded := len(readChatFile(t, env.confDir, id).Messages)

	env.mustRun(t, "-r -ro chat continue "+id+" follow up")

	continued := readChatFile(t, env.confDir, id)
	if len(continued.Messages) <= seeded {
		t.Fatalf("chat %s did not grow: %v", id, continued.Messages)
	}
	var contents []string
	for _, m := range continued.Messages {
		contents = append(contents, m.Content)
	}
	joined := strings.Join(contents, "\n")
	if !strings.Contains(joined, "brief") || !strings.Contains(joined, "follow up") {
		t.Fatalf("chat %s lost its history or the follow up: %q", id, joined)
	}
	if ids := conversationIDs(t, env.confDir); len(ids) != 1 || ids[0] != id {
		t.Fatalf("conversations = %v, want the one continued chat %s", ids, id)
	}
}

// The summary already names the chat, so -ro adds no second line.
func Test_e2e_replyOnlyWithSummaryPrintsTheChatIDOnce(t *testing.T) {
	env := setupForkE2E(t, "gpt-a", "gpt-a")

	_, stderr := env.mustRun(t, "-r -ro -qs q brief")
	id := summaryChatRow(t, stderr)
	if want := "chat " + id; strings.Contains(stderr, want) {
		t.Fatalf("stderr repeats the summary's chat id as %q: %q", want, stderr)
	}
}

// Under -json the chat record carries the id, so -ro prints no text line.
func Test_e2e_replyOnlyJsonHasNoChatIDLine(t *testing.T) {
	env := setupForkE2E(t, "gpt-a", "gpt-a")

	_, stderr := env.mustRun(t, "-json -ro -qs=false q brief")
	if replyOnlyChatIDLine.MatchString(stderr) {
		t.Fatalf("-json -ro printed a chat id line: %q", stderr)
	}
	if !strings.Contains(stderr, `"type":"chat"`) {
		t.Fatalf("-json -ro stderr lacks the chat record: %q", stderr)
	}
}

// The loop summary has no chat row, so a -ro loop names the chat its last
// iteration saved on stderr, in the same one line.
func Test_e2e_replyOnlyLoopNamesTheSavedChat(t *testing.T) {
	t.Setenv("CLAI_MOCK_COMPLETE_TASK_STATUS", "achieved")
	t.Setenv("CLAI_MOCK_COMPLETE_TASK_SUMMARY", "The goal is achieved.")
	confDir := e2etest.SetupMainTestConfigDir(t)

	stdout, stderr, status := harness.RunOneStreams(t, confDir, "-r -cm test -ro -l -qs=false q run tool_complete_task")
	if status != 0 {
		t.Fatalf("status %d stdout %q stderr %q", status, stdout, stderr)
	}
	id := replyOnlyChatID(t, stderr)
	if got := readChatFile(t, confDir, id); got.ID != id {
		t.Fatalf("conversations/%s.json holds chat %q", id, got.ID)
	}
	if strings.Contains(stdout, "chat "+id) {
		t.Fatalf("-ro loop stdout holds the chat id: %q", stdout)
	}
}

// Under -json the loop's chat record carries the id, so -ro adds no text line.
func Test_e2e_replyOnlyLoopJsonHasNoChatIDLine(t *testing.T) {
	t.Setenv("CLAI_MOCK_COMPLETE_TASK_STATUS", "achieved")
	t.Setenv("CLAI_MOCK_COMPLETE_TASK_SUMMARY", "The goal is achieved.")
	confDir := e2etest.SetupMainTestConfigDir(t)

	_, stderr, status := harness.RunOneStreams(t, confDir, "-json -cm test -ro -l -qs=false q run tool_complete_task")
	if status != 0 {
		t.Fatalf("status %d stderr %q", status, stderr)
	}
	if replyOnlyChatIDLine.MatchString(stderr) {
		t.Fatalf("-json -ro loop printed a chat id line: %q", stderr)
	}
	if !strings.Contains(stderr, `"type":"chat"`) {
		t.Fatalf("-json -ro loop stderr lacks the chat record: %q", stderr)
	}
}
