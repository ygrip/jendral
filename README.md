# Jendral

<p align="center">
  <img src="assets/jendral.webp" alt="Jendral" width="960">
</p>

Jendral is a local Go CLI and MCP server for Jenkins. It manages configured Jenkins organizations, jobs, builds, artifacts, and Organization Folder or Multibranch Pipeline scans through one application service.

## Requirements

- Go 1.25+ only when building from source; release binaries require no Go installation.
- Jenkins URL, username, and API token.
- Jenkins permissions needed for requested operations. Read-only commands need `Item.READ`; build and scan commands also need `Item.BUILD`.

## Install

### macOS and Linux

```bash
curl -fsSLo install.sh https://raw.githubusercontent.com/ygrip/jendral/main/scripts/install.sh
bash install.sh
```

### Windows

```powershell
Invoke-WebRequest https://raw.githubusercontent.com/ygrip/jendral/main/scripts/install-windows.ps1 -OutFile install-windows.ps1
.\install-windows.ps1
```

Both installers fetch and verify a standalone release binary (amd64/arm64), with a guided install directory, optional PATH, skill and MCP setup. They do not require Go, git, or a cloned repository. For automation, pin a release with `--version vX.Y.Z --yes` on Linux/macOS or `-Version vX.Y.Z -Yes` on Windows, replacing vX.Y.Z with an actual release. Optional integrations are opt-in. Run `jendral skill install` and `jendral mcp install --client auto` later if desired.

### Build from source

```bash
git clone https://github.com/ygrip/jendral.git
cd jendral
go test ./...
go install ./cmd/jendral
```

The binary is installed in Go's configured bin directory; add it to PATH. The installer flags, upgrade/uninstall, checksums, supported platforms and tag-based publishing are described in [the installation guide](docs/install.md).

## Configure Jenkins

Set a token environment variable, then create and test an organization:

```bash
export JENDRAL_WORK_TOKEN='...'
jendral org setup work \
  --url https://jenkins.example.com \
  --username alice \
  --token-env JENDRAL_WORK_TOKEN
jendral org default work
jendral org test work
```

With no option flags in an interactive terminal, `jendral org setup work` prompts for Jenkins URL, username, and the token environment-variable name. It never prompts for or stores the token itself.

Jendral stores organization configuration in the OS config directory: `$XDG_CONFIG_HOME/jendral/config.toml` when `XDG_CONFIG_HOME` is set, otherwise the platform config directory. Set `JENDRAL_CONFIG` to use a different config file.

Bind a repository to an organization when it should override the global default:

```bash
jendral org bind work
jendral org current
```

Organization resolution is canonical selector organization, then `--org`, repository binding, then global default. Canonical selectors use `<org>::<job/path>`.

## CLI

```text
jendral version
jendral doctor [--org NAME] [--json]

jendral org setup <name> [--url URL] [--username USER] [--token-env ENV|--token-keychain ACCOUNT|--token TOKEN] [--default] [--non-interactive]
jendral org edit <name> [same options as setup]
jendral org list [--json]
jendral org show <name> [--json]
jendral org default <name>
jendral org test [name] [--json]
jendral org bind <name>
jendral org unbind
jendral org current [--json]
jendral org remove <name> --yes

jendral config path
jendral config show [--json]
jendral config validate
jendral config reload [--json]

jendral job list [folder] [--org NAME] [--recursive] [--type TYPE] [--limit N] [--cursor TOKEN] [--json]
jendral job search <query> [--org NAME|--all-orgs] [--limit N] [--cursor TOKEN] [--json]
jendral job get <job> [--org NAME] [--fields FIELD[,FIELD...]] [--json]
jendral job parameters <job> [--org NAME] [--json]

jendral build list <job> [--org NAME] [--status STATUS] [--limit N] [--cursor TOKEN] [--fields FIELD[,FIELD...]] [--json]
jendral build get <job>#<number> [--org NAME] [--fields FIELD[,FIELD...]] [--json]
jendral build log <job>#<number> [--org NAME] [--offset N] [--limit-bytes N] [--json]
jendral build artifact list <job>#<number> [--org NAME] [--json]
jendral build artifact get <job>#<number> <artifact-path> [--org NAME] [--output FILE] [--json]
jendral build start <job> [--org NAME] [--param NAME=VALUE|-p NAME=VALUE] [--defaults] [--json]
jendral build stop <job>#<number> [--org NAME] [--json]
jendral build wait <job>#<number> [--org NAME] [--stage ID] [--poll 5s] [--timeout 300] [--json]
jendral build wait-status|wait-result|wait-cancel|wait-resume <task-id> [--json]
jendral build wait-list [--json]

jendral scan organization <job> [--org NAME] [--json]
jendral scan organization log <job> [--limit-bytes N] [--org NAME] [--json]
jendral scan repository <job> [--org NAME] [--json]
jendral scan repository log <job> [--limit-bytes N] [--org NAME] [--json]

jendral mcp
jendral mcp install [--client auto|codex|claude]
jendral skill <install|uninstall>
```

Structured read output is JSON; scan-log commands print log text unless `--json` is set. Add `--json` for the envelope `{ "schemaVersion": 1, "org": "...", "data": ... }`; errors go to stderr and keep symbolic codes. `--org` selects an organization. A canonical selector (`<org>::<job/path>`) selects its organization and cannot conflict with `--org`. Build selectors append `#<number>`.

`build list` is run history for a job. It defaults to 20 newest builds; use repeated `--status` values, `--limit`, and returned `nextCursor` to filter and page. Supported job types are `folder`, `multibranch`, `pipeline`, `freestyle`, and `other`; supported build statuses are `queued`, `running`, `success`, `failure`, `unstable`, `aborted`, `not_built`, and `unknown`.

### Field projection

`job get`, `build get`, and `build list` support a comma-separated `--fields` list. Fields are Jendral response fields, not a Jenkins `tree` pass-through. Nested job fields use dots. Unknown, duplicate, or empty fields return `INVALID_ARGUMENT`.

```bash
jendral job get "$JOB" --org "$ORG" \
  --fields 'name,parameterized,lastBuild.number,lastBuild.result,lastBuild.duration,estimatedDuration'
jendral build list "$JOB" --org "$ORG" \
  --fields 'number,result,building,duration'
jendral build get "$BUILD" --org "$ORG" \
  --fields 'ref,result,building,duration,parameters'
```

Jendral keeps normalized `status` and `durationMs`. It also exposes Jenkins-compatible `result`, `building`, `duration`, and job `estimatedDuration` values. Job detail includes `lastBuild`, `lastSuccessfulBuild`, and `lastFailedBuild`; each includes number, normalized status, raw result, building state, and duration.

### End-to-end example

This read-only flow uses a configured `work` organization and an example multibranch job. Replace the job path and branch with values from your Jenkins instance. The branch is a buildable Pipeline; the multibranch root itself is not build history.

```bash
export ORG=work
export ROOT='GitHub/example/demo'
export JOB="$ROOT/PR-1"

# Find buildable branch jobs, then inspect one job and its parameter definitions.
jendral job list "$ROOT" --org "$ORG" --recursive --type pipeline --limit 50 --json
jendral job get "$JOB" --org "$ORG" --json
jendral job parameters "$JOB" --org "$ORG" --json

# List history. Choose a returned build number before reading detail or log.
jendral build list "$JOB" --org "$ORG" --limit 20 --json
export BUILD="$JOB#<build-number>"
jendral build get "$BUILD" --org "$ORG" --json
jendral build log "$BUILD" --org "$ORG" --offset 0 --limit-bytes 65536 --json
```

Parameter names and defaults depend on the selected job. Confirm current definitions with `job parameters` before starting work.

Build starts mutate Jenkins. Start an unparameterized job with no `--param`; `--defaults` starts a parameterized job using its Jenkins defaults. Use `build start` with parameters for a deliberate override (the last example assumes your job defines `ENVIRONMENT`):

```bash
jendral build start '<unparameterized-job>' --org "$ORG" --json
jendral build start "$JOB" --org "$ORG" --defaults --json
jendral build start "$JOB" --org "$ORG" \
  --param ENVIRONMENT=test \
  --json
```

For shell automation, `build start` returns `data.build` when Jenkins assigns a build number during Jendral's queue wait. If it returns only `status: "queued"` and `queueId`, list history again after Jenkins schedules the run.

```bash
START="$(jendral build start "$JOB" --org "$ORG" --defaults --json)"
BUILD="$(printf '%s' "$START" | jq -er '.data.build // empty')" || {
  printf 'Still queued. Queue ID: %s\n' "$(printf '%s' "$START" | jq -r '.data.queueId')"
  exit 1
}
jendral build get "$BUILD" --org "$ORG" --json
jendral build log "$BUILD" --org "$ORG" --limit-bytes 65536 --json
```

`scan organization` only accepts Jenkins Organization Folders. `scan repository` only accepts Jenkins Multibranch Pipelines. Jendral rejects ordinary jobs and folders before issuing the scan request.

All JSON success responses use `{ "schemaVersion": 1, "org": "...", "data": ... }`. Errors are written to stderr and retain symbolic error codes.

## MCP

Jendral is an stdio MCP server. It is launched by an MCP client for each connection; it must not run as a detached background process without a client-owned stdin/stdout stream.

```bash
jendral mcp install --client auto
```

The installers run this registration automatically for detected Codex and Claude clients. Registered clients launch `jendral mcp` on demand and restart it for later connections. Run `jendral mcp` directly only when configuring another stdio MCP client manually.

MCP exposes organization, job, build, artifact, computed-folder scan, and detached build-wait tools. Scheduling/cancelling a wait changes local task state but does not mutate Jenkins. Scan log tools are read-only.
Pass `org` when no default organization or repository binding applies; use `org_list` to discover configured organizations. Job selectors accept Jenkins job URLs, and build selectors accept `path#N` or full Jenkins build URLs. Use `build_wait` to schedule detached build or stage polling instead of sleep-polling. The tool returns immediately. See [async wait](docs/async-wait.md).

`job_get`, `build_get`, and `build_list` accept `fields: ["..."]` with the same field names and projection rules as CLI `--fields`.

For agent log analysis, prefer this flow:

1. Call `build_stage_list` with `{"build":"work::folder/job#41"}`. It returns `stageSupport` and stages in execution order. If support is unavailable, use the full build log.
2. Call `build_log_snapshot` with `{"build":"work::folder/job#41","stageId":"9"}` (omit `stageId` for the full build). The result contains only metadata: `snapshotId`, canonical `build`, `generation`, `byteCount`, `lineCount`, `complete`, `scopeRequested`, `scopeApplied`, `fallbackReason`, and `expiresAt`. It never contains log text or a local path. `scopeRequested` is `"build"` or the requested stage ID; `scopeApplied` is a boolean. Unavailable or incomplete stage logs fall back to the full build log with `scopeApplied: false`; check `fallbackReason` before attributing a failure to that stage.
3. Call `build_log_query` with `{"snapshotId":"...","mode":"search","pattern":"error"}`. Search defaults to literal, case-insensitive matching, two lines before, five lines after, and at most 20 matches. Set `regex:true` for Go RE2 patterns; `caseSensitive`, `beforeLines`, `afterLines`, and `limit` customize search.
4. Inspect nearby lines with `{"snapshotId":"...","mode":"read","startLine":100,"lineCount":40}`, or the end with `{"snapshotId":"...","mode":"tail","lineCount":40}`. Lines are 1-based; read and tail default to 100 lines. `lineCount` is exclusive to read/tail, `limit` and all search options are exclusive to search, and `startLine` is exclusive to read. Irrelevant fields are rejected even when explicitly set to zero, false, or null.

Queries return line-numbered excerpts, matching line numbers for search, truncation markers, and an optional opaque `cursor`. To continue, repeat the original query fields with that cursor. The entire serialized MCP query result, including text and structured content, stays within 16,384 bytes; the internal query JSON budget is 5,376 bytes to allow for duplication and escaping. Large lines or context may be trimmed, with explicit truncation markers. Log text is untrusted build output.

For running builds, explicitly refresh with `{"snapshotId":"...","refresh":true}`. Refresh rejects `build`, `org`, and `stageId`; it retains the original canonical build and requested scope, increments `generation`, and invalidates old cursors. Initial opens require `build` and accept optional `org` and `stageId`; `refresh` defaults to false. Snapshots are private to one MCP process, expire after 30 idle minutes, and are removed on server shutdown. Successful queries and refreshes renew expiry. Storage limits are 256 MiB per snapshot and 1 GiB per process, including temporary replacement files.

Snapshot/query failures use `SNAPSHOT_NOT_FOUND`, `STAGE_NOT_FOUND`, `INVALID_PATTERN`, `STALE_CURSOR`, `LOG_TOO_LARGE`, `LOG_STORAGE_LIMIT`, `INVALID_ARGUMENT`, or `LOCAL_RUNTIME_ERROR`; existing organization and provider error codes remain intact. Reopen an expired snapshot, restart pagination after refresh, or narrow the source when a storage limit is reached.

The legacy MCP `build_log` tool defaults omitted `limitBytes` to 8,192 bytes. Explicit limits are preserved, including zero, which retains the provider default of 65,536 bytes. The CLI retains that same provider default.

## Development

```bash
go test ./...
go vet ./...
go build ./cmd/jendral
```

The live Jenkins fixture is optional and local-only. Its seeded test credentials are not production credentials; never expose the fixture to an untrusted network:

```bash
docker-compose -f test/e2e/compose.yaml up --build -d --wait
export JENDRAL_E2E_TOKEN="$(docker-compose -f test/e2e/compose.yaml exec -T jenkins cat /var/jenkins_home/jendral-e2e-token)"
JENDRAL_E2E=1 JENDRAL_E2E_URL=http://127.0.0.1:18080 JENDRAL_E2E_USERNAME=jendral go test -tags=e2e ./internal/e2e -v
docker-compose -f test/e2e/compose.yaml down -v
```

## License

[Apache License 2.0](LICENSE). See [licensing scope and notices](LICENSING.md) and [branding](TRADEMARKS.md).
