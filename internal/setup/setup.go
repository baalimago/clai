package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/baalimago/clai/internal/runenv"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/skills"
	"github.com/baalimago/clai/internal/text"
	"github.com/baalimago/clai/internal/utils"
	"github.com/baalimago/go_away_boilerplate/pkg/table"
)

// Input is the reader used for interactive prompts and table input.
// When nil (the default), input is read from /dev/tty. Set to a
// strings.NewReader in tests to script interactive flows.
var Input io.Reader

type config struct {
	name     string
	filePath string
}

type action uint8

const (
	unset action = iota
	conf
	del
	copyAction
	newaction
	pasteConfig
	confWithEditor
	promptEditWithEditor
	unescapedFieldEditWithEditor
	back
	quit
)

// choiceToAction is a comma-separated string of choice strings which should trigger
// the action
var choiceToAction = map[string]action{
	"b,back":                 back,
	"c,configure":            conf,
	"y,copy":                 copyAction,
	"d,delete":               del,
	"n,new":                  newaction,
	"p,paste":                pasteConfig,
	"q,quit":                 quit,
	"e,configureWithEditor":  confWithEditor,
	"pr,promptWithEditor":    promptEditWithEditor,
	"ufe,unescapedFieldEdit": unescapedFieldEditWithEditor,
}

var actionToTableAction = map[action]table.TableAction{
	back: {
		Short:  "b",
		Long:   "back",
		Format: "[b]ack",
		Action: func() error { return table.ErrBack },
	},
	quit: {
		Short:  "q",
		Long:   "quit",
		Format: "[q]uit",
		Action: func() error { return table.ErrUserInitiatedExit },
	},
	newaction: {
		Short:  "a",
		Long:   "new",
		Format: "cre[a]te new",
	},
	pasteConfig: {
		Short:  "v",
		Long:   "paste",
		Format: "ctrl-[v] config",
	},
	confWithEditor: {
		Short:  "e",
		Long:   "configureWithEditor",
		Format: "conf with [e]ditor",
	},
	promptEditWithEditor: {
		Short:  "pr",
		Long:   "promptWithEditor",
		Format: "[pr]ompt edit with editor",
	},
	unescapedFieldEditWithEditor: {
		Short:  "ufe",
		Long:   "unescapedFieldEdit",
		Format: "(u)nescaped (f)ield (e)dit [ufe]",
	},
}

type setupCategory struct {
	name              string
	subdirPath        string
	defaultConfig     any
	load              func(string) ([]config, error)
	itemSelectActions []action
	itemActions       []action
}

const stage0Raw = "Setup categories"

func (a action) String() string {
	switch a {
	case unset:
		return "unset"
	case conf:
		return "[c]onfigure"
	case del:
		return "[d]el"
	case copyAction:
		return "cop[y]"
	case newaction:
		return "cre[a]te new"
	case confWithEditor:
		return "configure with [e]ditor"
	case promptEditWithEditor:
		return "[pr]ompt edit with editor"
	case unescapedFieldEditWithEditor:
		return "(u)nescaped (f)ield (e)dit [ufe]"
	case pasteConfig:
		return "ctrl-[v] config"
	case back:
		return "[b]ack"
	case quit:
		return "[q]uit"
	default:
		return "unset"
	}
}

func executeConfigAction(ctx context.Context, cfg config, a action) error {
	switch a {
	case conf:
		return actionReconfigure(ctx, cfg)
	case confWithEditor:
		return actionReconfigureWithEditor(ctx, cfg)
	case promptEditWithEditor:
		return actionReconfigurePromptWithEditor(ctx, cfg)
	case unescapedFieldEditWithEditor:
		return actionReconfigureStringFieldWithEditor(ctx, cfg, "")
	case del:
		return actionRemove(ctx, cfg)
	case copyAction:
		newCfg, cpErr := actionCopy(ctx, cfg)
		if cpErr != nil {
			return diag.Errorf("failed to copy config %q: %w", cfg.name, cpErr)
		}
		return actionReconfigure(ctx, newCfg)
	case back:
		return table.ErrBack
	default:
		return fmt.Errorf("invalid action for config %q: %v", cfg.name, a)
	}
}

// InitCmd the setup to configure the different files
func InitCmd(ctx context.Context) error {
	claiDir, err := utils.GetClaiConfigDir()
	if err != nil {
		return diag.Errorf("failed to get user config directory: %w", err)
	}

	categories := []setupCategory{
		{
			name: "general config",
			load: func(dir string) ([]config, error) {
				cfgs, err := getConfigs(filepath.Join(dir, "*Config.json"), []string{})
				if err != nil {
					return nil, err
				}
				if _, err := skills.LoadConfig(dir); err != nil {
					return nil, diag.Errorf("failed to ensure skills config: %w", err)
				}
				cfgs = append(cfgs, config{name: "skills.json", filePath: filepath.Join(dir, "skills.json")})
				cfgs = append(cfgs, config{name: "theme.json", filePath: filepath.Join(dir, "theme.json")})
				return cfgs, nil
			},
			itemSelectActions: nil,
			itemActions:       []action{conf, del, copyAction, confWithEditor},
		},
		{
			name: "model files",
			load: func(dir string) ([]config, error) {
				return getConfigs(filepath.Join(dir, "*.json"), modeConfigNames())
			},
			itemSelectActions: nil,
			itemActions:       []action{conf, del, copyAction, confWithEditor},
		},
		{
			name: "text generation profiles",
			load: func(dir string) ([]config, error) {
				profilesDir := filepath.Join(dir, "profiles")
				cfgs, err := getConfigs(filepath.Join(profilesDir, "*.json"), []string{})
				if err != nil {
					return nil, diag.Errorf("failed to get profile configs: %w", err)
				}
				return cfgs, nil
			},
			itemSelectActions: []action{newaction},
			itemActions:       []action{conf, del, copyAction, confWithEditor, promptEditWithEditor, unescapedFieldEditWithEditor},
			subdirPath:        "./profiles",
			defaultConfig:     text.DefaultProfile,
		},
		{
			name: "MCP server configuration",
			load: func(dir string) ([]config, error) {
				mcpServersDir := filepath.Join(dir, "mcpServers")
				if _, statErr := os.Stat(mcpServersDir); os.IsNotExist(statErr) {
					if err := utils.CreateFile(filepath.Join(mcpServersDir, "everything.json"), &defaultMcpServer); err != nil {
						return nil, diag.Errorf("failed to create default mcp server config: %w", err)
					}
				}
				cfgs, err := getConfigs(filepath.Join(mcpServersDir, "*.json"), []string{})
				if err != nil {
					return nil, diag.Errorf("failed to get mcp configs: %w", err)
				}
				return cfgs, nil
			},
			itemSelectActions: []action{newaction, pasteConfig},
			itemActions:       []action{conf, del, copyAction, confWithEditor},
			subdirPath:        "./mcpServers",
			defaultConfig:     defaultMcpServer,
		},
		shellContextSetupCategory(),
	}

	for {
		category, err := selectCategory(ctx, categories)
		if err != nil {
			if errors.Is(err, table.ErrUserInitiatedExit) {
				return table.ErrUserInitiatedExit
			}
			return diag.Errorf("failed to select category: %w", err)
		}
		if err := runCategory(ctx, claiDir, category); err != nil {
			if errors.Is(err, table.ErrBack) {
				continue
			}
			if errors.Is(err, table.ErrUserInitiatedExit) {
				return table.ErrUserInitiatedExit
			}
			return diag.Errorf("failed to run category %q: %w", category.name, err)
		}
	}
}

func selectCategory(ctx context.Context, categories []setupCategory) (setupCategory, error) {
	selected, _, err := table.New(
		table.SlicePaginator(categories),
		func(i int, category setupCategory) (string, error) {
			return fmt.Sprintf("%d. %s", i, category.name), nil
		},
	).
		WithHeader(stage0Raw).
		WithPageSize(utils.TableTheme().Items).
		WithSingleSelect().
		WithWriter(runenv.From(ctx).Stdout()).
		WithInput(termIn(ctx)).
		WithPrompter(selectPrompt(ctx)).
		Run()
	if err != nil {
		return setupCategory{}, diag.Errorf("failed to select setup category: %w", err)
	}
	index := selected[0]
	if index < 0 || index >= len(categories) {
		return setupCategory{}, fmt.Errorf("selected category index %d out of range", index)
	}
	return categories[index], nil
}

func runCategory(ctx context.Context, claiDir string, category setupCategory) error {
	for {
		cfgs, err := category.load(claiDir)
		if err != nil {
			return diag.Errorf("failed to load category configs: %w", err)
		}
		err = selectConfigItem(ctx, category, cfgs)
		if err != nil {
			if errors.Is(err, table.ErrBack) {
				return diag.Errorf("user returned to category selection: %w", err)
			}
			if errors.Is(err, table.ErrUserInitiatedExit) {
				return table.ErrUserInitiatedExit
			}
			return diag.Errorf("failed to select config item: %w", err)
		}
	}
}

// getConfigs using a glob, and then exclude files using strings.Contains()
// modeConfigNames are the mode configs, which are not model files: the
// model-files listing and the chat-model picker leave them out.
func modeConfigNames() []string {
	return []string{"textConfig", "photoConfig", "videoConfig", "audioConfig", "decisionConfig"}
}

func getConfigs(includeGlob string, excludeContains []string) ([]config, error) {
	files, err := filepath.Glob(includeGlob)
	if err != nil {
		return nil, diag.Errorf("failed to glob pattern %v: %w", includeGlob, err)
	}
	var configs []config
OUTER:
	for _, file := range files {
		for _, e := range excludeContains {
			if strings.Contains(filepath.Base(file), e) {
				continue OUTER
			}
		}
		configs = append(configs, config{
			name:     filepath.Base(file),
			filePath: file,
		})
	}

	return configs, nil
}

func setupCustomTableActions(ctx context.Context, category setupCategory) []table.TableAction {
	ret := []table.TableAction{}
	seenActions := map[action]struct{}{back: {}}
	for _, a := range category.itemSelectActions {
		if _, found := seenActions[a]; found {
			continue
		}
		cta, found := actionToTableAction[a]
		if !found {
			runenv.Warnf(ctx, runenv.SubsystemSetup, "custom table action not found: %q, this is a bit odd", a)
			continue
		}
		switch a {
		case newaction:
			cta.Action = func() error {
				cfg, err := createConfigFile(ctx, category.subdirPath, category.name, category.defaultConfig)
				if err != nil {
					return diag.Errorf("failed to create config file: %w", err)
				}
				return actionReconfigure(ctx, cfg)
			}
		case pasteConfig:
			cta.Action = func() error {
				return actionPasteMcpServer(ctx, category.subdirPath)
			}
		}
		ret = append(ret, cta)
		seenActions[a] = struct{}{}
	}
	return ret
}

func actionsWithNavigation(actions []action) []action {
	ret := append([]action{}, actions...)
	for _, navigationAction := range []action{back, quit} {
		found := slices.Contains(ret, navigationAction)
		if found {
			continue
		}
		ret = append(ret, navigationAction)
	}
	return ret
}

func selectConfigItem(ctx context.Context, category setupCategory, cfgs []config) error {
	if len(cfgs) == 0 {
		return fmt.Errorf("found no configuration files for category %q", category.name)
	}

	customTableActions := setupCustomTableActions(ctx, category)
	tb := table.New(
		table.SlicePaginator(cfgs),
		func(i int, cfg config) (string, error) {
			return fmt.Sprintf("%d. %s", i, cfg.name), nil
		},
	).
		WithHeader(fmt.Sprintf("Configs in %s", category.name)).
		WithPageSize(utils.TableTheme().Items).
		WithSingleSelect().
		WithWriter(runenv.From(ctx).Stdout()).
		WithInput(termIn(ctx)).
		WithPrompter(selectPrompt(ctx))

	if len(customTableActions) > 0 {
		tb = tb.WithActions(customTableActions...)
	}

	selectedIndices, _, err := tb.Run()
	if err != nil {
		return diag.Errorf("failed to select config item: %w", err)
	}

	selectedIndex := selectedIndices[0]
	if selectedIndex < 0 || selectedIndex >= len(cfgs) {
		return fmt.Errorf("selected config index %d out of range", selectedIndex)
	}

	selectedCfg := cfgs[selectedIndex]
	if err := previewConfigItem(ctx, selectedCfg); err != nil {
		return diag.Errorf("failed to preview selected config item %q: %w", selectedCfg.name, err)
	}

	err = actOnConfigItem(ctx, category, selectedCfg)
	// Allow the user to go one step back on back actions
	// Will fill callstack, but veeeeeery slowly
	if err != nil && errors.Is(err, table.ErrBack) {
		return selectConfigItem(ctx, category, cfgs)
	}
	return err
}
