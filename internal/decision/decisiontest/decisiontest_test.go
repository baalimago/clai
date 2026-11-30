package decisiontest

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/baalimago/clai/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

func TestServeRecordsEachRequest(t *testing.T) {
	p := Serve(t, http.StatusTeapot, `{"ok":true}`)
	resp, err := http.Post(p.URL+"/decide", "application/json", strings.NewReader(`{"q":1}`))
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTeapot || string(body) != `{"ok":true}` {
		t.Fatalf("reply = %d %s", resp.StatusCode, body)
	}
	got := p.Only(t)
	if got.Method != http.MethodPost || got.Path != "/decide" || got.Body != `{"q":1}` || got.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("exchange = %+v", got)
	}
	if q := Questions(t, Triage); q.Len() != 3 {
		t.Fatalf("Triage has %d questions", q.Len())
	}
}
