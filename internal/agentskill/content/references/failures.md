<!-- Managed by Jendral. Re-run `jendral skill install` to refresh. -->

# Failures: stages, logs, artifacts

Triage order: `build_stage_list` → `build_log_snapshot` → `build_log_query`. Do not use `build_log` to read a large log; it returns one raw chunk (default 8192 bytes, `offset`, `limitBytes`).

## 1. Stages
`build_stage_list {build, org}` → `{stageSupport, stages}` in execution order. Note the `id` of the failed stage. `stageSupport: false` means no stage discovery; snapshot the whole build instead.

## 2. Snapshot (metadata only, no log text)
`build_log_snapshot {build, org, stageId}` (omit `stageId` for the whole build) → `snapshotId`, `byteCount`, `lineCount`, `complete`, `scopeRequested`, `scopeApplied`, `fallbackReason`, `expiresAt`.

Check `scopeApplied` and `fallbackReason` before blaming a stage. `scopeRequested` is a string (`"build"` or a stage ID); `scopeApplied` is a boolean. When a requested stage returns `scopeApplied: false`, its log was unavailable or incomplete and you got the whole build log, so the failure may belong elsewhere.

Snapshots expire after 30 idle minutes or when the server stops (`SNAPSHOT_NOT_FOUND`: open a new one).

**Running build:** refresh, do not reopen: `build_log_snapshot {snapshotId, refresh: true}`. Refresh accepts only `snapshotId` and `refresh`; do NOT pass `build`, `org` or `stageId`. It bumps `generation` and invalidates cursors.

## 3. Query
All take `snapshotId` and `mode`:
- Search: `{mode: "search", pattern: "error", regex, caseSensitive, beforeLines, afterLines, limit}`. Defaults: literal, case-insensitive, 2 lines before, 5 after, 20 matches. Start with narrow patterns (`Exception`, `FAILED`, `ERROR:`, exit code, a test name), not `error` alone on noisy logs.
- Read: `{mode: "read", startLine: 100, lineCount: 40}` (`startLine` required, 1-based) to see the context around a match line.
- Tail: `{mode: "tail", lineCount: 40}` for the end of the log.
- More results: repeat the exact same query with `cursor` from the previous result. After a refresh, restart without a cursor (`STALE_CURSOR`).

Do not send fields that belong to another mode (search fields on read/tail; `startLine` on tail/search; `lineCount` on search); they are rejected even when empty. A result is capped near 16 KB; narrow rather than re-request.

Other errors: `STAGE_NOT_FOUND` (re-list stages), `INVALID_PATTERN` (fix the regex), `LOG_TOO_LARGE` / `LOG_STORAGE_LIMIT` (use a stage-scoped snapshot).

## Report
Give the failing stage, the first meaningful error line with its line number, and a likely cause. Say so when the requested stage fell back to the full build log.

## Artifacts
`artifact_list {build, org}` → paths. `artifact_get {build, path, org}` returns text inline when small (≤64 KiB); otherwise a `ci-artifact://` resource to read through MCP resources. Only fetch the artifact you need.
