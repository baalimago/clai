# Chat Completions Streaming Architecture

This document explains how **streaming** works in clai when calling LLM chat-completions APIs.

It is an extension of `architecture/query.md`: QUERY describes **when** a streaming request is executed; this document describes **how the streamed response is represented, normalized, and consumed**, independent of vendor.

## Scope

- Applies to all commands that rely on `Model.StreamCompletions(...)` (e.g. `query`, `chat`, and any tool-driven follow-up turns).
- Covers the **generic vendor streaming layer**, which normalizes vendor-specific streaming payloads into a single stream of Go events.

## Key Idea: One Generic Event Stream

All vendors ultimately stream into the same consumer loop:

- A model implementation produces a stream of events.
- The querier/chat handler reads events and decides what to do:
  - print text to stdout as it arrives
  - detect and batch tool/function calls
  - track usage / stop reasons
  - terminate on errors

In code, the contract is:

- `Model.StreamCompletions(ctx, chat) (chan completion.Event, error)` (exact types vary by package, but the pattern is consistent)
- The returned channel carries a **normalized** sequence of events.

### Normalized event types

Across vendors, clai reduces streaming to a small set of event shapes (as described in `architecture/query.md`):

- `string` chunks: plain assistant text deltas
- `pub_models.Call`: a tool/function call request (name + JSON args)
- `models.StopEvent`: signals the model has finished this turn
- `models.NoopEvent`: keepalive / ignored
- `models.ImageEvent`: one final image the model generated (see [Image output](#image-output))
- `models.ImageProgressEvent`: an image is being generated and has not arrived yet
- `error`: any streaming/parsing/network error

The consumer reads until it sees a terminal condition (stop event, channel close, or an error).

## Files to Read

### Generic streaming (vendor-agnostic)

| File | Purpose |
|------|---------|
| `internal/text/querier.go` | The stream consumer loop: prints deltas, dispatches tool calls, handles stop conditions |
| `internal/text/generic/stream_completer.go` | Generic stream completer: takes vendor events and emits normalized events |
| `internal/text/generic/stream_completer_models.go` | Small model-related helpers/types used by the generic stream completer |
| `internal/text/generic/stream_completer_setup.go` | Wiring/config for building the stream completer |

### Vendor implementations (examples)

| Vendor | File(s) | Notes |
|--------|---------|------|
| Anthropic | `internal/vendors/anthropic/claude_stream.go`, `claude_stream_block_events.go` | Parses SSE/event-stream frames and turns them into blocks/deltas |
| OpenAI | `internal/vendors/openai/gpt.go`, `responses_stream.go` | Defaults to the Responses API (`/v1/responses`); legacy Chat Completions is an explicit opt-out. See [openai-responses.md](./openai-responses.md). Both map deltas/tool calls into generic events |
| Others | `internal/vendors/*/*.go` | Each vendor maps its wire format into the same normalized events |

## Streaming Data Flow (End-to-End)

At a high level:

```
CLI (query/chat)
  → build InitialChat (messages + config)
  → Model.StreamCompletions(ctx, chat)
      → vendor HTTP request (stream=true)
      → vendor streaming parser (SSE/JSON lines/etc)
      → generic event normalization
      → chan<event> back to caller
  → querier/chat event loop consumes events
      → prints text as it arrives
      → on tool call: run tool + append messages + continue
      → on stop: finalize output + persist the chat + previous-query record
```

The important architectural point is that **the querier does not care about the vendor wire format**. It receives a single stream of normalized events.

## The Generic Vendor System (Works for Both)

clai supports:

1. **Vendor-specific model implementations** (OpenAI, Anthropic, Gemini, etc.)
2. A **generic streaming adapter** used to unify behavior across vendors

This generic layer is specifically designed so that streaming works the same way regardless of which underlying API is used:

- Text deltas become `string` events
- Tool/function calls become `pub_models.Call` events
- Vendor stop/finish signals become `models.StopEvent`
- Anything else becomes `models.NoopEvent` or an `error`

This means the rest of the app (query/chat/tool recursion) can be implemented once.

## Image content

A message holds plain `Content` or an ordered list of `Parts` (`TextPart`, `ImagePart`).
Every text querier is a `models.ImageEncoder` (`internal/models/images.go`): it declares
`ImageCapabilities()` — whether its route takes images at all, whether a `tool` message may
carry them (`ToolResultNative`) or they must be relocated (`ToolResultFallback`), and which
MIME types it accepts. The value is constant per configured completer and readable before
`Setup`; each vendor's row lives in its own package.

Before any request, `models.CheckImageParts` refuses, with `*claierr.ImageUnsupportedError`
naming the vendor, model and reason: an image on a route that takes none, an image in an
assistant message, a tool image on a fallback route, and a MIME type the route does not
accept. An `ImagePart` without bytes fails with `models.ErrImageNotLoaded`. Base64 is
produced only while the request body is built:

| Route | User image | Tool result with `Parts` |
| --- | --- | --- |
| Generic chat-completions (`toWireMessages`) | `{"type":"image_url","image_url":{"url":"data:<mime>;base64,…"}}` beside `{"type":"text"}` | content array on a native route; text only, as a string, on a fallback route |
| OpenAI Responses | `input_image` with a data-URL string | `function_call_output.output` array |
| Anthropic (`claudifyMessages`) | `{"type":"image","source":{"type":"base64",…}}` beside text blocks | `tool_result.content` array |

On the generic route, `Parts` that can carry no image (an assistant message, a fallback
tool message, any message on a route without image input) travel as one string, the
message's `Describe()`. A message without `Parts` is encoded exactly as before images
existed. The mock vendor echoes `Describe()`, so an image shows as `[image <handle>]`.

The vendor-neutral `imagenorm.Normalizer` (`internal/imagenorm`) shapes a chat for these
checks from the route's `ImageCapabilities` alone. It loads every stored image through
`asset.ImageLoader` and puts the label `[image <handle>]` directly before each image. An
assistant image, and a tool image on a fallback route, is replaced in place by a note
(`[image <handle> generated, attached below]` or `[image <handle> attached below]`). It
travels in one synthetic user message, headed `[images from the previous turn]`, after the
assistant message and every tool message that follows it. On a route without image input,
a user image fails with `*claierr.ImageUnsupportedError`, and every tool or generated image
is replaced in place by its `[image <handle>]` text and sent without bytes, as the tool's
string form. A MIME type the route does not accept fails with
`*claierr.ImageUnsupportedError`. The query turn fills in the vendor and the model the
normalizer leaves empty. A text-only chat comes back unchanged, and the input chat is never
mutated.

## Image output

A chat model whose output is images answers with them in the stream. Each final image
reaches the channel as one `models.ImageEvent` (`internal/models/image_output.go`) before
`StopEvent`: a pending generated `ImagePart` holding the decoded bytes, never base64. Such a
stream starts with one `models.ImageProgressEvent`. The session runner stores and presents
each image as it arrives (see [query.md](./query.md#images-in-a-turn)).
`generic.GeneratedImage` decodes the base64 and sniffs the MIME type; a type that
disagrees with the declared one is a terminal `*asset.MIMEMismatchError`, and base64
that does not decode is a terminal `*claierr.UnexpectedProviderResponseError`. Continuity
blobs never become events.

| Route | Source of the image | Request |
| --- | --- | --- |
| OpenRouter | each `choices[].delta.images[]` data URL | `"modalities":["image","text"]` whenever the catalog lists `image` among the model's output modalities |

No other route returns images in the stream: clai never enables a vendor's built-in image
tool, so models generate images through clai's `generate_image` tool (see
[images.md](./images.md#getting-images-back)).

The generic completer stays shape-agnostic: a vendor whose chunks carry more than the
shared shape sets `StreamCompleter.DecodeChunk`, which sees each data payload first.
Its events are sent before the chunk's own event and its error is terminal. OpenRouter
uses it for `delta.images`; `OutputModalities` sets the request's `modalities` field.
OpenRouter's catalog answer comes from `GET <base>/api/v1/models`, where `<base>` is the
chat URL without `/api/v1/chat/completions`. It runs once per completer, lazily, and is
cached per model under the clai cache dir; a failed lookup leaves the request exactly as
it was.

## Prompt caching

OpenAI, DeepSeek, xAI and Kimi cache a request's prefix on their own, and clai changes nothing for them.
Anthropic caches only when the request asks, so every request the `anthropic` vendor sends carries one
top-level `"cache_control": {"type": "ephemeral"}` (automatic caching, the 5-minute TTL; no setting turns it
off). The provider puts one breakpoint on the request's last cacheable block and reads the longest entry it
finds within 20 positions before it. The first request over the model's minimum cacheable length writes its
uncached tail at 1.25x; later turns, replies and forks read it at 0.1x (0.05x on Opus 5.5 and Sonnet 5.5), and a
one-shot query that is never continued pays the 1.25x and reads nothing. Cached input tokens come back in
`message_start`'s `cache_read_input_tokens` and show as `(N cached)` in the run summary (`-qs`).

A continue or a fork repeats the chat's last request byte for byte up to its newest message, which is what
lets the cache hit. A fork runs on the profile's model, so the cache hits when the parent ran on it too; the flags that shape the
request (`-cm`, `-t`, `-lb`) must be repeated to fork a chat run with them. Claude models reached through OpenRouter stay uncached: the generic layer and the
`openrouter` vendor have no hook for a top-level body field.

## Reasoning effort

Every text vendor's model config file has a `reasoning_effort` key. Empty sends nothing and the provider's
default applies; clai does not check the value, because the accepted levels differ per provider and per model
and the provider's error names them.

| Vendor | Sent as |
|---|---|
| `openai` | `reasoning.effort` (Responses) or `reasoning_effort` (Chat Completions), reasoning models only |
| `anthropic` | `output_config.effort` |
| `berget`, `deepseek`, `gemini`, `huggingface`, `inception`, `mistral`, `novita`, `ollama`, `openrouter`, `xai` | top-level `reasoning_effort` |

## Anthropic thinking and tool calls

Claude 5 models think on every request, and the API bills the thinking as output even when it returns no
text for it. The `anthropic` vendor handles it in three ways:

- **Effort.** `reasoning_effort` in the model's config file is sent as `output_config.effort`
  (`low`, `medium`, `high`, `xhigh`, `max`). Empty sends nothing and the API default applies (`high` on
  Sonnet 5.5). It is the only control over how much a Claude 5 model thinks.
- **Thinking is replayed.** Each `thinking` block (its signature, and its text when the API returned any) and
  each `redacted_thinking` block of a reply rides on the reply's first `pub_models.Call` as a
  `ReasoningItem` with that `Type`, is stamped onto the assistant turn and persisted in the reasoning
  sidecar (see [chat.md](./chat.md)). `claudifyMessages` sends the blocks back, unchanged and before the
  turn's `tool_use` blocks, so the model keeps its reasoning across the steps of a tool loop. Only the turns
  after the last user message get them: a text-only turn stores no thinking, and the API accepts a history
  whose oldest thinking blocks are gone but not one with a gap. The first request after a new user message
  therefore drops the earlier loop's blocks, which rewrites the prompt cache once.
- **Every tool call of a reply runs.** A reply can hold several `tool_use` blocks. All of them are held until
  the message ends and then emitted in order, the runner executes them as one assistant turn, and their
  results go back in one user message.

## Streaming Loop Responsibilities

The consumer loop (see `internal/text/querier.go`, and chat equivalents) is responsible for:

1. **Aggregating assistant text**
   - Each `string` delta is appended to a buffer (e.g. `fullMsg`)
   - Deltas are printed immediately for the interactive streaming experience
   - On a terminal, deltas go through `utils.PinWideRunes`. Before a tool call, the
     streamed text is cleared by moving up the rows `utils.TerminalRows` counts, with
     emoji two cells wide. A terminal on older width tables (xterm.js by default, so
     asciinema replays) draws emoji one cell wide, its rows break later, and the clear
     used to climb into the command line above. Pinning moves the cursor to the column
     clai counted after each wide rune, and breaks the row explicitly where a wide rune
     fills it or does not fit, so both kinds of terminal break rows where clai counts.

2. **Tool call detection and execution**
   - `pub_models.Call` events are collected until the stream terminates
   - All calls are appended as one assistant turn
   - Tools are invoked sequentially via the registry (`internal/tools`)
   - Every tool output is appended before the model continues
   - The model is called again (recursive continuation) so it can incorporate the tool result

3. **Termination**
   - `models.StopEvent` ends the turn
   - Channel close ends the turn (depending on vendor)
   - Any `error` aborts the query with context

4. **Post-processing**
   - Append the assistant message to the chat
   - Persist the conversation and write the previous-query record
   - In non-raw mode, pretty-print the final output (glow, etc.)

## Vendor Streaming Differences (and How They Get Normalized)

Vendors differ in at least four common ways:

1. **Transport**: SSE (`text/event-stream`) vs JSON lines vs chunked JSON
2. **Delta shape**: content tokens, content blocks, role markers, partial JSON tool args
3. **Tool calls**:
   - some vendors stream function name first then args
   - others stream structured tool-call deltas
4. **Stop conditions**:
   - explicit finish_reason/stop_reason
   - an event like `[DONE]`
   - clean EOF

The streaming adapters convert these vendor-specific variations into the normalized event set so the querier can remain vendor-agnostic.

## Error Handling

Streaming can fail mid-response (network, vendor errors, invalid event frames). The architecture uses these rules:

- Vendor parser errors are surfaced as `error` events or as an error returned from `StreamCompletions`.
- The consumer loop stops immediately on an error event.
- An error returned from `StreamCompletions` may be retried first: a 5xx or a request with no answer follows the schedule in [Request Retry](./query.md#request-retry).
- Rate limits are terminal for a text query, which never retries them (a transcription sends its request again, [audio.md](./audio.md#request-retries)): they surface typed (`claierr.ErrRateLimited`, with `ResetAt` facts) and retry policy belongs to the caller ([errors.md](./errors.md)).

## How This Relates to QUERY.md

- `QUERY.md` explains how a user prompt becomes a streaming model call and how the app manages configuration, tool calls, and persistence.
- This document explains the **streaming contract** that makes that possible across vendors.

If you are modifying streaming behavior, start from:

- `internal/text/querier.go` (consumer semantics)
- `internal/text/generic/stream_completer.go` (normalization rules)
- the vendor stream implementations (wire parsing)
