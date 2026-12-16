package tools

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

// ---- Service Severity ----

func TestServiceSeverityCreateHandlerFn_Success(t *testing.T) {
	var calledReq centreon.CreateServiceSeverityRequest
	fn := func(_ context.Context, req centreon.CreateServiceSeverityRequest) (int, error) {
		calledReq = req
		return 20, nil
	}
	handler := serviceSeverityCreateHandlerFn(fn, testLogger(t))
	in := CreateServiceSeverityInput{Name: "high", Alias: "High", Level: 2, IconID: 4}
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledReq.Name != "high" || calledReq.Level != 2 || calledReq.IconID != 4 {
		t.Errorf("unexpected request: %+v", calledReq)
	}
	if calledReq.Alias != "High" {
		t.Errorf("expected alias='High', got %q", calledReq.Alias)
	}
}

func TestServiceSeverityCreateHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ centreon.CreateServiceSeverityRequest) (int, error) {
		return 0, errors.New("duplicate")
	}
	handler := serviceSeverityCreateHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, CreateServiceSeverityInput{Name: "x", Level: 1, IconID: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestServiceSeverityUpdateHandlerFn_Success(t *testing.T) {
	var calledID int
	var calledReq centreon.UpdateServiceSeverityRequest
	fn := func(_ context.Context, id int, req centreon.UpdateServiceSeverityRequest) error {
		calledID = id
		calledReq = req
		return nil
	}
	handler := serviceSeverityUpdateHandlerFn(fn, testLogger(t))
	in := UpdateServiceSeverityInput{ID: 5, Name: "critical", Alias: "Critical", Level: 1, IconID: 9}
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledID != 5 {
		t.Errorf("expected calledID=5, got %d", calledID)
	}
	if calledReq.Level != 1 || calledReq.IconID != 9 {
		t.Errorf("unexpected request: %+v", calledReq)
	}
	if calledReq.Name != "critical" || calledReq.Alias != "Critical" {
		t.Errorf("unexpected name/alias: name=%q alias=%q", calledReq.Name, calledReq.Alias)
	}
}

func TestServiceSeverityUpdateHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ int, _ centreon.UpdateServiceSeverityRequest) error {
		return errors.New("not found")
	}
	handler := serviceSeverityUpdateHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, UpdateServiceSeverityInput{ID: 1, Name: "x", Level: 1, IconID: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestServiceSeverityDeleteHandlerFn_Success(t *testing.T) {
	var calledID int
	fn := func(_ context.Context, id int) error {
		calledID = id
		return nil
	}
	handler := serviceSeverityDeleteHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 7})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledID != 7 {
		t.Errorf("expected calledID=7, got %d", calledID)
	}
}

func TestServiceSeverityDeleteHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ int) error {
		return errors.New("in use")
	}
	handler := serviceSeverityDeleteHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 3})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

// ---- Service Get (macros via detail endpoint, #88) ----

// TestServiceGetHandlerFn_ReturnsMacrosFromDetail pins that centreon_service_get
// returns the per-service detail (which carries macros). Making the handler drop
// the detail (e.g. jsonResult(nil)) turns this red.
func TestServiceGetHandlerFn_ReturnsMacrosFromDetail(t *testing.T) {
	val := "https://runbook.example/ping"
	detail := &centreon.ServiceDetail{ID: 8, Name: "ping", Macros: []centreon.ServiceMacro{{Name: "URL", Value: &val}}}
	getDetail := func(_ context.Context, id int) (*centreon.ServiceDetail, error) {
		if id != 8 {
			t.Errorf("detail id = %d, want 8", id)
		}
		return detail, nil
	}
	handler := serviceGetHandlerFn(getDetail, failResolve(t), testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, ServiceGetInput{ID: 8})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	var got centreon.ServiceDetail
	unmarshalFenced(t, res, &got)
	if len(got.Macros) != 1 || got.Macros[0].Name != "URL" {
		t.Errorf("macros = %+v, want one macro named URL", got.Macros)
	}
	if !strings.Contains(textOf(t, res), `"macros"`) {
		t.Errorf("expected macros in JSON output, got: %s", textOf(t, res))
	}
}

// TestServiceGetHandlerFn_404GivesVersionHint pins that a plain 404 (resource
// missing, or the detail endpoint absent on an older Centreon, indistinguishable
// here) renders the ambiguous version hint. Swapping versionSensitiveReason for
// redact.Reason in the handler turns this red.
func TestServiceGetHandlerFn_404GivesVersionHint(t *testing.T) {
	getDetail := func(_ context.Context, _ int) (*centreon.ServiceDetail, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: "Service not found"}
	}
	res, _, err := serviceGetHandlerFn(getDetail, failResolve(t), testLogger(t))(t.Context(), &mcp.CallToolRequest{}, ServiceGetInput{ID: 8})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected an error result for a 404")
	}
	if !strings.Contains(textOf(t, res), "not found, or unsupported on this Centreon version") {
		t.Errorf("expected the ambiguous version hint, got: %s", textOf(t, res))
	}
}

// TestServiceGetHandlerFn_RouteNotFoundPreciseHint pins that a routing 404 (the
// detail endpoint is not registered on this Centreon) renders the precise "API
// route not present" wording, not the ambiguous one. Deleting the
// centreon.IsRouteNotFound branch in versionSensitiveReason turns this red.
func TestServiceGetHandlerFn_RouteNotFoundPreciseHint(t *testing.T) {
	getDetail := func(_ context.Context, _ int) (*centreon.ServiceDetail, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: `No route found for "GET /centreon/api/latest/configuration/services/8"`}
	}
	res, _, err := serviceGetHandlerFn(getDetail, failResolve(t), testLogger(t))(t.Context(), &mcp.CallToolRequest{}, ServiceGetInput{ID: 8})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected an error result for a routing 404")
	}
	txt := textOf(t, res)
	if !strings.Contains(txt, "API route not present") {
		t.Errorf("expected the precise routing hint, got: %s", txt)
	}
	if strings.Contains(txt, "not found, or") {
		t.Errorf("a routing 404 must use the precise wording, not the ambiguous one, got: %s", txt)
	}
}

// ---- Service Get with includeInherited ----

var serviceIncludeInherited = ServiceGetInput{ID: 8, IncludeInherited: true}

// serviceWithEffective mirrors the flagged service_get output: the unchanged
// detail keys plus effective_macros.
type serviceWithEffective struct {
	ID              int                       `json:"id"`
	Macros          []centreon.ServiceMacro   `json:"macros"`
	EffectiveMacros []centreon.EffectiveMacro `json:"effective_macros"`
}

func serviceDetailFake(detail *centreon.ServiceDetail) func(context.Context, int) (*centreon.ServiceDetail, error) {
	return func(_ context.Context, _ int) (*centreon.ServiceDetail, error) { return detail, nil }
}

// TestServiceGetHandlerFn_IncludeInheritedOff pins that without the flag resolve
// is never called and the output has no effective_macros key. Dropping the
// IncludeInherited check in the handler turns this red.
func TestServiceGetHandlerFn_IncludeInheritedOff(t *testing.T) {
	detail := &centreon.ServiceDetail{ID: 8, Name: "ping"}
	res, _, err := serviceGetHandlerFn(serviceDetailFake(detail), failResolve(t), testLogger(t))(t.Context(), &mcp.CallToolRequest{}, ServiceGetInput{ID: 8})
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
	}
	if strings.Contains(textOf(t, res), "effective_macros") {
		t.Errorf("effective_macros must be absent without the flag, got: %s", textOf(t, res))
	}
}

// TestServiceGetHandlerFn_IncludeInherited_Success pins the opt-in output: the
// unchanged detail keys (direct macros only) plus the effective set with its
// inherited and source fields, and no structured copy next to the fenced text.
func TestServiceGetHandlerFn_IncludeInherited_Success(t *testing.T) {
	url := "https://runbook.example/ping"
	community := "snmp"
	detail := &centreon.ServiceDetail{ID: 8, Name: "ping", Macros: []centreon.ServiceMacro{{Name: "URL", Value: &url}}}
	resolve := func(_ context.Context, id int) ([]centreon.EffectiveMacro, error) {
		if id != 8 {
			t.Errorf("resolve id = %d, want 8", id)
		}
		return []centreon.EffectiveMacro{
			{Name: "URL", Value: &url, Source: centreon.NamedRef{ID: 8, Name: "ping"}},
			{Name: "COMMUNITY", Value: &community, Inherited: true, Source: centreon.NamedRef{ID: 12, Name: "tpl-snmp"}},
			{Name: "SECRET", IsPassword: true, Inherited: true, Source: centreon.NamedRef{ID: 12, Name: "tpl-snmp"}},
		}, nil
	}
	res, out, err := serviceGetHandlerFn(serviceDetailFake(detail), resolve, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, serviceIncludeInherited)
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
	}
	if out != nil {
		t.Errorf("handler output = %#v, want nil so no unfenced StructuredContent is emitted", out)
	}
	var got serviceWithEffective
	unmarshalFenced(t, res, &got)
	if got.ID != 8 {
		t.Errorf("id = %d, want the flattened detail id 8", got.ID)
	}
	if len(got.Macros) != 1 || got.Macros[0].Name != "URL" {
		t.Errorf("macros = %+v, want the direct macro only", got.Macros)
	}
	if len(got.EffectiveMacros) != 3 {
		t.Fatalf("effective_macros = %+v, want 3 entries", got.EffectiveMacros)
	}
	if em := got.EffectiveMacros[1]; em.Name != "COMMUNITY" || !em.Inherited || em.Source.ID != 12 || em.Source.Name != "tpl-snmp" {
		t.Errorf("inherited entry = %+v, want COMMUNITY inherited from template 12", em)
	}
	if em := got.EffectiveMacros[2]; em.Value != nil || !em.IsPassword {
		t.Errorf("password entry = %+v, want a nil value", em)
	}
}

// TestServiceGetHandlerFn_IncludeInherited_EmptyIsArray pins that no effective
// macros serialize as [] and not null.
func TestServiceGetHandlerFn_IncludeInherited_EmptyIsArray(t *testing.T) {
	resolve := func(_ context.Context, _ int) ([]centreon.EffectiveMacro, error) { return nil, nil }
	detail := &centreon.ServiceDetail{ID: 8, Name: "ping"}
	res, _, err := serviceGetHandlerFn(serviceDetailFake(detail), resolve, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, serviceIncludeInherited)
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
	}
	if !strings.Contains(textOf(t, res), `"effective_macros": []`) {
		t.Errorf("want an empty effective_macros array, got: %s", textOf(t, res))
	}
}

// TestServiceGetHandlerFn_IncludeInherited_ResolveError pins the resolve error
// sink: an error result with the retry hint, and a mis-parsed base-URL
// credential reaches neither the response nor the log.
func TestServiceGetHandlerFn_IncludeInherited_ResolveError(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	resolve := func(_ context.Context, _ int) ([]centreon.EffectiveMacro, error) { return nil, misparsedClientErr() }
	detail := &centreon.ServiceDetail{ID: 8, Name: "ping"}
	res, _, err := serviceGetHandlerFn(serviceDetailFake(detail), resolve, logger)(t.Context(), &mcp.CallToolRequest{}, serviceIncludeInherited)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected an error result when resolving fails")
	}
	if !strings.Contains(textOf(t, res), "failed to resolve inherited macros for service 8") || !strings.Contains(textOf(t, res), "retry without includeInherited") {
		t.Errorf("want the resolve failure with the retry hint, got: %s", textOf(t, res))
	}
	assertNoCredential(t, textOf(t, res))
	assertNoCredential(t, buf.String())
}

// TestServiceGetHandlerFn_IncludeInherited_ResolveRouteNotFoundHint pins that a
// resolve failure is classified with versionSensitiveReason: a routing 404 (a
// template detail route absent on an older Centreon) renders the precise "API
// route not present" wording. Swapping versionSensitiveReason for redact.Reason
// in serviceGetWithInherited turns this red.
func TestServiceGetHandlerFn_IncludeInherited_ResolveRouteNotFoundHint(t *testing.T) {
	resolve := func(_ context.Context, _ int) ([]centreon.EffectiveMacro, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: `No route found for "GET /centreon/api/latest/configuration/services/templates/12"`}
	}
	detail := &centreon.ServiceDetail{ID: 8, Name: "ping"}
	res, _, err := serviceGetHandlerFn(serviceDetailFake(detail), resolve, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, serviceIncludeInherited)
	if err != nil || !res.IsError {
		t.Fatalf("want an error result, got err=%v res=%s", err, textOf(t, res))
	}
	if !strings.Contains(textOf(t, res), "API route not present") {
		t.Errorf("want the precise routing hint, got: %s", textOf(t, res))
	}
}

// TestServiceGetHandlerFn_IncludeInherited_DetailErrorSkipsResolve pins that a
// failing detail GET with the flag set returns the same error as without it and
// never calls resolve.
func TestServiceGetHandlerFn_IncludeInherited_DetailErrorSkipsResolve(t *testing.T) {
	getDetail := func(_ context.Context, _ int) (*centreon.ServiceDetail, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: "Service not found"}
	}
	run := func(in ServiceGetInput) string {
		res, _, err := serviceGetHandlerFn(getDetail, failResolve(t), testLogger(t))(t.Context(), &mcp.CallToolRequest{}, in)
		if err != nil || !res.IsError {
			t.Fatalf("want an error result, got err=%v res=%s", err, textOf(t, res))
		}
		return textOf(t, res)
	}
	if on, off := run(serviceIncludeInherited), run(ServiceGetInput{ID: 8}); on != off {
		t.Errorf("flagged error = %q, want the same as unflagged %q", on, off)
	}
}

// newServiceInheritedClient returns a client against a fake Centreon that serves
// service 8 (parent template 12) and template 12, and the paths it was asked for.
func newServiceInheritedClient(t *testing.T) (client *centreon.Client, paths *[]string) {
	t.Helper()
	paths = new([]string)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*paths = append(*paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/configuration/services/templates/12"):
			_, _ = w.Write([]byte(`{"id":12,"name":"tpl-snmp","macros":[{"name":"COMMUNITY","value":"snmp","is_password":false}]}`))
		case strings.HasSuffix(r.URL.Path, "/configuration/services/8"):
			_, _ = w.Write([]byte(`{"id":8,"name":"ping","service_template_id":12,"macros":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return client, paths
}

// TestServiceGetHandler_IncludeInherited_SendsPath pins that serviceGetHandler
// wires client.Services.ResolveMacros: with the flag set the handler reads the
// service and its template over the real client and returns both macro sets.
// Wiring a different resolver (or none) turns this red.
func TestServiceGetHandler_IncludeInherited_SendsPath(t *testing.T) {
	client, paths := newServiceInheritedClient(t)
	res, _, err := serviceGetHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, serviceIncludeInherited)
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
	}
	var got serviceWithEffective
	unmarshalFenced(t, res, &got)
	if len(got.EffectiveMacros) != 1 || got.EffectiveMacros[0].Name != "COMMUNITY" || !got.EffectiveMacros[0].Inherited {
		t.Errorf("effective_macros = %+v, want the inherited COMMUNITY macro", got.EffectiveMacros)
	}
	if len(*paths) < 2 {
		t.Errorf("paths = %v, want the service and its template to be read", *paths)
	}
}

// TestServiceGet_SessionAcceptsIncludeInherited calls centreon_service_get over a
// real MCP session, so the generated input schema and its JSON names decide
// whether includeInherited reaches the handler. Renaming or dropping the
// includeInherited JSON tag makes the call fail or drops effective_macros from
// the output, either of which turns this red.
func TestServiceGet_SessionAcceptsIncludeInherited(t *testing.T) {
	client, _ := newServiceInheritedClient(t)
	ctx := t.Context()
	cs := registerAllSession(t, ctx, client, false)
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "centreon_service_get", Arguments: map[string]any{
		"id":               8,
		"includeInherited": true,
	}})
	if err != nil {
		t.Fatalf("CallTool returned a protocol error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	var got serviceWithEffective
	unmarshalFenced(t, res, &got)
	if len(got.EffectiveMacros) != 1 || got.EffectiveMacros[0].Name != "COMMUNITY" {
		t.Errorf("effective_macros = %+v, want the inherited COMMUNITY macro", got.EffectiveMacros)
	}
}

// TestServiceGetHandler_SendsPath pins that serviceGetHandler wires
// client.Services.Get (GET /configuration/services/{id}), not some other method.
// Rewiring it (e.g. to client.Hosts.Get) changes the path and turns this red.
func TestServiceGetHandler_SendsPath(t *testing.T) {
	var gotMethod, gotPath string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":8,"name":"ping"}`))
	}))
	defer fake.Close()

	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	res, _, err := serviceGetHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, ServiceGetInput{ID: 8})
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	if gotMethod != http.MethodGet {
		t.Errorf("method = %q, want GET", gotMethod)
	}
	if !strings.HasSuffix(gotPath, "/configuration/services/8") {
		t.Errorf("path = %q, want suffix /configuration/services/8", gotPath)
	}
}

// ---- Service update: comment, setMacros, removeMacros ----

const macroWireServiceDetail = `{"id":9,"name":"ping","macros":[` +
	`{"name":"A","value":"a-stored-value","is_password":false,"description":"d"},` +
	`{"name":"PW","value":null,"is_password":true},` +
	`{"name":"B","value":"b-stored-value","is_password":false}]}`

// TestServiceUpdateHandler_MergesMacrosOnTheWire is the service twin of the host
// wire test. It catches a host/service wiring swap and a ServiceMacro conversion
// bug (a masked password turned into "" instead of null).
func TestServiceUpdateHandler_MergesMacrosOnTheWire(t *testing.T) {
	client, w := newMacroWireClient(t, "/configuration/services/9", macroWireServiceDetail)
	comment := "managed"
	in := UpdateServiceInput{
		ID:      9,
		Comment: &comment,
		SetMacros: []SetMacroInput{
			{Name: "a", Value: new("fresh-value")},
			{Name: "NEW", Value: new("brand-new-value")},
		},
		RemoveMacros: []string{"B"},
	}
	res, _, err := serviceUpdateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	assertMacroEditOutcome(t, w, res, wantMergedMacros, "Updated service 9")
}

// serviceUpdateCase is one row of TestServiceUpdateHandlerFn_NoPatchCases.
type serviceUpdateCase struct {
	name       string
	in         UpdateServiceInput
	detailErr  error
	wantGet    bool
	wantUpdate bool
	wantError  bool
	wantText   string
	check      func(t *testing.T, req *centreon.UpdateServiceRequest)
}

func runServiceUpdateCase(t *testing.T, tc *serviceUpdateCase) {
	t.Helper()
	detail := &centreon.ServiceDetail{ID: 9, Macros: []centreon.ServiceMacro{{Name: "A", Value: new("1")}}}
	var gets, updates int
	getDetail := func(_ context.Context, _ int) (*centreon.ServiceDetail, error) {
		gets++
		if tc.detailErr != nil {
			return nil, tc.detailErr
		}
		return detail, nil
	}
	update := func(_ context.Context, _ int, req *centreon.UpdateServiceRequest) error {
		updates++
		if req.Macros != nil {
			t.Errorf("Macros = %+v, want nil", req.Macros)
		}
		if tc.check != nil {
			tc.check(t, req)
		}
		return nil
	}
	res, _, err := serviceUpdateHandlerFn(getDetail, update, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, tc.in)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if res.IsError != tc.wantError {
		t.Fatalf("IsError = %v, want %v: %s", res.IsError, tc.wantError, textOf(t, res))
	}
	if (gets > 0) != tc.wantGet || (updates > 0) != tc.wantUpdate {
		t.Errorf("detail GETs = %d, updates = %d, want called=%v and %v", gets, updates, tc.wantGet, tc.wantUpdate)
	}
	if !strings.Contains(textOf(t, res), tc.wantText) {
		t.Errorf("text = %q, want it to contain %q", textOf(t, res), tc.wantText)
	}
}

// TestServiceUpdateHandlerFn_NoPatchCases covers the service-specific branches:
// the route-not-found message names the service route, a comment-only edit does
// not read, and an unchanged merge writes nothing.
func TestServiceUpdateHandlerFn_NoPatchCases(t *testing.T) {
	comment := "c"
	tests := []serviceUpdateCase{
		{
			name:      "routing 404 on the detail GET",
			in:        UpdateServiceInput{ID: 9, RemoveMacros: []string{"A"}},
			detailErr: &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: `No route found for "GET /centreon/api/latest/configuration/services/9"`},
			wantGet:   true,
			wantError: true,
			wantText:  "requires a Centreon version with GET /configuration/services/{id}; nothing was changed",
		},
		{
			name:     "setting the stored values writes nothing",
			in:       UpdateServiceInput{ID: 9, SetMacros: []SetMacroInput{{Name: "A", Value: new("1")}}},
			wantGet:  true,
			wantText: "No changes for service 9",
		},
		{
			name:       "an unchanged macro edit still sends another field",
			in:         UpdateServiceInput{ID: 9, Comment: &comment, SetMacros: []SetMacroInput{{Name: "A", Value: new("1")}}},
			wantGet:    true,
			wantUpdate: true,
			wantText:   "Updated service 9",
		},
		{
			name:       "an unchanged macro edit still sends the service template",
			in:         UpdateServiceInput{ID: 9, ServiceTemplateID: new(42), SetMacros: []SetMacroInput{{Name: "A", Value: new("1")}}},
			wantGet:    true,
			wantUpdate: true,
			wantText:   "Updated service 9",
			check: func(t *testing.T, req *centreon.UpdateServiceRequest) {
				t.Helper()
				if req.ServiceTemplateID == nil || *req.ServiceTemplateID != 42 {
					t.Errorf("ServiceTemplateID = %v, want 42 to be sent", req.ServiceTemplateID)
				}
			},
		},
		{
			name:       "comment only does not read",
			in:         UpdateServiceInput{ID: 9, Comment: &comment},
			wantUpdate: true,
			wantText:   "Updated service 9",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { runServiceUpdateCase(t, &tc) })
	}
}

// ---- Service template get ----

// TestServiceTemplateGetHandler_SendsPathAndFences pins the wiring to the
// per-template detail route and the fenced, structured-content-free output.
func TestServiceTemplateGetHandler_SendsPathAndFences(t *testing.T) {
	var gotMethod, gotPath string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":9,"name":"tpl-ping","service_template_id":4,"host_templates":[2],"macros":[{"name":"WARN","value":"80","is_password":false}]}`))
	}))
	defer fake.Close()
	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	res, out, err := serviceTemplateGetHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 9})
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
	}
	if out != nil {
		t.Errorf("handler output = %#v, want nil so no unfenced StructuredContent is emitted", out)
	}
	if gotMethod != http.MethodGet || !strings.HasSuffix(gotPath, "/configuration/services/templates/9") {
		t.Errorf("request = %s %s, want GET .../configuration/services/templates/9", gotMethod, gotPath)
	}
	var got centreon.ServiceTemplateDetail
	unmarshalFenced(t, res, &got)
	if len(got.Macros) != 1 || got.Macros[0].Name != "WARN" {
		t.Errorf("macros = %+v, want the WARN macro", got.Macros)
	}
	if got.ServiceTemplateID == nil || *got.ServiceTemplateID != 4 || len(got.HostTemplates) != 1 {
		t.Errorf("parents = %v / %v, want service template 4 and one host template", got.ServiceTemplateID, got.HostTemplates)
	}
}

// TestServiceUpdateHandler_RemovingLastMacroSendsEmptyArray is the service twin of
// the host test: the service handler builds its own request, so it needs its own
// pin that removing the only direct macro sends "macros":[].
func TestServiceUpdateHandler_RemovingLastMacroSendsEmptyArray(t *testing.T) {
	client, w := newMacroWireClient(t, "/configuration/services/9",
		`{"id":9,"name":"ping","macros":[{"name":"A","value":"a-stored-value","is_password":false,"description":"d"}]}`)
	res, _, err := serviceUpdateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, UpdateServiceInput{ID: 9, RemoveMacros: []string{"a"}})
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
	}
	if w.patchCalls != 1 {
		t.Fatalf("PATCH calls = %d, want 1", w.patchCalls)
	}
	if got := string(w.patchBody["macros"]); got != "[]" {
		t.Errorf("PATCH macros = %s, want []", got)
	}
}

// serviceTemplateIDWire sends in through the real handler and client for service
// 9 and returns the result and what the fake Centreon saw.
func serviceTemplateIDWire(t *testing.T, in *UpdateServiceInput) (*mcp.CallToolResult, *macroWire) {
	t.Helper()
	client, w := newMacroWireClient(t, "/configuration/services/9", macroWireServiceDetail)
	res, _, err := serviceUpdateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, *in)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if w.getCalls != 0 {
		t.Errorf("GET calls = %d, want 0", w.getCalls)
	}
	return res, w
}

// TestServiceUpdateHandler_ServiceTemplateIDOnTheWire pins service_template_id:
// sent when set and absent when omitted.
func TestServiceUpdateHandler_ServiceTemplateIDOnTheWire(t *testing.T) {
	tests := []struct {
		name string
		in   UpdateServiceInput
		want string // raw service_template_id, "" when the key must be absent
	}{
		{"set is sent", UpdateServiceInput{ID: 9, ServiceTemplateID: new(42)}, "42"},
		{"omitted sends no key", UpdateServiceInput{ID: 9, Name: new("n")}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, w := serviceTemplateIDWire(t, &tc.in)
			if res.IsError {
				t.Fatalf("unexpected tool error: %s", textOf(t, res))
			}
			got, present := w.patchBody["service_template_id"]
			if w.patchCalls != 1 || present != (tc.want != "") || string(got) != tc.want {
				t.Errorf("PATCH calls = %d, service_template_id = %q (present %v), want %q", w.patchCalls, got, present, tc.want)
			}
		})
	}
}

// TestServiceUpdateHandler_RefusesNonPositiveServiceTemplateID checks that 0 and a
// negative ID are refused before any request: 0 would otherwise reach Centreon
// and fail as a missing template. The macro edit makes a check placed after the
// macro read visible as a GET, which serviceTemplateIDWire rejects.
func TestServiceUpdateHandler_RefusesNonPositiveServiceTemplateID(t *testing.T) {
	for _, id := range []int{0, -3} {
		t.Run(strconv.Itoa(id), func(t *testing.T) {
			res, w := serviceTemplateIDWire(t, &UpdateServiceInput{ID: 9, ServiceTemplateID: &id, RemoveMacros: []string{"A"}})
			if !res.IsError || !strings.Contains(textOf(t, res), "positive") {
				t.Errorf("result = %q (IsError %v), want an error containing \"positive\"", textOf(t, res), res.IsError)
			}
			if w.patchCalls != 0 {
				t.Errorf("PATCH calls = %d, want 0", w.patchCalls)
			}
		})
	}
}
