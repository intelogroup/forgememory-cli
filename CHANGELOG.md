# Changelog

## [Unreleased]

## [0.9.3] - 2026-12-15

### Fixed
- Scheduled distillation sends bounded requests: the daemon distills completed sessions in batches, so a long session no longer builds one oversized prompt (#62).
- Session recall strips `<forge-context>` tags from stored text, so stored text cannot close the recall block.

### Added
- `internal/signals`: outcome signal extractor (Distiller v2 Layer 2), with edge-case tests and documented limits. Not wired into the daemon yet.
- `docs/distiller-v2-spec.md`: Distiller v2 draft spec.

## [0.9.2] - 2026-12-11

### Changed
- Docs: removed a personal home path from the repomix example in `AGENTS.md` and `CLAUDE.md`.

## [0.9.1] - 2026-12-11

### Changed
- Superseded transcript copies are compressed at capture, up to 3 per capture; nothing is deleted.
- Recall drops stopwords from the keyword query (p50 404 to 331 ms at 41.9k vectors).
- CI and release builds use Go 1.26 and `actions/checkout` v6.
- `mastra/`: patched hono and zod; Ollama goes through the OpenAI-compatible `/v1` path.

### Fixed
- Transcripts were cut at 32 MiB, so later turns of a large session were never stored. They are now read to the last complete line (1 GiB guard); diffs and command logs keep the 32 MiB cap.
- Event payloads over 64 KB were cut into invalid JSON. Long strings are now shortened in place and marked `...[TRUNCATED]`.
- Claude Code subagent transcripts are now stored. They are kept out of distillation and session analysis.
- `forge repair-records` restores cut transcript rows from the transcript or a kept copy; it only counts without `--apply`.

## [0.9.0] - 2026-12-07

### Added
- Transcripts, code diffs, command logs and test reports are chunked and embedded; recall searches them by keyword and meaning. Schema v14.
- `forge recall --rerank` and MCP `rerank`: reorder the top 30 results with the completion provider.
- Artifact pruning: zstd compression, prefix-copy dedup, 14-day minimum age, biweekly daemon schedule. Duplicate transcript captures are skipped.

### Changed
- Recall ranks by meaning first, with the top 3 keyword hits added. Evidence chunks get at most half the conversation slots.

### Added
- `forge consolidate`: Mem0-style ADD/UPDATE/DELETE consolidation over distilled principles. Dry run by default, `--apply` writes. Each LLM batch commits in one transaction, invalid decisions are rejected (batch membership, evidence resolution against events/sessions, score clamp), and DELETE expires rather than deletes.
- Memory schema v8: temporal columns on `principles` (`valid_from`, `valid_until`, `expired_at`, `superseded_by`, `reference_ts`, `source_episodes`), plus `memory_edges` and a `memory_ops` audit trail.
- `db.UpdatePrincipleContent` and `db.RevivePrincipleIfExpired` route rewrites through the signing/encryption chokepoint; `db.EvidenceExists` resolves cited evidence.
- `forge memory history [<id>] [--json]`: read the `memory_ops` consolidation audit trail.
- Canonical project identity: `principles.project_key` (schema 11) hashes the git root so two repositories with the same basename no longer share project-scoped memory. Distillation, manual save, and consolidation ADD populate it; hook/MCP/inject/planner match on it with a `project_id` fallback for legacy rows.
- Opt-in daemon scheduling: `FORGE_CONSOLIDATE_INTERVAL` (e.g. `24h`) runs `consolidate --apply` in a bounded subprocess. Unset by default, and skipped when no inference provider is configured.
- Incremental consolidation: `principles.last_consolidated_ts` (schema 10) skips rows reviewed within `--recheck-days` (default 30); `--all` re-reviews everything and `--recheck-days 0` limits a run to never-reviewed rows. A batch is marked only when its transaction commits.
- `forge codex-hooks`: installs native Codex hooks (prompt submission, pre/post tool events, transcript import at `Stop` and `SessionEnd`) with `--root` and `--dry-run`; unrelated hooks are preserved and a standalone legacy Forge prompt handler is replaced to avoid duplicate events.
- Hook outbox: events a hook queues while the daemon is unreachable are replayed at startup, skipping ids already stored so failure detection does not count them twice.

### Fixed
- Schema 8 migration referenced `expired_at` before the column existed, failing every `Open()` on fresh and v7 databases.
- Consolidation UPDATE wrote title/narrative without re-signing, so updated principles were dropped by every read path.
- ADD ignored `inserted`, silently losing duplicate decisions while writing a false ADD audit row.
- Expiring one side of a conflict pair stranded the peer in `conflicting` forever.
- The hook ack now fires when the event is stored instead of after transcript ingestion, which could outlast the hook's ack deadline.
- Distillation checkpoints are keyed by the newest event timestamp, so a resumed session's new events are no longer marked distilled without being read.
- A failed `DistillCheckpointSummary` deletes its checkpoint; leaving it behind made the next tick mark the session distilled with no principles extracted.
- A failed tool call arrives as `PostToolUseFailure` (`PostToolUse` only fires for calls that returned), and MCP tools return a content list rather than an object — both were dropped before.
- Stalled distillation is reported: `doctor` prints FAIL, `health` emits a `distillation_stalled` alert, and MCP status carries `stalled_sessions` with the status downgraded to `stalled`.

## [0.8.14] - 2026-08-23

### Refactored
- Tokenizer dedup: `internal/tokens` shared `TokenSet/Tokenize/SortedKeys` + `CommonStopWords` centralizes `cmd/hook` + `internal/distill` + `internal/mcp` (identical stop-word set, 12-cap + sort), -81 loc, 5 tests.
- `cmd/hook.go` 1286 → 654 + `cmd/hook_recall.go` 647: extracted 24 recall/scoring helpers (`loadSessionRecallContext`, `findBestPromptRecall`, `scorePrompt*`, `recentnessScore`).
- `internal/mcp/server.go` 1592 → 1080 + `server_coaching.go` 209 + `server_status.go` 331: extracted coaching and distillation/forge status helpers.
- `internal/distill`: unify Groq/Nvidia/Openrouter into `callOpenAI` (`internal/distill/distill.go:1115`), handle 429 as rate-limit, `callGroq`/`callNvidia` as thin delegates.

### Changed
- `internal/distill`: per-field config priority via `firstNonEmptyEnv` so `FORGE_BASE_URL` correctly overrides `FORGE_API_URL` without duplication.
- `internal/db`: `PRAGMA user_version` `schemaVersion 7` already skips migrate with no write lock when current (no contention on polling `Open()`).

### Chore
- `system.html` untracked (generated 29K), `.gitignore` + `git rm --cached`.
- `gofmt -w` lint clean (22 files).

## [0.8.13] - 2026-08-15

### Added
- `FORGE_DISABLE_KEY` environment toggle to store principles unsigned & unencrypted. When set (1/true/yes/on), `forge doctor` reports the signing key as `[OFF]`, `forge harden rotate-key` refuses, and existing encrypted rows are dropped on read (unreadable without the key).

## [0.8.12] - 2026-08-15

### Added
- Transcript ingestion at session end for Claude Code, Codex, opencode, and Antigravity (Gemini CLI): AI responses and tool activity are captured as child span events, idempotent via deterministic span IDs.

### Fixed
- Codex rollout transcript discovery matches the session ID as a filename suffix.
- Agent transcript paths resolve through `forgeHome` (HOME-first), so transcript lookups work cross-platform.

## [0.8.11] - 2026-08-15

### Added
- `forge coach` command plus coaching over MCP: coaching evidence schema, verification skill-state tracking, knowledge-gap and verification queuing, and background verification-evidence processing.
- Evaluation-grade agent observability with evaluation evidence artifact storage.
- Custom runtime agent support via transcript ingestion (e.g. Clixen) — see `docs/CUSTOM_AGENTS.md`.
- Reliable hook event delivery via an IPC ack/outbox layer.

### Fixed
- Dashboard server now binds to loopback only, so sensitive memory data is never exposed on a network interface.
- Schema migration runs in a single transaction and is skipped entirely once current.
- Unrelated test runs no longer reduce verification confidence.
- Suppressed repeated keychain probes across daemon spawns.

## [0.8.10] - 2026-08-15

### Added
- Scoped retrieval lifecycle and agent handoffs.
- Provenance-aware memory contracts, with scoped provenance and encrypted-memory enforcement.
- Evaluation evidence artifact storage.
- Knowledge-gap + verification detector wired into the coach pipeline (#41).
- Benchmark promotion and longitudinal quality gates.

### Fixed
- Distillation surfaces the assistant's own stated reasoning on Stop events and keeps the terminal Stop event when capping checkpoint events.
- Failure detection trusts `tool_response.exit_code` over text matching.
- `forge doctor` bounds its provider connectivity probe.
- Keychain-fallback signing key surfaced as a security warning.
- Wedged distillation surfaced; lifecycle tests isolated; dev builds flagged.
- Stale Codex native MCP config detected and repaired.
- Context7 MCP subprocess reads bounded against unbounded memory growth.
- CI hardened: serialized Ubuntu tests, non-blocking Windows jobs, per-package Windows test sweep.

## [0.8.9] - 2026-08-13

### Changed
- Bumped `modernc.org/sqlite` 1.48.0 → 1.55.0, promoted `zalando/go-keyring` to a direct dependency, and refreshed transitive deps.

## [0.8.8] - 2026-08-01

### Added
- `forge prompt-doctor` command (Phase 1).

### Fixed
- `forge distill --all` no longer stalls on short sessions or bad LLM JSON.

## [0.8.7] - 2026-07-31

### Added
- `forge knowledge-gap` command.

### Fixed
- Forced JSON mode for OpenAI-shaped LLM responses.

## [0.8.6] - 2026-07-31

### Added
- `--all` flag to `forge profile`/`forge stats` for cross-project runs.
- Low-sample-size output tagged with a confidence caveat.

### Changed
- `forge profile` scores Engineering and Steering deterministically.
- Steering-rate ambiguity split into trust vs disengagement labels.

### Fixed
- Docs/lockfile-only commits excluded from commit-hygiene metrics.
- Commit-hygiene evidence skipped in the profile prompt for zero-commit repos.
- `projects` table populated with `git_root` on event/save writes.

## [0.8.5] - 2026-07-31

### Fixed
- Forced `undici` to 7.x and bumped `uuid` to 11.x in `mastra/`.

## [0.8.4] - 2026-07-31

### Fixed
- Bumped vulnerable transitive dependencies in `mastra/` via `npm audit fix`.

## [0.8.3] - 2026-07-31

### Added
- `forge stats` scores a builder on an engineer-vs-vibe-coder axis.

### Fixed
- Scanning NULL `tool_name` values in events queries instead of erroring.

## [0.8.2] - 2026-07-27

### Changed
- `forge profile` now scores against concrete engineering signals instead of vague adjectives: commit atomicity (files/commit from real git history), test-coverage pairing (commits touching both a test file and code), verification discipline (sessions that actually ran a test suite before ending), tool-usage counts, and verbatim prompt samples judged directly for specificity — not inferred only from steering rate.

## [0.8.1] - 2026-07-27

### Added
- `forge stats` — fun aggregates over existing local data: rule-based archetype label, peak working hour, top prompt keywords, and max concurrent-session count (agent parallelism).

## [0.8.0] - 2026-07-27

### Added
- `forge profile` — scores a builder on 5 axes (steering, execution, engineering, product instinct, planning) from local commit/stream/steering signals and session summaries, via a single LLM call over derived evidence only (no raw payloads sent).

## [0.7.4] - 2026-07-27

### Added
- `forge streams` — groups a project's sessions into multi-day work streams using a 48h idle-gap threshold, so a continuous multi-day push shows as one stream instead of many disconnected sessions.
- `forge steering` — reports how often a prompt interrupted an in-progress agent turn (a new prompt before the prior one's `Stop`), per session and overall.

## [0.7.3] - 2026-07-27

### Added
- `forge commits` — links git commits to the agent session that was active when each commit landed, matched by event-timerange overlap. Reports per-session commit counts and lines changed.

## [0.7.2] - 2026-07-18

### Fixed
- Fixed TypeScript ESM issue in `distill-agent` by importing `node:crypto` using ESM import syntax rather than `require()`.
- Changed OpenAI provider model generation in `distill-agent` to call `.chat()` completions explicitly, restoring compatibility with OpenRouter and other OpenAI-compatible chat backends.

## [0.7.1] - 2026-07-16

### Fixed
- Fixed session_id parsing for opencode/antigravity hooks.

## [0.7.0] - 2026-07-16

### Changed
- Forge is now free. Removed payment server, Stripe billing, credit system, and all managed-service code.
- Default inference provider changed from `forgememo` (managed proxy) to `ollama` (local, free).
- `forge login` command removed — no server to log in to.
- `forge config --provider forgememo` now returns unsupported error.
- Environment: removed `FORGE_PAYMENT_URL` and Supabase/Resend/Stripe env vars from the CLI.

### Removed
- `payment/` directory entirely (Go HTTP server, Stripe/Supabase/Resend integration, migrations, Dockerfile).
- `ProviderForgememo` provider type, `callForgememo()`, `checkCredits()` from distillation engine.
- OAuth login flow and `--purchase` flag.
- All Supabase and Resend API keys from `.env`.

## [0.6.6] - 2026-07-16

### Added
- `forge inject-check --pre-push` — git pre-push hook that blocks pushes touching files with high-impact learned principles
- `forge context` auto-relevant section — silently detects changed files and shows matching principles and their full narrative
- `forge context --relevant <query>` now shows full narrative (no 120-char truncation)

### Fixed
- `detectRecentFiles` and `getPushFiles` git porcelain parsing: TrimSpace before `line[3:]` ate the first character of filenames
- `getPushFiles` now also checks untracked files via `git ls-files --others`

## [0.6.4] - 2026-07-14

### Changed
- Context is now injected only once, on the first prompt of a session, instead of on every `UserPromptSubmit` — background prompt retrieval still runs so distillation keeps working, but repeated-failure/docs-hint/prompt-match text no longer gets re-injected on later messages.
- Enforced a 300-event minimum for `distill_batch_size`: `forge config --distill-batch-size` and `forge distill --batch-size` now reject values between 1-299 (0 still means "use default"), and the loaded config floor-clamps any stored/env value below 300 up to 300.

## [0.6.3] - 2026-07-10

### Fixed
- Fixed distillation backlog bottleneck: increased session batch limit to 20 per cycle and added burst-draining to continually process pending sessions without waiting for the next ticker tick.
- Mitigated daemon flapping by implementing a 3-strike parent PID monitor check, letting brief parent restarts or flaps occur without killing the daemon.
- Prevented 30-min backoffs on provider URL/model configuration errors by mapping HTTP 404 to `ErrProviderUnreachable` instead of `ErrProviderInvalid`.
- Improved error messages for OpenAI-compatible client calls by dynamically logging the correct provider name (e.g. OpenRouter) instead of hardcoding "OpenAI".
- Added one-time mismatch warnings when a provider (e.g. `openrouter`) is configured but its base URL is missing the provider's domain.
- Reduced `distillLockTTL` to 10 minutes to auto-heal stale lock states faster.
- Fixed startup lock races by returning the open lock file descriptor directly and adding a size/age guard to `isPIDLockStale`.

## [0.6.2] - 2026-07-02

### Changed
- Shifted context injection from broad preview mode to surgical injection that only triggers on repeated failure alerts (second occurrence onward) to minimize token noise and context bloat.

## [0.6.1] - 2026-07-01

### Fixed
- Fixed silent distillation no-op (#34): if the entire undistilled backlog had `session_id='unknown'` (orphan hook events captured without SessionStart context), `forge distill --all --wait` returned in 15ms reporting `success` with zero LLM calls and zero events drained — same class of silent-success-while-frozen bug as #33.
- New `UndistilledEventsIncludingUnknown` / `DistillBatchIncludingUnknown` paths let the `--all` drain flush the orphan backlog so it no longer stalls forever behind permanently-excluded events. The one-shot `forge distill` and `daemon` `distillLoop` keep the v0.5.13 exclude-by-default behavior.
- `runDistillDrain` now surfaces a true stall as a distinct failure: after two consecutive no-op batches with zero progress AND zero principles, it prints `Drain stalled. ...` to stderr, writes a failure record to `distillation_health`, and exits non-zero instead of pretending `Drain complete`.

## [0.6.0] - 2026-07-01

### Fixed
- Fixed silent scheduler wedge (#33): the daemon's periodic distillation cycle could wedge forever when the distill lock was held by a leaked/stale external `forge distill` process (e.g. ephemeral npx temp-path installations). Health stayed `SUCCESS` while the undistilled backlog grew unbounded and clean restarts failed to recover.
- Distill lock now reclaims itself via a 30-minute TTL: any lock older than `distillLockTTL` is treated as stale even when its recorded PID is technically alive (protects against PID reuse and leaked zombies), so a future scheduler cycle auto-clears it.
- Daemon startup now unconditionally clears any orphaned `forge.distill.lock` — manual distill never spans a daemon restart, so a lingering lock at startup is stale by definition.
- After 3 consecutive skipped scheduled cycles (locked out), the scheduler now writes a `WEDGED` failure record to the distillation health table and logs a clear `Distillation WEDGED: ...` line, so `forge status` / `forge health` surface the failure instead of falsely reporting `SUCCESS`.

## [0.5.16] - 2026-07-01

### Fixed
- Fixed config resolution precedence in `LoadConfig()` to prioritize `~/.forge/config` file settings over shell environment variables (`FORGE_PROVIDER`, `FORGE_API_KEY`, etc.), preventing stale shell variables from causing configuration bleeding or false positives/failures in `forge doctor` and `forge distill`.

## [0.5.15] - 2026-07-01

### Fixed
- Isolated background daemon process from inherited terminal environment variables (`FORGE_PROVIDER`, `FORGE_API_KEY`, etc.) when spawned via `forge start`.
- Prevented unconfigured Exa API key errors from looping indefinitely by skipping neural search planning when search keys are missing.

## [0.5.14] - 2026-07-01

### Fixed
- Fixed distillation queue fragmentation caused by chronological event interleaving. Forge now query-groups by oldest undistilled session ID first, ensuring full session context is preserved during distillation.

## [0.5.13] - 2026-07-01

### Fixed
- Fixed distillation queue clogging by unconditionally marking evaluated events as distilled.
- Fixed config provider changes bleeding settings by resetting provider-specific values on provider update.
- Fixed stale errors in `forge health` by clearing the error state upon successful distillation.
- Improved warning banner formatting by namespacing the background distillation failure notice to prevent AI agent prompt-injection confusion.
- Excluded legacy `session_id = 'unknown'` events from CLI distillation queries.

### Added
- Documented configuration precedence, background caching rules, and distillation thresholds.

## [0.5.12] - 2026-07-01

### Added
- Added `openrouter` as a first-class supported provider with default model `google/gemini-2.5-flash` and default base URL `https://openrouter.ai/api/v1`.
- Added automatic verification and bypass of global Gemini constraints for OpenRouter configurations.

## [0.5.11] - 2026-07-01

### Added
- Implemented native Go distillation in the daemon process, removing dependency on the TS/Mastra distillation agent.
- Added interactive config diffing and TTY-aware prompting to prevent silent configuration rewrites.
- Scoped cross-project fallback principles and added failed-distillation health warnings to `<forge-context>`.

### Fixed
- Silenced unconfigured neural search logs inside the daemon loop.

## [0.5.10] - 2026-07-01

### Fixed
- Fixed setup deduplication for Claude Code settings by matching `forgememo` in stale hook path checks and clearing the `forgememo` MCP server.

## [0.5.9] - 2026-06-30

### Removed
- Removed the `compact-check` rewake hook for Claude Code.

## [0.5.8] - 2026-06-21

### Added
- Added relevance-based filtering using FTS5 for query hints (`query_hint`) and Jaccard similarity for active/modified files (`active_files`) in the principle injection system.
- Exposed `query_hint` and `active_files` as optional parameters in the `inject_principles` MCP tool schema and environment variables `FORGE_INJECT_QUERY_HINT` and `FORGE_INJECT_ACTIVE_FILES`.

### Fixed
- Fixed SQLite database write-lock contention on hook execution by implementing read-only database connections (`db.OpenReadOnly`) and configuring a fast-failing busy timeout.
- Fixed hardcoded MCP version to dynamically reflect the build version.

## [0.5.7] - 2026-06-20

### Added
- Added self-healing MCP daemon recovery. The MCP server now automatically detects if the background daemon is not running and starts it dynamically during tool execution.
- Added automatic registration in `install.sh` and `install.ps1` scripts by invoking `forgememo init` automatically.

## [0.5.6] - 2026-06-20

### Fixed
- Fixed Windows compatibility issues including home directory override resolution during test isolation, path normalization, `.exe` extension handling, and increased daemon startup timeouts on slow runners.

## [0.5.5] - 2026-06-17

### Fixed
- Resolved Mastra compilation errors and integrated custom provider logic (`forgememo` API endpoint, `antigravity` CLI, and `codex` CLI) in the distillation agent.

## [0.5.4] - 2026-06-17

### Added
- Exposed `reconfigure_provider` capability contract over MCP.
- Added dynamic configuration reloading to the background distillation daemon.
- Enhanced loop safety bounds and parameter limits.

## [0.5.3] - 2026-05-29

### Added
- **NVIDIA Build API support.** NVIDIA is now a first-class provider. Configure with `forge config --provider nvidia --api-key nvapi-...`. Includes native defaults for NVIDIA NIM endpoints and model suggestions (Llama 3.3 70B, Llama 3.1 405B).
- **Interactive NVIDIA model selection.** The `forge config` interactive mode now provides recommendations for NVIDIA-hosted models.

### Fixed
- **OpenAI 429 Rate Limit mitigation.** Added support for alternative high-throughput providers (NVIDIA) to resolve persistent distillation failures during peak usage.

## [0.4.38] - 2026-05-07

### Fixed (OpenCode compatibility round)
- **OpenCode plugin no longer requires the `$` shell helper.** The auto-generated
  `~/.config/opencode/plugins/forge.js` previously destructured `{ $ }` from the
  plugin context and used tagged template literals — OpenCode does not expose
  `$`, so every event raised `$ is not a function`. The plugin now spawns the
  forge hook binary via `node:child_process.spawn`, which is universally
  available and avoids shell-quoting risk on the JSON payload.
- **`--base-url` no longer double-appends `/v1`.** Setting `--base-url
  http://host:11434/v1` produced `/v1/v1/chat/completions` → 404. A new
  `normalizeOpenAIBase` helper strips trailing `/` and `/v1` for OpenAI, Groq,
  and Anthropic paths.
- **MCP server stops logging `-32601 Method not found` for `resources/list` and
  `prompts/list` probes.** Returns empty `{resources: []}` /
  `{resourceTemplates: []}` / `{prompts: []}` instead. Genuinely unknown
  methods still produce `-32601`.
- **`forge start` no longer rewrites agent skill files on every boot.** The
  stale-hook detection now compares realpath + SHA256, not raw strings, so
  npm-wrapper paths, symlinks, and same-version installs at different paths
  are recognized as equivalent. A re-write only happens when the registered
  binary is missing or its content actually differs.

### Added
- **Auto-validation on config changes.** `forge config --provider` /
  `--api-key` / `--model` / `--base-url` now runs `distill.ValidateConfig`
  by default and refuses to save on credential failure (config left
  unchanged). New `--no-validate` opts out for offline scripts. Prevents the
  "1-minute opaque-error treadmill" where a stale key kept firing failed
  distillations every minute with no clear feedback.
- **Exponential backoff on consecutive distillation failures.** Schedule:
  no backoff for 0–1 failures, then 1m, 2m, 4m, 8m, 16m, capped at 30m.
  After 3+ consecutive failures the daemon also annotates the recorded
  error with `(N consecutive failures, next retry in Xm)` and logs at
  CRITICAL severity, surfacing through `forge status` and the `get_alerts`
  MCP tool.
- **`forge config` warns about env-vs-config drift at save time.**
  Previously the warning only fired at `forge start`, leaving stale shell
  exports to silently shadow the new value when the daemon next reloaded.

## [0.4.23] - 2026-04-07

### Fixed
- Fixed a TOCTOU race in `acquireDistillLock` where a goroutine could read an
  empty lock file (PID not yet written) as stale, remove it, and acquire a second
  lock — causing concurrent distillation. Fix uses a process-level `sync.Mutex`
  fast path (`TryLock`) to reject same-process concurrency before touching the
  filesystem, plus hardened `isDistillLockStale` to distinguish empty in-progress
  files (size=0, mtime < 1s) from garbage content.

### Added
- `forge agent-guide` — new command that prints a copy-pasteable CLAUDE.md /
  system prompt block with correct MCP tool call triggers.
- `forge help mcp` — expanded from a single-line summary to full per-tool docs
  with `When`, `Returns`, and `Params` for all 9 MCP tools.
- `--help` now includes an **Agent setup** section with a 5-step onboarding guide.

### Changed
- All 9 MCP tool descriptions rewritten to lead with a trigger condition
  ("Call at session start…", "Call when something is broken…") so agents know
  *when* to invoke each tool, not just what it returns.

## [0.4.14] - 2026-04-05

### Added
- Added persistent distillation health tracking in SQLite (`distillation_health`) with last run/success/failure timestamps, last error, next schedule, and failure counters.
- Added `forge health` command for direct CLI visibility into distillation status, failure streaks, and backlog alerts.
- Added MCP health tools: `get_distillation_health` and `get_alerts` for agent-readable failure/backlog monitoring.

### Changed
- Extended `forge status --json` to include a `distillation` object with run health metadata.
- Added `forge status --detailed` to print status plus health summary in one command.

### Fixed
- Distillation failures are now observable without manual log tailing; daemon loop records success/failure state every cycle.

## [0.4.13] - 2026-04-05

### Added
- Added configurable distillation controls: `forge config --timeout`, `--retries`, and `--interval`, plus interactive setup and provider/model selection prompts.
- Added machine-readable output flags for automation: `forge status --json`, `forge search ... --json`, and `forge config --show --json`.
- Added `forge help mcp` command to list MCP tools and intended usage.

### Changed
- Set Anthropic default model to `claude-haiku-4-5-20251001`.
- Promoted `forgememo` as the default provider and added `forge` alias compatibility for existing config.
- Expanded status output to include provider, model, database path, and relative last-distilled time.

### Fixed
- Added Ollama retry/backoff handling and clearer distillation diagnostics with actionable remediation steps.
- Updated Windows CI integration checks to parse `status --json` for stable assertions.
- Documented provider defaults and `~/.forge/config` format in README.

## [0.4.12] - 2026-04-05

### Fixed
- Updated release installers to install `forgememo` directly without npm as the primary command and keep `forge` as a compatibility alias.
- Updated Quick Install and usage docs to standardize on no-npm installation and `forgememo` command examples.

## [0.4.11] - 2026-04-05

### Added
- Added comprehensive `internal/service` unit tests covering launchd/systemd/Windows routing, status checks, and Windows scheduled-task fallback behavior.
- Added focused CLI service command tests for install/uninstall/start/stop success and exit-on-error paths.

### Fixed
- Added a CI coverage gate enforcing `internal/service` coverage at or above 65% to prevent regression to untested service lifecycle code.
- Aligned repo and npm package versioning to `0.4.11` so release artifacts stay consistent.

## [0.4.10] - 2026-04-04

### Fixed
- Switched GitHub Actions workflows to Node 24-capable action versions, replaced the release action with the GitHub CLI, and aligned the release workflow toolchain with `go.mod` so tag releases run with the required Go version.

## [0.4.8] - 2026-04-04

### Fixed
- Recut the npm release after the `v0.4.7` tag was created from the pre-bump commit, ensuring the published package version matches the Git tag.

## [0.4.7] - 2026-04-04

### Fixed
- Forge config path resolution now honors `HOME` before falling back to the user profile, which keeps CI and temp-home test runs isolated on Windows and other platforms.

## [0.4.6] - 2026-04-04

### Added
- Added `make downloads-report` plus `scripts/download-report.sh` to compare npm download totals with GitHub release archive downloads by version and platform.

### Fixed
- Hardened daemon startup and lifecycle handling, including Linux CI preflight coverage and clearer startup recovery paths.
- Improved Windows path handling and refused-connection recovery so lifecycle commands and distillation behave more reliably across platforms.

## [0.4.5] - 2026-04-03

### Fixed
- Codex installs now register `PostToolUse` hooks and include explicit verification and repair commands so setup guidance uses exact commands instead of guessing installation state.
- Startup recall now persists `UserPromptSubmit`, scopes recall to the current project, and injects a compact summary built from recent project summaries and principles.
- Project-scoped recall remains compatible with older records saved under absolute-path project IDs.

## [0.4.4] - 2026-04-03

### Fixed
- Windows npm launcher now runs `forgememo start` in a detached child so the daemon stays alive after successful startup instead of exiting immediately through the wrapper process tree.

## [0.3.0] - 2025-04-03

### Added
- **Credit system** - New `forge login` command for paid distillation
- **Payment service** - Stripe + Supabase integration for credits
- **Config command** - `forge config` to configure inference providers
- **Provider priority** - Forge credits > OpenAI/Anthropic > Ollama fallback
- **Auto-open checkout** - Browser opens Stripe automatically
- **Signup flow** - `forge login --signup` opens registration page

### Changed
- Default provider is now Forge credits (if logged in) → Ollama fallback
- Pricing: $5 for 100 credits, 5 free credits for new users

### Fixed
- FTS5 indexing verified working
- Stress tests verified passing
- All features from roadmap implemented
