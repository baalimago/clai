package text

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	exampleprofiles "github.com/baalimago/clai/examples/profiles"
)

var worklogRoles = []struct {
	name  string
	model string
}{
	{"orchestrate", "strong"},
	{"review", "strong"},
	{"plan", "cheap"},
	{"validate", "cheap"},
	{"work", "cheap"},
	{"fix", "cheap"},
}

func decodeEmbeddedRole(t *testing.T, name string) (Profile, struct {
	Description string `json:"description"`
},
) {
	t.Helper()
	raw, err := exampleprofiles.Premade.ReadFile(name + ".json")
	if err != nil {
		t.Fatalf("embedded %s.json: %v", name, err)
	}
	var p Profile
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("unmarshal text.Profile %s.json: %v", name, err)
	}
	var meta struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatalf("unmarshal description %s.json: %v", name, err)
	}
	return p, meta
}

func TestWorklogRoleProfilesCarryTheirContracts(t *testing.T) {
	for _, role := range worklogRoles {
		t.Run(role.name, func(t *testing.T) {
			p, meta := decodeEmbeddedRole(t, role.name)
			if p.Model != role.model {
				t.Fatalf("model = %q, want %q", p.Model, role.model)
			}
			if !p.UseTools {
				t.Fatal("use_tools = false, want a tool-carrying role")
			}
			for _, tool := range []string{"cmd", "date"} {
				if !slices.Contains(p.Tools, tool) {
					t.Fatalf("tools = %v, want %q", p.Tools, tool)
				}
			}
			if meta.Description == "" {
				t.Fatal("description is empty")
			}
			if want := "clai -p " + role.name + " q"; !strings.Contains(meta.Description, want) {
				t.Fatalf("description %q does not carry %q", meta.Description, want)
			}
			if want := "cchub:clai/" + role.name; !strings.Contains(p.Prompt, want) {
				t.Fatalf("prompt does not name its Hub address %q", want)
			}
		})
	}
}

func TestWorklogOrchestratePinsTheWorkerSkill(t *testing.T) {
	p, _ := decodeEmbeddedRole(t, "orchestrate")
	if len(p.Skills) != 1 || !strings.HasPrefix(p.Skills[0], "cchub:clai/clai-subagents@1#sha256=") {
		t.Fatalf("skills = %v, want the pinned clai-subagents@1 skill", p.Skills)
	}
	if !slices.Contains(p.Tools, "async_cmd") {
		t.Fatalf("tools = %v, want async_cmd", p.Tools)
	}
	for _, want := range []string{"clai-subagents", "-summarize=false", `-p", "<profile>"`, "flock"} {
		if !strings.Contains(p.Prompt, want) {
			t.Fatalf("orchestrate prompt does not carry %q", want)
		}
	}
}

func TestWorklogDocsListRoles(t *testing.T) {
	readme, err := os.ReadFile(filepath.Join("..", "..", "examples", "profiles", "README.md"))
	if err != nil {
		t.Fatalf("read examples/profiles/README.md: %v", err)
	}
	if !strings.Contains(string(readme), "## Worklog agents") {
		t.Fatal("examples/profiles/README.md lacks ## Worklog agents")
	}
	for _, role := range worklogRoles {
		link := "[" + role.name + "](./" + role.name + ".json)"
		if !strings.Contains(string(readme), link) {
			t.Errorf("examples/profiles/README.md lacks %q", link)
		}
		if want := "clai -p " + role.name + " query"; !strings.Contains(string(readme), want) {
			t.Errorf("examples/profiles/README.md lacks the run command %q", want)
		}
	}
	examples, err := os.ReadFile(filepath.Join("..", "..", "examples.md"))
	if err != nil {
		t.Fatalf("read examples.md: %v", err)
	}
	if want := "(./examples/profiles/README.md#worklog-agents)"; !strings.Contains(string(examples), want) {
		t.Fatalf("examples.md lacks the worklog agents link %q", want)
	}
}

func TestWorkerSkillStatesTheRecoveryContract(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "examples", "skills", "clai-subagents", "SKILL.md"))
	if err != nil {
		t.Fatalf("read clai-subagents SKILL.md: %v", err)
	}
	for _, want := range []string{
		"`-dre` recovers the stored profile, model, and tools",
		"`chat continue` recovers the stored profile, model, and tools",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("clai-subagents SKILL.md lacks %q", want)
		}
	}
}
