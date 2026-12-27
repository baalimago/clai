package text

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baalimago/clai/internal"
	pkgtools "github.com/baalimago/clai/pkg/tools"
)

func Test_setupCmdBanConfig_AppendsParsedFlagEntries(t *testing.T) {
	tests := []struct {
		name    string
		base    []string
		flagVal string
		want    []string
	}{
		{
			name:    "No flag leaves base unchanged",
			base:    []string{"rm"},
			flagVal: "",
			want:    []string{"rm"},
		},
		{
			name:    "Flag entries append to base",
			base:    []string{"rm"},
			flagVal: "sudo",
			want:    []string{"rm", "sudo"},
		},
		{
			name:    "Stray spaces are trimmed",
			base:    nil,
			flagVal: "rm, sudo",
			want:    []string{"rm", "sudo"},
		},
		{
			name:    "Empty segments are dropped",
			base:    nil,
			flagVal: "rm,,sudo",
			want:    []string{"rm", "sudo"},
		},
		{
			name:    "Only empty segments add nothing",
			base:    []string{"rm"},
			flagVal: ",,",
			want:    []string{"rm"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tConf := Configurations{CmdBan: slices.Clone(tt.base)}
			setupCmdBanConfig(&tConf, tt.flagVal)
			if !slices.Equal(tConf.CmdBan, tt.want) {
				t.Fatalf("expected CmdBan %v, got %v", tt.want, tConf.CmdBan)
			}
		})
	}
}

// A nested run adds the bans its parent handed down in CmdBanEnv; nothing
// it is given removes one.
func Test_setupCmdBanConfig_AppendsInheritedEntries(t *testing.T) {
	tConf := Configurations{CmdBan: []string{"git push"}}
	setupInheritedCmdBan(&tConf, "rm\ngit commit\n")
	if want := []string{"git push", "rm", "git commit"}; !slices.Equal(tConf.CmdBan, want) {
		t.Fatalf("CmdBan = %q, want %q", tConf.CmdBan, want)
	}
	setupInheritedCmdBan(&tConf, "")
	if len(tConf.CmdBan) != 3 {
		t.Fatalf("empty inheritance changed CmdBan: %q", tConf.CmdBan)
	}
}

func Test_setupCmdAllowConfig_RemovesLocalEntries(t *testing.T) {
	tConf := Configurations{CmdBan: []string{
		"rm",           // textConfig.json
		"git add",      // profile
		" git commit ", // -cmd-ban, with defensive whitespace trimming
		"git commit",   // repeated local entry
		"git push",     // remains local
	}}

	err := setupCmdAllowConfig(&tConf, " git add, ,git commit ", "git add\ngit commit\nsudo\n")
	if err != nil {
		t.Fatalf("setupCmdAllowConfig: %v", err)
	}
	if want := []string{"rm", "git push"}; !slices.Equal(tConf.CmdBan, want) {
		t.Fatalf("CmdBan = %q, want %q", tConf.CmdBan, want)
	}

	setupInheritedCmdBan(&tConf, "git add\ngit commit\nsudo\n")
	if want := []string{"rm", "git push", "git add", "git commit", "sudo"}; !slices.Equal(tConf.CmdBan, want) {
		t.Fatalf("CmdBan after inheritance = %q, want %q", tConf.CmdBan, want)
	}
}

func Test_setupCmdAllowConfig_EmptyValueIsNoOp(t *testing.T) {
	for _, allow := range []string{"", " , , "} {
		t.Run(allow, func(t *testing.T) {
			tConf := Configurations{CmdBan: []string{"rm"}}
			if err := setupCmdAllowConfig(&tConf, allow, "rm\n"); err != nil {
				t.Fatalf("setupCmdAllowConfig: %v", err)
			}
			if !slices.Equal(tConf.CmdBan, []string{"rm"}) {
				t.Fatalf("CmdBan = %q, want unchanged", tConf.CmdBan)
			}
		})
	}
}

func Test_setupCmdAllowConfig_RejectsUnknownAndInheritedEntries(t *testing.T) {
	tests := []struct {
		name      string
		allow     string
		inherited string
		want      []string
	}{
		{name: "unknown local entry", allow: "git cmomit", want: []string{"git cmomit"}},
		{name: "inherited entry", allow: "git commit", inherited: "git commit\n", want: []string{"git commit", "inherited bans cannot be allowed"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tConf := Configurations{CmdBan: []string{"rm"}}
			err := setupCmdAllowConfig(&tConf, tt.allow, tt.inherited)
			if err == nil {
				t.Fatal("setupCmdAllowConfig returned nil error")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not contain %q", err, want)
				}
			}
			if !slices.Equal(tConf.CmdBan, []string{"rm"}) {
				t.Fatalf("failed allow changed CmdBan to %q", tConf.CmdBan)
			}
		})
	}
}

func Test_setupTextConfig_ReturnsCmdAllowError(t *testing.T) {
	tests := []struct {
		name      string
		inherited string
		want      string
	}{
		{name: "unknown", want: "git cmomit"},
		{name: "inherited", inherited: "git commit\n", want: "inherited bans cannot be allowed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			confDir := t.TempDir()
			t.Setenv("CLAI_CONFIG_DIR", confDir)
			t.Setenv(pkgtools.CmdBanEnv, tt.inherited)
			tf := internal.NewTextFlags()
			allow := "git cmomit"
			if tt.inherited != "" {
				allow = "git commit"
			}
			if err := tf.AgentText.CmdAllow.Set(allow); err != nil {
				t.Fatalf("Set cmd-allow: %v", err)
			}

			_, err := setupTextConfig(t.Context(), confDir, tf, []string{"q", "hello"}, nil, nil, nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("setupTextConfig error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func Test_setupTextConfig_CmdAllowRemovesEveryLocalSourceBeforeInheritance(t *testing.T) {
	confDir := t.TempDir()
	t.Setenv("CLAI_CONFIG_DIR", confDir)
	t.Setenv(pkgtools.CmdBanEnv, "git commit\n")

	conf := Default
	conf.CmdBan = []string{"rm"}
	data, err := json.Marshal(conf)
	if err != nil {
		t.Fatalf("Marshal config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "textConfig.json"), data, 0o600); err != nil {
		t.Fatalf("WriteFile config: %v", err)
	}
	profilesDir := filepath.Join(confDir, "profiles")
	if err := os.MkdirAll(profilesDir, 0o700); err != nil {
		t.Fatalf("MkdirAll profiles: %v", err)
	}
	profile := []byte(`{"name":"allow-test","model":"test","cmd-ban":["git add"]}`)
	if err := os.WriteFile(filepath.Join(profilesDir, "allow-test.json"), profile, 0o600); err != nil {
		t.Fatalf("WriteFile profile: %v", err)
	}

	tf := internal.NewTextFlags()
	for name, setting := range map[string]struct {
		flag  *internal.StringFlag
		value string
	}{
		"profile":   {flag: &tf.AgentText.Profile, value: "allow-test"},
		"cmd-ban":   {flag: &tf.AgentText.CmdBan, value: "git commit"},
		"cmd-allow": {flag: &tf.AgentText.CmdAllow, value: "rm,git add,git commit"},
	} {
		if err := setting.flag.Set(setting.value); err != nil {
			t.Fatalf("Set %s: %v", name, err)
		}
	}

	got, err := setupTextConfig(t.Context(), confDir, tf, []string{"q", "hello"}, nil, nil, nil)
	if err != nil {
		t.Fatalf("setupTextConfig: %v", err)
	}
	if want := []string{"git commit"}; !slices.Equal(got.CmdBan, want) {
		t.Fatalf("CmdBan = %q, want inherited-only %q", got.CmdBan, want)
	}
}
