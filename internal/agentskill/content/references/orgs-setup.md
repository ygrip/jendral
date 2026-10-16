<!-- Managed by Jendral. Re-run `jendral skill install` to refresh. -->

# Orgs and setup

Pass `org` explicitly when known. A canonical selector or matching Jenkins URL can select the organization; otherwise resolution uses `org`, repository binding, then the configured default.

## Organization selection

Call `org_list` once (names, URLs) or `org_get {name}` when the organization is unknown; never guess. Choose by URL or name and say which organization you used. Names such as `work` and `qa` are examples, not built-in mappings.

## ORG_REQUIRED
The error reads `pass org; configured Jenkins organizations: <name>=<url>, ...` and lists the configured orgs. Pick the matching one from that list and retry the same call with `org`. Do NOT call `org_list` again. If none of the listed orgs fits, the org is not configured: tell the user and use the CLI below.

A Jenkins job or build URL can be used as the selector; it selects its org. Pass `org` anyway when it is known.

## CLI: configuration only
Use the `jendral` CLI only to configure orgs or when the MCP tools lack an operation; read-only checks belong to the tools.
- Token in an env var, then: `jendral org setup <name> --url <url> --username <user> --token-env <variable>`
- Verify: `jendral org test <name>` and `jendral doctor --org <name>`
- Inspect: `jendral org list`, `jendral org show <name>`, `jendral config show`
- After config edits a running MCP server picks them up with `jendral config reload`.

Never print or log the token. If credentials fail (authentication or permission errors), report it to the user rather than retrying.

## Do not
- Never start `jendral mcp` as a detached/background process; the MCP client owns its stdio. `jendral mcp install --client auto` only registers it with Codex and Claude.
- Never fall back to raw Jenkins REST or curl.
