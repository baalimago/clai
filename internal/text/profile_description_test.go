package text

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baalimago/clai/internal/utils"
)

func Test_ProfileDescriptionSurvivesLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "described.json")
	body := `{"name":"described","model":"test","prompt":"Base system prompt.","description":"A described profile."}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	loaded, err := loadProfile(path)
	if err != nil {
		t.Fatalf("loadProfile: %v", err)
	}
	if loaded.Description != "A described profile." {
		t.Fatalf("Description = %q, want the profile description", loaded.Description)
	}
	if loaded.Prompt != "Base system prompt." {
		t.Fatalf("Prompt = %q, want it unchanged", loaded.Prompt)
	}
	if strings.Contains(loaded.Prompt, loaded.Description) {
		t.Fatal("description leaked into Prompt")
	}
}

func Test_ProfileDescriptionRoundTripMigration(t *testing.T) {
	profilesDir := filepath.Join(t.TempDir(), "profiles")
	if err := os.MkdirAll(profilesDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	path := filepath.Join(profilesDir, "described.json")
	body := `{"model":"test","prompt":"Base system prompt.","description":"Kept through migration"}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	loaded, err := utils.LoadConfigFromFile(context.Background(), profilesDir, "described.json", nil, &DefaultProfile)
	if err != nil {
		t.Fatalf("LoadConfigFromFile: %v", err)
	}
	if loaded.Description != "Kept through migration" {
		t.Fatalf("loaded Description = %q, want it preserved", loaded.Description)
	}
	rewritten, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(rewritten), `"description": "Kept through migration"`) {
		t.Fatalf("migration dropped description:\n%s", rewritten)
	}
}
