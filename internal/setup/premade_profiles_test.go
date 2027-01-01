package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	exampleprofiles "github.com/baalimago/clai/examples/profiles"
	"github.com/baalimago/clai/internal/utils"
)

func assertPremadeFile(t *testing.T, confDir, name string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(confDir, "profiles", name+".json"))
	if err != nil {
		t.Fatalf("ReadFile(%s.json): %v", name, err)
	}
	want, err := exampleprofiles.Premade.ReadFile(name + ".json")
	if err != nil {
		t.Fatalf("ReadFile(embedded %s.json): %v", name, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("profiles/%s.json differs from the embedded premade profile", name)
	}
}

func readSeededNames(t *testing.T, confDir string) []string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(confDir, premadeProfilesStateFile))
	if err != nil {
		t.Fatalf("ReadFile(state): %v", err)
	}
	var state premadeProfilesState
	if err := json.Unmarshal(body, &state); err != nil {
		t.Fatalf("Unmarshal(state): %v", err)
	}
	return state.Seeded
}

func Test_seedPremadeProfiles_freshConfigDirGetsAllSix(t *testing.T) {
	confDir := t.TempDir()
	if err := seedPremadeProfiles(procCtx(), confDir); err != nil {
		t.Fatalf("seedPremadeProfiles: %v", err)
	}
	for _, name := range premadeProfileNames {
		assertPremadeFile(t, confDir, name)
	}
	if got := readSeededNames(t, confDir); !slices.Equal(got, premadeProfileNames) {
		t.Fatalf("seeded names = %v, want %v", got, premadeProfileNames)
	}
}

func Test_seedPremadeProfiles_deletedProfileStaysDeleted(t *testing.T) {
	confDir := t.TempDir()
	if err := seedPremadeProfiles(procCtx(), confDir); err != nil {
		t.Fatalf("first seedPremadeProfiles: %v", err)
	}
	deleted := filepath.Join(confDir, "profiles", "plan.json")
	if err := os.Remove(deleted); err != nil {
		t.Fatalf("Remove(plan.json): %v", err)
	}
	if err := seedPremadeProfiles(procCtx(), confDir); err != nil {
		t.Fatalf("second seedPremadeProfiles: %v", err)
	}
	if _, err := os.Stat(deleted); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted plan.json stat = %v, want fs.ErrNotExist", err)
	}
	if got := readSeededNames(t, confDir); !slices.Contains(got, "plan") {
		t.Fatalf("state = %v, want plan recorded as offered", got)
	}
}

func Test_seedPremadeProfiles_doesNotOverwriteExistingProfile(t *testing.T) {
	confDir := t.TempDir()
	profilesDir := filepath.Join(confDir, "profiles")
	if err := os.MkdirAll(profilesDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	custom := []byte(`{"model":"mine","prompt":"mine"}`)
	existing := filepath.Join(profilesDir, "plan.json")
	if err := os.WriteFile(existing, custom, 0o644); err != nil {
		t.Fatalf("WriteFile(plan.json): %v", err)
	}
	if err := seedPremadeProfiles(procCtx(), confDir); err != nil {
		t.Fatalf("seedPremadeProfiles: %v", err)
	}
	got, err := os.ReadFile(existing)
	if err != nil {
		t.Fatalf("ReadFile(plan.json): %v", err)
	}
	if !bytes.Equal(got, custom) {
		t.Fatalf("existing plan.json = %q, want it untouched", got)
	}
	for _, name := range premadeProfileNames {
		if name != "plan" {
			assertPremadeFile(t, confDir, name)
		}
	}
	if got := readSeededNames(t, confDir); !slices.Contains(got, "plan") {
		t.Fatalf("state = %v, want the existing plan recorded as offered", got)
	}
}

func Test_seedPremadeProfiles_statePresentCreatesNothing(t *testing.T) {
	confDir := t.TempDir()
	state := premadeProfilesState{Seeded: slices.Clone(premadeProfileNames)}
	if err := utils.CreateFile(filepath.Join(confDir, premadeProfilesStateFile), &state); err != nil {
		t.Fatalf("CreateFile(state): %v", err)
	}
	if err := seedPremadeProfiles(procCtx(), confDir); err != nil {
		t.Fatalf("seedPremadeProfiles: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(confDir, "profiles"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadDir(profiles): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("profiles dir = %v, want nothing created", entries)
	}
}

func Test_seedPremadeProfiles_corruptStateReturnsError(t *testing.T) {
	confDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(confDir, premadeProfilesStateFile), []byte("{not-json"), 0o644); err != nil {
		t.Fatalf("WriteFile(state): %v", err)
	}
	if err := seedPremadeProfiles(procCtx(), confDir); err == nil {
		t.Fatal("seedPremadeProfiles with corrupt state returned nil, want error")
	}
	if _, err := os.Stat(filepath.Join(confDir, "profiles", "plan.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("plan.json stat = %v, want it not seeded on corrupt state", err)
	}
}

func Test_seedPremadeProfiles_statErrorReturnsError(t *testing.T) {
	confDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(confDir, "profiles"), []byte("not a dir"), 0o644); err != nil {
		t.Fatalf("WriteFile(profiles): %v", err)
	}
	err := seedPremadeProfiles(procCtx(), confDir)
	if err == nil {
		t.Fatal("seedPremadeProfiles over a file profiles path returned nil, want error")
	}
	if _, statErr := os.Stat(filepath.Join(confDir, premadeProfilesStateFile)); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("marker stat = %v, want it not written", statErr)
	}
}

func Test_seedPremadeProfiles_mkdirErrorReturnsError(t *testing.T) {
	confDir := t.TempDir()
	if err := os.Symlink(filepath.Join(confDir, "nowhere"), filepath.Join(confDir, "profiles")); err != nil {
		t.Fatalf("Symlink(profiles): %v", err)
	}
	if err := seedPremadeProfiles(procCtx(), confDir); err == nil {
		t.Fatal("seedPremadeProfiles with a dangling profiles symlink returned nil, want error")
	}
	if _, err := os.Stat(filepath.Join(confDir, premadeProfilesStateFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("marker stat = %v, want it not written", err)
	}
}

func Test_seedPremadeProfiles_writeErrorReturnsError(t *testing.T) {
	confDir := t.TempDir()
	profilesDir := filepath.Join(confDir, "profiles")
	if err := os.MkdirAll(profilesDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(profiles): %v", err)
	}
	if err := os.Chmod(profilesDir, 0o555); err != nil {
		t.Fatalf("Chmod(profiles): %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(profilesDir, 0o755) })
	if err := seedPremadeProfiles(procCtx(), confDir); err == nil {
		t.Fatal("seedPremadeProfiles into a read-only profiles dir returned nil, want error")
	}
	if _, err := os.Stat(filepath.Join(confDir, premadeProfilesStateFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("marker stat = %v, want it not written", err)
	}
}

func Test_ConfigRunPrep_seedsPremadeProfilesOnce(t *testing.T) {
	confDir := t.TempDir()
	t.Setenv("CLAI_CONFIG_DIR", confDir)
	_, announcements, err := ConfigRunPrep(context.Background(), true)
	if err != nil {
		t.Fatalf("ConfigRunPrep: %v", err)
	}
	if len(announcements) != 0 {
		t.Fatalf("premade profiles must match the current schema, got announcements %v", announcements)
	}
	for _, name := range premadeProfileNames {
		assertPremadeFile(t, confDir, name)
	}
	deleted := filepath.Join(confDir, "profiles", "plan.json")
	if err := os.Remove(deleted); err != nil {
		t.Fatalf("Remove(plan.json): %v", err)
	}
	if _, _, err := ConfigRunPrep(context.Background(), true); err != nil {
		t.Fatalf("second ConfigRunPrep: %v", err)
	}
	if _, err := os.Stat(deleted); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted plan.json stat = %v, want it to stay deleted", err)
	}
}

func Test_ConfigRunPrep_rawRunDoesNotSeedPremadeProfiles(t *testing.T) {
	confDir := t.TempDir()
	t.Setenv("CLAI_CONFIG_DIR", confDir)
	old := utils.ReadonlyConfig
	utils.ReadonlyConfig = true
	t.Cleanup(func() { utils.ReadonlyConfig = old })
	if _, _, err := ConfigRunPrep(context.Background(), true); err != nil {
		t.Fatalf("ConfigRunPrep: %v", err)
	}
	if _, err := os.Stat(filepath.Join(confDir, "profiles", "plan.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("raw run plan.json stat = %v, want no seed", err)
	}
}
