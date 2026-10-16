<!-- Managed by Jendral. Re-run `jendral skill install` to refresh. -->

# Builds: find, scan, start, wait

Pass `org` when known; otherwise use a canonical selector, Jenkins URL, repository binding, or configured default (see [orgs and setup](orgs-setup.md) if unknown).

## Find a job
`job_search {query: "<repo name>", org}` and take `path` from the matching row. Use `allOrgs: true` only when the org truly cannot be known. `limit` and `cursor` page results. `job_list {org, folder, recursive, type, limit, cursor}` browses a folder; `folder` accepts a job path or Jenkins job URL. Prefer search when you know a name.

GitHub multibranch jobs look like `GitHub/<owner>/<repo>/PR-<n>` or `.../<branch>`.

## New PR: job missing
The PR job does not exist until Jenkins scans the repository:
1. `scan_repository {job: "<repo job path, without /PR-n>", org}` (a mutation; needs user intent).
2. `job_get {job: ".../PR-<n>", org}`. If it is not there yet, `scan_repository_log {job, org, limitBytes}` shows scan progress or errors; retry `job_get` once afterwards.
3. Start it as below.

`scan_organization {job, org}` / `scan_organization_log` apply to an Organization Folder; use them only when a whole repository is missing.

## Start a build (mutation; needs user intent)
1. `job_get {job, org, fields: ["parameterized","buildable","disabled"]}` (`fields` is optional).
2. `parameterized: false` (typical first PR build) → `build_start {job, org}` with NO `parameters`.
3. `parameterized: true` → `job_parameters {job, org}` first; pass only the keys needed in `build_start {job, org, parameters: {NAME: value}}` (for example `RELEASE_TYPE`). Use `choices` and `defaultValue` from the definition; never invent keys.
4. The result identifies the queued or started build; use `build_get {build, org}` for its number once it is known.

`build_stop {build, org}` aborts a build; only on explicit request.

## History
`build_list {job, org, status: ["failure"], limit: 5, fields}` returns the newest builds first; `status` values: `queued`, `running`, `success`, `failure`, `unstable`, `aborted`, `not_built`, `unknown`. Page with `cursor`. `build_get {build, org, fields}` gives one build.

## Wait for a result
`build_wait {build, org, timeoutSeconds}` blocks server-side (default 300, max 1800) and returns the build detail with `reason` (`build_finished`, `stage_finished`, `timeout`), `timedOut` and `waitedSeconds`.
- Add `stageId` to stop at one stage (get ids from `build_stage_list`). `STAGE_STATUS_UNAVAILABLE` means stage status is not available for the build; wait without `stageId`.
- On `timedOut: true`, the build is still running: call `build_wait` again, never `sleep`.
- When finished, read `status`/`result`. If it failed, continue in [failures](failures.md).
