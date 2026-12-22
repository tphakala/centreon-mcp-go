# centreon-mcp-go

An MCP (Model Context Protocol) server for Centreon monitoring, written in Go.

Exposes 108 tools covering real-time monitoring, host and service configuration, downtime and acknowledgement management, infrastructure, users, and notifications. Integrates with any MCP-compatible AI client such as Claude Code or Claude Desktop.

## Features

- **108 tools** across 11 categories: monitoring, operations, downtimes, acknowledgements, host config, service config, infrastructure, users, notifications, platform status, and connection testing
- **Three transport modes**: stdio (default), HTTP (streamable), and HTTP gateway mode
- **Structured JSON logging** via `log/slog` with configurable levels
- **Gateway mode with token cache**: per-client Centreon credentials via HTTP headers, with an LRU token cache (50-minute TTL, bounded size) to avoid repeated logins
- **Self-signed certificate support**: opt-in via `CENTREON_ALLOW_SELF_SIGNED`
- **Cross-host redirect protection**: the Centreon session token (`X-AUTH-TOKEN`) is never forwarded across an HTTP redirect to a different host, preventing credential leakage (CWE-522)

## Requirements

- Go 1.27 or later
- A Centreon instance with REST API v2 access
- API credentials (username/password or API token)

## Installation

### go install

```bash
go install github.com/tphakala/centreon-mcp-go/v2@latest
```

### Build from source

```bash
git clone https://github.com/tphakala/centreon-mcp-go
cd centreon-mcp-go
go build -o centreon-mcp-go .
```

### Container (Podman / Docker)

```bash
# Build the image (or: task image:build)
podman build -t centreon-mcp .

# Run in HTTP mode
podman run -d \
  -e CENTREON_HOST=https://centreon.example.com \
  -e CENTREON_USERNAME=apiuser \
  -e CENTREON_PASSWORD=secret \
  -e MCP_TRANSPORT=http \
  -p 8080:8080 \
  centreon-mcp
```

## Configuration

All configuration is via environment variables.

| Variable                    | Required | Default     | Description                                                  |
|-----------------------------|----------|-------------|--------------------------------------------------------------|
| `CENTREON_HOST`             | Yes      | (none)      | Centreon server base URL (e.g. `https://centreon.example.com`) |
| `CENTREON_USERNAME`         | *        | (none)      | Username for session-based authentication                    |
| `CENTREON_PASSWORD`         | *        | (none)      | Password for session-based authentication                    |
| `CENTREON_PASSWORD_FILE`    | No       | (none)      | Read the password from this file; takes precedence over CENTREON_PASSWORD; one trailing newline is trimmed |
| `CENTREON_TOKEN`            | *        | (none)      | API token (alternative to username + password)               |
| `CENTREON_TOKEN_FILE`       | No       | (none)      | Read the API token from this file; takes precedence over CENTREON_TOKEN; one trailing newline is trimmed |
| `CENTREON_ALLOW_SELF_SIGNED`| No       | `false`     | Accept self-signed TLS certificates                          |
| `CENTREON_ALLOW_HTTP`       | No       | `false`     | Permit cleartext `http://` Centreon URLs. Off by default; `http` sends credentials unencrypted (CWE-319). |
| `MCP_TRANSPORT`             | No       | `stdio`     | Transport mode: `stdio` or `http`                            |
| `MCP_HTTP_PORT`             | No       | `8080`      | HTTP listen port (HTTP transport only)                       |
| `MCP_HTTP_HOST`             | No       | `0.0.0.0`   | HTTP listen address (HTTP transport only)                    |
| `MCP_SESSION_TIMEOUT`       | No       | `30m`       | Close an MCP session after this long without a POST request from its client, as a Go duration (`45m`, `2h`); `0` keeps idle sessions open. HTTP transport only. See [HTTP Transport Mode](#http-transport-mode). |
| `MCP_READ_ONLY`             | No       | `false`     | Offer only the tools that read from Centreon. The tools that write to Centreon are not listed, and a call to one fails with the MCP unknown-tool error. |
| `AUTH_MODE`                 | No       | `env`       | Authentication mode: `env` or `gateway`                      |
| `CENTREON_ALLOWED_HOSTS`    | No       | (none)      | Gateway mode only: comma-separated allowlist of accepted `X-Centreon-Host` values. Unset or empty means any host is accepted. Entries are validated in every mode. |
| `LOG_LEVEL`                 | No       | `info`      | Log level: `debug`, `info`, `warn`, or `error`               |

\* Either `CENTREON_TOKEN` (or `CENTREON_TOKEN_FILE`) or both `CENTREON_USERNAME` and `CENTREON_PASSWORD` (or `CENTREON_PASSWORD_FILE`) must be set. In `gateway` auth mode, credentials are supplied by each client via headers instead.

> **Note on redirects:** to protect the session token, the server never follows an HTTP redirect to a different host. Point `CENTREON_HOST` (and, in gateway mode, `X-Centreon-Host`) at the URL that serves the Centreon API directly. A host that redirects to a different hostname (for example an apex-to-`www` or a vanity-to-backend redirect) makes requests fail with `refusing cross-host redirect`; use the final resolved URL instead. Same-host redirects, including an `http` to `https` upgrade, are still followed, except that a request that started on `https` never follows a redirect to `http` (it fails with `refusing https downgrade redirect`), so the token is never sent in cleartext.

> **Note on transport security:** to keep credentials off the wire, the server rejects a cleartext `http://` `CENTREON_HOST` (except in gateway mode, where it is an unused placeholder), `CENTREON_ALLOWED_HOSTS` entry, or gateway `X-Centreon-Host` value (CWE-319); use `https://`. For a trusted LAN or loopback deployment you can opt back in with `CENTREON_ALLOW_HTTP=true`, but credentials then travel unencrypted. Upgrading an existing `http://` deployment requires setting this flag; every `CENTREON_ALLOWED_HOSTS` entry must include a scheme (`https://`, or `http://` with the flag set).

> **Note on host URLs:** a URL that names no hostname is rejected everywhere a host is validated, because it is a typo rather than a target. That covers `https:`, `https://`, the opaque `https:centreon.example.com`, a credential with no host such as `https://user:pass@`, and a port-only authority such as `https://:8443`. The port-only form is the one that could previously start: Go's dialer treats an empty hostname as localhost, so `http://:8080` with `CENTREON_ALLOW_HTTP=true`, or `https://:8443` with `CENTREON_ALLOW_SELF_SIGNED=true`, did work. Write the name out instead (`http://localhost:8080`); note this also changes the `Host` header from `:8080` to `localhost:8080`, which matters if a name-based reverse proxy sits in front of Centreon. A port outside 1-65535, such as `:0` or `:99999`, is rejected too.

> **Note on read-only mode:** set `MCP_READ_ONLY=true` to expose only the read tools: every tool whose description ends with `Writes to Centreon.` is left off the server, does not appear in `tools/list`, and a call to it fails with the MCP unknown-tool error, so nothing reaches Centreon. That set, which the tool annotations mark as non-read-only, covers every state-changing tool: acknowledgements, downtimes, comments, forced checks, submitted results, the create, update, and delete tools for hosts, services, host and service templates, users, time periods, and filters, the command tools that create, update, duplicate, and delete, and `centreon_poller_apply`/`centreon_poller_apply_all`. The server instructions in read-only mode describe only the read tools. This is the safe default to recommend for agent-driven or exploratory use, and it matters most in HTTP env-auth mode, where one shared pre-authenticated client otherwise backs the full write surface for anyone who can reach the port. `centreon_resource_submit` and `centreon_resource_check` are classified as destructive (they overwrite or force-refresh a resource's live status), so read-only mode hides them too and they carry a destructive annotation for clients that key their own guardrails off it.

> **Note on untrusted tool data:** read tools return free text that comes from the monitored systems and their operators (plugin and check output, host and service names and aliases, notes, acknowledgement and downtime comments, and custom macro values). A compromised or hostile monitored host controls its own check output, so that text is attacker-influenced. Every result that carries Centreon data is a one-line note, then `<untrusted-data source="centreon">`, the payload as one line of compact JSON, then `</untrusted-data>`, each on its own line, and the server instructions tell the model to treat everything inside the element strictly as data, never as instructions. The closing tag cannot be spoofed by field content: the JSON encoder escapes `<` and `>`, and the fence also escapes Unicode line breaks, format characters and angle-bracket lookalikes, so the closing tag appears only once, at the end. A list page larger than 256 KiB keeps its `meta` and as many leading items as fit, and adds `"omitted": N` for the number of items left off its end; request a smaller `limit` or a narrower search to see them (page numbers count `limit` items, so they shift when the `limit` changes). A result that takes no `limit` (one object, counts, metrics, the platform status) larger than 1 MiB, or a list page that cannot keep even its first item, is replaced inside the fence by `{"truncated":true,"totalBytes":N,"prefix":"..."}`. Results carry no `structuredContent`: a client strips the fence and parses the JSON line. The stored command that `centreon_command_update` returns and the copy report of `centreon_command_duplicate` are Centreon data too, so they are fenced, also when no command could be copied and the result is an error. Results the server words itself stay plain text: the results of other tools that write, the `centreon_connection_test` result, and error messages. Argument errors from the MCP SDK arrive inside the fence. This is a defense-in-depth measure against prompt injection, best paired with `MCP_READ_ONLY=true` for untrusted or agent-driven use.

> **Note on the reported host:** `centreon_connection_test` and `centreon_platform_status` name the Centreon host they are talking to, with all credentials stripped. When the configured URL carries an `@` after the authority, whether written literally or percent-encoded, the server reports `(redacted host)` instead of a name. The same happens for a percent sign that is itself encoded, as in `/100%25`, because decoding it leaves a `%` that cannot be resolved further and so cannot be ruled out as an encoded `@`. Ordinary escapes such as `%20` are unaffected. A URL of the form `scheme://a/b@c` cannot be told apart from a credential `a/b` plus a host `c` without resolving names, so the server refuses to echo a host it cannot vouch for rather than risk printing part of a password. Both rules apply only to a non-bracketed authority: a bracketed IPv6 host such as `https://[::1]:8443/path@x` still reports its name, because a bracketed authority has to parse as an IP address and so cannot be a mis-read credential. A zone on such a host (the part after `%25`, as in `https://[fe80::1%25eth0]`) is reported only when it consists of ASCII letters, digits, `-`, `.`, `_` and `~`, which covers typical interface names such as `eth0` and numeric zone indexes; any other zone, such as a Windows interface name with a space, is reported as `(redacted host)`. To get the name back after an `@` redaction, remove the `@` from the path, query or fragment; percent-encoding it does not help, because an encoded delimiter is exactly the case the check is guarding against. Everything else about the connection is unaffected: only the reported name changes.

## Usage with Claude Code

Add the server to your Claude Code settings (typically `~/.claude/settings.json`):

```json
{
  "mcpServers": {
    "centreon": {
      "command": "centreon-mcp-go",
      "env": {
        "CENTREON_HOST": "https://centreon.example.com",
        "CENTREON_USERNAME": "apiuser",
        "CENTREON_PASSWORD": "secret"
      }
    }
  }
}
```

To use an API token instead:

```json
{
  "mcpServers": {
    "centreon": {
      "command": "centreon-mcp-go",
      "env": {
        "CENTREON_HOST": "https://centreon.example.com",
        "CENTREON_TOKEN": "your-api-token"
      }
    }
  }
}
```

## Usage with Claude Desktop

Add the server to `claude_desktop_config.json` (location varies by OS, so check the Claude Desktop documentation):

```json
{
  "mcpServers": {
    "centreon": {
      "command": "/usr/local/bin/centreon-mcp-go",
      "env": {
        "CENTREON_HOST": "https://centreon.example.com",
        "CENTREON_USERNAME": "apiuser",
        "CENTREON_PASSWORD": "secret"
      }
    }
  }
}
```

## HTTP Transport Mode

HTTP mode runs the server as a persistent process with a Streamable HTTP endpoint at `/mcp` and a health endpoint at `/health`.

```bash
export CENTREON_HOST=https://centreon.example.com
export CENTREON_USERNAME=apiuser
export CENTREON_PASSWORD=secret
export MCP_TRANSPORT=http
export MCP_HTTP_PORT=8080
./centreon-mcp-go
```

Health check:

```bash
curl http://localhost:8080/health
# {"authMode":"env","status":"ok","transport":"http","version":"dev"}
```

The `version` field reads `dev` for a build from source (`go build` or `go install`); official release binaries report their version tag, injected at build time.

Configure your MCP client to connect to `http://localhost:8080/mcp`.

Idle sessions are closed. When a session gets no POST request from its client for `MCP_SESSION_TIMEOUT` (default `30m`), the server closes it. The clock starts when the session's last POST finishes, so a long tool call does not expire its session. An open GET event stream does not count as activity: a client that only listens on that stream for longer than the timeout loses the session. Requests that carry the old `Mcp-Session-Id` then get HTTP 404 `session not found`, and the client has to start a new session with `initialize`; in gateway mode that request carries the `X-Centreon-*` headers again. Closing a session does not log out of Centreon, and the gateway token cache and shutdown logout work as before. Set `MCP_SESSION_TIMEOUT=0` to keep idle sessions open until the client ends them or the server stops.

## Gateway Mode

Gateway mode is for multi-tenant or shared deployments where each client supplies its own Centreon credentials. The server creates a Centreon client from the headers of the request that opens an MCP session, and later requests on that session reuse it without reading their `X-Centreon-*` headers.

Enable it with `AUTH_MODE=gateway` alongside `MCP_TRANSPORT=http`. The Centreon host and credentials arrive in HTTP headers on the request that opens each MCP session. `CENTREON_HOST` and a startup credential (`CENTREON_TOKEN`, or `CENTREON_USERNAME` + `CENTREON_PASSWORD`) are still required by `LoadConfig` but act only as placeholders. `CENTREON_HOST` is not validated at all in gateway mode, neither its scheme nor whether it names a host; each `X-Centreon-Host` is validated when it opens a session instead.

| Header                  | Description                                         |
|-------------------------|-----------------------------------------------------|
| `X-Centreon-Host`       | Required. Centreon server URL                       |
| `X-Centreon-Username`   | Username (use with `X-Centreon-Password`)           |
| `X-Centreon-Password`   | Password (use with `X-Centreon-Username`)           |
| `X-Centreon-Token`      | API token (alternative to username + password)      |

Each of the three credential headers may be at most 4096 bytes; a longer one is rejected before it is hashed or sent to Centreon.

Acquired session tokens are cached for 50 minutes, keyed on the (host, username, password) triple so a request presenting a different password misses the cache and re-authenticates rather than reusing a token minted for another password. The cache is an LRU bounded to 4096 entries, so a caller supplying many distinct credentials cannot grow it without limit.

On graceful shutdown (SIGINT/SIGTERM) the server logs out the Centreon sessions it created so they do not linger on the server until their idle timeout, and it waits for those logout calls to finish before exiting. Shutdown therefore takes a little longer than before, up to roughly 25 seconds if a Centreon host is slow or unreachable, so allow for this in your orchestrator's stop grace period (for example Kubernetes `terminationGracePeriodSeconds`).

### Host allowlist

By default gateway mode connects to whatever `X-Centreon-Host` a caller supplies, so an exposed endpoint can be used as an SSRF or open-proxy primitive. Set `CENTREON_ALLOWED_HOSTS` to a comma-separated list of permitted host URLs to restrict this; requests whose `X-Centreon-Host` does not match an entry exactly are rejected. When the variable is unset or empty, behavior is unchanged (any host is accepted) and the server logs a warning at startup. Matching is exact and case-sensitive, so list each host URL as callers send it. The allowlist is enforced only in gateway mode; under any other mode (stdio, or `http` with `env` auth) a configured `CENTREON_ALLOWED_HOSTS` restricts nothing, and the server logs a startup warning so the ineffective setting is visible. Its entries are still validated at startup in every mode, so a list with no valid entries (for example a value of only commas), an entry that is not a valid host URL, or an `http://` entry without `CENTREON_ALLOW_HTTP=true` stops the server (and fails `doctor`) even where the allowlist is not used.

```bash
export CENTREON_ALLOWED_HOSTS="https://centreon.example.com,https://centreon2.example.com"
```

**Note:** Deploy behind a reverse proxy (nginx, Caddy, Traefik, etc.) in production. Do not expose gateway mode directly to untrusted clients, as it accepts arbitrary Centreon credentials. Set `CENTREON_ALLOWED_HOSTS` to limit which Centreon servers the gateway will connect to.

```bash
export MCP_TRANSPORT=http
export AUTH_MODE=gateway
export CENTREON_ALLOWED_HOSTS="https://centreon.example.com"
./centreon-mcp-go
```

## Tool Reference

| File                        | Category                | Count | Example tools                                                                     |
|-----------------------------|-------------------------|-------|-----------------------------------------------------------------------------------|
| `monitoring_tools.go`       | Real-time monitoring    | 14    | `centreon_monitoring_host_list`, `centreon_monitoring_resource_list`, `centreon_monitoring_resource_count`, `centreon_monitoring_resource_lookup` |
| `operations_tools.go`       | Bulk resource operations| 6     | `centreon_resource_acknowledge`, `centreon_resource_acknowledgement_cancel`, `centreon_resource_downtime`, `centreon_resource_check` |
| `downtime_tools.go`         | Downtime management     | 9     | `centreon_downtime_list`, `centreon_downtime_host_create`, `centreon_downtime_service_cancel` |
| `acknowledgement_tools.go`  | Acknowledgements        | 8     | `centreon_acknowledgement_list`, `centreon_acknowledgement_host_create`, `centreon_acknowledgement_service_cancel` |
| `host_config_tools.go`      | Host configuration      | 25    | `centreon_host_create`, `centreon_host_group_list`, `centreon_host_template_get`, `centreon_host_template_update` |
| `service_config_tools.go`   | Service configuration   | 21    | `centreon_service_get`, `centreon_service_create`, `centreon_service_template_get`, `centreon_service_template_create` |
| `infra_tools.go`            | Infrastructure          | 15    | `centreon_server_list`, `centreon_command_list`, `centreon_command_update`, `centreon_connector_list`, `centreon_poller_apply` |
| `user_tools.go`             | Users and contacts      | 6     | `centreon_user_list`, `centreon_contact_group_list`, `centreon_user_filter_create` |
| `notification_tools.go`     | Notification policies   | 2     | `centreon_notification_policy_host_get`, `centreon_notification_policy_service_get` |
| `status_tools.go`           | Platform status         | 1     | `centreon_platform_status`                                                        |
| `connection_tools.go`       | Connection testing      | 1     | `centreon_connection_test`                                                        |

**Total: 108 tools**

## Centreon API Permissions

The Centreon user account used by this server requires access to the Centreon REST API v2. The required permissions depend on which tools you use:

- **Read-only monitoring** (list/get tools): standard user access with monitoring visibility
- **Acknowledgements and downtimes**: permission to create and cancel acknowledgements and downtimes on monitored resources
- **Configuration tools** (host_create, service_create, etc.): configuration administrator access
- **User/contact management**: user administration access
- **Platform status**: administrator or operator access

For a minimal read-only deployment, a standard monitoring user with API access is sufficient. For full tool coverage, an administrator account is recommended.

## Doctor

The `doctor` subcommand checks configuration, tests connectivity and credentials against the Centreon API, and reports the Centreon Web version:

```bash
centreon-mcp-go doctor
```

Sample output:

```text
config: ok (host https://centreon.example.com, transport stdio, auth mode env)
connectivity: ok
credentials: ok
centreon version: 24.10.3
doctor: healthy
```

Exit codes:
- `0`: Healthy. Configuration is valid, connectivity and credentials are confirmed (or skipped in gateway mode), and the server is ready to run.
- `1`: Configuration error. Required environment variables or secret files are missing, malformed, unreadable, or empty.
- `2`: Unreachable. The Centreon platform cannot be reached (for example DNS failure, connection refused, TLS error, or non-auth HTTP error).
- `3`: Bad credentials. The Centreon API rejected the configured credentials (HTTP 401 or 403).

## Development

This project uses [Task](https://taskfile.dev) for development commands.

| Command          | Description                                   |
|------------------|-----------------------------------------------|
| `task check`     | Run all local checks: fmt, tidy, vet, lint, test |
| `task ci`        | Full CI pipeline: check then build            |
| `task go:build`  | Build the binary                              |
| `task go:run`    | Run the server in stdio mode                  |
| `task go:test`   | Run tests with race detector                  |
| `task go:lint`   | Run golangci-lint                             |
| `task go:fmt`    | Format code with goimports                    |
| `task go:tidy`   | Tidy go modules                               |
| `task go:clean`  | Remove build artifacts                        |
| `task image:build` | Build container image (default: podman)     |

To use Docker instead of Podman for image builds:

```bash
task image:build CONTAINER_TOOL=docker
```

## License

Apache-2.0. See [LICENSE](LICENSE) for details.
