package text

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baalimago/clai/internal/runenv"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/display"
	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/present"
	"github.com/baalimago/clai/internal/tools"
	"github.com/baalimago/clai/internal/tools/mcp"
	"github.com/baalimago/clai/internal/utils"
	"github.com/baalimago/clai/pkg/claierr"
	pub_models "github.com/baalimago/clai/pkg/text/models"
	pkgtools "github.com/baalimago/clai/pkg/tools"
	"github.com/baalimago/go_away_boilerplate/pkg/debug"
	"github.com/baalimago/go_away_boilerplate/pkg/table"
)

type ToolDecision struct {
	PatchedCall         pub_models.Call
	SkipExecution       bool
	TreatAsReturnToUser bool
}

type toolExecutor[C models.StreamCompleter] struct {
	querier *Querier[C]
}

func (e toolExecutor[C]) Execute(ctx context.Context, session *QuerySession, call pub_models.Call) error {
	return e.ExecuteBatch(ctx, session, []pub_models.Call{call})
}

// ExecuteBatch records all calls from one model turn before producing any tool
// outputs. Responses may emit several function calls in one response; preserving
// that grouping is required when the full stateless input is replayed.
//
// Every call is preflighted against the stoploss controller before any tool
// side effect runs (R3-02): allowed calls are invoked only after the whole
// batch has been decided, and one tool result is emitted per call in original
// order, including refusals that return io.EOF (R2-02).
func (e toolExecutor[C]) ExecuteBatch(ctx context.Context, session *QuerySession, calls []pub_models.Call) error {
	if len(calls) == 0 {
		return nil
	}
	q := e.querier
	planned := make([]pub_models.Call, 0, len(calls))
	for _, call := range calls {
		if runenv.DebugEnabled(ctx, runenv.SubsystemCall) {
			runenv.Debugf(ctx, runenv.SubsystemCall, "call %s", tools.CallSummary(call))
		}
		if runenv.TraceEnabled(ctx, runenv.SubsystemCall) {
			runenv.Tracef(ctx, runenv.SubsystemCall, "received tool call: %v", debug.IndentedJsonFmt(call))
		}
		decision := q.decideToolCall(session, call)
		if decision.TreatAsReturnToUser || decision.SkipExecution {
			continue
		}
		planned = append(planned, decision.PatchedCall)
	}
	if len(planned) == 0 {
		return nil
	}
	session.SawAnyText = true
	plans := q.newStoploss().PreflightToolCallBudget(session, planned)
	if err := e.finalizeAssistantTextBeforeToolCall(ctx, session, planned[0]); err != nil {
		return diag.Errorf("finalize assistant text before tool call: %w", err)
	}
	// load_skill self-emits its assistant tool-call at execution time (the
	// trust prompt and the load error must precede the call echo, and a
	// failed load must not leave a dangling assistant call in the chat). To
	// keep immediate assistant→tool pairing in the model's emission order,
	// the batch is split into segments at each load_skill call: consecutive
	// non-skill calls keep the grouped emission, and each load_skill runs as
	// its own pair (R9-01). A hardStop plan must not end the batch early: the
	// assistant message already declared every call of the segment, so the
	// remaining plans must still emit their tool results before io.EOF is
	// returned, otherwise the persisted transcript carries a dangling
	// tool_call (R11-01). The io.EOF is therefore deferred until every plan
	// in the batch has emitted its result.
	pendingEOF := false
	var displayErrs []error
	fail := func(err error) error { return errors.Join(append(displayErrs, err)...) }
	for start := 0; start < len(plans); {
		if plans[start].call.Name == string(pub_models.LoadSkillTool) {
			if err := e.runPlannedCall(ctx, session, plans[start]); err != nil {
				return fail(err)
			}
			if plans[start].hardStop {
				pendingEOF = true
			}
			start++
			continue
		}
		end := start + 1
		for end < len(plans) && plans[end].call.Name != string(pub_models.LoadSkillTool) {
			end++
		}
		nonSkill := make([]pub_models.Call, 0, end-start)
		for _, plan := range plans[start:end] {
			nonSkill = append(nonSkill, plan.call)
		}
		if err := e.emitAssistantToolCalls(ctx, session, nonSkill); err != nil {
			return fail(err)
		}
		for _, plan := range plans[start:end] {
			if err := e.runPlannedCall(ctx, session, plan); err != nil {
				if _, ok := errors.AsType[*toolImageError](err); !ok {
					return fail(err)
				}
				displayErrs = append(displayErrs, err)
			}
			if plan.hardStop {
				pendingEOF = true
			}
		}
		start = end
	}
	if len(displayErrs) > 0 {
		return errors.Join(displayErrs...)
	}
	if pendingEOF {
		return io.EOF
	}
	return nil
}

// runPlannedCall executes one preflighted tool call and emits its tool result.
// Refused calls never reach their implementation: the ladder text is emitted
// as the tool result instead (R2-01). A refused load_skill still emits its
// assistant tool-call so the exchange stays valid (R2-02).
func (e toolExecutor[C]) runPlannedCall(ctx context.Context, session *QuerySession, plan toolCallBudgetPlan) error {
	defer func() { clear(e.querier.imageDetails) }()
	if plan.allowed && e.unoffered(plan.call.Name) {
		plan.allowed, plan.out = false, plan.prefix+tools.UnknownToolCall(plan.call.Name)
	}
	if !plan.allowed {
		if plan.call.Name == string(pub_models.LoadSkillTool) {
			if err := e.emitAssistantToolCall(ctx, session, plan.call); err != nil {
				return err
			}
		}
		return e.emitToolResult(ctx, session, plan.call, plan.out)
	}
	if plan.call.Name == string(pub_models.LoadSkillTool) {
		return e.executeLoadSkill(ctx, session, plan.call)
	}
	q := e.querier
	out := ""
	var parts []pub_models.Part
	if isLookbackTool(plan.call.Name) {
		if !q.useLookback {
			out = fmt.Sprintf("ERROR: %s requested but lookback is disabled for this run (enable with -lb/-lookback)", plan.call.Name)
		} else if res, err := e.runLookbackTool(ctx, plan.call); err != nil {
			out = "ERROR: " + err.Error()
		} else {
			out = res
		}
	} else {
		startedAt := time.Now()
		out, parts = e.invokeToolCallParts(ctx, plan.call)
		if err := e.recordToolCall(ctx, plan.call.Name, startedAt, out); err != nil {
			return err
		}
	}
	if parts != nil {
		return e.emitToolResultParts(ctx, session, plan.call, plan.prefix, out, parts)
	}
	return e.emitToolResult(ctx, session, plan.call, plan.prefix+out)
}

// unoffered reports whether name is a tool this run never offered its model.
// Such a call executes nothing, whatever the name: a built-in, load_skill or
// a lookback tool. Two calls keep the failure they already had, which runs
// nothing either: a lookback call while lookback is disabled is refused
// naming the flag, and load_skill without a skill loader fails the run.
func (e toolExecutor[C]) unoffered(name string) bool {
	if isLookbackTool(name) && !e.querier.useLookback {
		return false
	}
	if name == string(pub_models.LoadSkillTool) && e.querier.tooling.skillLoader == nil {
		return false
	}
	_, offered := e.querier.tooling.offered.Get(name)
	return !offered
}

// mcpConnectionResolver is implemented by an MCP tool (internal/tools/mcp's
// unexported *mcpTool, matched structurally: its ResolveForCall method is
// public). It exposes the Connector's typed resolution outcome, which
// tools.Run would otherwise fold into a string before a mid-run
// authorization wait could ever be recognised (worklog
// 2026-10-02-mcp-connection-cost, phase 6).
type mcpConnectionResolver interface {
	ResolveForCall(ctx context.Context) (serverName string, resolver mcp.AuthResolver, authTimeout time.Duration, err error)
}

// invokeToolCall is the one place a model's call reaches a tool, extended to
// surface and bound a mid-run authorization wait (D20, D22) before the
// generic dispatch folds every error into a string. Only a tool this run
// offered (q.tooling.offered) is ever consulted: the process-global registry
// is not reachable from here, so the lookup can never reach an unoffered
// built-in, nor a tool whose connection is a
// model-reachable input rather than a fixed property of the server config
// (D23 — the wait is raised solely by a component that cannot proceed
// without a credential, never by a tool or a model request).
func (e toolExecutor[C]) invokeToolCall(ctx context.Context, call pub_models.Call) string {
	out, _ := e.invokeToolCallParts(ctx, call)
	return out
}

// invokeToolCallParts is invokeToolCall that also returns a PartsCaller's parts when
// they hold an image (Run.5). The string is always tools.Run's output.
func (e toolExecutor[C]) invokeToolCallParts(ctx context.Context, call pub_models.Call) (string, []pub_models.Part) {
	q := e.querier
	callCtx := pkgtools.WithCmdBanContext(ctx, q.cmdBan)
	if q.workersEphemeral {
		callCtx = pkgtools.WithEphemeralContext(callCtx)
	}
	tool, offered := q.tooling.offered.Get(call.Name)
	if !offered {
		return tools.UnknownToolCall(call.Name), nil
	}
	if resolver, ok := tool.(mcpConnectionResolver); ok {
		if out, handled := e.resolveMcpAuthWait(callCtx, resolver); handled {
			return out, nil
		}
	}
	caller, ok := tool.(pub_models.PartsCaller)
	if !ok {
		return tools.Run(callCtx, tool, call), nil
	}
	capture := &partsCapture{PartsCaller: caller}
	out := tools.Run(callCtx, capture, call)
	if !holdsImage(capture.parts) {
		return out, nil
	}
	return out, capture.parts
}

// resolveMcpAuthWait pre-resolves an MCP tool's connection. handled is false
// whenever the normal dispatch path should run as usual: a nil error, or an
// error unrelated to authorization. An authorization challenge is instead
// resolved here, outside any connector resolution (D20): the auth-pending
// signal is raised, the wait runs up to the server's resolved auth-timeout
// bound with nothing else enclosing it, and a successful wait triggers
// exactly one further resolution with fresh bounds. Every
// authorization-challenge outcome returns handled true, so the caller never
// has to re-derive what happened.
func (e toolExecutor[C]) resolveMcpAuthWait(ctx context.Context, resolver mcpConnectionResolver) (string, bool) {
	serverName, authResolver, authTimeout, err := resolver.ResolveForCall(ctx)
	var challenge *claierr.AuthChallengeError
	if !errors.As(err, &challenge) {
		return "", false
	}
	hasResolver := authResolver != nil
	if authTimeout <= 0 {
		return actionableAuthResult(serverName, hasResolver), true
	}

	var done func()
	if sink := e.querier.mcpSink; sink != nil {
		done = sink.AuthPending(serverName)
	}
	waitCtx, cancel := context.WithTimeout(ctx, authTimeout)
	defer cancel()

	var waitErr error
	if hasResolver {
		waitErr = authResolver.ResolveChallenge(waitCtx, challenge)
	} else {
		// Nothing to drive: the only lever on a command-based server's
		// prompt is time, and there is no signal to tell the wait apart
		// from an ordinary expiry (D37): every no-resolver wait ends the
		// same way a resolver's own timed-out attempt would, with no
		// retry. waitCtx.Err() is DeadlineExceeded on its own bound firing
		// and Canceled when ctx ended it first; the ctx.Err() check below
		// reports cancellation before this is ever read.
		<-waitCtx.Done()
		waitErr = waitCtx.Err()
	}
	if done != nil {
		done()
	}

	if ctx.Err() != nil {
		return fmt.Sprintf("ERROR: mcp server %q: authorization wait cancelled: %v", serverName, ctx.Err()), true
	}
	if errors.Is(waitErr, context.DeadlineExceeded) {
		// Expired: the actionable result is the whole answer. No further
		// resolution is attempted — "exactly one further resolution" is
		// reserved for a wait that actually resolved (D20, D37).
		return actionableAuthResult(serverName, hasResolver), true
	}
	if waitErr != nil {
		return fmt.Sprintf("ERROR: mcp server %q: authorization failed: %v", serverName, waitErr), true
	}

	_, _, _, retryErr := resolver.ResolveForCall(ctx)
	if retryErr != nil {
		if _, ok := errors.AsType[*claierr.AuthChallengeError](retryErr); ok {
			return actionableAuthResult(serverName, hasResolver), true
		}
		return fmt.Sprintf("ERROR: mcp server %q: %v", serverName, retryErr), true
	}
	// Resolved: fall through to the normal dispatch path. The Connector is
	// now memoised, so tools.Run's own resolution is a cheap replay,
	// not a second real attempt.
	return "", false
}

// actionableAuthResult is the fixed tool-result string a mid-run
// authorization wait degrades to, reusing the ERROR: convention
// tools.Run already produces for a failed call rather than
// introducing a new tool-result shape. hasResolver distinguishes an
// endpoint-based server, which "clai mcp auth" can actually authorize,
// from a command-based one, which the subcommand refuses (R1-08): the
// advice must not point the operator at a command guaranteed to fail for
// the transport that reaches this path most often.
func actionableAuthResult(serverName string, hasResolver bool) string {
	if hasResolver {
		return fmt.Sprintf("ERROR: mcp server %q needs authorization; run: clai mcp auth %s", serverName, serverName)
	}
	return fmt.Sprintf("ERROR: mcp server %q needs authorization; it is a command-based server prompting on its own stderr output — %q only works for a url-based server", serverName, "clai mcp auth")
}

// recordToolCall reports one executed tool invocation to the configured
// recorder. A nil recorder keeps the noop path; a recorder error is reported
// through the frame-safe warning writer and never propagated — telemetry must
// not break the agent loop. The consumer owns the recorder and observes its own
// failures (worklog 2026-09-05-error-propagation, S11: never-abort contract).
// The warning write itself may fail: that is a display failure, and the caller
// aborts instead of continuing over a desynced frame.
func (e toolExecutor[C]) recordToolCall(ctx context.Context, name string, startedAt time.Time, out string) error {
	rec := e.querier.tooling.callRecorder
	if rec == nil {
		return nil
	}
	if err := rec.RecordToolCall(ctx, ToolCall{
		Name:       name,
		StartedAt:  startedAt,
		FinishedAt: time.Now(),
		Err:        toolCallError(name, out),
	}); err != nil {
		if warnErr := e.querier.warnf("failed to record tool call: %v", err); warnErr != nil {
			return diag.Errorf("report tool call recorder failure: %w", warnErr)
		}
	}
	return nil
}

// toolCallError derives a tool failure from its output string, naming the
// tool that failed. tools.Invoke folds errors into the output using the
// "ERROR: " convention, so the recorder observes failures without changing
// Invoke's signature. The tool name keeps the recorded error readable when
// recorders aggregate calls across tools (worklog
// 2026-09-05-error-propagation, phase 8, E5).
func toolCallError(name, out string) error {
	if after, ok := strings.CutPrefix(out, "ERROR: "); ok {
		return fmt.Errorf("tool %q failed: %s", name, after)
	}
	return nil
}

// emitAssistantToolCall prints the user-facing assistant tool-call turn and
// appends the model-safe version to the chat history. The model-safe message
// omits the PrettyPrint content so the model does not learn the "Call: ..."
// text format, which causes hallucinations.
func (e toolExecutor[C]) emitAssistantToolCall(ctx context.Context, session *QuerySession, call pub_models.Call) error {
	return e.emitAssistantToolCalls(ctx, session, []pub_models.Call{call})
}

func (e toolExecutor[C]) emitAssistantToolCalls(ctx context.Context, session *QuerySession, calls []pub_models.Call) error {
	q := e.querier
	if len(calls) == 0 {
		return nil
	}
	modelSafe := pub_models.Message{
		Role:      "assistant",
		ToolCalls: calls,
	}
	if images := session.takeStepImages(); len(images) > 0 {
		modelSafe.Parts = withStepImages("", images)
	}
	for _, call := range calls {
		// One tool_call record per declared call (worklog 2026-08-15-agent-slog-output, Phase 3). The model-safe
		// message carries the raw call; the log carries the human-facing
		// PrettyPrint text and the tool name.
		q.logMessage(ctx, "tool_call", call.PrettyPrint(), call.Name)
		if modelSafe.ReasoningContent == "" {
			modelSafe.ReasoningContent = call.ReasoningContent
		}
		if len(modelSafe.ReasoningItems) == 0 && len(call.ReasoningItems) > 0 {
			// Carry sealed reasoning continuity from the normalized call onto the
			// assistant turn. Empty for other vendors.
			modelSafe.ReasoningItems = call.ReasoningItems
		}
		if q.json.active() {
			if !q.structuredOutput {
				_ = q.jsonTranscript().ReportToolCall(jsonToolCall(call))
			}
		} else if !q.debug && !q.structuredOutput {
			if q.rawDisplay() {
				display := pub_models.Message{Role: "assistant", Content: call.PrettyPrint(), ToolCalls: []pub_models.Call{call}, ReasoningContent: call.ReasoningContent}
				if err := utils.AttemptPrettyPrint(q.transcriptOut(), display, q.username, q.rawDisplay()); err != nil {
					return diag.Errorf("pretty print raw assistant tool call: %w", err)
				}
			}
		}
	}
	session.Chat.Messages = append(session.Chat.Messages, modelSafe)
	return nil
}

// emitToolResult bounds the output, appends it as the tool-result turn, prints
// it, and resets pending text — the shared tail of every tool-call exchange.
func (e toolExecutor[C]) emitToolResult(ctx context.Context, session *QuerySession, call pub_models.Call, out string) error {
	q := e.querier
	displayOut := out
	out = limitToolOutput(out, q.tooling.outputRuneLimit)
	if out == "" {
		out = fmt.Sprintf("<NO-OUTPUT> tool %s completed successfully but produced no stdout/stderr.", call.Name)
		displayOut = out
	}
	return e.appendToolResult(ctx, session, call, pub_models.Message{Role: "tool", Content: out, ToolCallID: call.ID}, displayOut, out)
}

// emitToolResultParts appends a tool result that holds an image as Parts, then
// presents the images the tool generated (Run.5, I7).
func (e toolExecutor[C]) emitToolResultParts(ctx context.Context, session *QuerySession, call pub_models.Call, prefix, out string, parts []pub_models.Part) error {
	q := e.querier
	limit := q.tooling.outputRuneLimit
	kept := make([]pub_models.Part, 0, len(parts)+1)
	if prefix != "" {
		kept = append(kept, pub_models.TextPart{Text: prefix})
	}
	// display is parts with the stored images and the tool's text unbounded.
	display := make([]pub_models.Part, 0, len(parts))
	var generated []pub_models.ImagePart
	for _, p := range parts {
		switch part := p.(type) {
		case pub_models.TextPart:
			kept = append(kept, pub_models.TextPart{Text: limitToolOutput(part.Text, limit)})
			display = append(display, part)
		case pub_models.ImagePart:
			if part.Origin == pub_models.OriginGenerated && part.Asset == "" {
				stored, err := storeImage(q.imageWiring().Store, part)
				if err != nil {
					storeErr := diag.Errorf("store image: %w", err)
					if emitErr := e.emitToolResult(ctx, session, call, prefix+"ERROR: "+storeErr.Error()); emitErr != nil {
						return emitErr
					}
					return &toolImageError{tool: call.Name, err: storeErr}
				}
				part = stored
			}
			if part.Origin == pub_models.OriginGenerated {
				generated = append(generated, part)
			}
			kept = append(kept, part)
			display = append(display, part)
		default:
			kept = append(kept, p)
			display = append(display, p)
		}
	}
	msg := pub_models.Message{Role: "tool", Parts: kept, ToolCallID: call.ID}
	rebus := callRebus(call)
	if len(generated) == 0 || q.rawDisplay() || q.debug || !q.presentsImages() {
		if err := e.appendToolResult(ctx, session, call, msg, prefix+out, limitToolOutput(prefix+out, limit)); err != nil {
			return err
		}
		for _, img := range generated {
			if err := q.presentImage(img, rebus, q.takeImageDetails(img), false); err != nil {
				return &toolImageError{tool: call.Name, err: err}
			}
		}
		return nil
	}
	e.recordToolResult(ctx, session, call, msg, prefix+out)
	shown := make([]present.Shown, 0, len(generated))
	for _, img := range generated {
		s, err := q.shownFor(img, rebus, q.takeImageDetails(img))
		if err != nil {
			return &toolImageError{tool: call.Name, err: err}
		}
		shown = append(shown, s)
	}
	if err := q.printImageToolBlock(call, prefix, display, shown); err != nil {
		return &toolImageError{tool: call.Name, err: err}
	}
	return nil
}

// toolImageError is a failure with a tool's images after its result is in the chat, so
// the rest of the batch still runs (Run.5).
type toolImageError struct {
	tool string
	err  error
}

func (e *toolImageError) Error() string {
	return fmt.Sprintf("images generated by %s: %v", e.tool, e.err)
}

func (e *toolImageError) Unwrap() error { return e.err }

// appendToolResult appends outMsg as the tool-result turn and shows it: displayOut
// is what a raw display prints, shown what the activity display shows.
func (e toolExecutor[C]) appendToolResult(ctx context.Context, session *QuerySession, call pub_models.Call, outMsg pub_models.Message, displayOut, shown string) error {
	q := e.querier
	e.recordToolResult(ctx, session, call, outMsg, displayOut)
	if q.json.active() {
		if !q.structuredOutput {
			_ = q.jsonTranscript().ReportToolResult(display.ToolResult{Name: call.Name, Output: shown})
		}
	} else if !q.structuredOutput {
		if q.rawDisplay() {
			printMsg := pub_models.Message{Role: outMsg.Role, Content: displayOut, ToolCallID: outMsg.ToolCallID}
			if err := utils.AttemptPrettyPrint(q.transcriptOut(), printMsg, "tool", q.rawDisplay()); err != nil {
				return diag.Errorf("pretty print raw tool output: %w", err)
			}
		} else if !q.debug {
			if err := q.appendToolActivity(call, shown); err != nil {
				return diag.Errorf("print tool output: %w", err)
			}
		}
	}
	session.ResetPendingText()
	return nil
}

// recordToolResult logs a tool result and appends it to the chat.
func (e toolExecutor[C]) recordToolResult(ctx context.Context, session *QuerySession, call pub_models.Call, outMsg pub_models.Message, displayOut string) {
	// One tool_result record per emitted result (worklog 2026-08-15-agent-slog-output, Phase 3).
	e.querier.logMessage(ctx, "tool_result", displayOut, call.Name)
	session.Chat.Messages = append(session.Chat.Messages, outMsg)
	if p := e.querier.loopProgress; p != nil {
		p.ToolCalls = append(p.ToolCalls, newRunToolCall(call.Name, outMsg))
	}
}

func (e toolExecutor[C]) executeLoadSkill(ctx context.Context, session *QuerySession, call pub_models.Call) error {
	q := e.querier
	if q.tooling.skillLoader == nil {
		return fmt.Errorf("load_skill requested but skills are unavailable")
	}
	var skillName, rawArgs string
	if call.Inputs != nil {
		if v, ok := (*call.Inputs)["skill"].(string); ok {
			skillName = v
		}
		if v, ok := (*call.Inputs)["arguments"].(string); ok {
			rawArgs = v
		}
	}
	loaded, err := q.tooling.skillLoader.LoadSkill(ctx, skillName, rawArgs, q.tooling.base)
	if err != nil {
		return err
	}
	if loaded.ActivationErr != "" {
		if err := e.emitAssistantToolCall(ctx, session, call); err != nil {
			return err
		}
		return e.emitToolResult(ctx, session, call, "ERROR: "+loaded.ActivationErr)
	}
	if len(loaded.ActiveTools) > 0 {
		q.tooling.base = loaded.ActiveTools
	}
	if len(loaded.EnabledTools) > 0 {
		toolBox, ok := any(q.Model).(models.ToolBox)
		if !ok {
			return fmt.Errorf("trusted skill enabled tools but the model has no tool box")
		}
		for _, name := range loaded.EnabledTools {
			tool, exists := loaded.ActiveTools[name]
			if !exists {
				continue
			}
			if _, offered := q.tooling.offered.Get(name); offered {
				continue
			}
			q.tooling.offer(toolBox, tool)
		}
		loaded.Warnings = append(loaded.Warnings, "skill enabled local tools: "+strings.Join(loaded.EnabledTools, ", "))
	}
	content := loaded.RenderedBody
	userVisibleContent := loaded.UserVisibleBody
	if strings.TrimSpace(userVisibleContent) == "" {
		userVisibleContent = loaded.RenderedBody
	}
	if !q.rawDisplay() {
		userVisibleContent = formatSkillOutputForDisplay(loaded)
	}
	if len(loaded.Warnings) > 0 {
		body := strings.TrimSpace(userVisibleContent)
		userVisibleContent = "Warnings:\n- " + strings.Join(loaded.Warnings, "\n- ")
		if body != "" {
			userVisibleContent = body + "\n\n" + userVisibleContent
		}
	}
	// The load_skill result record carries the final display body, after the
	// warnings are folded in (worklog 2026-08-15-agent-slog-output, Phase 3).
	q.logMessage(ctx, "tool_result", userVisibleContent, string(pub_models.LoadSkillTool))
	if err := e.emitAssistantToolCall(ctx, session, call); err != nil {
		return err
	}
	// Skill bodies are persisted and displayed in full (no output limit, no
	// display shortening): the loaded skill IS the instruction set.
	outMsg := pub_models.Message{Role: "tool", Content: content, ToolCallID: call.ID}
	session.Chat.Messages = append(session.Chat.Messages, outMsg)
	if q.json.active() {
		if !q.structuredOutput {
			_ = q.jsonTranscript().ReportToolResult(display.ToolResult{Name: call.Name, Output: content})
		}
	} else if !q.debug && !q.structuredOutput {
		printMsg := outMsg
		printMsg.Content = userVisibleContent
		if q.rawDisplay() {
			if err := utils.AttemptPrettyPrint(q.transcriptOut(), printMsg, "tool", q.rawDisplay()); err != nil {
				return diag.Errorf("pretty print raw skill output: %w", err)
			}
		} else if err := q.appendToolActivity(call, printMsg.Content); err != nil {
			return diag.Errorf("print skill output: %w", err)
		}
	}
	session.ResetPendingText()
	return nil
}

func (q *Querier[C]) appendToolActivity(call pub_models.Call, content string) error {
	if !utils.RollingOutputEnabled() {
		if err := utils.PrintToolActivity(q.out, call, content, q.dims.Width, utils.ToolOutputRows()); err != nil {
			return diag.Errorf("print tool activity: %w", err)
		}
		q.line, q.lineCount = "", 0
		return nil
	}
	if err := q.drainMcpLogs(); err != nil {
		return diag.Errorf("drain mcp logs before tool activity: %w", err)
	}
	q.ensureActivityViewport().AppendTool(call, utils.SummarizeAsyncToolResult(call.Name, content), utils.ToolOutputRows())
	if err := q.activityViewport.Render(q.out); err != nil {
		return diag.Errorf("render activity viewport: %w", err)
	}
	return nil
}

func formatSkillOutputForDisplay(loaded LoadedSkillRuntime) string {
	content := strings.TrimSpace(loaded.RenderedBody)
	length := utf8.RuneCountInString(content)
	approxTokens := (length + 3) / 4
	return fmt.Sprintf(
		"Name: %s\nDescription: %s\nLength: %d chars\nEstimated tokens: ~%d",
		loaded.Name,
		strings.TrimSpace(loaded.Description),
		length,
		approxTokens,
	)
}

func (e toolExecutor[C]) finalizeAssistantTextBeforeToolCall(ctx context.Context, session *QuerySession, call pub_models.Call) error {
	if session == nil {
		return errors.New("session is nil")
	}
	pending := session.PendingTextString()
	if pending == "" {
		return nil
	}
	q := e.querier
	if q.usesActivityViewport() {
		return e.finalizeAssistantTextRolling(ctx, session, pending, call)
	}
	return e.finalizeAssistantTextPlain(ctx, session, pending, call)
}

// finalizeAssistantTextPlain finalizes assistant prose for non-rolling
// display: the streamed text is cleared and re-printed as one proper message
// above the upcoming tool activity. Echoed tool-call text is dropped.
func (e toolExecutor[C]) finalizeAssistantTextPlain(ctx context.Context, session *QuerySession, pending string, call pub_models.Call) error {
	q := e.querier
	if !q.rawDisplay() && !q.structuredOutput && !q.debug && q.dims.Width > 0 {
		utils.UpdateMessageTerminalMetadata(pending, &session.Line, &session.LineCount, q.dims.Width)
		rowsToClear := session.LineCount - 1
		if q.activityViewport != nil {
			rowsToClear += q.activityViewport.DetachRenderedRegion()
		}
		if err := table.ClearTermTo(q.out, rowsToClear); err != nil {
			return diag.Errorf("clear streamed assistant text before tool call: %w", err)
		}
	}
	if isEchoedToolCallText(pending, call) {
		session.ResetPendingText()
		q.fullMsg = ""
		q.line = ""
		q.lineCount = 0
		return nil
	}
	// Finalized, non-echoed prose is one completed assistant message (worklog 2026-08-15-agent-slog-output, Phase 3).
	q.logMessage(ctx, "assistant", pending, "")
	session.ResetPendingText()
	session.FinalAssistantText = pending
	session.finalTextShown = !q.structuredOutput && (!q.debug || !q.rawDisplay())
	q.fullMsg = pending
	q.line = ""
	q.lineCount = 0
	displayMsg := utils.PrepareDisplayMessage(pub_models.Message{
		Role:    "assistant",
		Content: pending,
	})
	if !q.rawDisplay() && !q.structuredOutput {
		if q.dims.Width > 0 {
			utils.UpdateMessageTerminalMetadata(displayMsg.Content, &q.line, &q.lineCount, q.dims.Width)
		} else {
			fmt.Fprintln(q.out)
		}
		utils.AttemptPrettyPrint(q.out, displayMsg, q.username, q.rawDisplay())
	}
	session.Line = q.line
	session.LineCount = q.lineCount
	return nil
}

// finalizeAssistantTextRolling finalizes assistant prose while the rolling
// window is active. The prose already lives inside the window (or is moved
// into it), so nothing is re-printed outside the window. Echoed tool-call text
// is dropped from the window and the transcript.
func (e toolExecutor[C]) finalizeAssistantTextRolling(ctx context.Context, session *QuerySession, pending string, call pub_models.Call) error {
	q := e.querier
	q.ensureActivityViewport()
	if isEchoedToolCallText(pending, call) {
		// The model echoed its own tool call as prose. Remove it from the
		// window when it was streamed there, or clear the direct print when
		// the window did not exist yet.
		if q.activityViewport.RemoveTextBlock() > 0 {
			if err := q.activityViewport.Render(q.out); err != nil {
				return diag.Errorf("render activity viewport after dropping echoed tool call: %w", err)
			}
		} else if q.dims.Width > 0 {
			utils.UpdateMessageTerminalMetadata(pending, &session.Line, &session.LineCount, q.dims.Width)
			if err := table.ClearTermTo(q.out, session.LineCount-1); err != nil {
				return diag.Errorf("clear echoed tool call text: %w", err)
			}
		}
		session.ResetPendingText()
		q.fullMsg = ""
		q.line = ""
		q.lineCount = 0
		return nil
	}
	// Finalized, non-echoed prose is one completed assistant message (worklog 2026-08-15-agent-slog-output, Phase 3).
	q.logMessage(ctx, "assistant", pending, "")
	if !q.activityViewport.TextBlockActive() {
		// The prose was streamed before any activity created the window. Move
		// it inside the window instead of leaving it outside it.
		if q.dims.Width > 0 {
			utils.UpdateMessageTerminalMetadata(pending, &session.Line, &session.LineCount, q.dims.Width)
			if err := table.ClearTermTo(q.out, session.LineCount-1); err != nil {
				return diag.Errorf("clear streamed assistant text before tool call: %w", err)
			}
		}
		q.activityViewport.AppendText(pending)
		if err := q.activityViewport.Render(q.out); err != nil {
			return diag.Errorf("render activity viewport: %w", err)
		}
	}
	session.ResetPendingText()
	session.FinalAssistantText = pending
	session.finalTextShown = true
	q.fullMsg = pending
	q.line = ""
	q.lineCount = 0
	return nil
}

func isEchoedToolCallText(pending string, call pub_models.Call) bool {
	return strings.TrimSpace(pending) == strings.TrimSpace(call.PrettyPrint())
}

// HandedBackError is a step that handed every tool call back unrun and left no answer.
type HandedBackError struct {
	Calls []string
}

func (e *HandedBackError) Error() string {
	return fmt.Sprintf("the model handed back its tool calls (%s) without an answer; they were not run", strings.Join(e.Calls, ", "))
}

// handedBackCalls are the names of calls, when every one of them is handed back unrun.
func (q *Querier[C]) handedBackCalls(session *QuerySession, calls []pub_models.Call) []string {
	names := make([]string, 0, len(calls))
	for _, call := range calls {
		decision := q.decideToolCall(session, call)
		if !decision.TreatAsReturnToUser && !decision.SkipExecution {
			return nil
		}
		names = append(names, call.Name)
	}
	return names
}

func (q *Querier[C]) decideToolCall(session *QuerySession, call pub_models.Call) ToolDecision {
	if session.LikelyGeminiPreview || q.checkIfGemini3Preview(call) {
		session.LikelyGeminiPreview = true
		if call.ExtraContent == nil {
			return ToolDecision{
				PatchedCall:         call,
				SkipExecution:       true,
				TreatAsReturnToUser: true,
			}
		}
	}
	call.Patch()
	return ToolDecision{PatchedCall: call}
}
