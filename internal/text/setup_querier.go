package text

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/baalimago/clai/internal/display"
	"github.com/baalimago/clai/internal/runenv"
	"github.com/baalimago/clai/internal/stdio"

	"github.com/baalimago/clai/internal"
	"github.com/baalimago/clai/internal/chat"
	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/glob"
	imagegentool "github.com/baalimago/clai/internal/imagegen/tool"
	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/skills"
	"github.com/baalimago/clai/internal/tools"
	"github.com/baalimago/clai/internal/utils"
	textmodels "github.com/baalimago/clai/pkg/text/models"
	pkgtools "github.com/baalimago/clai/pkg/tools"
	imagodebug "github.com/baalimago/go_away_boilerplate/pkg/debug"
	"github.com/baalimago/go_away_boilerplate/pkg/table"
)

// setupToolConfig by matching the -t/-tools selection with tConf to ensure that tools
// are propperly enabled
func setupToolConfig(tConf *Configurations, useTools string) {
	if !tConf.UseTools {
		// Any indication from flags about tools is considered as a flag
		// that user wants the LLM to use some sort of tool configuration
		tConf.UseTools = useTools != ""
	}

	if useTools == "" {
		return
	}
	tConf.RequestedToolGlobs = append(tConf.RequestedToolGlobs, strings.Split(useTools, ",")...)
	if tConf.UseTools {
		// Validate against tool registry and allow MCP-prefixed names.
		// tools.Registry only knows *local* tools; MCP tools are prefixed "mcp_".
		tools.Init(tConf.diagContext())

		validTools := make([]string, 0, len(tConf.RequestedToolGlobs))

		for _, p := range tConf.RequestedToolGlobs {
			runenv.Debugf(tConf.diagContext(), runenv.SubsystemProfiles, "found: '%v' in RequestedToolGlobs", p)
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}

			if p == "*" {
				tConf.RequestedToolGlobs = nil
				tConf.explicitAllTools = true
				return
			}

			// generate_image is registered by the turn, not the registry (Gen.1–3).
			selectsGen := selectsGenerateImage(p)
			if selectsGen {
				validTools = append(validTools, imagegentool.Name)
			}

			// MCP tools: accept any name in the MCP namespace.
			if tools.SelectsMCPTools(p) {
				validTools = append(validTools, p)
				continue
			}

			// Local tools: must exist in the registry
			wCardTools := tools.Registry.WildcardGet(p)
			for _, t := range wCardTools {
				validTools = append(validTools, t.Specification().Name)
			}
			if len(wCardTools) == 0 && !selectsGen {
				runenv.Warnf(tConf.diagContext(), runenv.SubsystemTextQuerier, "attempted to select unknown tool '%s' via -t/-tools, skipping\n", p)
			}
		}

		// If nothing valid was found, disable tools from CLI perspective
		if len(validTools) == 0 && useTools != "" {
			runenv.Warnf(tConf.diagContext(), runenv.SubsystemTextQuerier, "no valid tools found from -t/-tools flag; disabling tools for this run\n")
			tConf.UseTools = false
			tConf.RequestedToolGlobs = nil
		} else {
			tConf.RequestedToolGlobs = validTools
		}
	}
}

// setupCmdBanConfig appends the -cmd-ban flag entries onto the file+profile
// base. The cascade is purely additive (D5): the flag can only add
// restrictions, never remove them. Entries are comma-split, space-trimmed,
// and empty segments are dropped.
func setupCmdBanConfig(tConf *Configurations, cmdBan string) {
	if cmdBan == "" {
		return
	}
	for entry := range strings.SplitSeq(cmdBan, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		tConf.CmdBan = append(tConf.CmdBan, entry)
	}
}

// CmdAllowError reports a -cmd-allow entry that cannot lift a local ban.
type CmdAllowError struct {
	Entry     string
	Inherited bool
}

func (e *CmdAllowError) Error() string {
	if e.Inherited {
		return fmt.Sprintf("command allow entry %q matches an inherited command ban; inherited bans cannot be allowed", e.Entry)
	}
	return fmt.Sprintf("command allow entry %q does not match a local command ban", e.Entry)
}

func setupCmdAllowConfig(tConf *Configurations, cmdAllow, inherited string) error {
	allowEntries := internal.CommaList(cmdAllow)
	if len(allowEntries) == 0 {
		return nil
	}

	local := make(map[string]bool, len(tConf.CmdBan))
	for _, entry := range tConf.CmdBan {
		local[strings.TrimSpace(entry)] = true
	}
	inheritedEntries := make(map[string]bool)
	for _, entry := range pkgtools.ParseCmdBanEnv(inherited) {
		inheritedEntries[strings.TrimSpace(entry)] = true
	}
	for _, entry := range allowEntries {
		if local[entry] {
			continue
		}
		return &CmdAllowError{Entry: entry, Inherited: inheritedEntries[entry]}
	}

	allowed := make(map[string]bool, len(allowEntries))
	for _, entry := range allowEntries {
		allowed[entry] = true
	}
	kept := tConf.CmdBan[:0]
	for _, entry := range tConf.CmdBan {
		if !allowed[strings.TrimSpace(entry)] {
			kept = append(kept, entry)
		}
	}
	tConf.CmdBan = kept
	return nil
}

// setupInheritedCmdBan appends the bans a parent run handed down in
// pkgtools.CmdBanEnv, so a nested clai refuses what its parent would.
func setupInheritedCmdBan(tConf *Configurations, inherited string) {
	tConf.CmdBan = append(tConf.CmdBan, pkgtools.ParseCmdBanEnv(inherited)...)
}

// SetupQuerier composes the full text-querier path for the configured model:
// config load, flag and profile cascades, glob/tool/skill/lookback setup,
// prompt construction, vendor routing. trustInput is the reader for interactive
// skill-trust prompts (the composition root passes the wizard's input source;
// text cannot import setup). resolveRemote turns a cchub:, gh: or https:// -prp
// target into a local file; nil refuses one. resolveSkills fetches the skills a
// profile names; nil refuses a profile that names any.
//
// Fallback is not part of this function: the query command composes one run per
// candidate model itself (architecture/model-aliases.md).
func SetupQuerier(ctx context.Context, confDir string, tf internal.TextFlags, args []string, trustInput io.Reader, resolveRemote RemoteProfileResolver, resolveSkills RemoteSkillsResolver) (models.Querier, *Configurations, error) {
	tConf, err := setupTextConfig(ctx, confDir, tf, args, trustInput, resolveRemote, resolveSkills)
	if err != nil {
		return nil, nil, err
	}
	cq, err := CreateQuerier(ctx, *tConf)
	if err != nil {
		return nil, nil, diag.Errorf("failed to create text querier: %w", err)
	}
	return cq, tConf, nil
}

// setupTextConfig loads and resolves everything one text run needs except the
// querier itself.
func setupTextConfig(ctx context.Context, confDir string, tf internal.TextFlags, args []string, trustInput io.Reader, resolveRemote RemoteProfileResolver, resolveSkills RemoteSkillsResolver) (*Configurations, error) {
	// The flagset is first used to find chatModel and potentially setup a new configuration file from some default
	firstRun := FirstRunDefaults(os.Getenv)
	tConf, err := utils.LoadConfigFromFile(ctx, confDir, "textConfig.json", MigrateOldChatConfig, &firstRun)
	tConf.ConfigDir = confDir
	tConf.TrustInput = trustInput
	tConf.runCtx = ctx
	if err != nil {
		return nil, diag.Errorf("failed to load configs: %w", err)
	}
	logSkillDiscovery := shouldLogSkillDiscovery(args)
	structuredOutput := false

	// At the moment, the configurations are based on the config file. But
	// the configuration presecende is flags > file > default. So, we need
	// to re-apply the flag overrides to the configuration
	ApplyFlagOverrides(&tConf, tf)

	// Load response format from file if specified
	if responseFormatPath := tf.QueryText.ResponseFormat.Value(); responseFormatPath != "" {
		if err := tConf.LoadResponseFormat(responseFormatPath); err != nil {
			if handler := vendorErrorHandler(tConf.Model); handler != nil {
				err = handler.HandleError(err)
			}
			return nil, diag.Errorf("response format: %w", err)
		}
		structuredOutput = true
		logSkillDiscovery = false
	}

	if runenv.TraceEnabled(ctx, runenv.SubsystemTextQuerier) {
		runenv.Tracef(ctx, runenv.SubsystemTextQuerier, "config post flag override: %+v\n", imagodebug.IndentedJsonFmt(tConf))
	}
	if globPattern := tf.AgentText.Glob.Value(); globPattern != "" {
		globStr, retArgs, globErr := glob.Setup(ctx, globPattern, args)
		args = retArgs
		if globErr != nil {
			return nil, diag.Errorf("failed to setup glob: %w", globErr)
		}

		tConf.Glob = globStr
	}
	if err := resolveRemoteProfilePath(ctx, &tConf, resolveRemote); err != nil {
		return nil, err
	}
	err = tConf.ProfileOverrides()
	if err != nil {
		return nil, diag.Errorf("profile override failure: %w", err)
	}

	setupToolConfig(&tConf, tf.AgentText.UseTools.Value())

	setupCmdBanConfig(&tConf, tf.AgentText.CmdBan.Value())
	inheritedCmdBan := os.Getenv(pkgtools.CmdBanEnv)
	if err := setupCmdAllowConfig(&tConf, tf.AgentText.CmdAllow.Value(), inheritedCmdBan); err != nil {
		return nil, err
	}
	setupInheritedCmdBan(&tConf, inheritedCmdBan)
	if pkgtools.InheritsEphemeral(os.Getenv(pkgtools.EphemeralEnv)) {
		tConf.Ephemeral = true
	}

	// We want some flags, such as model, to be able to overwrite the profile configurations
	// If this gets too confusing, it should be changed
	ApplyProfileOverrides(&tConf, tf)
	skillsConfig, err := skills.LoadConfig(confDir)
	if err != nil {
		return nil, diag.Errorf("load skills config: %w", err)
	}
	if !profileSetsSkills(&tConf) {
		tConf.UseSkills = skillsConfig.Enabled
	}
	if err := applyUseSkillsOverride(&tConf, tf.QueryText.UseSkills); err != nil {
		return nil, err
	}
	profileSkillRoots, err := resolveProfileSkills(ctx, &tConf, resolveSkills)
	if err != nil {
		return nil, err
	}
	if tConf.UseSkills {
		tools.Init(ctx)
		allTools := tools.Registry.All()
		knownToolNames := make([]string, 0, len(allTools))
		for name := range allTools {
			knownToolNames = append(knownToolNames, name)
		}
		cacheDir, _ := utils.GetClaiCacheDir()
		discoverCtx := ctx
		if structuredOutput {
			discoverCtx = runenv.With(ctx, runenv.New(runenv.Config{Streams: runenv.From(ctx).Streams()}))
		}
		skillMgr, err := skills.Discover(skills.Options{
			Context:      discoverCtx,
			ConfigDir:    confDir,
			CacheDir:     cacheDir,
			WorkingDir:   mustGetwd(),
			ProfileRoots: profileSkillRoots,
			LogQueryText: logSkillDiscovery,
			TrustPrompter: func(_ context.Context, prompt skills.TrustPrompt) (bool, error) {
				env := runenv.From(ctx)
				if err := env.ShowPrompt(stdio.Stdout, skillTrustQuestion(env, prompt)); err != nil {
					return false, err
				}
				answer, err := table.ReadUserInputFrom(trustInput)
				if err != nil {
					return false, err
				}
				answer = strings.ToLower(strings.TrimSpace(answer))
				return answer == "y" || answer == "yes", nil
			},
			KnownToolNames: knownToolNames,
			LocalTools:     allTools,
		})
		if err != nil {
			return nil, diag.Errorf("discover skills: %w", err)
		}
		tConf.SkillsDescriptor = skillMgr.DescriptorBlock()
		tConf.SkillLoader = skillRuntimeAdapter{mgr: skillMgr}
	}
	if err := setupLookback(ctx, confDir, &tConf, tf.AgentText.UseLookback); err != nil {
		return nil, err
	}

	// When directory reply mode is active, load the dirscope head directly
	// into InitialChat so that SetupInitialChat uses context from the
	// directory binding instead of the previous-query record, so -dre never
	// depends on which conversation the last run happened to write.
	switch {
	case tConf.ReplyChatID != "":
		named, err := chat.LoadConversation(ctx, confDir, tConf.ReplyChatID)
		if err != nil {
			return nil, diag.Errorf("load the conversation to reply to: %w", err)
		}
		tConf.InitialChat = named
	case tConf.DirReplyMode:
		dirChat, err := chat.LoadDirScopedContext(ctx, confDir)
		if err != nil {
			return nil, diag.Errorf("load dir-scoped context: %w", err)
		}
		tConf.InitialChat = dirChat
	}

	err = tConf.SetupInitialChat(ctx, args)
	if err != nil {
		return nil, diag.Errorf("failed to setup prompt: %w", err)
	}

	return &tConf, nil
}

// lookbackInjectCount is how many of the newest history entries the passive
// descriptor block surfaces.
const lookbackInjectCount = 5

// setupLookback resolves conversation-lookback enablement with precedence
// CLI (-lb/-lookback) > profile (use_lookback) > config default, captures the
// session CWD as the default search anchor, and — when enabled and the CWD
// binding has recorded history — builds the recent-conversations descriptor and
// marks the lookback active so the tools are registered. Enabled-but-no-history
// surfaces nothing, matching the dirscope spec.
func setupLookback(ctx context.Context, confDir string, tConf *Configurations, lookback internal.BoolFlag) error {
	// Profile overrides have already been applied to tConf.UseLookback.
	// The flag (if explicitly set) takes final precedence, in both directions:
	// -lb enables, -lb=false disables profile/file-enabled lookback.
	if lookback.Explicit() {
		tConf.UseLookback = lookback.Value()
	}

	// The session CWD is the default anchor; the searcher canonicalizes it.
	tConf.LookbackCWD = mustGetwd()
	if !tConf.UseLookback {
		return nil
	}

	// Setup notices are debug-only chatter: they print when DEBUG_LOOKBACK (or
	// plain DEBUG) is truthy, and never in structured-response mode.
	debugLookback := runenv.DebugEnabled(ctx, runenv.SubsystemLookback)

	// Tool registration is decoupled from local history: whenever lookback is
	// enabled the search/inspect/read tools are registered (so the agent can search
	// OTHER directories even from a dir with no recorded history). The passive
	// descriptor block, by contrast, is only injected when the CWD has history.
	desc, err := chat.BuildLookbackDescriptor(ctx, confDir, tConf.LookbackCWD, lookbackInjectCount)
	if err != nil {
		return diag.Errorf("build lookback descriptor: %w", err)
	}
	if desc.HasHistory {
		tConf.LookbackDescriptor = desc.Block
		if debugLookback && tConf.ResponseFormat == nil {
			runenv.Debugf(ctx, runenv.SubsystemLookback, "lookback: surfaced %d recent conversation(s) for this directory", desc.Shown)
		}
	} else if debugLookback && tConf.ResponseFormat == nil {
		runenv.Debugf(ctx, runenv.SubsystemLookback, "lookback: enabled (no recorded history in this directory yet; search other paths with search_conversations)")
	}
	return nil
}

func applyUseSkillsOverride(tConf *Configurations, useSkills internal.StringFlag) error {
	if !useSkills.Changed() {
		return nil
	}
	switch useSkills.Value() {
	case "*":
		tConf.UseSkills = true
	case "none":
		tConf.UseSkills = false
	default:
		return fmt.Errorf("invalid skills flag value %q: expected '*' or 'none'", useSkills.Value())
	}
	return nil
}

func profileSetsSkills(tConf *Configurations) bool {
	return tConf.ProfileUseSkillsSet
}

func shouldLogSkillDiscovery(args []string) bool {
	for _, arg := range args[1:] {
		if strings.TrimSpace(arg) != "" {
			return true
		}
	}
	return false
}

// applyDirReplyChatID binds the directory-scoped chat id onto the seed chat.
// Every run composed from the configuration adopts that chat, so no querier is
// needed here.
func applyDirReplyChatID(confDir string, tConf *Configurations) error {
	if tConf == nil {
		return fmt.Errorf("text configuration is nil")
	}
	chatID, err := chat.LoadDirScopeChatID(confDir)
	if err != nil {
		return diag.Errorf("load dir reply chat id: %w", err)
	}
	if chatID == "" {
		return nil
	}
	tConf.InitialChat.ID = chatID
	return nil
}

type skillRuntimeAdapter struct{ mgr *skills.Manager }

func (s skillRuntimeAdapter) LoadSkill(ctx context.Context, name, args string, baseTools map[string]textmodels.LLMTool) (LoadedSkillRuntime, error) {
	loaded, err := s.mgr.LoadSkill(ctx, name, args, baseTools)
	if err != nil {
		return LoadedSkillRuntime{}, err
	}
	return LoadedSkillRuntime{
		Name:            loaded.Skill.Name,
		SourceClass:     loaded.Skill.SourceClass,
		RenderedBody:    loaded.RenderedBody,
		UserVisibleBody: loaded.RenderedBody,
		Description:     loaded.Skill.Parsed.Metadata.Description,
		Warnings:        loaded.Warnings,
		EnabledTools:    loaded.EnabledTools,
		ActiveTools:     loaded.ActiveTools,
		ActivationErr:   loaded.ActivationErr,
		RawArgs:         loaded.RawArgs,
	}, nil
}

func formatSkillPromptDescription(description string) string {
	description = strings.TrimSpace(description)
	if description == "" {
		return "(none)"
	}
	return description
}

// skillTrustQuestion is the skill trust question; the text form spells out
// the answers, a JSON prompt record carries them as its choices (F12, F13).
func skillTrustQuestion(env runenv.Env, prompt skills.TrustPrompt) display.Prompt {
	text := formatSkillTrustPrompt(prompt)
	if !env.JSON() {
		text += " [y/N]"
	}
	return display.Prompt{Kind: "trust", Text: text, Choices: []string{"y", "N"}}
}

func formatSkillTrustPrompt(prompt skills.TrustPrompt) string {
	return fmt.Sprintf("Untrusted skill detected!\n  Name: %s\n  Source: %s\n  Path: %s\n  Hash: %s\n  Description: %s\n  Note: disable this check in settings with trust_all_skills.\nTrust this skill?", prompt.Name, prompt.SourceClass, prompt.Path, prompt.Hash, formatSkillPromptDescription(prompt.Description))
}

func mustGetwd() string {
	wd, _ := os.Getwd()
	return wd
}
