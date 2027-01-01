package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baalimago/clai/e2e/e2etest"
	"github.com/baalimago/go_away_boilerplate/pkg/testboil"
)

func Test_goldenFile_CONFDIR_prints_config_dir(t *testing.T) {
	oldArgs := os.Args
	t.Cleanup(func() {
		os.Args = oldArgs
	})

	confDir := e2etest.SetupMainTestConfigDir(t)

	var gotStatus int
	stdout := testboil.CaptureStdout(t, func(t *testing.T) {
		gotStatus = harness.Run(strings.Split("confdir", " "))
	})

	testboil.FailTestIfDiff(t, gotStatus, 0)
	testboil.FailTestIfDiff(t, stdout, confDir+"\n")
}

func Test_goldenFile_CONFDIR_prints_registered_subdir(t *testing.T) {
	oldArgs := os.Args
	t.Cleanup(func() {
		os.Args = oldArgs
	})

	confDir := e2etest.SetupMainTestConfigDir(t)

	var gotStatus int
	stdout := testboil.CaptureStdout(t, func(t *testing.T) {
		gotStatus = harness.Run(strings.Split("confdir mcpServers", " "))
	})

	testboil.FailTestIfDiff(t, gotStatus, 0)
	testboil.FailTestIfDiff(t, stdout, filepath.Join(confDir, "mcpServers")+"\n")
}

func Test_goldenFile_CONFDIR_unknown_subpath_errors(t *testing.T) {
	oldArgs := os.Args
	t.Cleanup(func() {
		os.Args = oldArgs
	})

	_ = e2etest.SetupMainTestConfigDir(t)

	var gotStatus int
	stdout := testboil.CaptureStdout(t, func(t *testing.T) {
		gotStatus = harness.Run(strings.Split("confdir definitely-not-a-real-path", " "))
	})

	if gotStatus == 0 {
		t.Fatalf("expected non-zero status code")
	}
	if stdout != "" {
		t.Fatalf("expected no stdout, got: %q", stdout)
	}
}

// Test_goldenFile_usage_mentions_confdir_command pins that the documented
// spelling of `confdir` is `config dir`: the usage table holds `config` and
// not the hidden alias.
func Test_goldenFile_usage_mentions_confdir_command(t *testing.T) {
	_ = e2etest.SetupMainTestConfigDir(t)

	var gotStatus int
	stdout := testboil.CaptureStdout(t, func(t *testing.T) {
		gotStatus = harness.Run(nil)
	})

	testboil.FailTestIfDiff(t, gotStatus, 1)
	testboil.AssertStringContains(t, stdout, "config")
	testboil.AssertStringContains(t, stdout, "The config store: edit, list, schema, validate, publish and dir")
	if strings.Contains(stdout, "\n  confdir ") {
		t.Fatalf("usage must not list the hidden confdir alias, got:\n%s", stdout)
	}
}

// Test_e2e_query_migrates_mode_configs proves the united config migration:
// every config-touching command upgrades the mode configs before running, so
// a downgraded textConfig.json is repaired and announced even by commands
// that never load the other mode configs themselves (config migration
// design, Q5; scoped to config-touching commands by the cmd/flag refactor).
func Test_e2e_query_migrates_mode_configs(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	e2etest.WriteJSONFileAny(t, filepath.Join(confDir, "textConfig.json"), map[string]any{
		"model": "test",
	})

	stdout, stderr, status := harness.RunOneStreams(t, confDir, "-cm test q hello")
	if status != 0 {
		t.Fatalf("expected zero status, got %d. stdout=%q", status, stdout)
	}
	if !strings.Contains(stderr, "added new field(s) to textConfig.json:") {
		t.Fatalf("expected the config upgrade announcement for a non-setup command, got:\n%s", stdout)
	}
	regenerated, err := os.ReadFile(filepath.Join(confDir, "textConfig.json"))
	if err != nil {
		t.Fatalf("ReadFile(textConfig.json): %v", err)
	}
	if !strings.Contains(string(regenerated), `"stoploss"`) {
		t.Fatalf("expected stoploss appended to textConfig.json:\n%s", regenerated)
	}
}

// Test_e2e_raw_run_does_not_migrate_configs pins the raw-mode contract: raw
// (machine-readable) runs fill missing fields in memory but never rewrite the
// mode configs and never pollute the machine output with upgrade
// announcements. This is what keeps shell hooks such as
// `clai -r chat dirv2` (run by a zsh precmd) from silently migrating the
// user's configs before their own commands run.
func Test_e2e_raw_run_does_not_migrate_configs(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	e2etest.WriteJSONFileAny(t, filepath.Join(confDir, "textConfig.json"), map[string]any{
		"model": "test",
	})

	stdout, status := harness.RunOne(t, confDir, "-r -cm test q hello")
	if status != 0 {
		t.Fatalf("expected zero status, got %d. stdout=%q", status, stdout)
	}
	if strings.Contains(stdout, "added new field(s)") {
		t.Fatalf("raw run must not announce, got:\n%s", stdout)
	}
	regenerated, err := os.ReadFile(filepath.Join(confDir, "textConfig.json"))
	if err != nil {
		t.Fatalf("ReadFile(textConfig.json): %v", err)
	}
	if strings.Contains(string(regenerated), `"stoploss"`) {
		t.Fatalf("raw run must not migrate textConfig.json:\n%s", regenerated)
	}
}

// Test_e2e_query_migrates_profiles proves the united config migration also
// covers every profiles/*.json: a profile that predates the current schema is
// upgraded in place and announced even when it is never selected via
// -p/-profile-path (config migration design, Q5 extension).
func Test_e2e_query_migrates_profiles(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	e2etest.WriteJSONFileAny(t, filepath.Join(confDir, "profiles", "john.json"), map[string]any{
		"name":  "john",
		"model": "test",
	})

	stdout, stderr, status := harness.RunOneStreams(t, confDir, "-cm test q hello")
	if status != 0 {
		t.Fatalf("expected zero status, got %d. stdout=%q", status, stdout)
	}
	if !strings.Contains(stderr, "added new field(s) to john.json:") {
		t.Fatalf("expected the profile upgrade announcement, got:\n%s", stdout)
	}
	regenerated, err := os.ReadFile(filepath.Join(confDir, "profiles", "john.json"))
	if err != nil {
		t.Fatalf("ReadFile(john.json): %v", err)
	}
	for _, want := range []string{`"use_tools"`, `"save-reply-as-conv"`, `"prompt"`} {
		if !strings.Contains(string(regenerated), want) {
			t.Fatalf("expected %s appended to john.json:\n%s", want, regenerated)
		}
	}
}

// Test_e2e_raw_run_does_not_migrate_profiles pins the raw-mode contract for
// profiles: a raw (machine-readable) run fills missing profile fields in
// memory but never rewrites profiles/*.json and never announces.
func Test_e2e_raw_run_does_not_migrate_profiles(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	e2etest.WriteJSONFileAny(t, filepath.Join(confDir, "profiles", "john.json"), map[string]any{
		"name":  "john",
		"model": "test",
	})

	stdout, status := harness.RunOne(t, confDir, "-r -cm test q hello")
	if status != 0 {
		t.Fatalf("expected zero status, got %d. stdout=%q", status, stdout)
	}
	if strings.Contains(stdout, "added new field(s)") {
		t.Fatalf("raw run must not announce, got:\n%s", stdout)
	}
	regenerated, err := os.ReadFile(filepath.Join(confDir, "profiles", "john.json"))
	if err != nil {
		t.Fatalf("ReadFile(john.json): %v", err)
	}
	if strings.Contains(string(regenerated), `"use_tools"`) {
		t.Fatalf("raw run must not migrate john.json:\n%s", regenerated)
	}
}

// Test_e2e_query_seeds_premade_profiles_once proves the united migration
// installs the shipped role profiles on a new config dir and records them in
// premade_profiles.json, so a profile the user deletes stays deleted.
func Test_e2e_query_seeds_premade_profiles_once(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	stdout, stderr, status := harness.RunOneStreams(t, confDir, "-cm test q hello")
	if status != 0 {
		t.Fatalf("expected zero status, got %d. stdout=%q stderr=%q", status, stdout, stderr)
	}
	names := []string{"fix", "orchestrate", "plan", "review", "validate", "work"}
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(confDir, "profiles", name+".json")); err != nil {
			t.Fatalf("premade profile %q was not seeded: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(confDir, "premade_profiles.json")); err != nil {
		t.Fatalf("seed marker: %v", err)
	}
	deleted := filepath.Join(confDir, "profiles", "plan.json")
	if err := os.Remove(deleted); err != nil {
		t.Fatalf("Remove(plan.json): %v", err)
	}
	stdout, stderr, status = harness.RunOneStreams(t, confDir, "-cm test q hello")
	if status != 0 {
		t.Fatalf("second run: status %d stdout=%q stderr=%q", status, stdout, stderr)
	}
	if _, err := os.Stat(deleted); !os.IsNotExist(err) {
		t.Fatalf("deleted plan.json stat = %v, want it to stay deleted", err)
	}
}

// Test_e2e_corrupt_premade_marker_warns_and_runs proves a corrupt
// premade_profiles.json warns and the query still runs; nothing seeded.
func Test_e2e_corrupt_premade_marker_warns_and_runs(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	marker := filepath.Join(confDir, "premade_profiles.json")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", confDir, err)
	}
	if err := os.WriteFile(marker, []byte("{not-json"), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", marker, err)
	}
	stdout, stderr, status := harness.RunOneStreams(t, confDir, "-cm test q hello")
	if status != 0 {
		t.Fatalf("status = %d, want 0. stdout=%q stderr=%q", status, stdout, stderr)
	}
	if !strings.Contains(stderr, "failed to seed premade profiles") {
		t.Fatalf("stderr %q lacks the seed warning", stderr)
	}
	if _, err := os.Stat(filepath.Join(confDir, "profiles", "plan.json")); !os.IsNotExist(err) {
		t.Fatalf("plan.json stat = %v, want nothing seeded on corrupt marker", err)
	}
}

// Test_e2e_query_migrates_profiles_skips_broken_and_non_json_files pins the
// broken-profile policy: a malformed profile warns and is skipped (same policy
// as the mode configs), non-JSON files are never touched, and one broken file
// does not block the migration of the others.
func Test_e2e_query_migrates_profiles_skips_broken_and_non_json_files(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	e2etest.WriteJSONFileAny(t, filepath.Join(confDir, "profiles", "john.json"), map[string]any{
		"name":  "john",
		"model": "test",
	})
	if err := os.WriteFile(filepath.Join(confDir, "profiles", "broken.json"), []byte("{not-json"), 0o644); err != nil {
		t.Fatalf("WriteFile(broken.json): %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "profiles", "notes.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteFile(notes.txt): %v", err)
	}

	stdout, stderr, status := harness.RunOneStreams(t, confDir, "-cm test q hello")
	if status != 0 {
		t.Fatalf("expected zero status, got %d. stdout=%q", status, stdout)
	}
	if !strings.Contains(stderr, "failed to upgrade profile broken.json") {
		t.Fatalf("expected a warning for the broken profile, got:\n%s", stderr)
	}
	if !strings.Contains(stderr, "added new field(s) to john.json:") {
		t.Fatalf("expected the profile upgrade announcement, got:\n%s", stderr)
	}
	if strings.Contains(stdout+stderr, "notes.txt") {
		t.Fatalf("non-JSON files must not be migrated or announced, got:\n%s", stdout)
	}
}

// Test_e2e_confdir_is_side_effect_free pins the cmd/flag-refactor invariant:
// confdir never loads themes nor runs the united config migration, so shell
// completion helpers and scripts can call it without touching any config.
func Test_e2e_confdir_is_side_effect_free(t *testing.T) {
	confDir := e2etest.SetupMainTestConfigDir(t)
	e2etest.WriteJSONFileAny(t, filepath.Join(confDir, "textConfig.json"), map[string]any{
		"model": "test",
	})

	stdout, status := harness.RunOne(t, confDir, "confdir")
	if status != 0 {
		t.Fatalf("expected zero status, got %d. stdout=%q", status, stdout)
	}
	if strings.Contains(stdout, "added new field(s)") {
		t.Fatalf("confdir must not migrate configs, got:\n%s", stdout)
	}
	regenerated, err := os.ReadFile(filepath.Join(confDir, "textConfig.json"))
	if err != nil {
		t.Fatalf("ReadFile(textConfig.json): %v", err)
	}
	if strings.Contains(string(regenerated), `"stoploss"`) {
		t.Fatalf("confdir must not migrate textConfig.json:\n%s", regenerated)
	}
}
