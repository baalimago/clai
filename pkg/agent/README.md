# pkg/agent

`pkg/agent` embeds the clai agent loop in a Go program. A clai agent is a control loop that calls a model and executes the tools the model asks for, until the model replies without a tool call. Two agents differ by three things: the system prompt, the model, and the tools they can reach.

The package runs silent: `Setup` sends the terminal stream to `io.Discard`, so the caller owns all output. Use `WithLogger` to receive one `log/slog` record per completed message.

Diagnostics are separate and off by default. `WithDiagnosticDeliverer(diagnostic.SlogDeliverer(h), diagnostic.LevelWarn)` sends every agent diagnostic at or above the level to one destination; `WithDiagnosticReporter(r)` hands them to a Reporter you build, registered with `DiagnosticTypes()`. The later of the two options wins. A failing Reporter or Deliverer never changes the result or the error of `Setup` or `Query`, and diagnostics never reach the model, the saved conversation, or the `WithLogger` records.

| Diagnostic type | Level | Mode | Reported when |
|---|---|---|---|
| `agent.setup.config_dir_unavailable` | warn | immediate | `Setup` cannot create the config directory or one of its `mcpServers` and `conversations` subdirectories; facts `path`, `error`. |
| `agent.setup.completed` | debug | immediate | `Setup` succeeds; fact `model`. |
| `agent.query.completed` | debug | buffered | `Query` succeeds; facts `model`, `messages`. |

`DiagnosticTypes()` also returns clai's internal registry (`<subsystem>.error`, `.warning`, `.notice`, `.debug` and the named types of `internal/runenv/types.go`): with either option, the warnings, notices and debug detail clai's own code reports during `Setup` and `Query` reach the same destination, with their subsystem and level filled in. With `WithDiagnosticDeliverer` the level decides which detail is built; with `WithDiagnosticReporter` every event reaches your Reporter, which applies its own level. Nothing is written to the process streams either way.

## Typed answers

`NewTyped[T]` returns a parsed Go value instead of a chat. The agent sets `json_object` response format by default and unmarshals the assistant message into `T`.

```go
type Review struct {
	Verdict string `json:"verdict"`
	Score   int    `json:"score"`
}

querier := agent.NewTyped[Review](
	agent.WithModel("gpt-6-luna"),
	agent.WithPrompt("You review pull requests."),
)
if err := querier.Setup(ctx); err != nil {
	return err
}
review, err := querier.Query(ctx, models.Chat{
	Created:  time.Now(),
	ID:       "review-1",
	Messages: []models.Message{{Role: "user", Content: page}},
})
```

`NewTypedMetadata[T]` is the same call plus an `agent.Metadata` result carrying token usage, the chat ID, the conversation path, the model, and the per-call cost breakdown. Metadata is built right after a billed call, so a parse failure still reports the usage it caused.

The full runnable version of this snippet lives in [`example_test.go`](./example_test.go). It runs against the built-in mock vendor on every `go test`, so it needs no API key and no network.

## Options

| Option | Effect |
|---|---|
| `WithModel(model string)` | Selects the model. Any vendor the [CLI supports](../../README.md#supported-vendors) works, including the `or:`, `berget:`, `hf:` and `ollama:` prefixes. |
| `WithPrompt(prompt string)` | Sets the system prompt. |
| `WithConfigDir(dir string)` | Sets the config directory. Appends `clai` unless the path already ends with it. Defaults to `~/.config/clai`. |
| `WithTools(tools []models.LLMTool)` | Offers these tools to the model. Without `WithToolGlobs` they are the only tools of the run. |
| `WithToolGlobs(globs ...string)` | Selects built-in and MCP tools by pattern, for example `mcp_*` or `cat`. |
| `WithMcpServers(servers []models.McpServer)` | Starts MCP servers. An explicit server that fails to start fails `Setup`. |
| `WithCmdBanList(entries ...string)` | Refuses matching commands before spawn. The refusal names the matched entry. |
| `WithStoploss(s Stoploss)` | Caps token spend per run. A zero-value `Stoploss` disables the cap. |
| `WithMaxToolCalls(n int)` | Caps tool calls per run. `0` means no limit. |
| `WithLogger(l *slog.Logger)` | Receives one record per completed message. |
| `WithSlogLevel(level slog.Level)` | Sets the single level for those records. Default `slog.LevelDebug`. |
| `WithSlogRuneLimit(n int)` | Caps each logged text to `n` runes. Default 200; `<= 0` disables the cap. |
| `WithUsageRecorder(rec models.CallUsageRecorder)` | Receives one `CompletedModelCall` per model step. |
| `WithToolCallRecorder(rec models.ToolCallRecorder)` | Receives one `ToolCall` per tool invocation. |
| `WithResponseFormat(rf models.ResponseFormat)` | Overrides the response format that `NewTyped` sets. |
| `Ephemeral()` | Makes every query ephemeral: no conversation, previous-query record or directory binding is saved, images stay in memory (a query frees the images of the chats before it), and the workers it starts are ephemeral too. `Metadata.ConversationPath` is empty. Configuration and caches work as in any query ([chat.md](../../architecture/chat.md#ephemeral-queries)). |
| `WithDiagnosticDeliverer(d diagnostic.Deliverer, level diagnostic.Level)` | Delivers agent diagnostics at or above `level` to `d`. |
| `WithDiagnosticReporter(r diagnostic.Reporter)` | Hands agent diagnostics to a caller-built Reporter. |

## Tools

An agent built with neither `WithTools` nor `WithToolGlobs` offers the model **every built-in tool** available on the host, plus the tools of every configured MCP server. That includes `cmd` and `async_cmd` (shell commands), `write_file`, `apply_patch`, `sed`, `git`, `go` and `website_text`. Run `clai tools` for the list. Pass one of the two options to narrow it:

| Options | Tools offered to the model |
|---|---|
| neither | Every built-in and every MCP tool. |
| `WithTools(mine)` | `mine` only. |
| `WithToolGlobs("cat", "mcp_*")` | The built-in and MCP tools the patterns match. |
| both | The union of the two. |

The model can call only what the agent offered it. A call naming any other tool, a built-in included, runs nothing: the model gets the tool result `ERROR: unknown tool call: <name>` and the run continues.

## Safety

`WithToolGlobs`, `WithTools`, `WithCmdBanList` and `WithStoploss` are the options that bound what a run can do. The first two decide which tools exist for the model at all (see [Tools](#tools)).

The ban list applies to the freetext command tools (`cmd`, `async_cmd`). A refused command never reaches a subprocess, and the refusal text names the entry that matched, so the model can see why it was stopped. Entries are whitespace-split tokens matched against the command string; they are not shell glob patterns. Two agents in one process carry separate policies, so concurrent runs do not interfere.

`Stoploss` is spend control. When a run crosses `MaxTokens`, the agent injects `MaxTokensHandoverMsg` into the chat and lets the model wrap up. `MaxToolCallsAfterHandover` bounds the tool calls in that wrap-up phase; `<= 0` means unlimited.

## Images

A message carries images as `Parts`: `models.TextPart` and `models.ImagePart`. Put the bytes of a
new image in `Data` with its `MIME` (`image/png`, `image/jpeg`, `image/gif` or `image/webp`) and
`Origin: models.OriginUser`:

```go
msg := models.Message{Role: "user", Parts: []models.Part{
	models.ImagePart{MIME: "image/png", Origin: models.OriginUser, Data: png},
	models.TextPart{Text: "What is in this picture?"},
}}
```

When a model step begins, the agent stores each such image under
`<config dir>/conversations/assets/` and the chat then refers to it by `Asset`. A model that cannot
read images fails the run with `*claierr.ImageUnsupportedError` before any request. Images that a
tool returns (MCP, `tools.ViewImage`) or that the model generates come back as `ImagePart`s with
an `Asset`. A text-only message keeps using `Content`, unchanged. See
[`architecture/images.md`](../../architecture/images.md).

**Migration.** The legacy `models.ImageOrTextInput` and `models.ImageURL` types, the
`models.ImageOrTextInputTypes` type with its `models.Image` constant, and the
`Message.ContentParts` field that held them, are removed. Replace an
`ImageOrTextInput{Type: "image_url", ImageB64: &models.ImageURL{...}}` with
`models.ImagePart{MIME: <mime>, Origin: models.OriginUser, Data: <decoded bytes>}`, a text entry
with `models.TextPart{Text: ...}`, and `ContentParts` with `Parts`. Conversations saved in the old
inline shape still load, and are rewritten with asset refs on their next save.

## Errors

`Setup` and `Query` return errors, and provider failures arrive as typed errors from [`pkg/claierr`](../claierr). Match them with `errors.Is` or `errors.As`:

```go
if errors.Is(err, claierr.ErrRateLimited) {
	// back off
}
```

The sentinel vocabulary covers authentication failure, likely insufficient credits, model not found, rate limiting, provider unavailability, transport failure, unexpected provider response, context length exceeded, content filtering, and MCP server startup.

## Key files

| File | Role |
|---|---|
| [`agent.go`](./agent.go) | `Agent`, `Option`, and every `With*` constructor. |
| [`run.go`](./run.go) | `Run` and `Query`, the two run entry points. |
| [`typed.go`](./typed.go) | `NewTyped`, `NewTypedMetadata`, and the JSON extraction they share. |
| [`diagnostics_contract.go`](./diagnostics_contract.go) | `SetupQuerier`, `DiagnosticTypes`, and the two diagnostic options. |
| [`recorder.go`](./recorder.go) | Aliases for the recorder types, so one import covers the whole surface. |

Design notes for the loop itself live in [`architecture/tooling.md`](../../architecture/tooling.md) and [`architecture/tooling-async.md`](../../architecture/tooling-async.md).