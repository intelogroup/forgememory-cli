# AGENTS.md

Go CLI + daemon + MCP server for Forgememo. Captures agent tool usage, distills insights, injects context.

**Repo:** `intelogroup/forgememory-cli` — release via `git tag v*`, CI builds all platforms + publishes npm
**Web app:** separate repo (`intelogroup/forgememory-app`), not part of this checkout

## Structure

| Path | Purpose |
|------|---------|
| `cmd/` | CLI entrypoint (`main.go`), one file per command, hook and daemon entrypoints |
| `internal/distill/` | Distillation engine (Anthropic, OpenAI, Groq, NVIDIA, Ollama, Codex, Antigravity, OpenRouter) |
| `internal/config/` | Config read/write (`~/.forge/config`) |
| `internal/db/` | SQLite DB for events and memory |
| `internal/service/` | Daemon lifecycle (launchd/systemd) |
| `internal/mcp/` | MCP server for agent integration |
| `internal/agent/` | Agent detection and hook adapters (Claude Code, Codex, Gemini, OpenCode, Antigravity, Cline) |
| `internal/scanner/` | `forge scan`: mines git history and AI memory files |
| `npm/` | npm wrapper package (`forgememo-cli`) |

## Local dev

```bash
go build ./cmd/        # build CLI
go test ./...          # run tests
```

With no provider configured, distillation falls back to Ollama. `FORGE_BASE_URL` overrides the provider base URL when the config file sets none.

## Release

```bash
# Bump VERSION + npm/package.json, then:
git tag v0.9.x && git push origin main v0.9.x
# → GitHub Actions builds binaries, publishes npm
```

## Sandbox limits

- Writing `~/Library/LaunchAgents/*.plist` and committing mastra deps are denied by the auto-mode classifier: give the user the exact command, do not retry variants.

## Testing CLI install (Lima VM)

```bash
# Build for Linux ARM64 (ubuntu-24 VM is aarch64)
GOOS=linux GOARCH=arm64 go build -o /tmp/forge-linux-arm64 ./cmd/
limactl copy /tmp/forge-linux-arm64 ubuntu-24:/tmp/forge
limactl shell ubuntu-24 -- env HOME=/tmp/test-user /tmp/forge init
```

## Repomix packing

To pack the codebase into a single XML file in the dedicated `repomix` folder, run:
```bash
npx repomix -o repomix/forgememo-output.xml
```

<!-- forge-learnings:start -->
## Learnings (auto-maintained by /um — human edits go ABOVE this block)
- Transcript capture reads whole files (cap 1 GiB, 61a6237), cut at the last newline; the 32 MiB cap applies only to diffs and logs.
- `PutTranscript` redacts only new lines when the stored `source_sha256` matches the source prefix. Keep redaction patterns line-local, or this split leaks.
- Full redaction runs at about 4 MB/s; incremental live captures take about 1 s.
- `forge prune-artifacts` is a dry run without `--apply`; it drops only exact byte prefixes older than 14 days. Age is checked first, so "too recent" can hide non-prefix copies.
- Only user and assistant text is embedded, not tool calls, results or thinking. Say so before calling anything "all embedded".
- `recall.Search` lists notes, principles and summaries before transcript hits: rank within the transcript group when measuring recall.
- Cut copies ending `...[TRUNCATED]...` are never pruned (user left that as is, 2026-12-08).
<!-- forge-learnings:end -->
