package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baalimago/clai/e2e/e2etest"
	"github.com/baalimago/clai/internal/decision/decisiontest"
	"github.com/baalimago/clai/internal/modelalias"
	"github.com/baalimago/clai/internal/text"
	"github.com/baalimago/clai/internal/utils"
)

const decideJevReply = `{"model":"jev-1.14.0","answers":{"urgent":{"type":"noul","noul":0.97},"kind":{"type":"refusal"}},"usage":{"input_tokens":1000,"output_tokens":4}}`

const decideQuestions = `{"version": 1, "questions": {
  "urgent": {"type": "noul", "instructions": "Is this urgent?"},
  "kind": {"type": "choice", "instructions": "Which kind?", "criteria": {"bug": "A defect", "feature": "A request"}}}}`

// decideStand points jev-latest's vendor config at a stand-in System One and
// sets its key; the config holds no price, so decide adds Jev's.
func decideStand(t *testing.T, status int, reply string) (string, *decisiontest.Provider) {
	t.Helper()
	confDir := e2etest.SetupMainTestConfigDir(t)
	t.Setenv("TYPESAFE_API_KEY", "stub")
	provider := decisiontest.Serve(t, status, reply)
	vendorConf := filepath.Join(confDir, "typesafe_jev_jev-latest.json")
	if err := os.WriteFile(vendorConf, []byte(`{"model":"jev-latest","url":"`+provider.URL+`/v1/systemone"}`), 0o644); err != nil {
		t.Fatalf("write vendor config: %v", err)
	}
	return confDir, provider
}

func writeQuestions(t *testing.T, dir, doc string) string {
	t.Helper()
	path := filepath.Join(dir, "q.json")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatalf("write questions: %v", err)
	}
	return path
}

// Test_e2e_decide_reply_and_no_persistence pins duls's call, `decide -dm
// jev-latest /dev/fd/N {}` with the questions on a pipe and the state on
// stdin: stdout is one reply line whose cost is the usage times Jev's seeded
// price, and nothing is persisted.
func Test_e2e_decide_reply_and_no_persistence(t *testing.T) {
	confDir, provider := decideStand(t, http.StatusOK, decideJevReply)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := w.WriteString(decideQuestions); err != nil {
		t.Fatalf("write questions: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close questions: %v", err)
	}
	work := e2etest.ChdirTemp(t)
	e2etest.WithStdin(t, []byte(`{"rows": 3}`))

	stdout, stderr, status := harness.RunOneStreams(t, work, fmt.Sprintf("decide -dm jev-latest /dev/fd/%d {}", r.Fd()))

	want := `{"type":"decision","version":1,"model":"jev-1.14.0","answers":{"urgent":{"type":"noul","noul":0.97},"kind":{"type":"refusal"}},"usage":{"input_tokens":1000,"output_tokens":4},"cost_usd":0.000042}` + "\n"
	if status != 0 || stdout != want || stderr != "" {
		t.Fatalf("status = %d\nstdout = %q\nstderr = %q\nwant stdout %q", status, stdout, stderr, want)
	}
	got := provider.Only(t)
	if got.Path != "/v1/systemone" || !strings.HasPrefix(got.Body, `{"model":"jev-latest","state":"{\"rows\": 3}","questions":{"urgent":`) {
		t.Fatalf("request = %s %s", got.Path, got.Body)
	}
	if files := conversationFiles(t, confDir); len(files) != 0 {
		t.Fatalf("conversations hold %q, want none", slices.Sorted(maps.Keys(files)))
	}
	var vendor struct {
		Price map[string]float64 `json:"price"`
	}
	b, _ := os.ReadFile(filepath.Join(confDir, "typesafe_jev_jev-latest.json"))
	if err := json.Unmarshal(b, &vendor); err != nil || vendor.Price["input_usd_per_token"] != 4.2e-8 {
		t.Fatalf("vendor config = %s, %v: want Jev's price seeded", b, err)
	}
}

func Test_e2e_decide_exit_codes(t *testing.T) {
	for _, tc := range []struct {
		name, args, doc string
		status          int
		reply           int
		sent            bool
		stderr          string
	}{
		{name: "invalid for the route", args: "decide -dm gemini-decision-1 %s hello", doc: `{"version":1,"questions":{"a":{"type":"score","instructions":"x","criteria":["only"]}}}`, status: 2, stderr: "this route takes 2 to 255"},
		{name: "chat model", args: "decide -dm chat:gpt-5 %s hello", doc: decideQuestions, status: 2, stderr: "chat models are not decision models"},
		{name: "unknown family", args: "decide -dm claude-x %s hello", doc: decideQuestions, status: 2, stderr: "unknown vendor family"},
		{name: "bad flag", args: "decide -bogus %s hello", doc: decideQuestions, status: 2, stderr: "flag provided but not defined: -bogus"},
		{name: "provider error", args: "decide -dm jev-latest %s hello", doc: decideQuestions, status: 1, reply: http.StatusInternalServerError, sent: true, stderr: "jev: "},
		{name: "unparseable reply", args: "decide -dm jev-latest %s hello", doc: decideQuestions, status: 1, sent: true, stderr: "jev: decode the reply"},
		{name: "json error record", args: "-json decide -dm chat:x %s hello", doc: decideQuestions, status: 2, stderr: `"code":"unknown_model"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := tc.reply
			if status == 0 {
				status = http.StatusOK
			}
			_, provider := decideStand(t, status, "not json")
			// Nothing reaches Gemini: its rows stop at the route's limits.
			t.Setenv("GEMINI_API_KEY", "stub")
			work := e2etest.ChdirTemp(t)
			e2etest.WithStdin(t, nil)
			q := writeQuestions(t, work, tc.doc)

			stdout, stderr, got := harness.RunOneStreams(t, work, fmt.Sprintf(tc.args, q))

			if got != tc.status || stdout != "" || !strings.Contains(stderr, tc.stderr) {
				t.Fatalf("status = %d, stdout = %q, stderr = %q; want %d and %q", got, stdout, stderr, tc.status, tc.stderr)
			}
			if sent := len(provider.Requests()) > 0; sent != tc.sent {
				t.Fatalf("sent = %t, want %t", sent, tc.sent)
			}
		})
	}
}

func Test_e2e_decide_help_is_the_preflight(t *testing.T) {
	e2etest.SetupMainTestConfigDir(t)
	work := e2etest.ChdirTemp(t)
	stdout, _, status := harness.RunOneStreams(t, work, "decide -h")
	if status != 0 || !strings.Contains(stdout, "Questions document, version 1") || !strings.Contains(stdout, "-decision-model") {
		t.Fatalf("status = %d, stdout = %q", status, stdout)
	}
}

const rfQuestions = `{"type":"json_schema","json_schema":{"name":"triage","schema":{"urgent":{"type":"noul","instructions":"Is this urgent?"}}}}`

// rfRun runs a `query -rf` row with the questions in work and stdin empty.
func rfRun(t *testing.T, work, args string) (string, string, int) {
	t.Helper()
	rf := filepath.Join(work, "rf.json")
	if err := os.WriteFile(rf, []byte(rfQuestions), 0o644); err != nil {
		t.Fatalf("write -rf file: %v", err)
	}
	e2etest.WithStdin(t, nil)
	return harness.RunOneStreams(t, work, fmt.Sprintf(args, rf))
}

const rfNotice = "query -rf with jev-latest is deprecated and is removed in v1.15.0"

// Test_e2e_rf_with_more_input_stays_on_the_jev_vendor pins the runs whose
// input is more than the prompt: -g files and -re context reach Jev as its
// state through the Jev text vendor, as before decide, with the notice.
func Test_e2e_rf_with_more_input_stays_on_the_jev_vendor(t *testing.T) {
	t.Run("glob", func(t *testing.T) {
		_, provider := decideStand(t, http.StatusOK, decideJevReply)
		work := e2etest.ChdirTemp(t)
		if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("GLOB_FILE_CONTENT_A"), 0o644); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, status := rfRun(t, work, "-cm jev-latest -rf %s -g *.txt query is-it-urgent")
		got := provider.Only(t)
		if status != 0 || !strings.Contains(got.Body, "GLOB_FILE_CONTENT_A") || !strings.Contains(got.Body, "is-it-urgent") || !strings.Contains(stderr, rfNotice) {
			t.Fatalf("status = %d, stdout = %q, stderr = %q, body = %s", status, stdout, stderr, got.Body)
		}
	})
	t.Run("reply", func(t *testing.T) {
		confDir, provider := decideStand(t, http.StatusOK, decideJevReply)
		e2etest.SeedPreviousConv(t, confDir, e2etest.MakeConv("prev", time.Now(), e2etest.MsgUser("PRIOR_USER_CONTEXT"), e2etest.MsgAsst("ok")))
		work := e2etest.ChdirTemp(t)
		stdout, stderr, status := rfRun(t, work, "-cm jev-latest -rf %s -re query and-now")
		got := provider.Only(t)
		if status != 0 || !strings.Contains(got.Body, "PRIOR_USER_CONTEXT") || !strings.Contains(got.Body, "and-now") || !strings.Contains(stderr, rfNotice) {
			t.Fatalf("status = %d, stdout = %q, stderr = %q, body = %s", status, stdout, stderr, got.Body)
		}
	})
}

// Test_e2e_rf_through_an_alias_prints_the_notice: an alias that resolves to
// jev-* is not delegated, but warns before v1.15.0 breaks it.
func Test_e2e_rf_through_an_alias_prints_the_notice(t *testing.T) {
	confDir, provider := decideStand(t, http.StatusOK, decideJevReply)
	textConf := text.Default
	textConf.SummarizeConversations = false
	textConf.ModelAliases = modelalias.Table{"decider": {"jev-latest"}}
	if err := utils.CreateFile(filepath.Join(confDir, "textConfig.json"), &textConf); err != nil {
		t.Fatalf("write textConfig.json: %v", err)
	}
	work := e2etest.ChdirTemp(t)
	stdout, stderr, status := rfRun(t, work, "-cm decider -rf %s query is-it-urgent")
	if status != 0 || len(provider.Requests()) != 1 || !strings.Contains(stderr, rfNotice) || !strings.HasPrefix(stdout, `{"model":"jev-1.14.0"`) {
		t.Fatalf("status = %d, stdout = %q, stderr = %q", status, stdout, stderr)
	}
}

// Test_e2e_named_model_never_falls_back: -dm and a delegated -rf name their
// model, so a missing key exits 2 and the input reaches no other vendor.
func Test_e2e_named_model_never_falls_back(t *testing.T) {
	for name, args := range map[string]string{
		"-dm": "decide -dm jev-latest %s hello",
		"-rf": "-cm jev-latest -rf %s query hello",
	} {
		t.Run(name, func(t *testing.T) {
			_, provider := decideStand(t, http.StatusOK, decideJevReply)
			t.Setenv("TYPESAFE_API_KEY", "")
			t.Setenv("GEMINI_API_KEY", "stub")
			t.Setenv("OPENAI_API_KEY", "stub")
			work := e2etest.ChdirTemp(t)
			var path string
			if name == "-dm" {
				path = writeQuestions(t, work, decideQuestions)
			} else {
				path = filepath.Join(work, "rf.json")
				if err := os.WriteFile(path, []byte(rfQuestions), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			e2etest.WithStdin(t, nil)
			stdout, stderr, status := harness.RunOneStreams(t, work, fmt.Sprintf(args, path))
			if status != 2 || stdout != "" || !strings.Contains(stderr, "jev-latest needs TYPESAFE_API_KEY") || len(provider.Requests()) != 0 {
				t.Fatalf("status = %d, stdout = %q, stderr = %q", status, stdout, stderr)
			}
		})
	}
}

func Test_e2e_decide_caps_an_endless_document(t *testing.T) {
	decideStand(t, http.StatusOK, decideJevReply)
	work := e2etest.ChdirTemp(t)
	e2etest.WithStdin(t, nil)
	stdout, stderr, status := harness.RunOneStreams(t, work, "decide /dev/zero x")
	if status != 2 || stdout != "" || !strings.Contains(stderr, "the questions document is larger than 4 MiB") {
		t.Fatalf("status = %d, stdout = %q, stderr = %q", status, stdout, stderr)
	}
}
