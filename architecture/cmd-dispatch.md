# Command Dispatch and Flag System Architecture

clai's dispatch is built on `go_away_boilerplate/pkg/cmd`: a command map, an
arity-aware argument scanner, optional `Subcommander` nesting, and a built-in
shell-completion engine. clai contributes one generic adapter type
(package `internal` at the internal root) plus a scope table of per-command flag groups; each
command is defined in its domain package and wired in `internal/cli`.

## Entry flow

```text
internal/cli:Run(args)
  → scanFormat: -json found where command flags are parsed (output.md)
  → compose: levels, Presenter, diagnostic buffer, Reporter, the run's Env
  → DispatchMonitor.Monitor: signals cancel the run and are reported
  → firstRunManPage when Deps.ManPage is set and the run qualifies (manpage.md)
  → DispatchMonitor.Dispatch → cmd.RunSilent(ctx, ["clai", args...], cmds)
    → arity-aware scan finds the command token (flags may precede it)
    → the command's own flagset parses the remaining args
    → Subcommander descent: first positional matching a subcommand key
      selects it; each level parses its own flagset
    → leaf.Setup(ctx) → leaf.Run(ctx)      # parents of an executed sub never run
  → presentOutcome: help on stdout, the terminal error once on stderr,
    the usage after a dispatch failure; then the buffer's Finish
```

A dispatch failure is any error `cmd.IsCommandFailure` rejects: a failed
`Setup` or `Run` of a dispatched command, the built-in `completion`
command's included, prints only the error.

`cmd.RunSilent` returns what upstream `cmd.Run` would print, so clai alone
decides where it goes (see [output.md](./output.md)). The cancel func rides
the ctx (`utils.ContextCancelKey`) so nested tool calls can stop the run.

`Run` rewrites one special first-argument flag before dispatch:
`--version` (and its single-dash spelling, which Go flag syntax treats
alike) becomes the `version` command, so `clai --version` and
`clai version` are one path (see [version.md](./version.md)). The rewrite is
first-argument only: a `--version` typed elsewhere is still an undefined
flag at that level.

## The command map (`internal/cli`) and command homes

`internal/cli` is the composition root: `Commands()` builds the
`map[string]cmd.Command` with the keys `query|q`, `chat|c`, `photo|p`,
`video|v`, `audio|a`, `decide|d`, `setup|s`, `version`, `replay|re`, `dir-replay|dre`,
`tools|t`, `mcp`, `config`, `profiles`, `confdir`, `cloud`. Loop mode is not a
command: it is the `-l`/`-loop` flag of `query` (see
[query.md](./query.md#loop-mode)). `setup|s`, `profiles` and `confdir` are
hidden aliases (see [Compatibility: hidden spellings](#compatibility-hidden-spellings)).
The `completion` command and the hidden `__complete` protocol are
auto-registered by
the upstream dispatcher. `Run` adds the `help` command (`withHelp`, not in
`Commands`, since it lists them) and its own `man` command (`withManCommand`,
see [manpage.md](./manpage.md)): `clai help`, `clai -h` and `clai --help`
print the full usage and exit 0, and `clai help <command>` is that
command's `-h`, which prints its Help() text with examples, flags and
subcommands (see [help.md](./help.md)).

Each command lives in its domain package and exposes a
`Command(deps) *internal.Command` constructor:

| Command | Package |
|---|---|
| query (plain and `-l` loop mode) | `internal/text` |
| chat, replay, dre | `internal/chat` |
| photo / video / audio | `internal/photo` / `video` / `audio` |
| decide | `internal/decision/decidecmd` — stateless: it reads the config dir through `utils.GetClaiConfigDir`, never runs `ConfigRunPrep`, and never builds a querier; `CheckArgs` exits 2 on a bad flag or a missing questions file (see [decide.md](./decide.md)) |
| setup | `internal/setup` |
| config (`edit`, `list`, `schema`, `validate`, `publish`, `trust`, `install`, `update`, `dir`) | `internal/cli` — it composes `setup`, `confdir`, the schema corpus, the profile schema, the validator, the Hub publisher and the profile-only verbs |
| tools / profiles | `internal/tools` / `internal/profiles` |
| mcp | `internal/tools/mcp` — `mcp auth <server>` runs the OAuth flow for one server and writes its token store entry; no model call, spends nothing |
| version / confdir | `internal/version` / `internal/confdir` |
| cloud | `internal/cloud/cloudcmd` — login, logout, whoami, status, diff, pull, commit, resolve, log; nothing syncs unless one of these runs. A command that needs a decision exits 4 through `Deps.SetExit` (see [cloud.md](./cloud.md)) |

Every factory lives in its domain package: `text.SetupQuerier`/
`text.CreateQuerier` (query composition), photo's run on the injected
`imagegen.NewGeneratorFunc`, `video.CreateQuerier`, and audio's transcribe setup + `audio_transcribe`
tool-bridge init. `cli.Deps` carries the three collaborators a test must be able to refuse:
`NewSummarizer`, `ForeignCache` and `NewImageGenerator` (`route.NewGenerator` in
`DefaultDeps`). It also carries `DecisionRoutes`, decide's vendor families
(`internal/decision/route.Routes()` in `DefaultDeps`); `Commands` hands them to
`decide` and, through `QueryCommandDeps.DelegateQuestions`, to the deprecated
`query -rf` delegation for `jev-*` models. `decide` completes `-img` and its
questions file as files (`MediaFlagValues`, `decidecmd.CompleteArgs`) and
nothing after it. `Commands` hands `NewImageGenerator` to `query` (in plain and loop mode, behind `generate_image`)
and to `photo`, together with photo's collector (`imageinput.New()`), presenter
(`present.New`), opener (`present.NewCommandOpener`) and previous image
(`photo.PreviousQueryImage`). This works because the vendor-shared surface of each
domain sits **below** the vendors — `pkg/text/models` for text,
`internal/imagegen` for images, `video/generic` and `audio/generic` for the
rest (types, prompt setup, transcript parsing) — so vendors never import
a domain root package. `setup.ConfigRunPrep` (theme + united config
migration) and the old-config migrations live in `internal/setup`, which
imports the domain packages and is therefore injected into their commands
from `internal/cli`. Package `internal` at the root is the shared leaf every
subpackage depends on — organizational machinery only: the
`internal.Command` adapter holding

- `Register` — composes the flag groups the command owns onto its memoized
  flagset,
- `OnSetup` — command-specific setup (config load, querier construction),
- `OnRun` — optional custom run; the default runs `querier.Query` and fires
  the completion bell,
- `CheckArgs` — optional: `cli.Run` hands it the arguments after the
  command's name, when that name is the first argument, before `cmd.Run`
  dispatches; an error is printed alone and exits 1, or with the status an
  `internal.ExitCoder` in it asks for (`internal.ExitCodeOf`). `cloud` uses it so
  an unknown subcommand or a bad flag names that subcommand's usage
  rather than the whole one; `decide` uses it to exit 2 before anything is sent,
- `Subs` — the `Subcommander` tree wiring; subs share their parent's values
  by closing over the same flag structs,
- `CompleteFlagValueFn`/`CompleteArgsFn` — optional completion hooks; the
  engine reads them off the deepest resolved command, so a sub owning value
  flags carries the hooks too.

Package `internal` imports only `utils`, `models`, `quantity` and upstream
`pkg/cmd`; it must never import a domain package.

## Flag scoping

Flags are alias-aware `flag.Value` primitives
(`StringFlag`/`BoolFlag`/`IntFlag` in `internal/flags.go`): a short and
long alias register against the same value ("last one parsed wins", no
mutual-exclusion machinery), each value carries its own default, and
`Explicit()`/`Changed()` drive the override cascades — `Changed()`
preserves the historic flag-equal-to-its-default-is-ignored semantics.
Every `IntFlag` also accepts a scaled spelling: SI prefixes (`300k`,
`1.5M`), IEC binary prefixes (`2Mi`) and scientific exponents (`3e5`) are
parsed exactly into an `int` by `internal/quantity` (no float rounding),
and `IntFlag.Register` appends the notation to each description, so the
help text teaches it.
Cross-command groups (`RawFlag`, `ReplyStdinFlags`, `NonInteractiveFlag`,
`AgentTextFlags`, `QueryTextFlags`, composed as `TextFlags` for
`text.SetupQuerier`) live in package `internal`. Photo and video share the
parameterized `MediaFlags` group (`MediaFlagSpec` names the medium's flags
and dir default; `Apply(MediaConfig)` runs the shared override cascade).
`video.Flags` embeds it and adds video's `-img`; `photo.Flags` embeds it and
adds photo's own `-img` and `-open`; audio owns its own `Flags` struct. A
repeatable flag such as `-img` is a `StringsFlag`, which keeps every value in
flag order. Each
command constructs its flag structs in `Command(deps)` and its closures
capture them — there is no central flag bag. Groups compose per command:

| Group | Flags | Commands |
|---|---|---|
| raw | `-r/-raw` | query (plain and loop mode), chat (+ subs except help), photo, video, audio, replay, dre |
| reply/stdin | `-re/-reply`, `-I/-replace`, `-i` | query (plain and loop mode), photo, video |
| agent text | `-cm`, `-t`, `-cmd-ban`, `-lb`, `-mt`, `-mtc`, `-max-tool-calls-after-handover`, `-g`, `-p`, `-prp`, `-n` (+ long forms) | query (plain and loop mode) |
| media tools | `-am`, `-af`, `-voices`, `-pm` (+ long forms) — configure the media tools an agent run may call (`-voices` names the people `audio_transcribe` names, `-pm` is the model behind `generate_image`) | query (plain and loop mode), chat continue |
| chat | `-r`, `-n`, `-p` (+ long forms) | chat (+ subs) |
| query text | `-dre`, `-s`, `-rf`, `-asc`, `-summarize`, `-sm`, `-qs`, `-img`, `-open` (+ long forms) | query (plain and loop mode) |
| loop | `-l/-loop` mode switch; `-mi/-max-iterations` iteration bound and `-check` verification gate (both require `-l`) | query |
| summarize | positional `<window>`; `-force`, `-y`, `-workers`, `-sm` (+ long forms) — `SummarizeFlags`, registered on the sub only | chat **summarize** (sub-level) |
| photo | `-pm`, `-pd`, `-pp`, `-img`, `-open` (+ long forms) | photo |
| video | `-vm`, `-vd`, `-vp`, `-img` (+ long forms) | video |
| audio | `-am`, `-af`, `-voices`, `-parallelism` (+ `-r`) | audio **transcribe** (sub-level) |
| decide | `-dm/-decision-model`, `-img/-image` (repeatable) — `decidecmd.Flags` | decide |
| voices | `add`: `-from`, `-to`, `-name`; `list`: `-json` — read among and after the positionals by the verbs themselves | audio voices **add**, **list** (sub-level) |
| non-interactive | `-n/-non-interactive` | setup, tools, profiles, chat (+ subs), query (in agent text) |

Each nesting level is an independent flag namespace, but **placement is a
convenience, not a rule**: a flag written at the wrong level of the resolved
path is forwarded to the level that defines it, so these are equivalent:

```bash
clai -parallelism 2 -af text a t f.wav
clai a -parallelism 2 t -af text f.wav
clai a t -parallelism 2 -af text f.wav
```

Per-command `-h` prints a flagset-derived flag list; there are no
hand-maintained flag tables. Help still shows each flag where it is
*defined* — that is what the command reads — so a flag absent from
`clai c -h` is one chat does not use, not one it refuses to parse.

Prompt text whose first word starts with `-` is parsed as a flag (accepted
regression R-b). The escape is the stdlib `--` separator, documented in the
dispatcher usage and in `clai q -h`:

```bash
clai q -- -why does this fail
```

**Flag forwarding (upstream).** `pkg/cmd` resolves a flag to the level that
defines it rather than to the level it was typed at:

- the pre-dispatch scan's value-taking union covers **every** flagset, not
  just top-level ones, so a deep value flag consumes its value instead of
  letting that value be read as the command name;
- while parsing a level, a flag it does not define is moved to an
  already-resolved ancestor (set directly) or held pending for a
  descendant, then injected into that level's args before it parses.
  Injection goes *before* the level's own tokens, so an explicit value at
  the owning level still wins;
- forwarding never loosens validation — the owning flagset parses the
  value, so `-af nonsense` fails exactly as it does at its own level.

**Misplaced-flag hints.** What remains an error is a flag whose owner is
**not on the resolved path** — it would configure a command this run never
reaches, and silently accepting it is the defect the hint exists for:

```text
$ clai -parallelism 2 q hello
flag provided but not defined here: -parallelism
Hint: '-parallelism' belongs to 'audio transcribe' — place it there, after
that command.
```

The owner map (`flagOwners`) walks every registered flagset and its
`Subcommander` descendants, on the error path only.

A flag name may live at several levels: `-am`/`-af` are `query` flags (they
configure the `audio_transcribe` tool an agent run may call) **and**
`audio transcribe` flags (they configure that command's own run), so the
hint lists every owner. On one path the shallowest owner takes the flag.

## Subcommander trees

- `config` → `edit`, `list`, `schema`, `validate`, `publish`, `trust`,
  `install`, `update`, `dir`. `edit` is today's setup wizard (macro stages
  stay positionals); `list [kind]` prints one line per file; `schema [kind]`
  prints the kind versions or one document; `validate <kind> <target>
  [-json]` prints one finding per line and exits 0/1/2; `publish [kind]
  [name] [mode]` is the one Hub publisher; `trust`, `install` and `update`
  exist only for kind `profile`; `dir [subpath]` is the side-effect-free
  config-dir lookup. An unknown verb prints it with the synopsis and exits 2.
- `chat` → `continue|c`, `delete|d`, `list|l`, `dir`, `dirv2`,
  `summarize|s`, `help|h`.
  Subcommands share the tree's flag values (parent and subs register
  subsets of one shared `ChatFlags`), so `clai chat -r list` and
  `clai chat list -r` both work. `list`/`dir`/`dirv2`/
  `help` are structurally read-only (`utils.NoCreateConfig`). `summarize`
  registers the `SummarizeFlags` group on its own level and has a
  dedicated setup (`summarizeSetup`) that parses the positional window and builds the
  injected summarizer; no other verb touches a model. Unmatched
  positionals stay with the parent and reach `chat.New` unchanged.
- `audio` → `transcribe|t`, `voices|v` (→ `add|a`, `list|l`),
  `calibrate|c`, `help|h`; the parent errors with the namespace help when
  the verb is missing or unknown. `transcribe` takes a file and nothing
  else (`-` reads stdin): `clai audio transcribe voices` transcribes a file
  named `voices`. With no file it prints its help, the text of
  `clai audio transcribe -h`, and the missing-file error on stderr and exits
  1. `voices` is the voice library's command (`voicescmd.Command`, see
  [audio.md](./audio.md#known-voices)); with no verb, or an unknown one, it
  prints its synopsis and exits 2. A `-json` written after the `voices`
  verb, and `add`'s `-from`/`-to`/`-name` after `<wav>`, are read by the
  verbs themselves, so no misplaced-flag hint is printed for them. A
  `-from`, `-to` or `-name` before the file on `audio transcribe` is not a
  transcribe flag: it fails with `failed to parse flagset: flag provided
  but not defined: <flag>` and a hint naming `audio voices add`.
- `tools` → `list`; the parent defaults to listing and treats a positional
  as a tool-detail lookup.
- `profiles` is hidden; bare `profiles` rebuilds `config list profile`, and
  each of its subcommands re-enters the config verb that documents it
  (`validate` → `config validate profile`, `schema` → `config schema
  profile`, `trust`/`install`/`update`/`publish` → their `config <verb>
  profile` form). `skills publish` re-enters `config publish skill`.

## Config prep and sentinels

`setup.ConfigRunPrep` (config dir + theme + united config migration),
injected from `internal/cli`, runs only in config-touching commands: query
(plain and loop mode), chat (continue/delete/summarize), photo, video,
audio(transcribe), setup.

`config edit` is the setup wizard, so it runs the same prep. `config list`,
`config schema`, `config dir` and the hidden `confdir` alias touch no config.
Commands that render content without reading a mode config call
`internal.PrepTheme` instead (config dir + theme, no migration): `replay`,
`dir-replay` and the read-only chat subs (`list`, `dir`, `dirv2`, `help`).
They need the theme for role colors and the completion bell, while the
migration pass would be a no-op under `utils.NoCreateConfig` — and
`clai -r chat dirv2` runs on shell-prompt hot paths. `completion`,
`__complete` and `version` touch no config at all. `decide` loads only
`decisionConfig.json` and the vendor config of the model it asks, and never
runs the prep, because the prep migrates chat state ([decide.md](./decide.md)). `cloud`
reads the config dir directly and never runs the migration.

## Compatibility: hidden spellings

A pre-existing spelling stays callable and keeps its entry in the dispatch
map, so a flag written before it still reaches it, but `Hidden() bool` keeps
it out of `clai help`, completion and every synopsis. Two wrappers live in
`internal/cli/config.go`:

- `hiddenAlias` (`newHiddenAlias`, and `newVerbAlias` for one subcommand)
  keeps the wrapped command's flagset, setup and subcommands so every flag
  parses, then on Run rebuilds the documented argument vector, forwards the
  flags it was given, and re-enters dispatch through the run's own command
  table and presenter, so the alias keeps that run's streams, its `-json`
  format and its diagnostic levels, and the canonical run resolves the exit
  status. The hook is `commands`' `rerun`, which the composition root sets;
  `Commands` borrows a table of its own and re-enters `Run` instead. It
  carries `setup|s` (→ `config edit`, keeping `-n` and the macro
  positionals), `confdir` (→ `config dir`), `profiles` (bare → `config list
  profile`, and every subcommand onto its `config` verb) and `skills
  publish` (→ `config publish skill`).
- `hiddenCommand` keeps a command's own dispatch and only hides it:
  `cloud publish` keeps its selector wizard, while `config publish` is the
  spelling every hint names.

The settings store keeps the `config` store token internally; `clai cloud`
accepts `settings`, and prints it (see [cloud.md](./cloud.md)).

Clean exits use sentinels honored by `cmd.Run` via `errors.Is`:
`cmd.ErrUserInitiatedExit` (new code) and `table.ErrUserInitiatedExit`
(TUI-originated) both yield a silent exit 0. Commands that finish normally
return nil.

## Completion

The engine lives upstream (`pkg/cmd/completion.go`): command/subcommand/flag
name suggestions derive from the registered map and flagsets, and the
`__complete` protocol (`value\tkind` lines, kinds `plain|file|dir`) plus the
bash/zsh scripts are generic. clai plugs in value sources via hooks in
`internal/completion.go` (`CompletionSources`; the tool-name lookup
is injected by the command packages, since package `internal` must not import the
tool registry):

- `-cm` and `-sm` → model history, `-p` → profiles (query and every chat sub),
  `-asc` → shell contexts, `-t` → tool names (comma-split, from
  `tools.Names`), `-prp` → file kind;
- `-pd`/`-vd` → dir kind (photo/video);
- prompt commands suppress positional completion once prompt text begins;
- `tools` completes tool names for its detail positional.

Data loads lazily inside the hook call (memoized per process);
`tools.Init()` runs only when a tool-value hook fires.

## Key files

| File | Purpose |
|------|---------|
| `internal/cli/cli.go` | `Deps`, `Commands()` and `Run()`/`RunProfiled()` — the composition root wiring deps into each domain package's `Command()` |
| `main.go` | the process entry: `DefaultDeps()` plus `ManPage = cli.FirstRunManPage()`, then `cli.RunProfiled` |
| `internal/` (root package) | `internal.Command` adapter, flag primitives + shared groups, `PrepTheme`, completion data loaders + hooks |
| `internal/quantity/` | scaled int parsing (`300k`, `1.5M`, `2Mi`, `3e5`) shared by every `IntFlag`; imports nothing |
| `internal/<domain>/cmd.go` | each command's definition (help text, flag groups, setup/run) |
| `internal/text/setup_querier.go` | `text.SetupQuerier`: config load, cascades, glob/tool/skill/lookback setup |
| `internal/setup/config_lifecycle.go` | `setup.ConfigRunPrep`, united config migration |
| `internal/<domain>/create_querier.go` | each domain's model → vendor routing factory |
| `internal/<domain>/generic/` | the domain's vendor-shared surface (types, parsing, saving) — below the vendors |
| `go_away_boilerplate/pkg/cmd` | dispatcher, scanner, `Subcommander`, completion engine |
