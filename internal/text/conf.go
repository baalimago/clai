package text

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/baalimago/clai/internal/resend"
	"github.com/baalimago/clai/internal/runenv"

	"github.com/baalimago/clai/internal/chat"
	"github.com/baalimago/clai/internal/chatid"
	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/glob"
	"github.com/baalimago/clai/internal/imageinput"
	"github.com/baalimago/clai/internal/modelalias"
	"github.com/baalimago/clai/internal/text/generic"
	"github.com/baalimago/clai/internal/tools"
	"github.com/baalimago/clai/internal/utils"
	pub_models "github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/go_away_boilerplate/pkg/debug"
)

// Configurations used to setup the requirements of text models
type Configurations struct {
	// runCtx carries the run's streams and diagnostics for setup steps that
	// take no context of their own.
	runCtx context.Context `json:"-"`
	Model  string          `json:"model"`
	// ModelAliases maps a verb such as "strong" to the ordered chat models a
	// run tries in its place. A model the table does not name runs as itself,
	// so an unconfigured table changes nothing (architecture/model-aliases.md).
	ModelAliases modelalias.Table `json:"model-aliases"`
	SystemPrompt string           `json:"system-prompt"`
	Raw          bool             `json:"raw"`
	UseTools     bool             `json:"use-tools"`
	UseSkills    bool             `json:"-"`
	// CmdModePrompt is kept only for backwards compatibility with old config files.
	// It is ignored by clai as the `cmd` command has been removed.
	CmdModePrompt string `json:"cmd-mode-prompt"`
	// ToolOutputRuneLimit limits the amount of runes a tool may return
	// before clai truncates the output. Zero means no limit.
	ToolOutputRuneLimit int  `json:"tool-output-rune-limit"`
	SaveReplyAsConv     bool `json:"save-reply-as-prompt"`
	// Ephemeral is -ephemeral (pkg/agent Ephemeral): the run persists no
	// conversation, whatever SaveReplyAsConv or a profile says
	// (architecture/chat.md#ephemeral-queries).
	Ephemeral    bool   `json:"-"`
	ConfigDir    string `json:"-"`
	StdinReplace string `json:"-"`
	Stream       bool   `json:"-"`
	ReplyMode    bool   `json:"-"`
	// DirReplyMode marks a directory-scoped reply (-dre). Unlike a plain -re (which
	// forks a fresh promoted id and must not record), -dre continues the bound
	// conversation in place, so it DOES upsert the directory history (see finalizer).
	DirReplyMode bool `json:"-"`
	// ReplyChatID names the conversation `chat continue` sends its prompt to,
	// continued in place as -dre continues the one the directory binds.
	ReplyChatID string          `json:"-"`
	Glob        string          `json:"-"`
	InitialChat pub_models.Chat `json:"-"`
	UseProfile  string          `json:"-"`
	ProfilePath string          `json:"-"`
	// ProfileFromCaller is set when the profile selection came from the
	// caller's -p/-prp rather than from a chat's stamp or the config, so a
	// continuation persists it over the chat's existing stamp (explicit flag
	// > stored chat value).
	ProfileFromCaller bool `json:"-"`
	// ProfileFetched is set when ProfilePath came from a remote target.
	ProfileFetched bool `json:"-"`
	// ProfileTarget is the remote target ProfilePath was fetched from; a
	// chat run with it is stamped with it as its profile.
	ProfileTarget       string `json:"-"`
	ProfileUseSkillsSet bool   `json:"-"`
	// ProfileSkills are the active profile's skill targets.
	ProfileSkills      []string `json:"-"`
	RequestedToolGlobs []string `json:"-"`
	// explicitAllTools records a '*' entry that setupToolConfig folded into nil globs.
	explicitAllTools bool
	// CmdBan is the per-run command ban list for the freetext command tools
	// (cmd, async_cmd; legacy aliases freetext_command, async_cmd_run).
	// Commands matching an entry are
	// refused before spawn (worklog 2026-08-02-cmd-ban-list). The cascade is
	// textConfig.json, profile cmd-ban and flag -cmd-ban form the local list;
	// -cmd-allow may remove exact local entries for one run before inherited
	// bans are appended. Agent API bans are applied separately.
	CmdBan []string `json:"cmd-ban"`
	// SummarizeConversations launches the in-flight conversation summarizer
	// on a conversation's first persist (worklog
	// 2026-09-09-conversation-summaries, D12).
	SummarizeConversations bool `json:"summarize-conversations"`
	// SummaryModel is the model the conversation summarizer uses; empty means
	// the resolution ladder (D22). The migrate tag surfaces the empty key in
	// upgraded files, so it must never carry omitempty.
	SummaryModel string `json:"summary-model" migrate:"true"`
	// QuerySummary prints a run summary after a plain query; loop runs
	// always print one. The migrate tag surfaces the false default in
	// upgraded files so the opt-in is discoverable.
	QuerySummary bool `json:"query-summary" migrate:"true"`
	// ImageInputs are the -img values in flag order.
	ImageInputs []string `json:"-"`
	// AudioModel is the model the audio_transcribe tool uses for this run: the
	// profile's audio.model, then -am (ApplyProfileOverrides). Empty leaves
	// audioConfig.json in charge (architecture/audio.md).
	AudioModel string `json:"-"`
	// SummaryJoinTimeout bounds the finalizer's wait for the in-flight
	// summary; zero means no wait for a plain query and
	// loopSummaryJoinTimeout inside a loop.
	SummaryJoinTimeout time.Duration `json:"-"`
	// CostWarnf receives the cost manager's and the cost enricher's
	// warnings; nil reports them as diagnostics. A querier whose output is discarded
	// routes them to its own trace (worklog
	// 2026-09-09-conversation-summaries, R2-03).
	CostWarnf func(format string, a ...any) `json:"-"`
	// StepRetry resends a model request that failed before its stream opened.
	// The zero value makes one request: the summarizer has its own model ladder.
	StepRetry resend.Schedule `json:"-"`
	// ErrOut replaces the process stderr for the querier's MCP log sink; nil
	// keeps os.Stderr. A querier that may outlive its caller (the abandoned
	// in-flight summarizer) must never read the global stream (R2-09).
	ErrOut io.Writer `json:"-"`
	// TrustInput is the trusted input reader the composition root threads
	// through setup (the same reader skills.TrustPrompter reads from); the
	// authorization phase's printed-URL fallback reads a pasted
	// authorization code from it rather than the process standard input
	// directly (worklog 2026-10-02-mcp-connection-cost, phase 5). Nil
	// disables the paste fallback for the run.
	TrustInput io.Reader `json:"-"`
	// ShellContext is a context definition name for ASC (auto-append shell context).
	// When non-empty, clai will load <configDir>/shellContexts/<name>.json and insert
	// the rendered template block into the system prompt instead of the user prompt.
	ShellContext string `json:"-"`
	// PostProccessedPrompt which has had it\'s strings replaced etc
	PostProccessedPrompt string `json:"-"`

	// These are to allow tools to be injected via public package.
	Tools      []pub_models.LLMTool   `json:"-"`
	McpServers []pub_models.McpServer `json:"-"`
	// SkipAmbientMcpServers skips discovery of <configDir>/mcpServers/*.json;
	// servers passed in McpServers still start and keep their explicit or
	// ambient posture (worklog 2026-09-09-conversation-summaries, D18).
	SkipAmbientMcpServers bool `json:"-"`
	// BaseTools is the catalog a skill may enable tools from. It makes
	// nothing callable: a model's call resolves through Offered alone.
	BaseTools map[string]pub_models.LLMTool `json:"-"`
	// Offered is what setup has offered the model.
	Offered      *tools.Offered `json:"-"`
	MaxToolCalls *int           `json:"max-tool-calls,omitempty"`
	// Stoploss is the token stoploss policy for the run. Nil or
	// MaxTokens <= 0 disables the stoploss (no handover injection).
	Stoploss *Stoploss `json:"stoploss,omitempty"`

	// AgentSettings carries agent-only runtime settings (slog logger, level,
	// rune cap, recorder hooks) from pkg/agent into the querier. json:"-"
	// keeps it out of textConfig.json and the presence-based config merge
	// (worklog 2026-08-15-agent-slog-output, D7).
	AgentSettings *AgentSettings `json:"-"`

	// Out writer. Normally stdout, but may also be a file when invoked as a package
	Out io.Writer `json:"-"`

	// ImageTurn is the turn's image wiring; nil means the default for ConfigDir.
	ImageTurn *ImageTurn `json:"-"`

	// ResponseFormat configures structured output (json_object, json_schema).
	// When nil, no response_format is sent (defaults to text).
	ResponseFormat   *pub_models.ResponseFormat `json:"-"`
	SkillsDescriptor string                     `json:"-"`
	SkillLoader      SkillLoader                `json:"-"`

	// UseLookback gates the opt-in conversation lookback: the recent-conversations
	// descriptor plus the search/inspect/read tools. Resolved as
	// CLI (-lb/-lookback boolean) > profile (use_lookback) > default (false), and is only
	// effectively true when the CWD binding has recorded history.
	UseLookback bool `json:"use_lookback"`
	// LookbackDescriptor is the dir-scoped recent-conversations block injected into
	// the system prompt when the lookback is active.
	LookbackDescriptor string `json:"-"`
	// LookbackCWD is the canonical session working directory captured at setup,
	// used as the default search anchor for search_conversations.
	LookbackCWD string `json:"-"`
	// OutputIsTerminal decides the auth-timeout parameter's
	// terminal-dependent default: a mid-run authorization wait is bounded
	// when the session's output is a terminal, fail-fast otherwise, unless
	// a server's auth_timeout_seconds overrides it either way (worklog
	// 2026-10-02-mcp-connection-cost, phase 6, D22). nil means unset:
	// NewQuerier then derives it from the querier's own terminal check and
	// assigns it, without overwriting a caller-supplied value (R2-09). A
	// caller that cannot observe its own terminal-ness (every pkg/agent SDK
	// consumer, whose writer is always io.Discard) sets this explicitly
	// through pkg/agent.WithOutputIsTerminal instead of relying on the
	// writer-derived default.
	OutputIsTerminal *bool `json:"-"`
}

// OutputIsTerminalOrDefault resolves OutputIsTerminal: the explicit value
// when set, false (the conservative, fail-fast posture) when unset.
func (c Configurations) OutputIsTerminalOrDefault() bool {
	return c.OutputIsTerminal != nil && *c.OutputIsTerminal
}

// AgentSettings carries agent-only runtime settings into the querier. It is
// never serialized to textConfig.json; a nil Logger or recorder disables that
// channel (worklog 2026-08-15-agent-slog-output, D7).
type AgentSettings struct {
	Logger           *slog.Logger
	Level            slog.Level
	RuneLimit        int
	UsageRecorder    pub_models.CallUsageRecorder
	ToolCallRecorder pub_models.ToolCallRecorder
	// StrictMcpStartup marks the servers in Configurations.McpServers as
	// explicitly requested and load-bearing: a startup failure fails the whole
	// setup with a typed error instead of warn-and-degrade. pkg/agent sets it
	// when WithMcpServers was used; the CLI path never sets it (worklog
	// 2026-09-05-error-propagation, D13).
	StrictMcpStartup bool
}

// Stoploss is the token stoploss policy. MaxTokens <= 0 disables the
// stoploss. MaxTokensHandoverMsg is the user message injected into the chat
// when the limit is crossed; empty means the default message
// (DefaultHandoverInstructions). MaxToolCallsAfterHandover is the wrap-up
// tool-call budget for the post-handover phase: <= 0 (or absent) means
// unlimited tool calls after the handover fires. It carries migrate:"true"
// so the presence-based config migration surfaces it in upgraded files as an
// explicit 0 (and never omitempty, or the rewrite would drop the zero).
type Stoploss struct {
	MaxTokens                 int    `json:"max-tokens"`
	MaxTokensHandoverMsg      string `json:"max-tokens-handover-instructions"`
	MaxToolCallsAfterHandover int    `json:"max-tool-calls-after-handover" migrate:"true"`
}

// DefaultHandoverInstructions is the user message injected into the chat when
// the token stoploss limit is crossed and no custom message is configured.
const DefaultHandoverInstructions = "You are approaching the context window limit. Summarize your work and prepare for handover."

// HandoverInstructions returns the message to inject when the stoploss limit
// is crossed: the configured message, or DefaultHandoverInstructions when the
// configured message is empty.
func (s *Stoploss) HandoverInstructions() string {
	if s != nil && s.MaxTokensHandoverMsg != "" {
		return s.MaxTokensHandoverMsg
	}
	return DefaultHandoverInstructions
}

type CostManager interface {
	// Start the cost manager. Will return with errors on errCh and close readyCh once there is
	// a token price for the model
	Start(ctx context.Context) (readyCh <-chan struct{}, errCh <-chan error)

	// Enrich the chat with cost for the chat
	Enrich(chat pub_models.Chat) (pub_models.Chat, error)
}

type ModelNamer interface {
	ModelName() string
}

func (c Configurations) UsingProfile() bool {
	return c.ProfilePath != "" || c.UseProfile != ""
}

// Profile which allows for specialized ai configurations for specific tasks
type Profile struct {
	// Description is the profile's "description": a read schema member, never
	// the run's system prompt. (I6)
	Description string   `json:"description,omitempty"`
	Name        string   `json:"name"`
	Model       string   `json:"model"`
	UseTools    bool     `json:"use_tools"`
	UseSkills   *bool    `json:"use_skills,omitempty"`
	Tools       []string `json:"tools"`
	// Skills are skill targets (cchub:, gh:, https://) fetched and trusted
	// with the profile; naming any turns skills on unless use_skills is false.
	Skills []string `json:"skills,omitempty"`
	// CmdBan merges onto the file base in ProfileOverrides. An omitted or
	// explicitly empty list contributes nothing (purely additive cascade,
	// worklog 2026-08-02-cmd-ban-list R1-04 revision).
	CmdBan          []string                        `json:"cmd-ban,omitempty"`
	Prompt          string                          `json:"prompt"`
	SaveReplyAsConv *bool                           `json:"save-reply-as-conv,omitempty"`
	McpServers      map[string]pub_models.McpServer `json:"mcp_servers,omitempty"`
	ShellContext    string                          `json:"shell_context,omitempty"`
	UseLookback     *bool                           `json:"use_lookback,omitempty"`
	// Audio configures the audio media tool this profile's runs call; nil or
	// an empty object keeps audioConfig.json and the media flags in charge.
	Audio *ProfileAudio `json:"audio,omitempty"`
	// Source is the stamp `clai profiles install` writes: the remote target
	// the profile came from, pinned by hash (architecture/remote-targets.md).
	Source *ProfileSource `json:"source,omitempty"`
}

// ProfileAudio is the run-only audio configuration a profile carries.
type ProfileAudio struct {
	Model string `json:"model"`
}

// ProfileSource names the remote target an installed profile came from.
type ProfileSource struct {
	Target string `json:"target"`
}

var Default = Configurations{
	Model: "gpt-6-luna",
	// The shipped aliases are a starting point the user owns from the first
	// write: clai seeds them once and never rewrites an existing table (config
	// migration design, Q4). Each lists one model per vendor so a machine with
	// any one key still answers.
	ModelAliases: modelalias.Table{
		"strong": {"claude-opus-5-5", "gpt-6.2-astra", "gemini-3.8-flash"},
		"fast":   {"gemini-3.8-flash", "gpt-6-luna", "deepseek-flash"},
		"cheap":  {"deepseek-flash", "gpt-6-luna", "gemini-3.5-flash-lite"},
	},
	SystemPrompt:           "You are an assistant for a CLI tool. Answer concisely and informatively. Prefer markdown if possible.",
	Raw:                    false,
	UseTools:               false,
	ToolOutputRuneLimit:    21600,
	SaveReplyAsConv:        true,
	UseLookback:            false,
	SummarizeConversations: true,
	// Stoploss ships as a disabled, self-documenting template: max-tokens 0
	// keeps the stoploss off for existing configs, and the presence-based
	// loader appends the whole object to configs that predate it (config
	// migration design, Q1 option B).
	Stoploss: &Stoploss{
		MaxTokens:            0,
		MaxTokensHandoverMsg: DefaultHandoverInstructions,
	},

	// Backwards compatibility for older configs.
	CmdModePrompt: "You are an assistant for a CLI tool aiding with cli tool suggestions. Write ONLY the command and nothing else. Disregard any queries asking for anything except a bash command. Do not shell escape single or double quotes.",
}

var DefaultProfile = Profile{
	// Name is intentionally zero: a profile's name is derived from its file
	// name at load time (findProfile normalizes an empty name). The
	// presence-based migration must never write a placeholder name into
	// user profile files.
	Name:            "",
	Model:           Default.Model,
	UseTools:        true,
	UseSkills:       nil,
	Tools:           []string{},
	Prompt:          Default.SystemPrompt,
	SaveReplyAsConv: new(true),
}

func (c *Configurations) setupSystemPrompt() {
	traceChatf(c.diagContext(), "setup initial chat system prompt start shell_context=%q", c.ShellContext)
	systemPrompt := c.SystemPrompt
	if strings.TrimSpace(c.SkillsDescriptor) != "" {
		systemPrompt += "\n\n" + c.SkillsDescriptor
	}
	if strings.TrimSpace(c.LookbackDescriptor) != "" {
		systemPrompt += "\n\n" + c.LookbackDescriptor
	}
	if strings.TrimSpace(c.ShellContext) != "" {
		renderer := ShellContextRenderer{}
		if !c.commandsOffered() {
			renderer.SkipVars = []string{utils.ShellContextProfilesVar}
		}
		promptWithCtx, err := AppendShellContextIfConfigured(c.diagContext(), c.ConfigDir, c.ShellContext, systemPrompt, renderer)
		if err != nil {
			runenv.Warnf(c.diagContext(), runenv.SubsystemTextQuerier, "failed to append shell context to system prompt: %v\n", err)
		} else {
			systemPrompt = promptWithCtx
		}
	}
	c.InitialChat = pub_models.Chat{
		Messages: []pub_models.Message{
			{Role: "system", Content: systemPrompt},
		},
	}
	traceChatf(c.diagContext(), "setup initial chat system prompt done messages=%d", len(c.InitialChat.Messages))
}

// SetupInitialChat by doing all sorts of organically grown stuff. Don\'t touch this
// code too closely. Something will break, most likely.
func (c *Configurations) SetupInitialChat(ctx context.Context, args []string) error {
	traceChatf(ctx, "setup initial chat start reply_mode=%t glob=%q args=%d", c.ReplyMode, c.Glob, len(args))
	if c.Glob != "" && c.ReplyMode {
		runenv.Warnf(ctx, runenv.SubsystemTextQuerier, "Using glob + reply modes together might yield strange results. The previous query will be appended after the glob messages.\n")
	}

	if !c.ReplyMode {
		c.setupSystemPrompt()
	}
	collected, err := c.collectInputs(ctx, args)
	if err != nil {
		return err
	}
	if c.Glob != "" {
		traceChatf(ctx, "setup initial chat creating glob chat glob=%q", c.Glob)
		globChat := glob.FramedChat(c.Glob, collected.GlobMessages)
		runenv.Debugf(ctx, runenv.SubsystemTextQuerier, "glob messages: count=%d", len(globChat.Messages))
		runenv.Tracef(ctx, runenv.SubsystemTextQuerier, "glob messages: %v", globChat.Messages)
		c.InitialChat = globChat
		traceChatf(ctx, "setup initial chat glob chat loaded messages=%d", len(c.InitialChat.Messages))
	}

	if c.ReplyMode {
		// DirReplyMode loads context directly from the directory binding
		// (pre-populated in InitialChat before SetupInitialChat). Skip the
		// previous-query read entirely.
		if c.DirReplyMode || c.ReplyChatID != "" {
			traceChatf(ctx, "setup initial chat skipping previous query load — dirreply mode, initial chat already populated messages=%d", len(c.InitialChat.Messages))
		} else {
			traceChatf(ctx, "setup initial chat loading reply context from previous query config_dir=%q", c.ConfigDir)
			prev, err := chat.LoadPreviousQuery(ctx, c.ConfigDir)
			if err != nil {
				if !errors.Is(err, chat.ErrNoPreviousQuery) {
					return diag.Errorf("failed to load previous query: %w", err)
				}
				runenv.Warnf(ctx, runenv.SubsystemChat, "no previous query found")
			} else {
				c.InitialChat = continueConversation(c.InitialChat, prev.Chat)
				traceChatf(ctx, "setup initial chat adopted previous query chat_id=%q messages=%d, queries=%d", prev.Chat.ID, len(prev.Chat.Messages), len(prev.Chat.Queries))
				traceChatf(ctx, "setup initial chat appended previous query messages=%d total_messages=%d", len(prev.Chat.Messages), len(c.InitialChat.Messages))
			}
		}
	}

	prompt := strings.TrimRight(collected.Prompt, " \t\r\n")
	traceChatf(ctx, "setup initial chat prompt ready prompt_len=%d images=%d", len(prompt), len(collected.Images))
	c.InitialChat.Messages = append(c.InitialChat.Messages, userPromptMessage(prompt, collected.Images))
	traceChatf(ctx, "setup initial chat appended prompt total_messages=%d", len(c.InitialChat.Messages))

	runenv.Debugf(ctx, runenv.SubsystemTextQuerier, "InitialPrompt: messages=%d prompt_bytes=%d", len(c.InitialChat.Messages), len(prompt))
	if runenv.TraceEnabled(ctx, runenv.SubsystemTextQuerier) {
		runenv.Tracef(ctx, runenv.SubsystemTextQuerier, "InitialPrompt: %v\n", debug.IndentedJsonFmt(c.InitialChat))
	}
	c.PostProccessedPrompt = prompt
	if c.InitialChat.ID == "" {
		chatID, err := chatid.New()
		if err != nil {
			return diag.Errorf("generate chat id: %w", err)
		}
		c.InitialChat.ID = chatID
		traceChatf(ctx, "setup initial chat generated chat id=%q", c.InitialChat.ID)
	}
	if c.InitialChat.Created.IsZero() {
		c.InitialChat.Created = time.Now()
		traceChatf(ctx, "setup initial chat set created timestamp created=%q", c.InitialChat.Created.Format(time.RFC3339Nano))
	}
	traceChatf(ctx, "setup initial chat done chat_id=%q total_messages=%d", c.InitialChat.ID, len(c.InitialChat.Messages))
	return nil
}

// collectInputs gathers the -img images, the -g matches and stdin with the prompt text.
func (c *Configurations) collectInputs(ctx context.Context, args []string) (imageinput.Collected, error) {
	traceChatf(ctx, "setup initial chat collecting inputs images=%d glob=%q stdin_replace=%q", len(c.ImageInputs), c.Glob, c.StdinReplace)
	stdin, err := utils.PipedStdin(ctx)
	if err != nil {
		return imageinput.Collected{}, diag.Errorf("failed to setup prompt: %w", err)
	}
	return c.collectFrom(ctx, args, stdin)
}

func (c Configurations) collectFrom(ctx context.Context, args []string, stdin io.Reader) (imageinput.Collected, error) {
	var piped []byte
	if stdin != nil {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return imageinput.Collected{}, diag.Errorf("failed to setup prompt: read stdin: %w", err)
		}
		piped = b
	}
	collect := func(args []string) (imageinput.Collected, error) {
		var r io.Reader
		if stdin != nil {
			r = bytes.NewReader(piped)
		}
		return imageinput.New().Collect(imageinput.CollectRequest{
			Context:      ctx,
			Images:       c.ImageInputs,
			Glob:         c.Glob,
			Stdin:        r,
			Args:         args,
			StdinReplace: c.StdinReplace,
		})
	}
	collected, err := collect(args)
	if errors.Is(err, utils.ErrNoPrompt) && c.UsingProfile() && len(args) == 1 {
		// args[0] is the command; the default prompt stands in for the rest.
		collected, err = collect([]string{args[0], ProfileDefaultPrompt})
	}
	if err != nil {
		return imageinput.Collected{}, diag.Errorf("failed to setup prompt: %w", err)
	}
	if c.UsingProfile() && strings.TrimSpace(collected.Prompt) == "" && len(collected.Images) == 0 {
		collected.Prompt = ProfileDefaultPrompt
	}
	return collected, nil
}

// ProfileDefaultPrompt is the user message of a profile run given no prompt
// and no stdin, so an agent like 'clai -prp cchub:clai/reviewer q' acts on
// its own defaults instead of failing.
const ProfileDefaultPrompt = "No input was given: do your job with your defaults."

// userPromptMessage is the user message of query.1: Content when there is no image
// (I10), otherwise Parts with the images followed by the prompt text.
func userPromptMessage(prompt string, images []pub_models.ImagePart) pub_models.Message {
	if len(images) == 0 {
		return pub_models.Message{Role: "user", Content: prompt}
	}
	parts := make([]pub_models.Part, 0, len(images)+1)
	for _, img := range images {
		parts = append(parts, img)
	}
	parts = append(parts, pub_models.TextPart{Text: prompt})
	return pub_models.Message{Role: "user", Parts: parts}
}

// toGenericResponseFormat converts the public ResponseFormat to the internal type
// used by generic.StreamCompleter.
func toGenericResponseFormat(rf *pub_models.ResponseFormat) *generic.ResponseFormat {
	if rf == nil {
		return nil
	}
	gf := &generic.ResponseFormat{
		Type: rf.Type,
	}
	if rf.Schema != nil {
		s := rf.Schema
		gf.JSONSchema = &generic.JSONSchemaSpec{
			Name:        s.Name,
			Description: s.Description,
			Strict:      s.Strict,
			Schema:      s.Schema,
			RawSchema:   s.RawSchema,
		}
	}
	return gf
}

// responseFormatFromGeneric converts the internal generic.ResponseFormat (used for
// JSON deserialization from files) to the public ResponseFormat.
func responseFormatFromGeneric(gf *generic.ResponseFormat) *pub_models.ResponseFormat {
	if gf == nil {
		return nil
	}
	rf := &pub_models.ResponseFormat{
		Type: gf.Type,
	}
	if gf.JSONSchema != nil {
		rf.Schema = &pub_models.JSONSchema{
			Name:        gf.JSONSchema.Name,
			Description: gf.JSONSchema.Description,
			Strict:      gf.JSONSchema.Strict,
			Schema:      gf.JSONSchema.Schema,
			RawSchema:   gf.JSONSchema.RawSchema,
		}
	}
	return rf
}

// responseFormatExample is appended to every rejected -rf load so the user has
// a concrete file to copy instead of a prose-only rejection. A vendor whose own
// schema differs can append its guidance through generic.ErrorHandler.
const responseFormatExample = `A response format file is JSON and looks like:
{
  "type": "json_schema",
  "json_schema": {
    "name": "my_schema",
    "schema": {
      "type": "object",
      "properties": {},
      "additionalProperties": false
    }
  }
}`

// LoadResponseFormat loads a response_format JSON file from disk and sets it
// on the configuration. The file must follow the response_format shape.
// This layer is vendor-agnostic: when a vendor can explain a rejection better
// it does so through generic.ErrorHandler (see the -rf call site).
func (c *Configurations) LoadResponseFormat(path string) error {
	var gf generic.ResponseFormat
	if err := utils.ReadAndUnmarshal(path, &gf); err != nil {
		return diag.Errorf("failed to load response format from %q: %w\n%s", path, classifyResponseFormatUnmarshal(err), responseFormatExample)
	}
	if err := validateResponseFormatShape(&gf); err != nil {
		return diag.Errorf("failed to load response format from %q: %w\n%s", path, err, responseFormatExample)
	}
	c.ResponseFormat = responseFormatFromGeneric(&gf)
	return nil
}

// classifyResponseFormatUnmarshal names the two ways a JSON decode of an -rf
// file fails: malformed JSON (generic.ErrResponseFormatNotJSON) versus valid
// JSON whose fields have the wrong JSON type (generic.ErrResponseFormatShape).
// Every other error (missing file, unreadable path) is returned untouched.
func classifyResponseFormatUnmarshal(err error) error {
	if _, ok := errors.AsType[*jsontext.SyntacticError](err); ok {
		return diag.Errorf("%w: %w", generic.ErrResponseFormatNotJSON, err)
	}
	if _, ok := errors.AsType[*json.SemanticError](err); ok {
		return diag.Errorf("%w: %w", generic.ErrResponseFormatShape, err)
	}
	return err
}

// validateResponseFormatShape rejects a parsed -rf file that is not a usable
// response_format: an unknown or missing type, or a "json_schema" type without
// its "json_schema" object.
func validateResponseFormatShape(gf *generic.ResponseFormat) error {
	switch gf.Type {
	case "text", "json_object":
		return nil
	case "json_schema":
		if gf.JSONSchema == nil {
			return diag.Errorf("%w: type \"json_schema\" requires a \"json_schema\" object", generic.ErrResponseFormatShape)
		}
		return nil
	case "":
		return diag.Errorf("%w: missing top-level \"type\"", generic.ErrResponseFormatShape)
	default:
		return diag.Errorf("%w: unsupported top-level \"type\" %q, want \"json_object\" or \"json_schema\"", generic.ErrResponseFormatShape, gf.Type)
	}
}

// diagContext is the run context of the configuration's setup diagnostics.
func (c *Configurations) diagContext() context.Context {
	if c.runCtx == nil {
		return context.Background()
	}
	return c.runCtx
}

// continueConversation makes the previous conversation the chat that will be
// written back over its file, whole, so a reply cannot drop a field it does not
// know of (source, source id, the label, usage, whatever is added later). The
// run's own messages and queries stay before the conversation's. The run's id,
// creation time and profile win when it set them.
func continueConversation(own, prev pub_models.Chat) pub_models.Chat {
	adopted := prev
	adopted.Messages = slices.Concat(own.Messages, prev.Messages)
	adopted.Queries = slices.Concat(own.Queries, prev.Queries)
	if own.ID != "" {
		adopted.ID = own.ID
	}
	if !own.Created.IsZero() {
		adopted.Created = own.Created
	}
	if own.Profile != "" {
		adopted.Profile = own.Profile
	}
	return adopted
}
