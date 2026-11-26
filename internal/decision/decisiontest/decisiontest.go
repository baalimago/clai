// Package decisiontest is the shared support of the decision adapters'
// tests: a stand-in provider that records each request and answers with a
// fixed status and body.
package decisiontest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/baalimago/clai/internal/decision"
)

// Exchange is one request the stand-in received.
type Exchange struct {
	Method string
	Path   string
	Header http.Header
	Body   string
}

// Provider is a stand-in decision endpoint.
type Provider struct {
	URL string
	mu  sync.Mutex
	got []Exchange
}

// Serve starts a stand-in that answers every request with status and body.
func Serve(t testing.TB, status int, body string) *Provider {
	t.Helper()
	p := &Provider{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read the request body: %v", err)
		}
		p.mu.Lock()
		p.got = append(p.got, Exchange{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: string(b)})
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	p.URL = srv.URL
	return p
}

// Requests returns the requests received so far.
func (p *Provider) Requests() []Exchange {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Exchange(nil), p.got...)
}

// Only returns the one request received, failing the test otherwise.
func (p *Provider) Only(t testing.TB) Exchange {
	t.Helper()
	got := p.Requests()
	if len(got) != 1 {
		t.Fatalf("the stand-in received %d requests, want 1", len(got))
	}
	return got[0]
}

// Questions parses a questions document, failing the test on an error.
func Questions(t testing.TB, doc string) decision.Questions {
	t.Helper()
	q, err := decision.ParseQuestions([]byte(doc))
	if err != nil {
		t.Fatalf("ParseQuestions: %v", err)
	}
	return q
}

// Fixture reads testdata/<name>.
func Fixture(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(b)
}

// Triage is the three-question document the live fixtures answer.
const Triage = `{"version": 1, "questions": {
  "urgent": {"type": "noul", "instructions": "Is this urgent?", "criteria": {"true": "Customers are blocked now", "false": "Nobody is blocked"}},
  "kind": {"type": "choice", "instructions": "What kind of report is this?", "criteria": {"bug": "A defect", "feature": "A request for something new"}},
  "risk": {"type": "score", "instructions": "How risky is it?", "criteria": ["low", "medium", "high"]}}}`
