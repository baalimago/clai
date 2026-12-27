package internal

import (
	"errors"
	"flag"
	"slices"
	"strconv"
	"strings"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/quantity"
	"github.com/baalimago/clai/internal/utils"
)

// StringFlag, BoolFlag and IntFlag are alias-aware flag values: one value
// backs both a short and a long name (last one parsed wins), explicit-set
// is tracked, and each value carries its own default so override cascades
// can ask Changed() locally instead of comparing against a global defaults
// bag. Flags equal to their default are treated as unset by Changed() —
// the historical override semantics, preserved deliberately.
type StringFlag struct {
	val string
	def string
	set bool
	// fromStorage marks a value the program re-established from stored state
	// (a chat's stamp) rather than one the caller passed or the config set.
	fromStorage bool
}

// NewStringFlag returns a string flag whose zero reading is def.
func NewStringFlag(def string) StringFlag {
	return StringFlag{val: def, def: def}
}

func (f *StringFlag) String() string { return f.val }

func (f *StringFlag) Set(v string) error {
	f.val = v
	f.set = true
	f.fromStorage = false
	return nil
}

// SetStored re-establishes a value the run recovered from stored state (a
// chat's profile stamp), not one the caller passed. It reads as the flag's
// value to every cascade, so the setting it names still applies, but
// CallerSet is false: a profile the run inferred must not outrank what the
// caller or the chat explicitly stated.
func (f *StringFlag) SetStored(v string) {
	f.val = v
	f.fromStorage = true
}

// CallerSet reports whether the value was passed on the command line rather
// than recovered from stored state by SetStored.
func (f *StringFlag) CallerSet() bool { return f.set && !f.fromStorage }

// Register binds the flag onto fs under every given name.
func (f *StringFlag) Register(fs *flag.FlagSet, desc string, names ...string) {
	for _, name := range names {
		fs.Var(f, name, desc)
	}
}

// Value returns the current value (the default until parsed).
func (f *StringFlag) Value() string { return f.val }

// Explicit reports whether the flag was passed on the command line.
func (f *StringFlag) Explicit() bool { return f.set }

// Changed reports whether the value differs from the flag's default.
func (f *StringFlag) Changed() bool { return f.val != f.def }

type BoolFlag struct {
	val bool
	def bool
	set bool
}

func (f *BoolFlag) String() string { return strconv.FormatBool(f.val) }

func (f *BoolFlag) Set(v string) error {
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return err
	}
	f.val = parsed
	f.set = true
	return nil
}

// IsBoolFlag marks the flag bool-arity for stdlib flag and the upstream
// command scanner's arity union.
func (f *BoolFlag) IsBoolFlag() bool { return true }

func (f *BoolFlag) Register(fs *flag.FlagSet, desc string, names ...string) {
	for _, name := range names {
		fs.Var(f, name, desc)
	}
}

func (f *BoolFlag) Value() bool    { return f.val }
func (f *BoolFlag) Explicit() bool { return f.set }
func (f *BoolFlag) Changed() bool  { return f.val != f.def }

// IntFlag is an alias-aware int value. The value may be written with a scale
// ("300k", "1.5M", "2Mi", "3e5"); the notation is documented by
// intFlagScaleHint and parsed by internal/quantity.
type IntFlag struct {
	val int
	def int
	set bool
}

// NewIntFlag returns an int flag whose zero reading is def.
func NewIntFlag(def int) IntFlag {
	return IntFlag{val: def, def: def}
}

func (f *IntFlag) String() string { return strconv.Itoa(f.val) }

func (f *IntFlag) Set(v string) error {
	parsed, err := quantity.Parse(v)
	if err != nil {
		return err
	}
	f.val = parsed.Int()
	f.set = true
	return nil
}

// intFlagScaleHint is appended to every int flag description, so the accepted
// notation is documented wherever an int flag is offered.
const intFlagScaleHint = " Accepts scaled values: 300k, 1.5M, 3e5 (Ki/Mi/Gi/Ti are 1024-based)."

func (f *IntFlag) Register(fs *flag.FlagSet, desc string, names ...string) {
	for _, name := range names {
		fs.Var(f, name, desc+intFlagScaleHint)
	}
}

func (f *IntFlag) Value() int     { return f.val }
func (f *IntFlag) Explicit() bool { return f.set }
func (f *IntFlag) Changed() bool  { return f.val != f.def }

// StringsFlag is a repeatable string flag: every value is kept, in flag order,
// and every registered name appends to the same list.
type StringsFlag struct {
	vals []string
}

func (f *StringsFlag) String() string { return strings.Join(f.vals, ",") }

func (f *StringsFlag) Set(v string) error {
	f.vals = append(f.vals, v)
	return nil
}

func (f *StringsFlag) Register(fs *flag.FlagSet, desc string, names ...string) {
	for _, name := range names {
		fs.Var(f, name, desc)
	}
}

// Value returns a copy of the values in flag order; nil when the flag was not passed.
func (f *StringsFlag) Value() []string { return slices.Clone(f.vals) }

// RawFlag is the "common" group: raw output for every command that prints
// querier or conversation content.
type RawFlag struct {
	BoolFlag
	// Desc replaces the flag's description for a command whose raw output
	// is not rendered text, such as JSON.
	Desc string
}

func (g *RawFlag) Register(fs *flag.FlagSet) {
	desc := g.Desc
	if desc == "" {
		desc = "Set to true to print raw output (don't attempt to use 'glow')."
	}
	g.BoolFlag.Register(fs, desc, "r", "raw")
}

// NonInteractiveFlag disables the interactive-macro fallback.
type NonInteractiveFlag struct {
	BoolFlag
}

func (g *NonInteractiveFlag) Register(fs *flag.FlagSet) {
	g.BoolFlag.Register(fs, "Disable interactive stdin fallback after macro inputs; instead auto-exit with trailing quits.", "n", "non-interactive")
}

// ReplyStdinFlags holds the reply + stdin-substitution flags shared by the
// text, photo and video commands.
type ReplyStdinFlags struct {
	Reply         BoolFlag
	StdinReplace  StringFlag
	ExpectReplace BoolFlag
}

// NewReplyStdinFlags seeds the group's defaults ('{}' stdin placeholder).
func NewReplyStdinFlags() ReplyStdinFlags {
	return ReplyStdinFlags{StdinReplace: NewStringFlag("{}")}
}

func (g *ReplyStdinFlags) Register(fs *flag.FlagSet) {
	g.Reply.Register(fs, "Set to true to reply to the previous query, meaning that it will be used as context for your next query.", "re", "reply")
	g.StdinReplace.Register(fs, "Set the string to replace with stdin; implies -i. (flag syntax borrowed from xargs)", "I", "replace")
	g.ExpectReplace.Register(fs, "Set to true to replace '{}' with stdin. This is overwritten by -I and -replace. (flag syntax borrowed from xargs)", "i")
}

// MediaFlagSpec parameterizes one medium's flag surface: photo and video
// differ only in these names, descriptions and the output-dir default.
type MediaFlagSpec struct {
	ModelNames  []string
	ModelDesc   string
	DirNames    []string
	DirDesc     string
	DirDefault  string
	PrefixNames []string
	PrefixDesc  string
}

// MediaFlags is the flag surface shared by the media commands: raw output,
// the reply/stdin group and the model/dir/prefix triple.
type MediaFlags struct {
	Raw        RawFlag
	ReplyStdin ReplyStdinFlags
	Model      StringFlag
	Dir        StringFlag
	Prefix     StringFlag

	spec MediaFlagSpec
}

// NewMediaFlags seeds a medium's defaults: its output dir, the 'clai' file
// prefix and the group's '{}' stdin placeholder.
func NewMediaFlags(spec MediaFlagSpec) MediaFlags {
	return MediaFlags{
		ReplyStdin: NewReplyStdinFlags(),
		Dir:        NewStringFlag(spec.DirDefault),
		Prefix:     NewStringFlag("clai"),
		spec:       spec,
	}
}

func (f *MediaFlags) Register(fs *flag.FlagSet) {
	f.Raw.Register(fs)
	f.ReplyStdin.Register(fs)
	f.Model.Register(fs, f.spec.ModelDesc, f.spec.ModelNames...)
	f.Dir.Register(fs, f.spec.DirDesc, f.spec.DirNames...)
	f.Prefix.Register(fs, f.spec.PrefixDesc, f.spec.PrefixNames...)
}

// MediaConfig points at the configuration fields a media command's flags
// override; the photo and video configurations share this shape.
type MediaConfig struct {
	Model        *string
	ReplyMode    *bool
	StdinReplace *string
	OutputDir    *string
	OutputPrefix *string
}

// Apply writes the flag values onto the configuration, keeping the
// flags > file > default precedence: -i seeds the placeholder, an explicit
// -I/-replace overrules it, and a flag equal to its default counts as unset.
// The output dir is then a user path: a leading ~ and $VAR expand wherever
// the value came from (see utils.ExpandUserPath).
func (f *MediaFlags) Apply(c MediaConfig) error {
	if f.ReplyStdin.ExpectReplace.Value() {
		*c.StdinReplace = f.ReplyStdin.StdinReplace.Value()
	}
	if f.ReplyStdin.Reply.Changed() {
		*c.ReplyMode = f.ReplyStdin.Reply.Value()
	}
	if f.ReplyStdin.StdinReplace.Changed() {
		*c.StdinReplace = f.ReplyStdin.StdinReplace.Value()
	}
	if f.Model.Changed() {
		*c.Model = f.Model.Value()
	}
	if f.Prefix.Changed() {
		*c.OutputPrefix = f.Prefix.Value()
	}
	if f.Dir.Changed() {
		*c.OutputDir = f.Dir.Value()
	}
	expanded, err := utils.ExpandUserPath(*c.OutputDir)
	if err != nil {
		return diag.Errorf("output dir %q: %w", *c.OutputDir, err)
	}
	*c.OutputDir = expanded
	return nil
}

// MediaToolFlags configures the media tools an agent run may call. The
// media commands own the same flag names one level down for their own
// runs; here they configure the tools, so a normal query (plain or loop mode)
// or chat can pick the model its transcriptions use, and the model behind
// generate_image. Video joins when a tool for it exists — a flag that silently
// does nothing is worse than no flag.
type MediaToolFlags struct {
	AudioModel  StringFlag
	AudioFormat StringFlag
	Voices      StringFlag
	PhotoModel  StringFlag
}

func (g *MediaToolFlags) Register(fs *flag.FlagSet) {
	g.AudioModel.Register(fs, "Set the model, model-aliases verb or remote model list the audio_transcribe tool uses for this run. Overrides audioConfig.json.", "am", "audio-model")
	g.AudioFormat.Register(fs, "Set the transcript format the audio_transcribe tool returns: vtt|srt|text|json. Overrides the tool's own choice.", "af", "audio-format")
	g.Voices.Register(fs, VoicesFlagDesc+" Here it names the people of every audio_transcribe call that names nobody of its own.", "voices")
	g.PhotoModel.Register(fs, "Set the image model the generate_image tool uses for this run. Overrides photoConfig.json.", "pm", "photo-model")
}

// VoicesFlagDesc describes -voices wherever a transcription reads it: clai
// audio transcribe, and the audio_transcribe tool of an agent run.
const VoicesFlagDesc = "The people to name, comma separated: -voices 'Lorentz,Christoph'. Default: everyone in the voice library with a confirmed clip, up to transcribe.max-voices; nobody when that is 0."

// CommaList splits a comma-separated flag value into its items: blanks around
// an item are dropped, and so is an empty item. Nothing left is nil.
func CommaList(value string) []string {
	var items []string
	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// MediaToolSettings are the media-tool values a run resolved from its flags and
// its profile, handed to the domains owning those tools.
type MediaToolSettings struct {
	AudioModel string
	// AudioModels is the ordered list a remote AudioModel resolved to
	AudioModels []string
	AudioFormat string
	// Voices are the people the run's -voices names; nil when it names nobody
	Voices []string
}

// AgentTextFlags is the model/agent group shared by every text-querier
// command (query, chat and chat continue): model selection, tool and limit
// configuration, profiles.
type AgentTextFlags struct {
	ChatModel                 StringFlag
	UseTools                  StringFlag
	CmdBan                    StringFlag
	CmdAllow                  StringFlag
	UseLookback               BoolFlag
	MaxTokens                 IntFlag
	MaxToolCalls              IntFlag
	MaxToolCallsAfterHandover IntFlag
	Glob                      StringFlag
	Profile                   StringFlag
	ProfilePath               StringFlag
	NonInteractive            NonInteractiveFlag
	MediaTools                MediaToolFlags
}

func (g *AgentTextFlags) Register(fs *flag.FlagSet) {
	g.ChatModel.Register(fs, "Set the chat model to use, or a model-aliases verb such as 'strong'.", "cm", "chat-model")
	g.UseTools.Register(fs, "Enable tools. Use '*' for all tools or comma-separated list for specific tools.", "t", "tools")
	g.CmdBan.Register(fs, "Append comma-separated command ban entries for this run (e.g. 'rm,sudo'). Commands matching a ban are refused before they spawn.", "cmd-ban")
	g.CmdAllow.Register(fs, "Lift comma-separated local command ban entries for this run; inherited bans cannot be lifted.", "cmd-allow")
	g.UseLookback.Register(fs, "Enable conversation lookback (recent-conversations memory + search/inspect/read tools).", "lb", "lookback")
	g.MaxTokens.Register(fs, "Set the max context tokens for this run. 0 = unlimited. Overrides stoploss.max-tokens in textConfig.json.", "mt", "max-tokens")
	g.MaxToolCalls.Register(fs, "Set the max tool calls for this run. 0 = unlimited. Overrides max-tool-calls in textConfig.json.", "mtc", "max-tool-calls")
	g.MaxToolCallsAfterHandover.Register(fs, "Set the max tool calls for the post-handover phase of this run. 0 = unlimited. Overrides stoploss.max-tool-calls-after-handover in textConfig.json.", "max-tool-calls-after-handover")
	g.Glob.Register(fs, "Glob files into the query context, e.g. -g '*.go'.", "g", "glob")
	g.Profile.Register(fs, profileFlagDesc, "p", "profile")
	g.ProfilePath.Register(fs, "Set this to the path of a profile file to use, or a remote target: cchub:<handle>/<agent>[@n], gh:<owner>/<repo>[/path][@ref] or an https:// URL (see clai profiles -h).", "prp", "profile-path")
	g.NonInteractive.Register(fs)
	g.MediaTools.Register(fs)
}

const profileFlagDesc = "Set this to the override profile you'd like to use. Configure with 'clai setup' -> 2."

// ChatFlags is the chat tree's group. Every chat subcommand reads stored
// transcripts and runs no model, so the agent group's model, tool and
// limit flags would be inert there. Profile is the exception: continuing a
// chat stamps it onto the conversation, steering later -dre queries.
type ChatFlags struct {
	Raw            RawFlag
	NonInteractive NonInteractiveFlag
	Profile        StringFlag
}

func (g *ChatFlags) Register(fs *flag.FlagSet) {
	g.Raw.Register(fs)
	g.NonInteractive.Register(fs)
	g.Profile.Register(fs, profileFlagDesc, "p", "profile")
}

// SummarizeFlags is the chat summarize surface: regeneration, confirmation,
// concurrency and the summarizer model. The window is the verb's positional
// argument. It registers on the summarize sub only, next to the tree's
// shared -r, -n and -p.
type SummarizeFlags struct {
	Force        BoolFlag
	Yes          BoolFlag
	Workers      IntFlag
	SummaryModel StringFlag
}

// NewSummarizeFlags seeds the worker-pool default.
func NewSummarizeFlags() SummarizeFlags {
	return SummarizeFlags{Workers: NewIntFlag(4)}
}

func (g *SummarizeFlags) Register(fs *flag.FlagSet) {
	g.Force.Register(fs, "Regenerate the title and summary of conversations that already have one.", "force")
	g.Yes.Register(fs, "Skip the confirmation prompt.", "y", "yes")
	g.Workers.Register(fs, "Number of conversations summarized concurrently.", "workers")
	g.SummaryModel.Register(fs, "Set the model the conversation summarizer uses. Overrides summary-model in textConfig.json.", "sm", "summary-model")
}

// QueryTextFlags holds the text-query path flags: reply modes, skills,
// structured responses and prompt shell context — none of which apply to
// chat sessions.
type QueryTextFlags struct {
	DirReply       BoolFlag
	UseSkills      StringFlag
	ResponseFormat StringFlag
	ShellContext   StringFlag
	Summarize      BoolFlag
	SummaryModel   StringFlag
	QuerySummary   BoolFlag
	ReplyOnly      BoolFlag
	Ephemeral      BoolFlag
	Images         StringsFlag
	OpenImages     BoolFlag
}

func (g *QueryTextFlags) Register(fs *flag.FlagSet) {
	g.Images.Register(fs, "Attach an image to the prompt: a path or a glob, '~' allowed. Repeatable.", "img", "image")
	g.OpenImages.Register(fs, "Open each generated image with the image-opener of photoConfig.json. Same as its auto-open-images.", "open")
	g.DirReply.Register(fs, "Set to true to reply to the previous directory-scoped conversation (bound to the current working directory).", "dre", "dir-reply")
	g.UseSkills.Register(fs, "Enable skills. Use '*' to enable or 'none' to disable for the current run.", "s", "skills")
	g.ResponseFormat.Register(fs, "Block streaming and print only the final structured response. Value is the path to a JSON response_format file.", "rf", "response-format")
	g.ShellContext.Register(fs, "Auto-append shell context by name.", "asc", "add-shell-context")
	g.Summarize.Register(fs, "Generate a title and summary for a new conversation alongside the query. Overrides summarize-conversations in textConfig.json.", "summarize")
	g.SummaryModel.Register(fs, "Set the model the conversation summarizer uses. Overrides summary-model in textConfig.json.", "sm", "summary-model")
	g.QuerySummary.Register(fs, "Print a run summary (tokens, cost, tools, subagents) after the answer. Loop runs always print one. Overrides query-summary in textConfig.json.", "qs", "query-summary")
	g.ReplyOnly.Register(fs, "Print only the reply on stdout; tool calls, tool output and reasoning go to stderr, drawn as in a terminal when stderr is one. clai_run workers use it.", "ro", "reply-only")
	g.Ephemeral.Register(fs, "Persist no conversation: no conversation file, previous-query record (-re), directory binding (-dre), reasoning sidecar, chat index entry or stored image. Configuration, caches and tools work as in any query.", "ephemeral")
}

// LoopFlags is the loop-mode surface query carries: -l elevates the query
// into the autonomous iteration loop, and the remaining flags bound and
// verify that loop.
type LoopFlags struct {
	Loop          BoolFlag
	MaxIterations IntFlag
	Check         StringFlag
}

// NewLoopFlags seeds the loop defaults.
func NewLoopFlags() LoopFlags {
	return LoopFlags{MaxIterations: NewIntFlag(10), Check: NewStringFlag("")}
}

func (g *LoopFlags) Register(fs *flag.FlagSet) {
	g.Loop.Register(fs, "Iterate toward the goal until complete_task reports achieved or blocked, or -max-iterations is reached.", "l", "loop")
	g.MaxIterations.Register(fs, "Set the maximum number of loop iterations. 0 = unlimited. Requires -l.", "mi", "max-iterations")
	g.Check.Register(fs, "Set a shell command that must exit 0 before an achieved complete_task call is accepted. Requires -l.", "check")
}

// ErrLoopFlagWithoutMode reports a loop-only flag set without -l; the flag
// would configure no loop.
var ErrLoopFlagWithoutMode = errors.New("requires -l (loop mode)")

// Validate reports the loop-only flag that was set without -l.
func (g *LoopFlags) Validate() error {
	if g.Loop.Value() {
		return nil
	}
	if g.MaxIterations.Explicit() {
		return diag.Errorf("-max-iterations %w", ErrLoopFlagWithoutMode)
	}
	if g.Check.Explicit() {
		return diag.Errorf("-check %w", ErrLoopFlagWithoutMode)
	}
	return nil
}

// TextFlags composes the four text-path groups: the parameter type for
// text.SetupQuerier. Query registers all four; chat registers Raw and
// AgentText, leaving the others zero-valued (behavior-identical to unset).
type TextFlags struct {
	Raw        RawFlag
	ReplyStdin ReplyStdinFlags
	AgentText  AgentTextFlags
	QueryText  QueryTextFlags
	// ContinueChat is the conversation `chat continue` sends its prompt to,
	// continued in place; no flag sets it.
	ContinueChat string
}

// ContinueFlags are the query flags `chat continue <chat> <prompt>` passes on
// to the run that sends the prompt. The chat tree keeps its own -r, -n and
// -p (ChatFlags). -dre is left out, since the chat named is the one
// continued, and so is the repeatable -img. -ephemeral is left out too:
// continuing a conversation in place is saving it.
type ContinueFlags struct {
	text  TextFlags
	names map[string]bool
}

// NewContinueFlags seeds the query flags' defaults.
func NewContinueFlags() ContinueFlags {
	return ContinueFlags{text: NewTextFlags()}
}

var continueLeavesOut = map[string]bool{"dre": true, "dir-reply": true, "img": true, "image": true, "ephemeral": true}

// Register adds each query flag whose name fs does not hold yet.
func (g *ContinueFlags) Register(fs *flag.FlagSet) {
	query := flag.NewFlagSet("query", flag.ContinueOnError)
	g.text.AgentText.Register(query)
	g.text.QueryText.Register(query)
	g.names = map[string]bool{}
	query.VisitAll(func(f *flag.Flag) {
		if continueLeavesOut[f.Name] || fs.Lookup(f.Name) != nil {
			return
		}
		fs.Var(f.Value, f.Name, f.Usage)
		g.names[f.Name] = true
	})
}

// Tokens renders the query flags set on fs as -name=value tokens, for the
// query command to parse again.
func (g *ContinueFlags) Tokens(fs *flag.FlagSet) []string {
	var out []string
	fs.Visit(func(f *flag.Flag) {
		if g.names[f.Name] {
			out = append(out, "-"+f.Name+"="+f.Value.String())
		}
	})
	return out
}

func (g *ContinueFlags) ReplyOnly() bool { return g.text.QueryText.ReplyOnly.Value() }

// NewTextFlags seeds the composed groups' defaults.
func NewTextFlags() TextFlags {
	return TextFlags{ReplyStdin: NewReplyStdinFlags()}
}
