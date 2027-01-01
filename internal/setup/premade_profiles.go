package setup

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	exampleprofiles "github.com/baalimago/clai/examples/profiles"
	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/runenv"
	"github.com/baalimago/clai/internal/utils"
)

// premadeProfilesStateFile records every premade name this installation has
// offered, so a profile the user deleted is never recreated.
const premadeProfilesStateFile = "premade_profiles.json"

var premadeProfileNames = []string{"fix", "orchestrate", "plan", "review", "validate", "work"}

type premadeProfilesState struct {
	Seeded []string `json:"seeded"`
}

// seedPremadeProfiles offers each premade profile once. An existing file is
// never overwritten; a name recorded in the state file is skipped even when
// its file is gone, so a deleted profile stays deleted.
func seedPremadeProfiles(ctx context.Context, confDir string) error {
	statePath := filepath.Join(confDir, premadeProfilesStateFile)
	state, exists, err := readPremadeProfilesState(statePath)
	if err != nil {
		return err
	}
	seeded := make(map[string]bool, len(state.Seeded))
	for _, name := range state.Seeded {
		seeded[name] = true
	}
	changed := !exists
	profilesDir := filepath.Join(confDir, "profiles")
	for _, name := range premadeProfileNames {
		if seeded[name] {
			continue
		}
		dest := filepath.Join(profilesDir, name+".json")
		_, statErr := os.Stat(dest)
		switch {
		case statErr == nil:
			seeded[name] = true
			changed = true
			continue
		case !errors.Is(statErr, fs.ErrNotExist):
			return diag.Errorf("stat premade profile %q: %w", dest, statErr)
		}
		body, readErr := exampleprofiles.Premade.ReadFile(name + ".json")
		if readErr != nil {
			return diag.Errorf("read embedded premade profile %q: %w", name, readErr)
		}
		if err := os.MkdirAll(profilesDir, 0o755); err != nil {
			return diag.Errorf("create profiles dir %q: %w", profilesDir, err)
		}
		if err := utils.WriteFileAtomic(dest, body, 0o644); err != nil {
			return diag.Errorf("seed premade profile %q: %w", dest, err)
		}
		runenv.Debugf(ctx, runenv.SubsystemConfig, "seeded premade profile %q", dest)
		seeded[name] = true
		changed = true
	}
	if !changed {
		return nil
	}
	names := make([]string, 0, len(seeded))
	for name := range seeded {
		names = append(names, name)
	}
	slices.Sort(names)
	state = premadeProfilesState{Seeded: names}
	// The marker is written last: a failed write retries next run, and once
	// written no offered name is seeded again.
	return utils.CreateFile(statePath, &state)
}

func readPremadeProfilesState(path string) (premadeProfilesState, bool, error) {
	body, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return premadeProfilesState{}, false, nil
	}
	if err != nil {
		return premadeProfilesState{}, false, diag.Errorf("read premade profiles state %q: %w", path, err)
	}
	var state premadeProfilesState
	if err := json.Unmarshal(body, &state); err != nil {
		return premadeProfilesState{}, true, diag.Errorf("parse premade profiles state %q: %w", path, err)
	}
	return state, true, nil
}
