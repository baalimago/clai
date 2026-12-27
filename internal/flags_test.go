package internal

import (
	"errors"
	"flag"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func parseAgentText(t *testing.T, args ...string) (*AgentTextFlags, []string) {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	g := &AgentTextFlags{}
	g.Register(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatalf("Parse(%v): %v", args, err)
	}
	return g, fs.Args()
}

// Test_aliasValues pins the shared flag.Value alias semantics: one value
// backs both names, last one parsed wins, and explicit-set survives values
// equal to the default (incl. zero).
func Test_aliasValues(t *testing.T) {
	t.Run("neither alias set uses default and stays unset", func(t *testing.T) {
		g, _ := parseAgentText(t)
		if g.MaxTokens.Value() != 0 || g.MaxTokens.Explicit() {
			t.Fatalf("got val=%d explicit=%v, want 0/unset", g.MaxTokens.Value(), g.MaxTokens.Explicit())
		}
	})
	t.Run("short alias only", func(t *testing.T) {
		g, _ := parseAgentText(t, "-mt", "5")
		if g.MaxTokens.Value() != 5 || !g.MaxTokens.Explicit() {
			t.Fatalf("got val=%d explicit=%v, want 5/set", g.MaxTokens.Value(), g.MaxTokens.Explicit())
		}
	})
	t.Run("long alias only", func(t *testing.T) {
		g, _ := parseAgentText(t, "-max-tokens", "6")
		if g.MaxTokens.Value() != 6 || !g.MaxTokens.Explicit() {
			t.Fatalf("got val=%d explicit=%v, want 6/set", g.MaxTokens.Value(), g.MaxTokens.Explicit())
		}
	})
	t.Run("both aliases last one wins", func(t *testing.T) {
		g, _ := parseAgentText(t, "-mt=0", "-max-tokens=5")
		if g.MaxTokens.Value() != 5 || !g.MaxTokens.Explicit() {
			t.Fatalf("got val=%d explicit=%v, want 5/set", g.MaxTokens.Value(), g.MaxTokens.Explicit())
		}
	})
	t.Run("explicit zero is still set", func(t *testing.T) {
		g, _ := parseAgentText(t, "-mt", "0")
		if g.MaxTokens.Value() != 0 || !g.MaxTokens.Explicit() {
			t.Fatalf("got val=%d explicit=%v, want 0/set", g.MaxTokens.Value(), g.MaxTokens.Explicit())
		}
	})
	t.Run("string aliases last one wins", func(t *testing.T) {
		g, _ := parseAgentText(t, "-cm", "a", "-chat-model", "b")
		if g.ChatModel.Value() != "b" {
			t.Fatalf("got %q, want b", g.ChatModel.Value())
		}
	})
	t.Run("non-integer value rejected", func(t *testing.T) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		g := &AgentTextFlags{}
		g.Register(fs)
		err := fs.Parse([]string{"-max-tokens=abc"})
		if err == nil || !strings.Contains(err.Error(), "invalid value") {
			t.Fatalf("expected invalid-value error, got: %v", err)
		}
	})
	t.Run("bool alias reports IsBoolFlag for scanner arity", func(t *testing.T) {
		var b BoolFlag
		var v flag.Value = &b
		bf, ok := v.(interface{ IsBoolFlag() bool })
		if !ok || !bf.IsBoolFlag() {
			t.Fatal("BoolFlag must report IsBoolFlag() true")
		}
	})
	t.Run("positional args pass through after parsing", func(t *testing.T) {
		_, rest := parseAgentText(t, "-cm", "test", "q", "hello")
		if !slices.Equal(rest, []string{"q", "hello"}) {
			t.Fatalf("post-parse args: got %v", rest)
		}
	})
}

// Test_intFlagScales pins that every int flag accepts a scaled spelling
// through the flag parser and that the notation reaches the flag help.
func Test_intFlagScales(t *testing.T) {
	t.Run("scaled values parse to their exact int", func(t *testing.T) {
		testCases := []struct {
			in   string
			want int
		}{
			{"300000", 300000},
			{"300k", 300000},
			{"300K", 300000},
			{"1.5M", 1500000},
			{"2Mi", 2097152},
			{"3e5", 300000},
			{"-1k", -1000},
			{"0", 0},
		}
		for _, tc := range testCases {
			g, _ := parseAgentText(t, "-mt", tc.in)
			if g.MaxTokens.Value() != tc.want || !g.MaxTokens.Explicit() {
				t.Fatalf("-mt %q: got val=%d explicit=%v, want %d/set", tc.in, g.MaxTokens.Value(), g.MaxTokens.Explicit(), tc.want)
			}
		}
	})
	t.Run("unknown suffix teaches the notation", func(t *testing.T) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		g := &AgentTextFlags{}
		g.Register(fs)
		err := fs.Parse([]string{"-mt=500m"})
		if err == nil {
			t.Fatal("expected an error for the milli suffix")
		}
		for _, want := range []string{"invalid value", `"500m"`, "k, M, G, T", "3e5"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q must contain %q", err, want)
			}
		}
	})
	t.Run("help documents the notation on every int flag", func(t *testing.T) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		g := &AgentTextFlags{}
		g.Register(fs)
		for _, name := range []string{"mt", "max-tokens", "mtc", "max-tool-calls", "max-tool-calls-after-handover"} {
			f := fs.Lookup(name)
			if f == nil {
				t.Fatalf("flag %q not registered", name)
			}
			if !strings.Contains(f.Usage, "300k") {
				t.Fatalf("flag %q usage %q must document the scaled syntax", name, f.Usage)
			}
		}
	})
}

// Test_changedSemantics pins the override-cascade contract: a flag equal
// to its default reads as unchanged (so config files win), preserving the
// historical defaults-comparison behavior, while Explicit still records
// that it was typed.
func Test_changedSemantics(t *testing.T) {
	t.Run("default value is not Changed", func(t *testing.T) {
		f := NewStringFlag("clai")
		if f.Changed() || f.Explicit() {
			t.Fatal("untouched flag must be neither changed nor explicit")
		}
	})
	t.Run("explicitly passing the default is Explicit but not Changed", func(t *testing.T) {
		f := NewStringFlag("clai")
		if err := f.Set("clai"); err != nil {
			t.Fatalf("Set: %v", err)
		}
		if f.Changed() {
			t.Fatal("value equal to default must not read as changed")
		}
		if !f.Explicit() {
			t.Fatal("typed flag must read as explicit")
		}
	})
	t.Run("different value is Changed", func(t *testing.T) {
		f := NewStringFlag("clai")
		if err := f.Set("other"); err != nil {
			t.Fatalf("Set: %v", err)
		}
		if !f.Changed() || f.Value() != "other" {
			t.Fatalf("got changed=%v val=%q", f.Changed(), f.Value())
		}
	})
	t.Run("bool default false, -flag flips to changed", func(t *testing.T) {
		var f BoolFlag
		if err := f.Set("true"); err != nil {
			t.Fatalf("Set: %v", err)
		}
		if !f.Changed() || !f.Value() {
			t.Fatalf("got changed=%v val=%v", f.Changed(), f.Value())
		}
	})
}

// Test_replyStdinDefaults pins the '{}' stdin placeholder default and the
// -i shorthand semantics.
func Test_replyStdinDefaults(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	g := NewReplyStdinFlags()
	g.Register(fs)
	if err := fs.Parse([]string{"-i"}); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !g.ExpectReplace.Value() {
		t.Fatal("-i must set ExpectReplace")
	}
	if g.StdinReplace.Value() != "{}" {
		t.Fatalf("stdin replace default: got %q want {}", g.StdinReplace.Value())
	}
	if g.StdinReplace.Changed() {
		t.Fatal("untouched stdin replace must not read as changed")
	}
}

// Test_mediaFlagsApply pins the media override cascade shared by photo and
// video: flags beat file values, a flag equal to its default counts as
// unset, -i seeds the placeholder and an explicit -I/-replace overrules it.
func Test_mediaFlagsApply(t *testing.T) {
	spec := MediaFlagSpec{
		ModelNames:  []string{"xm", "x-model"},
		ModelDesc:   "model",
		DirNames:    []string{"xd", "x-dir"},
		DirDesc:     "dir",
		DirDefault:  "/default",
		PrefixNames: []string{"xp", "x-prefix"},
		PrefixDesc:  "prefix",
	}
	type target struct {
		model, stdinReplace, dir, prefix string
		replyMode                        bool
	}
	fileValues := target{model: "from-file", stdinReplace: "from-file", dir: "/file", prefix: "file-"}

	testCases := []struct {
		desc string
		args []string
		want target
	}{
		{
			desc: "no flags leaves the file values",
			args: nil,
			want: fileValues,
		},
		{
			desc: "flags beat file values",
			args: []string{"-xm", "from-flag", "-xd", "/flag", "-xp", "flag-", "-re", "-I", "FLAG"},
			want: target{model: "from-flag", stdinReplace: "FLAG", dir: "/flag", prefix: "flag-", replyMode: true},
		},
		{
			desc: "a flag equal to its default stays ignored",
			args: []string{"-xp", "clai", "-xd", "/default"},
			want: fileValues,
		},
		{
			desc: "-i seeds the '{}' placeholder",
			args: []string{"-i"},
			want: target{model: "from-file", stdinReplace: "{}", dir: "/file", prefix: "file-"},
		},
		{
			desc: "explicit -replace overrules the -i placeholder",
			args: []string{"-i", "-replace", "LOG"},
			want: target{model: "from-file", stdinReplace: "LOG", dir: "/file", prefix: "file-"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			f := NewMediaFlags(spec)
			f.Register(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatalf("Parse(%v): %v", tc.args, err)
			}

			got := fileValues
			if err := f.Apply(MediaConfig{
				Model:        &got.model,
				ReplyMode:    &got.replyMode,
				StdinReplace: &got.stdinReplace,
				OutputDir:    &got.dir,
				OutputPrefix: &got.prefix,
			}); err != nil {
				t.Fatalf("Apply(%v): %v", tc.args, err)
			}

			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Test_mediaFlagsApplyExpandsOutputDir pins the output dir as a user path: a
// leading ~ and $VAR expand whether the value came from the file or the flag.
func Test_mediaFlagsApplyExpandsOutputDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	spec := MediaFlagSpec{DirNames: []string{"xd"}, DirDefault: "/default"}
	testCases := []struct {
		desc, file, flagValue, want string
	}{
		{desc: "file value with ~", file: "~/Pictures", want: filepath.Join(home, "Pictures")},
		{desc: "file value with a bare ~", file: "~", want: home},
		{desc: "file value with $VAR", file: "$HOME/Pictures", want: filepath.Join(home, "Pictures")},
		{desc: "flag with ~ beats the file value", file: "/file", flagValue: "~/Videos", want: filepath.Join(home, "Videos")},
		{desc: "flag with $VAR wins", file: "/file", flagValue: "$HOME/Videos", want: filepath.Join(home, "Videos")},
		{desc: "plain absolute path is unchanged", file: "/file", want: "/file"},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			f := NewMediaFlags(spec)
			f.Register(fs)
			var args []string
			if tc.flagValue != "" {
				args = []string{"-xd", tc.flagValue}
			}
			if err := fs.Parse(args); err != nil {
				t.Fatalf("Parse(%v): %v", args, err)
			}

			dir := tc.file
			var model, stdinReplace, prefix string
			var replyMode bool
			if err := f.Apply(MediaConfig{
				Model:        &model,
				ReplyMode:    &replyMode,
				StdinReplace: &stdinReplace,
				OutputDir:    &dir,
				OutputPrefix: &prefix,
			}); err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if dir != tc.want {
				t.Fatalf("output dir = %q, want %q", dir, tc.want)
			}
		})
	}
}

// Test_mediaFlagsApplyWithoutHome proves an unresolvable ~ is an error, not a
// literal path.
func Test_mediaFlagsApplyWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	f := NewMediaFlags(MediaFlagSpec{DirNames: []string{"xd"}, DirDefault: "/default"})
	f.Register(fs)

	dir := "~/Pictures"
	var model, stdinReplace, prefix string
	var replyMode bool
	err := f.Apply(MediaConfig{
		Model:        &model,
		ReplyMode:    &replyMode,
		StdinReplace: &stdinReplace,
		OutputDir:    &dir,
		OutputPrefix: &prefix,
	})
	if err == nil {
		t.Fatalf("Apply with an unset HOME = %q, want an error", dir)
	}
	if !strings.Contains(err.Error(), "output dir") {
		t.Fatalf("error = %v, want it to name the output dir", err)
	}
	if dir != "~/Pictures" {
		t.Fatalf("output dir = %q after a failed Apply, want it unchanged", dir)
	}
}

// Test_textFlagsRegistration pins every flag name of the composed text
// surface, so a group refactor cannot silently drop a name.
func Test_textFlagsRegistration(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	tf := NewTextFlags()
	tf.Raw.Register(fs)
	tf.ReplyStdin.Register(fs)
	tf.AgentText.Register(fs)
	tf.QueryText.Register(fs)
	for _, name := range []string{
		"r", "raw", "re", "reply", "I", "replace", "i",
		"cm", "chat-model", "t", "tools", "cmd-ban", "cmd-allow", "lb", "lookback",
		"mt", "max-tokens", "mtc", "max-tool-calls", "max-tool-calls-after-handover",
		"g", "glob", "p", "profile", "prp", "profile-path", "n", "non-interactive",
		"dre", "dir-reply", "s", "skills", "rf", "response-format", "asc", "add-shell-context",
		"summarize", "sm", "summary-model", "qs", "query-summary", "ephemeral",
	} {
		if fs.Lookup(name) == nil {
			t.Fatalf("flag %q missing from the text surface", name)
		}
	}
}

func Test_cmdAllowFlag(t *testing.T) {
	g, _ := parseAgentText(t, "-cmd-allow", "git add,git commit")
	if got := g.CmdAllow.Value(); got != "git add,git commit" {
		t.Fatalf("CmdAllow = %q", got)
	}

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	g.Register(fs)
	f := fs.Lookup("cmd-allow")
	if f == nil {
		t.Fatal("cmd-allow flag is not registered")
	}
	for _, want := range []string{"local", "this run", "inherited"} {
		if !strings.Contains(f.Usage, want) {
			t.Fatalf("cmd-allow usage %q does not contain %q", f.Usage, want)
		}
	}
}

// Test_chatFlagsRegistration pins the chat surface. Every chat subcommand
// reads stored transcripts and runs no model, so the agent group's model,
// tool and limit flags are inert there and must not be offered. Profile is
// the exception: continuing a chat stamps it for later -dre queries.
func Test_chatFlagsRegistration(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cf := &ChatFlags{}
	cf.Register(fs)
	for _, name := range []string{"r", "raw", "n", "non-interactive", "p", "profile"} {
		if fs.Lookup(name) == nil {
			t.Fatalf("flag %q missing from the chat surface", name)
		}
	}
	for _, name := range []string{
		"cm", "chat-model", "t", "tools", "mt", "max-tokens", "mtc",
		"max-tool-calls", "max-tool-calls-after-handover", "cmd-ban", "cmd-allow",
		"lb", "lookback", "g", "glob", "am", "audio-model", "af",
		"audio-format", "prp", "profile-path", "re", "reply", "dre",
	} {
		if fs.Lookup(name) != nil {
			t.Fatalf("flag %q does nothing on chat and must not be registered", name)
		}
	}
}

// TestSummarizeFlags_register pins the chat summarize surface: the batch
// flags register under their short and long names with the documented
// defaults; the window is positional, so no flag carries it.
func TestSummarizeFlags_register(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sf := NewSummarizeFlags()
	sf.Register(fs)
	for _, name := range []string{"force", "y", "yes", "workers", "sm", "summary-model"} {
		if fs.Lookup(name) == nil {
			t.Fatalf("flag %q missing from the summarize surface", name)
		}
	}
	if fs.Lookup("since") != nil {
		t.Fatal("the window is positional; -since must not exist")
	}
	if sf.Force.Value() || sf.Yes.Value() || sf.SummaryModel.Value() != "" {
		t.Fatalf("unexpected defaults: %+v", sf)
	}
	if sf.Workers.Value() != 4 {
		t.Fatalf("workers default = %d, want 4", sf.Workers.Value())
	}
	if err := fs.Parse([]string{"-force", "-yes", "-workers", "2", "--summary-model", "test"}); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !sf.Force.Value() || !sf.Yes.Value() || sf.Workers.Value() != 2 || sf.SummaryModel.Value() != "test" {
		t.Fatalf("parsed values: %+v", sf)
	}
}

// Test_loopFlagsRegistration pins the loop surface: the mode flag, the
// iteration bound and the verification gate, with both spellings of each
// alias pair on one value.
func Test_loopFlagsRegistration(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	lf := NewLoopFlags()
	lf.Register(fs)
	for _, name := range []string{"l", "loop", "mi", "max-iterations", "check"} {
		if fs.Lookup(name) == nil {
			t.Fatalf("flag %q missing from the loop surface", name)
		}
	}
	if lf.Loop.Value() || lf.MaxIterations.Value() != 10 || lf.Check.Value() != "" {
		t.Fatalf("unexpected defaults: %+v", lf)
	}
	if err := fs.Parse([]string{"-l", "-mi", "3", "-check", "go test ./..."}); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !lf.Loop.Value() || lf.MaxIterations.Value() != 3 || lf.Check.Value() != "go test ./..." {
		t.Fatalf("parsed values: %+v", lf)
	}
	if err := lf.Validate(); err != nil {
		t.Fatalf("Validate with -l: %v", err)
	}
}

// Test_loopFlagsValidate pins that a loop-only flag without -l is an error
// rather than a flag that silently configures nothing.
func Test_loopFlagsValidate(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "plain query", args: nil},
		{name: "explicit false", args: []string{"-l=false"}},
		{name: "iterations without -l", args: []string{"-mi", "3"}, want: "-max-iterations requires -l"},
		{name: "check without -l", args: []string{"-check", "true"}, want: "-check requires -l"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			lf := NewLoopFlags()
			lf.Register(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatalf("Parse: %v", err)
			}
			err := lf.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate(%v) = %v, want nil", tc.args, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || !errors.Is(err, ErrLoopFlagWithoutMode) {
				t.Fatalf("Validate(%v) = %v, want %q matching ErrLoopFlagWithoutMode", tc.args, err, tc.want)
			}
		})
	}
}

// Test_ContinueFlags pins what `chat continue` takes beside the chat tree's
// -r, -n and -p: the query flags, which it passes on as -name=value, without
// -dre (the chat named is the one continued), without the repeatable -img
// and without -ephemeral (continuing a chat in place is saving it).
func Test_ContinueFlags(t *testing.T) {
	fs := flag.NewFlagSet("continue", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var cf ChatFlags
	cf.Register(fs)
	g := NewContinueFlags()
	g.Register(fs)
	for _, name := range []string{"r", "n", "p", "cm", "am", "prp", "profile-path", "reply-only", "t", "cmd-allow", "qs"} {
		if fs.Lookup(name) == nil {
			t.Fatalf("flag %q missing from chat continue", name)
		}
	}
	for _, name := range []string{"dre", "dir-reply", "re", "img", "l", "ephemeral"} {
		if fs.Lookup(name) != nil {
			t.Fatalf("flag %q offered by chat continue", name)
		}
	}
	args := []string{"-r", "-n", "-p", "work", "-reply-only", "-cm", "or:m", "-am", "a b", "-prp", "cchub:a/b#sha256=c", "-cmd-allow", "git commit", "-qs=false", "id", "go on"}
	if err := fs.Parse(args); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := []string{"-am=a b", "-cm=or:m", "-cmd-allow=git commit", "-prp=cchub:a/b#sha256=c", "-qs=false", "-reply-only=true"}
	if got := g.Tokens(fs); !slices.Equal(got, want) {
		t.Fatalf("Tokens = %q, want %q", got, want)
	}
	if !cf.Raw.Value() || !cf.NonInteractive.Value() || cf.Profile.Value() != "work" || !slices.Equal(fs.Args(), []string{"id", "go on"}) {
		t.Fatalf("chat flags r=%t n=%t p=%q args %q", cf.Raw.Value(), cf.NonInteractive.Value(), cf.Profile.Value(), fs.Args())
	}
}
