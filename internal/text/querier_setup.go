package text

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path"
	"strings"

	"github.com/baalimago/clai/internal/runenv"

	"github.com/baalimago/clai/internal/asset"
	"github.com/baalimago/clai/internal/chat"
	"github.com/baalimago/clai/internal/cost"
	"github.com/baalimago/clai/internal/debugflags"
	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/text/generic"
	"github.com/baalimago/clai/internal/utils"
	"github.com/baalimago/clai/internal/vendors/openrouter"
	pub_models "github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/go_away_boilerplate/pkg/debug"
	"github.com/baalimago/go_away_boilerplate/pkg/misc"
)

// CanonicalModelString is the inverse of vendorType. Given a (vendor, family, modelVersion)
// triplet — typically parsed from a config filename — it returns the canonical model
// identifier that can be placed in a profile's "model" field and correctly routed.
func CanonicalModelString(vendor, family, modelVersion string) string {
	switch vendor {
	case "openrouter":
		return "or:" + modelVersion
	case "berget":
		if family == "berget" {
			return "berget:" + modelVersion
		}
		return "berget:" + family + "/" + modelVersion
	case "ollama":
		if strings.HasPrefix(modelVersion, "ollama:") {
			return modelVersion
		}
		return modelVersion
	case "novita":
		if strings.HasPrefix(modelVersion, "novita:") {
			return modelVersion
		}
		if family != "" {
			return "novita:" + family + "/" + modelVersion
		}
		return modelVersion
	case "huggingface", "hf":
		return "hf:" + modelVersion + ":" + family
	default:
		return modelVersion
	}
}

func vendorType(fromModel string) (string, string, string, error) {
	// Prefix, not Contains: the mock vendor must be selected deliberately.
	// A Contains match captured every model whose name merely holds "test",
	// which includes the whole "-latest" convention — "mistral-large-latest"
	// (mistral's own default), "gpt-4o-latest" and friends silently resolved
	// to the mock and returned fabricated output with no error.
	if strings.HasPrefix(fromModel, "test") {
		return "mock", "test", fromModel, nil
	}
	if after, ok := strings.CutPrefix(fromModel, "or:"); ok {
		modelVersion := after
		return "openrouter", "chat", modelVersion, nil
	}
	if strings.HasPrefix(fromModel, "berget:") {
		vendor := "berget"
		modelVersion := fromModel[7:]
		parts := strings.Split(modelVersion, "/")
		if len(parts) > 1 {
			vendor = parts[0]
			modelVersion = parts[1]
		}
		return "berget", vendor, modelVersion, nil
	}
	if strings.HasPrefix(fromModel, "jev-") {
		return "typesafe", "jev", fromModel, nil
	}
	if strings.Contains(fromModel, "gpt") {
		return "openai", "gpt", fromModel, nil
	}
	if strings.Contains(fromModel, "claude") {
		return "anthropic", "claude", fromModel, nil
	}
	if strings.Contains(fromModel, "ollama") {
		m := "llama3"
		if strings.HasPrefix(fromModel, "ollama:") {
			m = fromModel[7:]
		}
		return "ollama", m, fromModel, nil
	}
	if strings.Contains(fromModel, "novita") {
		m := ""
		modelVersion := fromModel
		if strings.HasPrefix(fromModel, "novita:") {
			parts := strings.Split(fromModel[7:], "/")
			if len(parts) > 1 {
				m = parts[0]
				modelVersion = parts[1]
			}
		}

		return "novita", m, modelVersion, nil
	}
	if strings.Contains(fromModel, "mistral") ||
		strings.Contains(fromModel, "mixtral") ||
		strings.Contains(fromModel, "codestral") ||
		strings.Contains(fromModel, "devstral") {
		return "mistral", "mistral", fromModel, nil
	}

	if strings.Contains(fromModel, "deepseek") {
		return "deepseek", "deepseek", fromModel, nil
	}
	if strings.Contains(fromModel, "mock") {
		return "mock", "mock", "mock", nil
	}
	if strings.Contains(fromModel, "mercury") {
		return "inception", "mercury", fromModel, nil
	}
	if strings.Contains(fromModel, "grok") {
		return "xai", "grok", fromModel, nil
	}
	if strings.Contains(fromModel, "gemini") {
		return "google", "gemini", fromModel, nil
	}
	if strings.HasPrefix(fromModel, "hf:") || strings.HasPrefix(fromModel, "huggingface:") {
		split := strings.Split(fromModel, ":")
		if len(split) < 3 {
			return "huggingface", fromModel, "", nil
		}
		// Format is: "hf:<model>:<inference provider>"
		// So we return modelVersion as split[1], and inference provider as "model"
		// The model is currently (26-01) only semantic, so it has no other usecase, so it works for now
		return split[0], split[2], split[1], nil
	}

	return "", "", "", fmt.Errorf("failed to find vendor for: %v", fromModel)
}

// setupConfigFile using unholy named returns since it kind of fits and im too lazy to explicitly declare. Hobby project
// and all that, be happy im refactoring this into something comprehensive at all..!
func setupConfigFile[C models.StreamCompleter](configPath string, userConf Configurations, dfault C) (modelConf C, retErr error) {
	retErr = utils.ReadAndUnmarshal(configPath, &modelConf)
	if retErr != nil {
		if errors.Is(retErr, os.ErrNotExist) {
			// Reset the retErr since any further error
			// will be returned as new errors
			retErr = nil
			data, err := json.Marshal(dfault)
			if err != nil {
				retErr = err
				return modelConf, diag.Errorf("failed to marshal default model: %v, error: %w", dfault, retErr)
			}

			// Atomic: concurrent in-process queriers of one model race on
			// this file (D31).
			err = utils.WriteFileAtomic(configPath, data, os.FileMode(0o644))
			if err != nil {
				return modelConf, diag.Errorf("failed to write default model: %v, error: %w", dfault, err)
			}

			err = utils.ReadAndUnmarshal(configPath, &modelConf)
			if err != nil {
				return modelConf, diag.Errorf("failed to read default model: %v, error: %w", dfault, err)
			}
		} else {
			return modelConf, diag.Errorf("failed to load querier of model: %v, error: %w", userConf.Model, retErr)
		}
	}
	retErr = nil
	return
}

func NewQuerier[C models.StreamCompleter](ctx context.Context, userConf Configurations, dfault C) (Querier[C], error) {
	traceChatf(ctx, "new querier start model=%q config_dir=%q initial_chat_id=%q messages=%d", userConf.Model, userConf.ConfigDir, userConf.InitialChat.ID, len(userConf.InitialChat.Messages))
	vendor, model, modelVersion, err := vendorType(userConf.Model)
	if err != nil {
		return Querier[C]{}, diag.Errorf("failed to find vendorType: %w", err)
	}
	traceChatf(ctx, "new querier vendor resolved vendor=%q model=%q version=%q", vendor, model, modelVersion)
	claiConfDir := userConf.ConfigDir
	noFrontslashModelVersion := strings.ReplaceAll(modelVersion, "/", "_")
	configPath := path.Join(claiConfDir, fmt.Sprintf("%v_%v_%v.json", vendor, model, noFrontslashModelVersion))
	traceChatf(ctx, "new querier model config path=%q", configPath)
	if err := userConf.StepRetry.Validate(); err != nil {
		return Querier[C]{}, diag.Errorf("new querier: %w", err)
	}
	// The diagnostic level never selects the debug display: raising it
	// changes stderr only, never what the result stream receives.
	querier := Querier[C]{stepRetry: userConf.StepRetry}
	querier.configDir = claiConfDir
	modelConf, err := setupConfigFile(configPath, userConf, dfault)
	if err != nil {
		return Querier[C]{}, diag.Errorf("failed to setup config file: %w", err)
	}
	traceChatf(ctx, "new querier model config loaded path=%q", configPath)

	if runenv.TraceEnabled(ctx, runenv.SubsystemTextQuerier) {
		runenv.Tracef(ctx, runenv.SubsystemTextQuerier, "userConf: %v\n", debug.IndentedJsonFmt(userConf))
	}
	querier.cmdBan = append([]string(nil), userConf.CmdBan...)
	querier.Raw = userConf.Raw
	output := userConf.Out
	if output == nil {
		output = runenv.From(ctx).Stdout()
	}
	querier.outputModeKnown = true
	querier.outputIsTerminal = utils.IsTerminalWriter(output)
	querier.structuredOutput = userConf.ResponseFormat != nil
	querier.shouldSaveReply = userConf.SaveReplyAsConv
	// The one seam of an ephemeral query (architecture/chat.md#ephemeral-queries):
	// it persists no conversation, holds its images in memory, and hands the
	// mode down to its workers.
	if userConf.Ephemeral {
		querier.shouldSaveReply = false
		querier.memoryImages = asset.NewMemoryStore(asset.NewStore(chat.AssetsDir(claiConfDir)))
		querier.workersEphemeral = true
	}
	querier.useLookback = userConf.UseLookback
	querier.lookbackCWD = userConf.LookbackCWD
	querier.tooling.outputRuneLimit = userConf.ToolOutputRuneLimit
	querier.tooling.maxCalls = userConf.MaxToolCalls
	querier.stoploss = userConf.Stoploss
	querier.runModel = userConf.Model
	querier.vendor, querier.modelVersion = vendor, modelVersion
	querier.summarizeConversations = userConf.SummarizeConversations
	querier.summaryModel = userConf.SummaryModel
	querier.summaryJoinTimeout = userConf.SummaryJoinTimeout
	// Agent-only runtime settings (slog logger, level, rune cap, recorder
	// hooks) ride one pointer (worklog 2026-08-15-agent-slog-output, D7). nil (the CLI and pkg/text paths) keeps
	// every channel disabled; the loose Configurations recorder fields no
	// longer exist.
	if userConf.AgentSettings != nil {
		querier.callUsageRecorder = userConf.AgentSettings.UsageRecorder
		querier.tooling.callRecorder = userConf.AgentSettings.ToolCallRecorder
		querier.agentSettings = userConf.AgentSettings
	}
	querier.out = output
	querier.imageTurn = userConf.ImageTurn
	// MCP server stderr lines follow the same display policy as the session:
	// rolling output buffers them into the window, raw/structured output keeps
	// only errors (on stderr, so stdout stays clean), and any other mode keeps
	// the legacy direct print.
	mcpMode := mcpLogModeFor(querier.debug, querier.outputIsTerminal, querier.Raw, querier.structuredOutput, utils.RollingOutputEnabled())
	querier.errOut = userConf.ErrOut
	if querier.errOut == nil {
		querier.errOut = runenv.From(ctx).Stderr()
	}
	querier.mcpSink = newMcpLogSinkTo(ctx, mcpMode, querier.errOut)
	if userConf.Out == nil {
		querier.json = newJSONDisplay(ctx)
	}
	if userConf.OutputIsTerminal == nil {
		// Only when unset (R2-09): a caller that already set this
		// explicitly (pkg/agent.WithOutputIsTerminal) must not have its
		// value clobbered by the querier's own writer-derived check, which
		// is always false for a library consumer's io.Discard writer.
		terminal := querier.outputIsTerminal
		userConf.OutputIsTerminal = &terminal
	}
	if userConf.ResponseFormat != nil {
		setter, ok := any(modelConf).(generic.ResponseFormatSetter)
		if !ok {
			return Querier[C]{}, diag.Errorf("model %q: %w: this vendor cannot honour -rf", userConf.Model, generic.ErrResponseFormatUnsupported)
		}
		setter.SetResponseFormat(toGenericResponseFormat(userConf.ResponseFormat))
	}

	err = modelConf.Setup()
	if err != nil {
		return Querier[C]{}, diag.Errorf("failed to setup model: %w", err)
	}

	if err := setupTooling(ctx, modelConf, &userConf, querier.mcpSink); err != nil {
		return Querier[C]{}, err
	}

	traceChatf(ctx, "post setup")
	currentUser, err := user.Current()
	if err == nil {
		querier.username = currentUser.Username
	} else {
		querier.username = "user"
	}
	traceChatf(ctx, "user is: %v", currentUser.Name)
	querier.Model = modelConf
	if runenv.TraceEnabled(ctx, runenv.SubsystemChat) {
		runenv.Tracef(ctx, runenv.SubsystemChat, "querier: %v,\n===\nmodels: %v\n", debug.IndentedJsonFmt(querier), debug.IndentedJsonFmt(modelConf))
	}
	querier.chat = userConf.InitialChat
	querier.systemPrompt = userConf.SystemPrompt
	traceChatf(ctx, "new querier chat attached chat_id=%q messages=%d system_prompt_len=%d", querier.chat.ID, len(querier.chat.Messages), len(querier.systemPrompt))
	// Persist the effective continuation shaping. An empty UseProfile means a
	// continuation keeps its existing stamp rather than erasing it, and a
	// profile the run recovered from a chat's stamp must not displace a stamp
	// the caller replaced with -p/-prp (explicit flag > stored chat value).
	if userConf.UseProfile != "" {
		// A profile the caller passed always replaces the chat's stamp; one
		// the run recovered from the stamp never blanks it.
		if userConf.ProfileFromCaller || querier.chat.Profile == "" {
			querier.chat.Profile = userConf.UseProfile
		}
	}
	querier.chat.Model = userConf.Model
	toolSelection := effectiveToolSelection(userConf)
	querier.chat.Tools = &toolSelection
	// One dimensions snapshot per interactive output session, bound to the
	// writer's fd: the observed size matches the file clai actually writes to
	// (R2-02). A non-terminal writer or a failed read yields the deterministic
	// dimensions.Fallback, so no width-aware path ever queries the terminal
	// again.
	querier.runCtx = ctx
	querier.dims = utils.SessionDimensions(output)
	querier.tooling.skillLoader = userConf.SkillLoader
	querier.tooling.base = userConf.BaseTools
	querier.tooling.offered = userConf.Offered

	costWarnf := func(format string, a ...any) {
		runenv.Failuref(ctx, runenv.SubsystemCostManager, format, a...)
	}
	if userConf.CostWarnf != nil {
		costWarnf = userConf.CostWarnf
	}
	var fetcher cost.ModelCatalogFetcher
	if fetcher == nil {
		openrouterAPIKey := os.Getenv("OPENROUTER_API_KEY")
		if openrouterAPIKey != "" {
			chatURL := openrouter.ChatURL
			if configured, ok := any(modelConf).(interface{ CompletionURL() string }); ok {
				chatURL = configured.CompletionURL()
			}
			openrouterCatalogFetcher, err := openrouter.NewModelCatalog(openrouterAPIKey, chatURL)
			if err != nil {
				// Cost accounting is ambient capability, not something the caller
				// named; a catalog that fails to init degrades the run's price
				// enrichment, never the run itself (worklog
				// 2026-09-05-error-propagation, S9).
				costWarnf("found OPENROUTER_API_KEY but failed to init catalog fetcher: %v", err)
			}
			if err == nil {
				fetcher = openrouterCatalogFetcher
			}
		}
	}
	costManager := new(cost.NewManager(fetcher, modelVersion, configPath))
	if userConf.CostWarnf != nil {
		costManager.SetWarnf(costWarnf)
	}
	costManager.SetModelResolver(func(_ pub_models.Chat) string {
		if modelNamer, ok := any(modelConf).(ModelNamer); ok {
			if modelName := strings.TrimSpace(modelNamer.ModelName()); modelName != "" {
				return modelName
			}
		}
		return modelVersion
	})
	rdyChan, errChan := costManager.Start(ctx)
	costDone := make(chan struct{})
	querier.costEnricher = newCostEnricher(ctx, costManager, costDone)
	querier.costEnricher.warnf = costWarnf
	logCostErrors := !misc.Truthy(os.Getenv("CLAI_DISABLE_COST_ERR_LOG_GOROUTINE"))
	go func() {
		defer close(costDone)
		for err := range errChan {
			if logCostErrors && ctx.Err() == nil && shouldReportCostError(err) {
				costWarnf("cost manager error: %v", err)
			}
		}
		<-rdyChan
	}()

	return querier, nil
}

// shouldReportCostError reports whether a cost manager error is worth a warning.
// A DebugError is a normal cold-catalog condition, so it surfaces only under
// the cost debug flag.
func shouldReportCostError(err error) bool {
	if _, ok := errors.AsType[cost.DebugError](err); ok {
		return debugflags.Enabled("COST_MANAGER")
	}
	return true
}
