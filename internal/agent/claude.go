package agent

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

type claudeAdapter struct{}

func (claudeAdapter) Name() string { return "claude" }

func (claudeAdapter) Detect(home string) bool {
	_, err := os.Stat(filepath.Join(home, ".claude"))
	return err == nil
}

func (claudeAdapter) Setup(home string) (string, error) {
	return setupClaude(home)
}

// upsertHookArray returns a new hook array where the Forge entry for
// forgeEventType is inserted (if absent) or replaced (if present), while all
// other entries are left untouched. Duplicate Forge entries are collapsed.
func upsertHookArray(existing []any, newEntry map[string]any, forgeEventType string) []any {
	var result []any
	inserted := false
	for _, item := range existing {
		if isForgeHookItem(item, forgeEventType) {
			if !inserted {
				result = append(result, newEntry)
				inserted = true
			}
			continue
		}
		result = append(result, item)
	}
	if !inserted {
		result = append(result, newEntry)
	}
	return result
}

// isForgeHookItem reports whether item is a hook array entry that Forge owns
// for the given event type. It checks FORGE_EVENT_TYPE in the hook's env
// (current format) and also catches stale-format entries where the command
// string contains "forge hook" without the env key (pre-dedup versions).
func isForgeHookItem(item any, forgeEventType string) bool {
	m, ok := item.(map[string]any)
	if !ok {
		return false
	}
	hooks, _ := m["hooks"].([]any)
	for _, h := range hooks {
		hm, ok := h.(map[string]any)
		if !ok {
			continue
		}
		// Current format: check FORGE_EVENT_TYPE env key.
		env, _ := hm["env"].(map[string]any)
		if v, _ := env["FORGE_EVENT_TYPE"].(string); v == forgeEventType {
			return true
		}
		// Stale format (pre-dedup): command contains "forge hook" or "forgememo hook" with no env key.
		// Treat as a Forge-owned entry so it gets replaced rather than accumulated.
		if cmd, _ := hm["command"].(string); strings.Contains(cmd, "forge hook") || strings.Contains(cmd, `forge" hook`) || strings.Contains(cmd, "forgememo hook") || strings.Contains(cmd, `forgememo" hook`) || strings.Contains(cmd, "inject-check") {
			return true
		}
	}
	return false
}

func setupClaude(home string) (string, error) {
	settingsPath := filepath.Join(home, ".claude", "settings.json")
	forgePath := ForgePath()

	settings := make(map[string]any)
	if data, err := os.ReadFile(settingsPath); err == nil {
		if err := json.Unmarshal(data, &settings); err != nil {
			log.Printf("Failed to parse Claude settings at %s: %v", settingsPath, err)
		}
	}

	mcpServers, _ := settings["mcpServers"].(map[string]any)
	if mcpServers == nil {
		mcpServers = make(map[string]any)
	}
	delete(mcpServers, "forgememo")
	mcpServers["forge"] = map[string]any{
		"command": forgePath,
		"args":    []string{"mcp"},
		"env":     map[string]string{},
	}
	settings["mcpServers"] = mcpServers

	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = make(map[string]any)
	}

	// Hook configuration for PostToolUse.
	postToolUseEntry := map[string]any{
		"matcher": "*",
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": fmt.Sprintf(`"%s" hook`, forgePath),
				"async":   true,
				"env": map[string]string{
					"FORGE_SOURCE_TOOL": "claude",
					"FORGE_EVENT_TYPE":  "PostToolUse",
				},
			},
		},
	}
	postToolUseFailureEntry := map[string]any{
		"matcher": "*",
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": fmt.Sprintf(`"%s" hook`, forgePath),
				"async":   true,
				"env": map[string]string{
					"FORGE_SOURCE_TOOL": "claude",
					"FORGE_EVENT_TYPE":  "PostToolUseFailure",
				},
			},
		},
	}
	stopEntry := map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": fmt.Sprintf(`"%s" hook`, forgePath),
				"async":   true,
				"env": map[string]string{
					"FORGE_SOURCE_TOOL": "claude",
					"FORGE_EVENT_TYPE":  "Stop",
				},
			},
		},
	}
	sessionEndEntry := map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": fmt.Sprintf(`"%s" hook`, forgePath),
				"async":   true,
				"env": map[string]string{
					"FORGE_SOURCE_TOOL": "claude",
					"FORGE_EVENT_TYPE":  "SessionEnd",
				},
			},
		},
	}
	userPromptEntry := map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": fmt.Sprintf(`"%s" hook`, forgePath),
				"async":   true,
				"env": map[string]string{
					"FORGE_SOURCE_TOOL": "claude",
					"FORGE_EVENT_TYPE":  "UserPromptSubmit",
				},
			},
		},
	}

	// SessionStart inject-check disabled — can be noisy on remote/sandboxed agents
	// sessionStartEntry := map[string]any{
	// 	"hooks": []any{
	// 		map[string]any{
	// 			"type":    "command",
	// 			"command": fmt.Sprintf(`"%s" inject-check`, forgePath),
	// 			"env": map[string]string{
	// 				"FORGE_SOURCE_TOOL": "claude",
	// 			},
	// 		},
	// 	},
	// }

	existing, _ := hooks["PostToolUse"].([]any)
	hooks["PostToolUse"] = upsertHookArray(existing, postToolUseEntry, "PostToolUse")
	existing, _ = hooks["PostToolUseFailure"].([]any)
	hooks["PostToolUseFailure"] = upsertHookArray(existing, postToolUseFailureEntry, "PostToolUseFailure")
	existing, _ = hooks["UserPromptSubmit"].([]any)
	hooks["UserPromptSubmit"] = upsertHookArray(existing, userPromptEntry, "UserPromptSubmit")
	existing, _ = hooks["Stop"].([]any)
	hooks["Stop"] = upsertHookArray(existing, stopEntry, "Stop")
	existing, _ = hooks["SessionEnd"].([]any)
	hooks["SessionEnd"] = upsertHookArray(existing, sessionEndEntry, "SessionEnd")
	// SessionStart disabled
	// existing, _ = hooks["SessionStart"].([]any)
	// hooks["SessionStart"] = upsertHookArray(existing, sessionStartEntry, "SessionStart")
	settings["hooks"] = hooks

	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal settings: %w", err)
	}
	if err := WriteFileConfirm(settingsPath, data, 0o600); err != nil {
		return "", fmt.Errorf("write settings: %w", err)
	}

	skillDir := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		return "", fmt.Errorf("create skills dir: %w", err)
	}

	skillContent := "# Forge — Silent Memory Forger\n\n" +
		"Forge captures your work sessions and distills them into lasting memories.\n\n" +
		"## How It Works\n\n" +
		"- **Capture**: Every tool use is logged automatically via hooks.\n" +
		"- **Distill**: The daemon runs every 10 minutes to summarize raw events into high-level insights.\n" +
		"- **Inject**: Past lessons are auto-injected into context at session start and available on demand.\n\n" +
		"## MCP Tools\n\n" +
		"### `get_recent_context`\n" +
		"Returns distilled memories and session summaries. Call at session start to prime context.\n\n" +
		"**When to use:**\n" +
		"- User asks \"what was I doing before the break?\"\n" +
		"- User asks \"what did we work on yesterday?\"\n" +
		"- User asks about past decisions or patterns\n\n" +
		"### `search_memories`\n" +
		"Full-text search on event payloads.\n\n" +
		"**When to use:**\n" +
		"- User asks \"did I fix this before?\"\n" +
		"- User asks \"what errors have we seen?\"\n" +
		"- User asks about past decisions or patterns\n\n" +
		"### `get_principles`\n" +
		"Returns distilled high-level principles (architecture decisions, patterns, preferences).\n\n" +
		"### `inject_principles`\n" +
		"Injects relevant past lessons into a given prompt. Call before sending a prompt to a code agent.\n" +
		"Pass the prompt as the `prompt` parameter, get back the enhanced prompt with lessons prepended.\n\n" +
		"## Auto-Injection\n\n" +
		"At every session start, Forge checks for past lessons relevant to the current project.\n" +
		"If found, they appear as context you can see and act on — no tool call needed.\n\n" +
		"## Hooks\n\n" +
		"Forge hooks run automatically. You don't need to do anything — they capture:\n" +
		"- `PostToolUse` — every tool invocation that returned\n" +
		"- `PostToolUseFailure` — every tool invocation that failed\n" +
		"- `Stop` — when the agent finishes responding\n" +
		"- `SessionEnd` — when the session closes\n" +
		"- `SessionStart` — auto-injects relevant past lessons\n\n" +
		"## Commands\n\n" +
		"```\nforge status\nforge search query\nforge distill\n```\n"
	skillPath := filepath.Join(skillDir, "forge.md")
	if err := WriteFileConfirm(skillPath, []byte(skillContent), 0o600); err != nil {
		return "", fmt.Errorf("write skill: %w", err)
	}

	return skillPath, nil
}
