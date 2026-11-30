package setup

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/baalimago/clai/internal/runenv"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/text"
	"github.com/baalimago/clai/internal/tools"
	"github.com/baalimago/clai/internal/utils"
	pub_models "github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/go_away_boilerplate/pkg/misc"
	"github.com/baalimago/go_away_boilerplate/pkg/table"
	"golang.org/x/exp/maps"
)

var defaultMcpServer = pub_models.McpServer{
	Command: "npx",
	Args:    []string{"-y", "@modelcontextprotocol/server-everything"},
}

func previewConfigItem(ctx context.Context, cfg config) error {
	b, err := os.ReadFile(cfg.filePath)
	if err != nil {
		return diag.Errorf(
			"failed to read config preview from %q: %w",
			cfg.filePath,
			err,
		)
	}

	var jzon any
	if err := json.Unmarshal(b, &jzon); err != nil {
		return diag.Errorf("failed to unmarshal json: %w", err)
	}

	indentedJSON, err := json.MarshalIndent(jzon, "", " ")
	if err != nil {
		return diag.Errorf("failed to indent json: %w", err)
	}

	fmt.Fprint(runenv.From(ctx).Stdout(), colorPrimary("Selected config preview:\n"))
	fmt.Fprint(runenv.From(ctx).Stdout(),
		colorBreadtext(fmt.Sprintf("%s\n---\n", string(indentedJSON))),
	)
	return nil
}

func queryForAction(ctx context.Context, options []action) (action, error) {
	var ret action
	formattedOptions := make([]string, 0, len(options))
	for _, option := range options {
		formattedOptions = append(formattedOptions, option.String())
	}
	ask(ctx, "select", "Choose an action", formattedOptions, colorSecondary(fmt.Sprintf("(%s): ", strings.Join(formattedOptions, ", "))))
	input, err := table.ReadUserInputFrom(termIn(ctx))
	if err != nil {
		return unset, diag.Errorf("failed to query for action: %w", err)
	}
	for choiceStr, act := range choiceToAction {
		split := strings.Split(choiceStr, ",")
		if slices.Contains(split, input) {
			ret = act
			break
		}
	}
	if ret == unset {
		runenv.Warnf(ctx, runenv.SubsystemSetup, "invalid choice: %v", input)
		return queryForAction(ctx, options)
	}
	if ret == quit {
		return unset, table.ErrUserInitiatedExit
	}
	return ret, nil
}

func actOnConfigItem(ctx context.Context, category setupCategory, cfg config) error {
	selectedAction, err := queryForAction(ctx, actionsWithNavigation(category.itemActions))
	if err != nil {
		if errors.Is(err, table.ErrBack) || errors.Is(err, table.ErrUserInitiatedExit) {
			return err
		}
		return diag.Errorf("failed to query for config action: %w", err)
	}

	if err := executeConfigAction(ctx, cfg, selectedAction); err != nil {
		if errors.Is(err, table.ErrBack) || errors.Is(err, table.ErrUserInitiatedExit) {
			return err
		}
		return diag.Errorf("failed to execute action %q for %q: %w", selectedAction, cfg.name, err)
	}
	return nil
}

func actionPasteMcpServer(ctx context.Context, mcpCfgPath string) error {
	pastedCfgs, err := pasteMcpServerConfig(ctx, mcpCfgPath)
	if err != nil {
		return diag.Errorf("failed to paste mcp server config: %w", err)
	}
	for _, pastedCfg := range pastedCfgs {
		if err := executeConfigAction(ctx, pastedCfg, conf); err != nil {
			return diag.Errorf("failed to configure pasted mcp server %q: %w", pastedCfg.name, err)
		}
	}
	return nil
}

func actionReconfigure(ctx context.Context, cfg config) error {
	f, err := os.Open(cfg.filePath)
	if err != nil {
		return diag.Errorf("failed to open file %s: %w", cfg.filePath, err)
	}
	defer func() {
		_ = f.Close()
	}()

	b, err := io.ReadAll(f)
	if err != nil {
		return diag.Errorf("failed to read file %s: %w", cfg.filePath, err)
	}
	return interractiveReconfigure(ctx, cfg, b)
}

// isShellContextTemplate reports whether the field is the template of a shell
// context definition. That field loads through the unconditional
// utils.UnescapeConfigString, every other string field through the guarded
// utils.RehydrateEscapedConfigString (architecture/config.md, "String encoding
// in edited values"). The editor mirrors the loader so an open-and-save never
// changes a value the loader would have left alone.
func isShellContextTemplate(cfg config, fieldName string) bool {
	return fieldName == "template" && filepath.Base(filepath.Dir(cfg.filePath)) == "shellContexts"
}

func unescapeEditWithEditor(ctx context.Context, toEdit string, unguarded bool) (string, error) {
	if err := runenv.From(ctx).RefuseEditor(""); err != nil {
		return "", err
	}
	var unescapedStr string
	if unguarded {
		unescapedStr = utils.UnescapeConfigString(toEdit)
	} else {
		unescapedStr = utils.RehydrateEscapedConfigString(toEdit)
	}
	tmp, err := os.CreateTemp("", "unescapeEdit_*")
	if err != nil {
		return "", diag.Errorf("failed to create temp file: %w", err)
	}
	_, err = tmp.WriteString(unescapedStr)
	if closeErr := tmp.Close(); closeErr != nil {
		return "", diag.Errorf("failed to close temp file: %w", closeErr)
	}
	if err != nil {
		return "", diag.Errorf("failed to write string to edit: %w", err)
	}
	defer os.Remove(tmp.Name())

	tmpCfg := config{
		name:     "tmpToEdit",
		filePath: tmp.Name(),
	}

	err = actionReconfigureWithEditor(ctx, tmpCfg)
	if err != nil {
		return "", diag.Errorf("failed to reconfigure with editor: %w", err)
	}

	b, err := os.ReadFile(tmpCfg.filePath)
	if err != nil {
		return "", diag.Errorf("failed to read edited file: %w", err)
	}

	// The edited value is the config value itself: json.Marshal performs the
	// only escaping that is allowed to happen (architecture/shell-context.md,
	// "Newline encoding").
	editedStr := string(b)
	editedStr = strings.TrimSuffix(editedStr, "\r\n")
	editedStr = strings.TrimSuffix(editedStr, "\n")
	return editedStr, nil
}

func validateEditedStringField(ctx context.Context, cfg config, fieldName, rawEditedValue string) error {
	if !isShellContextTemplate(cfg, fieldName) {
		return nil
	}

	def := text.ShellContextDefinition{
		Template: utils.UnescapeConfigString(rawEditedValue),
	}
	renderer := text.ShellContextRenderer{}
	_, err := renderer.Render(ctx, cfg.name, def)
	if err != nil {
		return diag.Errorf("validate shell context template for %q: %w", cfg.filePath, err)
	}
	return nil
}

// actionReconfigureStringFieldWithEditor opens the config, optionally queries
// the user to select a string field, then edits it via $EDITOR with unescape/re-escape.
func actionReconfigureStringFieldWithEditor(ctx context.Context, cfg config, fieldName string) error {
	b, err := os.ReadFile(cfg.filePath)
	if err != nil {
		return diag.Errorf("failed to read file %s: %w", cfg.filePath, err)
	}

	var jzon map[string]any
	if err := json.Unmarshal(b, &jzon); err != nil {
		return diag.Errorf("failed to unmarshal config from %s: %w", cfg.filePath, err)
	}

	if fieldName == "" {
		var selErr error
		fieldName, selErr = selectStringField(ctx, jzon)
		if selErr != nil {
			return diag.Errorf("failed to select field: %w", selErr)
		}
	}

	rawValue, found := jzon[fieldName]
	if !found {
		return fmt.Errorf("missing string field %q in %s", fieldName, cfg.filePath)
	}

	stringValue, ok := rawValue.(string)
	if !ok {
		return fmt.Errorf("field %q in %s is not a string, got %T", fieldName, cfg.filePath, rawValue)
	}

	editedValue, err := unescapeEditWithEditor(ctx, stringValue, isShellContextTemplate(cfg, fieldName))
	if err != nil {
		return diag.Errorf("failed to edit field %q with editor: %w", fieldName, err)
	}
	if err := validateEditedStringField(ctx, cfg, fieldName, editedValue); err != nil {
		return diag.Errorf("failed to validate edited field %q: %w", fieldName, err)
	}
	jzon[fieldName] = editedValue

	if err := writeConfig(cfg.filePath, jzon); err != nil {
		return diag.Errorf("failed to write config: %w", err)
	}

	fmt.Fprintf(runenv.From(ctx).Stdout(), "updated field %q at path: %v\n", fieldName, cfg.filePath)
	return nil
}

// selectStringField filters jzon to string-typed keys (sorted), presents a
// single-choice table, and returns the selected key.
func selectStringField(ctx context.Context, jzon map[string]any) (string, error) {
	keys := stringKeysSorted(jzon)
	indices, _, err := table.New(
		table.SlicePaginator(keys),
		func(i int, t string) (string, error) {
			return fmt.Sprintf("%d. %s", i, t), nil
		},
	).
		WithHeader("Select field").
		WithPageSize(utils.TableTheme().Items).
		WithSingleSelect().
		WithWriter(runenv.From(ctx).Stdout()).
		WithInput(termIn(ctx)).
		WithPrompter(selectPrompt(ctx)).
		Run()
	if err != nil {
		return "", err
	}
	return keys[indices[0]], nil
}

// stringKeysSorted returns the keys of jzon whose values are strings,
// sorted alphabetically.
func stringKeysSorted(jzon map[string]any) []string {
	keys := make([]string, 0)
	for k, v := range jzon {
		typeOf := reflect.TypeOf(v)
		if typeOf == nil {
			continue
		}
		if typeOf.String() == "string" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// actionReconfigurePromptWithEditor by extracting the prompt from the selected config
// and then escape-editing the field. Lastly, reapply the prompt and save the profile
func actionReconfigurePromptWithEditor(ctx context.Context, cfg config) error {
	if err := actionReconfigureStringFieldWithEditor(ctx, cfg, "prompt"); err != nil {
		return diag.Errorf("failed to edit prompt with editor: %w", err)
	}
	return nil
}

// actionReconfigureWithEditor. As in the $EDITOR environment variable
func actionReconfigureWithEditor(ctx context.Context, cfg config) error {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		return fmt.Errorf("environment variable EDITOR is not set")
	}
	env := runenv.From(ctx)
	if err := env.RefuseEditor(cfg.filePath); err != nil {
		return err
	}
	cmd := exec.Command(editor, cfg.filePath)

	cmd.Stdin = env.Stdin()
	cmd.Stdout = env.Stdout()
	cmd.Stderr = env.Stderr()

	if err := cmd.Run(); err != nil {
		return diag.Errorf("failed to edit file %s: %w", cfg.filePath, err)
	}
	newConfig, err := os.ReadFile(cfg.filePath)
	if err != nil {
		return diag.Errorf("editor exited OK, failed to read config file %q after edit: %w", cfg.filePath, err)
	}
	fmt.Fprintf(runenv.From(ctx).Stdout(), "updated:\n%v\n", string(newConfig))
	return nil
}

func actionRemove(ctx context.Context, cfg config) error {
	question := fmt.Sprintf("Are you sure you want to delete: '%v'?", cfg.filePath)
	ask(ctx, "confirm", question, []string{"y", "n"}, colorSecondary(question+"\n[y/n]: "))
	input, err := table.ReadUserInputFrom(termIn(ctx))
	if err != nil {
		return diag.Errorf("read delete confirmation: %w", err)
	}
	if input != "y" {
		return diag.Errorf("aborting deletion: %w", errors.New("delete not confirmed"))
	}
	err = os.Remove(cfg.filePath)
	if err != nil {
		return diag.Errorf("failed to delete file %q: %w", cfg.filePath, err)
	}
	fmt.Fprintf(runenv.From(ctx).Stdout(), "deleted file: '%v'\n", cfg.filePath)
	return nil
}

func actionCopy(ctx context.Context, cfg config) (config, error) {
	ask(ctx, "select", "Enter name for copy", nil, colorSecondary("Enter name for copy: "))
	newName, err := table.ReadUserInputFrom(termIn(ctx))
	if err != nil {
		return config{}, diag.Errorf("read copy name: %w", err)
	}
	if newName == "" {
		return config{}, fmt.Errorf("name cannot be empty")
	}

	dir := filepath.Dir(cfg.filePath)
	newPath := filepath.Join(dir, newName+".json")

	if _, statErr := os.Stat(newPath); statErr == nil {
		return config{}, fmt.Errorf("file %q already exists", newPath)
	}

	srcBytes, readErr := os.ReadFile(cfg.filePath)
	if readErr != nil {
		return config{}, diag.Errorf("read source file: %w", readErr)
	}

	if writeErr := utils.WriteFileAtomic(newPath, srcBytes, 0o644); writeErr != nil {
		return config{}, diag.Errorf("write copy: %w", writeErr)
	}

	fmt.Fprintf(runenv.From(ctx).Stdout(), "copied to: '%v'\n", newPath)
	return config{name: newName, filePath: newPath}, nil
}

var errDoneEditing = errors.New("done editing")

// interractiveReconfigure presents the user with a field-by-field editing loop
// over the JSON config and writes the result to disk.
func interractiveReconfigure(ctx context.Context, cfg config, b []byte) error {
	var jzon map[string]any
	err := json.Unmarshal(b, &jzon)
	if err != nil {
		return diag.Errorf("failed to unmarshal config %v: %w", cfg.name, err)
	}

	claiConfigDir := claiConfigDirFromPath(cfg.filePath)
	if claiConfigDir == "" {
		return fmt.Errorf("failed to derive clai config dir from path: %q", cfg.filePath)
	}

	fmt.Fprint(runenv.From(ctx).Stdout(), colorPrimary("Current config:\n"))
	fmt.Fprint(runenv.From(ctx).Stdout(), colorBreadtext(fmt.Sprintf("%s\n---\n", b)))

	for {
		key, err := selectFieldToEdit(ctx, jzon)
		if err != nil {
			if errors.Is(err, errDoneEditing) {
				break
			}
			return err
		}

		nv, err := handleValue(ctx, key, jzon[key], claiConfigDir)
		if err != nil {
			return diag.Errorf("failed to edit field %q: %w", key, err)
		}
		jzon[key] = nv
	}

	return writeConfig(cfg.filePath, jzon)
}

func claiConfigDirFromPath(filePath string) string {
	dir := filepath.Dir(filePath)
	base := filepath.Base(dir)
	if slices.Contains([]string{"profiles", "shellContexts", "mcpServers"}, base) {
		return filepath.Dir(dir)
	}
	// For files directly in the config dir (e.g., model files, textConfig.json).
	// Assume the parent is the config dir.
	return dir
}

// sortedKeys returns the keys of jzon in alphabetical order.
func sortedKeys(jzon map[string]any) []string {
	keys := make([]string, 0, len(jzon))
	for k := range jzon {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func doneEditingAction() table.TableAction {
	return table.TableAction{
		Format: "[d]one",
		Short:  "d",
		Long:   "done",
		Action: func() error { return errDoneEditing },
	}
}

// selectFieldToEdit presents the user with a table of jzon keys and returns
// the chosen key. It propagates errDoneEditing, table.ErrBack, and
// table.ErrUserInitiatedExit directly; other errors are wrapped.
func selectFieldToEdit(ctx context.Context, jzon map[string]any) (string, error) {
	keys := sortedKeys(jzon)
	indices, _, err := table.New(
		table.SlicePaginator(keys),
		func(i int, key string) (string, error) {
			return fmt.Sprintf("%d. %s", i, key), nil
		},
	).
		WithHeader("Select field to edit").
		WithPageSize(utils.TableTheme().Items).
		WithSingleSelect().
		WithWriter(runenv.From(ctx).Stdout()).
		WithInput(termIn(ctx)).
		WithPrompter(selectPrompt(ctx)).
		WithActions(doneEditingAction()).
		Run()
	if err != nil {
		return "", err
	}
	return keys[indices[0]], nil
}

// writeConfig serializes jzon as indented JSON and writes it to filePath.
func writeConfig(filePath string, jzon map[string]any) error {
	newB, err := json.MarshalIndent(jzon, "", "\t")
	if err != nil {
		return diag.Errorf("failed to marshal new config: %w", err)
	}
	if err := utils.WriteFileAtomic(filePath, newB, 0o644); err != nil {
		return diag.Errorf("failed to write config at %q: %w", filePath, err)
	}
	return nil
}

var (
	errClearTools    = errors.New("clear tools")
	errAllTools      = errors.New("all tools")
	errDoneSelecting = errors.New("done selecting")
)

// getToolsValue presents an interactive toggle-table for tool selection
// and returns the ordered list of selected tool names.
func getToolsValue(ctx context.Context, v any) ([]string, error) {
	sArr, isSSlice := v.([]any)
	if !isSSlice {
		runenv.Warnf(ctx, runenv.SubsystemSetup, "invalid type for tools, expected string slice, got: %v. Returning empty slice\n", sArr)
		return []string{}, nil
	}

	currentlySelected := parseCurrentTools(sArr)
	names := tools.Names()
	doneAction, allAction, clearAction := toolSelectionActions()

	fmt.Fprint(runenv.From(ctx).Stdout(), colorPrimary("Tooling configuration\n"))
	for {
		indices, _, err := table.New(
			table.SlicePaginator(names),
			toolRowFormatter(currentlySelected),
		).
			WithHeader("Toggle tools with comma/range (e.g. 0,2,5 or 0:3)").
			WithPageSize(len(names)).
			WithWriter(runenv.From(ctx).Stdout()).
			WithInput(termIn(ctx)).
			WithPrompter(selectPrompt(ctx)).
			WithActions(allAction, clearAction, doneAction).
			Run()
		if err != nil {
			switch {
			case errors.Is(err, errDoneSelecting):
				return orderedSelectedTools(names, currentlySelected), nil
			case errors.Is(err, errAllTools):
				selectAllTools(names, currentlySelected)
				continue
			case errors.Is(err, errClearTools):
				clearToolSelections(currentlySelected)
				continue
			case errors.Is(err, table.ErrBack):
				return drainCurrentTools(sArr), nil
			case errors.Is(err, table.ErrUserInitiatedExit):
				return nil, err
			default:
				return nil, err
			}
		}
		toggleToolSelections(indices, names, currentlySelected)
	}
}

// parseCurrentTools converts a []any of tool name strings into a set map.
func parseCurrentTools(sArr []any) map[string]bool {
	selected := make(map[string]bool, len(sArr))
	for _, item := range sArr {
		if s, ok := item.(string); ok {
			selected[s] = true
		}
	}
	return selected
}

// toolSelectionActions returns the three sentinel actions for the tools selection table.
func toolSelectionActions() (doneAction, allAction, clearAction table.TableAction) {
	doneAction = table.TableAction{
		Format: "[d]one",
		Short:  "d",
		Long:   "done",
		Action: func() error { return errDoneSelecting },
	}
	allAction = table.TableAction{
		Format: "[a]ll",
		Short:  "a",
		Long:   "all",
		Action: func() error { return errAllTools },
	}
	clearAction = table.TableAction{
		Format: "[c]lear all",
		Short:  "c",
		Long:   "clear",
		Action: func() error { return errClearTools },
	}
	return
}

// selectAllTools marks every name in the set as selected.
func selectAllTools(names []string, selected map[string]bool) {
	for _, n := range names {
		selected[n] = true
	}
}

// clearToolSelections removes all entries from the selected set.
func clearToolSelections(selected map[string]bool) {
	for k := range selected {
		delete(selected, k)
	}
}

// toggleToolSelections flips the selected state for each indexed tool name.
func toggleToolSelections(indices []int, names []string, selected map[string]bool) {
	for _, idx := range indices {
		if idx >= 0 && idx < len(names) {
			name := names[idx]
			if selected[name] {
				delete(selected, name)
			} else {
				selected[name] = true
			}
		}
	}
}

// orderedSelectedTools returns the selected tool names in the order they appear
// in the sorted names slice.
func orderedSelectedTools(names []string, selected map[string]bool) []string {
	ret := make([]string, 0, len(selected))
	for _, name := range names {
		if selected[name] {
			ret = append(ret, name)
		}
	}
	return ret
}

// drainCurrentTools extracts string values from a []any preserving order.
func drainCurrentTools(sArr []any) []string {
	ret := make([]string, 0, len(sArr))
	for _, item := range sArr {
		if s, ok := item.(string); ok {
			ret = append(ret, s)
		}
	}
	return ret
}

// toolRowFormatter returns a row formatter that prefixes selected tools
// with "[X]" and unselected tools with "[ ]".
func toolRowFormatter(currentlySelected map[string]bool) func(int, string) (string, error) {
	return func(i int, name string) (string, error) {
		prefix := "[ ]"
		if currentlySelected[name] {
			prefix = "[X]"
		}
		return fmt.Sprintf("%s %d. %s", prefix, i, name), nil
	}
}

// getNewValue handles primitive scalar values, dispatching on key name
// for model and shell_context or falling back to a text input prompt.
func getNewValue(ctx context.Context, k string, v any, claiConfigDir string) (any, error) {
	switch k {
	case "model":
		return getModelValue(ctx, v, claiConfigDir)
	case "shell_context":
		return getShellContextValue(ctx, v, claiConfigDir)
	}

	ask(ctx, "select", fmt.Sprintf("Key: '%v', current: '%v'. Please enter new value, or leave empty to keep", k, v), nil,
		colorBreadtext(fmt.Sprintf("Key: '%v', current: '%v'\n", k, v))+colorSecondary("Please enter new value, or leave empty to keep: "))
	input, err := table.ReadUserInputFrom(termIn(ctx))
	if err != nil {
		return nil, diag.Errorf("failed to read input for key %q: %w", k, err)
	}
	if input == "" {
		return v, nil
	}
	return castPrimitive(input), nil
}

// getModelValue presents a table of available models for selection.
func getModelValue(ctx context.Context, v any, claiConfigDir string) (any, error) {
	models, err := getAvailableModels(claiConfigDir)
	if err != nil {
		return nil, diag.Errorf("failed to discover models: %w", err)
	}
	if len(models) == 0 {
		return v, nil
	}
	currentStr, _ := v.(string)
	choice, err := selectFromList(ctx, models, "Available models", fmt.Sprintf("Select model (current: %q):", currentStr))
	if err != nil || choice == "" {
		return v, nil
	}
	return castPrimitive(choice), nil
}

// getShellContextValue presents a table of available shell contexts for selection.
func getShellContextValue(ctx context.Context, v any, claiConfigDir string) (any, error) {
	contexts, err := getAvailableShellContexts(claiConfigDir)
	if err != nil {
		return nil, diag.Errorf("failed to discover shell contexts: %w", err)
	}
	if len(contexts) == 0 {
		return v, nil
	}
	currentStr, _ := v.(string)
	choice, err := selectFromList(ctx, contexts, "Available shell contexts", fmt.Sprintf("Select shell_context (current: %q):", currentStr))
	if err != nil || choice == "" {
		return v, nil
	}
	return castPrimitive(choice), nil
}

// selectFromList presents a single-select table of items and returns the chosen value.
func selectFromList(ctx context.Context, items []string, header, prompt string) (string, error) {
	fmt.Fprint(runenv.From(ctx).Stdout(), colorPrimary(prompt+"\n"))
	selected, _, err := table.New(
		table.SlicePaginator(items),
		func(i int, name string) (string, error) {
			return fmt.Sprintf("%d. %s", i, name), nil
		},
	).
		WithHeader(header).
		WithPageSize(utils.TableTheme().Items).
		WithSingleSelect().
		WithWriter(runenv.From(ctx).Stdout()).
		WithInput(termIn(ctx)).
		WithPrompter(selectPrompt(ctx)).
		Run()
	if err != nil {
		return "", err
	}
	if len(selected) == 0 {
		return "", nil
	}
	return items[selected[0]], nil
}

// getAvailableModels discovers model configurations from the clai config directory.
func getAvailableModels(claiConfigDir string) ([]string, error) {
	cfgs, err := getConfigs(filepath.Join(claiConfigDir, "*.json"), modeConfigNames())
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cfgs))
	for _, c := range cfgs {
		name := strings.TrimSuffix(c.name, ".json")
		parts := strings.SplitN(name, "_", 3)
		// A decision model's vendor config is clai decide's, not a chat
		// model (architecture/decide.md).
		if len(parts) < 3 || parts[1] == "decision" {
			continue
		}
		canonical := text.CanonicalModelString(parts[0], parts[1], parts[2])
		if canonical != "" {
			names = append(names, canonical)
		}
	}
	return names, nil
}

// getAvailableShellContexts discovers shell context configurations from the clai config directory.
func getAvailableShellContexts(claiConfigDir string) ([]string, error) {
	shellCtxDir := filepath.Join(claiConfigDir, "shellContexts")
	cfgs, err := getConfigs(filepath.Join(shellCtxDir, "*.json"), []string{})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cfgs))
	for _, c := range cfgs {
		name := strings.TrimSuffix(c.name, ".json")
		names = append(names, name)
	}
	return names, nil
}

// handleValue dispatches value editing to the appropriate handler based on
// key name (for "tools") or value type (map, slice, primitive).
func handleValue(ctx context.Context, k string, v any, claiConfigDir string) (any, error) {
	if k == "tools" {
		return getToolsValue(ctx, v)
	}
	switch val := v.(type) {
	case map[string]any:
		return editMap(ctx, k, val, claiConfigDir)
	case []any:
		return editSlice(ctx, k, val, claiConfigDir)
	default:
		return getNewValue(ctx, k, val, claiConfigDir)
	}
}

// editMap presents an interactive loop for adding, updating, removing keys
// from a JSON map, or marking it as done.
func editMap(ctx context.Context, k string, m map[string]any, claiConfigDir string) (map[string]any, error) {
	edited := maps.Clone(m)
	for {
		keys := sortedKeys(edited)
		ask(ctx, "select", fmt.Sprintf("Map '%s' keys: %v", k, keys), []string{"[a]dd", "[u]pdate", "[r]emove", "[d]one"},
			colorSecondary(fmt.Sprintf("Map '%s' keys: %v\n[a]dd [u]pdate [r]emove [d]one: ", k, keys)))
		action, err := table.ReadUserInputFrom(termIn(ctx))
		if err != nil {
			return nil, diag.Errorf("read map action: %w", err)
		}
		switch action {
		case "d", "":
			return edited, nil
		case "a":
			ask(ctx, "select", "New key", nil, colorSecondary("New key: "))
			nk, err := table.ReadUserInputFrom(termIn(ctx))
			if err != nil {
				return nil, diag.Errorf("read new key: %w", err)
			}
			ask(ctx, "select", "Value", nil, colorSecondary("Value: "))
			nv, err := table.ReadUserInputFrom(termIn(ctx))
			if err != nil {
				return nil, diag.Errorf("read new value: %w", err)
			}
			edited[nk] = castPrimitive(nv)
		case "r":
			ask(ctx, "select", "Key to remove", nil, colorSecondary("Key to remove: "))
			rk, err := table.ReadUserInputFrom(termIn(ctx))
			if err != nil {
				return nil, diag.Errorf("read key to remove: %w", err)
			}
			delete(edited, rk)
		case "u":
			ask(ctx, "select", "Key to update", nil, colorSecondary("Key to update: "))
			uk, err := table.ReadUserInputFrom(termIn(ctx))
			if err != nil {
				return nil, diag.Errorf("read key to update: %w", err)
			}
			val, exists := edited[uk]
			if !exists {
				fmt.Fprint(runenv.From(ctx).Stdout(), colorBreadtext(fmt.Sprintf("no such key '%s'\n", uk)))
				continue
			}
			nv, err := handleValue(ctx, fmt.Sprintf("%s.%s", k, uk), val, claiConfigDir)
			if err != nil {
				return nil, diag.Errorf("failed to handle map value %q: %w", uk, err)
			}
			edited[uk] = nv
		default:
			fmt.Fprint(runenv.From(ctx).Stdout(), colorBreadtext(fmt.Sprintf("unsupported map action %q\n", action)))
		}
	}
}

// editSlice presents a numbered table of elements and an action prompt
// for appending, updating, removing entries, or marking as done.
func editSlice(ctx context.Context, k string, s []any, claiConfigDir string) ([]any, error) {
	edited := append([]any(nil), s...)
	for {
		printSliceTable(ctx, k, edited)
		ask(ctx, "select", fmt.Sprintf("Slice '%s' action", k), []string{"[a]ppend", "[u]pdate", "[r]emove", "[d]one"},
			colorSecondary("[a]ppend [u]pdate [r]emove [d]one: "))
		action, err := table.ReadUserInputFrom(termIn(ctx))
		if err != nil {
			return nil, diag.Errorf("read slice action: %w", err)
		}
		switch action {
		case "d", "":
			return edited, nil
		case "a":
			edited = append(edited, promptSliceAppend(ctx))
		case "u":
			edited, err = promptSliceUpdate(ctx, k, edited, claiConfigDir)
			if err != nil {
				return nil, err
			}
		case "r":
			edited, err = promptSliceRemove(ctx, edited)
			if err != nil {
				runenv.Failuref(ctx, runenv.SubsystemSetup, "%v", err)
			}
		default:
			fmt.Fprintln(runenv.From(ctx).Stdout(), colorBreadtext("invalid slice action"))
		}
	}
}

// printSliceTable renders a numbered table of slice elements.
func printSliceTable(ctx context.Context, key string, s []any) {
	fmt.Fprint(runenv.From(ctx).Stdout(), colorPrimary(fmt.Sprintf("Slice '%s' (%d elements):\n", key, len(s))))
	if len(s) == 0 {
		fmt.Fprint(runenv.From(ctx).Stdout(), colorBreadtext("  (empty)\n"))
		return
	}
	for i, v := range s {
		fmt.Fprint(runenv.From(ctx).Stdout(), colorBreadtext(fmt.Sprintf("  %d. %v\n", i, v)))
	}
}

// promptSliceAppend reads a single value from the user and casts it.
func promptSliceAppend(ctx context.Context) any {
	ask(ctx, "select", "Value", nil, colorSecondary("Value: "))
	nv, err := table.ReadUserInputFrom(termIn(ctx))
	if err != nil {
		runenv.Failuref(ctx, runenv.SubsystemSetup, "read append value: %v", err)
		return nil
	}
	return castPrimitive(nv)
}

// promptSliceUpdate presents a single-select table of slice elements and
// delegates to handleValue on the chosen index.
func promptSliceUpdate(ctx context.Context, key string, s []any, claiConfigDir string) ([]any, error) {
	if len(s) == 0 {
		return s, nil
	}
	indices, err := selectFromSlice(ctx, s, true)
	if err != nil {
		if errors.Is(err, table.ErrBack) || errors.Is(err, table.ErrUserInitiatedExit) {
			return s, nil
		}
		return nil, diag.Errorf("select index for update: %w", err)
	}
	idx := indices[0]
	nv, err := handleValue(ctx, fmt.Sprintf("%s[%d]", key, idx), s[idx], claiConfigDir)
	if err != nil {
		return nil, diag.Errorf("failed to handle slice value at %d: %w", idx, err)
	}
	s[idx] = nv
	return s, nil
}

// promptSliceRemove presents a multi-select table of slice elements and
// deletes chosen indices in descending order.
func promptSliceRemove(ctx context.Context, s []any) ([]any, error) {
	if len(s) == 0 {
		return s, nil
	}
	indices, err := selectFromSlice(ctx, s, false)
	if err != nil {
		if errors.Is(err, table.ErrBack) || errors.Is(err, table.ErrUserInitiatedExit) {
			return s, nil
		}
		return nil, err
	}
	// Delete in descending order to preserve index validity.
	sort.Sort(sort.Reverse(sort.IntSlice(indices)))
	for _, idx := range indices {
		s = append(s[:idx], s[idx+1:]...)
	}
	return s, nil
}

// selectFromSlice presents a table of slice values and returns selected
// indices. When single is true only one index may be chosen.
func selectFromSlice(ctx context.Context, s []any, single bool) ([]int, error) {
	labels := make([]string, len(s))
	for i := range labels {
		labels[i] = strconv.Itoa(i)
	}
	tb := table.New(
		table.SlicePaginator(labels),
		sliceRowFormatter(s),
	).
		WithHeader("Select elements").
		WithPageSize(len(s)).
		WithWriter(runenv.From(ctx).Stdout()).
		WithInput(termIn(ctx)).
		WithPrompter(selectPrompt(ctx))

	if single {
		tb = tb.WithSingleSelect()
	}

	selected, _, err := tb.Run()
	return selected, err
}

// sliceRowFormatter returns a row formatter that displays "i. value" for
// each element, looking up the value via the global index.
func sliceRowFormatter(s []any) func(int, string) (string, error) {
	return func(i int, _ string) (string, error) {
		return fmt.Sprintf("%d. %v", i, s[i]), nil
	}
}

// castPrimitive attempts to convert a string value to bool, int, or float64.
// If the value is not a string, it is returned as-is.
func castPrimitive(v any) any {
	if misc.Truthy(v) {
		return true
	}

	if misc.Falsy(v) {
		return false
	}

	s, isString := v.(string)
	if !isString {
		return v
	}
	i, err := strconv.Atoi(s)
	if err == nil {
		return i
	}
	f, err := strconv.ParseFloat(s, 64)
	if err == nil {
		return f
	}
	return s
}

func createConfigFile[T any](ctx context.Context, configTypePath, configType string, defaultConfig T) (config, error) {
	if _, err := os.Stat(configTypePath); os.IsNotExist(err) {
		if err := os.MkdirAll(configTypePath, os.ModePerm); err != nil {
			return config{}, diag.Errorf("failed to create %s directory: %w", configType, err)
		}
	}
	ask(ctx, "select", fmt.Sprintf("Enter %s name", configType), nil, colorSecondary(fmt.Sprintf("Enter %s name: ", configType)))
	configName, err := table.ReadUserInputFrom(termIn(ctx))
	if err != nil {
		return config{}, diag.Errorf("read %s name: %w", configType, err)
	}
	newConfigPath := path.Join(configTypePath, fmt.Sprintf("%v.json", configName))
	err = utils.CreateFile(newConfigPath, &defaultConfig)
	if err != nil {
		return config{}, diag.Errorf("create %s file: %w", configType, err)
	}
	return config{
		name:     configName,
		filePath: newConfigPath,
	}, nil
}

func pasteMcpServerConfig(ctx context.Context, mcpConfDir string) ([]config, error) {
	ask(ctx, "select", "Paste your MCP server configuration below, then close the input or type 'EOF' on a new line", nil,
		"Paste your MCP server configuration below.\nPress Ctrl+D when finished (or type 'EOF' on a new line):\n")

	var lines []string
	scanner := bufio.NewScanner(runenv.From(ctx).Stdin())

	for scanner.Scan() {
		line := scanner.Text()
		if line == "EOF" {
			break
		}
		lines = append(lines, line)
	}

	if err := scanner.Err(); err != nil {
		return nil, diag.Errorf("error reading input: %w", err)
	}

	pastedConfig := strings.Join(lines, "\n")
	if strings.TrimSpace(pastedConfig) == "" {
		return nil, fmt.Errorf("no configuration provided")
	}

	serverNames, err := ParseAndAddMcpServer(ctx, mcpConfDir, pastedConfig)
	if err != nil {
		return nil, diag.Errorf("failed to parse mcp server: %w", err)
	}

	ret := make([]config, 0, len(serverNames))
	for _, s := range serverNames {
		ret = append(ret, config{
			name:     s,
			filePath: filepath.Join(mcpConfDir, fmt.Sprintf("%v.json", s)),
		})
	}

	return ret, nil
}
