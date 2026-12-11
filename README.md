# Forgememo - Silent Memory Layer for AI Agents

Silent background daemon and CLI that captures agent tool usage, distills engineering principles, and automatically injects relevant context into future sessions.

## Codebase Architecture

```
        ┌────────────────────────────────────────────────────────┐
        │                 AI Coding Agent (Client)               │
        │      (Claude Code, Gemini CLI, Codex, OpenCode)       │
        └───────────────────────────┬────────────────────────────┘
                                    │
                  Hook Events       │  MCP StdIO (Tools)
             (Tool Use, Prompts)    │  (get_principles, search)
                                    ▼
        ┌────────────────────────────────────────────────────────┐
        │                   forgememo CLI / IPC                  │
        │               (cmd/main.go, cmd/hook.go)                │
        └───────────────────────────┬────────────────────────────┘
                                    │
                                    │ IPC Socket / Named Pipe
                                    ▼
        ┌────────────────────────────────────────────────────────┐
        │                    forgememo Daemon                    │
        │                     (cmd/daemon.go)                    │
        ├───────────────────────────┼────────────────────────────┤
        │  internal/scanner/        │  internal/distill/         │
        │  Agent detection          │  Inference engine          │
        ├───────────────────────────┼────────────────────────────┤
        │  internal/ipc/            │  internal/mcp/             │
        │  Connection listener      │  Model Context Protocol    │
        └───────────────────────────┬────────────────────────────┘
                                    │
                                    ▼
                        ┌───────────────────────┐
                        │       SQLite DB       │
                        │  (internal/db/db.go)  │
                        │  events & principles  │
                        └───────────────────────┘
```

## Directory Structure

- `cmd/`: CLI commands, hooks, daemon entrypoints.
- `internal/`:
  - `agent/`: Adapters for agent hook and skill configurations.
  - `config/`: Configuration handling (`~/.forge/config`).
  - `db/`: SQLite connection, migrations, CRUD logic, FTS5 indexes.
  - `distill/`: LLM distillation pipeline (mines raw logs to extract principles).
  - `ipc/`: Unix domain socket (POSIX) and named pipe (Windows) communication.
  - `mcp/`: MCP server implementation exposing memory tools.
  - `scanner/`: Auto-detection routines for active agent directories.
  - `service/`: Service manager (launchd/systemd/Windows scheduled tasks).
  - `skills/`: Skill files installed into agents.
- `npm/`: Node package wrapper.

## Quick Install

```bash
# macOS / Linux
curl -fsSL https://raw.githubusercontent.com/intelogroup/forgememory-cli/main/install.sh | sh

# Windows
irm https://raw.githubusercontent.com/intelogroup/forgememory-cli/main/install.ps1 | iex
```

## Quick Start

```bash
forge init         # Detect agents and set up hooks
forge start        # Start background daemon
forge status       # Check daemon and memory health
```

### Codex capture

Run `forge codex-hooks` to install native Codex hooks for prompt submission, available pre- and post-tool events, and transcript import at `Stop` and `SessionEnd`. Use `--root "$HOME/Developer"` to opt into a directory filter, or `--dry-run` to preview the change. Review and trust the new Forge entries in Codex with `/hooks`.

The installer preserves unrelated hooks and replaces a standalone legacy Forge prompt handler to avoid duplicate events. Forge reads user and assistant turns, tool calls, and results from transcripts that Codex makes available. Hook coverage depends on the Codex version, the tool, and whether the client records a transcript. Forge uses its existing secret scrubbing and capture filters. [Codex hooks](https://developers.openai.com/codex/hooks) · [Claude Code hooks](https://code.claude.com/docs/en/hooks)

## Documentation Reference

### Configuration Precedence & Caching
For each setting, the first non-empty value wins:
1. **Project Local Config**: `.forge/config.local` (private/gitignored).
2. **Project Config**: `.forge/config` (committed to repo).
3. **Global Config**: `~/.forge/config` (managed via `forge config`).
4. **Environment Variables**: `FORGE_PROVIDER`, `FORGE_API_KEY`, `FORGE_MODEL`, `FORGE_BASE_URL`. Used only when no config file sets the value.

`forge start` removes these `FORGE_*` variables from the daemon's environment, so set daemon settings in a config file. A daemon started by launchd or systemd runs outside any repo and reads only `~/.forge/config`.

> [!NOTE]
> The background daemon **caches configuration at startup**. You must run `forge stop && forge start` to apply new configuration changes.

### Distillation Threshold
`forge distill` needs at least **3 events** in a batch. If it returns 0 principles while a smaller batch stays queued, this is normal. The daemon distills per session and has no such minimum.

### Verification Coach Rollout

ForgeMemo's verification coach is observation-only by default. Configure its
rollout mode explicitly with:

```text
FORGE_COACH_MODE=off|observe|quiet|normal|strict
```

`off` disables coaching processing. `observe` records deterministic,
project-local evidence and confidence without queuing or delivering lessons.
`quiet` queues evidence-backed lessons without safe-boundary delivery, while
`normal` and `strict` permit safe-boundary delivery. Evidence includes compact
references to supporting and counter-evidence rather than raw event payloads.
Confidence and skill state are derived from that evidence; dismissing a lesson
resolves it without deleting its evidence. Dismissal reasons are
`not_relevant`, `already_known`, `incorrect`, and `never_show_again`.

Keep automatic suggestions disabled until a 20-session pilot measures repeated
verification failures, relevant test rate, independent applications, and the
dismissal/false-positive rate. Expand to additional coaching domains only
after those gates are met.

### Supported Providers
Supported providers include:
- `ollama` (default) / `openai` / `anthropic` / `groq` / `nvidia` / `codex`
- `openrouter` (URL: `https://openrouter.ai/api/v1`)
- `antigravity` (Gemini CLI backend; `forge config --provider gemini` selects it)
