// Package decidecmd is `clai decide`: it reads a questions document and the
// input, picks the decision model and its route, checks the document against
// the route's limits, asks once, and prints the reply. It never builds the
// chat querier, so nothing is persisted (architecture/decide.md).
package decidecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/baalimago/clai/internal"
	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/imageinput"
	"github.com/baalimago/clai/internal/runenv"
	"github.com/baalimago/clai/internal/stdio"
	"github.com/baalimago/clai/internal/utils"
	"github.com/baalimago/go_away_boilerplate/pkg/cmd"
)

const usageLine = "clai decide [-dm <model>] [-img <path>]... <questions-file> [input...]"

const helpText = `decide <questions-file> [input...]. Asks a decision model the questions in
<questions-file> about the input and prints the answers as one JSON line.
The input is the remaining arguments; piped stdin replaces {} in them, or is
appended. -img adds an image, on routes that take images. The document may
be 4 MiB, the input 32 MiB. Nothing is saved: no conversation, no reply
record, no tools, no profile.

The model is -dm, else decisionConfig.json's model. Its vendor family picks
the route: jev-* (TypeSafe), gemini* (Gemini Decisions), gpt* (OpenAI
Decisions) or or:<slug> (OpenRouter). When the config's model has no API key,
its ladder is walked before anything is sent; a -dm model without its key
exits 2, and a request that was sent is never retried on another model.

Questions document, version 1:
  {"version": 1, "questions": {
    "urgent": {"type": "noul", "instructions": "Is this urgent?",
               "criteria": {"true": "Users are blocked", "false": "Nobody is"}},
    "kind":   {"type": "choice", "instructions": "What kind of report is it?",
               "criteria": {"bug": "A defect", "feature": "A request"}},
    "risk":   {"type": "score", "instructions": "How risky is it?",
               "criteria": ["low", "medium", "high"]},
    "where":  {"type": "box", "instructions": "Where is the error dialog?"}}}
It is checked against the route's limits before it is sent.

Reply:
  {"type":"decision","version":1,"model":"<model that answered>",
   "answers":{"<id>":{"type":"noul","noul":p} | {"type":"choice",...}
     | {"type":"score",...} | {"type":"box",...} | {"type":"refusal"}},
   "usage":{"input_tokens":n,"output_tokens":n}|null,"cost_usd":n|null}
cost_usd is the usage times the price in the model's vendor config.

Exit status: 0 a reply; 1 a request was sent and failed (transport, HTTP
status, an unreadable reply); 2 nothing was sent, do not retry (an invalid
document for the route, an unknown or chat: model, no API key, an
unsupported image or box). 'clai decide -h' exits 0.

Examples:
  clai decide triage.json "The login page returns 500 since this morning"
  git log -1 | clai d -dm gemini-decision-1 triage.json
  clai decide -dm gpt-6-luna -img shot.png ui.json "Is this an error dialog?"
  clai decide -dm jev-latest /dev/fd/3 '{}' 3<questions.json <state.json`

// CommandDeps are decide's collaborators, injected by the composition root.
type CommandDeps struct {
	// ConfigDir is the config dir. decide reads it directly and never runs
	// the config prep, which migrates chat state.
	ConfigDir func() (string, error)
	// Routes are the vendor families, in match order.
	Routes []decision.Route
	// Collector reads -img and stdin images and builds the input text.
	Collector imageinput.ImageCollector
	// Getenv looks up the API keys; nil is os.Getenv.
	Getenv func(string) string
	// Client sends the requests; nil is decision.NewClient with its default
	// timeouts.
	Client *http.Client
}

// Flags are decide's flags.
type Flags struct {
	Model  internal.StringFlag
	Images internal.StringsFlag
}

func (f *Flags) Register(fs *flag.FlagSet) {
	f.Model.Register(fs, "Set the decision model; overrides decisionConfig.json's model.", "dm", "decision-model")
	f.Images.Register(fs, "Add an input image: a path or a glob, '~' allowed. Repeatable.", "img", "image")
}

// Command builds the decide command.
func Command(deps CommandDeps) *internal.Command {
	f := &Flags{}
	c := &internal.Command{
		Name:      "decide",
		Desc:      "Ask a decision model a questions document about the input",
		HelpText:  helpText,
		Register:  f.Register,
		CheckArgs: CheckArgs,
		// -img completes files; the first positional is the questions file,
		// and the input text after it completes nothing.
		CompleteFlagValueFn: internal.MediaFlagValues,
		CompleteArgsFn:      CompleteArgs,
	}
	c.OnRun = func(ctx context.Context, c *internal.Command) error {
		return deps.run(ctx, f, c.Args())
	}
	return c
}

// CompleteArgs completes the questions file, the first positional, as a
// file, and suppresses completion of the input text after it.
func CompleteArgs(args []string, partial string) []cmd.CompletionItem {
	if len(args) > 0 {
		return internal.SuppressArgs(args, partial)
	}
	return []cmd.CompletionItem{{Value: "__files__", Kind: cmd.CompletionKindFile}}
}

// CheckArgs refuses a bad flag or a missing questions file before dispatch,
// with exit status 2: nothing was sent.
func CheckArgs(args []string) error {
	fs := flag.NewFlagSet("decide", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	(&Flags{}).Register(fs)
	err := fs.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return nil
	case err != nil:
		return decision.Fail(decision.CodeInvalidInput, diag.Errorf("decide: %w; usage: %s", err, usageLine))
	case fs.NArg() == 0:
		return decision.Fail(decision.CodeInvalidInput, fmt.Errorf("decide: the questions file is missing; usage: %s", usageLine))
	}
	return nil
}

// MaxDocumentBytes caps the questions document. MaxInputBytes caps the input
// text and piped stdin, far above the largest route's limit (262,144 tokens)
// and the 20 MiB a piped image may take (architecture/decide.md).
const (
	MaxDocumentBytes = 4 << 20
	MaxInputBytes    = 32 << 20
)

// TooLargeError is a read that went over its cap.
type TooLargeError struct {
	What  string
	Limit int64
}

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("%s is larger than %d MiB", e.What, e.Limit>>20)
}

// readUpTo reads all of r, failing with *TooLargeError past limit bytes.
func readUpTo(r io.Reader, limit int64, what string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, diag.Errorf("read %s: %w", what, err)
	}
	if int64(len(data)) > limit {
		return nil, &TooLargeError{What: what, Limit: limit}
	}
	return data, nil
}

func (d CommandDeps) run(ctx context.Context, f *Flags, args []string) error {
	if len(args) < 2 {
		return decision.Fail(decision.CodeInvalidInput, fmt.Errorf("decide: the questions file is missing; usage: %s", usageLine))
	}
	data, err := readQuestionsFile(args[1])
	if err != nil {
		return decision.Fail(decision.CodeInvalidDocument, diag.Errorf("decide: %w", err))
	}
	questions, err := decision.ParseQuestions(data)
	if err != nil {
		return err
	}
	input, images, err := d.input(ctx, f.Images.Value(), args[2:])
	if err != nil {
		return err
	}
	return d.Decide(ctx, Invocation{Model: f.Model.Value(), Questions: questions, Input: input, Images: images})
}

// readQuestionsFile reads the document once, without seeking, so /dev/fd/N
// works, and never past MaxDocumentBytes.
func readQuestionsFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, diag.Errorf("read the questions document: %w", err)
	}
	data, err := readUpTo(f, MaxDocumentBytes, "the questions document")
	if closeErr := f.Close(); err == nil && closeErr != nil {
		err = diag.Errorf("close the questions document: %w", closeErr)
	}
	return data, err
}

func (d CommandDeps) input(ctx context.Context, imagePatterns, inputArgs []string) (string, []decision.Image, error) {
	invalid := func(err error) (string, []decision.Image, error) {
		return "", nil, decision.Fail(decision.CodeInvalidInput, diag.Errorf("decide: %w", err))
	}
	argBytes := 0
	for _, arg := range inputArgs {
		argBytes += len(arg)
	}
	if argBytes > MaxInputBytes {
		return invalid(&TooLargeError{What: "the input arguments", Limit: MaxInputBytes})
	}
	stdin, err := utils.PipedStdin(ctx)
	if err != nil {
		return invalid(err)
	}
	var piped []byte
	if stdin != nil {
		if piped, err = readUpTo(stdin, MaxInputBytes, "stdin"); err != nil {
			return invalid(err)
		}
	}
	collect := func(args []string) (imageinput.Collected, error) {
		var r io.Reader
		if stdin != nil {
			r = bytes.NewReader(piped)
		}
		return d.Collector.Collect(imageinput.CollectRequest{Context: ctx, Images: imagePatterns, Stdin: r, Args: args, StdinReplace: "{}"})
	}
	collected, err := collect(append([]string{"decide"}, inputArgs...))
	if errors.Is(err, utils.ErrNoPrompt) && len(inputArgs) == 0 {
		// No text: the images, from -img or a piped image, are the whole input.
		collected, err = collect([]string{"decide", ""})
	}
	noInput := decision.Fail(decision.CodeInvalidInput, errors.New("decide: no input; give it as arguments after the questions file or on stdin"))
	if errors.Is(err, utils.ErrNoPrompt) {
		return "", nil, noInput
	}
	if err != nil {
		return invalid(err)
	}
	images := make([]decision.Image, 0, len(collected.Images))
	for _, img := range collected.Images {
		images = append(images, decision.Image{Data: img.Data, MIME: img.MIME})
	}
	input := strings.TrimRight(collected.Prompt, " \t\r\n")
	if strings.TrimSpace(input) == "" && len(images) == 0 {
		return "", nil, noInput
	}
	return input, images, nil
}

// Invocation is one decision to compose and send. An empty Model is
// decisionConfig.json's model, the one case the ladder is walked; a named
// model is asked or refused.
type Invocation struct {
	Model     string
	Questions decision.Questions
	Input     string
	Images    []decision.Image
}

// Decide composes inv, sends it once and writes the reply to stdout.
func (d CommandDeps) Decide(ctx context.Context, inv Invocation) error {
	confDir, err := d.ConfigDir()
	if err != nil {
		return decision.Fail(decision.CodeConfig, diag.Errorf("decide: find the config dir: %w", err))
	}
	conf, err := loadConfig(ctx, confDir)
	if err != nil {
		return err
	}
	model, source := inv.Model, Named
	if model == "" {
		model, source = conf.Model, ConfigDefault
	}
	chosen, key, err := d.choose(ctx, conf, model, source)
	if err != nil {
		return err
	}
	vendor, err := loadVendorConfig(confDir, chosen.Wire, chosen.Route.Defaults(chosen.Wire))
	if err != nil {
		return err
	}
	if err := chosen.Route.Limits(chosen.Wire).Validate(inv.Questions, inv.Input, inv.Images); err != nil {
		return err
	}
	decider := chosen.Route.New(decision.DeciderConfig{Model: chosen.Wire, Key: key, URL: vendor.URL, Client: d.Client})
	reply, err := decider.Decide(ctx, decision.Request{Model: chosen.Wire, Input: inv.Input, Images: inv.Images, Questions: inv.Questions})
	if err != nil {
		return err
	}
	reply.CostUSD = vendor.Price.CostUSD(reply.Usage)
	line, err := json.Marshal(reply)
	if err != nil {
		return decision.Fail(decision.CodeBadReply, diag.Errorf("decide: encode the reply: %w", err))
	}
	// The reply is one JSON line in both formats: under -json it is already a
	// record, typed "decision".
	if _, err := runenv.From(ctx).Streams().RawWriter(stdio.Stdout).Write(append(line, '\n')); err != nil {
		return decision.Fail(decision.CodeWriteFailed, diag.Errorf("decide: write the reply to stdout: %w", err))
	}
	return nil
}

// Delegate answers `clai query -rf <file>` for a jev-* model for one release:
// questions is the file's json_schema.schema, the keyed questions map. The
// model is named, so a missing key exits 2 and never walks the ladder; the
// query path prints the deprecation notice (architecture/decide.md).
func (d CommandDeps) Delegate(ctx context.Context, model string, questions map[string]any, input string, images []decision.Image) error {
	doc, err := json.Marshal(map[string]any{"version": decision.DocumentVersion, "questions": questions})
	if err != nil {
		return decision.Fail(decision.CodeInvalidDocument, diag.Errorf("decide: encode the -rf questions: %w", err))
	}
	q, err := decision.ParseQuestions(doc)
	if err != nil {
		return err
	}
	return d.Decide(ctx, Invocation{Model: model, Questions: q, Input: input, Images: images})
}
