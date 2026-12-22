# Detached Jenkins waits

```sh
jendral build wait 'work::folder/job#42' --poll 1s --timeout 900 --json
jendral build wait-status TASK_ID --json
jendral build wait-result TASK_ID --json
jendral build wait-list --json
jendral build wait-cancel TASK_ID
jendral build wait-resume TASK_ID
```

The command exits immediately after scheduling a detached executable. MCP equivalent: `build_wait` with `{"build":"work::folder/job#42","poll":"5s","timeoutSeconds":900}`. Optional `stageId` waits for that exact stage instead of the entire build. Use `build_wait_status`, `build_wait_result`, `build_wait_list`, `build_wait_cancel`, or `build_wait_resume`. Legacy MCP callers can opt into blocking with `sync:true`.

A scheduled receipt is **not** a successful Jenkins build. Terminal receipts indicate finished, timeout, cancellation, or error. Check status/result or stageStatus independently. Cancellation stops monitoring, not the Jenkins build.

Intervals are 1–60 seconds, default 5 seconds. Timeout is 1–1800 seconds (default 300), counting from first scheduling. Three consecutive provider failures stop polling; transient errors back off. Identical active waits with the same target/settings coalesce, limiting to 16 active tasks and 1024 local records. Records live in the platform config directory under `jendral/wait` (override `JENDRAL_WAIT_DIR` with a private directory). Exact selector and organization configuration are pinned. No Jenkins tokens, parameters, logs or stage error text are stored in results. The detached process inherits credentials via the existing provider configuration; it never contacts another organization if config changes.

A worker survives the CLI or MCP caller exiting. OS file locks prevent concurrent workers for one ID; if the machine or worker stops, run wait-resume with the same ID; the original deadline is not extended. Cancel or retry completion notification using the same ID. There is no autonomous boot service. Retire old records offline after confirming all associated workers have stopped. On Windows use a user-private config directory with appropriate ACL.

## Harness completion hook

A connected MCP client that enables logging (`logging/setLevel` at `info` or more verbose) receives a best-effort `notifications/message` from `jendral.wait` containing the compact terminal receipt, on the original scheduling connection. This reads local receipts only, not Jenkins. Clients decide whether to surface that event to their agents. Generic stdio MCP does not guarantee wake of a detached harness or a disconnected session. The terminal receipt survives in the local inbox. For automatic delivery, configure Jendral's process environment with:

- `JENDRAL_WAIT_NOTIFY`: absolute path to a trusted local executable receiver
- `JENDRAL_WAIT_TARGET`: exact receiving harness session or inbox identifier supplied by the operator

These are operator environment settings, not tool-call fields. The detached worker starts the configured executable directly (no shell expansion) with the target as its only argument and a compact JSON completion event on stdin: `event: "jendral.wait.completed"`, task ID, canonical build, stage and result. The receiver should enqueue the event to that exact harness/session, deduplicate by task ID, and exit zero only after durable acceptance. No Jenkins environment is forwarded to the receiver. Use an executable with absolute dependency paths. Keep the receiver and task storage owner-controlled.

Delivery retries three times with bounded timeout/backoff. Success is durably marked acknowledged; a receiver may receive a duplicate if the worker dies after acceptance but before recording the ACK. If all attempts fail, `delivery: "retryable"` remains in the inbox; wait-resume retries the same ID. Without a hook, delivery is `inbox`. Native wake depends on the chosen receiver/harness, not on MCP transport; no adapter-specific wake is implied.

### Local verification

Use the local fixture (Python 3, no external network/Jenkins credentials), which holds the first Jenkins response until the start command has returned and verifies the exact task result and completion hook after the CLI exits and an MCP stdio connection closes.

```sh
go build -o /tmp/jendral ./cmd/jendral
python3 test/e2e/async_wait.py /tmp/jendral
```
