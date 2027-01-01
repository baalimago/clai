# Configuration Architecture

This document describes **how configuration works** in clai: where config is stored, how files are created, and how the *override cascade* is applied (defaults → mode config → model-specific config → profiles → flags).

It is the “index” doc for understanding why a command behaves the way it does.

## Config directories

A clai install uses two primary directories:

- **Config dir**: `utils.GetClaiConfigDir()` ⇒ typically:

  ```text
  <os.UserConfigDir()>/ .clai
  ```

- **Cache dir**: `utils.GetClaiCacheDir()` ⇒ typically:

  ```text
  <os.UserCacheDir()>/ .clai
  ```

On startup, `internal/cli.Run()` ensures the config dir exists:

- `utils.CreateConfigDir(configDirPath)`

The config dir is also printed in the bare-`clai` usage (see the usage template in `internal/cli`).

## Config file types

There are *three* main axes:

1. **Mode configs** (coarse per-command defaults)
2. **Model-specific vendor request configs** (fine-grained provider settings)
3. **Profiles** (workflow presets that override mode+model config)

Plus chat transcripts and reply pointers, which aren’t “config” but strongly affect behavior.

### 1) Mode configs

Stored at:

- `<config>/textConfig.json`
- `<config>/photoConfig.json`
- `<config>/videoConfig.json`

`clai decide` has a mode config of its own, `<config>/decisionConfig.json`:
its default `model`, the compose-time `ladder` walked for that default only,
and its `known-models`. Unlike the three above it is **per machine**: the
command loads it itself (`decidecmd.loadConfig`), not the united migration;
`clai cloud` does not sync it; and `clai config list|schema|validate` do not
cover it. `clai config edit` shows it under general config. It is upgraded in
place like the others. See [decide.md](./decide.md).

They contain settings that are broadly applicable to that “mode” (text vs image vs video). For text this includes:

- chosen model
- model fallback ladders (`model-aliases`: verb → ordered models, e.g.
  `strong`; the mode's model flag (`-cm`, `-pm`, `-am`), a profile and the
  config value may all name a verb). See `architecture/model-aliases.md`.
- printing options (raw vs glow)
- system prompt
- tool use selection defaults
- tool-call budget (`max-tool-calls`; nil or 0 = unlimited)
- token stoploss policy (`stoploss`: `max-tokens` + `max-tokens-handover-instructions` + `max-tool-calls-after-handover`; absent or 0 = unlimited post-handover tools)
- globbing selection (via `-g` flag which then modifies prompt building)
- conversation labelling (`summarize-conversations`, default `true`: launch the
  in-flight title/summary generator on a new conversation's first persist;
  `summary-model`, default `""` and `migrate:"true"` so upgraded files show the
  key: the summarizer's model, empty = the ladder `-sm` → this key → the
  conversation's last model → `model`). See `architecture/summaries.md`.
- run summary (`query-summary`, default `false` and `migrate:"true"` so
  upgraded files show the key: print tokens, cost and tools after a plain
  query; loop runs always print one). See `architecture/query.md`.

The pre-query interactive token-count warning prompt is **sunset**: a legacy
config key for it is ignored if present in old configs (encoding/json drops
unknown keys, so no migration is needed), and the stoploss replaces it as the
context guard.

Mode configs are migrated from a united place: `migrateConfigs` (run via `configRunPrep` in every config-touching command) upgrades all
three files before mode dispatch, so every command sees the current schema
(completion commands bypass this deliberately):

- `utils.LoadConfigFromFileCollect(confDir, "textConfig.json", migrateOldChatConfig, &text.Default)`
- `utils.LoadConfigFromFileCollect(confDir, "photoConfig.json", migrateOldPhotoConfig, &photo.DEFAULT)`
- `utils.LoadConfigFromFileCollect(confDir, "videoConfig.json", nil, &video.Default)`

The per-mode loads inside `internal.setupTextQuerierWithConf` / the command adapters
remain, but are idempotent after the united migration.

The united migration also seeds the premade role profiles (`orchestrate`,
`plan`, `validate`, `work`, `review`, `fix`) from the embedded copies in
`examples/profiles` into `<config>/profiles/`. `seedPremadeProfiles` records
every offered name in `<config>/premade_profiles.json`: an existing profile is
never overwritten, a name already in the marker is skipped even when its file
was deleted, and read-only (`-r`) runs skip seeding. The marker is written
after the profile files, so a failed write retries on the next run; it is
local and never synced.

`LoadConfigFromFile` is responsible for:

- creating the file from defaults if it doesn’t exist
- `json.Unmarshal` into the provided struct
- optionally running a migration callback
- **upgrading the file in place**: keys absent from the on-disk JSON are filled
  from the non-zero defaults (recursively into nested objects) and the file is
  rewritten. Fields tagged `migrate:"true"` are filled even when their default
  is the zero value, so new feature knobs whose natural default is 0 (e.g.
  `stoploss.max-tool-calls-after-handover`, 0 = unlimited) surface in upgraded
  configs. Keys already present are never touched, even when their value is
  the zero value — the file is the user’s source of truth. When a
  pre-existing file is upgraded, clai announces the added fields, e.g.
  `added new field(s) to textConfig.json: stoploss`. This is what appends the
  disabled `stoploss` template (`max-tokens: 0` + the default handover
  message) to configs that predate the feature.

`LoadConfigFromFileCollect` is the same loader without the stdout
announcement: it returns the added field paths instead. `migrateConfigs` uses
it for the united migration and prints the announcements just before the
interactive setup wizard starts. The wizard's TUI redraws by clearing its own
frame plus one line above the header (`go_away_boilerplate/pkg/table`
`ClearTermTo` clears `upTo+1` lines), so the announcement block ends with a
blank separator line that absorbs the overshoot; without it the first redraw
would wipe the announcement. Deep multi-table navigation can still scroll it
off (each `Run()` exit consumes one line). `audio transcribe` also defers:
its stdout is the transcript, so the announcements go to stderr before the
querier is built. All other commands announce immediately.

Raw (machine-readable) runs — `-r`/`-raw` — are read-only: the command adapter
sets `utils.ReadonlyConfig` before any load, and the loaders fill missing
fields in memory but never rewrite the config files and never print upgrade
announcements. This keeps shell hooks and scripts that call clai (e.g. a zsh
precmd running `clai -r chat dirv2`) from silently migrating the user’s
configs before their own commands run, and from corrupting machine output
with the human announcement. The migration then happens on the next
interactive (non-raw) run, where the announcement is visible.

Read-only chat subcommands — `chat list`, `chat dir`, `chat dirv2`, and
`chat help` — go further: the read-only chat subcommands set `utils.NoCreateConfig` before
any load, so no config dir, default config file, migration callback, or model
querier is produced as a side effect. This lets those commands run against a
read-only filesystem or a config dir that does not exist yet; a missing config
file simply yields the in-memory defaults. The conversation index cache is
treated as an optimization: when `utils.NoCreateConfig` is set, a missing
cache is rebuilt in memory for listing, but the rebuild is silent (no
"Building cache index" progress chatter) and the persist attempt is skipped,
so a read-only mount produces no stderr noise and no failed write.

The **foreign** conversation index (`foreign_index.cache`) follows the flag's
scope rather than this rule. `utils.NoCreateConfig` is scoped to the config
directory, and that cache lives in the clai *cache* directory, so the write is
still attempted under the flag — otherwise `chat list`, which sets the flag
unconditionally, would rescan every foreign session file forever, since unlike
the native index it has no save path to write it. Only `chat.SkipIndex`
suppresses its I/O.

Whether a failed write is *announced* is a separate question, and it follows
`utils.ReadonlyConfig`, not `utils.NoCreateConfig`. A raw run — the shell hook,
the script, the machine-readable listing — sees nothing on stderr, which is the
promise this section makes. An interactive listing warns once, because
`readOnlyChatSetup` sets `utils.NoCreateConfig` for *every* listing: gating the
warning on it would mean a user whose cache directory is unwritable rescans the
whole foreign corpus on every listing with no way to learn why, while the same
fault under `chat continue` announced itself. See
`architecture/continue-from-claudex.md`.

The OpenRouter completer caches each endpoint and model's output modalities in
`<cache>/openrouter-modalities/<sha256 of the normalized base URL and model id>.json`,
a JSON array such as `["image","text"]`. An entry never expires; delete it to refetch.
A failed fetch is never cached, and an unusable cache directory only makes every lookup fetch.

### 2) Model-specific vendor configs

These are JSON files created per *vendor+model*.

They exist because different vendors expose different request options and clai avoids a combinatorial CLI flag explosion.

Location:

- `<config>/<vendor>_<model-type>_<model-name>.json`

Example (illustrative):

- `openai_gpt_gpt-4.1.json`
- `anthropic_chat_claude-sonnet-4-20250514.json`

Creation/loading typically occurs during querier or generator creation (`text.CreateQuerier`, the OpenAI image generator, etc.) and is vendor-specific.

**Important characteristic**:

> These JSON files are effectively “request templates” that are unmarshaled into whatever request struct the vendor implementation uses.

That is why setup exposes them as “model files” rather than as first-class flags.

### 3) Profiles

Profiles are stored as:

- `<config>/profiles/<name>.json`

Profiles are applied only for text-like modes (query/chat/cmd) and are intended to:

- quickly switch prompts/workflows
- pin a model
- restrict or expand tool choices
- opt into skills for a specialized workflow

Profiles are created/edited via `clai setup` (stage 2), and inspected via `clai profiles list`.

Profiles are applied inside `text.Configurations.ProfileOverrides()` (see `internal/text/conf.go` + `internal/text/profile_overrides.go` if present).

### 4) Conversations and reply pointers (context state)

Stored under:

- `<config>/conversations/*.json`
- `<config>/conversations/state/previousQuery.json` (global reply context: a pointer to the latest conversation, not a transcript)
- `<config>/conversations/dirs/*` (directory-scoped binding metadata)

These are described in `architecture/chat.md`.

They aren’t traditional config, but they influence prompt assembly (`-re`, `-dre`, `chat continue`, etc.).

An ephemeral query (`-ephemeral`) writes none of these and is otherwise a
normal run: configuration and caches are created and updated as usual; see
[chat.md](./chat.md#ephemeral-queries).

## The override cascade (text/query/chat/cmd)

Text-like commands are configured in `internal/text/setup_querier.go:SetupQuerier`.

The effective precedence is:

1. **Hard-coded defaults** (`text.Default`) – lowest precedence
2. **Mode config file** (`textConfig.json`)
3. **Profiles** (`-p/-profile` or `-prp/-profile-path`; `-prp` also takes a remote target, see [remote-targets.md](./remote-targets.md)). A `-prp` body from a file is checked by `profile.Validate` with the `File` route before it is applied, so a body a run would refuse prints its findings and exits 1 with nothing run; `-p <name>` keeps the lenient loader. A remote `-prp` body is checked once by the resolver that fetched it, and a file carrying install's `source` stamp came from one and is not checked again.
4. **Flags** (CLI)

There is also a *model-specific vendor config* layer which is loaded during querier creation.

A more faithful mental model:

```text
text.Default
  → merge textConfig.json
  → apply “early” flag overrides (model/raw/reply/profile pointers)
  → if glob mode: build glob context
  → apply profile overrides (prompt/tools/model/etc)
  → finalize tool selection (flags + profiles + defaults)
  → re-apply “late” overrides (some flags override profile, e.g., -cm)
  → build InitialChat (including reply context)
  → text.CreateQuerier(...) loads vendor model config and produces runtime Model
```

The vendor model config (`<vendor>_<model>_<version>.json`) is created on
first use and rewritten when the cost manager stores a fetched price; both
writes go through `utils.WriteFileAtomic` (temp file plus rename), because
several queriers of one model can be built concurrently in one process
(`chat summarize -workers N`, the in-flight summarizer) and a reader must
never see a torn file (worklog 2026-09-09-conversation-summaries, D31).

The `price` key (`input_usd_per_token`, `input_cached_usd_per_token`,
`output_usd_per_token`) is the one place a price is configured. Jev's default
vendor config (`jev.Default`) seeds Jev's documented price, $0.042 per million
input tokens, so `typesafe_jev_<model>.json` carries it from its first write.
`clai decide` reads the same key from the vendor config of the model it asked
and multiplies it by the reply's usage; an absent or all-zero price leaves
`cost_usd` null. Decision models other than Jev have their own files,
`google_decision_<model>.json`, `openai_decision_<model>.json` and
`openrouter_decision_<slug>.json`, seeded with a price only when the
provider's pricing page confirms it, and decide adds a missing default `url`
or `price` to an existing file without touching its other keys (see
[decide.md](./decide.md#prices)).

When the catalog answers but has no price for the model (Jev, a local
model), the cost manager stamps `price_unavailable_at` in the same file and
skips the lookup for 7 days. Without the stamp, every run of such a model
paid a catalog round trip, and the finalizer waits up to 200 ms for it. A
transient fetch failure is not remembered.

### Where flags apply

Flags are alias-aware primitives (`internal/flags.go`): shared groups live in package `internal`, domain-specific flags in their domain packages; override cascades read `Explicit()`/`Changed()` directly — there is no central configurations bag.

For **text** the important override functions are:

- `ApplyFlagOverrides(tConf, tf)` (file values replaced by explicit flags)
- `ApplyProfileOverrides(tConf, tf)` (the flags that outrank a profile: `-cm`
  for the chat model, `-am` for the audio model)

Key behaviors:

- default flags should *not* override file values; overrides only happen when the user provided a non-default flag value.
- `-mt`/`-max-tokens` and `-mtc`/`-max-tool-calls` override the run limits: an explicit `0` disables the corresponding file limit (unlimited), and an explicit `-max-tokens=N` keeps the configured handover message.
- `-dre` is handled before text setup by flagging reply mode and letting
  `setupTextQuerierWithConf` load the directory-scoped head directly into
  `InitialChat` (via `chat.LoadDirScopedContext`).
- `-summarize` (bool) overrides `summarize-conversations` for the run only
  when given explicitly (`Explicit()`), so `-summarize=false` opts a single
  query out; `-sm`/`-summary-model` overrides `summary-model` and completes
  from the model history like `-cm`. The same `-sm` exists on
  `chat summarize`, where it is the first rung of the ladder.
- `-qs`/`-query-summary` (bool) overrides `query-summary` for the run only
  when given explicitly, so `-qs=false` silences a file-enabled summary.

### Tool selection configuration

Tool usage is controlled by:

- `-t/-tools` CLI flag (string): `""`, `"*"`, or comma-separated list.
- `text.Configurations.UseTools` boolean (enable tool calling)
- `text.Configurations.RequestedToolGlobs` (names or wildcards)
- profiles can also set tool behavior

`internal/text/setup_querier.go:setupToolConfig` is the bridge between:

- CLI’s `UseTools` string
- text configuration’s `UseTools` + `RequestedToolGlobs`

Notable rules:

- if `-t` is provided at all (even a list), it is interpreted as intent to enable tooling.
- `-t=*` clears requested list (meaning “allow all”), and also requests `generate_image`.
- `generate_image` is a known name even though the registry does not hold it; the turn
  registers it (see `architecture/images.md`).
- unknown tools are skipped with warnings.
- if nothing valid remains, tooling is disabled for that run.
- MCP tools are not validated against the local registry; names prefixed with
  `mcp_` are allowed (`tools.SelectsMCPTools`, which the profile checker uses
  for the same rule).

### Command ban configuration

The freetext command tools (`cmd`, `async_cmd`; legacy aliases
`freetext_command`, `async_cmd_run`) can be restricted with a command ban
list.

- `textConfig.json`: `"cmd-ban": ["rm", "git commit"]`
- profiles: `"cmd-ban": ["git commit"]` — merges onto the file base only
  when explicitly set; an omitted or explicitly empty list contributes
  nothing
- CLI: `-cmd-ban=rm,git commit` — appends, comma-separated
- CLI: `-cmd-allow=git add,git commit` — for this run only, removes exact
  matching entries from the local list formed by the file, profile, and
  `-cmd-ban`; unknown entries are errors
- agent API: `WithCmdBanList(...)` (see `pkg/agent`)
- inherited: `CLAI_CMD_BAN`, one entry per line, which `cmd` and
  `async_cmd` set on every command they spawn under a policy, so a nested
  clai keeps its parent's bans

`-cmd-allow` is applied before inherited bans are appended. It never removes
an inherited ban; trying to allow one is an error.

A command matching any entry is refused before it spawns; the refusal names
the matched entry and does not abort the run. The effective list is per
run: it rides that run's tool-call context and there is no process-wide
default, so a second querier in the same process never alters it. See
`architecture/tooling.md` (Security, "Command ban list") for the matching
semantics and documented limits.

### Media model configuration

An agent run may call the media tools, so its audio model has its own
cascade. The value is run-only (`text.Configurations.AudioModel`) and is
handed to `internal/audio` through `QueryCommandDeps.ApplyMediaOverrides`
after the profile resolves, because the profile is read inside
`setupTextConfig`:

```text
-am (explicit)  >  profile "audio": {"model": …}  >  audioConfig.json
```

The value may be a model, an `audioConfig.json` alias verb or a remote model
list; a remote list is resolved at setup and the tool walks the ladder
([model-aliases.md](./model-aliases.md)).

`-af` has no profile key: the transcript format stays the tool call's choice
unless the user sets it for the run. `"photo"` is not read from a profile; the
image model follows `-pm` and `photoConfig.json` (see
[audio.md](./audio.md), [images.md](./images.md)).

### Skills enablement configuration

Skills are controlled as an explicit opt-in subsystem.

- `text.Configurations.UseSkills` boolean enables skills at the text-config/runtime layer
- profiles may optionally set `use_skills`
- `-s/-skills` is a string flag with special values, mirroring the parser style of `-t/-tools`

Rules:

- default is disabled
- omitted `use_skills` in existing config or profile files must continue to work for backwards compatibility
- setup-generated and migrated config surfaces should include `use_skills` so the feature becomes visible without breaking existing user files
- CLI has highest precedence:

```text
-s=*      => enable skills for the run
-s=none   => disable skills for the run
omitted   => no CLI override
```

Effective precedence:

```text
flags > profile > textConfig > default(false)
```

### Reply/dir-reply configuration

- `-re` sets `tConf.ReplyMode`.
- `-dre` is handled before text setup:
  - flips reply mode on
  - `setupTextQuerierWithConf` loads the directory-scoped head directly into `InitialChat` (via `chat.LoadDirScopedContext`)

`-re` resolves the previous-query record and continues the conversation it names in place. `-dre`
bypasses the record entirely, loading the directory binding’s conversation directly. The write path
runs `chat.MigratePreviousQuery` once to convert a legacy `globalScope.json` mirror into the record;
read-only commands (`chat list/dir/dirv2/help`, `replay`) never do.

### Image configuration

`photoConfig.json` carries two image presenter keys, and every command that shows
an image reads them from it, `clai photo` and `clai q` alike:

| Key | Default | Flag | Meaning |
| --- | --- | --- | --- |
| `auto-open-images` | `false` | `-open` | Open each generated image. |
| `image-opener` | `""` | — | The viewer program; see below. |

`textConfig.json` does not carry these keys. The model behind `generate_image` is
`-pm/-photo-model`; otherwise `photoConfig.json`'s `model`, unless the chat model's vendor
(OpenAI, Gemini, OpenRouter) has its own image backend and that model routes to another backend
or to none, in which case that vendor's default image model is used (see
[images.md](./images.md#getting-images-back)). The keys reach existing photoConfig files through
the upgrade above (the two zero-valued ones carry `migrate:"true"`), and none of them changes
what an existing setup does: images are only attached, generated or opened when a flag or a key
asks for it.

`auto-open-images` (default `false`; `-open` turns it on for one run) opens
each generated image after its line is printed, and only when stdout is a
terminal. `image-opener` (default `""`) names the program. Empty means
`xdg-open` on Linux and `open` on macOS; on any other platform it must be set.
clai runs it as exactly `[image-opener, <path>]` with no shell, so the value is
one executable name or path, without arguments. clai waits for it to exit.
`xdg-open` and `open` return once the viewer is launched, but a viewer binary
named directly (for example `feh`) holds the run until the viewer closes. A
missing or failing opener is a notice and never fails the run. Implementation:
`internal/present` (`NewCommandOpener`); the printed line is described in
`colours.md`.

## Non-text config flows

### Photo

- Load `photoConfig.json` (with default `photo.DEFAULT`)
- Apply flag overrides: model, output dir/prefix, reply and stdin replacement
- Refuse `output.type` `"url"` with `*photo.URLOutputRemovedError`
- Build the generator through the injected `imagegen.NewGeneratorFunc`, with the config
  dir for per-model defaults
- `auto-open-images` and `image-opener` configure the presenter

See [photo.md](./photo.md).

### Video

Same pattern with `videoConfig.json` + `video.Configurations.SetupPrompts()`; `-img` names the
input image, which no config key holds.

See `VIDEO.md`.

## Setup wizard and config file editing

`clai setup` is the primary user interface to edit all of these files.

It uses globbing under the config dir to find relevant files and offers actions:

- reconfigure via structured prompts
- open in `$EDITOR`
- delete
- paste or create MCP server definitions

See `SETUP.md`.

### String encoding in edited values

Values edited through the string-field editor (`$EDITOR`) are stored as plain
JSON strings: `json.Marshal` performs the only escaping. Earlier editors (up to
commit `696b522`) escaped newlines and tabs before marshaling, so their values
carry literal `\n` and `\t` characters.

Corrupted profile prompts are cleaned up on load by
`utils.RehydrateEscapedConfigString`, both in `text.loadProfile` and in the
`clai profiles` listing. The guard only fires when the value holds no real
newline and no real tab, so a hand-written prompt that quotes `\n` or `\t` as
text is never changed. The shell context template uses the unconditional
`utils.UnescapeConfigString` instead (architecture/shell-context.md, "Newline
encoding").

The editor mirrors the loader on read: the shell context `template` is opened
through the unconditional unescape, every other string field through the
guarded one. An open-and-save therefore never changes a value the loader would
have left alone.

## Implementation index

If you need to follow configuration in code, start here:

- `internal/flags.go`
  - CLI flags → internal struct
  - applies overrides into mode configs
- `internal/text/setup_querier.go`
- `internal/setup/config_lifecycle.go`
  - command dispatch
  - text setup (`setupTextQuerierWithConf`) and special cases (`-dre`)
- `internal/utils/config.go` + `internal/utils/json.go`
  - `LoadConfigFromFile`, `CreateFile`, etc.
- `internal/text/conf.go`
  - text defaults, initial chat setup, reply/glob integration
- `internal/<domain>/create_querier.go`
  - model name → vendor querier routing

## Common debugging tips

Every feature-scoped debug switch follows one scheme, resolved in
`internal/debugflags`: plain `DEBUG=1` enables all of the switches below,
`DEBUG_<SUBSYSTEM>=1` enables one.

| Env var | Effect |
|---|---|
| `DEBUG=1` | Global; enables every subsystem below plus config snapshots during setup |
| `DEBUG_CHAT=1` | `[DEBUG_CHAT]` trace lines in chat and text flows |
| `DEBUG_DIRSCOPE=1` | `[DEBUG_DIRSCOPE]` binding/history/search internals |
| `DEBUG_LOOKBACK=1` | Lookback setup notices |
| `DEBUG_SKILLS=1` | Skill discovery and activation logging |
| `DEBUG_PROFILES=1` | Tooling glob selection during setup |
| `DEBUG_CALL=1` | Tool call payloads |
| `DEBUG_MCP_TOOL=1` | MCP tool request/response details |
| `DEBUG_TOOLS_REGISTRY_SET=1` | Tool registry set operations |
| `DEBUG_TEXT_QUERIER=1` | Querier setup internals |
| `DEBUG_COST_MANAGER=1` | Cost manager internals plus the normally-silent price-fetch and enrichment-failure traces |
| `DEBUG_STOPLOSS=1` | Stoploss budget decisions |
| `DEBUG_SUMMARY=1` | `[DEBUG_SUMMARY]` in-flight conversation summary launch, apply, failure and abandon lines (failures are otherwise silent) |
| `DEBUG_CPU=1` | CPU profiling to `cpu_profile.prof` |
| `DEBUG_REPLY_MODE=1` | Chat save-path diagnostics |
| `DEBUG_VERBOSE=1` | Additional verbose request diagnostics |
| `DEBUG_CLAUDIFIED_MSGS=1` | Anthropic message transformation diagnostics |

`CLAI_SUMMARIZER=off` disables the conversation summarizer for the process (see `summaries.md`). `DEBUG_OUTPUT_FILE` selects a debug trace file. Per-vendor stream debug uses `<VENDOR>_DEBUG` or `DEBUG_<VENDOR>` env vars
(e.g. `OPENAI_DEBUG`, `DEBUG_MISTRAL`, `OLLAMA_DEBUG`), also activated by
plain `DEBUG=1`.

Most “why isn’t my flag working?” issues are precedence/cascade issues; trace:
  1. mode config loaded
  2. early flag overrides
  3. profile overrides
  4. tool selection
  5. late overrides
  6. initial chat construction

## MCP server configs

One JSON file per server under `<clai-config>/mcpServers/`, unmarshalled into
`pkg/text/models.McpServer`; the file's base name becomes the server name. The fields, their
defaults, and the behaviour each selects are owned by **[mcp.md](./mcp.md)** rather than duplicated
here. In outline: exactly one of `command` and `url` selects the transport; `startup` chooses lazy or
eager connection; `timeout_seconds`, `connect_timeout_seconds` and `auth_timeout_seconds` are the
three bounds, and the last applies to a local server's prompt just as much as to a remote one's;
`auth` configures credential sources for an endpoint; `env`/`envfile` supply the server's
environment; and `optional` lets a profile's server fail to start without ending the run.

The tool-schema cache these configs are keyed into lives under the **cache** directory, not the
config directory: `<clai-cache>/mcpSchemas/`.
