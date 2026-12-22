# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `centreon_command_create` creates a command on Centreon 25.10 and 26.10, with
  an optional `connectorID`, and on 26.10 a `comment` (#146).
- `centreon_command_update`, `centreon_command_duplicate` and
  `centreon_command_delete` change, copy and remove commands. They need Centreon
  26.10 or later and say so on an older server. Update returns the command as
  Centreon stored it; every update, whatever it changes, makes Centreon clear
  the descriptions of the command's arguments and macros. Duplicate returns the
  copies, which lack those descriptions too, and the sources that could not be
  copied. Centreon deletes a command that is in use, and what used it is left
  without it, so the delete tool says which users the counts of
  `centreon_command_list` cover (#146).
- `centreon_command_get` returns one command and `centreon_connector_list` lists
  the connectors a command can run through (#146).
- `centreon_host_template_create`, `centreon_host_template_update`,
  `centreon_service_template_create` and `centreon_service_template_update` take
  `comment`, on on-premises Centreon only. On update an empty string clears it
  (#141).
- `centreon_host_update` takes `templates`, which replaces the host's templates
  in the given order (repeated IDs are dropped, an empty list removes all of
  them), and `centreon_service_update` takes `serviceTemplateID`, which moves
  the service to another service template. Centreon develop also deletes the
  host's services that use service templates only a removed template linked,
  including services created by hand; Centreon 25.10 does not.

- `centreon_host_template_create`, `centreon_host_template_update`,
  `centreon_host_template_delete` and the three service template equivalents
  (`centreon_service_template_create`, `_update`, `_delete`). Creating a template
  needs a name and a non-empty alias. Updating one merges `setMacros` and
  `removeMacros` into its direct macros the way `centreon_host_update` and
  `centreon_service_update` do, and `templates` (host templates) or
  `hostTemplates` (service templates) replaces the parents or linked host
  templates in the given order, with an empty list removing all of them.
  Deleting a locked service template fails with HTTP 500 in Centreon, and
  the tool says so instead of reporting an outage.
- `centreon_user_filter_create` takes `search_data` on a criterion, and
  `centreon_user_filter_list` returns it for the criteria that have one.
- `centreon_resource_acknowledgement_cancel` removes the acknowledgement of a
  host, a service or a metaservice, and with `withServices` asks Centreon to also
  remove those of the services on a host. A metaservice acknowledgement could not
  be removed through this server before (#142).
- `centreon_resource_acknowledge` and `centreon_resource_downtime` take
  `withServices`, which asks Centreon to include every service on the host and
  is refused for any other type. `centreon_resource_acknowledge` also takes
  `forceActiveChecks`; without it the Centreon setting applies (#148).
- `centreon_monitoring_resource_count` returns the exact number of resources
  that match the filters of `centreon_monitoring_resource_list`, whose total can
  be approximate (#147).
- `centreon_monitoring_resource_lookup` lists the host and service groups,
  categories and severities, and the service names, that monitored resources
  use, so a filter that takes an exact name can be filled in (#147).
- `centreon_monitoring_resource_list` takes `hostSeverities` or
  `serviceSeverities`. It refuses both together, because Centreon would match
  either one (#147).

### Changed

- Breaking: `centreon_resource_acknowledge` on a host acknowledges the host alone
  unless `withServices` is true. It used to leave the choice to a Centreon
  setting that a stock install has on, so the services of the host were
  acknowledged too without the result saying so (#148).
- `centreon_resource_acknowledge` and `centreon_resource_downtime` report that
  Centreon accepted the request instead of claiming the effect, because Centreon
  answers success even when it skips a resource, or the services of a host, that
  the user may not act on.
- `centreon_monitoring_resource_list` checks `statuses`, `statusTypes` and
  `states` before calling Centreon and names the allowed values, instead of
  passing on an HTTP 500 (#147).
- `centreon_acknowledgement_host_list` and `centreon_acknowledgement_service_list`
  no longer take `search`. Centreon refuses a search on these two endpoints
  whatever field it names, so a call that set it could not succeed; search by
  comment with `centreon_acknowledgement_list`.
- In HTTP env mode the MCP server and its tool registry are built once at
  startup and shared by every session, instead of once per session. Gateway
  mode still builds one per session from that session's headers (#94).
- Updated `centreon-go-client` to v2.7.0.
- Recent Centreon releases, 25.10.20 and 26.10.2 among them, stop counting the
  matches of `centreon_monitoring_resource_list` at 1000 and report a total of
  1000. `meta` now carries `"is_approximate": true` when they did.
- The MCP Go SDK is updated to v1.9.1, along with the indirect
  `github.com/google/jsonschema-go`, `golang.org/x/sys` and
  `golang.org/x/tools` modules.
- `centreon_command_list` supports Centreon 26.10 (name search and paging).
  Its output gains `is_from_monitoring_connector`, `used_hosts_count`,
  `used_host_templates_count`, `used_services_count`,
  `used_service_templates_count`, `connector` and `comment`, which are null
  when Centreon does not send them. On 26.10, `is_shell` and `is_locked` are
  null and `type` stays a number. To detect the Centreon version, the
  first command list on each Centreon client (one per process, or one per
  gateway session) reads `/platform/versions`. The client reads it again after
  a failed read, which also fails that command list, and after a response that
  does not fit the version it detected.
- On Centreon Cloud, the toggle and flag fields that Cloud does not send
  (for example `active_check_enabled` and `is_activated`) are null instead of 0
  or false in `centreon_host_get`, `centreon_service_get`,
  `centreon_host_template_list`, `centreon_host_template_get`,
  `centreon_service_template_list` and `centreon_service_template_get`.
  `centreon_service_list` and `centreon_service_list_by_host` fill `hosts` on
  Cloud from the `host` key Cloud sends.
- CI pins golangci-lint v2.16.0. The `/health` handler logs a failed write
  at debug level instead of discarding the error.
- `centreon_service_create` no longer takes `alias`. Centreon's service create
  schemas, on-premises and Cloud, define no alias and refuse fields they do not
  define, so a call that set it could not succeed.
- Breaking: with `MCP_READ_ONLY=true` the tools that write to Centreon are no
  longer listed. A call to one fails with the MCP unknown-tool protocol error
  (`unknown tool "centreon_host_delete"`) instead of returning a tool result
  that says the call was refused, and the server instructions describe only
  the read tools. With `MCP_READ_ONLY` unset or false every tool is listed as
  before.
- Breaking: results that carry Centreon data use a new untrusted-data fence.
  After a one-line note, the payload is one line of compact JSON between
  `<untrusted-data source="centreon">` and `</untrusted-data>`, each on its
  own line, instead of indented JSON between `<<<CENTREON_DATA_BEGIN>>>` and
  `<<<CENTREON_DATA_END>>>`. A client that strips the fence must match the new
  tags. A list page over 256 KiB keeps its `meta` and as many leading items as
  fit and adds `"omitted": N`, the number of items left off its end; request a
  smaller `limit` or a narrower search to see them (page numbers count `limit`
  items, so they shift when the `limit` changes). A result that takes no
  `limit` (one object, counts, metrics, the platform status) over 1 MiB, or a
  list page that cannot keep even its first item, is replaced inside the fence
  by `{"truncated":true,"totalBytes":N,"prefix":"..."}`.
- Error messages the server writes itself (validation errors and classified
  Centreon failures such as `centreon API error (HTTP 500)`) keep their plain
  text. Argument errors from the MCP SDK, such as a wrong type or a missing
  required argument, now arrive inside the untrusted-data fence.
- The descriptions of the tools that overwrite, cancel or delete data say they
  are destructive, and `centreon_user_filter_create` documents the fields of
  each criterion.
- Tool access policy and the untrusted-data fence come from
  `github.com/tphakala/ruori` v0.2.0.

### Fixed

- `monitoringServer` on `centreon_monitoring_resource_list` filters by poller. It
  asked Centreon to search a field that cannot be searched, which failed with
  HTTP 500.
- `search` on `centreon_acknowledgement_list`, `centreon_downtime_list`,
  `centreon_downtime_host_list` and `centreon_downtime_service_list` matches the
  comment, and on `centreon_downtime_list` the host name or the comment. It used
  to ask Centreon for a `name` these records do not have, which failed with
  HTTP 500.
- The `states` input of `centreon_monitoring_resource_list` no longer offers
  `all`, which Centreon answers with HTTP 500. Leave `states` out for resources
  in any state (#147).
- The `centreon_resource_*` tools refuse a service without `parentID` and name
  what is missing. Centreon cannot find a service without its host, and for a
  comment it answered success and added nothing.
- `centreon_resource_check` and `centreon_resource_comment` no longer say that the
  check was forced or the comment added. Centreon answers success for a resource
  it skipped, so the result says that Centreon accepted the request, and the
  descriptions say how to confirm it.
- `centreon_downtime_host_cancel` and `centreon_downtime_service_cancel` no longer
  report a cancelled downtime when there was none.
- The host tools for downtimes and acknowledgements say that they cover the host
  itself: `centreon_downtime_host_list` leaves out the downtimes of its services,
  and a cancel by host leaves the downtimes and acknowledgements of its services
  in place, also those made through `withServices`. The cancel tools say how to
  remove those.
- `centreon_monitoring_resource_host_get` and
  `centreon_monitoring_resource_service_get` fill `is_in_flapping`,
  `has_active_checks_enabled`, `has_passive_checks_enabled`, `duration` and
  `performance_data`. They were always false, null or missing.
- A Centreon request that started on `https` no longer follows a same-host
  redirect to `http`. Such a redirect sent the session token (and, on a 307 or
  308 redirect, the request body) in cleartext; the request now fails with
  `refusing https downgrade redirect`.
- An integer tool argument written in fractional or exponent form, such as
  `"page": 2.0` or `"limit": 1e1`, works again. Since v2.0.0 such a call
  failed with a JSON unmarshal error.
- A `search`, or the `hostName` filter of
  `centreon_monitoring_resource_list`, that ends in a single backslash or in
  an escaped `\%` now matches names that contain that backslash or `%`
  anywhere. The search used to end in an escaped `%` with no wildcard after
  it, so it matched only names ending in a literal `%`, and
  `centreon_command_list` refused it on Centreon 26.10.
- `centreon_resource_acknowledge`, `centreon_resource_downtime`,
  `centreon_resource_check`, `centreon_resource_submit` and
  `centreon_resource_comment` check `type` before calling Centreon and refuse
  anything other than `host`, `service` or `metaservice`. Centreon does not
  reject an unknown type on every one of these endpoints, so the tool could
  report success for an action that was never taken. The `type` description no
  longer ends in the literal text `,enum=host,enum=service`.
- `normalCheckInterval` and `retryCheckInterval` on `centreon_host_update` and
  `centreon_service_update` are described in interval-length units (60 seconds
  each with Centreon's default `interval_length`) instead of seconds, and
  `centreon_host_template_update` and `centreon_service_template_update` now
  state the same unit.
- A host URL whose port is outside 1-65535, such as
  `https://centreon.example.com:0` or `:99999`, is rejected in `CENTREON_HOST`,
  `CENTREON_ALLOWED_HOSTS` and the gateway `X-Centreon-Host` header, the same
  range `MCP_HTTP_PORT` already enforces.
- In gateway mode, an `X-Centreon-Token`, `X-Centreon-Username` or
  `X-Centreon-Password` header longer than 4096 bytes is rejected before it is
  hashed or sent to Centreon, the way an oversized `X-Centreon-Host` already is.
- The gateway shutdown log line `gateway: token cache drained` counts only the
  cached sessions it logs out. Caller tokens that were only validated are no
  longer counted, and the line is not written when there was no session to log
  out.
- `centreon_connection_test`, `centreon_platform_status` and `doctor` no
  longer echo arbitrary IPv6 zone text from the host URL. A bracketed
  host whose zone (the part after `%25`) holds anything other than ASCII letters,
  digits, `-`, `.`, `_` and `~` is reported as `(redacted host)`. Interface
  names such as `[fe80::1%25eth0]` and numeric zones such as
  `[fe80::1%2512]` are reported as before.

## [2.1.0] - 2026-12-11

### Added

- `centreon_host_template_get` and `centreon_service_template_get`: fetch one
  template's stored configuration, including its custom macros (password values
  are null) and its parent templates (`templates` for a host template,
  `service_template_id` and `host_templates` for a service template). They need
  the per-template detail route and report it as unsupported on a Centreon
  without it. (#113)
- `centreon_host_get` takes an optional `includeInherited` flag. When set, the
  output gains `effective_macros`: the host's own macros plus those inherited
  from its templates, each with `inherited` and `source`. The call costs one
  extra request for the host plus one per template, and it returns an error
  instead of falling back when the detail route is missing. `macros` keeps
  listing only the direct macros. (#113)
- `centreon_service_get` takes the same optional `includeInherited` flag. The
  output gains `effective_macros`: the service's own `$_SERVICE*$` macros plus
  those inherited along its service template chain, each with `inherited` and
  `source`. Host macros and check command macros are not included. The call
  costs one extra request for the service plus one per template, and it returns
  an error when the macros cannot be resolved, for example when a template
  route is missing. `macros` keeps listing only the direct macros.
- `centreon_host_update` and `centreon_service_update` accept `comment`, plus
  `setMacros` and `removeMacros` to edit custom macros without replacing the
  whole set. The tools read the current direct macros, merge the edit, and send
  the full list only when something changed, so untouched macros and stored
  passwords survive. `removeMacros` ignores a name that is not a direct macro.
  Macro edits need the per-host or per-service detail route. A concurrent macro
  edit made between the read and the write can be overwritten, and Centreon does
  not keep a direct macro that equals the inherited value; both are noted in the
  tool descriptions. (#113)

### Changed

- Updated `centreon-go-client` to v2.4.0.
- The notification policy tool descriptions now say that the recipient lists
  are the effective ones after template inheritance, include only active users
  and contact groups, and are limited to the caller's ACL scope for a non-admin
  token, and they list why a list can be empty. The template get tools say that
  templates expose no recipients. Template recipients are not available through
  the Centreon API. (#114)
- HTTP transport: an MCP session that gets no POST request from its client for
  30 minutes is now closed, so a session the client abandons without ending it
  no longer stays open until the server restarts. Set `MCP_SESSION_TIMEOUT` to a
  Go duration (for example `2h`) to change the limit, or `0` to keep idle
  sessions open. An open GET event stream does not keep a session alive; a
  client that sends a request on an expired session gets HTTP 404 and has to
  initialize a new one. (#102)

### Fixed

- HTTP transport: a client that sends `server/discover` before `initialize`, as
  the Go MCP SDK client does by default, no longer costs a second tool registry
  build per connect. The server answers `server/discover` with HTTP 400 without
  contacting Centreon or building a tool registry, and the client continues with
  `initialize`. In gateway mode a wrong password or an
  invalid token now makes one failed request to Centreon per connect instead of
  two. (#103)
- `centreon_notification_policy_service_get` reports when a service is
  deactivated. Centreon can answer HTTP 500 instead of a policy for a deactivated
  service; on that error the tool now checks the host's service list and, when
  the service is deactivated, says so instead of a bare HTTP 500. A 500 from
  either notification policy tool also notes that this endpoint has known
  Centreon defects, so it is not read as an outage. (#116)
- `centreon_service_get` no longer says that its macros include those inherited
  from service templates and commands: the detail route returns only the macros
  defined directly on the service.
- The create tools now always send macro `value` and `description`. The
  Centreon request schemas list both as required, so a macro with an empty value
  or description was rejected before.

## [2.0.1] - 2026-12-09

### Fixed

- Token validation at startup (stdio and HTTP env-auth mode), per-session token
  validation in gateway mode, `doctor` when a token is configured, and
  `centreon_connection_test` in every auth mode now read `GET /users/acl/actions`
  instead of the realtime host status counts. On a platform with thousands of
  hosts the status aggregate could take longer than the 30 second HTTP client
  timeout, which held a stdio server's MCP `initialize` handshake until the
  request failed and made `doctor` time out in token mode. The new probe needs
  only a valid credential and no API configuration or realtime role. (#110)

## [2.0.0] - 2026-12-09

### Added

- `CENTREON_PASSWORD_FILE` and `CENTREON_TOKEN_FILE` environment variables.
  Secret credentials can now be read from mounted files (Docker and Kubernetes
  secrets convention). A `_FILE` variable takes precedence over its inline
  counterpart, and exactly one trailing newline (`\n` or `\r\n`) is trimmed.
  A set but missing, unreadable, or empty file produces a configuration error. (#84)
- `doctor` subcommand (`centreon-mcp-go doctor`) to verify configuration, check
  network connectivity and API credentials, and report the Centreon Web version
  with exit codes 0 (healthy), 1 (config error), 2 (unreachable), and 3 (bad
  credentials). (#82)
- `MCP_READ_ONLY` environment variable. When set to `true`, every tool that writes
  to Centreon is still listed but refuses with a tool-level error and performs no
  action, while the read tools work normally. Read-only is the safe default to
  recommend for agent-driven or exploratory use, and it matters most in HTTP
  env-auth mode, where one shared pre-authenticated client otherwise backs the full
  write surface. Enforcement keys off each tool's own read-only annotation, so a
  tool with no read-only annotation fails closed. (#81)
- `centreon_monitoring_service_metrics`: retrieve a service's current performance
  metric values (name, unit, current value, and warning/critical thresholds) by
  `hostID` and `serviceID`. A service with no performance data returns an empty
  list, not an error. (#50)
- `centreon_monitoring_service_timeline`: the service-scoped mirror of
  `centreon_monitoring_host_timeline`, returning one service's chronological event
  history (state changes, notifications, acknowledgements, downtime, comments) by
  `hostID` and `serviceID`, with pagination. (#51)
- `centreon_monitoring_resource_list` gains structured server-side filters:
  `resourceTypes`, `statuses`, `statusTypes`, `states`, and the `hostGroups`,
  `serviceGroups`, `hostCategories`, and `serviceCategories` name filters, on top
  of the existing search, host, poller, and sort options. Multiple values within a
  filter match as OR and the filters combine as AND. (#52)
- `centreon_host_get` now returns the custom macros defined directly on a host,
  along with the fuller per-host detail (SNMP, check-command, notification,
  flapping, event-handler, and note/icon fields). It reads from the per-host detail
  endpoint added in Centreon 25.10, whose shape differs from the list shape: the
  monitoring-server, severity, and time-period relationships are reported as their
  numeric IDs (`monitoring_server_id`, `severity_id`, `check_timeperiod_id`, and so
  on) rather than as `{id, name}` objects. Against an older Centreon the tool
  transparently falls back to the previous list lookup, which keeps the named
  objects but has no macros. `centreon_host_list` is unchanged (macros belong on
  the per-host get). (#49)
- `centreon_service_get`: fetch one service's full stored configuration by its
  numeric id, including custom macros (which, per the Centreon 25.10 API, also
  cover macros inherited from service templates and commands). It mirrors
  `centreon_host_get`, but because the services configuration API has no
  macro-free per-id fallback, a Centreon older than 25.10 (where the per-service
  detail GET route is not registered) reports it as unsupported on this Centreon
  version rather than degrading to a macro-free shape. (#88)

### Changed

- Breaking: the Go module path is now `github.com/tphakala/centreon-mcp-go/v2`.
  Install with `go install github.com/tphakala/centreon-mcp-go/v2@latest`; the
  old path stays on v1.0.0.
- Breaking: a cleartext `http://` Centreon host is rejected by default. Existing
  `http://` deployments must set `CENTREON_ALLOW_HTTP=true` to opt back in. (#28)
- Breaking: a host URL that names no hostname is rejected. The port-only forms
  `http://:8080` (with `CENTREON_ALLOW_HTTP=true`) and `https://:8443` (with
  `CENTREON_ALLOW_SELF_SIGNED=true`) previously worked because Go treats an empty
  hostname as localhost. Write the hostname out, for example `localhost:8080`.
  This also changes the outgoing `Host` header from `:8080` to `localhost:8080`,
  so a name-based reverse proxy in front of Centreon may route differently
  afterwards. (#57, #58)
- When a Centreon host URL carries a legitimate `@` after the authority, the
  read-only status and connection tools report the literal `(redacted host)`
  instead of a host name, because the authority cannot be identified without
  risking exposure of a credential. (#66)
- A host URL whose credential boundary is only visible after percent-decoding is
  now logged as `https://user:xxxxx`, or `https://xxxxx` when even the username
  boundary is unreadable, instead of being logged verbatim. The host name is lost
  in those cases because its position cannot be trusted. A URL carrying only one
  half of a credential shape is still logged unchanged, so an encoded `@` in the
  path of a portless host does not trigger it; note a port supplies the missing
  `:`, so the same path behind `host:8443` is masked to `https://host:xxxxx`.
  Configuration errors that quote a rejected host now name the parse failure
  ("invalid port after host") instead of quoting the offending span, which is what
  reprinted the credential; the masked host is still quoted alongside. (#68, #75)

- Building now requires Go 1.27. The Docker builder image is `golang:1.27-alpine`,
  CI and release builds use the newest 1.27 patch release, and golangci-lint is
  pinned to v2.15.0, which supports Go 1.27.
- Token-based authentication now performs a startup validation check (GET
  `/monitoring/hosts/status`) during server boot in stdio and HTTP env-auth
  modes, failing fast on a bad or expired token. Like password-mode's existing
  login-at-boot, this means an unreachable platform now blocks startup instead
  of the server starting and failing on the first tool call. (#82)
- In gateway (multi-tenant HTTP) mode, a caller-supplied `X-Centreon-Token` is now
  validated against Centreon (a `/monitoring/hosts/status` read) before the
  per-request server is built. A token that is invalid, expired, or lacks
  realtime-monitoring read access is now rejected at connection time rather than
  succeeding and then failing on the first tool call. This is the gateway analog of
  the env and stdio token boot-validation above (#82). (#79)
- The `github.com/tphakala/centreon-go-client` dependency is updated to v2.1.0.
  v2.0.0 adopted upstream fixes for tools this server already ships: downtime and
  token timestamps are truncated to whole seconds (Centreon 25.10 rejects
  fractional RFC3339), bulk resource operations normalize a nil resource list to
  `[]`, and per-id monitoring detail decodes use the correct keys; it also demotes
  client-side logging of a caller-cancelled request from error to debug. v2.1.0
  types time-period exceptions into `{id, day_range, time_range}` (any other
  fields the server sends are dropped, and the key order becomes fixed), changing
  the JSON shape that `centreon_time_period_get` and `centreon_time_period_list`
  return, and adds the routing-404 classifier used by the version hints below.
  On Centreon 25.10 the server returns exactly those fields, so the data is
  unchanged there. (#33)
- `centreon_user_update` now recognizes when the connected Centreon registers no
  user-write route (a routing 404, as on Centreon 25.10 where users and contacts
  are read-only through the v2 REST API) and reports that plainly instead of a
  bare HTTP 404. Its own description and the two descriptions that point at it
  note the 25.10 limitation. (#87)
- `centreon_monitoring_service_metrics`, `centreon_monitoring_service_timeline`,
  and `centreon_service_get` render a routing 404 (an endpoint absent on an older
  Centreon) with a precise "API route not present" hint via the client's
  `IsRouteNotFound` classifier; an ambiguous 404 keeps the previous "not found, or
  unsupported on this Centreon version" wording. (#50, #51, #88)
- List tool results now always serialize `result` as a JSON array. Previously a
  successful list whose underlying result was a nil slice (a 204 No Content, or a
  body with `result: null` or no `result` field) serialized as `"result": null`,
  forcing a client to special-case null; it is now `"result": []`. (#85)
- `centreon_resource_check` no longer advertises `idempotentHint`. Forcing an
  on-demand check schedules a fresh check on every call, so it is destructive but
  not idempotent; a client honoring the hint could otherwise auto-retry and trigger
  repeated checks. `centreon_resource_submit`, which overwrites to a fixed state,
  keeps `idempotentHint`. (#91)
- The MCP Go SDK (`github.com/modelcontextprotocol/go-sdk`) is updated to
  v1.9.0. A client that speaks MCP protocol 2026-07-28 to this server (which
  serves stateful sessions) now receives JSON-RPC error -32022 listing the
  protocol versions the server does accept, so it can fall back, instead of a
  plain-text HTTP 400. A slow request, such as a tool call, whose SSE
  response stays silent for 30 seconds now gets an SSE comment line, which
  keeps idle-timeout proxies from dropping it and commits the HTTP 200 status.
  Writes still fail once the 60-second write timeout has passed, so a request
  that answers later than that is still cut off.
- `github.com/tphakala/centreon-go-client/v2` is updated to v2.2.0, which
  requires Go 1.27.
- `golang.org/x/sync` is updated to v0.25.0, along with the indirect
  `golang.org/x/oauth2`, `x/sys` and `x/tools` modules.

### Security

- HTTP request bodies to `/mcp` are capped at 1 MiB (the SDK default is 4 MiB);
  a larger body gets HTTP 413.
- Free text that Centreon returns to the model (plugin and check output, host and
  service names and aliases, notes, acknowledgement and downtime comments, and
  custom macro values) is now wrapped in an untrusted-data fence in every read
  tool's result, and the server Instructions tell the model to treat everything
  inside the markers strictly as data, never as instructions. A compromised
  monitored host controls its own check output, so this is defense-in-depth against
  prompt injection steering the model into the write surface. The markers cannot be
  spoofed by field content, because the JSON serializer escapes the angle brackets
  they are built from. To keep the guarantee unconditional, read tools no longer
  emit a separate `structuredContent` value (which the MCP SDK would populate with
  an unfenced second copy of the same data): the fenced text content is the sole
  representation, and a consumer that wants the structured payload unwraps the fence
  and parses the JSON between the markers. This changes the read-tool result shape:
  a client that parsed the bare result text as JSON, or read `structuredContent`,
  must now strip the fence first. (#80)
- `centreon_resource_submit` and `centreon_resource_check` are now annotated as
  destructive rather than additive creates, matching what they do: submit overwrites
  a resource's live status and output, and check forces the engine to replace live
  state. Clients that key their own guardrails off the destructive annotation now
  treat them correctly, and they are refused in read-only mode. (#81)
- Centreon client-call errors are now classified to a fixed, credential-safe
  description before they reach a server log or an MCP tool response, so a
  credential embedded in the base URL (`CENTREON_HOST`, or a caller-supplied
  `X-Centreon-Host` header in gateway mode) can no longer leak through an error
  value, including the mis-parsed-authority case where Go's own masking sees no
  userinfo to hide (CWE-532). (#63, #71)
- Host-URL redaction no longer echoes a password when the userinfo boundary is
  percent-encoded, in server logs or in the configuration errors that quote a host.
  Two shapes leaked: a `@` delimiter whose own hex digits are encoded
  (`%25%34%30`), and a `:` separator written `%3A`, which Go reads as part of a
  bare username so its own masking hides nothing. It leaked through four paths,
  including a bracketed-IPv6 carve-out and a tail search that both looked for a
  raw `:` only (CWE-532). (#68, #75)
- The HTTP server now caps total request-header size at 64 KiB instead of Go's
  1 MiB default, in both env-auth and gateway HTTP transport. Additionally, in
  gateway (multi-tenant HTTP) mode the caller-supplied `X-Centreon-Host` header is
  length-capped (2048 bytes) before it reaches host redaction. Previously an
  unauthenticated gateway request could send a ~1 MiB header that reached the
  credential-redaction path before any authentication check, costing tens of
  milliseconds and megabytes of allocation per request, an unauthenticated DoS
  lever. (#76)
- In gateway mode a caller-supplied `X-Centreon-Token` is now validated against
  Centreon before the per-request tool registry is built, so an unauthenticated
  caller can no longer force that build (measured at tens of thousands of
  allocations per request) with an arbitrary token. Successful validations are
  cached (until the token cache's TTL elapses or the entry is evicted) so a repeat
  caller pays no extra round-trip. The per-request registry rebuild for
  already-valid callers is tracked as a separate performance follow-up (#94). (#79)

## [1.0.0]

- Initial tagged release.

[Unreleased]: https://github.com/tphakala/centreon-mcp-go/compare/v2.1.0...HEAD
[2.1.0]: https://github.com/tphakala/centreon-mcp-go/compare/v2.0.1...v2.1.0
[2.0.1]: https://github.com/tphakala/centreon-mcp-go/compare/v2.0.0...v2.0.1
[2.0.0]: https://github.com/tphakala/centreon-mcp-go/compare/v1.0.0...v2.0.0
[1.0.0]: https://github.com/tphakala/centreon-mcp-go/releases/tag/v1.0.0
