# Typed errors across the module boundary

This document explains how clai returns **typed, specific errors for every
terminal error state** to its library consumers (`pkg/agent`), instead of
formatted strings that a consumer must match on. It is the companion to
[`streaming.md`](./streaming.md): that note describes how vendor streams are
normalized into one event stream; this one describes how the stream's
terminal states and every other provider failure are decoded into one shared
vocabulary before they cross the module boundary.

The contract is the package surface. A consumer writes
`errors.Is(err, claierr.ErrRateLimited)` or
`errors.As(err, &rl)` once and it matches every vendor that means the same
thing. The CLI is deliberately out of scope: upstream `cmd.Run` prints
`err.Error()` and collapses every failure to exit 1 before clai can map it
(worklog `2026-09-05-error-propagation`, D17). Wording improvements a CLI
user sees are a byproduct of the vocabulary's `Error()` strings, not a
contract. That byproduct still has to name what the provider said: every
`Error()` renders the meaning, the status, the provider code, and then the
decoder-extracted `Message` — or, when no decoder spoke, the full raw body.
The body is trimmed at its outer whitespace but is not truncated. Before
this, an openai `error` frame at HTTP 200 whose billing signal sat in
`error.type` rather than `error.code` rendered as
`unexpected provider response, status: 200` and nothing else (2026-09-28).

The motivating consumer is sakfråga's LLM spend breaker: it must distinguish
"the account is empty" from "the API is pushing back". It used to match
substrings such as `"402"` in formatted messages — a coupling that breaks on
any upstream wording change and that cannot see a provider error frame
received at HTTP 200 at all.

## Files to read

| File | Purpose |
| --- | --- |
| `pkg/claierr/claierr.go` | The shared vocabulary: sentinels, types, constructors, `APIError` facts |
| `internal/text/generic/response_error.go` | The decode chain: vendor first, baseline fallback, catch-all (`ResponseError`) |
| `internal/text/generic/stream_completer_models.go` | The `DecodeError` hook field and the `chatCompletionChunk.Error` frame field |
| `internal/text/generic/stream_completer.go` | The two generic decode points (non-OK response, mid-stream frame) |
| `internal/vendors/<vendor>/decode_error.go` | Per-vendor decoders; each `testdata/` carries the journal-recorded wire fixture |
| `internal/models/models.go` | `CompletionEvent` and the channel contract |
| `internal/text/session_runner.go` | The runner's terminal handling of channel errors |
| `internal/text/querier_setup_tools.go`, `internal/text/conf.go` | The MCP `Setup` split: strict (explicit) versus warn-and-degrade (ambient) |
| `pkg/agent/agent.go` | The public surface: `WithMcpServers`, `Setup` |

## One vocabulary, many decoders

The load-bearing split runs opposite to the file layout.

**The error vocabulary is shared and closed. Decoding a vendor's wire format
into it is per-vendor and open.** A vendor never defines an error type; it
only answers "which shared errors does this response mean?" OpenAI saying
`insufficient_quota` and DeepSeek saying `402 Insufficient Balance` are
different sentences with the same meaning, and a consumer must be able to
write one `errors.Is(err, claierr.ErrLikelyInsufficientCredits)` that
catches both. If a vendor could mint its own type, that consumer would need
to know every vendor — the coupling this design exists to delete.

Each vendor registers one function on the generic completer it embeds
(`internal/vendors/openai/gpt.go:141`, `deepseek`, `xai`, `openrouter`):

```go
// Decodes a provider error payload into shared claierr values: the body of
// a non-OK response, or an error frame received mid-stream (status is then
// http.StatusOK). A nil field, or a nil return, means "no vendor knowledge"
// and the baseline (or the catch-all) stands alone.
DecodeError func(status int, body []byte) error
```

A plain func field, not an interface: it is one function, the struct
already carries its configuration this way, and there is no second
implementation to abstract over. A vendor whose response means two things
returns `errors.Join(a, b)` itself, so set semantics live in the value
rather than leaking into the signature.

Three properties follow:

- Adding a vendor adds one function — no change to the vocabulary, no change
  to any consumer.
- A vendor with no decoder still works: the status baseline covers it, so an
  unmapped vendor degrades to status-code accuracy rather than to a
  formatted string.
- The generic layer (`internal/text/generic/`) cannot contain vendor logic
  because it only holds a function field (`AGENTS.md`).

Adding an _error to the vocabulary_ is the deliberately harder change: it
touches `pkg/claierr` and every consumer that wants to match it. That
asymmetry is correct — vendors are expected to multiply, meanings are not.

## The vocabulary — `pkg/claierr`

### The shape: a pair per meaning

Each meaning ships as a pair:

- a **sentinel** for the cheap yes/no question, matched with `errors.Is`;
- a **type** for the facts, matched with `errors.As`.

The type's `Unwrap` returns the sentinel, which is what makes both APIs work
at once. This is the stdlib pattern of `fs.ErrNotExist` alongside
`*fs.PathError`.

Facts about one response live in one struct, `APIError`, embedded by
pointer, so a response that carries several meanings still allocates its
facts once:

```go
type APIError struct {
    StatusCode   int    // what the provider actually said
    ProviderCode string // e.g. "insufficient_quota", "rate_limit_exceeded"
    Message      string // the provider's human-readable explanation, when a decoder extracted one
    Body         string
}

// APIErrorer reads the facts without knowing the meaning. errors.As
// accepts an interface target, so a logging path can ask for this and stop.
type APIErrorer interface{ API() *APIError }
```

### The names

`go doc ./pkg/claierr` is the register; this table restates it so the doc
cannot silently drift. Every sentinel and type ships with a constructor,
except `ImageUnsupportedError`, which embeds no `*APIError`; values are built
through constructors, never struct literals — the embedded `*APIError` must
never be nil, or reading a promoted field panics (the constructors substitute
a zero-valued `APIError` for nil input).

| Sentinel | Type | Constructor | Facts beyond `*APIError` |
| --- | --- | --- | --- |
| `ErrAuthFailed` | `AuthFailedError` | `NewAuthFailed(api)` | — |
| `ErrLikelyInsufficientCredits` | `InsufficientCreditsError` | `NewInsufficientCredits(api)` | — |
| `ErrModelNotFound` | `ModelNotFoundError` | `NewModelNotFound(api)` | — |
| `ErrRateLimited` | `RateLimitedError` | `NewRateLimited(api, resetAt, tokensRemaining, maxInputTokens)` | `ResetAt`, `TokensRemaining`, `MaxInputTokens` |
| `ErrProviderUnavailable` | `ProviderUnavailableError` | `NewProviderUnavailable(api)` | — |
| `ErrTransport` | `TransportError` | `NewTransport(cause)` | no `APIError`; wraps the cause |
| `ErrUnexpectedProviderResponse` | `UnexpectedProviderResponseError` | `NewUnexpectedProviderResponse(statusCode, body)` or `NewUnexpectedProviderResponseWithAPI(api)` for vendor-decoded facts | — |
| `ErrContextLengthExceeded` | `ContextLengthExceededError` | `NewContextLengthExceeded(api)` | — |
| `ErrContentFiltered` | `ContentFilteredError` | `NewContentFiltered(api)` | — |
| `ErrMcpServerStartup` | `McpServerStartupError` | `NewMcpServerStartup(serverName, stage, cause)` | no `APIError`; `ServerName`, `Stage`, `Cause`. At stage `env` the cause is a `serverconfig.MissingEnvError` naming the unset `auth.required_env` variables ([mcp.md](./mcp.md#required-environment)) |
| `ErrMcpConnClosed` | `McpConnClosedError` | `NewMcpConnClosed(serverName)` | no `APIError`; `ServerName`. Fails every caller still waiting when a connection closes, so a pending call ends with a stated reason rather than at its own deadline |
| `ErrMcpAuthChallenge` | `AuthChallengeError` | `NewAuthChallenge(serverName, challenge, resourceMetadata)` | no `APIError`; `ServerName`, `Challenge` (the verbatim `WWW-Authenticate` value), `ResourceMetadata`. Reports that an endpoint demands authorization. It also answers `BlockedOutsideRun() true`, which is what stops the connector memoising it as a terminal run failure, so the server can be retried once the human has authorized |
| `ErrMcpTransport` | `McpTransportError` | `NewMcpTransport(serverName, endpoint, cause)` | no `APIError`; `ServerName`, `Endpoint`, `Cause`. The endpoint could not be reached at all |
| `ErrMcpHttpStatus` | `McpHttpStatusError` | `NewMcpHttpStatus(serverName, statusCode, message)` | no `APIError`; `ServerName`, `StatusCode`, `Message`. A non-success, non-accepted status |
| `ErrMcpUnsupportedContentType` | `McpUnsupportedContentTypeError` | `NewMcpUnsupportedContentType(serverName, contentType)` | no `APIError`; `ServerName`, `ContentType`. Neither JSON nor an event stream |
| `ErrMcpRPCError` | `McpRPCError` | `NewMcpRPCError(serverName, code, message)` | no `APIError`; `ServerName`, `Code`, `Message`. A JSON-RPC error returned by the server, shared by both transports so a consumer matches one sentinel regardless of how the server was reached |
| `ErrMcpFrameUndecodable` | `McpFrameUndecodableError` | `NewMcpFrameUndecodable(serverName, cause)` | no `APIError`; `ServerName`, `Cause`. A frame carrying no usable id cannot be attributed to one caller, so it fails every pending caller on that connection; also carries the oversized-frame case through `Cause` |
| `ErrImageUnsupported` | `ImageUnsupportedError` | none; built as a struct literal by `models.CheckImageParts` | no `APIError`; `Vendor`, `Model`, `Reason`. The route cannot take an image the chat holds, found before any request is sent ([streaming.md](./streaming.md#image-content)) |

The eight MCP errors, `ErrImageUnsupported` and `ErrTransport` carry no
`APIError`, since no provider response is involved. Those that wrap a cause — `ErrTransport`,
`ErrMcpServerStartup`, `ErrMcpFrameUndecodable` and `ErrMcpTransport` — return a
slice from `Unwrap`, so `errors.Is` matches the sentinel and the underlying
cause alike. `ErrMcpConnClosed`, `ErrMcpAuthChallenge`, `ErrMcpHttpStatus`,
`ErrMcpUnsupportedContentType` and `ErrMcpRPCError` have no cause to wrap and
return their sentinel alone:

```go
func (e *TransportError) Unwrap() []error { return []error{ErrTransport, e.Cause} }
```

### Consumer usage

The three patterns, from the cheapest to the most specific:

```go
import (
    "github.com/baalimago/clai/pkg/agent"
    "github.com/baalimago/clai/pkg/claierr"
)

a := agent.New(agent.WithModel("gpt-5"), agent.WithMcpServers(servers))
if err := a.Setup(ctx); err != nil {
    var mcpErr *claierr.McpServerStartupError
    if errors.As(err, &mcpErr) { // which explicit server failed, and at which stage
        return fmt.Errorf("cannot start %s: %w", mcpErr.ServerName, err)
    }
    return err
}

chat, err := a.Query(ctx, chat)
switch {
case errors.Is(err, claierr.ErrLikelyInsufficientCredits):
    // stop the spend: the account is (likely) empty — check every vendor
case errors.Is(err, claierr.ErrRateLimited):
    var rl *claierr.RateLimitedError
    errors.As(err, &rl) // facts: back off at least until rl.ResetAt
}

// A logging path that wants the facts but not the meaning:
var facts claierr.APIErrorer
if errors.As(err, &facts) {
    slog.Info("provider refused", "status", facts.API().StatusCode,
        "code", facts.API().ProviderCode)
}
```

`errors.As` unwraps through clai's diagnostic context wraps, so callers can
inspect a `diagnostic.Locator` without losing the underlying type. The wrap
keeps the existing text and source chain; decoders must still return the typed
value rather than adding context themselves.

### One question with one answer: `ModelUnavailable`

A caller that wants to try the next model must not enumerate the vocabulary
itself:

```go
if claierr.ModelUnavailable(err) {
    // another vendor's model may answer where this one could not
}
```

`ModelUnavailable` is true for a retired or unknown model, a rejected key, an
empty account, a throttled account and a failing provider. It is false for an
answer about the request or about the network under every model: a transport
failure, an unexpected payload, an over-long context and a content-policy
refusal. See [model-aliases.md](./model-aliases.md) for the fallback walk that
uses it as its retry policy.

### Composition: `errors.Join`, never nesting

A response satisfies a _set_ of meanings, not a hierarchy. A `429
insufficient_quota` is both rate-limited and likely-out-of-credits; a bare
`402` is only the latter. Nesting would assert "credits implies
rate-limited" and make callers back off against an empty account. Meaning
sets are composed with `errors.Join`, sharing one facts pointer:

```go
api := &claierr.APIError{StatusCode: 429, ProviderCode: "insufficient_quota", Body: body}
return errors.Join(
    claierr.NewRateLimited(api, resetAt, remaining, max),
    claierr.NewInsufficientCredits(api),
)
```

**The consumer trap — a joined error cannot be type-switched.** `switch
err.(type)` on the result of `errors.Join` sees `*errors.joinError` and
silently falls to `default`. This is the single most likely consumer
mistake:

```go
// WRONG: a 429 insufficient_quota arrives as errors.Join(...), so this
// switch sees *errors.joinError and both cases silently miss.
switch err := err.(type) {
case *claierr.RateLimitedError:
    // never reached for a joined error
case *claierr.InsufficientCreditsError:
    // never reached for a joined error
}

// RIGHT: discrimination is an errors.Is check or an errors.As ladder.
switch {
case errors.Is(err, claierr.ErrRateLimited):
case errors.Is(err, claierr.ErrLikelyInsufficientCredits):
}
```

## The decode chain — vendor first, baseline fallback, catch-all

`generic.ResponseError` (`internal/text/generic/response_error.go`) is the
single decode chain, exported because two of the three text boundaries do
not go through `generic`'s completer:

```go
func ResponseError(status int, body []byte, decode func(int, []byte) error) error {
    if decode != nil {
        if err := decode(status, body); err != nil {
            return err // vendor recognized it — its answer stands alone
        }
    }
    if err := baselineError(status, body); err != nil {
        return err // status-code default for unmapped vendors
    }
    return claierr.NewUnexpectedProviderResponse(status, body) // non-OK, no meaning found — never nil
}
```

The vendor decoder speaks first (D11). When it recognizes the payload its
answer is the whole answer; only a nil decode or a nil return falls back to
the **baseline** — what the HTTP status alone suggests, with no body
parsing — and when neither speaks, to the **catch-all**
(`ErrUnexpectedProviderResponse`): never a nil error, never a bare
formatted string.

Vendor-first is what lets a vendor quirk stay inside the vendor: xAI
answers 403 for a drained account, so its decoder returns
`ErrLikelyInsufficientCredits` alone and the baseline's `ErrAuthFailed`
guess never fires. Anthropic reports the same condition as a 400
`invalid_request_error` whose message names the credit balance, so its
decoder reads the message and returns `ErrLikelyInsufficientCredits`; the
baseline would have called that a broken request and no fallback could
ever fire. A naive `errors.Join(baseline, decode(...))` could not
express either case: Join adds meanings and cannot retract one.

The image generation endpoints ([photo.md](./photo.md#image-generators))
run the same chain with one wider decoder per vendor, `decodeImageError`: it
maps a content-policy refusal to `ErrContentFiltered` (OpenAI
`moderation_blocked` and `content_policy_violation`; an OpenRouter body whose
`error.metadata.reasons` is set) and asks the vendor's `decodeError` for
anything else.

OpenAI's `decodeError` answers every envelope that names a code: a quota
code means likely-insufficient-credits, and any other code keeps the meaning
its status gives (the baseline, or `ErrUnexpectedProviderResponse` for a
frame at HTTP 200) with the code as the `ProviderCode` fact, so a 401
`invalid_api_key` is `ErrAuthFailed` with provider code `invalid_api_key`. Gemini refuses at HTTP 200 with a `promptFeedback.blockReason` or a
safety `finishReason`, so its generator returns
`errors.Join(imagegen.ErrNoImage, ContentFilteredError)`.

### The status baseline

What the HTTP status alone suggests, therefore safe in the generic layer:

| Status | Meaning | Vocabulary |
| --- | --- | --- |
| 401, 403 | credentials rejected | `ErrAuthFailed` |
| 402 | payment required | `ErrLikelyInsufficientCredits` |
| 404 | route or model unknown | `ErrModelNotFound` |
| 429 | throttled; a transcription sends the request again ([Request retries](./audio.md#request-retries)) | `ErrRateLimited` |
| 5xx | provider-side, retried by a CLI text query ([Request Retry](./query.md#request-retry)) and by a transcription ([Request retries](./audio.md#request-retries)), otherwise **by the caller** | `ErrProviderUnavailable` |

The baseline is a fallback, not ground truth (xAI's 403-for-drained-account
and 400-shaped model-not-found from some providers are cases where the
vendor decoder speaks first and the baseline's guess never fires). Any
non-OK status with no row and no vendor meaning becomes
`ErrUnexpectedProviderResponse`.

### Two decode points, not one

Both the non-OK response **and** each streamed frame feed the same
`DecodeError` hook (D12):

1. the non-OK status response — the `ResponseError` chain above;
2. each streamed frame, so an `{"error": …}` frame at HTTP 200 becomes a
   vocabulary error on the channel instead of a silent empty success.

Generic itself learns to _see_ the frame — `chatCompletionChunk` carries the
raw `Error json.RawMessage` field, because the `{"error": …}` envelope is
the OpenAI-compat convention rather than vendor noise — and hands the frame
to `DecodeError(http.StatusOK, frame)`. A decoder that cares whether the
payload arrived as a body or a frame branches on the status. A silent
decoder degrades to `ErrUnexpectedProviderResponse` carrying the frame body:
still terminal, still typed, merely meaning-less. Before this design, such a
frame produced a zero-valued chunk, a `NoopEvent`, and a **successful run
with an empty answer** — a quota exhaustion mid-stream that no substring
matcher downstream could catch even by accident.

The same chain serves the two non-generic boundaries: anthropic's
`claude_stream.go` (which constructs `claierr.NewRateLimited` itself for its
429 header facts and rides the chain for everything else) and openai's
Responses reader, which dispatches its terminal failure events
(`response.failed`, top-level `error`, `response.error`) through
`ResponseError` at `http.StatusOK`.

## The channel contract

`CompletionEvent` is deliberately `any` — changing it would be a breaking
change across every producer loop for no gain, because the runner's existing
`%w` wrap already preserves a typed error end to end. The contract is a
pinned rule, documented on `internal/models/models.go`:

- An `error` value on the channel is **terminal**: the runner ends the step
  and returns it, unless it satisfies `errors.Is(err, io.EOF)` or
  `errors.Is(err, context.Canceled)`, which end the step normally
  (`internal/text/session_runner.go:194`).
- A producer that detects a provider error state mid-stream must send a
  vocabulary error, never a `NoopEvent`.
- A producer that sends a terminal error must stop reading right after the
  send, on every producer loop (D18): the runner ends the step on every
  channel error and never reads the channel again, so a producer that
  continued would block on its next send. This is the producer-side half of
  the rule; without it, an error frame followed by `data: [DONE]` strands the
  producer goroutine and holds the response body open until cancellation.
- The runner attaches diagnostic context and must not flatten the terminal
  error, so `errors.Is`/`errors.As` keep matching the vocabulary through the
  wrap and callers can inspect its source location.

Four producers feed the channel: `generic.StreamCompleter`, anthropic's
`claude_stream`, openai's `responses_stream`, and the mock. The mock sends
no errors; the three real producers send vocabulary values at their decode
points and stop reading after a terminal error send.

## A 200 without a completion, and a stream cut short

A stream that opens with HTTP 200 can still fail without an error frame.
Each producer decides from what its protocol guarantees:

| Producer | Terminator the protocol guarantees | In-protocol length limit (a warning, the run succeeds) |
| --- | --- | --- |
| `generic.StreamCompleter` (chat completions and every vendor that embeds it) | `finish_reason` or `data: [DONE]` | `finish_reason: length` |
| anthropic `claude_stream` | `message_stop` | `stop_reason: max_tokens` |
| openai `responses_stream` | `response.completed`, `response.incomplete` or a failure event | `response.incomplete` with its reason |

- A body with no stream event at all (an HTML page, an empty body, a plain
  JSON document, an event stream with no events), or one whose only content
  was a data event that did not parse, is
  `ErrUnexpectedProviderResponse` at status 200 whose body says
  `the provider returned no completion` and carries a bounded excerpt
  (`generic.NoCompletionError`, `generic.BodyExcerpt`). A malformed data
  line inside a stream that does deliver stays tolerated.
- A stream that ends before its terminator is a truncated reply:
  `generic.TruncatedError`, an `ErrTransport` whose cause matches
  `io.ErrUnexpectedEOF`. The text that arrived is delivered first, shown
  and persisted.
- The runner adds the backstop for every producer: a run that finishes with
  no text, no reasoning, no image and no tool call returns the same
  no-completion error. An empty final answer after tool calls is a success.
- Anthropic's `event: error` inside a 200 stream goes through
  `generic.ResponseError` with the anthropic decoder, at the status
  anthropic documents for the error type (`overloaded_error` 529,
  `api_error` 500, `rate_limit_error` 429, ...; an unknown type keeps 200).
- A tool call whose arguments are not a JSON object is still a call: it
  carries `Call.ArgumentsErr` (`models.ArgumentsProblem`), runs nothing, and
  its tool result is `ERROR: ` plus that text, so the model can correct it.
- A context that ends mid-run is not a provider failure: the runner returns
  `interrupt.StoppedError`, matching `ctx.Err()` (see
  [output.md](./output.md)).

## The `Setup` MCP contract — explicit versus ambient

`Agent.Setup` returning nil proves that every server registered through
`WithMcpServers` is running (D13). The split is explicit versus ambient:

- **Explicit** — servers passed via `WithMcpServers` are load-bearing. Any
  startup failure fails `Setup` with an `errors.Join` of typed, per-server
  `*claierr.McpServerStartupError` values (spawn, `initialize`, or
  `tools/list` stage, each naming the server). `pkg/agent` enables
  `AgentSettings.StrictMcpStartup` exactly when the explicit list is
  non-empty.
- **Ambient** — servers discovered from the config directory
  (`<configDir>/mcpServers/*.json`) keep warn-and-degrade: a missing tool is
  not by itself a terminal state, and the CLI path must keep running with
  whatever servers did start.

A nil `Setup` error therefore carries meaning: nothing the caller asked for
is missing. This is the public surface contract. On the CLI path a
profile's `mcp_servers` are explicit too and end the run when one fails to
start, unless the server sets `"optional": true`, which keeps the ambient
warn-and-degrade (see `architecture/mcp.md`, Failure posture).

## Presenting a terminal error

`internal/diag`'s `Presenter.ReportError` (text or `-json`) shows a terminal
error as its independent causes, without changing the error tree:

- An `errors.Join` splits into causes. A joined error that a sibling already
  matches with `errors.Is` (a classification sentinel) is no separate
  incident, and joined meanings that share one `*claierr.APIError` are one
  incident. One error wrapping several `%w` operands is one cause.
- Each cause shows its deepest `diagnostic.Locator`'s operation and location
  from `LevelDebug`, its origin stack at `LevelTrace` (text only: the `error`
  record has no stack field), and the remedies of every `Remedier` on its
  path; each remedy appears once.
- External text gets best-effort redaction of known secret shapes and, in
  text, visible escapes for terminal controls. Remedies are clai-authored and
  are escaped, not redacted.
- A cause's message loses trailing newlines (go_away_boilerplate's usage
  errors end in one). A misplaced flag's `Hint:` is lifted out of the
  message into a remedy (`internal/cli` wraps `cmd.MisplacedFlagError`, using
  its `Reason` and `Hint`); a misplaced global `-json` gets the hint of where
  the global flag goes. A vendor's missing API key is an
  `apikey.MissingError` whose remedy names the variable to set.
- An error whose chain holds an `ErrorCode() string` (a `clai decide`
  failure, `*decision.Error`) gives the `-json` `error` record a top-level
  `code`, such as `invalid_document` or `request_failed`; the text form is
  unchanged. The same error is an `internal.ExitCoder`, so decide exits 2 for a
  failure before sending and 1 for a sent request that failed. Decide's HTTP
  failures still go through `generic.ResponseError` with the vendor's decoder,
  so they carry the `claierr` vocabulary under the code (see
  [decide.md](./decide.md#exit-codes-and-errors)).

## What stays untyped

- **Request-construction and marshalling failures** stay context-wrapped
  errors: they are clai bugs, not provider states, and a consumer has no
  distinct action for them. Their causes remain available through the public
  `diagnostic.Locator` contract.
- **Non-text boundaries** (`openai/sora.go`, `openrouter/catalog_fetcher.go`)
  do not decode into the vocabulary — their chain-breaking `%v` sites are
  repaired, their error wording is not a contract.
- **Recorder and cost-accounting failures** never abort the run: they are
  ambient capability, the consumer owns the recorder and observes its own
  failures.

## Reference

Design and survey: worklog `worklogs/2026-09-05-error-propagation/` — the
vocabulary table (names and owners), the baseline table, the channel
contract, and the phase-by-phase decisions (D1–D19) live there. This
document is the architecture-level restatement; the worklog is the record.
