package decision

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/baalimago/clai/pkg/claierr"
)

func TestSystemOneDecideSendsTheShapeAndMapsTheReply(t *testing.T) {
	var gotBody, gotAuth, gotExtra string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody, gotAuth, gotExtra = string(b), r.Header.Get("Authorization"), r.Header.Get("X-Extra")
		_, _ = io.WriteString(w, `{"model":"jev-1.14.0","answers":{"a":{"type":"noul","noul":0.25}},"usage":{"input_tokens":7,"output_tokens":2,"input_tokens_details":{"cached_tokens":3}}}`)
	}))
	t.Cleanup(srv.Close)
	header := BearerHeader("k")
	header.Set("X-Extra", "yes")
	q := mustParse(t, `{"version":1,"questions":{"a":{"type":"noul","instructions":"Q?"}}}`)
	reply, err := SystemOneDecide(context.Background(), Post{Vendor: "jev", URL: srv.URL, Header: header}, Request{Model: "jev-latest", Input: "state", Questions: q})
	if err != nil {
		t.Fatalf("SystemOneDecide: %v", err)
	}
	if want := `{"model":"jev-latest","state":"state","questions":{"a":{"type":"noul","instructions":"Q?"}}}`; gotBody != want {
		t.Fatalf("body = %s, want %s", gotBody, want)
	}
	if gotAuth != "Bearer k" || gotExtra != "yes" {
		t.Fatalf("headers = %q, %q", gotAuth, gotExtra)
	}
	if reply.Model != "jev-1.14.0" || reply.Usage == nil || *reply.Usage != (Usage{InputTokens: 7, OutputTokens: 2, CachedInputTokens: 3}) {
		t.Fatalf("reply = %+v, usage %+v", reply, reply.Usage)
	}
}

func TestSystemOneDecideUsageAndModelFallbacks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"answers":{"a":{"type":"noul","noul":0.25}},"usage":{"input_tokens":7}}`)
	}))
	t.Cleanup(srv.Close)
	q := mustParse(t, `{"version":1,"questions":{"a":{"type":"noul"}}}`)
	reply, err := SystemOneDecide(context.Background(), Post{Vendor: "openrouter", URL: srv.URL}, Request{Model: "x/y", Input: "s", Questions: q})
	if err != nil {
		t.Fatalf("SystemOneDecide: %v", err)
	}
	if reply.Model != "x/y" || reply.Usage != nil {
		t.Fatalf("reply = %+v, want the requested model and no usage", reply)
	}
}

func TestPostFailures(t *testing.T) {
	q := mustParse(t, `{"version":1,"questions":{"a":{"type":"noul"}}}`)
	req := Request{Model: "m", Input: "s", Questions: q}
	status := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"detail":"slow down"}`)
	}))
	t.Cleanup(status.Close)
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `not json`)
	}))
	t.Cleanup(garbage.Close)
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closed.URL
	closed.Close()

	for _, tc := range []struct {
		name string
		post Post
		req  Request
		code Code
		want string
	}{
		{name: "http status", post: Post{Vendor: "jev", URL: status.URL}, req: req, code: CodeRequestFailed, want: "jev: rate limited"},
		{name: "transport", post: Post{Vendor: "jev", URL: closedURL}, req: req, code: CodeRequestFailed, want: "jev: send the request"},
		{name: "bad url", post: Post{Vendor: "jev", URL: "://nope"}, req: req, code: CodeConfig, want: "not a usable url"},
		{name: "unparseable reply", post: Post{Vendor: "jev", URL: garbage.URL}, req: req, code: CodeBadReply, want: "jev: decode the reply"},
		{name: "unsupported image", post: Post{Vendor: "jev", URL: garbage.URL}, req: Request{Model: "m", Questions: q, Images: []Image{{MIME: "image/gif"}}}, code: CodeUnsupported, want: "png and jpeg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := SystemOneDecide(context.Background(), tc.post, tc.req)
			var decErr *Error
			if err == nil || !strings.Contains(err.Error(), tc.want) || !errors.As(err, &decErr) || decErr.Code != tc.code {
				t.Fatalf("err = %v, want %s containing %q", err, tc.code, tc.want)
			}
		})
	}
	_, err := SystemOneDecide(context.Background(), Post{Vendor: "jev", URL: closedURL}, req)
	if !errors.Is(err, claierr.ErrTransport) {
		t.Fatalf("transport err = %v, want claierr.ErrTransport", err)
	}
	_, err = Post{Vendor: "jev", URL: garbage.URL, Body: func() {}}.Send(context.Background())
	var decErr *Error
	if !errors.As(err, &decErr) || decErr.Code != CodeInvalidDocument {
		t.Fatalf("encode err = %v", err)
	}
}

func TestPostFollowsNoRedirect(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the redirect was followed to another host")
	}))
	t.Cleanup(elsewhere.Close)
	hop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, strings.Replace(elsewhere.URL, "127.0.0.1", "localhost", 1)+"/steal", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(hop.Close)
	header := http.Header{}
	header.Set("x-goog-api-key", "secret")
	_, err := Post{Vendor: "gemini", URL: hop.URL, Header: header, Body: map[string]string{}}.Send(context.Background())
	var decErr *Error
	if !errors.As(err, &decErr) || decErr.Code != CodeRequestFailed || !strings.Contains(err.Error(), "307") {
		t.Fatalf("err = %v, want the 307 as a failed request", err)
	}
}

func TestClientTimesOutASlowReply(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	t.Cleanup(func() { close(release); slow.Close() })
	client := NewClient(50*time.Millisecond, time.Second)
	if client.Timeout != time.Second || client.Transport.(*http.Transport).ResponseHeaderTimeout != 50*time.Millisecond {
		t.Fatalf("client = %+v", client)
	}
	start := time.Now()
	_, err := Post{Vendor: "jev", URL: slow.URL, Body: map[string]string{}, Client: client}.Send(context.Background())
	var decErr *Error
	if !errors.As(err, &decErr) || decErr.Code != CodeRequestFailed || time.Since(start) > 5*time.Second {
		t.Fatalf("err = %v after %s, want a timed-out request", err, time.Since(start))
	}
}

func TestPostNeverEchoesTheURL(t *testing.T) {
	_, err := Post{Vendor: "jev", URL: "https://svc:hunter2@proxy.example/%zz", Body: map[string]string{}}.Send(context.Background())
	var decErr *Error
	if !errors.As(err, &decErr) || decErr.Code != CodeConfig || strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "not a usable url") {
		t.Fatalf("err = %v", err)
	}
}
