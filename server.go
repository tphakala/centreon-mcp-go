package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/centreon-mcp-go/v2/tools"
	"golang.org/x/sync/errgroup"
)

const (
	// fullToolInstructions describes every tool; readOnlyToolInstructions only the
	// tools that read from Centreon, because the others are not listed in
	// read-only mode. instructionsFor adds the fence and safety sentences.
	fullToolInstructions = "Centreon MCP Server: read and manage a live Centreon monitoring platform. " +
		"Tool categories: centreon_monitoring_* for real-time host, service, resource, and metric status; " +
		"centreon_platform_status for aggregate platform health and centreon_connection_test for connectivity; " +
		"centreon_resource_* for bulk live-resource operations (acknowledge, remove an acknowledgement, downtime, comment, force check, submit result); " +
		"centreon_downtime_* and centreon_acknowledgement_* for per-resource downtime and acknowledgement management; " +
		"centreon_host_* and centreon_service_* for stored configuration of hosts, services, groups, categories, severities, and templates; " +
		"centreon_server_list, centreon_connector_list, centreon_command_*, and centreon_time_period_* for infrastructure objects; " +
		"centreon_poller_apply and centreon_poller_apply_all to push saved configuration to pollers; " +
		"centreon_user_*, centreon_contact_*, and centreon_user_filter_* for users and contacts; " +
		"centreon_notification_policy_* for notification policies."

	readOnlyToolInstructions = "Centreon MCP Server: read a live Centreon monitoring platform. " +
		"This server runs in read-only mode (MCP_READ_ONLY=true) and offers only tools that read from Centreon. " +
		"Tool categories: centreon_monitoring_* for real-time host, service, resource, and metric status; " +
		"centreon_platform_status for aggregate platform health and centreon_connection_test for connectivity; " +
		"centreon_downtime_* and centreon_acknowledgement_* for per-resource downtimes and acknowledgements; " +
		"centreon_host_* and centreon_service_* for stored configuration of hosts, services, groups, categories, severities, and templates; " +
		"centreon_server_list, centreon_connector_list, centreon_command_*, and centreon_time_period_* for infrastructure objects; " +
		"centreon_user_*, centreon_contact_*, and centreon_user_filter_* for users and contacts; " +
		"centreon_notification_policy_* for notification policies."

	dataTrustInstructions = "Data trust: read tools return free text that originates from monitored systems and their operators " +
		"(plugin output, host and service names, aliases, notes, comments, and macro values)."

	truncationInstructions = "A list page too large to return whole keeps its meta and its first items and adds \"omitted\": N, " +
		"the number of items left off its end; to see them, repeat the call with a smaller limit or a narrower search " +
		"(page numbers count limit items, so they shift when the limit changes). " +
		"Any other result too large to return whole, including a list page that cannot keep even its first item, " +
		"arrives inside the fence as a JSON object with \"truncated\": true and the full size in totalBytes; " +
		"for a list page that cannot keep even its first item, repeat the call with a narrower search."

	safetyInstructions = "Safety: tools whose descriptions end with 'Writes to Centreon.' mutate live monitoring state or stored configuration; " +
		"centreon_poller_apply_all reloads poller configuration platform-wide, and centreon_resource_submit and centreon_resource_check overwrite or force-refresh a resource's live status; " +
		"confirm operator intent before destructive actions."

	readTimeout       = 30 * time.Second
	readHeaderTimeout = 10 * time.Second
	writeTimeout      = 60 * time.Second
	idleTimeout       = 120 * time.Second
	shutdownTimeout   = 15 * time.Second
	tokenCacheTTL     = 50 * time.Minute
	httpClientTimeout = 30 * time.Second

	// maxHostHeaderBytes caps the length of the gateway X-Centreon-Host request
	// header. In gateway mode that header is attacker-controlled and reaches the
	// credential-redaction path (safeHost) before any authentication, so an
	// unbounded value turns an unauthenticated request into an O(len) redaction
	// cost (issue #76). A real Centreon base URL is a few hundred bytes. The value
	// is sourced from maxCachedHostLen (token_cache.go), the existing bound on a
	// retained host, so the two host-length limits share one source and cannot
	// drift apart.
	maxHostHeaderBytes = maxCachedHostLen
	// maxCredentialHeaderBytes caps each gateway credential header (X-Centreon-Token,
	// X-Centreon-Username, X-Centreon-Password). The values are hashed into the cache
	// key and sent to Centreon, and without a cap a caller could make each one as
	// large as maxHeaderBytes (issue #95). Centreon issues 64-character API and login
	// tokens (centreon/centreon dev-25.10.x, Encryption::generateRandomString) and its
	// widest token column is varchar(4096) (createTables.sql, security_token), so 4096
	// leaves headroom for any valid token behind a proxy or provider.
	maxCredentialHeaderBytes = 4096
	// maxHeaderBytes caps the total request-header size the HTTP server will parse,
	// replacing net/http's 1 MiB default (http.DefaultMaxHeaderBytes) with a value
	// 16x smaller. The MCP streamable-HTTP transport needs only a handful of small
	// headers, so 64 KiB is generous; oversized headers get a 431 before any
	// handler runs, so an unauthenticated caller cannot make the server buffer up to
	// a megabyte per request (issue #76).
	maxHeaderBytes = 64 << 10
	// maxRequestBodyBytes caps an MCP request body below the SDK's 4 MiB
	// mcp.DefaultMaxRequestBodyBytes. Tool inputs are small JSON, so 1 MiB is
	// generous; a larger body gets a 413.
	maxRequestBodyBytes = 1 << 20

	// maxRedirects caps a redirect chain, matching net/http's default policy that
	// noCrossHostRedirect replaces: installing a custom CheckRedirect removes the
	// stdlib's own 10-redirect cap, so the policy must re-impose one.
	maxRedirects = 10

	// mcpMethodHeader is the request header in which MCP clients name the JSON-RPC
	// method from protocol 2026-07-28 on, and methodServerDiscover is the
	// discovery method. go-sdk v1.9.0 exports neither (mcp/streamable_headers.go:28,
	// mcp/protocol.go:2415).
	mcpMethodHeader      = "Mcp-Method"
	methodServerDiscover = "server/discover"

	authModeEnv     = "env"
	authModeGateway = "gateway"
	transportStdio  = "stdio"
	transportHTTP   = "http"

	// shutdownLogoutTimeout bounds the best-effort logout of Centreon sessions on
	// graceful shutdown (both the env-mode shared client and the gateway token
	// cache). It is a budget separate from shutdownTimeout so a slow
	// httpServer.Shutdown cannot leave the logout with an already-expired context.
	shutdownLogoutTimeout = 10 * time.Second
	// gatewayLogoutConcurrency caps how many session logouts run at once during
	// the shutdown drain, so a large cache does not open thousands of sockets.
	gatewayLogoutConcurrency = 16
)

// buildServer creates an MCP server with all tools registered. displayHostName
// is the Centreon host the status and connection tools report; the caller must
// already have passed it through displayHost (which strips all userinfo), as
// buildServer does not sanitize. When readOnly is true, the tools that write to
// Centreon are hidden (see tools.NewRegistrar): they are neither listed nor
// callable, and a call gets the MCP unknown-tool error.
func buildServer(client *centreon.Client, logger *slog.Logger, displayHostName string, readOnly bool) *mcp.Server {
	r := tools.NewRegistrar(client, logger, displayHostName, readOnly)
	s := mcp.NewServer(
		&mcp.Implementation{Name: "centreon-mcp-go", Version: version},
		&mcp.ServerOptions{Instructions: instructionsFor(readOnly), SchemaCache: r.SchemaCache()},
	)
	r.Install(s)
	return s
}

// instructionsFor returns the server Instructions for the given mode. Read-only
// mode describes only the tools it exposes, and leaves out the safety sentence
// because that names tools the mode hides.
func instructionsFor(readOnly bool) string {
	parts := []string{fullToolInstructions}
	if readOnly {
		parts = []string{readOnlyToolInstructions}
	}
	parts = append(parts, dataTrustInstructions, tools.Fence().Instructions(), truncationInstructions)
	if !readOnly {
		parts = append(parts, safetyInstructions)
	}
	return strings.Join(parts, " ")
}

// noCrossHostRedirect is an http.Client CheckRedirect policy that refuses any
// redirect whose target host differs from the original request's host. The
// centreon client sets X-AUTH-TOKEN on every request, and Go does NOT strip
// custom headers on cross-origin redirects (unlike Authorization or Cookie), so
// without this guard a compromised or misconfigured Centreon host could redirect
// an API call to another origin and leak the session token (CWE-522).
//
// The comparison anchors on via[0] (the original request), so every hop must
// stay on the original host; a chain cannot be walked off-host one same-looking
// hop at a time. The host check compares Hostname() only, ignoring scheme and port, so
// same-host behaviours such as trailing-slash normalisation and an http->https
// upgrade keep working. The match is an exact hostname (case-insensitive),
// intentionally stricter than net/http's domain-or-subdomain rule: a redirect to
// a different subdomain is refused (fail-closed for a credential header).
//
// A chain that started on https must also stay on https: net/http copies every
// original header to the redirect target and strips only Authorization, Cookie
// and the like, and only across domains (net/http/client.go:700-705, go1.27.5),
// so following an https->http hop would send X-AUTH-TOKEN, and on a 307 or 308
// the request body, in cleartext (CWE-319). The check compares each target
// against via[0], so a later hop cannot drop to http either. A chain that
// started on http is left alone: the operator configured cleartext.
//
// net/http invokes CheckRedirect only while following a redirect, so via always
// holds at least the original request; the len(via)==0 guard is defensive
// against any future direct caller.
func noCrossHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	origin := via[0].URL.Hostname()
	if target := req.URL.Hostname(); !strings.EqualFold(target, origin) {
		// Wrap the sentinel so redact.Reason can classify this guard across the
		// *url.Error that http.Client.Do wraps it in, without importing this
		// package. The sentinel's own text still contains "cross-host redirect".
		return fmt.Errorf("%w from %q to %q", redact.ErrCrossHostRedirect, origin, target)
	}
	if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("%w from https to %q", redact.ErrInsecureRedirect, req.URL.Scheme)
	}
	return nil
}

// newHTTPClient builds the HTTP client shared by every Centreon request. It
// always installs noCrossHostRedirect so the X-AUTH-TOKEN header cannot leak
// across a cross-host redirect or an https to http downgrade (see that
// function). When allowSelfSigned is set it clones http.DefaultTransport and
// disables TLS verification for self-signed Centreon instances; cloning (rather
// than mutating the shared default) both avoids polluting other users of
// http.DefaultTransport and preserves settings like ForceAttemptHTTP2.
func newHTTPClient(allowSelfSigned bool) (*http.Client, error) {
	hc := &http.Client{
		Timeout:       httpClientTimeout,
		CheckRedirect: noCrossHostRedirect,
	}
	if allowSelfSigned {
		defaultTransport, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, fmt.Errorf("unexpected default transport type")
		}
		transport := defaultTransport.Clone()
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // user-requested self-signed cert support
		hc.Transport = transport
	}
	return hc, nil
}

// newCentreonClient creates a centreon.Client with the given config. In
// production httpClient is always the newHTTPClient product, so the cross-host
// redirect guard and shared timeout apply to every request; it may be nil in
// tests, in which case the dependency's default client (no redirect guard) is used.
//
// It reads only the auth credentials from cfg (Token, or Username/Password); the
// host comes from the host parameter. It deliberately does not read
// cfg.AllowSelfSigned: self-signed TLS is applied once on httpClient by
// newHTTPClient. Building a fresh per-client transport from that flag here would
// drop httpClient's cross-host redirect guard and reopen the X-AUTH-TOKEN leak
// (CWE-522, #36); if it must vary per client, clone httpClient and keep its
// CheckRedirect.
func newCentreonClient(host string, cfg *Config, logger *slog.Logger, httpClient *http.Client) (*centreon.Client, error) {
	opts := []centreon.Option{}
	if cfg.Token != "" {
		opts = append(opts, centreon.WithAPIToken(cfg.Token))
	} else {
		opts = append(opts, centreon.WithCredentials(cfg.Username, cfg.Password))
	}
	if logger != nil {
		opts = append(opts, centreon.WithLogger(logger))
	}
	if httpClient != nil {
		opts = append(opts, centreon.WithHTTPClient(httpClient))
	}
	return centreon.NewClient(host, opts...)
}

// checkCredentials confirms in one round trip that the platform is reachable
// and the configured credential is accepted, by reading GET /users/acl/actions,
// the same call the centreon_connection_test tool uses. That route sits behind
// Centreon's authenticated API firewall but its handler checks no API role
// (centreon/centreon tag release-onprem-20261101-25.10,
// src/Centreon/Application/Controller/UserController.php:41), so any valid
// credential passes, and it reads no monitoring data, unlike the realtime status
// aggregates, which can outlast httpClientTimeout on a large platform. It
// returns the raw client error so each caller can classify it for its own sink:
// redact.Reason for the startup error paths, the typed HTTPStatus check for
// the doctor subcommand. Callers must not print the raw error (CWE-532).
func checkCredentials(ctx context.Context, client *centreon.Client) error {
	_, err := client.CurrentUser.GetACLActions(ctx)
	return err
}

// warnIfAllowlistIneffective emits a startup warning when CENTREON_ALLOWED_HOSTS
// is configured but the effective mode will never consult it. The allowlist is
// only enforced in gateway mode (http transport with gateway auth); in every
// other mode a set value is silently a no-op, so without this signal an operator
// can believe they have restricted the reachable hosts when they have not. This
// is a least-surprise warning, not a security control: outside gateway mode
// there is no per-request X-Centreon-Host to restrict. It mirrors the gateway
// allowlist status lines emitted in runHTTP.
func warnIfAllowlistIneffective(cfg *Config, logger *slog.Logger) {
	if len(cfg.AllowedHosts) == 0 || gatewayMode(cfg) {
		return
	}
	logger.Warn("CENTREON_ALLOWED_HOSTS is set but is only enforced in gateway mode (AUTH_MODE=gateway with MCP_TRANSPORT=http); it has no effect with the current transport/auth mode",
		"transport", cfg.Transport, "authMode", cfg.AuthMode)
}

// authenticatedBootClient builds the client for cfg.Host and checks its
// credential before the server starts. Password mode logs in. Token mode performs
// no login, so an invalid or expired token would otherwise surface only on the
// first tool call; checkCredentials validates it here so startup fails fast
// (issue #82). Errors carry only redact.Reason classifications, never the raw
// client error. In password mode the caller owns logging the session out.
func authenticatedBootClient(ctx context.Context, cfg *Config, logger *slog.Logger, httpClient *http.Client) (*centreon.Client, error) {
	client, err := newCentreonClient(cfg.Host, cfg, logger, httpClient)
	if err != nil {
		return nil, fmt.Errorf("creating centreon client for host %s: %s", safeHost(cfg.Host), redact.Reason(err))
	}
	if cfg.Token == "" {
		if err := client.Login(ctx); err != nil {
			return nil, fmt.Errorf("centreon login failed (host %s): %s", safeHost(cfg.Host), redact.Reason(err))
		}
		logger.Info("centreon client authenticated", "host", safeHost(cfg.Host))
		return client, nil
	}
	if err := checkCredentials(ctx, client); err != nil {
		return nil, fmt.Errorf("centreon token validation failed (host %s): %s", safeHost(cfg.Host), redact.Reason(err))
	}
	logger.Info("centreon token validated", "host", safeHost(cfg.Host))
	return client, nil
}

// run starts the server with the configured transport.
func run(ctx context.Context, cfg *Config, logger *slog.Logger) error {
	logger.Info("centreon-mcp-go starting", "version", version, "transport", cfg.Transport, "readOnly", cfg.ReadOnly)
	warnIfAllowlistIneffective(cfg, logger)

	// One HTTP client, shared across all requests. It always installs the
	// cross-host redirect guard (X-AUTH-TOKEN must not leak, CWE-522) and, when
	// configured, self-signed TLS support. Building it here means every mode
	// (stdio, env HTTP, gateway per-request, shutdown logout) gets the guard.
	httpClient, err := newHTTPClient(cfg.AllowSelfSigned)
	if err != nil {
		return fmt.Errorf("creating HTTP client: %w", err)
	}

	switch cfg.Transport {
	case transportStdio:
		return runStdio(ctx, cfg, logger, httpClient, &mcp.StdioTransport{})
	case transportHTTP:
		return runHTTP(ctx, cfg, logger, httpClient)
	default:
		return fmt.Errorf("unknown transport %q: expected \"stdio\" or \"http\"", cfg.Transport)
	}
}

// runStdio starts the MCP server on the given transport (mcp.StdioTransport in
// production; an in-memory transport in tests). Taking the transport as a parameter
// keeps the stdio display sink testable end to end without mutating the process's
// os.Stdin/os.Stdout.
func runStdio(ctx context.Context, cfg *Config, logger *slog.Logger, httpClient *http.Client, transport mcp.Transport) error {
	client, err := authenticatedBootClient(ctx, cfg, logger, httpClient)
	if err != nil {
		return err
	}
	if cfg.Token == "" {
		defer logoutClientBounded(ctx, client, logger)
	}

	s := buildServer(client, logger, displayHost(cfg.Host), cfg.ReadOnly)
	logger.Info("centreon-mcp-go ready", "transport", "stdio")
	return s.Run(ctx, transport)
}

// logoutClientBounded logs client out during shutdown on a fresh, cancel-immune,
// time-bounded context. It is the stdio counterpart to gracefulShutdown's
// shared-client logout: the ctx passed to runStdio is cancelled on shutdown, so the
// logout runs on context.WithoutCancel to survive that cancellation, but it must
// still be bounded by shutdownLogoutTimeout so an unreachable or hung Centreon
// cannot block process exit (issue #38).
//
// It debug-logs and swallows its own logout error so best-effort cleanup never
// fails the process, and logs success at info to match gracefulShutdown's
// shared-client path and pair with runStdio's login-success line. It reuses the
// logger-bearing client from runStdio (like gracefulShutdown's shared client,
// unlike logoutCachedToken's nil-logger client), so a failing shutdown logout can
// still surface a line from the centreon client's own request logging.
func logoutClientBounded(ctx context.Context, client *centreon.Client, logger *slog.Logger) {
	logoutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownLogoutTimeout)
	defer cancel()
	if err := client.Logout(logoutCtx); err != nil {
		logger.Debug("centreon client logout failed", "error", redact.Reason(err))
	} else {
		logger.Info("centreon client logged out")
	}
}

// runHTTP starts the MCP server over HTTP.
func runHTTP(ctx context.Context, cfg *Config, logger *slog.Logger, httpClient *http.Client) error {
	var sharedClient *centreon.Client
	var tokenCache *TokenCache
	// envDisplayHost is the redacted host the tools report in env mode; computed
	// once here rather than per request. In gateway mode the per-request host is
	// used instead (see gatewayServer), so this stays empty.
	var envDisplayHost string

	if !gatewayMode(cfg) {
		client, err := authenticatedBootClient(ctx, cfg, logger, httpClient)
		if err != nil {
			return err
		}
		sharedClient = client
		envDisplayHost = displayHost(cfg.Host)
	} else {
		tokenCache = NewTokenCache(tokenCacheTTL)
		if len(cfg.AllowedHosts) == 0 {
			logger.Warn("gateway: no host allowlist configured; X-Centreon-Host accepts any value (set CENTREON_ALLOWED_HOSTS to restrict)")
		} else {
			logger.Info("gateway: host allowlist active", "count", len(cfg.AllowedHosts))
		}
	}

	mcpHandler := newMCPHandler(serverSource(cfg, sharedClient, envDisplayHost, tokenCache, logger, httpClient), logger, cfg.SessionTimeout)

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpHandler)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]string{
			"status":    "ok",
			"transport": transportHTTP,
			"authMode":  cfg.AuthMode,
			"version":   version,
		}); err != nil {
			logger.Debug("health response not written", "error", redact.Reason(err))
		}
	})

	addr := net.JoinHostPort(cfg.HTTPHost, strconv.Itoa(cfg.HTTPPort))
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadTimeout:       readTimeout,
		ReadHeaderTimeout: readHeaderTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}

	// serveCtx lets the shutdown goroutine run cleanup on a ListenAndServe startup
	// error (e.g. a failed bind) as well as on a signal. In env mode the shared
	// client has already logged in by this point, so that session must still be
	// logged out even if the listener never comes up.
	serveCtx, cancelServe := context.WithCancel(ctx)
	defer cancelServe()

	shutdownDone := make(chan struct{})
	go gracefulShutdown(serveCtx, httpServer, sharedClient, tokenCache, cfg, logger, httpClient, shutdownDone)

	logger.Info("centreon-mcp-go HTTP server listening", "addr", addr, "authMode", cfg.AuthMode, "sessionTimeout", cfg.SessionTimeout.String())
	err := httpServer.ListenAndServe()
	if !errors.Is(err, http.ErrServerClosed) {
		// A startup error (e.g. a failed bind) returns here without ctx being
		// cancelled. Signal the shutdown goroutine so it still runs cleanup (an
		// env-mode client may already be logged in), wait for it, then return err.
		cancelServe()
		<-shutdownDone
		return err
	}
	// ListenAndServe returns ErrServerClosed as soon as Shutdown is *called*, not
	// when it completes. Wait for the shutdown goroutine so in-flight requests are
	// drained and cached sessions are logged out before the process exits.
	<-shutdownDone
	return nil
}

// gracefulShutdown waits for serveCtx to be cancelled (a signal or a startup
// error), shuts the HTTP server down, then logs out the Centreon sessions the
// server holds: the env-mode shared client or every session in the gateway token
// cache. It closes done when finished so runHTTP can wait for cleanup before
// returning.
func gracefulShutdown(serveCtx context.Context, httpServer *http.Server, sharedClient *centreon.Client, tokenCache *TokenCache, cfg *Config, logger *slog.Logger, httpClient *http.Client, done chan<- struct{}) {
	defer close(done)
	<-serveCtx.Done()

	shutdownCtx, cancelShutdown := context.WithTimeout(context.WithoutCancel(serveCtx), shutdownTimeout)
	defer cancelShutdown()
	_ = httpServer.Shutdown(shutdownCtx)

	// Best-effort session logout runs on a budget separate from Shutdown's, so a
	// slow Shutdown cannot leave the logout with an already-expired context. Both
	// modes use it, so the two paths stay consistent. Shutdown has waited only up to
	// shutdownTimeout; if it timed out, a straggler request may still hold a cached
	// token, but the process is exiting, so logging it out is acceptable.
	logoutCtx, cancelLogout := context.WithTimeout(context.WithoutCancel(serveCtx), shutdownLogoutTimeout)
	defer cancelLogout()

	if sharedClient != nil && cfg.Token == "" {
		if err := sharedClient.Logout(logoutCtx); err != nil {
			logger.Debug("centreon client logout failed", "error", redact.Reason(err))
		} else {
			logger.Info("centreon client logged out")
		}
	}
	if tokenCache != nil {
		drainAndLogout(logoutCtx, tokenCache, logger, httpClient)
	}
}

// newMCPHandler serves the MCP streamable-HTTP endpoint, capping request bodies
// at maxRequestBodyBytes. go-sdk v1.9.0 calls build once for each POST without
// Mcp-Session-Id that passes its request checks, except discover (below), to
// create that session (mcp/streamable.go:686); a nil result answers 400 and
// creates none (:687-693).
// Requests that carry a session ID never call build. That holds only while the
// handler stays stateful: a Stateless handler calls build for every POST that
// passes those checks, with or without a session ID (mcp/streamable.go:437).
//
// A session that receives no POST for sessionTimeout is closed by the SDK, which
// pauses the clock while a POST for the session is in flight and restarts it when
// the last one finishes (mcp/streamable.go:98-134, :756-761). A GET stream does
// not count as activity (:608-630). Zero disables expiry (:183-189). Closing a
// session does not log out of Centreon or touch the gateway token cache.
//
// A session-less POST whose Mcp-Method header is server/discover is answered 400
// without calling build, so it costs no credential check and no registry build.
// While the handler is stateful it serves only protocol versions before
// 2026-07-28 (mcp/streamable.go:916-924), so discover could only report those,
// and the go-sdk client falls back to initialize when discover fails
// (mcp/client.go:374-379, mcp/streamable.go:2588-2596). The header can only cause
// a refusal: a session-less POST that carries it is refused whatever its body
// says, and a discover without it is handled like any other session-creating
// POST. If a later SDK serves 2026-07-28 on a stateful transport, revisit this
// decline.
func newMCPHandler(build func(*http.Request) *mcp.Server, logger *slog.Logger, sessionTimeout time.Duration) http.Handler {
	getServer := func(r *http.Request) *mcp.Server {
		if r.Header.Get(mcpMethodHeader) == methodServerDiscover {
			logger.Debug("mcp: declined server/discover; the client continues with initialize")
			return nil
		}
		return build(r)
	}
	return mcp.NewStreamableHTTPHandler(getServer, &mcp.StreamableHTTPOptions{
		Logger:              logger,
		MaxRequestBodyBytes: maxRequestBodyBytes,
		SessionTimeout:      sessionTimeout,
	})
}

// envServerBuiltMsg is logged once when serverSource builds the env-mode server.
const envServerBuiltMsg = "mcp: built the env-mode server once; every session shares it"

// serverSource returns the build callback newMCPHandler calls for each
// session-creating request. In env mode every session would get an identical
// server (one shared client, one display host, one read-only setting), so the
// server and its tool registry are built once here and returned for every
// session, and the build is logged once at Info (envServerBuiltMsg); go-sdk
// documents that getServer may return the same server many times
// (mcp/streamable.go:285-287, v1.9.1). In gateway mode each session is still
// built from its own request headers by gatewayServer (#94).
func serverSource(cfg *Config, sharedClient *centreon.Client, envDisplayHost string, tokenCache *TokenCache, logger *slog.Logger, httpClient *http.Client) func(*http.Request) *mcp.Server {
	if !gatewayMode(cfg) {
		srv := buildServer(sharedClient, logger, envDisplayHost, cfg.ReadOnly)
		logger.Info(envServerBuiltMsg)
		return func(*http.Request) *mcp.Server { return srv }
	}
	return func(r *http.Request) *mcp.Server {
		return gatewayServer(r, cfg, tokenCache, logger, httpClient)
	}
}

// gatewayServer creates an MCP server from gateway headers. It runs once per
// session-creating request (see newMCPHandler), authenticating the caller.
func gatewayServer(r *http.Request, cfg *Config, tokenCache *TokenCache, logger *slog.Logger, httpClient *http.Client) *mcp.Server {
	host := r.Header.Get("X-Centreon-Host")
	username := r.Header.Get("X-Centreon-Username")
	password := r.Header.Get("X-Centreon-Password")
	token := r.Header.Get("X-Centreon-Token")

	if host == "" {
		logger.Error("gateway: missing X-Centreon-Host header")
		return nil
	}

	if !gatewayHeadersWithinBounds(host, username, password, token, logger) {
		return nil
	}

	if !hostAllowed(host, cfg.AllowedHosts) {
		logger.Error("gateway: host not in allowlist", "host", safeHost(host))
		return nil
	}

	if err := validateHostScheme(host, cfg.AllowHTTP); err != nil {
		logger.Error("gateway: host rejected", "host", safeHost(host), "error", err)
		return nil
	}

	gwCfg := &Config{}

	switch {
	case token != "":
		gwCfg.Token = token
	case username != "" && password != "":
		if cached, ok := tokenCache.Get(host, username, password); ok {
			logger.Debug("gateway: using cached token", "host", safeHost(host))
			gwCfg.Token = cached
		} else {
			gwCfg.Username = username
			gwCfg.Password = password
		}
	default:
		logger.Error("gateway: missing credentials", "host", safeHost(host))
		return nil
	}

	client, err := newCentreonClient(host, gwCfg, logger, httpClient)
	if err != nil {
		logger.Error("gateway: failed to create client", "host", safeHost(host), "error", redact.Reason(err))
		return nil
	}

	if gwCfg.Token == "" {
		if err := client.Login(r.Context()); err != nil {
			logger.Error("gateway: authentication failed", "host", safeHost(host), "error", redact.Reason(err))
			return nil
		}
		// Cache the token for subsequent requests
		if tok := client.Token(); tok != "" {
			tokenCache.Set(host, username, password, tok)
			logger.Debug("gateway: cached token after login", "host", safeHost(host))
		}
	}

	// A caller-supplied token (token != "") skips the password login above, so
	// nothing has authenticated it yet. Validate it before building the per-request
	// tool registry, so an unauthenticated caller cannot force a registry build with
	// an arbitrary token (issue #79). Anchor on the request header token, NOT
	// gwCfg.Token: a token minted by our own password login (the cache path above)
	// is already trusted and must not be revalidated.
	if token != "" && !validateGatewayToken(r.Context(), tokenCache, client, host, token, logger) {
		return nil
	}

	logger.Debug("gateway: created per-request client", "host", safeHost(host))
	return buildServer(client, logger, displayHost(host), cfg.ReadOnly)
}

// gatewayHeadersWithinBounds reports whether the gateway headers that reach
// hashing, redaction or Centreon are within their length caps, logging the first
// violation. It runs BEFORE any of that work. The host is bounded before it reaches
// safeHost, hostAllowed or any other work: safeHost's redaction cost scales with
// input length, and this runs on an unauthenticated request, so an unbounded header
// is a DoS lever (issue #76). The credential headers are bounded for the same
// reason, before they are hashed into the cache key or sent to Centreon (issue #95).
// Only the header name and the length are logged, never the (potentially huge)
// value, which is the cost being defended against.
func gatewayHeadersWithinBounds(host, username, password, token string, logger *slog.Logger) bool {
	if len(host) > maxHostHeaderBytes {
		logger.Error("gateway: X-Centreon-Host header too long", "len", len(host), "max", maxHostHeaderBytes)
		return false
	}
	for _, h := range []struct{ name, value string }{
		{"X-Centreon-Token", token},
		{"X-Centreon-Username", username},
		{"X-Centreon-Password", password},
	} {
		if len(h.value) > maxCredentialHeaderBytes {
			logger.Error("gateway: "+h.name+" header too long", "len", len(h.value), "max", maxCredentialHeaderBytes)
			return false
		}
	}
	return true
}

// validateGatewayToken authenticates a caller-supplied gateway token against
// Centreon before the per-request tool registry is built (issue #79), returning
// false if it fails. A successful validation is remembered in tokenCache so a repeat
// caller does not pay an upstream round-trip per request; the entry uses an EMPTY
// stored token as a "validated" sentinel. The empty value is deliberate: it is the
// token PARAMETER that carries the cache key, and at shutdown drainAndLogout drops
// entries with an empty stored token before any logout (logoutCachedToken also
// refuses an empty token), so this caller-owned API token is never logged out from
// under its owner. Do not "simplify" by storing the token itself: that would make shutdown
// try to log out a token we do not own.
func validateGatewayToken(ctx context.Context, tokenCache *TokenCache, client *centreon.Client, host, token string, logger *slog.Logger) bool {
	if _, ok := tokenCache.Get(host, "", token); ok {
		return true
	}
	if err := checkCredentials(ctx, client); err != nil {
		logger.Error("gateway: token validation failed", "host", safeHost(host), "error", redact.Reason(err))
		return false
	}
	tokenCache.Set(host, "", token, "")
	logger.Debug("gateway: token validated", "host", safeHost(host))
	return true
}

// hostAllowed reports whether host may be used in gateway mode. An empty
// allowlist disables the check and accepts any host. Otherwise the host must
// match an allowlist entry exactly. The comparison uses the raw header value
// (net/http already strips surrounding whitespace from header values) so the
// value that is validated here is identical to the one used to build the client.
func hostAllowed(host string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	return slices.Contains(allowed, host)
}

// drainAndLogout empties the gateway token cache and logs out each cached
// Centreon session. It runs only during graceful shutdown, after
// httpServer.Shutdown has returned. Shutdown has waited up to shutdownTimeout for
// in-flight handlers; if it did not time out, no request still holds any of these
// tokens and logging them out cannot break a live request. Logouts run
// concurrently, bounded by gatewayLogoutConcurrency and by ctx; once ctx is done
// the loop stops spawning further attempts that would only fail immediately.
// Entries with an empty stored token are validated caller tokens (see
// validateGatewayToken): they are dropped without a logout and are not counted in
// the final log line, which is not written when no session was cached.
func drainAndLogout(ctx context.Context, tc *TokenCache, logger *slog.Logger, httpClient *http.Client) {
	tokens := slices.DeleteFunc(tc.Drain(), func(ct CachedToken) bool { return ct.Token == "" })
	if len(tokens) == 0 {
		return
	}

	var g errgroup.Group
	g.SetLimit(gatewayLogoutConcurrency)
	for _, ct := range tokens {
		if ctx.Err() != nil {
			break
		}
		g.Go(func() error {
			logoutCachedToken(ctx, ct.Host, ct.Token, logger, httpClient)
			return nil
		})
	}
	_ = g.Wait()
	logger.Info("gateway: token cache drained", "count", len(tokens))
}

// logoutCachedToken best-effort invalidates a single cached gateway session by
// building a token-authenticated client for its host and calling Logout, which
// sends the token as X-AUTH-TOKEN to the Centreon logout endpoint. Failures are
// logged at debug and swallowed: shutdown cleanup must never fail the process.
// The cleanup client is built WITHOUT the shared logger on purpose: the centreon
// client logs every failed request at Error, so on a cancelled or failing
// shutdown logout it would emit dependency-layer Error noise that contradicts
// this function's own debug-and-swallow handling.
func logoutCachedToken(ctx context.Context, host, token string, logger *slog.Logger, httpClient *http.Client) {
	if token == "" {
		return
	}
	gwCfg := &Config{Token: token}
	client, err := newCentreonClient(host, gwCfg, nil, httpClient)
	if err != nil {
		logger.Debug("gateway: failed to build client for token logout", "host", safeHost(host), "error", redact.Reason(err))
		return
	}
	if err := client.Logout(ctx); err != nil {
		logger.Debug("gateway: token logout failed", "host", safeHost(host), "error", redact.Reason(err))
		return
	}
	logger.Debug("gateway: logged out cached token", "host", safeHost(host))
}
