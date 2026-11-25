package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeCodexCaptureHooks(t *testing.T) {
	original := []byte(`{"description":"keep me","hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"FORGE_EVENT_TYPE=UserPromptSubmit \"/old/forge\" hook"}]}],"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"other-hook"}]}]}}`)
	root := filepath.Join(t.TempDir(), "Developer folder's root")
	first, err := mergeCodexCaptureHooks(original, "/test/forge", root)
	if err != nil {
		t.Fatal(err)
	}
	second, err := mergeCodexCaptureHooks(first, "/test/forge", root)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("install must be idempotent")
	}
	var config struct {
		Description string
		Hooks       map[string][]json.RawMessage
	}
	if err := json.Unmarshal(first, &config); err != nil {
		t.Fatal(err)
	}
	if config.Description != "keep me" ||
		len(config.Hooks["UserPromptSubmit"]) != 1 ||
		len(config.Hooks["PreToolUse"]) != 2 ||
		!strings.Contains(string(config.Hooks["PreToolUse"][0]), "other-hook") {
		t.Fatal("existing settings changed or a duplicate prompt hook was added")
	}
	for _, event := range codexCaptureEvents {
		groups := config.Hooks[event]
		var group struct {
			Hooks []codexCaptureHandler
		}
		if len(groups) == 0 || json.Unmarshal(groups[len(groups)-1], &group) != nil || len(group.Hooks) != 1 {
			t.Fatalf("missing capture handler for %s", event)
		}
		hook := group.Hooks[0]
		if hook.Command != codexHookCommand("/test/forge", root, event) || !strings.Contains(hook.Command, "--scope") {
			t.Fatalf("incorrect handler for %s: %+v", event, hook)
		}
		if event == "SessionEnd" && hook.Timeout != 3 {
			t.Fatal("SessionEnd timeout exceeds Codex limit")
		}
	}
}

func TestCodexCaptureFreshInstallAndInvalidConfig(t *testing.T) {
	data, err := mergeCodexCaptureHooks(nil, "/test/forge", "")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("--event UserPromptSubmit")) ||
		!bytes.Contains(data, []byte("--all-tools")) || bytes.Contains(data, []byte("--scope")) {
		t.Fatalf("unexpected default hooks: %s", data)
	}
	for _, bad := range []string{`null`, `{"hooks":42}`, `{"hooks":{"Stop":false}}`} {
		if _, err := mergeCodexCaptureHooks([]byte(bad), "/test/forge", ""); err == nil {
			t.Fatalf("expected error for %s", bad)
		}
	}
}

func TestHookWithinScope(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "Developer")
	child := filepath.Join(root, "repo", "nested")
	sibling := filepath.Join(base, "Developer-copy")
	for _, dir := range []string{child, sibling} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	isCaptured := func(cwd string) bool {
		payload, _ := json.Marshal(map[string]string{"cwd": cwd})
		return hookWithinScope(payload, root)
	}
	if !isCaptured(root) || !isCaptured(child) || isCaptured(sibling) || isCaptured("relative") || isCaptured("") {
		t.Fatal("unexpected capture scope")
	}
	escape := filepath.Join(root, "escape")
	if err := os.Symlink(sibling, escape); err == nil && isCaptured(escape) {
		t.Fatal("out-of-scope symlink accepted")
	}
}
