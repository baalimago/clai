package decision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/text/generic"
	"github.com/baalimago/clai/pkg/claierr"
)

// replyLimit caps how much of a reply clai reads.
const replyLimit = 10 << 20

// A decision call is one non-streaming request: its reply headers come within
// ResponseHeaderTimeout and the whole exchange ends within RequestTimeout
// (architecture/decide.md).
const (
	ResponseHeaderTimeout = 60 * time.Second
	RequestTimeout        = 120 * time.Second
)

// NewClient is decide's HTTP client: it follows no redirect, so a key header
// never reaches another host (the 3xx reply is returned and fails the
// request), and it bounds the wait for the reply headers and for the whole
// exchange.
func NewClient(headerTimeout, requestTimeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = headerTimeout
	return &http.Client{
		Transport: transport,
		Timeout:   requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Post is one JSON request to a decision endpoint.
type Post struct {
	// Vendor names the provider in messages, such as "gemini".
	Vendor string
	URL    string
	Header http.Header
	Body   any
	// Client sends the request; nil is NewClient with the default timeouts.
	Client *http.Client
	// DecodeError is the vendor's error decoder for a non-OK reply; nil
	// leaves the status-code baseline (generic.ResponseError).
	DecodeError func(status int, body []byte) error
}

// Send posts the body and returns the 200 reply's bytes. A body that cannot
// be encoded fails with CodeInvalidDocument, since nothing was sent; a
// transport failure, a non-OK status and an unreadable reply fail with
// CodeRequestFailed.
func (p Post) Send(ctx context.Context) ([]byte, error) {
	body, err := json.Marshal(p.Body)
	if err != nil {
		return nil, Fail(CodeInvalidDocument, diag.Errorf("%s: encode the request: %w", p.Vendor, err))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(body))
	if err != nil {
		// The url's own error repeats the url, and a url can hold a password.
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		return nil, Fail(CodeConfig, diag.Errorf("%s: the vendor config's url is not a usable url: %w", p.Vendor, err))
	}
	for name, values := range p.Header {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	req.Header.Set("Content-Type", "application/json")
	client := p.Client
	if client == nil {
		client = NewClient(ResponseHeaderTimeout, RequestTimeout)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, Fail(CodeRequestFailed, claierr.NewTransport(diag.Errorf("%s: send the request: %w", p.Vendor, err)))
	}
	reply, readErr := io.ReadAll(io.LimitReader(resp.Body, replyLimit))
	closeErr := resp.Body.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return nil, Fail(CodeRequestFailed, diag.Errorf("%s: read the reply: %w", p.Vendor, err))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, Fail(CodeRequestFailed, diag.Errorf("%s: %w", p.Vendor, generic.ResponseError(resp.StatusCode, reply, p.DecodeError)))
	}
	return reply, nil
}

// DecodeReply decodes a 200 reply into v, failing with CodeBadReply.
func DecodeReply(vendor string, reply []byte, v any) error {
	if err := json.Unmarshal(reply, v); err != nil {
		return Fail(CodeBadReply, diag.Errorf("%s: decode the reply: %w", vendor, err))
	}
	return nil
}

// BadReply fails with CodeBadReply, naming the vendor.
func BadReply(vendor string, err error) error {
	return Fail(CodeBadReply, diag.Errorf("%s: %w", vendor, err))
}
