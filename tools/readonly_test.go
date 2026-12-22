package tools

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/ruori/policy"
)

// connectServerSession connects an in-memory client to an already-built server
// and returns the client session, cleaned up when the test ends.
func connectServerSession(t *testing.T, ctx context.Context, s *mcp.Server) *mcp.ClientSession {
	t.Helper()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })

	c := mcp.NewClient(&mcp.Implementation{Name: "readonly-test", Version: "0"}, nil)
	cs, err := c.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// newToolServer builds a server with every tool registered against client, in
// the given read-only mode, installed through the policy registrar.
func newToolServer(name string, client *centreon.Client, logger *slog.Logger, host string, readOnly bool) *mcp.Server {
	r := NewRegistrar(client, logger, host, readOnly)
	s := mcp.NewServer(&mcp.Implementation{Name: name, Version: "test"}, &mcp.ServerOptions{SchemaCache: r.SchemaCache()})
	r.Install(s)
	return s
}

// registerAllSession builds a server with every tool registered against client,
// in the given read-only mode, and returns a connected client session.
func registerAllSession(t *testing.T, ctx context.Context, client *centreon.Client, readOnly bool) *mcp.ClientSession {
	t.Helper()
	return connectServerSession(t, ctx, newToolServer("readonly-test", client, nil, "https://ro.example.com", readOnly))
}

// listedTools returns the tools a session lists, by name.
func listedTools(t *testing.T, ctx context.Context, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	got := map[string]*mcp.Tool{}
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatalf("listing tools: %v", err)
		}
		got[tool.Name] = tool
	}
	return got
}

// toolFace is the whole advertised surface of a tool, so a cross-mode divergence
// in any annotation, the input schema, or the description is caught.
type toolFace struct {
	Annotations *mcp.ToolAnnotations
	Schema      string
	Description string
}

func faceOf(t *testing.T, tool *mcp.Tool) toolFace {
	t.Helper()
	var schema string
	if tool.InputSchema != nil {
		b, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("marshal input schema for %s: %v", tool.Name, err)
		}
		schema = string(b)
	}
	return toolFace{tool.Annotations, schema, tool.Description}
}

// TestReadOnly_HidesMutatingTools pins the #81 acceptance path under the policy
// registrar: read-only mode lists exactly the tools annotated read-only, each
// with the same surface it has in full mode, and a call to a hidden tool is an
// unknown-tool error that never reaches the Centreon API.
func TestReadOnly_HidesMutatingTools(t *testing.T) {
	var calls atomic.Int64
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		t.Errorf("read-only mode must not contact Centreon, but a request reached the backend")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer fake.Close()

	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	ctx := t.Context()
	rw := listedTools(t, ctx, registerAllSession(t, ctx, client, false))
	roSession := registerAllSession(t, ctx, client, true)
	ro := listedTools(t, ctx, roSession)

	if len(ro) == 0 {
		t.Fatal("read-only mode lists no tools")
	}
	for name, tool := range ro {
		full, ok := rw[name]
		if !ok {
			t.Errorf("tool %q is listed in read-only mode but not in full mode", name)
			continue
		}
		if !reflect.DeepEqual(faceOf(t, tool), faceOf(t, full)) {
			t.Errorf("tool %q surface differs across modes:\n full:      %+v\n read-only: %+v", name, faceOf(t, full), faceOf(t, tool))
		}
	}

	// The hidden set is exactly the full-mode tools that are not read-only.
	var wantHidden, gotHidden []string
	for name, tool := range rw {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			wantHidden = append(wantHidden, name)
		}
		if _, ok := ro[name]; !ok {
			gotHidden = append(gotHidden, name)
		}
	}
	slices.Sort(wantHidden)
	slices.Sort(gotHidden)
	if len(wantHidden) == 0 {
		t.Fatal("full mode has no mutating tools, the hidden-set check is vacuous")
	}
	if !slices.Equal(wantHidden, gotHidden) {
		t.Errorf("hidden tools = %v, want exactly the tools without ReadOnlyHint %v", gotHidden, wantHidden)
	}

	_, err = roSession.CallTool(ctx, &mcp.CallToolParams{Name: "centreon_host_delete", Arguments: map[string]any{"id": 1}})
	if err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("call to a hidden tool: err = %v, want an unknown-tool error", err)
	}
	if calls.Load() != 0 {
		t.Errorf("Centreon backend was contacted %d times in read-only mode, want 0", calls.Load())
	}
}

// wantClassByName derives a tool's access class from its name alone: the verb
// comes last (centreon_host_delete), so the class follows the suffix. A name
// with an unknown verb defaults to Read, which makes a new write verb fail
// TestToolClasses_FollowNames until its suffix is added here.
func wantClassByName(name string) policy.Class {
	switch {
	case strings.HasSuffix(name, "_delete"), strings.HasSuffix(name, "_cancel"):
		return policy.Delete
	case strings.HasSuffix(name, "_create"), strings.HasSuffix(name, "_update"), strings.HasSuffix(name, "_duplicate"),
		strings.HasPrefix(name, "centreon_resource_"), strings.HasPrefix(name, "centreon_poller_apply"):
		return policy.Write
	default:
		return policy.Read
	}
}

// TestToolClasses_FollowNames pins the explicit class given at each addTool call
// against the naming convention. policy.AddTool accepts a delete tool registered
// as Write, and a write tool registered as Read when it also carries a read-only
// annotation, because annotations and class would agree; only an independent
// derivation from the name catches either.
func TestToolClasses_FollowNames(t *testing.T) {
	r := NewRegistrar(&centreon.Client{}, nil, "https://classes.example.com", false)
	registered, err := r.Tools(t.Context())
	if err != nil {
		t.Fatalf("listing tools: %v", err)
	}
	counts := map[policy.Class]int{}
	for _, tool := range registered {
		want := wantClassByName(tool.Name)
		counts[want]++
		got, ok := r.ClassOf(tool.Name)
		if !ok {
			t.Errorf("%s: no class recorded", tool.Name)
			continue
		}
		if got != want {
			t.Errorf("%s: class = %v, want %v", tool.Name, got, want)
		}
	}
	for _, c := range []policy.Class{policy.Read, policy.Write, policy.Delete} {
		if counts[c] == 0 {
			t.Errorf("no tool expected in class %v, the check is vacuous", c)
		}
	}
}

// TestReadOnly_ReadToolsStillWork pins that read tools are unaffected by
// read-only mode and their output is still fenced as untrusted data.
func TestReadOnly_ReadToolsStillWork(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":[],"meta":{"page":1,"limit":30,"total":0}}`))
	}))
	defer fake.Close()

	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	ctx := t.Context()
	cs := registerAllSession(t, ctx, client, true)

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "centreon_host_list", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("CallTool returned a protocol error: %v", err)
	}
	if res.IsError {
		t.Fatalf("read tool must work in read-only mode, got error: %s", textOf(t, res))
	}
	unwrapUntrusted(t, textOf(t, res))
}

// TestAnnotations_SubmitAndCheckAreDestructive pins the #81 reclassification: the
// two tools that overwrite or force-refresh live status must carry a destructive,
// non-read-only annotation so a client's own guardrails treat them correctly.
func TestAnnotations_SubmitAndCheckAreDestructive(t *testing.T) {
	ctx := t.Context()
	cs := registerAllSession(t, ctx, &centreon.Client{}, false)

	want := map[string]bool{"centreon_resource_submit": false, "centreon_resource_check": false}
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatalf("listing tools: %v", err)
		}
		if _, ok := want[tool.Name]; !ok {
			continue
		}
		want[tool.Name] = true
		if tool.Annotations == nil {
			t.Errorf("%s has no annotations", tool.Name)
			continue
		}
		if tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is annotated read-only, want destructive", tool.Name)
		}
		if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
			t.Errorf("%s is not annotated destructive", tool.Name)
		}
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("tool %q was not found among registered tools", name)
		}
	}
}

// TestAnnotations_ForceCheckIsNotIdempotent pins #91 item 1: forcing an on-demand
// check schedules a fresh check on every call, so centreon_resource_check must NOT
// advertise IdempotentHint (a client honoring it could auto-retry and trigger
// repeated checks). centreon_resource_submit overwrites to a fixed state and is
// genuinely idempotent, so it keeps IdempotentHint.
func TestAnnotations_ForceCheckIsNotIdempotent(t *testing.T) {
	ctx := t.Context()
	cs := registerAllSession(t, ctx, &centreon.Client{}, false)

	wantIdempotent := map[string]bool{"centreon_resource_check": false, "centreon_resource_submit": true}
	seen := map[string]bool{}
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatalf("listing tools: %v", err)
		}
		want, ok := wantIdempotent[tool.Name]
		if !ok {
			continue
		}
		seen[tool.Name] = true
		if tool.Annotations == nil {
			t.Errorf("%s has no annotations", tool.Name)
			continue
		}
		if tool.Annotations.IdempotentHint != want {
			t.Errorf("%s IdempotentHint = %v, want %v", tool.Name, tool.Annotations.IdempotentHint, want)
		}
	}
	for name := range wantIdempotent {
		if !seen[name] {
			t.Errorf("tool %q was not found among registered tools", name)
		}
	}
}
