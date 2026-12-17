package tools

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

// failRoundTripper fails every request with a resolver error, so a client call
// deterministically yields a credential-bearing *url.Error without real DNS.
type failRoundTripper struct{}

func (failRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, &net.DNSError{Err: "no such host", Name: leakUser, IsNotFound: true}
}

// credBaseURL is a base URL whose password holds a '/', so url.Parse reads
// leakUser as the host and the credential survives into every request URL and
// the resulting *url.Error (the #63/#71 leak shape).
const credBaseURL = "https://" + leakUser + ":1234/" + leakPassword + "@centreon.invalid"

// TestToolHandlers_ErrorNeverEchoesCredential covers the macro read sink that
// the update handlers reach only when setMacros or removeMacros is given: the
// handler reads the object first and the read error goes through
// macroEditCall.plan (macro_merge.go). TestAllTools_ErrorNeverEchoesCredential
// sends required fields only, so it always takes the write sink instead. Each
// row drives a handler against a real centreon.Client whose base URL carries a
// credential and whose every request fails, and asserts the client-facing text
// never contains the credential.
func TestToolHandlers_ErrorNeverEchoesCredential(t *testing.T) {
	client, err := centreon.NewClient(
		credBaseURL,
		centreon.WithAPIToken("tok"), // a token makes the client issue the request directly (no login round trip)
		centreon.WithHTTPClient(&http.Client{Transport: failRoundTripper{}}),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	log := testLogger(t)
	ctx := t.Context()
	req := &mcp.CallToolRequest{}

	cases := []struct {
		name string
		run  func() (*mcp.CallToolResult, any, error)
	}{
		{"host_template_update_macros", func() (*mcp.CallToolResult, any, error) {
			v := "x"
			return hostTemplateUpdateHandler(client, log)(ctx, req, UpdateHostTemplateInput{ID: 1, SetMacros: []SetMacroInput{{Name: "A", Value: &v}}})
		}},
		{"service_template_update_macros", func() (*mcp.CallToolResult, any, error) {
			// SetMacros makes the handler read the template first, so this runs
			// the macro read sink through macroEditCall.
			v := "x"
			return serviceTemplateUpdateHandler(client, log)(ctx, req, UpdateServiceTemplateInput{ID: 1, SetMacros: []SetMacroInput{{Name: "A", Value: &v}}})
		}},
		{"host_update_macros", func() (*mcp.CallToolResult, any, error) {
			// SetMacros makes the handler read the host first; the failing
			// transport yields a *url.Error, so versionSensitiveReason falls
			// through to redact.Reason.
			v := "x"
			return hostUpdateHandler(client, log)(ctx, req, UpdateHostInput{ID: 1, SetMacros: []SetMacroInput{{Name: "A", Value: &v}}})
		}},
		{"service_update_macros", func() (*mcp.CallToolResult, any, error) {
			v := "x"
			return serviceUpdateHandler(client, log)(ctx, req, UpdateServiceInput{ID: 1, SetMacros: []SetMacroInput{{Name: "A", Value: &v}}})
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, _, err := tc.run()
			if err != nil {
				t.Fatalf("handler returned a Go error: %v", err)
			}
			if !res.IsError {
				t.Fatal("expected an error result from the failing client")
			}
			assertNoCredential(t, textOf(t, res))
		})
	}
}

// countingFailRoundTripper fails every request like failRoundTripper and counts
// the requests, so the sweep can prove each tool call reached the client.
type countingFailRoundTripper struct{ n *atomic.Int64 }

func (c countingFailRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return failRoundTripper{}.RoundTrip(r)
}

// sweepArgOverrides supplies argument values a handler validates before it calls
// Centreon (resource type, RFC3339 times with end after start, command type).
// Without them the call ends in a local validation error and the sink under
// test never runs.
var sweepArgOverrides = map[string]map[string]any{
	"centreon_command_create":          {"type": "check"},
	"centreon_downtime_host_create":    {"startTime": "2030-01-01T00:00:00Z", "endTime": "2030-01-01T01:00:00Z"},
	"centreon_downtime_service_create": {"startTime": "2030-01-01T00:00:00Z", "endTime": "2030-01-01T01:00:00Z"},
	"centreon_resource_acknowledge":    {"type": "host"},
	"centreon_resource_check":          {"type": "host"},
	"centreon_resource_comment":        {"type": "host"},
	"centreon_resource_downtime":       {"type": "host", "startTime": "2030-01-01T00:00:00Z", "endTime": "2030-01-01T01:00:00Z"},
	"centreon_resource_submit":         {"type": "host"},
}

// sweepSchemaKeywords are the JSON Schema keywords the argument generator
// understands. Any other keyword on a schema node it visits fails the test.
var sweepSchemaKeywords = []string{"type", "description", "properties", "required", "additionalProperties", "items"}

// TestAllTools_ErrorNeverEchoesCredential calls every tool that RegisterAll
// registers, through an in-memory MCP session, against a real centreon.Client
// whose base URL carries a credential and whose every request fails. Arguments
// are generated from each tool's input schema (required fields only, plus
// sweepArgOverrides). For each tool it requires that the call reached the
// transport and returned an error result, then asserts the credential is absent
// from the result text, the structured content and the tools logger output.
//
// It covers the error path of the first Centreon call each tool makes with
// required-only arguments. Code that runs only after a 404 or after an earlier
// successful call is not reachable through a transport that always fails, and
// the per-handler tests with stubbed client functions cover those paths.
func TestAllTools_ErrorNeverEchoesCredential(t *testing.T) {
	var trips atomic.Int64
	client, err := centreon.NewClient(
		credBaseURL,
		centreon.WithAPIToken("tok"),
		centreon.WithHTTPClient(&http.Client{Transport: countingFailRoundTripper{&trips}}),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := mcp.NewServer(&mcp.Implementation{Name: "leak-sweep", Version: "test"}, nil)
	RegisterAll(s, client, logger, "https://display.example.com", false)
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
	checkSweepOverrides(t, listed)

	// Sequential on purpose: the counter and the log buffer are shared and
	// reset per tool, so a leak or a round trip is attributed to one tool.
	for _, tool := range listed {
		t.Run(tool.Name, func(t *testing.T) {
			sweepTool(t, cs, tool, &trips, &logs)
		})
	}
}

// sweepTool calls one tool and checks it reached the client, failed, and leaked
// the planted credential through no channel.
func sweepTool(t *testing.T, cs *mcp.ClientSession, tool *mcp.Tool, trips *atomic.Int64, logs *bytes.Buffer) {
	t.Helper()
	args := sweepArgs(t, tool)
	trips.Store(0)
	logs.Reset()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name, Arguments: args})
	if err != nil {
		t.Fatalf("protocol error: %v", err)
	}
	if trips.Load() == 0 {
		t.Fatalf("call never reached Centreon (args %v); add an override in sweepArgOverrides: %s", args, resultText(res))
	}
	if !res.IsError {
		t.Fatal("expected an error result from the failing client")
	}
	sc, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	assertNoCredential(t, resultText(res))
	assertNoCredential(t, string(sc))
	assertNoCredential(t, logs.String())
}

// resultText joins the text of every content item.
func resultText(res *mcp.CallToolResult) string {
	var b bytes.Buffer
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// checkSweepOverrides fails when an override names a tool or a field that no
// longer exists, so the table cannot rot silently.
func checkSweepOverrides(t *testing.T, listed []*mcp.Tool) {
	t.Helper()
	props := map[string]map[string]json.RawMessage{}
	for _, tool := range listed {
		node := schemaNode(t, tool.Name, rawSchema(t, tool))
		props[tool.Name] = schemaProperties(t, tool.Name, node)
	}
	for _, name := range slices.Sorted(maps.Keys(sweepArgOverrides)) {
		p, ok := props[name]
		if !ok {
			t.Errorf("sweepArgOverrides names %s, which is not a registered tool", name)
			continue
		}
		for field := range sweepArgOverrides[name] {
			if _, ok := p[field]; !ok {
				t.Errorf("sweepArgOverrides sets %s.%s, which is not in its input schema", name, field)
			}
		}
	}
}

func rawSchema(t *testing.T, tool *mcp.Tool) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatalf("%s: marshal input schema: %v", tool.Name, err)
	}
	return b
}

// sweepArgs builds arguments holding every required field, generated from the
// schema, with sweepArgOverrides applied on top.
func sweepArgs(t *testing.T, tool *mcp.Tool) map[string]any {
	t.Helper()
	args := map[string]any{}
	maps.Copy(args, sweepArgOverrides[tool.Name])
	node := schemaNode(t, tool.Name, rawSchema(t, tool))
	props := schemaProperties(t, tool.Name, node)
	for _, name := range schemaRequired(t, tool.Name, node) {
		if _, ok := args[name]; ok {
			continue
		}
		args[name] = sweepValue(t, tool.Name+"."+name, props[name])
	}
	return args
}

// sweepValue generates a value for one schema node. Unknown keywords and types
// fail the test so a new schema shape is handled deliberately, never skipped.
func sweepValue(t *testing.T, path string, raw json.RawMessage) any {
	t.Helper()
	node := schemaNode(t, path, raw)
	switch typ := schemaType(t, path, node); typ {
	case "integer":
		return 1
	case "string":
		return "x"
	case "boolean":
		return false
	case "array":
		return []any{}
	case "object":
		props := schemaProperties(t, path, node)
		out := map[string]any{}
		for _, name := range schemaRequired(t, path, node) {
			out[name] = sweepValue(t, path+"."+name, props[name])
		}
		return out
	default:
		t.Fatalf("%s: schema type %q is not handled by the sweep generator; extend sweepValue or add an override", path, typ)
		return nil
	}
}

func schemaNode(t *testing.T, path string, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var node map[string]json.RawMessage
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatalf("%s: schema %s is not an object: %v", path, raw, err)
	}
	for k := range node {
		if !slices.Contains(sweepSchemaKeywords, k) {
			t.Fatalf("%s: schema keyword %q is not handled by the sweep generator; extend it or add an override", path, k)
		}
	}
	return node
}

// schemaType returns the node's type, reading ["null", T] (an optional pointer
// field) as T.
func schemaType(t *testing.T, path string, node map[string]json.RawMessage) string {
	t.Helper()
	var one string
	if err := json.Unmarshal(node["type"], &one); err == nil {
		return one
	}
	var many []string
	if err := json.Unmarshal(node["type"], &many); err != nil || len(many) != 2 || many[0] != "null" {
		t.Fatalf("%s: unsupported schema type %s", path, node["type"])
	}
	return many[1]
}

func schemaProperties(t *testing.T, path string, node map[string]json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	props := map[string]json.RawMessage{}
	if raw, ok := node["properties"]; ok {
		if err := json.Unmarshal(raw, &props); err != nil {
			t.Fatalf("%s: properties: %v", path, err)
		}
	}
	return props
}

func schemaRequired(t *testing.T, path string, node map[string]json.RawMessage) []string {
	t.Helper()
	var req []string
	if raw, ok := node["required"]; ok {
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatalf("%s: required: %v", path, err)
		}
	}
	return req
}
