package text

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/baalimago/clai/internal"
	"github.com/baalimago/clai/internal/chat"
	"github.com/baalimago/clai/internal/testenv/procenv"
	"github.com/baalimago/clai/internal/utils"
	pub_models "github.com/baalimago/clai/pkg/text/models"
)

// continueHarness gives a test the config dir, the profiles and the helpers
// to run a continuation. It writes no conversation of its own.
type continueHarness struct {
	confDir string
	ctx     context.Context
	convDir string
}

func newContinueHarness(t *testing.T) continueHarness {
	t.Helper()
	readonly, noCreate, live := utils.ReadonlyConfig, utils.NoCreateConfig, utils.Live
	t.Cleanup(func() { utils.ReadonlyConfig, utils.NoCreateConfig, utils.Live = readonly, noCreate, live })
	confDir := t.TempDir()
	t.Setenv("CLAI_CONFIG_DIR", confDir)
	t.Setenv("HOME", t.TempDir())
	writeMockPriceFile(t, confDir)
	seedEmptyChatIndex(t, confDir)
	t.Chdir(t.TempDir())
	profilesDir := filepath.Join(confDir, "profiles")
	if err := os.MkdirAll(profilesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"worker": `{"name":"worker","model":"mock_test","use_tools":true,"tools":["ls"],"prompt":"p"}`,
		"other":  `{"name":"other","model":"mock_test","use_tools":true,"tools":["date"],"prompt":"p"}`,
		"plain":  `{"name":"plain","model":"mock_test","use_tools":false,"prompt":"p"}`,
		// A profile whose own model differs from any chat's, so a chat whose
		// stored model is kept shows it: every other profile here shares
		// mock_test with the chats.
		"stranger": `{"name":"stranger","model":"test","use_tools":true,"tools":["date"],"prompt":"p"}`,
	} {
		if err := os.WriteFile(filepath.Join(profilesDir, name+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return continueHarness{confDir: confDir, ctx: procenv.Context(context.Background()), convDir: filepath.Join(confDir, "conversations")}
}

// save persists a conversation in the harness' store, filling the fields a
// test does not care about.
func (h continueHarness) save(t *testing.T, c pub_models.Chat) pub_models.Chat {
	t.Helper()
	if c.ID == "" {
		c.ID = "first"
	}
	if c.Created.IsZero() {
		c.Created = time.Now()
	}
	if c.Messages == nil {
		c.Messages = []pub_models.Message{
			{Role: "system", Content: "sys"}, {Role: "user", Content: "q"}, {Role: "assistant", Content: "a"},
		}
	}
	if err := chat.Save(h.ctx, h.convDir, c); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return c
}

func (h continueHarness) load(t *testing.T, id string) pub_models.Chat {
	t.Helper()
	got, err := chat.LoadConversation(h.ctx, h.confDir, id)
	if err != nil {
		t.Fatalf("load %s: %v", id, err)
	}
	return got
}

// dre runs `-dre` on the conversation id, the way the query command does.
func (h continueHarness) dre(t *testing.T, id string, mod func(tf *internal.TextFlags)) pub_models.Chat {
	t.Helper()
	if err := chat.UpdateDirScopeFromCWD(h.ctx, h.confDir, id); err != nil {
		t.Fatalf("bind %s: %v", id, err)
	}
	tf := internal.NewTextFlags()
	mustSet(t, &tf.QueryText.DirReply, "true")
	if mod != nil {
		mod(&tf)
	}
	h.runQueryCommand(t, tf)
	return h.load(t, id)
}

// cont runs `chat continue <id> <prompt>` through the sender.
func (h continueHarness) cont(t *testing.T, id string, flags ...string) pub_models.Chat {
	t.Helper()
	deps := QueryCommandDeps{ConfigPrep: func(ctx context.Context) (string, error) { return h.confDir, nil }}
	var sendErr error
	captureStdoutStderrText(t, func() {
		sendErr = ContinueSender(deps)(h.ctx, chat.ContinueRequest{ChatID: id, Prompt: "next", Raw: true, Flags: flags})
	})
	if sendErr != nil {
		t.Fatalf("send: %v", sendErr)
	}
	return h.load(t, id)
}

func (h continueHarness) runQueryCommand(t *testing.T, tf internal.TextFlags) {
	t.Helper()
	lf := internal.NewLoopFlags()
	deps := QueryCommandDeps{ConfigPrep: func(context.Context) (string, error) { return h.confDir, nil }}
	c := newTextCommand("query", "query", queryHelp, &tf, lf.Register)
	c.OnSetup = func(ctx context.Context, c *internal.Command) error {
		if err := lf.Validate(); err != nil {
			return err
		}
		session, err := newTextSession(ctx, c, tf, lf, deps)
		if err != nil {
			return err
		}
		querier, err := session.querier(ctx)
		if err != nil {
			return err
		}
		c.SetQuerier(querier)
		return nil
	}
	if err := c.Flagset().Parse([]string{"next"}); err != nil {
		t.Fatal(err)
	}
	var setupErr error
	captureStdoutStderrText(t, func() { setupErr = c.Setup(h.ctx) })
	if setupErr != nil {
		t.Fatalf("setup: %v", setupErr)
	}
	var runErr error
	captureStdoutStderrText(t, func() { runErr = c.Run(h.ctx) })
	if runErr != nil {
		t.Fatalf("run: %v", runErr)
	}
}

func strPtr(s string) *string { return &s }

func toolsOf(c pub_models.Chat) string {
	if c.Tools == nil {
		return "<nil>"
	}
	return *c.Tools
}

// shapingRun is one way to continue a conversation in place. Every case runs
// through both: the flags the test spells (`-cm=x -t=date`) reach -dre as
// TextFlags, the way the query flagset sets them, and chat continue as the
// tokens `continue` carries.
type shapingRun struct {
	name string
	run  func(t *testing.T, h continueHarness, flags []string) pub_models.Chat
}

var shapingRuns = []shapingRun{
	{"-dre", func(t *testing.T, h continueHarness, flags []string) pub_models.Chat {
		return h.dre(t, "first", setTextFlags(t, flags))
	}},
	{"chat continue", func(t *testing.T, h continueHarness, flags []string) pub_models.Chat {
		return h.cont(t, "first", flags...)
	}},
}

// setTextFlags points a fresh TextFlags at the name=value tokens a test
// spelled, the way the query flagset would have.
func setTextFlags(t *testing.T, flags []string) func(tf *internal.TextFlags) {
	t.Helper()
	return func(tf *internal.TextFlags) {
		fs := flag.NewFlagSet("query", flag.ContinueOnError)
		tf.AgentText.Register(fs)
		tf.QueryText.Register(fs)
		if err := fs.Parse(flags); err != nil {
			t.Fatalf("parse %q: %v", flags, err)
		}
	}
}

// -dre reapplies the profile stamped on the conversation the directory binds:
// a local name runs as -p, a remote target as -prp; the stamp is preserved.
func TestDreContinuation_reusesStoredProfile(t *testing.T) {
	t.Run("local name", func(t *testing.T) {
		h := newContinueHarness(t)
		h.save(t, pub_models.Chat{Profile: "worker", Tools: strPtr("ls")})
		got := h.dre(t, "first", nil)
		if got.Profile != "worker" || toolsOf(got) != "ls" {
			t.Fatalf("profile/tools = %q/%q, want worker/ls", got.Profile, toolsOf(got))
		}
	})
	t.Run("remote target", func(t *testing.T) {
		h := newContinueHarness(t)
		h.save(t, pub_models.Chat{Profile: "cchub:clai/worker", Tools: strPtr("ls")})
		conf, err := h.dreConfig(t, "first", nil)
		if err != nil {
			t.Fatalf("setup: %v", err)
		}
		if conf.ProfileTarget != "cchub:clai/worker" {
			t.Fatalf("ProfileTarget = %q, want the remote target fetched as -prp", conf.ProfileTarget)
		}
		// The re-applied profile supplies the model and tools for the run.
		if conf.Model != "mock_test" || !conf.UseTools {
			t.Fatalf("model/tools = %q/%t, want the profile's", conf.Model, conf.UseTools)
		}
	})
}

// dreConfig resolves the -dre configuration for the conversation id without
// running the query.
func (h continueHarness) dreConfig(t *testing.T, id string, mod func(tf *internal.TextFlags)) (*Configurations, error) {
	t.Helper()
	if err := chat.UpdateDirScopeFromCWD(h.ctx, h.confDir, id); err != nil {
		t.Fatalf("bind %s: %v", id, err)
	}
	tf := internal.NewTextFlags()
	mustSet(t, &tf.QueryText.DirReply, "true")
	if mod != nil {
		mod(&tf)
	}
	resolve := func(_ context.Context, target string) (string, error) {
		return filepath.Join(h.confDir, "profiles", "worker.json"), nil
	}
	return setupTextConfig(h.ctx, h.confDir, tf, []string{"next"}, nil, resolve, nil)
}

// An explicit -p wins over the stored profile, and the chat is stamped with
// it.
func TestDreContinuation_explicitProfileWinsOverStored(t *testing.T) {
	h := newContinueHarness(t)
	h.save(t, pub_models.Chat{Profile: "worker", Tools: strPtr("ls")})
	got := h.dre(t, "first", func(tf *internal.TextFlags) {
		mustSet(t, &tf.AgentText.Profile, "other")
	})
	if got.Profile != "other" {
		t.Fatalf("profile = %q, want the explicit other stamped", got.Profile)
	}
	// The stored model and tools are still reused: only the profile changed.
	if got.Model != "mock_test" || toolsOf(got) != "ls" {
		t.Fatalf("model/tools = %q/%q, want stored mock_test/ls", got.Model, toolsOf(got))
	}
}

// The same via the configuration: -p selects the other profile, but the
// stored tool selection outranks the profile's when -t is absent.
func TestDreContinuation_explicitProfileKeepsStoredTools(t *testing.T) {
	h := newContinueHarness(t)
	h.save(t, pub_models.Chat{Profile: "worker", Tools: strPtr("ls")})
	conf, err := h.dreConfig(t, "first", func(tf *internal.TextFlags) {
		mustSet(t, &tf.AgentText.Profile, "other")
	})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if conf.UseProfile != "other" {
		t.Fatalf("UseProfile = %q, want other", conf.UseProfile)
	}
	if !slices.Equal(conf.RequestedToolGlobs, []string{"ls"}) {
		t.Fatalf("tools = %q, want the stored ls, not the other profile's date", conf.RequestedToolGlobs)
	}
}

// Neither continuation blanks the stamp when the caller passes no profile.
func TestContinuation_storedProfilePreserved(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Profile: "worker", Tools: strPtr("ls")})
			got := r.run(t, h, nil)
			if got.Profile != "worker" {
				t.Fatalf("profile = %q, want the stored worker", got.Profile)
			}
		})
	}
}

// The stored model is reused when the caller passes no -cm.
func TestContinuation_reusesStoredModelWhenNoChatModelFlag(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Model: "mock_test", Profile: "worker", Tools: strPtr("ls")})
			got := r.run(t, h, nil)
			if got.Model != "mock_test" {
				t.Fatalf("model = %q, want the stored mock_test", got.Model)
			}
		})
	}
}

// The stored tool selection is reused when the caller passes no -t.
func TestContinuation_reusesStoredToolsWhenNoToolsFlag(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Profile: "worker", Tools: strPtr("ls")})
			got := r.run(t, h, nil)
			if toolsOf(got) != "ls" {
				t.Fatalf("tools = %q, want the stored ls", toolsOf(got))
			}
		})
	}
}

// A chat whose profile names a different model and other tools keeps the model
// and tools it stored, whichever way it is continued: the profile is
// reapplied for its prompt, not for its model or tools.
func TestContinuation_storedShapingBeatsStoredProfile(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Model: "mock_test", Profile: "stranger", Tools: strPtr("ls")})
			got := r.run(t, h, nil)
			if got.Model != "mock_test" {
				t.Fatalf("model = %q, want the stored mock_test, not the stranger profile's test", got.Model)
			}
			if toolsOf(got) != "ls" {
				t.Fatalf("tools = %q, want the stored ls, not the stranger profile's date", toolsOf(got))
			}
			if got.Profile != "stranger" {
				t.Fatalf("profile = %q, want the stored stranger", got.Profile)
			}
		})
	}
}

// Explicit -cm and -t override the stored values and become the new stored
// values. The stored model is a different one so the -cm override is visible.
func TestContinuation_explicitModelAndToolsOverrideStored(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Model: "gpt-stored-nowhere", Profile: "worker", Tools: strPtr("ls")})
			got := r.run(t, h, []string{"-cm=mock_test", "-t=date"})
			if got.Model != "mock_test" {
				t.Fatalf("model = %q, want the explicit mock_test", got.Model)
			}
			if toolsOf(got) != "date" {
				t.Fatalf("tools = %q, want date", toolsOf(got))
			}
		})
	}
}

// An explicit -p replaces the stored profile, but the stored model and tools
// still outrank the new profile's: -p names the prompt, not the shaping.
func TestContinuation_explicitProfileKeepsStoredShaping(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Model: "mock_test", Profile: "worker", Tools: strPtr("ls")})
			got := r.run(t, h, []string{"-p=stranger"})
			if got.Profile != "stranger" {
				t.Fatalf("profile = %q, want the explicit stranger stamped", got.Profile)
			}
			if got.Model != "mock_test" {
				t.Fatalf("model = %q, want the stored mock_test, not the stranger profile's test", got.Model)
			}
			if toolsOf(got) != "ls" {
				t.Fatalf("tools = %q, want the stored ls, not the stranger profile's date", toolsOf(got))
			}
		})
	}
}

// A chat stored with tools off stays off even though its profile would turn
// them on.
func TestContinuation_toolsOffChatStaysOff(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Profile: "worker", Tools: strPtr("")})
			got := r.run(t, h, nil)
			if got.Tools == nil || *got.Tools != "" {
				t.Fatalf("tools = %v, want stored off", got.Tools)
			}
		})
	}
}

// An explicit -t turns a tools-off chat's tools back on and stores them.
func TestContinuation_explicitToolsOverrideToolsOff(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Profile: "worker", Tools: strPtr("")})
			got := r.run(t, h, []string{"-t=date"})
			if toolsOf(got) != "date" {
				t.Fatalf("tools = %q, want the explicit date", toolsOf(got))
			}
		})
	}
}

// A chat from before the tools field (a nil Tools) keeps the profile/config
// default for its tools: the reapplied profile supplies them and the run
// stores them. Its model is still reused.
func TestContinuation_oldChatWithoutFieldsUnchanged(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Profile: "worker", Model: "mock_test"})
			got := r.run(t, h, nil)
			if got.Profile != "worker" {
				t.Fatalf("profile = %q, want worker", got.Profile)
			}
			if toolsOf(got) != "ls" {
				t.Fatalf("tools = %q, want the profile's ls", toolsOf(got))
			}
		})
	}
}

// An explicit -p beside -cm is the caller's profile: its model applies, not
// the chat's stored one; -p with -cm names the profile for the whole run, so
// its tools apply too. It becomes the chat's new stamp, model and tools.
func TestContinuation_explicitProfileWithChatModel(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Model: "mock_test", Profile: "worker", Tools: strPtr("ls")})
			got := r.run(t, h, []string{"-p=stranger", "-cm=test"})
			if got.Profile != "stranger" {
				t.Fatalf("profile = %q, want the explicit stranger stamped", got.Profile)
			}
			if got.Model != "test" {
				t.Fatalf("model = %q, want the chosen profile's test, not the stored mock_test", got.Model)
			}
			if toolsOf(got) != "date" {
				t.Fatalf("tools = %q, want the chosen profile's date, not the stored ls", toolsOf(got))
			}
		})
	}
}

// An explicit -p beside -t is the same caller's profile: its tools apply, not
// the chat's stored selection, and so does its model.
func TestContinuation_explicitProfileWithTools(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Model: "mock_test", Profile: "worker", Tools: strPtr("ls")})
			got := r.run(t, h, []string{"-p=stranger", "-t=date"})
			if got.Profile != "stranger" {
				t.Fatalf("profile = %q, want the explicit stranger stamped", got.Profile)
			}
			if toolsOf(got) != "date" {
				t.Fatalf("tools = %q, want the chosen profile's date, not the stored ls", toolsOf(got))
			}
			if got.Model != "test" {
				t.Fatalf("model = %q, want the chosen profile's test, not the stored mock_test", got.Model)
			}
		})
	}
}

// An explicit -prp beside -cm reaches the same result: the caller's profile
// wins and becomes the stamp.
func TestContinuation_explicitProfilePathWithChatModel(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Model: "mock_test", Profile: "worker", Tools: strPtr("ls")})
			path := filepath.Join(h.confDir, "profiles", "stranger.json")
			got := r.run(t, h, []string{"-prp=" + path, "-cm=test"})
			if got.Profile != path {
				t.Fatalf("profile = %q, want the explicit profile path stamped", got.Profile)
			}
			if got.Model != "test" || toolsOf(got) != "date" {
				t.Fatalf("model/tools = %q/%q, want the chosen profile's test/date", got.Model, toolsOf(got))
			}
		})
	}
}

// The caller's -p/-prp is what the chat is stamped with, even when the chat
// already carries a stamp: explicit flag > stored chat value. The profile
// and the shaping it carried for this run both persist.
func TestContinuation_explicitProfileReplacesStampWhateverProfileApplied(t *testing.T) {
	for _, r := range shapingRuns {
		t.Run(r.name, func(t *testing.T) {
			h := newContinueHarness(t)
			h.save(t, pub_models.Chat{Model: "mock_test", Profile: "worker", Tools: strPtr("ls")})
			// -t keeps the caller's profile in charge of its model and tools,
			// so the stored selection is not what the run applied; the stamp
			// must still be the caller's.
			got := r.run(t, h, []string{"-p=plain", "-t=date"})
			if got.Profile != "plain" {
				t.Fatalf("profile = %q, want the explicit plain stamped over worker", got.Profile)
			}
			// The caller's profile is in charge, and its own shaping (plain
			// turns tools off) is what the run wrote back.
			if toolsOf(got) != "" {
				t.Fatalf("tools = %q, want the chosen profile's tools off", toolsOf(got))
			}
		})
	}
}
