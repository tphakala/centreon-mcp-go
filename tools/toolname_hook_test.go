package tools

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

// TestAllTools_ClientLogsNameTheCalledTool calls every tool through an
// in-memory MCP session against a client whose transport always fails, and
// requires every record the client logs for the call to carry the called tool's
// name as its "tool" attribute. The name is set by the call hook NewRegistrar
// installs, so the test fails for every tool when the hook is missing, and for
// a tool whose handler sets another name or drops its context before its first
// Centreon call.
//
// Limits: it reaches only each tool's first Centreon call, made with
// required-only arguments against a failing transport, so later calls (404
// fallbacks, includeInherited resolution, macro reads before an update, the
// notification policy fallback) are not checked. It builds the server with
// newToolServer, not the production buildServer, so it relies on buildServer
// calling NewRegistrar (server.go).
func TestAllTools_ClientLogsNameTheCalledTool(t *testing.T) {
	var trips atomic.Int64
	var clientLogs bytes.Buffer
	client, err := centreon.NewClient(
		"https://centreon.invalid",
		centreon.WithAPIToken("tok"),
		centreon.WithHTTPClient(&http.Client{Transport: countingFailRoundTripper{&trips}}),
		centreon.WithLogger(slog.New(slog.NewJSONHandler(&clientLogs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	s := newToolServer("toolname-hook", client, nil, "https://display.example.com", false)
	ctx := t.Context()
	cs := connectServerSession(t, ctx, s)

	var listed []*mcp.Tool
	for tool, lerr := range cs.Tools(ctx, nil) {
		if lerr != nil {
			t.Fatalf("listing tools: %v", lerr)
		}
		listed = append(listed, tool)
	}
	if len(listed) == 0 {
		t.Fatal("no tools registered")
	}

	// Sequential on purpose: the counter and the log buffer are shared and
	// reset per tool, as in TestAllTools_ErrorNeverEchoesCredential.
	for _, tool := range listed {
		t.Run(tool.Name, func(t *testing.T) {
			args := sweepArgs(t, tool)
			trips.Store(0)
			clientLogs.Reset()
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name, Arguments: args})
			if err != nil {
				t.Fatalf("protocol error: %v", err)
			}
			if trips.Load() == 0 {
				t.Fatalf("call never reached Centreon (args %v); add an override in sweepArgOverrides: %s", args, resultText(res))
			}
			requireClientLogsNamed(t, clientLogs.String(), tool.Name)
		})
	}
}

// requireClientLogsNamed requires at least one JSON log line in logs and the
// "tool" attribute of every line to equal want.
func requireClientLogsNamed(t *testing.T, logs, want string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(logs), "\n")
	if len(lines) == 1 && lines[0] == "" {
		t.Fatal("the client logged nothing for the call")
	}
	for _, line := range lines {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("client log line is not JSON: %v: %q", err, line)
		}
		if got := rec["tool"]; got != want {
			t.Errorf("client log record has tool = %v, want %q: %s", got, want, line)
		}
	}
}
