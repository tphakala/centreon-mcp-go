package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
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

// countingFailRoundTripper fails every request like failRoundTripper and counts
// the requests.
type countingFailRoundTripper struct{ n *atomic.Int64 }

func (c countingFailRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return failRoundTripper{}.RoundTrip(r)
}

// sweepResponse is one scripted answer of the sweep transport.
type sweepResponse int

const (
	respTransportError sweepResponse = iota // failRoundTripper: the client returns a *url.Error
	respOKEmpty                             // 200, body {}
	respRouteNotFound                       // 404, message starts "No route found for"
	respNotFound                            // 404, resource message
	respConflict                            // 409
	respServerError                         // 500
)

// GET /platform/versions bodies of Centreon 25.10.20 and 26.10.2.
const (
	versions2510 = `{"web":{"version":"25.10.20","major":"25","minor":"10","fix":"20"},"modules":{},"widgets":{}}`
	versions2610 = `{"web":{"version":"26.10.2","major":"26","minor":"10","fix":"2"},"modules":{},"widgets":{}}`
)

// sweepResponses lists every kind, in constant order. The grid is the product
// of this list with itself.
var sweepResponses = []sweepResponse{
	respTransportError, respOKEmpty, respRouteNotFound, respNotFound, respConflict, respServerError,
}

var sweepResponseNames = [...]string{
	respTransportError: "transport_error",
	respOKEmpty:        "ok_empty",
	respRouteNotFound:  "http_404_route",
	respNotFound:       "http_404",
	respConflict:       "http_409",
	respServerError:    "http_500",
}

func (r sweepResponse) String() string { return sweepResponseNames[r] }

// scriptedRoundTripper answers the first request of a tool call with first and
// every later request with rest, and records the request methods in order. The
// HTTP error bodies echo the request line, which carries the credential, so a
// sink that renders the server message leaks it. It is safe for concurrent use
// because centreon_platform_status sends several requests at once.
type scriptedRoundTripper struct {
	first, rest sweepResponse
	// versions, when set, answers GET /platform/versions outside the script and
	// unrecorded, so a tool that checks the version first reaches its own request.
	versions string

	mu      sync.Mutex
	methods []string
}

func (s *scriptedRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	if s.versions != "" && strings.HasSuffix(r.URL.Path, "/platform/versions") {
		return jsonResponse(r, http.StatusOK, []byte(s.versions)), nil
	}
	s.mu.Lock()
	s.methods = append(s.methods, r.Method)
	kind := s.rest
	if len(s.methods) == 1 {
		kind = s.first
	}
	s.mu.Unlock()
	return scriptedResponse(r, kind)
}

// reset forgets the recorded requests, so the next call starts at its first.
func (s *scriptedRoundTripper) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.methods = nil
}

// seen returns a copy of the recorded request methods.
func (s *scriptedRoundTripper) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.methods)
}

func scriptedResponse(r *http.Request, kind sweepResponse) (*http.Response, error) {
	echo := r.Method + " " + r.URL.String()
	switch kind {
	case respTransportError:
		return failRoundTripper{}.RoundTrip(r)
	case respOKEmpty:
		return jsonResponse(r, http.StatusOK, []byte("{}")), nil
	case respRouteNotFound:
		return errorResponse(r, http.StatusNotFound, 0, `No route found for "`+echo+`"`)
	case respNotFound:
		return errorResponse(r, http.StatusNotFound, http.StatusNotFound, "Host not found: "+echo)
	case respConflict:
		return errorResponse(r, http.StatusConflict, http.StatusConflict, "Conflict: "+echo)
	case respServerError:
		return errorResponse(r, http.StatusInternalServerError, http.StatusInternalServerError, "Internal error: "+echo)
	default:
		return nil, fmt.Errorf("sweep transport: unknown response kind %d", kind)
	}
}

func jsonResponse(r *http.Request, status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    r,
	}
}

func errorResponse(r *http.Request, status, code int, message string) (*http.Response, error) {
	body, err := json.Marshal(struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{code, message})
	if err != nil {
		return nil, err
	}
	return jsonResponse(r, status, body), nil
}

// newSweepClient builds a client over rt. It has no logger on purpose: records
// the centreon client emits through its own logger are not asserted here.
func newSweepClient(t *testing.T, rt http.RoundTripper) *centreon.Client {
	t.Helper()
	client, err := centreon.NewClient(
		credBaseURL,
		centreon.WithAPIToken("tok"), // a token makes the client issue the request directly (no login round trip)
		centreon.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client
}

// sweepFixtureChecks says how each scripted kind must reach the client, so a
// client change in how it classifies a status or body cannot turn a cell into
// something other than its name says. checkSweepFixtures also requires the
// planted credential markers in the text of every error the probe call returns.
var sweepFixtureChecks = map[sweepResponse]struct {
	want string
	ok   func(error) bool
}{
	respTransportError: {"a *url.Error", func(err error) bool { _, ok := errors.AsType[*url.Error](err); return ok }},
	respOKEmpty:        {"no error", func(err error) bool { return err == nil }},
	respRouteNotFound:  {"a route-not-found error", centreon.IsRouteNotFound},
	respNotFound: {"a 404 that is not route-not-found", func(err error) bool {
		return hasHTTPStatus(err, http.StatusNotFound) && !centreon.IsRouteNotFound(err)
	}},
	respConflict:    {"an HTTP 409 error", func(err error) bool { return hasHTTPStatus(err, http.StatusConflict) }},
	respServerError: {"an HTTP 500 error", func(err error) bool { return hasHTTPStatus(err, http.StatusInternalServerError) }},
}

// checkSweepFixtures makes one real client call per kind and requires the
// client to see the kind the grid names.
func checkSweepFixtures(t *testing.T) {
	t.Helper()
	for _, kind := range sweepResponses {
		fixture, ok := sweepFixtureChecks[kind]
		if !ok {
			t.Fatalf("sweepFixtureChecks has no entry for %s", kind)
		}
		client := newSweepClient(t, &scriptedRoundTripper{first: kind, rest: kind})
		_, err := client.Hosts.Get(t.Context(), 1)
		if !fixture.ok(err) {
			t.Fatalf("fixture %s: want %s from Hosts.Get, got %v", kind, fixture.want, err)
		}
		if err == nil {
			continue
		}
		for _, marker := range []string{leakUser, leakPassword} {
			if !strings.Contains(err.Error(), marker) {
				t.Fatalf("fixture %s: the error from Hosts.Get lacks the planted marker %q, so a leak check on that kind would prove nothing", kind, marker)
			}
		}
	}
}

// sweepArgOverrides supplies argument values a handler validates before it calls
// Centreon (resource type, lookup filter, RFC3339 times with end after start,
// command type, ids to copy) or without which it has nothing to send (a command
// update). Without them the call ends before a request and the sink under test
// never runs.
var sweepArgOverrides = map[string]map[string]any{
	"centreon_command_create":                  {"type": "check"},
	"centreon_command_duplicate":               {"ids": []any{1}},
	"centreon_command_update":                  {"comment": "x"},
	"centreon_downtime_host_create":            {"startTime": "2030-01-01T00:00:00Z", "endTime": "2030-01-01T01:00:00Z"},
	"centreon_downtime_service_create":         {"startTime": "2030-01-01T00:00:00Z", "endTime": "2030-01-01T01:00:00Z"},
	"centreon_monitoring_resource_lookup":      {"filter": "hostGroups"},
	"centreon_resource_acknowledge":            {"type": "host"},
	"centreon_resource_acknowledgement_cancel": {"type": "host"},
	"centreon_resource_check":                  {"type": "host"},
	"centreon_resource_comment":                {"type": "host"},
	"centreon_resource_downtime":               {"type": "host", "startTime": "2030-01-01T00:00:00Z", "endTime": "2030-01-01T01:00:00Z"},
	"centreon_resource_submit":                 {"type": "host"},
}

// sweepSetMacros is a macro edit the update handlers act on. The value is
// needed to reach the write: a new macro without one is rejected after the read
// and before the write (newMacroFromInput, macro_merge.go).
var sweepSetMacros = map[string]any{"setMacros": []any{map[string]any{"name": "A", "value": "x"}}}

// sweepArgVariants adds optional arguments that send a handler down a path the
// required-only call never takes. Each variant runs in every cell in addition to
// the required-only call, with the variant's fields set on top of sweepArgs.
// The update handlers read the object first only when a macro edit is requested
// (macro_merge.go), so setMacros reaches the macro read sink and, once that read
// succeeds, the write sink. removeMacros has no variant: it triggers the same
// read, and against an empty object it changes nothing, so the handler stops
// before the write. A new optional field that gates an extra Centreon call
// needs an entry here; the sweep does not discover it.
var sweepArgVariants = map[string]map[string]map[string]any{
	"centreon_host_get":                {"includeInherited": {"includeInherited": true}},
	"centreon_service_get":             {"includeInherited": {"includeInherited": true}},
	"centreon_host_update":             {"setMacros": sweepSetMacros},
	"centreon_service_update":          {"setMacros": sweepSetMacros},
	"centreon_host_template_update":    {"setMacros": sweepSetMacros},
	"centreon_service_template_update": {"setMacros": sweepSetMacros},
}

// sweepReach pins that the grid reaches the sinks behind a later request or an
// optional argument.
// methods is the exact request-method sequence of the call; every row also
// requires an error result. A row no run matches fails the test.
var sweepReach = []struct {
	first, rest   sweepResponse
	tool, variant string
	methods       []string
	site          string // for the failure message
}{
	{respRouteNotFound, respTransportError, "centreon_host_get", "includeInherited", []string{"GET"}, "host detail 404 with includeInherited"},
	{respNotFound, respTransportError, "centreon_host_get", "required", []string{"GET", "GET"}, "host detail 404, getByID fallback fails"},
	{respOKEmpty, respTransportError, "centreon_host_get", "includeInherited", []string{"GET", "GET"}, "host resolve fails after detail 200"},
	{respOKEmpty, respTransportError, "centreon_service_get", "includeInherited", []string{"GET", "GET"}, "service resolve fails after detail 200"},
	{respServerError, respTransportError, "centreon_notification_policy_service_get", "required", []string{"GET", "GET"}, "activation lookup after policy 500"},
	{respOKEmpty, respTransportError, "centreon_host_update", "setMacros", []string{"GET", "PATCH"}, "write sink after macro read"},
	{respOKEmpty, respTransportError, "centreon_service_update", "setMacros", []string{"GET", "PATCH"}, "write sink after macro read"},
	{respOKEmpty, respTransportError, "centreon_host_template_update", "setMacros", []string{"GET", "PATCH"}, "write sink after macro read"},
	{respOKEmpty, respTransportError, "centreon_service_template_update", "setMacros", []string{"GET", "PATCH"}, "write sink after macro read"},
	{respTransportError, respTransportError, "centreon_host_update", "setMacros", []string{"GET"}, "macro read sink"},
	{respTransportError, respTransportError, "centreon_service_update", "setMacros", []string{"GET"}, "macro read sink"},
	{respTransportError, respTransportError, "centreon_host_template_update", "setMacros", []string{"GET"}, "macro read sink"},
	{respTransportError, respTransportError, "centreon_service_template_update", "setMacros", []string{"GET"}, "macro read sink"},
}

// sweepSchemaKeywords are the JSON Schema keywords the argument generator
// understands. Any other keyword on a schema node it visits fails the test.
var sweepSchemaKeywords = []string{"type", "description", "properties", "required", "additionalProperties", "items"}

// TestAllTools_ErrorNeverEchoesCredential calls every tool that RegisterAll
// registers, through an in-memory MCP session, against a real centreon.Client
// whose base URL carries a credential. The transport scripts the answers: for
// every pair of kinds, the first request of a call gets one answer and every
// later request the other, drawn from a transport error, a 200 with an empty
// object, a 404 with the route-not-found message, a plain 404, a 409 and a 500.
// The HTTP error bodies echo the request line, which carries the credential, so
// a sink that renders the server message leaks it.
//
// Arguments are generated from each tool's input schema (required fields only,
// plus sweepArgOverrides), and each tool also runs once per sweepArgVariants
// entry. Every call must reach the transport and leak the credential through
// none of the result text, the structured content and the tools logger output.
// A call whose first response is an error must also end in an error result;
// when the first response succeeds, most tools legitimately succeed, so only the
// leak and reach checks apply. sweepReach pins, by exact
// request-method sequence, the sites behind a later request or an optional
// argument.
//
// The command and connector tools read /platform/versions first, and no scripted
// kind is a 26.10 version. So update, duplicate and delete never send their own
// request here, and the others send only the request for a server before 26.10.
// TestCommandTools_ErrorNeverEchoesCredentialOn2610 covers what they send to 26.10.
//
// It does not cover: records the centreon client emits through its own logger
// (the sweep client has none); a third or later request in one call, which gets
// the same scripted answer as the second; optional arguments without a
// sweepArgVariants entry.
func TestAllTools_ErrorNeverEchoesCredential(t *testing.T) {
	checkSweepFixtures(t)
	checkSweepTables(t, newSweepSession(t, respTransportError, respTransportError).tools)

	matched := make([]bool, len(sweepReach))
	for _, first := range sweepResponses {
		for _, rest := range sweepResponses {
			t.Run(first.String()+"_then_"+rest.String(), func(t *testing.T) {
				runSweepCell(t, first, rest, matched)
			})
		}
	}
	for i, row := range sweepReach {
		if !matched[i] {
			t.Errorf("reach row %s/%s (%s) under %s_then_%s never ran", row.tool, row.variant, row.site, row.first, row.rest)
		}
	}
}

// commandToolMethods is the request each tool behind the version check sends on
// Centreon 26.10.
var commandToolMethods = map[string]string{
	"centreon_command_list":      http.MethodGet,
	"centreon_command_get":       http.MethodGet,
	"centreon_command_create":    http.MethodPost,
	"centreon_command_update":    http.MethodPatch,
	"centreon_command_duplicate": http.MethodPost,
	"centreon_command_delete":    http.MethodDelete,
	"centreon_connector_list":    http.MethodGet,
}

// TestCommandTools_ErrorNeverEchoesCredentialOn2610 is the sweep for the tools the
// grid stops at the version check: against a Centreon that reports 26.10.2, each
// error kind answers the tool's own request, whose method it pins.
func TestCommandTools_ErrorNeverEchoesCredentialOn2610(t *testing.T) {
	for _, kind := range sweepResponses {
		if kind == respOKEmpty {
			continue
		}
		ss := sweepSessionOver(t, &scriptedRoundTripper{first: kind, rest: kind, versions: versions2610})
		for name, method := range commandToolMethods {
			t.Run(kind.String()+"/"+name, func(t *testing.T) {
				methods, _ := callSweepTool(t, ss, name, sweepArgs(t, ss.tools[name]), true)
				if !slices.Equal(methods, []string{method}) {
					t.Errorf("request methods %v, want [%s]", methods, method)
				}
			})
		}
	}
}

// sweepSession is a connected MCP session over a fresh client and server whose
// transport scripts the given responses.
type sweepSession struct {
	rt    *scriptedRoundTripper
	logs  *bytes.Buffer
	cs    *mcp.ClientSession
	tools map[string]*mcp.Tool
}

// newSweepSession builds a fresh client, server and session, so no cell depends
// on another's request history.
func newSweepSession(t *testing.T, first, rest sweepResponse) *sweepSession {
	t.Helper()
	return sweepSessionOver(t, &scriptedRoundTripper{first: first, rest: rest})
}

// sweepSessionOver is newSweepSession over a transport the caller scripts.
func sweepSessionOver(t *testing.T, rt *scriptedRoundTripper) *sweepSession {
	t.Helper()
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := newToolServer("leak-sweep", newSweepClient(t, rt), logger, "https://display.example.com", false)
	ctx := t.Context()
	cs := connectServerSession(t, ctx, s)
	tools := listedTools(t, ctx, cs)
	if len(tools) == 0 {
		t.Fatal("no tools registered")
	}
	return &sweepSession{rt: rt, logs: logs, cs: cs, tools: tools}
}

// runSweepCell runs every tool and variant in one grid cell.
func runSweepCell(t *testing.T, first, rest sweepResponse, matched []bool) {
	t.Helper()
	ss := newSweepSession(t, first, rest)

	// Sequential on purpose: the transport's request log and the log buffer are
	// shared and reset per call, so a leak or a round trip is attributed to one call.
	for _, name := range slices.Sorted(maps.Keys(ss.tools)) {
		for _, call := range sweepCalls(t, ss.tools[name]) {
			t.Run(name+"/"+call.variant, func(t *testing.T) {
				methods, isError := callSweepTool(t, ss, name, call.args, first != respOKEmpty)
				checkReach(t, matched, first, rest, name, call.variant, methods, isError)
			})
		}
	}
}

// callSweepTool calls one tool, requires that the call reached the client, that
// it ended in an error result when wantError, and that the planted credential
// appears in no channel. It returns the request methods the call made and
// whether the result was an error.
func callSweepTool(t *testing.T, ss *sweepSession, name string, args map[string]any, wantError bool) (methods []string, isError bool) {
	t.Helper()
	ss.rt.reset()
	ss.logs.Reset()
	res, err := ss.cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("protocol error: %v", err)
	}
	methods = ss.rt.seen()
	if len(methods) == 0 {
		t.Fatalf("call never reached Centreon (args %v); add an override in sweepArgOverrides: %s", args, resultText(res))
	}
	if wantError && !res.IsError {
		t.Fatal("expected an error result: the first response was an error")
	}
	sc, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	assertNoCredential(t, resultText(res))
	assertNoCredential(t, string(sc))
	assertNoCredential(t, ss.logs.String())
	return methods, res.IsError
}

// checkReach marks the reach row for this cell and call, if any, and requires
// its exact request-method sequence and an error result.
func checkReach(t *testing.T, matched []bool, first, rest sweepResponse, tool, variant string, methods []string, isError bool) {
	t.Helper()
	for i, row := range sweepReach {
		if row.first != first || row.rest != rest || row.tool != tool || row.variant != variant {
			continue
		}
		matched[i] = true
		if !slices.Equal(methods, row.methods) {
			t.Errorf("reach (%s): request methods %v, want %v", row.site, methods, row.methods)
		}
		if !isError {
			t.Errorf("reach (%s): want an error result", row.site)
		}
	}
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

// checkSweepTables fails when sweepArgOverrides, sweepArgVariants or sweepReach
// names a tool, field or variant that no longer exists, so the tables cannot rot
// silently.
func checkSweepTables(t *testing.T, listed map[string]*mcp.Tool) {
	t.Helper()
	props := map[string]map[string]json.RawMessage{}
	for name, tool := range listed {
		node := schemaNode(t, name, rawSchema(t, tool))
		props[name] = schemaProperties(t, name, node)
	}
	for _, name := range slices.Sorted(maps.Keys(sweepArgOverrides)) {
		checkSweepFields(t, "sweepArgOverrides", name, props, sweepArgOverrides[name])
	}
	for _, name := range slices.Sorted(maps.Keys(sweepArgVariants)) {
		for _, variant := range slices.Sorted(maps.Keys(sweepArgVariants[name])) {
			checkSweepFields(t, "sweepArgVariants", name, props, sweepArgVariants[name][variant])
		}
	}
	for _, row := range sweepReach {
		if _, ok := props[row.tool]; !ok {
			t.Errorf("sweepReach names %s, which is not a registered tool", row.tool)
			continue
		}
		if _, ok := sweepArgVariants[row.tool][row.variant]; row.variant != "required" && !ok {
			t.Errorf("sweepReach names %s/%s, which is neither required nor a sweepArgVariants entry", row.tool, row.variant)
		}
	}
}

// checkSweepFields requires tool to be registered and every field to be in its
// input schema.
func checkSweepFields(t *testing.T, table, tool string, props map[string]map[string]json.RawMessage, fields map[string]any) {
	t.Helper()
	p, ok := props[tool]
	if !ok {
		t.Errorf("%s names %s, which is not a registered tool", table, tool)
		return
	}
	for field := range fields {
		if _, ok := p[field]; !ok {
			t.Errorf("%s sets %s.%s, which is not in its input schema", table, tool, field)
		}
	}
}

// sweepCall is one argument set the sweep sends to a tool.
type sweepCall struct {
	variant string
	args    map[string]any
}

// sweepCalls returns the required-only call, then one call per sweepArgVariants
// entry of the tool, in variant-name order.
func sweepCalls(t *testing.T, tool *mcp.Tool) []sweepCall {
	t.Helper()
	variants := slices.Sorted(maps.Keys(sweepArgVariants[tool.Name]))
	calls := make([]sweepCall, 0, 1+len(variants))
	calls = append(calls, sweepCall{"required", sweepArgs(t, tool)})
	for _, variant := range variants {
		args := sweepArgs(t, tool)
		maps.Copy(args, sweepArgVariants[tool.Name][variant])
		calls = append(calls, sweepCall{variant, args})
	}
	return calls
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
			t.Fatalf("%s: schema keyword %q is not handled by the sweep generator; add it to sweepSchemaKeywords and teach the generator", path, k)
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
