package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/forge/forge/internal/agent"
)

const codexCaptureLabel = "Forge capture"

var codexCaptureEvents = []string{"UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop", "SessionEnd"}

type codexCaptureHandler struct {
	Type          string `json:"type"`
	Command       string `json:"command"`
	StatusMessage string `json:"statusMessage"`
	Timeout       int    `json:"timeout"`
}

func runCodexHooks(args []string) error {
	flags := flag.NewFlagSet("codex-hooks", flag.ContinueOnError)
	root := flags.String("root", "", "optionally restrict capture to this directory")
	dryRun := flags.Bool("dry-run", false, "check the configuration without writing")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: forge codex-hooks [--root <directory>] [--dry-run]")
	}
	scope := ""
	if *root != "" {
		absolute, err := filepath.Abs(*root)
		if err != nil {
			return err
		}
		scope, err = filepath.EvalSymlinks(absolute)
		if err != nil {
			return fmt.Errorf("resolve capture root: %w", err)
		}
		info, err := os.Stat(scope)
		if err != nil || !info.IsDir() {
			return errors.New("capture root must be an existing directory")
		}
	}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		codexHome = filepath.Join(home, ".codex")
	}
	path := filepath.Join(codexHome, "hooks.json")
	original, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	updated, err := mergeCodexCaptureHooks(original, agent.ForgePath(), scope)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if bytes.Equal(original, updated) {
		fmt.Println("Codex capture is already configured.")
		return nil
	}
	if *dryRun {
		fmt.Printf("Would configure %s.\n", path)
		return nil
	}
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		return err
	}
	if original != nil {
		backup, err := writeCodexHookFile(codexHome, "hooks.json.before-forge-*", original)
		if err != nil {
			return err
		}
		fmt.Printf("Backup: %s\n", backup)
	}
	replacement, err := writeCodexHookFile(codexHome, ".forge-hooks-*", updated)
	if err != nil {
		return err
	}
	defer os.Remove(replacement)
	if err := os.Rename(replacement, path); err != nil {
		return err
	}
	fmt.Println("Configured Codex capture. Review and trust the new Forge hooks with /hooks in Codex.")
	return nil
}

func writeCodexHookFile(dir, pattern string, data []byte) (string, error) {
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

func mergeCodexCaptureHooks(original []byte, forgePath, root string) ([]byte, error) {
	config := make(map[string]json.RawMessage)
	if len(original) > 0 {
		if err := json.Unmarshal(original, &config); err != nil || config == nil {
			return nil, errors.New("expected a valid JSON object")
		}
	}
	hooks := make(map[string]json.RawMessage)
	if raw, ok := config["hooks"]; ok {
		if err := json.Unmarshal(raw, &hooks); err != nil || hooks == nil {
			return nil, errors.New("expected a hooks object")
		}
	}
	for _, event := range codexCaptureEvents {
		var groups []json.RawMessage
		if raw, ok := hooks[event]; ok {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return nil, fmt.Errorf("invalid %s hook groups: %w", event, err)
			}
		}
		updated := make([]json.RawMessage, 0, len(groups)+1)
		hasLegacyPrompt := false
		for _, group := range groups {
			legacyCount, handlerCount := legacyForgePromptHandlers(group)
			if ownedCodexHook(group) || event == "UserPromptSubmit" && legacyCount == 1 && handlerCount == 1 {
				continue
			}
			updated = append(updated, group)
			hasLegacyPrompt = hasLegacyPrompt || event == "UserPromptSubmit" && legacyCount > 0
		}
		if !hasLegacyPrompt {
			timeout := 5
			if event == "SessionEnd" {
				timeout = 3
			}
			handler := codexCaptureHandler{"command", codexHookCommand(forgePath, root, event), codexCaptureLabel, timeout}
			encoded, err := json.Marshal(map[string]any{"hooks": []codexCaptureHandler{handler}})
			if err != nil {
				return nil, err
			}
			updated = append(updated, encoded)
		}
		encoded, err := json.Marshal(updated)
		if err != nil {
			return nil, err
		}
		hooks[event] = encoded
	}
	data, err := json.Marshal(hooks)
	if err != nil {
		return nil, err
	}
	config["hooks"] = data
	result, err := json.MarshalIndent(config, "", "  ")
	return append(result, '\n'), err
}

func ownedCodexHook(raw json.RawMessage) bool {
	var group struct {
		Hooks []codexCaptureHandler
	}
	return json.Unmarshal(raw, &group) == nil && len(group.Hooks) == 1 &&
		group.Hooks[0].StatusMessage == codexCaptureLabel &&
		strings.Contains(group.Hooks[0].Command, " hook --source codex ")
}

var legacyForgeHook = regexp.MustCompile(`(^|[/\\[:space:]'"])(forge|forgememo)(\.exe)?['"]?[[:space:]]+hook([[:space:]]|$)`)

func legacyForgePromptHandlers(raw json.RawMessage) (matches, total int) {
	var group struct {
		Hooks []codexCaptureHandler
	}
	if json.Unmarshal(raw, &group) == nil {
		total = len(group.Hooks)
		for _, hook := range group.Hooks {
			if legacyForgeHook.MatchString(hook.Command) {
				matches++
			}
		}
	}
	return matches, total
}

func codexHookCommand(forgePath, root, event string) string {
	quote := func(value string) string {
		if runtime.GOOS == "windows" {
			return "'" + strings.ReplaceAll(value, "'", "''") + "'"
		}
		return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
	}
	command := quote(forgePath) + " hook --source codex --event " + event
	if runtime.GOOS == "windows" {
		command = "& " + command
	}
	if root != "" {
		command += " --scope " + quote(root)
	}
	if event == "PostToolUse" {
		command += " --all-tools"
	}
	return command
}

func hookWithinScope(payload []byte, scope string) bool {
	var input struct {
		CWD string `json:"cwd"`
	}
	if json.Unmarshal(payload, &input) != nil || !filepath.IsAbs(input.CWD) {
		return false
	}
	cwd, err := filepath.EvalSymlinks(input.CWD)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(scope, cwd)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
