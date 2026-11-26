package e2e

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/baalimago/clai/e2e/e2etest"
)

// Test_e2e_ephemeral_structured_query_persists_no_conversation pins the call
// duls makes, `-ephemeral -reply-only -cm <model> -rf /dev/fd/N query '{}'`
// with the state on stdin and the questions on a pipe, against a stand-in
// Jev: stdout is Jev's reply alone, and conversations/ stays empty.
func Test_e2e_ephemeral_structured_query_persists_no_conversation(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	t.Setenv("TYPESAFE_API_KEY", "stub")
	const reply = `{"model":"jev-1.14.0","answers":{"urgent":{"type":"noul","noul":0.9}},"usage":{"input_tokens":1000,"output_tokens":4}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(server.Close)
	vendorConf := filepath.Join(confDir, "typesafe_jev_jev-latest.json")
	if err := os.WriteFile(vendorConf, []byte(`{"model":"jev-latest","url":"`+server.URL+`"}`), 0o644); err != nil {
		t.Fatalf("write vendor config: %v", err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := w.WriteString(`{"type":"json_schema","json_schema":{"name":"triage","schema":{"urgent":{"type":"noul","instructions":"Is this urgent?"}}}}`); err != nil {
		t.Fatalf("write questions: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close questions: %v", err)
	}
	work := e2etest.ChdirTemp(t)
	e2etest.WithStdin(t, []byte(`{"rows": 3}`))

	stdout, stderr, status := harness.RunOneStreams(t, work, fmt.Sprintf("-ephemeral -reply-only -cm jev-latest -rf /dev/fd/%d query {}", r.Fd()))

	if status != 0 || stdout != reply+"\n" {
		t.Fatalf("status = %d, stdout = %q, stderr = %q; want Jev's reply alone", status, stdout, stderr)
	}
	if files := conversationFiles(t, confDir); len(files) != 0 {
		t.Fatalf("conversations hold %q, want none", slices.Sorted(maps.Keys(files)))
	}
}
