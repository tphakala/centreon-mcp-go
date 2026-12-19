package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"

	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/ruori/mcptest"
)

// credentialProbeRoute is the fake-Centreon route checkCredentials and
// centreon_connection_test read.
const credentialProbeRoute = "GET /centreon/api/latest/users/acl/actions"

// writeJSON encodes v as a fake Centreon response and reports an encode
// error through t.
func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encode fake response: %v", err)
	}
}

func TestHostAllowed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		host    string
		allowed []string
		want    bool
	}{
		{"nil allowlist accepts any host", "https://any.example.com", nil, true},
		{"empty allowlist accepts any host", "https://any.example.com", []string{}, true},
		{"host present in allowlist", "https://centreon.example.com", []string{"https://centreon.example.com"}, true},
		{"host present among several", "https://b.example.com", []string{"https://a.example.com", "https://b.example.com"}, true},
		{"host absent from allowlist", "https://evil.example.com", []string{"https://centreon.example.com"}, false},
		{"exact match rejects surrounding whitespace", "  https://centreon.example.com  ", []string{"https://centreon.example.com"}, false},
		{"match is case-sensitive", "https://Centreon.Example.com", []string{"https://centreon.example.com"}, false},
		{"empty host with non-empty allowlist is rejected", "", []string{"https://centreon.example.com"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := hostAllowed(tt.host, tt.allowed); got != tt.want {
				t.Errorf("hostAllowed(%q, %v) = %v, want %v", tt.host, tt.allowed, got, tt.want)
			}
		})
	}
}

// TestGatewayServer_HostAllowlist exercises the enforcement point itself, not just
// the hostAllowed helper: gatewayServer must reject a host off the allowlist and a
// cleartext scheme, and admit an allowed one. Since #79 an accepted host must answer
// the token-validation read, so the accept cases point at a fake that accepts any
// token. The reject cases assert on the specific rejection-reason LOG, not only a
// nil server: deleting the allowlist or scheme check would fall through to token
// validation, which also returns nil against the unreachable reject host, so a bare
// nil check could not tell the two rejections apart (or catch either check's
// removal).
func TestGatewayServer_HostAllowlist(t *testing.T) {
	cache := NewTokenCache(time.Minute)

	// A fake Centreon that accepts any token, so the accept cases reach a real
	// (loopback http, hence AllowHTTP) host and clear token validation.
	mux := http.NewServeMux()
	mux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(mux)
	defer fake.Close()

	discard := slog.New(slog.DiscardHandler)
	newReq := func(host string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
		r.Header.Set("X-Centreon-Host", host)
		r.Header.Set("X-Centreon-Token", "dummy-token")
		return r
	}

	t.Run("host not in allowlist is rejected", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		cfg := &Config{AllowedHosts: []string{"https://allowed.example.com"}}
		if s := gatewayServer(newReq("https://evil.example.com"), cfg, cache, logger, nil); s != nil {
			t.Error("expected nil server for host not in allowlist, got non-nil")
		}
		if !strings.Contains(buf.String(), "not in allowlist") {
			t.Errorf("expected the allowlist-rejection log (deleting the allowlist check must be caught here), got: %s", buf.String())
		}
	})

	t.Run("host in allowlist is accepted", func(t *testing.T) {
		cfg := &Config{AllowHTTP: true, AllowedHosts: []string{fake.URL}}
		if s := gatewayServer(newReq(fake.URL), cfg, cache, discard, nil); s == nil {
			t.Error("expected non-nil server for allowed host, got nil")
		}
	})

	t.Run("empty allowlist accepts any host", func(t *testing.T) {
		cfg := &Config{AllowHTTP: true}
		if s := gatewayServer(newReq(fake.URL), cfg, cache, discard, nil); s == nil {
			t.Error("expected non-nil server when allowlist is empty, got nil")
		}
	})

	t.Run("http host rejected when AllowHTTP is false", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		cfg := &Config{}
		if s := gatewayServer(newReq("http://plain.example.com"), cfg, cache, logger, nil); s != nil {
			t.Error("expected nil server for cleartext http host without CENTREON_ALLOW_HTTP, got non-nil")
		}
		if !strings.Contains(buf.String(), "host rejected") {
			t.Errorf("expected the scheme-rejection log (deleting the scheme check must be caught here), got: %s", buf.String())
		}
	})

	t.Run("http host accepted when AllowHTTP is true", func(t *testing.T) {
		cfg := &Config{AllowHTTP: true}
		if s := gatewayServer(newReq(fake.URL), cfg, cache, discard, nil); s == nil {
			t.Error("expected non-nil server for http host with CENTREON_ALLOW_HTTP, got nil")
		}
	})
}

// TestGatewayServer_RejectsOversizedHostHeader pins issue #76: gatewayServer must
// reject an X-Centreon-Host header longer than maxHostHeaderBytes BEFORE it reaches
// safeHost or any credential handling, and must never log the host content (logging
// even a "redacted" oversized host is the O(len) redaction cost the cap exists to
// defend against). Input shapes are varied deliberately (padding location, escape
// placement, allowlisted vs not) because this file's history shows a single fixed
// shape lets fail-open bugs survive a sabotage pass.
func TestGatewayServer_RejectsOversizedHostHeader(t *testing.T) {
	t.Parallel()

	const marker = "oversized-host-marker-must-not-be-logged"

	newReq := func(host string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
		r.Header.Set("X-Centreon-Host", host)
		r.Header.Set("X-Centreon-Token", "dummy-token")
		return r
	}

	tests := []struct {
		name        string
		host        string
		allowlisted bool
	}{
		{
			name: "just over the cap, padding in path, escape at end",
			host: "https://" + marker + ".example.com/" + strings.Repeat("a", maxHostHeaderBytes) + "%",
		},
		{
			name: "one megabyte, padding in query, escape mid-string",
			host: "https://" + marker + ".example.com/?q=" + strings.Repeat("b", 512<<10) + "%25" + strings.Repeat("c", 512<<10),
		},
		{
			// The host equals an allowlist entry: without the length gate the flow
			// would reach hostAllowed (true) and build a server, so this pins that the
			// cap precedes the allowlist check.
			name:        "oversized host that is on the allowlist is still rejected",
			host:        "https://" + marker + ".example.com/" + strings.Repeat("d", maxHostHeaderBytes),
			allowlisted: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if len(tt.host) <= maxHostHeaderBytes {
				t.Fatalf("test host is not oversized: len=%d cap=%d", len(tt.host), maxHostHeaderBytes)
			}
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			cache := NewTokenCache(time.Minute)

			cfg := &Config{}
			if tt.allowlisted {
				cfg.AllowedHosts = []string{tt.host}
			}

			if srv := gatewayServer(newReq(tt.host), cfg, cache, logger, nil); srv != nil {
				t.Fatal("expected nil server for oversized X-Centreon-Host, got non-nil")
			}
			if out := buf.String(); strings.Contains(out, marker) {
				t.Errorf("oversized host content must not be logged (DoS cost / CWE-532), got: %s", out)
			}
		})
	}
}

// TestGatewayServer_RejectsOversizedCredentialHeaders pins issue #95: the gateway
// credential headers (token, username, password) are hashed into the cache key
// and sent to Centreon, so each is capped at maxCredentialHeaderBytes before any
// of that. An oversized value must produce no request to Centreon and must never
// be logged; a value exactly at the cap must still reach Centreon.
func TestGatewayServer_RejectsOversizedCredentialHeaders(t *testing.T) {
	t.Parallel()

	const marker = "oversized-credential-marker-must-not-be-logged"
	pad := func(n int) string { return marker + strings.Repeat("x", n-len(marker)) }

	tests := []struct {
		name      string
		header    string
		value     string
		wantReach bool
	}{
		{"token over the cap", "X-Centreon-Token", pad(maxCredentialHeaderBytes + 1), false},
		{"token at the cap", "X-Centreon-Token", pad(maxCredentialHeaderBytes), true},
		{"username over the cap", "X-Centreon-Username", pad(maxCredentialHeaderBytes + 1), false},
		{"username at the cap", "X-Centreon-Username", pad(maxCredentialHeaderBytes), true},
		{"password over the cap", "X-Centreon-Password", pad(maxCredentialHeaderBytes + 1), false},
		{"password at the cap", "X-Centreon-Password", pad(maxCredentialHeaderBytes), true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var hits atomic.Int32
			fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				writeJSON(t, w, map[string]any{})
			}))
			defer fake.Close()

			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
			r.Header.Set("X-Centreon-Host", fake.URL)
			switch tt.header {
			case "X-Centreon-Token":
			case "X-Centreon-Username":
				r.Header.Set("X-Centreon-Password", "pw")
			default:
				r.Header.Set("X-Centreon-Username", "admin")
			}
			r.Header.Set(tt.header, tt.value)

			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			cfg := &Config{AllowHTTP: true, AllowedHosts: []string{fake.URL}}
			srv := gatewayServer(r, cfg, NewTokenCache(time.Minute), logger, nil)

			out := buf.String()
			if strings.Contains(out, marker) {
				t.Errorf("header value must never be logged, got: %s", out)
			}
			tooLong := strings.Contains(out, tt.header+" header too long")
			if tt.wantReach {
				if tooLong || hits.Load() == 0 {
					t.Errorf("a value at the cap must reach Centreon: tooLong=%v hits=%d log=%s", tooLong, hits.Load(), out)
				}
				return
			}
			if srv != nil || !tooLong || hits.Load() != 0 {
				t.Errorf("oversized %s: server=%v tooLong=%v hits=%d (want nil, true, 0) log=%s", tt.header, srv != nil, tooLong, hits.Load(), out)
			}
		})
	}
}

// TestRunHTTP_RejectsOversizedRequestHeaders pins issue #76: runHTTP must set
// MaxHeaderBytes so the server answers a request whose headers exceed the cap with
// 431 instead of buffering up to Go's 1 MiB default. The oversize is placed in a
// single header in one subtest and spread across many in another, since
// MaxHeaderBytes bounds the TOTAL header size, not one field.
func TestRunHTTP_RejectsOversizedRequestHeaders(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	port := freePort(t)
	cfg := &Config{
		Host:      "https://unused.example.com", // required field; unused in gateway mode
		Transport: transportHTTP,
		AuthMode:  authModeGateway,
		HTTPHost:  "127.0.0.1",
		HTTPPort:  port,
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- runHTTP(ctx, cfg, logger, nil) }()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitForHealth(t, base+"/health")

	tests := []struct {
		name    string
		setHdrs func(*http.Request)
	}{
		{
			name: "bulk in one X-Centreon-Host header",
			setHdrs: func(r *http.Request) {
				r.Header.Set("X-Centreon-Host", strings.Repeat("z", maxHeaderBytes+(8<<10)))
			},
		},
		{
			name: "bulk spread across many headers",
			setHdrs: func(r *http.Request) {
				chunk := strings.Repeat("z", 8<<10)
				for i := 0; i < (maxHeaderBytes/(8<<10))+2; i++ {
					r.Header.Set(fmt.Sprintf("X-Junk-%d", i), chunk)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", http.NoBody)
			if err != nil {
				t.Fatalf("build request: %v", err)
			}
			tt.setHdrs(req)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
				t.Errorf("expected 431 for oversized headers, got %d", resp.StatusCode)
			}
		})
	}

	// A normal request stays under the cap and still succeeds.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", http.NoBody)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("normal /health request should return 200, got %d", resp.StatusCode)
	}

	cancel()
	waitRunReturn(t, errCh, "runHTTP")
}

// TestGatewayServer_HostCapBoundaryIsExclusive pins that the #76 length gate is
// '>', not '>=': a host of exactly maxHostHeaderBytes must pass the gate. We prove
// it passed by observing that it reaches the NEXT check (the allowlist) rather than
// the "header too long" rejection.
func TestGatewayServer_HostCapBoundaryIsExclusive(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	host := "https://boundary.example.com/"
	host += strings.Repeat("a", maxHostHeaderBytes-len(host))
	if len(host) != maxHostHeaderBytes {
		t.Fatalf("host must be exactly the cap: len=%d cap=%d", len(host), maxHostHeaderBytes)
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
	req.Header.Set("X-Centreon-Host", host)
	req.Header.Set("X-Centreon-Token", "tok")

	// A non-empty allowlist that does NOT contain the host, so the expected outcome
	// past the length gate is an allowlist rejection.
	cfg := &Config{AllowedHosts: []string{"https://a-different-allowed-host.example.com"}}
	if s := gatewayServer(req, cfg, NewTokenCache(time.Minute), logger, nil); s != nil {
		t.Fatal("expected nil (rejected by allowlist), got non-nil")
	}

	out := buf.String()
	if strings.Contains(out, "too long") {
		t.Errorf("a host of exactly the cap must NOT trip the length gate, got: %s", out)
	}
	if !strings.Contains(out, "not in allowlist") {
		t.Errorf("a host of exactly the cap should reach the allowlist check, got: %s", out)
	}
}

// TestGatewayServer_ValidatesTokenBeforeBuild pins issue #79: a caller-supplied
// X-Centreon-Token must be validated against Centreon BEFORE gatewayServer builds
// the (expensive) tool registry, so an unauthenticated caller cannot force a
// per-request registry build. Inputs are varied (token value, allowlist state) so
// no single hidden constant carries the test.
func TestGatewayServer_ValidatesTokenBeforeBuild(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	const goodToken = "valid-tok-3"

	var probeHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, r *http.Request) {
		probeHits.Add(1)
		if r.Header.Get("X-AUTH-TOKEN") != goodToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(mux)
	defer fake.Close()

	newReq := func(token string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
		r.Header.Set("X-Centreon-Host", fake.URL)
		r.Header.Set("X-Centreon-Token", token)
		return r
	}

	tests := []struct {
		name      string
		token     string
		allowlist []string
		wantNil   bool
	}{
		{"bad token is rejected before build (empty allowlist)", "wrong-tok", nil, true},
		{"bad token rejected even when the host is allowlisted", "another-wrong-tok", []string{fake.URL}, true},
		{"valid token builds a server", goodToken, []string{fake.URL}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			probeHits.Store(0)
			cfg := &Config{AllowHTTP: true, AllowedHosts: tt.allowlist}
			s := gatewayServer(newReq(tt.token), cfg, NewTokenCache(time.Minute), logger, nil)
			if tt.wantNil && s != nil {
				t.Fatal("expected nil server for a token that fails validation, got non-nil")
			}
			if !tt.wantNil && s == nil {
				t.Fatal("expected non-nil server for a valid token, got nil")
			}
			if got := probeHits.Load(); got != 1 {
				t.Errorf("expected exactly one token-validation read against Centreon, got %d", got)
			}
		})
	}
}

// TestGatewayServer_CachesTokenValidation pins the perf half of the #79 containment:
// a repeated valid token reuses the cached validation and does NOT re-hit Centreon,
// while a DISTINCT token validates separately (the token is part of the cache key,
// guarding the fail-open shape where the cache would match any token).
func TestGatewayServer_CachesTokenValidation(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	const (
		tokA = "cache-tok-A"
		tokB = "cache-tok-B"
	)

	var probeHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, r *http.Request) {
		probeHits.Add(1)
		if tok := r.Header.Get("X-AUTH-TOKEN"); tok != tokA && tok != tokB {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(mux)
	defer fake.Close()

	cfg := &Config{AllowHTTP: true}
	cache := NewTokenCache(time.Minute)

	newReq := func(token string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
		r.Header.Set("X-Centreon-Host", fake.URL)
		r.Header.Set("X-Centreon-Token", token)
		return r
	}

	// Same token twice: the second request reuses the cached validation.
	if s := gatewayServer(newReq(tokA), cfg, cache, logger, nil); s == nil {
		t.Fatal("request 1: expected non-nil server for a valid token")
	}
	if s := gatewayServer(newReq(tokA), cfg, cache, logger, nil); s == nil {
		t.Fatal("request 2: expected non-nil server for a valid token")
	}
	if got := probeHits.Load(); got != 1 {
		t.Fatalf("the same token twice should validate against Centreon exactly once, got %d", got)
	}

	// A distinct token must not match the cached entry, so it validates separately.
	if s := gatewayServer(newReq(tokB), cfg, cache, logger, nil); s == nil {
		t.Fatal("request 3: expected non-nil server for a second valid token")
	}
	if got := probeHits.Load(); got != 2 {
		t.Fatalf("a distinct token must validate separately (token is in the cache key), got %d validations", got)
	}
}

// TestGatewayServer_RedactsUserinfoInHostLogs pins issue #41: a gateway host URL
// can embed userinfo (https://user:pass@host), so every gateway host log field
// must go through safeHost (url.Redacted) or an embedded credential leaks into the
// logs (CWE-532). It drives representative reachable rejection paths; all gateway
// host log fields share the same safeHost(host) wrapper.
func TestGatewayServer_RedactsUserinfoInHostLogs(t *testing.T) {
	t.Parallel()

	const secret = "s3cr3tpw"

	newReq := func(host string, withToken bool) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
		r.Header.Set("X-Centreon-Host", host)
		if withToken {
			r.Header.Set("X-Centreon-Token", "tok")
		}
		return r
	}

	allowlist := &Config{AllowedHosts: []string{"https://allowed.example.com"}}

	tests := []struct {
		name string
		cfg  *Config
		req  *http.Request
		// wantMask is the redacted userinfo the log line must show. It varies by
		// row because url.Parse splits the authority at a different '@' depending
		// on the shape, so a single literal cannot cover them all.
		wantMask string
	}{
		// The host-not-in-allowlist path logs before validateHostScheme, so it sees
		// the raw header for both the standard and the scheme-less credential form
		// (the scheme-less form is the one url.Redacted alone would miss, issue #41).
		{"scheme-ful host not in allowlist", allowlist, newReq("https://gwuser:"+secret+"@evil.example.com", true), "gwuser:xxxxx@"},
		{"scheme-less host not in allowlist", allowlist, newReq("gwuser:"+secret+"@evil.example.com", true), "gwuser:xxxxx@"},
		// Issue #55: url.Parse mis-reads these as host:port or as a password-less
		// userinfo, so url.Redacted masks nothing. This log runs before
		// validateHostScheme, so safeHost is the only control on this sink and it is
		// the one place an attacker supplies the header.
		{"numeric-prefix password not in allowlist", allowlist, newReq("https://gwuser:1234/"+secret+"@evil.example.com", true), "gwuser:xxxxx@"},
		{"email-style username not in allowlist", allowlist, newReq("https://gwuser@corp.com:1234/"+secret+"@evil.example.com", true), "gwuser@corp.com:xxxxx@"},
		// A "//" inside the password posed as the authority marker, so the textual
		// masker returned this host unmasked straight into the log.
		{"password containing // not in allowlist", allowlist, newReq("gwuser:pw//"+secret+"@evil.example.com", true), "gwuser:xxxxx@"},
		// empty allowlist + no credential headers -> missing-credentials path.
		{"missing credentials", &Config{}, newReq("https://gwuser:"+secret+"@evil.example.com", false), "gwuser:xxxxx@"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			cache := NewTokenCache(time.Minute)

			if srv := gatewayServer(tt.req, tt.cfg, cache, logger, nil); srv != nil {
				t.Fatal("expected nil server for a rejected gateway request")
			}

			out := buf.String()
			if out == "" {
				t.Fatal("expected a gateway log line, got none")
			}
			if strings.Contains(out, secret) {
				t.Errorf("log leaked embedded password (CWE-532): %s", out)
			}
			if !strings.Contains(out, tt.wantMask) {
				t.Errorf("expected redacted host containing %q in log, got: %s", tt.wantMask, out)
			}
		})
	}
}

// TestLogoutCachedToken_SendsTokenToLogoutEndpoint pins that logoutCachedToken
// invalidates a specific Centreon session: it must call GET /logout with the
// cached token in the X-AUTH-TOKEN header (the client sends its stored token),
// so the right server session is torn down.
func TestLogoutCachedToken_SendsTokenToLogoutEndpoint(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var logoutCount atomic.Int32
	var gotToken atomic.Value
	gotToken.Store("")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /centreon/api/latest/logout", func(w http.ResponseWriter, r *http.Request) {
		logoutCount.Add(1)
		gotToken.Store(r.Header.Get("X-AUTH-TOKEN"))
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	logoutCachedToken(t.Context(), srv.URL, "tok-xyz", logger, nil)

	if n := logoutCount.Load(); n != 1 {
		t.Fatalf("expected exactly 1 logout call, got %d", n)
	}
	if tok, _ := gotToken.Load().(string); tok != "tok-xyz" {
		t.Errorf("logout must send the cached token as X-AUTH-TOKEN, got %q", tok)
	}
}

// roundTripFunc adapts a function to http.RoundTripper so a test can observe the
// request an http.Client is about to send.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestLogoutClientBounded_BoundsLogoutWithDeadline pins issue #38: the stdio
// shutdown logout must run on a bounded, cancel-immune context. Graceful shutdown
// cancels the parent ctx, so the logout runs on context.WithoutCancel to survive
// that cancellation, but it must still carry a deadline (shutdownLogoutTimeout) so
// an unreachable Centreon cannot block process exit. The test drives a client
// whose transport records whether the logout request carried a deadline and
// asserts one is present even though the parent ctx is already cancelled. The
// http.Client sets no Timeout of its own, so the only possible source of a request
// deadline is the bounded logout context under test.
func TestLogoutClientBounded_BoundsLogoutWithDeadline(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var logoutCount atomic.Int32
	var hadDeadline atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("GET /centreon/api/latest/logout", func(w http.ResponseWriter, _ *http.Request) {
		logoutCount.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if _, ok := r.Context().Deadline(); ok {
				hadDeadline.Store(true)
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	}

	client, err := newCentreonClient(srv.URL, &Config{Token: "tok-xyz"}, logger, httpClient)
	if err != nil {
		t.Fatalf("newCentreonClient: %v", err)
	}

	// Simulate graceful shutdown: the parent context is already cancelled when the
	// deferred logout fires.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	logoutClientBounded(ctx, client, logger)

	if n := logoutCount.Load(); n != 1 {
		t.Fatalf("bounded logout must still call GET /logout once despite a cancelled parent ctx, got %d", n)
	}
	if !hadDeadline.Load() {
		t.Error("stdio shutdown logout must bound the logout with a deadline (issue #38); the request carried none")
	}
}

// TestDrainAndLogout_LogsOutEveryCachedTokenAndEmptiesCache pins the #5 shutdown
// behaviour end to end: every token in the cache is logged out on the Centreon
// server and the cache is left empty.
func TestDrainAndLogout_LogsOutEveryCachedTokenAndEmptiesCache(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var mu sync.Mutex
	seen := map[string]bool{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /centreon/api/latest/logout", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Header.Get("X-AUTH-TOKEN")] = true
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cache := newTokenCache(50*time.Minute, 10)
	cache.Set(srv.URL, "admin", "p1", "tok-1")
	cache.Set(srv.URL, "admin", "p2", "tok-2")
	cache.Set(srv.URL, "admin", "p3", "tok-3")

	drainAndLogout(t.Context(), cache, logger, nil)

	mu.Lock()
	defer mu.Unlock()
	for _, tok := range []string{"tok-1", "tok-2", "tok-3"} {
		if !seen[tok] {
			t.Errorf("token %q was not logged out", tok)
		}
	}
	if n := len(cache.entries); n != 0 {
		t.Errorf("drainAndLogout should empty the cache, %d entries remain", n)
	}
}

// TestDrainAndLogout_SkipsValidatedCallerTokens pins that the shutdown drain
// treats the empty-token sentinel entries that validateGatewayToken stores for
// caller-owned API tokens as nothing to do: they are never logged out and not
// counted in the "token cache drained" line, which is not written at all when
// no real session was cached.
func TestDrainAndLogout_SkipsValidatedCallerTokens(t *testing.T) {
	tests := []struct {
		name       string
		realTokens []string
		wantCount  string // substring of the log line; "" means no drain line
	}{
		{"mixed real and caller entries", []string{"tok-1", "tok-2"}, `"count":2`},
		{"caller entries only", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var seen []string
			mux := http.NewServeMux()
			mux.HandleFunc("GET /centreon/api/latest/logout", func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seen = append(seen, r.Header.Get("X-AUTH-TOKEN"))
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			cache := newTokenCache(50*time.Minute, 10)
			for i, tok := range tt.realTokens {
				cache.Set(srv.URL, "admin", fmt.Sprintf("p%d", i), tok)
			}
			// The sentinel validateGatewayToken writes for a caller-supplied token.
			cache.Set(srv.URL, "", "caller-tok", "")

			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, nil))
			drainAndLogout(t.Context(), cache, logger, nil)

			mu.Lock()
			defer mu.Unlock()
			slices.Sort(seen)
			if !slices.Equal(seen, tt.realTokens) {
				t.Errorf("logout saw tokens %q, want %q", seen, tt.realTokens)
			}
			out := buf.String()
			if tt.wantCount == "" {
				if strings.Contains(out, "token cache drained") {
					t.Errorf("no session was cached, but the drain line was written: %s", out)
				}
				return
			}
			if !strings.Contains(out, tt.wantCount) {
				t.Errorf("drain line should contain %s, got: %s", tt.wantCount, out)
			}
		})
	}
}

// TestDrainAndLogout_SwallowsLogoutFailuresAndEmptiesCache pins the best-effort
// contract: when the Centreon logout endpoint fails, drainAndLogout still
// attempts every cached session, still empties the cache, and never fails. A
// failing logout must not abort the remaining ones.
func TestDrainAndLogout_SwallowsLogoutFailuresAndEmptiesCache(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var attempts atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /centreon/api/latest/logout", func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cache := newTokenCache(50*time.Minute, 10)
	cache.Set(srv.URL, "admin", "p1", "tok-1")
	cache.Set(srv.URL, "admin", "p2", "tok-2")
	cache.Set(srv.URL, "admin", "p3", "tok-3")

	drainAndLogout(t.Context(), cache, logger, nil)

	if got := attempts.Load(); got != 3 {
		t.Errorf("every cached session should be attempted despite failures: got %d, want 3", got)
	}
	if n := len(cache.entries); n != 0 {
		t.Errorf("drainAndLogout should empty the cache even when logouts fail, %d entries remain", n)
	}
}

// TestRunHTTP_GatewayLogsOutCachedSessionsOnShutdown is the end-to-end guard for
// issue #5: it starts the real HTTP server in gateway mode, drives one gateway
// request that logs in and caches a token, cancels the context, and asserts that
// runHTTP does not return until the cached Centreon session has been logged out.
// This pins the shutdownDone wait: without it, runHTTP would return before the
// drain completes and the logout would be lost.
func TestRunHTTP_GatewayLogsOutCachedSessionsOnShutdown(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var logins, logouts atomic.Int32
	var loggedOutToken atomic.Value
	loggedOutToken.Store("")

	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, _ *http.Request) {
		n := logins.Add(1)
		writeJSON(t, w, map[string]any{"security": map[string]any{"token": fmt.Sprintf("tok-%d", n)}})
	})
	fakeMux.HandleFunc("GET /centreon/api/latest/logout", func(w http.ResponseWriter, r *http.Request) {
		logouts.Add(1)
		loggedOutToken.Store(r.Header.Get("X-AUTH-TOKEN"))
		w.WriteHeader(http.StatusOK)
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	port := freePort(t)
	cfg := &Config{
		Host:      fake.URL, // required field; unused in gateway mode (host comes from headers)
		Transport: transportHTTP,
		AuthMode:  authModeGateway,
		HTTPHost:  "127.0.0.1",
		HTTPPort:  port,
		AllowHTTP: true, // fake Centreon (httptest) is http loopback
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- runHTTP(ctx, cfg, logger, nil) }()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitForHealth(t, base+"/health")

	// One gateway request: the gateway logs in on the fake Centreon and caches the
	// token. The login runs synchronously while building the per-request server.
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build /mcp request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-Centreon-Host", fake.URL)
	req.Header.Set("X-Centreon-Username", "admin")
	req.Header.Set("X-Centreon-Password", "secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /mcp: %v", err)
	}
	_ = resp.Body.Close()

	if got := logins.Load(); got != 1 {
		t.Fatalf("gateway request should trigger exactly one login, got %d", got)
	}

	// Graceful shutdown: runHTTP must not return until the drain has completed.
	cancel()
	waitRunReturn(t, errCh, "runHTTP")

	if got := logouts.Load(); got != 1 {
		t.Fatalf("cached session should be logged out before runHTTP returns, got %d logouts", got)
	}
	if tok, _ := loggedOutToken.Load().(string); tok != "tok-1" {
		t.Errorf("shutdown logout should target the cached token, got %q", tok)
	}
}

// TestRunHTTP_LogsOutEnvClientOnBindError pins that when the HTTP listener fails
// to start, runHTTP still logs out an env-mode client that already logged in at
// startup (rather than leaking that Centreon session) and returns the bind error.
func TestRunHTTP_LogsOutEnvClientOnBindError(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var logouts atomic.Int32
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{"security": map[string]any{"token": "tok-env"}})
	})
	fakeMux.HandleFunc("GET /centreon/api/latest/logout", func(w http.ResponseWriter, _ *http.Request) {
		logouts.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	// Hold a port open so runHTTP's ListenAndServe fails to bind it.
	var lc net.ListenConfig
	occupied, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy port: %v", err)
	}
	defer func() { _ = occupied.Close() }()
	addr, ok := occupied.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address is not *net.TCPAddr: %T", occupied.Addr())
	}

	cfg := &Config{
		Host:      fake.URL,
		Username:  "admin",
		Password:  "secret",
		Transport: transportHTTP,
		AuthMode:  authModeEnv,
		HTTPHost:  "127.0.0.1",
		HTTPPort:  addr.Port,
	}

	if err := runHTTP(t.Context(), cfg, logger, nil); err == nil {
		t.Fatal("runHTTP should return the bind error, got nil")
	}
	if got := logouts.Load(); got != 1 {
		t.Errorf("env client should be logged out on bind error, got %d logouts", got)
	}
}

// freePort reserves an ephemeral TCP port and releases it, returning the number
// so runHTTP can bind it. A small TOCTOU window is acceptable for a local test.
func freePort(t *testing.T) int {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		_ = l.Close()
		t.Fatalf("listener address is not *net.TCPAddr: %T", l.Addr())
	}
	port := addr.Port
	_ = l.Close()
	return port
}

// waitForHealth polls the /health endpoint until it returns 200 or the deadline
// elapses, so the test only proceeds once runHTTP is actually serving.
func waitForHealth(t *testing.T, url string) {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
		if err != nil {
			t.Fatalf("build health request: %v", err)
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("server did not become healthy within 10s")
}

// waitRunReturn waits for the runHTTP or runStdio goroutine that sends its result
// on errCh to return after its context was cancelled. It fails t if the result is
// an error other than one of allowed, or if the run outlasts its shutdown budget
// (shutdownTimeout to drain, then shutdownLogoutTimeout to log out) plus a margin.
func waitRunReturn(t *testing.T, errCh <-chan error, name string, allowed ...error) {
	t.Helper()
	timeout := shutdownTimeout + shutdownLogoutTimeout + 5*time.Second
	select {
	case err := <-errCh:
		if err != nil && !slices.ContainsFunc(allowed, func(a error) bool { return errors.Is(err, a) }) {
			t.Fatalf("%s returned error on shutdown: %v", name, err)
		}
	case <-time.After(timeout):
		t.Fatalf("%s did not return within %v after context cancel", name, timeout)
	}
}

// TestGatewayServer_TokenCachePinsPassword is an end-to-end regression guard
// for #26: it drives gatewayServer against a fake Centreon login endpoint and
// proves the request password actually flows into the cache key. It counts real
// login attempts: the correct password logs in once and is then served from
// cache (no second login), while a wrong password must NOT reuse the cached
// token, so it forces a fresh login that the fake server rejects, and the
// request is denied. If gatewayServer passed anything other than the real
// password into Get/Set, the wrong-password request would reuse the cached
// token and this test would fail.
func TestGatewayServer_TokenCachePinsPassword(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	const goodPass = "correct-horse"
	var loginCount int32

	mux := http.NewServeMux()
	mux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&loginCount, 1)
		var body struct {
			Security struct {
				Credentials struct {
					Login    string `json:"login"`
					Password string `json:"password"`
				} `json:"credentials"`
			} `json:"security"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if body.Security.Credentials.Password != goodPass {
			w.WriteHeader(http.StatusUnauthorized)
			writeJSON(t, w, map[string]any{"code": 1, "message": "bad credentials"})
			return
		}
		writeJSON(t, w, map[string]any{"security": map[string]any{"token": "tok-123"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := &Config{AllowHTTP: true} // no allowlist restriction; httptest server is http loopback
	cache := NewTokenCache(time.Minute)

	req := func(pass string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
		r.Header.Set("X-Centreon-Host", srv.URL)
		r.Header.Set("X-Centreon-Username", "admin")
		r.Header.Set("X-Centreon-Password", pass)
		return r
	}

	// Request 1: correct password -> one real login, token cached, server built.
	if s := gatewayServer(req(goodPass), cfg, cache, logger, nil); s == nil {
		t.Fatal("request 1 (correct password): expected a server, got nil")
	}
	if n := atomic.LoadInt32(&loginCount); n != 1 {
		t.Fatalf("request 1: expected exactly 1 login, got %d", n)
	}

	// Request 2: same correct password -> cache hit, no new login.
	if s := gatewayServer(req(goodPass), cfg, cache, logger, nil); s == nil {
		t.Fatal("request 2 (cached): expected a server, got nil")
	}
	if n := atomic.LoadInt32(&loginCount); n != 1 {
		t.Fatalf("request 2: expected cache hit (still 1 login), got %d", n)
	}

	// Request 3: wrong password -> cache miss -> fresh login -> 401 -> denied.
	if s := gatewayServer(req("wrong-pass"), cfg, cache, logger, nil); s != nil {
		t.Error("request 3 (wrong password): expected nil (denied), got a server")
	}
	if n := atomic.LoadInt32(&loginCount); n != 2 {
		t.Fatalf("request 3: wrong password must force a fresh login (expected 2 total), got %d", n)
	}
}

// callToolText extracts the first text content from a tool result.
func callToolText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatal("result has no content")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("first content is %T, want *mcp.TextContent", res.Content[0])
	}
	return tc.Text
}

// TestGatewayServer_ToolResponseReportsRedactedHost is an end-to-end guard for
// #48: it drives gatewayServer with an X-Centreon-Host that embeds credentials,
// then calls centreon_connection_test over an in-memory MCP session and asserts
// the response names the per-request host with ALL userinfo stripped, leaking
// neither the username, the password, nor the token. This pins both the gateway
// threading and the display-host sanitization at the gateway buildServer call
// site: passing safeHost(host) leaks the username, passing the raw host leaks the
// password, and passing cfg.Host (the gateway placeholder) drops the loopback
// host:port. Each regression turns this red.
func TestGatewayServer_ToolResponseReportsRedactedHost(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	const (
		secret = "sup3r-s3cret-pass"
		token  = "tok-abc"
	)

	mux := http.NewServeMux()
	mux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	hostPort := strings.TrimPrefix(srv.URL, "http://")
	hostWithCreds := "http://gwuser:" + secret + "@" + hostPort

	cfg := &Config{AllowHTTP: true} // empty allowlist accepts any host; loopback http
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
	req.Header.Set("X-Centreon-Host", hostWithCreds)
	req.Header.Set("X-Centreon-Token", token)

	s := gatewayServer(req, cfg, NewTokenCache(time.Minute), logger, nil)
	if s == nil {
		t.Fatal("gatewayServer returned nil")
	}

	ctx := t.Context()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })

	c := mcp.NewClient(&mcp.Implementation{Name: "issue48-test", Version: "0"}, nil)
	cs, err := c.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "centreon_connection_test"})
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if res.IsError {
		t.Fatalf("connection test reported an error: %s", callToolText(t, res))
	}

	text := callToolText(t, res)
	if want := "http://" + hostPort; !strings.Contains(text, want) {
		t.Errorf("response should name the per-request host %q, got: %q", want, text)
	}
	if strings.Contains(text, "gwuser") {
		t.Errorf("response leaked the username, got: %q", text)
	}
	if strings.Contains(text, secret) {
		t.Errorf("response leaked the password, got: %q", text)
	}
	if strings.Contains(text, token) {
		t.Errorf("response leaked the token, got: %q", text)
	}
}

// --- Issue #36: cross-host redirects must not leak the X-AUTH-TOKEN header ---

// TestNoCrossHostRedirect pins the redirect policy directly: redirects that stay
// on the original request host are allowed (so trailing-slash normalisation,
// http->https upgrade, and same-host port changes keep working), a redirect
// to a different host is refused, and a chain that started on https may not
// drop to http. The anchor is the ORIGINAL request (via[0]),
// not the previous hop, so a chain cannot be walked off the original host one
// same-looking hop at a time.
func TestNoCrossHostRedirect(t *testing.T) {
	t.Parallel()

	req := func(rawURL string) *http.Request {
		return httptest.NewRequestWithContext(t.Context(), http.MethodGet, rawURL, http.NoBody)
	}

	tests := []struct {
		name    string
		target  string
		via     []*http.Request
		wantErr string // substring to find; "" means expect nil
	}{
		{"same host is allowed", "http://centreon.example.com/api", []*http.Request{req("http://centreon.example.com/login")}, ""},
		{"http to https on same host is allowed", "https://centreon.example.com/api", []*http.Request{req("http://centreon.example.com/login")}, ""},
		{"same host different port is allowed", "https://centreon.example.com:8443/api", []*http.Request{req("http://centreon.example.com:8080/login")}, ""},
		{"host match is case-insensitive", "http://Centreon.Example.COM/api", []*http.Request{req("http://centreon.example.com/login")}, ""},
		{"empty via is allowed defensively", "http://centreon.example.com/api", nil, ""},
		{"different host is refused", "http://evil.example.com/api", []*http.Request{req("http://centreon.example.com/login")}, "cross-host redirect"},
		// Discriminates the via[0] anchor from a previous-hop anchor: the last hop
		// matches the target, so anchoring on the previous hop would WRONGLY allow
		// this; only anchoring on the original host (via[0]) refuses it.
		{"anchored on the original host across a hostname change", "http://mid.example.com/x", []*http.Request{req("http://centreon.example.com/"), req("http://mid.example.com/a")}, "cross-host redirect"},
		// Host-spoof via userinfo: url.Parse puts "centreon.example.com" in the
		// userinfo and the real host is evil.example.com. A naive raw-string or
		// substring check on the URL would be fooled by the userinfo; Hostname()
		// returns the real host, so the guard must still refuse.
		{"userinfo in the target does not spoof the host", "http://centreon.example.com@evil.example.com/", []*http.Request{req("http://centreon.example.com/login")}, "cross-host redirect"},
		{"https to https on same host is allowed", "https://centreon.example.com/api", []*http.Request{req("https://centreon.example.com/login")}, ""},
		{"https to http on same host is refused", "http://centreon.example.com/api", []*http.Request{req("https://centreon.example.com/login")}, "https downgrade redirect"},
		// Anchored on via[0]: the previous hop is already http, so a previous-hop
		// check would allow this; the chain started on https, so it is refused.
		{"https downgrade is anchored on the original request", "http://centreon.example.com/b", []*http.Request{req("https://centreon.example.com/login"), req("http://centreon.example.com/a")}, "https downgrade redirect"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := noCrossHostRedirect(req(tt.target), tt.via)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("noCrossHostRedirect(%s) = %v, want nil", tt.target, err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("noCrossHostRedirect(%s) = %v, want error containing %q", tt.target, err, tt.wantErr)
			}
		})
	}
}

// TestNoCrossHostRedirect_CapsChain pins that the policy stops a chain after
// maxRedirects hops, matching net/http's default cap that a custom CheckRedirect
// would otherwise remove. The target is same-host so ONLY the length cap can
// produce the error: if the cap check is missing, the host check passes and the
// function wrongly returns nil.
func TestNoCrossHostRedirect_CapsChain(t *testing.T) {
	t.Parallel()

	via := make([]*http.Request, maxRedirects)
	for i := range via {
		via[i] = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://centreon.example.com/", http.NoBody)
	}
	err := noCrossHostRedirect(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://centreon.example.com/next", http.NoBody), via)
	if err == nil || !strings.Contains(err.Error(), "stopped after") {
		t.Errorf("noCrossHostRedirect with %d prior hops = %v, want a redirect-cap error", maxRedirects, err)
	}
}

// TestNewHTTPClient_Wiring pins that every client the server builds carries the
// redirect policy and the shared timeout, and that the self-signed variant
// disables TLS verification on a cloned transport.
func TestNewHTTPClient_Wiring(t *testing.T) {
	t.Parallel()

	plain, err := newHTTPClient(false)
	if err != nil {
		t.Fatalf("newHTTPClient(false): %v", err)
	}
	if plain.CheckRedirect == nil {
		t.Error("plain client must set CheckRedirect so redirects are policed")
	}
	if plain.Timeout != httpClientTimeout {
		t.Errorf("plain client timeout = %v, want %v", plain.Timeout, httpClientTimeout)
	}

	selfSigned, err := newHTTPClient(true)
	if err != nil {
		t.Fatalf("newHTTPClient(true): %v", err)
	}
	if selfSigned.CheckRedirect == nil {
		t.Error("self-signed client must also set CheckRedirect")
	}
	transport, ok := selfSigned.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("self-signed client transport = %T, want *http.Transport", selfSigned.Transport)
	}
	if transport.TLSClientConfig == nil || !transport.TLSClientConfig.InsecureSkipVerify {
		t.Error("self-signed client must skip TLS verification")
	}
}

// isolatedRedirectClient returns the guarded HTTP client that newHTTPClient(false)
// builds, but on its OWN transport rather than the shared http.DefaultTransport.
// The redirect tests run with t.Parallel() and each starts an httptest.Server, and
// httptest.Server.Close() calls http.DefaultTransport.CloseIdleConnections()
// (verified in Go 1.26 net/http/httptest/server.go). A sibling test's deferred
// Close() can therefore tear down an in-flight request this test is running on the
// shared default transport, surfacing "transport connection broken: http:
// CloseIdleConnections called" instead of the CheckRedirect error the test asserts
// (issue #54). An isolated transport removes that cross-test interference, and
// disabling keep-alives keeps a connection from lingering; CheckRedirect, the guard
// under test, is set on the client by newHTTPClient and is left untouched.
func isolatedRedirectClient(t *testing.T) *http.Client {
	t.Helper()
	hc, err := newHTTPClient(false)
	if err != nil {
		t.Fatalf("newHTTPClient: %v", err)
	}
	hc.Transport = &http.Transport{DisableKeepAlives: true}
	return hc
}

// TestNewHTTPClient_FollowsSameHostRedirect proves the policy does not
// over-block: a same-host 302 is still followed to completion through the real
// client newHTTPClient builds.
func TestNewHTTPClient_FollowsSameHostRedirect(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/final", http.StatusFound)
	})
	mux.HandleFunc("/final", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	hc := isolatedRedirectClient(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/start", http.NoBody)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("same-host redirect should be followed, got error: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("want 200 after same-host redirect, got %d", resp.StatusCode)
	}
}

// TestNewHTTPClient_BlocksCrossHostRedirect proves the token-leak vector is
// closed end to end: a redirect to a different host is refused before the client
// dials the target, so the X-AUTH-TOKEN header never reaches another origin.
// other.invalid is unresolvable by RFC 2606, so the test only passes if
// CheckRedirect rejects the hop before any dial or DNS lookup is attempted.
func TestNewHTTPClient_BlocksCrossHostRedirect(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://other.invalid/steal", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	hc := isolatedRedirectClient(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/start", http.NoBody)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := hc.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatal("cross-host redirect must be refused, got nil error")
	}
	if !strings.Contains(err.Error(), "cross-host redirect") {
		t.Errorf("want a cross-host redirect error, got: %v", err)
	}
	if got := redact.Reason(err); got != "cross-host redirect refused" {
		t.Errorf("redact.Reason(%v) = %q, want %q", err, got, "cross-host redirect refused")
	}
}

// TestNewHTTPClient_StopsRedirectLoop proves a same-host redirect loop is bounded
// by the maxRedirects cap through the real client instead of spinning forever.
func TestNewHTTPClient_StopsRedirectLoop(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	hc := isolatedRedirectClient(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/loop", http.NoBody)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := hc.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatal("same-host redirect loop must be stopped, got nil error")
	}
	if !strings.Contains(err.Error(), "stopped after") {
		t.Errorf("want a redirect-cap error, got: %v", err)
	}
}

// TestRun_EnvLoginRefusesCrossHostRedirect pins the always-supply-client change:
// run must build the guarded HTTP client for every mode, so an env-mode startup
// login whose endpoint redirects to another host fails with the redirect guard
// rather than following the redirect and leaking the credentials. The login
// fails before any listener binds, so no port is needed.
func TestRun_EnvLoginRefusesCrossHostRedirect(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.DiscardHandler)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://other.invalid/", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := &Config{
		Host:      srv.URL,
		Username:  "admin",
		Password:  "secret",
		Transport: transportHTTP,
		AuthMode:  authModeEnv,
		HTTPHost:  "127.0.0.1",
	}

	err := run(t.Context(), cfg, logger)
	if err == nil {
		t.Fatal("run should fail when the startup login redirects cross-host, got nil")
	}
	if !strings.Contains(err.Error(), "centreon login") || !strings.Contains(err.Error(), "cross-host redirect") {
		t.Errorf("want a login error caused by the cross-host redirect guard, got: %v", err)
	}
}

// TestNewCentreonClient_AllowSelfSignedDoesNotBypassRedirectGuard pins issue #39:
// newCentreonClient must route every request through the shared, redirect-guarded
// httpClient it is given and must NOT read cfg.AllowSelfSigned. Self-signed TLS is
// applied once on that shared client by newHTTPClient; wiring cfg.AllowSelfSigned
// into a per-client transport here would build a second client that bypasses the
// cross-host redirect guard and reopen the X-AUTH-TOKEN leak (CWE-522, #36). So
// even with AllowSelfSigned set, a cross-host login redirect must still be refused.
func TestNewCentreonClient_AllowSelfSignedDoesNotBypassRedirectGuard(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://other.invalid/steal", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	httpClient := isolatedRedirectClient(t)

	// AllowSelfSigned is deliberately set: newCentreonClient must ignore it and use
	// the guarded httpClient, so the cross-host redirect is still refused.
	client, err := newCentreonClient(srv.URL, &Config{Username: "admin", Password: "secret", AllowSelfSigned: true}, nil, httpClient)
	if err != nil {
		t.Fatalf("newCentreonClient: %v", err)
	}

	err = client.Login(t.Context())
	if err == nil {
		t.Fatal("login must refuse the cross-host redirect via the shared guarded client, got nil")
	}
	if !strings.Contains(err.Error(), "cross-host redirect") {
		t.Errorf("want a cross-host redirect error (shared guard in effect despite AllowSelfSigned), got: %v", err)
	}
}

// TestWarnIfAllowlistIneffective pins issue #31: a configured
// CENTREON_ALLOWED_HOSTS is only consulted in gateway mode (http transport with
// gateway auth). In every other mode a set value is silently a no-op, so startup
// must emit exactly one Warn line to signal the least-surprise gap; in the
// enforcing mode, and whenever no allowlist is set, it must stay silent.
func TestWarnIfAllowlistIneffective(t *testing.T) {
	t.Parallel()

	const marker = "CENTREON_ALLOWED_HOSTS is set but"
	allowlist := []string{"https://a.example.com"}

	tests := []struct {
		name      string
		hosts     []string
		transport string
		authMode  string
		wantWarn  bool
	}{
		{"set, stdio+env: inert, warns", allowlist, transportStdio, authModeEnv, true},
		{"set, http+env: inert, warns", allowlist, transportHTTP, authModeEnv, true},
		{"set, stdio+gateway: inert, warns", allowlist, transportStdio, authModeGateway, true},
		{"set, http+gateway: enforced, silent", allowlist, transportHTTP, authModeGateway, false},
		{"unset, http+gateway: silent", nil, transportHTTP, authModeGateway, false},
		{"unset, stdio+env: silent", nil, transportStdio, authModeEnv, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
			cfg := &Config{AllowedHosts: tt.hosts, Transport: tt.transport, AuthMode: tt.authMode}

			warnIfAllowlistIneffective(cfg, logger)

			wantCount := 0
			if tt.wantWarn {
				wantCount = 1
			}
			if gotCount := strings.Count(buf.String(), marker); gotCount != wantCount {
				t.Errorf("warn lines = %d, want %d; log=%q", gotCount, wantCount, buf.String())
			}
		})
	}
}

// TestRunHTTP_EnvToolResponseReportsRedactedHost pins the env-auth display sink in
// runHTTP (envDisplayHost = displayHost(cfg.Host), issue #64): a CENTREON_HOST that
// embeds user:pass must reach a tool response with all userinfo stripped. It drives the
// real runHTTP server over the streamable HTTP transport, so it dies both when the call
// site stops calling displayHost (the raw credential appears in the response) and when
// displayHost degenerates to the placeholder (the loopback host:port disappears).
func TestRunHTTP_EnvToolResponseReportsRedactedHost(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	const secret = "sup3r-s3cret-pass"

	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	hostPort := strings.TrimPrefix(fake.URL, "http://")
	hostWithCreds := "http://envuser:" + secret + "@" + hostPort

	port := freePort(t)
	cfg := &Config{
		Host:      hostWithCreds,
		Token:     "tok-env", // token auth: no login round-trip, no shutdown logout
		Transport: transportHTTP,
		AuthMode:  authModeEnv,
		HTTPHost:  "127.0.0.1",
		HTTPPort:  port,
		AllowHTTP: true, // fake Centreon (httptest) is http loopback
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- runHTTP(ctx, cfg, logger, nil) }()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitForHealth(t, base+"/health")

	c := mcp.NewClient(&mcp.Implementation{Name: "issue64-env-test", Version: "0"}, nil)
	// DisableStandaloneSSE: this test only needs request/response (one CallTool), and
	// leaving the persistent server-initiated SSE stream open would block
	// httpServer.Shutdown on cancel until it times out.
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: base + "/mcp", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "centreon_connection_test"})
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if res.IsError {
		t.Fatalf("connection test reported an error: %s", callToolText(t, res))
	}
	text := callToolText(t, res)
	if want := "http://" + hostPort; !strings.Contains(text, want) {
		t.Errorf("response should name the env host %q, got: %q", want, text)
	}
	if strings.Contains(text, "envuser") {
		t.Errorf("response leaked the username, got: %q", text)
	}
	if strings.Contains(text, secret) {
		t.Errorf("response leaked the password, got: %q", text)
	}

	cancel()
	waitRunReturn(t, errCh, "runHTTP")
}

// TestRunStdio_ToolResponseReportsRedactedHost pins the stdio display sink in runStdio
// (buildServer(client, logger, displayHost(cfg.Host)), issue #64): a CENTREON_HOST that
// embeds user:pass must reach a tool response with all userinfo stripped. runStdio takes
// its transport as a parameter, so the test drives it over an in-memory transport pair
// (the same seam TestGatewayServer_ToolResponseReportsRedactedHost uses) rather than
// mutating the process's os.Stdin/os.Stdout. It dies when the call site stops calling
// displayHost (the raw credential appears in the response) and when displayHost
// degenerates to the placeholder (the loopback host:port disappears).
func TestRunStdio_ToolResponseReportsRedactedHost(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	const secret = "sup3r-s3cret-pass"

	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	hostPort := strings.TrimPrefix(fake.URL, "http://")
	hostWithCreds := "http://stdiouser:" + secret + "@" + hostPort

	cfg := &Config{
		Host:      hostWithCreds,
		Token:     "tok-stdio", // token auth: no login/logout round-trips
		Transport: transportStdio,
		AllowHTTP: true,
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel() // guarantees runStdio returns on every exit path, including t.Fatalf

	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	errCh := make(chan error, 1)
	go func() { errCh <- runStdio(ctx, cfg, logger, nil, serverTransport) }()

	c := mcp.NewClient(&mcp.Implementation{Name: "issue64-stdio-test", Version: "0"}, nil)
	cs := connectStdio(t, ctx, c, clientTransport, errCh)
	t.Cleanup(func() { _ = cs.Close() })

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "centreon_connection_test"})
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if res.IsError {
		t.Fatalf("connection test reported an error: %s", callToolText(t, res))
	}
	text := callToolText(t, res)
	if want := "http://" + hostPort; !strings.Contains(text, want) {
		t.Errorf("response should name the configured host %q, got: %q", want, text)
	}
	if strings.Contains(text, "stdiouser") {
		t.Errorf("response leaked the username, got: %q", text)
	}
	if strings.Contains(text, secret) {
		t.Errorf("response leaked the password, got: %q", text)
	}

	cancel()
	waitRunReturn(t, errCh, "runStdio", context.Canceled)
}

func TestRunStdio_TokenPreflightRejectsBadToken(t *testing.T) {
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		writeJSON(t, w, map[string]any{
			"code":    401,
			"message": "invalid token",
		})
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	cfg := &Config{
		Host:      fake.URL,
		Token:     "bad-token",
		AllowHTTP: true,
	}

	err := runStdio(t.Context(), cfg, slog.New(slog.DiscardHandler), nil, nil)
	if err == nil {
		t.Fatal("expected error on bad token preflight, got nil")
	}
	errStr := err.Error()
	if !strings.Contains(errStr, "centreon token validation failed") {
		t.Errorf("expected error to contain 'centreon token validation failed', got: %v", err)
	}
	if !strings.Contains(errStr, "HTTP 401") {
		t.Errorf("expected error to contain 'HTTP 401', got: %v", err)
	}
	if strings.Contains(errStr, "bad-token") {
		t.Errorf("error leaked token (CWE-532): %v", err)
	}
}

func TestRunStdio_TokenPreflightSuccessProceeds(t *testing.T) {
	var probeHits atomic.Int32

	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		probeHits.Add(1)
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	cfg := &Config{
		Host:      fake.URL,
		Token:     "valid-tok",
		Transport: transportStdio,
		AllowHTTP: true,
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	errCh := make(chan error, 1)
	go func() { errCh <- runStdio(ctx, cfg, slog.New(slog.DiscardHandler), nil, serverTransport) }()

	c := mcp.NewClient(&mcp.Implementation{Name: "preflight-test", Version: "0"}, nil)
	cs := connectStdio(t, ctx, c, clientTransport, errCh)
	_ = cs.Close()

	cancel()
	waitRunReturn(t, errCh, "runStdio", context.Canceled)

	if got := probeHits.Load(); got != 1 {
		t.Errorf("expected credential probe to be called exactly once during preflight, got %d", got)
	}
}

// connectStdio connects c to a runStdio started in the background, whose result
// arrives on errCh. If runStdio returns before serving (a rejected credential
// probe, for example), nothing answers the in-memory transport and Connect would
// block until the test binary times out; racing it against errCh fails the test
// at once with runStdio's error instead. The caller must cancel ctx on every
// exit path, which also ends the Connect goroutine after such a failure.
func connectStdio(t *testing.T, ctx context.Context, c *mcp.Client, transport mcp.Transport, errCh <-chan error) *mcp.ClientSession {
	t.Helper()
	type result struct {
		cs  *mcp.ClientSession
		err error
	}
	connected := make(chan result, 1)
	go func() {
		cs, err := c.Connect(ctx, transport, nil)
		connected <- result{cs, err}
	}()
	select {
	case err := <-errCh:
		t.Fatalf("runStdio returned before serving: %v", err)
		return nil
	case r := <-connected:
		if r.err != nil {
			t.Fatalf("client connect: %v", r.err)
		}
		return r.cs
	}
}

// TestRunStdio_LogoutOnReturnOnlyInPasswordMode pins runStdio's session
// cleanup: in password mode the session it logged in is logged out when it
// returns; in token mode the operator-supplied token is never logged out.
// Dropping the deferred logout fails the password row; running it in token mode
// fails the token row.
func TestRunStdio_LogoutOnReturnOnlyInPasswordMode(t *testing.T) {
	tests := []struct {
		name        string
		token       string
		wantLogouts int32
	}{
		{"password mode logs out", "", 1},
		{"token mode keeps the token", "operator-tok", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logouts atomic.Int32
			fakeMux := http.NewServeMux()
			fakeMux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, map[string]any{"security": map[string]any{"token": "tok-session"}})
			})
			fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, map[string]any{})
			})
			fakeMux.HandleFunc("GET /centreon/api/latest/logout", func(w http.ResponseWriter, _ *http.Request) {
				logouts.Add(1)
				w.WriteHeader(http.StatusOK)
			})
			fake := httptest.NewServer(fakeMux)
			defer fake.Close()

			cfg := &Config{
				Host:      fake.URL,
				Username:  "admin",
				Password:  "pw",
				Token:     tt.token,
				Transport: transportStdio,
				AllowHTTP: true,
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			clientTransport, serverTransport := mcp.NewInMemoryTransports()
			errCh := make(chan error, 1)
			go func() { errCh <- runStdio(ctx, cfg, slog.New(slog.DiscardHandler), nil, serverTransport) }()

			c := mcp.NewClient(&mcp.Implementation{Name: "logout-test", Version: "0"}, nil)
			cs := connectStdio(t, ctx, c, clientTransport, errCh)
			_ = cs.Close()

			cancel()
			waitRunReturn(t, errCh, "runStdio", context.Canceled)

			if got := logouts.Load(); got != tt.wantLogouts {
				t.Errorf("logout requests after runStdio returned = %d, want %d", got, tt.wantLogouts)
			}
		})
	}
}

// TestCheckCredentials_UsesACLActions pins #110: credential validation reads
// GET /users/acl/actions, which any authenticated user may call, and never the
// realtime host status aggregate, which can outlast httpClientTimeout on a large
// platform. A rejected token still fails.
func TestCheckCredentials_UsesACLActions(t *testing.T) {
	var probeHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, r *http.Request) {
		probeHits.Add(1)
		if r.Header.Get("X-AUTH-TOKEN") != "good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(t, w, map[string]any{})
	})
	mux.HandleFunc("GET /centreon/api/latest/monitoring/hosts/status", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("checkCredentials read the host status aggregate")
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(mux)
	defer fake.Close()

	for _, tc := range []struct {
		token   string
		wantErr bool
	}{
		{token: "good", wantErr: false},
		{token: "bad", wantErr: true},
	} {
		t.Run(tc.token, func(t *testing.T) {
			client, err := newCentreonClient(fake.URL, &Config{Token: tc.token, AllowHTTP: true}, nil, nil)
			if err != nil {
				t.Fatalf("newCentreonClient: %v", err)
			}
			before := probeHits.Load()
			err = checkCredentials(t.Context(), client)
			if (err != nil) != tc.wantErr {
				t.Errorf("checkCredentials error = %v, wantErr %v", err, tc.wantErr)
			}
			if got := probeHits.Load() - before; got != 1 {
				t.Errorf("expected exactly one /users/acl/actions read, got %d", got)
			}
		})
	}
}

func TestRunHTTP_EnvTokenPreflightRejectsBadToken(t *testing.T) {
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		writeJSON(t, w, map[string]any{
			"code":    401,
			"message": "invalid token",
		})
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	port := freePort(t)
	cfg := &Config{
		Host:      fake.URL,
		Transport: transportHTTP,
		AuthMode:  authModeEnv,
		Token:     "bad-token",
		AllowHTTP: true,
		HTTPHost:  "127.0.0.1",
		HTTPPort:  port,
	}

	err := runHTTP(t.Context(), cfg, slog.New(slog.DiscardHandler), nil)
	if err == nil {
		t.Fatal("expected error on bad token preflight, got nil")
	}
	errStr := err.Error()
	if !strings.Contains(errStr, "centreon token validation failed") {
		t.Errorf("expected error to contain 'centreon token validation failed', got: %v", err)
	}
	if strings.Contains(errStr, "bad-token") {
		t.Errorf("error leaked token (CWE-532): %v", err)
	}
}

func TestRunHTTP_GatewayModeSkipsStartupPreflight(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	var probeHits, logins atomic.Int32

	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		probeHits.Add(1)
		writeJSON(t, w, map[string]any{})
	})
	fakeMux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, _ *http.Request) {
		n := logins.Add(1)
		writeJSON(t, w, map[string]any{"security": map[string]any{"token": fmt.Sprintf("tok-%d", n)}})
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	port := freePort(t)
	cfg := &Config{
		Host:      fake.URL,
		Transport: transportHTTP,
		AuthMode:  authModeGateway,
		HTTPHost:  "127.0.0.1",
		HTTPPort:  port,
		AllowHTTP: true,
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- runHTTP(ctx, cfg, logger, nil) }()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitForHealth(t, base+"/health")

	cancel()
	waitRunReturn(t, errCh, "runHTTP")

	if got := probeHits.Load(); got != 0 {
		t.Errorf("gateway mode should not hit the credential probe on startup, got %d hits", got)
	}
	if got := logins.Load(); got != 0 {
		t.Errorf("gateway mode should not hit login endpoint on startup, got %d logins", got)
	}
}

// --- Streamable HTTP handler: per-session server build, body cap, stateful rejection ---

const (
	testInitializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	testInitializedMsg = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	testToolsListBody  = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	testPingMsg        = `{"jsonrpc":"2.0","id":2,"method":"ping"}`
	testToolsCallBody  = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"centreon_connection_test","arguments":{}}}`
	testSessionVersion = "2025-06-18"
)

// rawResp is the status, headers, and body of one raw MCP HTTP exchange.
type rawResp struct {
	status int
	header http.Header
	body   string
}

// rawMCP sends one request to an MCP endpoint with the headers the streamable
// handler requires (Content-Type, Accept), plus Mcp-Session-Id and
// Mcp-Protocol-Version when sessionID is set. extra headers override the
// defaults. The client times out so a stuck stream cannot hang the test.
func rawMCP(t *testing.T, method, url, sessionID, body string, extra map[string]string) rawResp {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build %s request: %v", method, err)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
		req.Header.Set("Mcp-Protocol-Version", testSessionVersion)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s response: %v", method, err)
	}
	return rawResp{status: resp.StatusCode, header: resp.Header, body: string(b)}
}

// rpcPayload extracts the JSON-RPC message from a response body that is either
// plain JSON or a single server-sent event.
func rpcPayload(t *testing.T, body string) map[string]any {
	t.Helper()
	payload := strings.TrimSpace(body)
	for line := range strings.SplitSeq(body, "\n") {
		if rest, ok := strings.CutPrefix(line, "data:"); ok {
			payload = strings.TrimSpace(rest)
			break
		}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(payload), &m); err != nil {
		t.Fatalf("decode JSON-RPC payload %q: %v", body, err)
	}
	return m
}

// initSession performs a raw initialize and returns the new session id.
func initSession(t *testing.T, url string) string {
	t.Helper()
	r := rawMCP(t, http.MethodPost, url, "", testInitializeBody, nil)
	if r.status != http.StatusOK {
		t.Fatalf("initialize: status %d, body %q", r.status, r.body)
	}
	id := r.header.Get("Mcp-Session-Id")
	if id == "" {
		t.Fatal("initialize returned no Mcp-Session-Id")
	}
	return id
}

// inMemoryToolNames returns the names of the tools s lists over an in-memory
// session, following pagination.
func inMemoryToolNames(t *testing.T, s *mcp.Server) []string {
	t.Helper()
	ctx := t.Context()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	c := mcp.NewClient(&mcp.Implementation{Name: "count-test", Version: "0"}, nil)
	cs, err := c.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	var names []string
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatalf("list tools: %v", err)
		}
		names = append(names, tool.Name)
	}
	return names
}

// inMemoryToolCount returns how many tools s lists over an in-memory session.
func inMemoryToolCount(t *testing.T, s *mcp.Server) int {
	t.Helper()
	return len(inMemoryToolNames(t, s))
}

// mcpTestServer is a running newMCPHandler test server.
type mcpTestServer struct {
	url    string
	builds *atomic.Int32
	// ref is a server built the same way as the handler's, for tool-count
	// comparisons.
	ref *mcp.Server
	// liveSessions counts the sessions still open across every server the
	// handler built, without sending a request that would reset the idle clock.
	liveSessions func() int
}

// newMCPTestServer serves newMCPHandler over httptest with a build function that
// returns a real tool-bearing server and counts its calls. The Centreon behind it
// is a local fake answering the credential probe route, so tool calls never leave
// the machine.
func newMCPTestServer(t *testing.T, sessionTimeout time.Duration) mcpTestServer {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(fakeMux)
	t.Cleanup(fake.Close)
	client, err := newCentreonClient(fake.URL, &Config{Token: "t"}, nil, nil)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	var (
		builds  atomic.Int32
		mu      sync.Mutex
		servers []*mcp.Server
	)
	build := func(*http.Request) *mcp.Server {
		builds.Add(1)
		s := buildServer(client, logger, "http://centreon.test", false)
		mu.Lock()
		servers = append(servers, s)
		mu.Unlock()
		return s
	}
	srv := httptest.NewServer(newMCPHandler(build, logger, sessionTimeout))
	t.Cleanup(srv.Close)
	liveSessions := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, s := range servers {
			for range s.Sessions() {
				n++
			}
		}
		return n
	}
	return mcpTestServer{
		url:          srv.URL,
		builds:       &builds,
		ref:          buildServer(client, logger, "http://centreon.test", false),
		liveSessions: liveSessions,
	}
}

// newCountingMCPServer is newMCPTestServer with the production default timeout.
// It returns the /mcp URL, the build counter, and a reference server built the
// same way for tool-count comparisons.
func newCountingMCPServer(t *testing.T) (string, *atomic.Int32, *mcp.Server) {
	t.Helper()
	s := newMCPTestServer(t, defaultSessionTimeout)
	return s.url, s.builds, s.ref
}

// sessionScenario drives one request sequence against the /mcp URL; ref is a
// server built the same way as the handler's, for tool-count comparisons.
type sessionScenario func(t *testing.T, url string, ref *mcp.Server)

func scenarioInitializeOnly(t *testing.T, url string, _ *mcp.Server) {
	t.Helper()
	initSession(t, url)
}

// scenarioFullSession runs initialize, notifications/initialized, tools/list and
// tools/call on one session, checking the list is the complete tool set and the
// call is served, so a handler that returned nil everywhere would not pass.
func scenarioFullSession(t *testing.T, url string, ref *mcp.Server) {
	t.Helper()
	sid := initSession(t, url)
	if r := rawMCP(t, http.MethodPost, url, sid, testInitializedMsg, nil); r.status != http.StatusAccepted {
		t.Fatalf("notifications/initialized: status %d, body %q", r.status, r.body)
	}
	r := rawMCP(t, http.MethodPost, url, sid, testToolsListBody, nil)
	if r.status != http.StatusOK {
		t.Fatalf("tools/list: status %d, body %q", r.status, r.body)
	}
	result, _ := rpcPayload(t, r.body)["result"].(map[string]any)
	tools, _ := result["tools"].([]any)
	want := inMemoryToolCount(t, ref)
	if want == 0 || len(tools) != want {
		t.Fatalf("tools/list returned %d tools, a directly built server lists %d", len(tools), want)
	}
	r = rawMCP(t, http.MethodPost, url, sid, testToolsCallBody, nil)
	if r.status != http.StatusOK || !strings.Contains(r.body, "Connection successful") {
		t.Fatalf("tools/call: status %d, body %q", r.status, r.body)
	}
}

func scenarioTwoSessionsInterleaved(t *testing.T, url string, _ *mcp.Server) {
	t.Helper()
	a := initSession(t, url)
	b := initSession(t, url)
	for _, sid := range []string{a, b, a, b} {
		if r := rawMCP(t, http.MethodPost, url, sid, testToolsListBody, nil); r.status != http.StatusOK {
			t.Fatalf("tools/list on %s: status %d, body %q", sid, r.status, r.body)
		}
	}
}

// scenarioGetDeleteOnSession opens and drops the standalone SSE stream, deletes
// the session, then POSTs to the deleted session.
func scenarioGetDeleteOnSession(t *testing.T, url string, _ *mcp.Server) {
	t.Helper()
	sid := initSession(t, url)
	// The standalone SSE stream stays open, so read only the response headers
	// and then drop it. Requiring a 200 proves the GET reached the handler; the
	// generous deadline is only a hang guard, not an assertion.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatalf("build GET: %v", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Mcp-Session-Id", sid)
	req.Header.Set("Mcp-Protocol-Version", testSessionVersion)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET standalone stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET standalone stream: status %d, want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()
	cancel()
	if r := rawMCP(t, http.MethodDelete, url, sid, "", nil); r.status != http.StatusNoContent && r.status != http.StatusOK {
		t.Fatalf("DELETE: status %d, body %q", r.status, r.body)
	}
	if r := rawMCP(t, http.MethodPost, url, sid, testToolsListBody, nil); r.status != http.StatusNotFound {
		t.Fatalf("POST on a deleted session: status %d, want 404 (body %q)", r.status, r.body)
	}
}

func scenarioUnknownSessionID(t *testing.T, url string, _ *mcp.Server) {
	t.Helper()
	if r := rawMCP(t, http.MethodPost, url, "does-not-exist", testToolsListBody, nil); r.status != http.StatusNotFound {
		t.Fatalf("POST with unknown session id: status %d, want 404 (body %q)", r.status, r.body)
	}
}

// scenarioSDKClientConnect connects the real go-sdk client, which sends
// server/discover before initialize, and lists the complete tool set.
func scenarioSDKClientConnect(t *testing.T, url string, ref *mcp.Server) {
	t.Helper()
	var discover atomic.Int32
	httpClient := &http.Client{Transport: headerRoundTripper{discover: &discover}}
	c := mcp.NewClient(&mcp.Implementation{Name: "connect-test", Version: "0"}, nil)
	cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: httpClient, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	requireDiscoverSent(t, &discover)
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if got, want := len(tl.Tools), inMemoryToolCount(t, ref); got != want {
		t.Errorf("tools = %d, want %d", got, want)
	}
}

// scenarioForgedDiscoverHeader sends an initialize body that claims to be
// server/discover in its Mcp-Method header and no Mcp-Protocol-Version, the case
// where the SDK skips its header and body consistency check. The request must be
// refused without a session, so the header can only decline, never admit.
func scenarioForgedDiscoverHeader(t *testing.T, url string, _ *mcp.Server) {
	t.Helper()
	r := rawMCP(t, http.MethodPost, url, "", testInitializeBody, map[string]string{mcpMethodHeader: methodServerDiscover})
	if r.status != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (body %q)", r.status, r.body)
	}
	if sid := r.header.Get("Mcp-Session-Id"); sid != "" {
		t.Errorf("response carries session id %q, want none", sid)
	}
}

// TestMCPHandler_BuildsServerOncePerSession pins that the tool registry is built
// once per MCP session, not once per HTTP request, and not for the server/discover
// POST the go-sdk client sends first. An SDK update that asks for the server on
// other requests too, as go-sdk v1.8.0 did, fails this test.
func TestMCPHandler_BuildsServerOncePerSession(t *testing.T) {
	tests := []struct {
		name       string
		run        sessionScenario
		wantBuilds int32
	}{
		{"initialize only", scenarioInitializeOnly, 1},
		{"full session serves the complete tool set", scenarioFullSession, 1},
		{"two sessions interleaved build twice", scenarioTwoSessionsInterleaved, 2},
		{"GET and DELETE on a session add no build", scenarioGetDeleteOnSession, 1},
		{"unknown session id builds nothing", scenarioUnknownSessionID, 0},
		{"go-sdk client connect builds once", scenarioSDKClientConnect, 1},
		{"initialize claiming Mcp-Method server/discover builds nothing", scenarioForgedDiscoverHeader, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, builds, ref := newCountingMCPServer(t)
			tt.run(t, url, ref)
			if got := builds.Load(); got != tt.wantBuilds {
				t.Errorf("builds = %d, want %d", got, tt.wantBuilds)
			}
		})
	}
}

// waitSessionsClosed fails the test unless srv has no live session within 10s.
func waitSessionsClosed(t *testing.T, srv mcpTestServer, idle time.Duration) {
	t.Helper()
	const limit = 10 * time.Second
	deadline := time.Now().Add(limit)
	for srv.liveSessions() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("session still open %v after a %v idle timeout", limit, idle)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitSessionNotFound polls POSTs with the session id until one answers 404. It
// polls because the SDK closes the connection before the handler forgets the id
// (mcp/server.go:2473-2476 at go-sdk v1.9.0), and a POST in between is answered
// by the closing transport, not with 404.
func waitSessionNotFound(t *testing.T, url, sid string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		r := rawMCP(t, http.MethodPost, url, sid, testPingMsg, nil)
		if r.status == http.StatusNotFound {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("expired session id: status %d, want %d, body %q", r.status, http.StatusNotFound, r.body)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestMCPHandler_SessionTimeout pins that newMCPHandler passes its timeout to the
// SDK as an idle timeout: a session with no POST is closed and its id then
// answers 404, while a session that keeps sending POSTs outlives the timeout.
func TestMCPHandler_SessionTimeout(t *testing.T) {
	t.Run("idle session is closed and its id answers 404", func(t *testing.T) {
		idle := 500 * time.Millisecond
		srv := newMCPTestServer(t, idle)
		sid := initSession(t, srv.url)
		if r := rawMCP(t, http.MethodPost, srv.url, sid, testInitializedMsg, nil); r.status != http.StatusAccepted {
			t.Fatalf("notifications/initialized: status %d, body %q", r.status, r.body)
		}
		// Send nothing while waiting: a POST would restart the idle clock.
		waitSessionsClosed(t, srv, idle)
		waitSessionNotFound(t, srv.url, sid)
	})

	t.Run("POSTs inside the window keep the session open", func(t *testing.T) {
		idle := 2 * time.Second
		gap := 500 * time.Millisecond
		srv := newMCPTestServer(t, idle)
		sid := initSession(t, srv.url)
		if r := rawMCP(t, http.MethodPost, srv.url, sid, testInitializedMsg, nil); r.status != http.StatusAccepted {
			t.Fatalf("notifications/initialized: status %d, body %q", r.status, r.body)
		}
		// Five gaps total 2.5s, longer than the idle timeout, so only POSTs
		// restarting the clock can keep the session.
		for i := range 5 {
			time.Sleep(gap)
			r := rawMCP(t, http.MethodPost, srv.url, sid, testPingMsg, nil)
			if r.status != http.StatusOK {
				t.Fatalf("ping %d: status %d, body %q", i, r.status, r.body)
			}
			// A 200 alone could come from a closing transport; a result proves the
			// session answered.
			if _, ok := rpcPayload(t, r.body)["result"]; !ok {
				t.Fatalf("ping %d: no result in %q", i, r.body)
			}
		}
	})
}

// startGatewayRunHTTP starts runHTTP in gateway mode on a free loopback port
// (AllowHTTP, so the fake Centreon may be http) and returns the base URL.
// Shutdown is registered as a cleanup and waits for runHTTP to return.
func startGatewayRunHTTP(t *testing.T, logger *slog.Logger) string {
	t.Helper()
	port := freePort(t)
	cfg := &Config{
		Host:      "http://unused.invalid", // required field; unused in gateway mode
		Transport: transportHTTP,
		AuthMode:  authModeGateway,
		HTTPHost:  "127.0.0.1",
		HTTPPort:  port,
		AllowHTTP: true,
	}
	ctx, cancel := context.WithCancel(t.Context())
	errCh := make(chan error, 1)
	go func() { errCh <- runHTTP(ctx, cfg, logger, nil) }()
	t.Cleanup(func() {
		cancel()
		waitRunReturn(t, errCh, "runHTTP")
	})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitForHealth(t, base+"/health")
	return base
}

// TestRunHTTP_GatewayFailedConnectHitsCentreonOnce pins that a go-sdk client
// connect whose credentials Centreon rejects costs exactly one upstream attempt,
// although the client sends server/discover before initialize, so a wrong password
// counts once toward an account lockout. It also fails if an SDK update asks for
// the server more than once per session-creating request, as go-sdk v1.8.0 did.
func TestRunHTTP_GatewayFailedConnectHitsCentreonOnce(t *testing.T) {
	var logins, probeHits atomic.Int32
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, _ *http.Request) {
		logins.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	})
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		probeHits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	base := startGatewayRunHTTP(t, slog.New(slog.DiscardHandler))

	tests := []struct {
		name    string
		headers map[string]string
		counter *atomic.Int32
	}{
		{
			name:    "bad password",
			headers: map[string]string{"X-Centreon-Host": fake.URL, "X-Centreon-Username": "admin", "X-Centreon-Password": "wrong"},
			counter: &logins,
		},
		{
			name:    "bad token",
			headers: map[string]string{"X-Centreon-Host": fake.URL, "X-Centreon-Token": "bad"},
			counter: &probeHits,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.counter.Store(0)
			var discover atomic.Int32
			httpClient := &http.Client{Transport: headerRoundTripper{discover: &discover, headers: tt.headers}}
			c := mcp.NewClient(&mcp.Implementation{Name: "failed-connect-test", Version: "0"}, nil)
			cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: base + "/mcp", HTTPClient: httpClient, DisableStandaloneSSE: true}, nil)
			if err == nil {
				_ = cs.Close()
				t.Fatal("connect succeeded with rejected credentials")
			}
			requireDiscoverSent(t, &discover)
			if got := tt.counter.Load(); got != 1 {
				t.Errorf("upstream attempts = %d, want exactly 1", got)
			}
		})
	}
}

// syncBuffer is a bytes.Buffer safe for concurrent slog writes and test reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// headerRoundTripper adds fixed headers to every outgoing request and counts the
// server/discover POSTs the client sends, so a test that depends on the client's
// discover-then-initialize opening can check the opening happened.
type headerRoundTripper struct {
	headers  map[string]string
	discover *atomic.Int32
}

func (h headerRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if r.Method == http.MethodPost && r.Header.Get(mcpMethodHeader) == methodServerDiscover {
		h.discover.Add(1)
	}
	for k, v := range h.headers {
		r.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// requireDiscoverSent fails the test when the client sent no server/discover POST,
// so an SDK update that stops sending it cannot make a discover test pass vacuously.
func requireDiscoverSent(t *testing.T, discover *atomic.Int32) {
	t.Helper()
	if discover.Load() == 0 {
		t.Fatal("client sent no server/discover POST; the test no longer covers it")
	}
}

// TestRunHTTP_GatewaySessionBuildsOnce drives a real MCP client through the
// gateway (connect, tools/list, tools/call) and pins that the per-session Centreon
// client and tool registry are created once for the whole connect, not once per
// HTTP request, while the tool call is still served by the session. The go-sdk
// v1.9.0 client opens with a server/discover POST (mcp/client.go:329) before the
// legacy initialize; the test checks that opening happened, so the single build
// shows discover costs none.
func TestRunHTTP_GatewaySessionBuildsOnce(t *testing.T) {
	var logins atomic.Int32
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, _ *http.Request) {
		n := logins.Add(1)
		writeJSON(t, w, map[string]any{"security": map[string]any{"token": fmt.Sprintf("tok-%d", n)}})
	})
	fakeMux.HandleFunc("GET /centreon/api/latest/logout", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	var logs syncBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	base := startGatewayRunHTTP(t, logger)

	var discover atomic.Int32
	httpClient := &http.Client{Transport: headerRoundTripper{discover: &discover, headers: map[string]string{
		"X-Centreon-Host":     fake.URL,
		"X-Centreon-Username": "admin",
		"X-Centreon-Password": "secret",
	}}}
	c := mcp.NewClient(&mcp.Implementation{Name: "build-once-test", Version: "0"}, nil)
	// DisableStandaloneSSE: the persistent server-initiated stream would block
	// graceful shutdown (see TestRunHTTP_EnvToolResponseReportsRedactedHost).
	cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: base + "/mcp", HTTPClient: httpClient, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(tl.Tools) == 0 {
		t.Fatal("tools/list returned no tools")
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "centreon_connection_test"})
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if res.IsError || !strings.Contains(callToolText(t, res), "Connection successful") {
		t.Fatalf("tool call should succeed, got error=%v text=%q", res.IsError, callToolText(t, res))
	}

	if got := logins.Load(); got != 1 {
		t.Errorf("logins = %d, want 1", got)
	}
	requireDiscoverSent(t, &discover)
	// Requests after connect (tools/list, tools/call, ...) carry a session id, so
	// they must not have built anything either.
	if got := strings.Count(logs.String(), "gateway: created per-request client"); got != 1 {
		t.Errorf("per-session client created %d times for one connect, want 1; log:\n%s", got, logs.String())
	}
}

// TestMCPHandler_RejectsOversizedBody pins the explicit request-body cap: a POST
// body over maxRequestBodyBytes gets 413, one exactly at the cap does not. The
// padding sits inside a JSON string so the at-limit body is a valid message.
func TestMCPHandler_RejectsOversizedBody(t *testing.T) {
	url, _, _ := newCountingMCPServer(t)

	// padded returns a JSON-RPC message of exactly size bytes.
	padded := func(size int) string {
		const head = `{"jsonrpc":"2.0","method":"notifications/x","params":{"pad":"`
		const tail = `"}}`
		return head + strings.Repeat("a", size-len(head)-len(tail)) + tail
	}
	paddedInit := func(size int) string {
		const head = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"`
		const tail = `","version":"1"}}}`
		return head + strings.Repeat("a", size-len(head)-len(tail)) + tail
	}

	t.Run("new session: one byte over the cap", func(t *testing.T) {
		r := rawMCP(t, http.MethodPost, url, "", paddedInit(maxRequestBodyBytes+1), nil)
		if r.status != http.StatusRequestEntityTooLarge {
			t.Errorf("status = %d, want 413", r.status)
		}
	})
	t.Run("new session: exactly at the cap", func(t *testing.T) {
		r := rawMCP(t, http.MethodPost, url, "", paddedInit(maxRequestBodyBytes), nil)
		if r.status != http.StatusOK {
			t.Errorf("status = %d, want 200 (body %.200q)", r.status, r.body)
		}
	})
	t.Run("existing session: one byte over the cap", func(t *testing.T) {
		sid := initSession(t, url)
		r := rawMCP(t, http.MethodPost, url, sid, padded(maxRequestBodyBytes+1), nil)
		if r.status != http.StatusRequestEntityTooLarge {
			t.Errorf("status = %d, want 413", r.status)
		}
	})
}

// TestMCPHandler_Rejects2026ProtocolOnStatefulHandler pins that a request claiming
// protocol 2026-07-28 reaches our stateful handler and is rejected with JSON-RPC
// error -32022 listing the legacy versions it does accept (go-sdk v1.9.0
// mcp/streamable.go:1688-1717), instead of a plain-text 400. It also pins that the
// handler stays stateful, which the once-per-session build relies on (see
// newMCPHandler).
func TestMCPHandler_Rejects2026ProtocolOnStatefulHandler(t *testing.T) {
	url, _, _ := newCountingMCPServer(t)

	const requested = "2026-07-28"
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{%q:%q}}}`, mcp.MetaKeyProtocolVersion, requested)
	r := rawMCP(t, http.MethodPost, url, "", body, map[string]string{"Mcp-Protocol-Version": requested})
	if r.status != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %q)", r.status, r.body)
	}
	var env struct {
		Error struct {
			Code int `json:"code"`
			Data struct {
				Supported []string `json:"supported"`
				Requested string   `json:"requested"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(r.body), &env); err != nil {
		t.Fatalf("body is not a JSON-RPC error: %v (body %q)", err, r.body)
	}
	if env.Error.Code != mcp.CodeUnsupportedProtocolVersion {
		t.Errorf("error code = %d, want %d", env.Error.Code, mcp.CodeUnsupportedProtocolVersion)
	}
	if len(env.Error.Data.Supported) == 0 {
		t.Error("data.supported is empty, a client needs the legacy list to fall back")
	}
	if slices.Contains(env.Error.Data.Supported, requested) {
		t.Errorf("data.supported %v must not include the rejected %s", env.Error.Data.Supported, requested)
	}
	if env.Error.Data.Requested != requested {
		t.Errorf("data.requested = %q, want %q", env.Error.Data.Requested, requested)
	}
}

// newProbeOnlyClient returns a Centreon client for a fake that answers only the
// credential probe.
func newProbeOnlyClient(t *testing.T) *centreon.Client {
	t.Helper()
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(fakeMux)
	t.Cleanup(fake.Close)
	client, err := newCentreonClient(fake.URL, &Config{Token: "t"}, nil, nil)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return client
}

// toolsListCount sends tools/list on a session and returns the number of tools
// in the JSON-RPC result, failing on a non-200 status or a missing result.
func toolsListCount(t *testing.T, url, sid string) int {
	t.Helper()
	r := rawMCP(t, http.MethodPost, url, sid, testToolsListBody, nil)
	if r.status != http.StatusOK {
		t.Fatalf("tools/list on %s: status %d, body %q", sid, r.status, r.body)
	}
	result, ok := rpcPayload(t, r.body)["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/list on %s: no result in %q", sid, r.body)
	}
	tools, _ := result["tools"].([]any)
	return len(tools)
}

// TestServerSource_EnvModeSharesOneServer pins the env-mode half of #94: the
// source returns one server, built when the source is made, for every
// session-creating request; two sessions then live on that one server and are
// both served the full tool set, and deleting one removes it from the shared
// server while the other keeps working.
func TestServerSource_EnvModeSharesOneServer(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	client := newProbeOnlyClient(t)
	cfg := &Config{Transport: transportHTTP, AuthMode: authModeEnv}
	src := serverSource(cfg, client, "http://centreon.test", nil, logger, nil)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
	shared := src(req)
	if shared == nil || src(req) != shared {
		t.Fatal("env-mode source must return the same non-nil server on every call")
	}
	// A separately built server gives the expected tool count without adding a
	// session to the shared one.
	want := inMemoryToolCount(t, buildServer(client, logger, "http://centreon.test", false))
	if want == 0 {
		t.Fatal("reference server lists no tools")
	}

	srv := httptest.NewServer(newMCPHandler(src, logger, defaultSessionTimeout))
	t.Cleanup(srv.Close)
	a := initSession(t, srv.URL)
	b := initSession(t, srv.URL)
	if n := countSessions(shared); n != 2 {
		t.Fatalf("sessions on the shared server = %d, want 2", n)
	}
	for _, sid := range []string{a, b} {
		if got := toolsListCount(t, srv.URL, sid); got != want {
			t.Fatalf("tools/list on %s returned %d tools, want %d", sid, got, want)
		}
	}
	if r := rawMCP(t, http.MethodDelete, srv.URL, a, "", nil); r.status != http.StatusNoContent && r.status != http.StatusOK {
		t.Fatalf("DELETE: status %d, body %q", r.status, r.body)
	}
	waitSessionNotFound(t, srv.URL, a)
	deadline := time.Now().Add(5 * time.Second)
	for countSessions(shared) != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("sessions on the shared server after deleting one = %d, want 1", countSessions(shared))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := toolsListCount(t, srv.URL, b); got != want {
		t.Fatalf("tools/list on the remaining session returned %d tools, want %d", got, want)
	}
}

// TestServerSource_EnvModeHonoursReadOnly pins that the env-mode source builds
// its shared server with the configured read-only setting: with MCP_READ_ONLY
// set, a mutating tool is not offered and a call to it gets the unknown-tool
// protocol error; without it, the call is served (here as a tool-level result
// from the probe-only client).
func TestServerSource_EnvModeHonoursReadOnly(t *testing.T) {
	for _, readOnly := range []bool{true, false} {
		t.Run(fmt.Sprintf("readOnly=%v", readOnly), func(t *testing.T) {
			cfg := &Config{Transport: transportHTTP, AuthMode: authModeEnv, ReadOnly: readOnly}
			src := serverSource(cfg, newProbeOnlyClient(t), "http://centreon.test", nil, slog.New(slog.DiscardHandler), nil)
			shared := src(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody))

			clientTransport, serverTransport := mcp.NewInMemoryTransports()
			ss, err := shared.Connect(t.Context(), serverTransport, nil)
			if err != nil {
				t.Fatalf("server connect: %v", err)
			}
			t.Cleanup(func() { _ = ss.Close() })
			cs, err := mcp.NewClient(&mcp.Implementation{Name: "read-only-test", Version: "0"}, nil).Connect(t.Context(), clientTransport, nil)
			if err != nil {
				t.Fatalf("client connect: %v", err)
			}
			t.Cleanup(func() { _ = cs.Close() })

			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "centreon_host_delete", Arguments: map[string]any{"id": 1}})
			if readOnly {
				const want = `unknown tool "centreon_host_delete"`
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("readOnly=true: err = %v, want a protocol error containing %s", err, want)
				}
				return
			}
			if err != nil {
				t.Fatalf("readOnly=false: call tool: %v (result %v)", err, res)
			}
		})
	}
}

// hostDeleteIsHidden reports whether a call to centreon_host_delete over cs gets
// the unknown-tool protocol error (the tool is hidden) rather than being served.
func hostDeleteIsHidden(t *testing.T, cs *mcp.ClientSession) bool {
	t.Helper()
	_, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "centreon_host_delete", Arguments: map[string]any{"id": 1}})
	return err != nil && strings.Contains(err.Error(), `unknown tool "centreon_host_delete"`)
}

// TestServerSource_GatewayModeHonoursReadOnly pins that a gateway session's
// server is built with the configured read-only setting: a mutating tool is
// hidden when MCP_READ_ONLY is set and served when it is not.
func TestServerSource_GatewayModeHonoursReadOnly(t *testing.T) {
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{"security": map[string]any{"token": "tok"}})
	})
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(fakeMux)
	t.Cleanup(fake.Close)

	for _, readOnly := range []bool{true, false} {
		t.Run(fmt.Sprintf("readOnly=%v", readOnly), func(t *testing.T) {
			cfg := &Config{Transport: transportHTTP, AuthMode: authModeGateway, AllowHTTP: true, ReadOnly: readOnly}
			src := serverSource(cfg, nil, "", NewTokenCache(tokenCacheTTL), slog.New(slog.DiscardHandler), nil)
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
			r.Header.Set("X-Centreon-Host", fake.URL)
			r.Header.Set("X-Centreon-Username", "alice")
			r.Header.Set("X-Centreon-Password", "pw")
			s := src(r)
			if s == nil {
				t.Fatal("gateway-mode source returned nil for a valid request")
			}
			cs := mcptest.Connect(t, s)
			if got := hostDeleteIsHidden(t, cs); got != readOnly {
				t.Errorf("readOnly=%v: centreon_host_delete hidden = %v", readOnly, got)
			}
		})
	}
}

// TestRunStdio_HonoursReadOnly pins that runStdio builds its server with the
// configured read-only setting: a mutating tool is hidden when MCP_READ_ONLY is
// set and served when it is not.
func TestRunStdio_HonoursReadOnly(t *testing.T) {
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	for _, readOnly := range []bool{true, false} {
		t.Run(fmt.Sprintf("readOnly=%v", readOnly), func(t *testing.T) {
			cfg := &Config{Host: fake.URL, Token: "tok-stdio", Transport: transportStdio, AllowHTTP: true, ReadOnly: readOnly}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			clientTransport, serverTransport := mcp.NewInMemoryTransports()
			errCh := make(chan error, 1)
			go func() { errCh <- runStdio(ctx, cfg, slog.New(slog.DiscardHandler), nil, serverTransport) }()
			c := mcp.NewClient(&mcp.Implementation{Name: "read-only-stdio-test", Version: "0"}, nil)
			cs := connectStdio(t, ctx, c, clientTransport, errCh)
			if got := hostDeleteIsHidden(t, cs); got != readOnly {
				t.Errorf("readOnly=%v: centreon_host_delete hidden = %v", readOnly, got)
			}
			_ = cs.Close()
			cancel()
			waitRunReturn(t, errCh, "runStdio", context.Canceled)
		})
	}
}

// TestServerSource_GatewayModeBuildsPerRequest pins that gateway mode still goes
// through gatewayServer for each session-creating request: a request with no
// X-Centreon-Host gets no server, two requests with different credentials each
// log in and get their own server, and a repeat of the first credentials gets a
// third server.
func TestServerSource_GatewayModeBuildsPerRequest(t *testing.T) {
	var logins atomic.Int32
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc("POST /centreon/api/latest/login", func(w http.ResponseWriter, _ *http.Request) {
		n := logins.Add(1)
		writeJSON(t, w, map[string]any{"security": map[string]any{"token": fmt.Sprintf("tok-%d", n)}})
	})
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(fakeMux)
	t.Cleanup(fake.Close)

	cfg := &Config{Transport: transportHTTP, AuthMode: authModeGateway, AllowHTTP: true}
	src := serverSource(cfg, nil, "", NewTokenCache(tokenCacheTTL), slog.New(slog.DiscardHandler), nil)

	noHost := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
	if s := src(noHost); s != nil {
		t.Fatal("gateway-mode source returned a server for a request without X-Centreon-Host")
	}

	request := func(user, pass string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", http.NoBody)
		r.Header.Set("X-Centreon-Host", fake.URL)
		r.Header.Set("X-Centreon-Username", user)
		r.Header.Set("X-Centreon-Password", pass)
		return r
	}
	first := src(request("alice", "pw-a"))
	second := src(request("bob", "pw-b"))
	if first == nil || second == nil {
		t.Fatalf("gateway-mode source returned nil for a valid request: first=%v second=%v", first != nil, second != nil)
	}
	if first == second {
		t.Fatal("two gateway requests with different credentials got the same server")
	}
	if got := logins.Load(); got != 2 {
		t.Fatalf("logins = %d, want 2 (one per credential pair)", got)
	}
	// A repeat of the first credentials reuses the cached Centreon session (no
	// new login) but still gets its own server: gateway servers are never cached.
	third := src(request("alice", "pw-a"))
	if third == nil || third == first || third == second {
		t.Fatal("a repeat gateway request with the same credentials must get its own non-nil server")
	}
	if got := logins.Load(); got != 2 {
		t.Fatalf("logins after a repeat request = %d, want 2 (the token cache serves the repeat)", got)
	}
}

func countSessions(s *mcp.Server) int {
	n := 0
	for range s.Sessions() {
		n++
	}
	return n
}

// TestRunHTTP_EnvModeBuildsServerOnce pins that runHTTP in env mode serves every
// session from the one server serverSource builds at startup: two client
// sessions are served, and the startup line that the build logs appears once.
func TestRunHTTP_EnvModeBuildsServerOnce(t *testing.T) {
	fakeMux := http.NewServeMux()
	fakeMux.HandleFunc(credentialProbeRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, map[string]any{})
	})
	fake := httptest.NewServer(fakeMux)
	defer fake.Close()

	var logs syncBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	port := freePort(t)
	cfg := &Config{
		Host:      fake.URL,
		Token:     "tok-env", // token auth: no login round-trip, no shutdown logout
		Transport: transportHTTP,
		AuthMode:  authModeEnv,
		HTTPHost:  "127.0.0.1",
		HTTPPort:  port,
		AllowHTTP: true, // fake Centreon (httptest) is http loopback
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- runHTTP(ctx, cfg, logger, nil) }()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitForHealth(t, base+"/health")

	for i := range 2 {
		c := mcp.NewClient(&mcp.Implementation{Name: "env-build-once-test", Version: "0"}, nil)
		// DisableStandaloneSSE: the persistent server-initiated stream would block
		// graceful shutdown (see TestRunHTTP_EnvToolResponseReportsRedactedHost).
		cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: base + "/mcp", DisableStandaloneSSE: true}, nil)
		if err != nil {
			t.Fatalf("client %d connect: %v", i, err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		tl, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatalf("client %d list tools: %v", i, err)
		}
		if len(tl.Tools) == 0 {
			t.Fatalf("client %d: tools/list returned no tools", i)
		}
	}
	if got := strings.Count(logs.String(), "mcp: built the env-mode server once"); got != 1 {
		t.Errorf("env-mode server build logged %d times for two sessions, want 1; log:\n%s", got, logs.String())
	}

	cancel()
	waitRunReturn(t, errCh, "runHTTP")
}
