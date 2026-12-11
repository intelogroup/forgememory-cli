# Distiller v2: spec (draft)

Status: draft, not implemented. Scope of v1: layers 1 to 3 below. Layers 4 and 5 are deferred.

## Problem

The daemon distiller reads one batch of up to 300 events of one session and nothing else. It has no memory of earlier batches, earlier sessions or existing principles (`SetSessionContext` is called only by `forge consolidate`). It labels outcome from one batch, so it sees "failed" or "worked" but not intent, and it cannot tell that a later event overturned an earlier result. Long sessions are now split into batches (PR 62), which makes the loss of continuity visible.

## Principles of the design

1. Evidence before interpretation. Outcome signals are extracted by code, with no model call. The model interprets signals and never invents an outcome.
2. Every claim cites event IDs. A claim without a citation is dropped.
3. State advances only on success. A failed batch leaves the state unchanged.
4. Nothing is overwritten. Changes to a principle create a new version and link it to the old one.
5. Unconfirmed lessons are not injected into agent prompts.

## Layer 2: signal extractor (build first)

Pure Go, no LLM, deterministic, unit-tested on fixtures. Input: the events of one session in order. Output: a list of signals, each with `kind`, `ts`, `event_ids`, `detail`.

| Signal kind | Source | Notes |
|---|---|---|
| `error_first_seen` | `failure_signatures.first_seen_ts` | existing table, 7.5k rows |
| `error_resolved` | `failure_signatures.resolved_ts` | existing, 1.5k resolved |
| `error_repeated` | `failure_signatures.repeat_count > 1` | same fingerprint came back |
| `commit` | `session_commits` | 323 rows |
| `revert` | commit subject starts with `Revert`, or a Bash call running `git revert` / `git reset --hard` / `git checkout --` | |
| `test_pass`, `test_fail` | PostToolUse Bash stdout | parse `ok`/`FAIL`/`PASS`, `passed`/`failed` counts; no structured exit code exists |
| `user_correction` | UserPromptSubmit text | patterns such as "no", "not what I asked", "still", "wrong", "stop", "undo"; needs a labeled sample to tune |
| `user_acceptance` | UserPromptSubmit text | "yes", "agree", "good", "ship it", "pmd" |
| `interrupt` | PostToolUse `is_interrupt` | field exists in the payload |
| `session_end` | SessionEnd event | 867 such events, versus 10k Stop events |

Known limits: PostToolUse payloads carry no exit code in most rows, so test results depend on stdout text. Payloads over the capture limit are truncated (`[TRUNCATED]` marker), so a signal near a truncated output is marked `partial`. `user_correction` is a heuristic and will have false positives; measure it before trusting it.

Storage: a new table `session_signals` (id, session_id, project_id, kind, ts, event_ids JSON, detail, extractor_version). Re-runnable: signals for a session are replaced as a set when the extractor version changes.

## Layer 1: rolling session state

Replaces independent batch summaries for the daemon path.

Table `session_state`: one row per (session_id, batch_seq).
- `state_json`: goal, goal_history, attempts, decisions, open_threads, status (`in_progress`, `done`, `abandoned`), each item with `evidence` event IDs.
- `batch_first_event`, `batch_last_event`, `signals_used`, `model`, `extractor_version`.

Rules:
- Batches of a session are processed strictly in order. Batch N reads the latest committed `session_state` row for the session, the Layer 2 signals inside batch N's window, and the batch events.
- Output is validated: valid JSON, every item cites event IDs that exist in this session, a goal change cites at least one event. Invalid output counts as a failed batch.
- A failed batch writes nothing and the batch stays queued, as in PR 62.
- A session resumed days later starts from its last committed state. A new `UserPromptSubmit` that does not match the old goal is recorded as a goal change with evidence, not merged silently.
- Compatibility: each committed state also writes a row to `session_summaries` (request, investigation, learnings, next_steps derived from the state) so cross-session synthesis and MCP `get_session_summaries` keep working. `session_state` is the source of truth; `session_summaries` becomes a derived view for those readers.
- Prompt size: state JSON capped (about 4k tokens); oldest resolved attempts are folded into one line each when the cap is hit.

## Layer 3: principle extraction against known memory

When a session reaches a terminal point (`SessionEnd`, or a quiet window with no open threads), extract principles from the final state, not from raw batches.

1. Retrieve candidates: embed the draft principle text, take the top 8 existing principles of the same project (plus global scope) from the `embeddings` table (`source_kind = 'principle'`; 1,777 of 2,676 principles are embedded today, so embed the rest first).
2. The model returns one operation per candidate principle: `ADD`, `REINFORCE`, `REFINE`, `CONTRADICT`, `NOOP`, with a reason and evidence event IDs.
3. Apply:
   - `ADD`: new principle with `status = 'provisional'`.
   - `REINFORCE`: bump the existing principle's evidence list; no text change.
   - `REFINE`: new row, old row gets `superseded_by` and `valid_until`; a `memory_edges` row links them.
   - `CONTRADICT`: new row plus a `memory_edges` row of relation `contradicts`; the old row is not expired until the new one is confirmed.
   - `NOOP`: nothing.
   - Every operation writes one `memory_ops` row (before/after JSON, reason, model, batch id).
4. Confirmation: a provisional principle becomes active when the signals support it (an `error_resolved`, `commit` or `test_pass` after the attempt, with no later `revert` or `user_correction` of that attempt). It becomes `refuted` if a revert or correction follows. Principles still provisional after 14 days are expired, not promoted.
5. Injection: `GetRelevantPrinciples` and `InjectPrinciplesForPrompt` must exclude `provisional` and `refuted` rows. Add a test that fails if they return one.

Existing 2,676 principles are treated as confirmed. No backfill in v1.

## Deferred

- Layer 4, intent hierarchy across sessions: v1 only stores `goal_id` and `session_id` links in `session_state`. No new synthesis pass.
- Layer 5, feedback from injected principles to session outcome: confounded, because principles are injected into almost every prompt. Revisit only with an A/B design.

## Evaluation (before any rollout)

Ground truth first, then compare.
1. Pick about 30 sessions across projects (long, short, failed, resumed). A human labels each: goal, final outcome, and the lessons worth keeping. The labeler does not see either distiller's output. Labeled data stays out of git (private path, listed in `.gitignore`).
2. Replay on a copy of the DB, never the live one. Same model, temperature 0, for the old and the new distiller. Estimate token cost before running and get approval.
3. Metrics:
   - outcome label accuracy against the human label;
   - principle precision: share of emitted principles a human rates correct, specific and useful;
   - lesson recall: share of the human's lessons that the distiller found;
   - contradictions caught: seeded cases where a later event overturns an earlier result;
   - duplicate and conflict rate, reported but not used as a quality measure.
4. Ship only if outcome accuracy and precision improve and recall does not drop.

## Build order

1. Layer 2 extractor, `session_signals` table, fixtures and tests. Output a report on a DB copy: signal counts per kind, and a sample for human review of `user_correction`.
2. Evaluation set: label 30 sessions.
3. Layer 1 `session_state` behind a flag (`FORGE_DISTILLER=v2`), daemon path only, replay on the DB copy.
4. Embed the 898 unembedded principles. Layer 3 with versioning and the injection filter.
5. Compare with the metrics above. Decide on rollout.

## Open decisions

- Where the 30 labeled sessions are stored, and who labels them.
- Model and cost budget for the replay.
- The quiet window and terminal point for Layer 3 (suggest reusing the 30-minute session quiet window).
- Whether `session_state` rows are pruned, and when.
