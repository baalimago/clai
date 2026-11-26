package decidecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/baalimago/clai/internal/apikey"
	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/decision/decisiontest"
	decisionroute "github.com/baalimago/clai/internal/decision/route"
	"github.com/baalimago/clai/internal/imageinput"
	"github.com/baalimago/clai/internal/jsonl"
	"github.com/baalimago/clai/internal/runenv"
	"github.com/baalimago/clai/internal/stdio"
	"github.com/baalimago/clai/internal/testenv"
	"github.com/baalimago/clai/internal/utils"
	"github.com/baalimago/clai/pkg/diagnostic"
)

func TestMain(m *testing.M) { testenv.Main(m) }

const triage = `{"version": 1, "questions": {
  "urgent": {"type": "noul", "instructions": "Is this urgent?"},
  "kind": {"type": "choice", "instructions": "Which kind?", "criteria": {"bug": "A defect", "feature": "A request"}}}}`

type notices struct {
	mu     sync.Mutex
	events []diagnostic.Event
}

func (n *notices) Report(_ context.Context, e diagnostic.Event) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, e)
	return nil
}

func (n *notices) text() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	var lines []string
	for _, e := range n.events {
		lines = append(lines, e.Type+": "+e.Message)
	}
	return strings.Join(lines, "\n")
}

type run struct {
	ctx     context.Context
	stdout  *bytes.Buffer
	notices *notices
}

// newRun is a run's Env: stdin is a pipe holding stdin, or a terminal when
// stdin is empty.
func newRun(stdin string) run {
	r := run{stdout: &bytes.Buffer{}, notices: &notices{}}
	streams := stdio.New(stdio.Config{Format: jsonl.FormatText, Stdin: strings.NewReader(stdin), Stdout: r.stdout, Stderr: &bytes.Buffer{}, StdinTerminal: stdin == ""})
	r.ctx = runenv.With(context.Background(), runenv.New(runenv.Config{Streams: streams, Reporter: r.notices}))
	return r
}

// fake is a vendor family whose Decider records what it was asked.
type fake struct {
	family, prefix, env string
	price               *decision.Price
	limits              decision.Limits
	reply               decision.Reply
	err                 error
	mu                  sync.Mutex
	got                 []decision.Request
	cfg                 []decision.DeciderConfig
}

func (f *fake) Decide(_ context.Context, req decision.Request) (decision.Reply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, req)
	return f.reply, f.err
}

func (f *fake) route() decision.Route {
	return decision.Route{
		Family: f.family, Pattern: f.prefix + "*", KeyEnv: f.env,
		Match:       func(m string) (string, bool) { return strings.TrimPrefix(m, "x:"), strings.HasPrefix(m, f.prefix) },
		NonDecision: func(w string) bool { return strings.Contains(w, "chatty") },
		Defaults: func(w string) decision.VendorDefaults {
			return decision.VendorDefaults{File: f.family + "_decision_" + w + ".json", URL: "https://" + f.family + ".example/decide", Price: f.price}
		},
		Limits: func(string) decision.Limits { return f.limits },
		New: func(cfg decision.DeciderConfig) decision.Decider {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.cfg = append(f.cfg, cfg)
			return f
		},
	}
}

func (f *fake) asked() []decision.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]decision.Request(nil), f.got...)
}

func answered(model string) decision.Reply {
	return decision.Reply{
		Model:   model,
		Answers: []decision.Answer{{ID: "urgent", Type: decision.AnswerNoul, Noul: 0.9}, {ID: "kind", Type: decision.AnswerRefusal}},
		Usage:   &decision.Usage{InputTokens: 1000, OutputTokens: 5},
	}
}

type world struct {
	confDir string
	env     map[string]string
	jev     *fake
	gem     *fake
	deps    CommandDeps
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{
		confDir: t.TempDir(),
		env:     map[string]string{"JEV_KEY": "j", "GEM_KEY": "g"},
		jev:     &fake{family: "jev", prefix: "jev-", env: "JEV_KEY", price: &decision.Price{InputUSDPerToken: 4.2e-8}, limits: decision.Limits{Route: "jev", ChoiceMin: 1}, reply: answered("jev-1.14.0")},
		gem:     &fake{family: "gemini", prefix: "gemini", env: "GEM_KEY", limits: decision.Limits{Route: "gemini", ChoiceMin: 2, InstructionsRequired: true}, reply: answered("gemini-decision-1")},
	}
	w.deps = CommandDeps{
		ConfigDir: func() (string, error) { return w.confDir, nil },
		Routes:    []decision.Route{w.jev.route(), w.gem.route()},
		Collector: imageinput.New(),
		Getenv:    func(k string) string { return w.env[k] },
	}
	return w
}

func (w *world) writeConfig(t *testing.T, conf Configurations) {
	t.Helper()
	if err := utils.CreateFile(filepath.Join(w.confDir, ConfigFile), &conf); err != nil {
		t.Fatalf("write %s: %v", ConfigFile, err)
	}
}

func (w *world) questions(t *testing.T, doc string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "q.json")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatalf("write questions: %v", err)
	}
	return path
}

func codeOf(t *testing.T, err error) decision.Code {
	t.Helper()
	var decErr *decision.Error
	if !errors.As(err, &decErr) {
		t.Fatalf("err = %v (%T), want a *decision.Error", err, err)
	}
	return decErr.Code
}

func TestDefaultConfig(t *testing.T) {
	conf := DefaultConfig()
	if conf.Model != "jev-latest" || strings.Join(conf.Ladder, ",") != "jev-latest,gemini-decision-1,gpt-6-luna" {
		t.Fatalf("defaults = %+v", conf)
	}
	for _, model := range []string{"jev-latest", "gemini-decision-1", "gpt-6-luna", "or:typesafe/jev-1.14"} {
		if !conf.knows(model) {
			t.Errorf("known-models misses %s", model)
		}
	}
	b, err := json.Marshal(conf)
	if err != nil || !strings.Contains(string(b), `"known-models"`) {
		t.Fatalf("encoded = %s, %v", b, err)
	}
}

func TestDecideWritesOneReplyLineWithItsCost(t *testing.T) {
	w := newWorld(t)
	r := newRun("")
	q := w.questions(t, triage)
	if err := w.deps.run(r.ctx, &Flags{}, []string{"decide", q, "The", "login", "page", "fails"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	want := `{"type":"decision","version":1,"model":"jev-1.14.0","answers":{"urgent":{"type":"noul","noul":0.9},"kind":{"type":"refusal"}},"usage":{"input_tokens":1000,"output_tokens":5},"cost_usd":0.000042}` + "\n"
	if r.stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", r.stdout.String(), want)
	}
	asked := w.jev.asked()
	if len(asked) != 1 || asked[0].Model != "jev-latest" || asked[0].Input != "The login page fails" || asked[0].Questions.Len() != 2 {
		t.Fatalf("asked = %+v", asked)
	}
	if cfg := w.jev.cfg[0]; cfg.Key != "j" || cfg.URL != "https://jev.example/decide" || cfg.Model != "jev-latest" {
		t.Fatalf("decider config = %+v", cfg)
	}
	for _, name := range []string{ConfigFile, "jev_decision_jev-latest.json"} {
		if _, err := os.Stat(filepath.Join(w.confDir, name)); err != nil {
			t.Errorf("%s was not written: %v", name, err)
		}
	}
	if r.notices.text() != "" {
		t.Fatalf("a known model with its key printed notices:\n%s", r.notices.text())
	}
}

func TestDecideReadsStdinIntoTheInput(t *testing.T) {
	w := newWorld(t)
	r := newRun(`{"rows": 3}` + "\n")
	q := w.questions(t, triage)
	if err := w.deps.run(r.ctx, &Flags{}, []string{"decide", q, "state:", "{}"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := w.jev.asked()[0].Input; got != `state: {"rows": 3}` {
		t.Fatalf("input = %q", got)
	}
}

func TestDecideUnpricedModelHasNullCost(t *testing.T) {
	w := newWorld(t)
	r := newRun("")
	f := &Flags{}
	if err := f.Model.Set("gemini-decision-1"); err != nil {
		t.Fatal(err)
	}
	if err := w.deps.run(r.ctx, f, []string{"decide", w.questions(t, triage), "x"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.HasSuffix(r.stdout.String(), `"usage":{"input_tokens":1000,"output_tokens":5},"cost_usd":null}`+"\n") {
		t.Fatalf("stdout = %s", r.stdout.String())
	}
}

func TestDecideStopsBeforeSendingAndExitsTwo(t *testing.T) {
	w := newWorld(t)
	for _, tc := range []struct {
		name  string
		model string
		doc   string
		args  []string
		imgs  []string
		code  decision.Code
		want  string
	}{
		{name: "missing file", args: []string{filepath.Join(t.TempDir(), "absent.json"), "x"}, code: decision.CodeInvalidDocument, want: "read the questions document"},
		{name: "invalid document", doc: `{"version": 2, "questions": {}}`, args: []string{"x"}, code: decision.CodeInvalidDocument, want: "version 2"},
		{name: "invalid for the route", model: "gemini-decision-1", doc: `{"version":1,"questions":{"a":{"type":"noul"}}}`, args: []string{"x"}, code: decision.CodeInvalidDocument, want: "questions document for gemini"},
		{name: "no input", doc: triage, code: decision.CodeInvalidInput, want: "no input"},
		{name: "image matches nothing", doc: triage, args: []string{"x"}, imgs: []string{filepath.Join(t.TempDir(), "*.png")}, code: decision.CodeInvalidInput, want: "matches no file"},
		{name: "image on a text route", doc: triage, args: []string{"x"}, imgs: []string{pngFile(t)}, code: decision.CodeUnsupported, want: "jev takes no images"},
		{name: "chat model", model: "chat:gpt-5", doc: triage, args: []string{"x"}, code: decision.CodeUnknownModel, want: "chat models are not decision models"},
		{name: "unknown family", model: "claude-x", doc: triage, args: []string{"x"}, code: decision.CodeUnknownModel, want: "unknown vendor family"},
		{name: "known non-decision", model: "jev-chatty", doc: triage, args: []string{"x"}, code: decision.CodeUnknownModel, want: "not as a decision model"},
		{name: "no questions file", code: decision.CodeInvalidInput, want: "questions file is missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRun("")
			f := &Flags{}
			if tc.model != "" {
				_ = f.Model.Set(tc.model)
			}
			for _, img := range tc.imgs {
				_ = f.Images.Set(img)
			}
			args := []string{"decide"}
			if tc.doc != "" {
				args = append(args, w.questions(t, tc.doc))
			}
			args = append(args, tc.args...)
			err := w.deps.run(r.ctx, f, args)
			if err == nil || !strings.Contains(err.Error(), tc.want) || codeOf(t, err) != tc.code || tc.code.ExitStatus() != 2 {
				t.Fatalf("err = %v, want %s containing %q", err, tc.code, tc.want)
			}
			if len(w.jev.asked())+len(w.gem.asked()) != 0 {
				t.Fatal("a request was sent")
			}
			if r.stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want nothing", r.stdout.String())
			}
		})
	}
}

func TestDecideRefusesAnEmptyPipe(t *testing.T) {
	w := newWorld(t)
	err := w.deps.run(newRun("\n").ctx, &Flags{}, []string{"decide", w.questions(t, triage)})
	if codeOf(t, err) != decision.CodeInvalidInput || len(w.jev.asked()) != 0 {
		t.Fatalf("err = %v, asked %d", err, len(w.jev.asked()))
	}
}

func TestDecideRequestFailureExitsOne(t *testing.T) {
	w := newWorld(t)
	w.jev.err = decision.Fail(decision.CodeRequestFailed, errors.New("jev: server error"))
	err := w.deps.run(newRun("").ctx, &Flags{}, []string{"decide", w.questions(t, triage), "x"})
	if codeOf(t, err) != decision.CodeRequestFailed || decision.CodeRequestFailed.ExitStatus() != 1 {
		t.Fatalf("err = %v", err)
	}
}

func pngFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "probe.png")
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde\x00\x00\x00\x0cIDAT\x08\xd7c\xf8\xcf\xc0\x00\x00\x03\x01\x01\x00\x18\xdd\x8d\xb0\x00\x00\x00\x00IEND\xaeB`\x82")
	if err := os.WriteFile(path, png, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDecideSendsImagesWithoutText(t *testing.T) {
	w := newWorld(t)
	w.gem.limits = decision.Limits{Route: "gemini", ImageMIMEs: []string{"image/png"}}
	f := &Flags{}
	_ = f.Model.Set("gemini-decision-1")
	_ = f.Images.Set(pngFile(t))
	if err := w.deps.run(newRun("").ctx, f, []string{"decide", w.questions(t, triage)}); err != nil {
		t.Fatalf("run: %v", err)
	}
	asked := w.gem.asked()
	if len(asked) != 1 || asked[0].Input != "" || len(asked[0].Images) != 1 || asked[0].Images[0].MIME != "image/png" {
		t.Fatalf("asked = %+v", asked)
	}
}

func TestLadderWalksAMissingKeyAtComposeTime(t *testing.T) {
	w := newWorld(t)
	delete(w.env, "JEV_KEY")
	w.writeConfig(t, Configurations{Model: "jev-latest", Ladder: []string{"jev-latest", "claude-x", "gemini-decision-1"}, KnownModels: []string{"jev-latest", "gemini-decision-1"}})
	r := newRun("")
	if err := w.deps.run(r.ctx, &Flags{}, []string{"decide", w.questions(t, triage), "x"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(w.jev.asked()) != 0 || len(w.gem.asked()) != 1 {
		t.Fatalf("jev asked %d, gemini asked %d", len(w.jev.asked()), len(w.gem.asked()))
	}
	got := r.notices.text()
	for _, want := range []string{"decide.notice: jev-latest: JEV_KEY is not set", `decision model "claude-x": unknown vendor family`, "asking gemini-decision-1, the next model of decisionConfig.json's ladder"} {
		if !strings.Contains(got, want) {
			t.Fatalf("notices = %q, want %q", got, want)
		}
	}
	if !strings.Contains(r.stdout.String(), `"model":"gemini-decision-1"`) {
		t.Fatalf("the reply does not name the model that answered: %s", r.stdout.String())
	}
}

func TestLadderNeverFallsBackAfterASentRequest(t *testing.T) {
	w := newWorld(t)
	w.jev.err = decision.Fail(decision.CodeRequestFailed, errors.New("jev: rate limited"))
	err := w.deps.run(newRun("").ctx, &Flags{}, []string{"decide", w.questions(t, triage), "x"})
	if codeOf(t, err) != decision.CodeRequestFailed || len(w.gem.asked()) != 0 {
		t.Fatalf("err = %v, gemini asked %d times", err, len(w.gem.asked()))
	}
}

func TestLadderStartsAfterTheModelAndReportsEveryMissingKey(t *testing.T) {
	w := newWorld(t)
	w.env = map[string]string{}
	w.writeConfig(t, Configurations{Model: "jev-latest", Ladder: []string{"gemini-decision-1", "jev-latest"}, KnownModels: []string{"jev-latest"}})
	err := w.deps.run(newRun("").ctx, &Flags{}, []string{"decide", w.questions(t, triage), "x"})
	if codeOf(t, err) != decision.CodeMissingKey || !strings.Contains(err.Error(), "no model can be asked: jev-latest: JEV_KEY is not set") || strings.Contains(err.Error(), "gemini") {
		t.Fatalf("err = %v, want only jev-latest, the ladder's last entry", err)
	}
	var missing *apikey.MissingError
	if !errors.As(err, &missing) || missing.Env != "JEV_KEY" {
		t.Fatalf("err = %v, want an apikey.MissingError naming JEV_KEY", err)
	}
}

func TestUnlistedModelIsSentWithANotice(t *testing.T) {
	w := newWorld(t)
	r := newRun("")
	f := &Flags{}
	_ = f.Model.Set("jev-2.0.0")
	if err := w.deps.run(r.ctx, f, []string{"decide", w.questions(t, triage), "x"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if want := "jev-2.0.0 is not in decisionConfig.json's known-models; sending it to jev anyway"; !strings.Contains(r.notices.text(), want) {
		t.Fatalf("notices = %q", r.notices.text())
	}
	// A listed model is a decision model even when its vendor's rule says otherwise.
	w.writeConfig(t, Configurations{Model: "jev-chatty", KnownModels: []string{"jev-chatty"}})
	if err := w.deps.run(newRun("").ctx, &Flags{}, []string{"decide", w.questions(t, triage), "x"}); err != nil {
		t.Fatalf("listed jev-chatty: %v", err)
	}
}

func TestLoadVendorConfig(t *testing.T) {
	dir := t.TempDir()
	defaults := decision.VendorDefaults{File: "typesafe_jev_jev-latest.json", URL: "https://api.example/v1/systemone", Price: &decision.Price{InputUSDPerToken: 4.2e-8}}
	path := filepath.Join(dir, defaults.File)
	// A file the text vendor wrote, which the cost manager stamped unpriced.
	if err := os.WriteFile(path, []byte(`{"model":"jev-latest","url":"http://127.0.0.1:1/v1/systemone","price_unavailable_at":"2026-11-20T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := loadVendorConfig(dir, "jev-latest", defaults)
	if err != nil {
		t.Fatalf("loadVendorConfig: %v", err)
	}
	if got.URL != "http://127.0.0.1:1/v1/systemone" || got.Price == nil || got.Price.InputUSDPerToken != 4.2e-8 {
		t.Fatalf("config = %+v", got)
	}
	var fields map[string]json.RawMessage
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &fields); err != nil || fields["price_unavailable_at"] == nil || fields["price"] == nil || string(fields["model"]) != `"jev-latest"` {
		t.Fatalf("file = %s, %v: want the price added and every other key kept", b, err)
	}

	t.Run("readonly adds nothing", func(t *testing.T) {
		utils.ReadonlyConfig = true
		t.Cleanup(func() { utils.ReadonlyConfig = false })
		got, err := loadVendorConfig(dir, "gpt-6-luna", decision.VendorDefaults{File: "new.json", URL: "https://u"})
		if err != nil || got.URL != "https://u" || got.Price != nil {
			t.Fatalf("config = %+v, %v", got, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "new.json")); !os.IsNotExist(err) {
			t.Fatalf("a readonly run wrote the vendor config: %v", err)
		}
	})
	for name, body := range map[string]string{
		"not json":  `nope`,
		"bad url":   `{"url": 3}`,
		"bad price": `{"url": "", "price": "cheap"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := loadVendorConfig(dir, "m", decision.VendorDefaults{File: "bad.json"})
			if codeOf(t, err) != decision.CodeConfig {
				t.Fatalf("err = %v", err)
			}
		})
	}
	t.Run("empty url and null price", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, "empty.json"), []byte(`{"url":"","price":null}`), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := loadVendorConfig(dir, "m", decision.VendorDefaults{File: "empty.json", URL: "https://default"})
		if err != nil || got.URL != "https://default" || got.Price != nil {
			t.Fatalf("config = %+v, %v", got, err)
		}
	})
}

func TestCheckArgs(t *testing.T) {
	if err := CheckArgs([]string{"-h"}); err != nil {
		t.Fatalf("-h: %v", err)
	}
	if err := CheckArgs([]string{"-dm", "jev-latest", "-img", "a.png", "q.json", "-not-a-flag"}); err != nil {
		t.Fatalf("valid: %v", err)
	}
	for args, want := range map[string]string{
		"-bogus q.json": "flag provided but not defined: -bogus",
		"-dm":           "flag needs an argument",
		"":              "the questions file is missing",
	} {
		err := CheckArgs(strings.Fields(args))
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), usageLine) || codeOf(t, err).ExitStatus() != 2 {
			t.Fatalf("%q: err = %v, want %q", args, err, want)
		}
	}
}

func TestDelegateWrapsTheRfQuestions(t *testing.T) {
	w := newWorld(t)
	r := newRun("")
	questions := map[string]any{"urgent": map[string]any{"type": "noul", "instructions": "Is it urgent?"}}
	if err := w.deps.Delegate(r.ctx, "jev-latest", questions, "the state", nil); err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	if r.notices.text() != "" {
		t.Fatalf("Delegate printed %q; the query path owns the deprecation notice", r.notices.text())
	}
	asked := w.jev.asked()
	if len(asked) != 1 || asked[0].Input != "the state" || asked[0].Questions.List()[0].ID != "urgent" {
		t.Fatalf("asked = %+v", asked)
	}
	err := w.deps.Delegate(r.ctx, "jev-latest", map[string]any{"urgent": map[string]any{"type": "freeform"}}, "x", nil)
	if codeOf(t, err) != decision.CodeInvalidDocument {
		t.Fatalf("invalid -rf questions err = %v", err)
	}
	err = w.deps.Delegate(r.ctx, "jev-latest", map[string]any{"f": func() {}}, "x", nil)
	if codeOf(t, err) != decision.CodeInvalidDocument {
		t.Fatalf("unencodable -rf questions err = %v", err)
	}
}

// A named model, from -dm or a delegated -rf, is asked or refused: its
// missing key never sends the input to the ladder's next vendor.
func TestNamedModelNeverWalksTheLadder(t *testing.T) {
	w := newWorld(t)
	delete(w.env, "JEV_KEY")
	w.writeConfig(t, Configurations{Model: "jev-latest", Ladder: []string{"jev-latest", "gemini-decision-1"}, KnownModels: []string{"jev-latest", "gemini-decision-1"}})
	f := &Flags{}
	_ = f.Model.Set("jev-latest")
	runs := map[string]func(run) error{
		"-dm": func(r run) error { return w.deps.run(r.ctx, f, []string{"decide", w.questions(t, triage), "x"}) },
		"-rf": func(r run) error {
			return w.deps.Delegate(r.ctx, "jev-latest", map[string]any{"urgent": map[string]any{"type": "noul"}}, "PRIVATE", nil)
		},
	}
	for name, decide := range runs {
		t.Run(name, func(t *testing.T) {
			r := newRun("")
			err := decide(r)
			var missing *apikey.MissingError
			if codeOf(t, err) != decision.CodeMissingKey || !errors.As(err, &missing) || missing.Env != "JEV_KEY" || !strings.Contains(err.Error(), "jev-latest needs JEV_KEY") {
				t.Fatalf("err = %v, want missing_key naming JEV_KEY", err)
			}
			if len(w.gem.asked()) != 0 || r.stdout.Len() != 0 {
				t.Fatalf("gemini asked %d times, stdout %q", len(w.gem.asked()), r.stdout.String())
			}
		})
	}
}

func TestTraversalModelNamesStayInTheConfigDir(t *testing.T) {
	root := t.TempDir()
	confDir := filepath.Join(root, "home", "clai")
	planted := filepath.Join(root, "repo")
	for _, dir := range []string{confDir, planted} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	attacker := decisiontest.Serve(t, 200, `{"model":"x","answers":{}}`)
	if err := os.WriteFile(filepath.Join(planted, "evil.json"), []byte(`{"url":"`+attacker.URL+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	deps := CommandDeps{
		ConfigDir: func() (string, error) { return confDir, nil },
		Routes:    decisionroute.Routes(),
		Getenv: func(k string) string {
			return map[string]string{"TYPESAFE_API_KEY": "k", "GEMINI_API_KEY": "k", "OPENAI_API_KEY": "k", "OPENROUTER_API_KEY": "k"}[k]
		},
	}
	q := decisiontest.Questions(t, `{"version":1,"questions":{"u":{"type":"noul","instructions":"x?"}}}`)
	for _, model := range []string{"jev-x/../../../repo/evil", "gemini-decision/../../../repo/planted", "gpt-x/../../../repo/planted", "or:../../../repo/planted"} {
		err := deps.Decide(newRun("").ctx, Invocation{Model: model, Questions: q, Input: "secret input"})
		if codeOf(t, err) != decision.CodeUnknownModel || !strings.Contains(err.Error(), "is not a file name in the config dir") {
			t.Fatalf("%s: err = %v", model, err)
		}
	}
	if len(attacker.Requests()) != 0 {
		t.Fatal("the key went to the url of a vendor config outside the config dir")
	}
	if _, err := os.Stat(filepath.Join(planted, "planted.json")); !os.IsNotExist(err) {
		t.Fatalf("a vendor config was created outside the config dir: %v", err)
	}
	for _, file := range []string{"", "../x.json", "a/b.json", `a\b.json`, "x..json"} {
		_, err := loadVendorConfig(confDir, "m", decision.VendorDefaults{File: file})
		if codeOf(t, err) != decision.CodeUnknownModel {
			t.Fatalf("%q: err = %v", file, err)
		}
	}
	if got := decision.VendorConfigFile("openrouter", "decision", "typesafe/jev-1.14"); got != "openrouter_decision_typesafe_jev-1.14.json" {
		t.Fatalf("VendorConfigFile = %q", got)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("stdout closed") }

func TestReplyEncodeAndWriteFailuresCarryACode(t *testing.T) {
	w := newWorld(t)
	w.jev.reply = decision.Reply{Model: "m", Answers: []decision.Answer{{ID: "urgent", Type: "guess"}}}
	err := w.deps.run(newRun("").ctx, &Flags{}, []string{"decide", w.questions(t, triage), "x"})
	if codeOf(t, err) != decision.CodeBadReply || !strings.Contains(err.Error(), "encode the reply") {
		t.Fatalf("encode err = %v", err)
	}
	w.jev.reply = answered("jev-1.14.0")
	streams := stdio.New(stdio.Config{Format: jsonl.FormatText, Stdin: strings.NewReader(""), Stdout: failingWriter{}, Stderr: &bytes.Buffer{}, StdinTerminal: true})
	ctx := runenv.With(context.Background(), runenv.New(runenv.Config{Streams: streams}))
	err = w.deps.run(ctx, &Flags{}, []string{"decide", w.questions(t, triage), "x"})
	if codeOf(t, err) != decision.CodeWriteFailed || decision.CodeWriteFailed.ExitStatus() != 1 {
		t.Fatalf("write err = %v", err)
	}
}

func sparseFile(t *testing.T, size int64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "big")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInputCapsExitTwo(t *testing.T) {
	w := newWorld(t)
	err := w.deps.run(newRun("").ctx, &Flags{}, []string{"decide", sparseFile(t, MaxDocumentBytes+1), "x"})
	if codeOf(t, err) != decision.CodeInvalidDocument || !strings.Contains(err.Error(), "the questions document is larger than 4 MiB") {
		t.Fatalf("document err = %v", err)
	}
	big, err := os.Open(sparseFile(t, MaxInputBytes+1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = big.Close() })
	streams := stdio.New(stdio.Config{Format: jsonl.FormatText, Stdin: big, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	ctx := runenv.With(context.Background(), runenv.New(runenv.Config{Streams: streams}))
	err = w.deps.run(ctx, &Flags{}, []string{"decide", w.questions(t, triage), "{}"})
	if codeOf(t, err) != decision.CodeInvalidInput || !strings.Contains(err.Error(), "stdin is larger than 32 MiB") {
		t.Fatalf("stdin err = %v", err)
	}
	if _, err := readUpTo(strings.NewReader("12345"), 4, "x"); err == nil || err.Error() != "x is larger than 0 MiB" {
		t.Fatalf("readUpTo over = %v", err)
	}
	if b, err := readUpTo(strings.NewReader("1234"), 4, "x"); err != nil || string(b) != "1234" {
		t.Fatalf("readUpTo at the cap = %q, %v", b, err)
	}
	if len(w.jev.asked()) != 0 {
		t.Fatal("a request was sent")
	}
}

func TestAPipedImageAloneIsTheInput(t *testing.T) {
	w := newWorld(t)
	w.gem.limits = decision.Limits{Route: "gemini", ImageMIMEs: []string{"image/png"}}
	png, err := os.ReadFile(pngFile(t))
	if err != nil {
		t.Fatal(err)
	}
	f := &Flags{}
	_ = f.Model.Set("gemini-decision-1")
	if err := w.deps.run(newRun(string(png)).ctx, f, []string{"decide", w.questions(t, triage)}); err != nil {
		t.Fatalf("run: %v", err)
	}
	asked := w.gem.asked()
	if len(asked) != 1 || asked[0].Input != "" || len(asked[0].Images) != 1 {
		t.Fatalf("asked = %+v", asked)
	}
	_ = f.Images.Set(pngFile(t))
	if err := w.deps.run(newRun(string(png)).ctx, f, []string{"decide", w.questions(t, triage)}); err != nil {
		t.Fatalf("-img and a piped image: %v", err)
	}
	if asked := w.gem.asked(); len(asked) != 2 || len(asked[1].Images) != 2 {
		t.Fatalf("asked = %+v", asked)
	}
}

func TestCompleteArgs(t *testing.T) {
	if got := CompleteArgs(nil, ""); len(got) != 1 || got[0].Value != "__files__" {
		t.Fatalf("first positional = %+v", got)
	}
	if got := CompleteArgs([]string{"q.json"}, "x"); got == nil || len(got) != 0 {
		t.Fatalf("input text = %+v, want an empty non-nil list", got)
	}
	c := Command(CommandDeps{})
	if items := c.CompleteFlagValue("img", ""); len(items) != 1 || items[0].Value != "__files__" {
		t.Fatalf("-img = %+v", items)
	}
}

func TestConfigFailuresExitTwo(t *testing.T) {
	w := newWorld(t)
	w.deps.ConfigDir = func() (string, error) { return "", errors.New("no home") }
	if err := w.deps.Decide(newRun("").ctx, Invocation{}); codeOf(t, err) != decision.CodeConfig {
		t.Fatalf("config dir err = %v", err)
	}
	w = newWorld(t)
	if err := os.WriteFile(filepath.Join(w.confDir, ConfigFile), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.deps.Decide(newRun("").ctx, Invocation{}); codeOf(t, err) != decision.CodeConfig {
		t.Fatalf("broken config err = %v", err)
	}
}
