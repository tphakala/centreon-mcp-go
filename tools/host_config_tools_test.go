package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

// ---- Host Get (macros via detail endpoint, #49) ----

// TestHostGetHandlerFn_ReturnsMacrosFromDetail pins that centreon_host_get uses
// the per-host detail GET (which carries macros) and does not fall back when it
// succeeds. Making hostGetHandlerFn call getByID first turns this red.
func TestHostGetHandlerFn_ReturnsMacrosFromDetail(t *testing.T) {
	osVal := "linux"
	detail := &centreon.HostDetail{ID: 7, Name: "web01", Macros: []centreon.HostMacro{{Name: "OS", Value: &osVal}}}
	getDetail := func(_ context.Context, id int) (*centreon.HostDetail, error) {
		if id != 7 {
			t.Errorf("detail id = %d, want 7", id)
		}
		return detail, nil
	}
	getByID := func(_ context.Context, _ int) (*centreon.Host, error) {
		t.Error("getByID must not be called when the detail GET succeeds")
		return nil, errors.New("unexpected")
	}
	handler := hostGetHandlerFn(getDetail, getByID, failResolve(t), testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, HostGetInput{ID: 7})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	var got centreon.HostDetail
	unmarshalFenced(t, res, &got)
	if len(got.Macros) != 1 || got.Macros[0].Name != "OS" {
		t.Errorf("macros = %+v, want one macro named OS", got.Macros)
	}
	if !strings.Contains(textOf(t, res), `"macros"`) {
		t.Errorf("expected macros in JSON output, got: %s", textOf(t, res))
	}
}

// TestHostGetHandlerFn_FallsBackToListWhenDetail404 pins the graceful path for a
// Centreon older than 25.10 (or a missing host): a 404 from the detail GET falls
// back to the macro-free list lookup. Dropping the isNotFoundStatus branch (so a
// 404 becomes a hard error) turns this red.
func TestHostGetHandlerFn_FallsBackToListWhenDetail404(t *testing.T) {
	host := &centreon.Host{ID: 7, Name: "web01"}
	var byIDCalled bool
	getDetail := func(_ context.Context, _ int) (*centreon.HostDetail, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: "not found"}
	}
	getByID := func(_ context.Context, id int) (*centreon.Host, error) {
		byIDCalled = true
		if id != 7 {
			t.Errorf("fallback id = %d, want 7", id)
		}
		return host, nil
	}
	handler := hostGetHandlerFn(getDetail, getByID, failResolve(t), testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, HostGetInput{ID: 7})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	if !byIDCalled {
		t.Error("expected fallback to getByID on a 404 detail response")
	}
	// The fenced output must carry the fallback list-shape host, not the failed detail.
	var got centreon.Host
	unmarshalFenced(t, res, &got)
	if got.ID != 7 || got.Name != "web01" {
		t.Errorf("fenced host = %+v, want the fallback host {ID:7 Name:web01}", got)
	}
}

// TestHostGetHandlerFn_DetailErrorNon404NoFallback pins that a non-404 detail
// failure is returned directly, without a second (wasted) call to getByID.
func TestHostGetHandlerFn_DetailErrorNon404NoFallback(t *testing.T) {
	getDetail := func(_ context.Context, _ int) (*centreon.HostDetail, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusInternalServerError}
	}
	getByID := func(_ context.Context, _ int) (*centreon.Host, error) {
		t.Error("getByID must not be called for a non-404 detail error")
		return nil, errors.New("unexpected getByID call")
	}
	handler := hostGetHandlerFn(getDetail, getByID, failResolve(t), testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, HostGetInput{ID: 7})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected an error result for a non-404 detail failure")
	}
}

// TestHostGetHandlerFn_FallbackErrorReturnsError pins that when both the detail
// GET and the fallback answer 404 (a genuinely missing host), the tool reports an
// error rather than an empty success.
func TestHostGetHandlerFn_FallbackErrorReturnsError(t *testing.T) {
	getDetail := func(_ context.Context, _ int) (*centreon.HostDetail, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusNotFound}
	}
	getByID := func(_ context.Context, _ int) (*centreon.Host, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusNotFound}
	}
	handler := hostGetHandlerFn(getDetail, getByID, failResolve(t), testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, HostGetInput{ID: 7})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected an error result when both detail and fallback 404")
	}
}

// TestHostGetHandlerFn_ErrorNeverEchoesCredential pins that the detail-error sink
// routes through redact.Reason: a mis-parsed base-URL credential reaches neither
// the response nor the log. It also proves a credential-bearing *url.Error (not a
// 404) does not trigger the fallback. Passing the raw err turns this red.
func TestHostGetHandlerFn_ErrorNeverEchoesCredential(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	getDetail := func(_ context.Context, _ int) (*centreon.HostDetail, error) {
		return nil, misparsedClientErr()
	}
	getByID := func(_ context.Context, _ int) (*centreon.Host, error) {
		t.Error("getByID must not be called for a non-404 detail error")
		return nil, errors.New("unexpected getByID call")
	}
	handler := hostGetHandlerFn(getDetail, getByID, failResolve(t), logger)
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, HostGetInput{ID: 99})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected an error result")
	}
	assertNoCredential(t, textOf(t, res))
	assertNoCredential(t, buf.String())
	if !strings.Contains(textOf(t, res), "host 99") {
		t.Errorf("want the target identified, got: %q", textOf(t, res))
	}
}

// TestHostCategoryGetHandlerFn_ErrorNeverEchoesCredential pins one config
// handler end to end (#63, #71): a mis-parsed base-URL credential must reach
// neither the response nor the log. Each swept handler has its OWN inline
// redact.Reason sink (same pattern, independent code), so this guards
// hostCategoryGetHandlerFn specifically; the other per-handler sinks across the
// tools package are exercised by TestAllTools_ErrorNeverEchoesCredential
// (redact_sweep_test.go), up to the first Centreon call. Changing the redact.Reason call in
// hostCategoryGetHandlerFn to pass the raw err turns this red.
func TestHostCategoryGetHandlerFn_ErrorNeverEchoesCredential(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	fn := func(_ context.Context, _ int) (*centreon.HostCategory, error) {
		return nil, misparsedClientErr()
	}
	handler := hostCategoryGetHandlerFn(fn, logger)
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 99})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected error result")
	}
	text := textOf(t, res)
	assertNoCredential(t, text)
	assertNoCredential(t, buf.String())
	if !strings.Contains(text, "host category 99") || !strings.Contains(text, "DNS lookup failed") {
		t.Errorf("want the target identified and the reason classified, got: %q", text)
	}
}

// ---- Host Category ----

func TestHostCategoryGetHandlerFn_Success(t *testing.T) {
	want := &centreon.HostCategory{ID: 3, Name: "linux", Alias: "Linux Servers", IsActivated: true}
	fn := func(_ context.Context, id int) (*centreon.HostCategory, error) {
		if id != 3 {
			t.Errorf("expected id=3, got %d", id)
		}
		return want, nil
	}
	handler := hostCategoryGetHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 3})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	var got centreon.HostCategory
	unmarshalFenced(t, res, &got)
	if got.ID != want.ID || got.Name != want.Name {
		t.Errorf("expected %+v, got %+v", want, got)
	}
}

func TestHostCategoryGetHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ int) (*centreon.HostCategory, error) {
		return nil, errors.New("not found")
	}
	handler := hostCategoryGetHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 99})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestHostCategoryCreateHandlerFn_Success(t *testing.T) {
	var calledReq centreon.CreateHostCategoryRequest
	fn := func(_ context.Context, req centreon.CreateHostCategoryRequest) (int, error) {
		calledReq = req
		return 42, nil
	}
	handler := hostCategoryCreateHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, CreateHostCategoryInput{Name: "web", Alias: "Web Servers"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledReq.Name != "web" {
		t.Errorf("expected name=web, got %q", calledReq.Name)
	}
	if calledReq.Alias != "Web Servers" {
		t.Errorf("expected alias='Web Servers', got %q", calledReq.Alias)
	}
}

func TestHostCategoryCreateHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ centreon.CreateHostCategoryRequest) (int, error) {
		return 0, errors.New("duplicate")
	}
	handler := hostCategoryCreateHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, CreateHostCategoryInput{Name: "x"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestHostCategoryUpdateHandlerFn_Success(t *testing.T) {
	var calledID int
	var calledReq centreon.UpdateHostCategoryRequest
	fn := func(_ context.Context, id int, req centreon.UpdateHostCategoryRequest) error {
		calledID = id
		calledReq = req
		return nil
	}
	handler := hostCategoryUpdateHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, UpdateHostCategoryInput{ID: 8, Name: "linux", Alias: "Linux"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledID != 8 {
		t.Errorf("expected calledID=8, got %d", calledID)
	}
	if calledReq.Name != "linux" {
		t.Errorf("expected name=linux, got %q", calledReq.Name)
	}
	if calledReq.Alias != "Linux" {
		t.Errorf("expected alias='Linux', got %q", calledReq.Alias)
	}
}

func TestHostCategoryUpdateHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ int, _ centreon.UpdateHostCategoryRequest) error {
		return errors.New("not found")
	}
	handler := hostCategoryUpdateHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, UpdateHostCategoryInput{ID: 1, Name: "x"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestHostCategoryDeleteHandlerFn_Success(t *testing.T) {
	var calledID int
	fn := func(_ context.Context, id int) error {
		calledID = id
		return nil
	}
	handler := hostCategoryDeleteHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 11})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledID != 11 {
		t.Errorf("expected calledID=11, got %d", calledID)
	}
}

func TestHostCategoryDeleteHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ int) error {
		return errors.New("in use")
	}
	handler := hostCategoryDeleteHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 2})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

// ---- Host Severity ----

func TestHostSeverityGetHandlerFn_Success(t *testing.T) {
	want := &centreon.HostSeverity{ID: 2, Name: "critical", Level: 1, IconID: 5}
	fn := func(_ context.Context, id int) (*centreon.HostSeverity, error) {
		if id != 2 {
			t.Errorf("expected id=2, got %d", id)
		}
		return want, nil
	}
	handler := hostSeverityGetHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 2})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	var got centreon.HostSeverity
	unmarshalFenced(t, res, &got)
	if got.ID != want.ID || got.Name != want.Name {
		t.Errorf("expected %+v, got %+v", want, got)
	}
}

func TestHostSeverityGetHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ int) (*centreon.HostSeverity, error) {
		return nil, errors.New("not found")
	}
	handler := hostSeverityGetHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 99})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestHostSeverityCreateHandlerFn_Success(t *testing.T) {
	var calledReq centreon.CreateHostSeverityRequest
	fn := func(_ context.Context, req centreon.CreateHostSeverityRequest) (int, error) {
		calledReq = req
		return 10, nil
	}
	handler := hostSeverityCreateHandlerFn(fn, testLogger(t))
	in := CreateHostSeverityInput{Name: "high", Alias: "High", Level: 2, IconID: 3}
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledReq.Name != "high" || calledReq.Level != 2 || calledReq.IconID != 3 {
		t.Errorf("unexpected request: %+v", calledReq)
	}
	if calledReq.Alias != "High" {
		t.Errorf("expected alias='High', got %q", calledReq.Alias)
	}
}

func TestHostSeverityCreateHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ centreon.CreateHostSeverityRequest) (int, error) {
		return 0, errors.New("duplicate")
	}
	handler := hostSeverityCreateHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, CreateHostSeverityInput{Name: "x", Level: 1, IconID: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestHostSeverityUpdateHandlerFn_Success(t *testing.T) {
	var calledID int
	var calledReq centreon.UpdateHostSeverityRequest
	fn := func(_ context.Context, id int, req centreon.UpdateHostSeverityRequest) error {
		calledID = id
		calledReq = req
		return nil
	}
	handler := hostSeverityUpdateHandlerFn(fn, testLogger(t))
	in := UpdateHostSeverityInput{ID: 4, Name: "critical", Alias: "Critical", Level: 1, IconID: 7}
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledID != 4 {
		t.Errorf("expected calledID=4, got %d", calledID)
	}
	if calledReq.Level != 1 || calledReq.IconID != 7 {
		t.Errorf("unexpected request: %+v", calledReq)
	}
	if calledReq.Name != "critical" || calledReq.Alias != "Critical" {
		t.Errorf("unexpected name/alias: name=%q alias=%q", calledReq.Name, calledReq.Alias)
	}
}

func TestHostSeverityUpdateHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ int, _ centreon.UpdateHostSeverityRequest) error {
		return errors.New("not found")
	}
	handler := hostSeverityUpdateHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, UpdateHostSeverityInput{ID: 1, Name: "x", Level: 1, IconID: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestHostSeverityDeleteHandlerFn_Success(t *testing.T) {
	var calledID int
	fn := func(_ context.Context, id int) error {
		calledID = id
		return nil
	}
	handler := hostSeverityDeleteHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 6})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledID != 6 {
		t.Errorf("expected calledID=6, got %d", calledID)
	}
}

func TestHostSeverityDeleteHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ int) error {
		return errors.New("in use")
	}
	handler := hostSeverityDeleteHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 9})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

// ---- Host Get with includeInherited ----

// failResolve is a resolve fake that fails the test when called: used where
// includeInherited is off, or where the detail GET already failed.
func failResolve(t *testing.T) func(context.Context, int) ([]centreon.EffectiveMacro, error) {
	t.Helper()
	return func(_ context.Context, _ int) ([]centreon.EffectiveMacro, error) {
		t.Error("resolve must not be called when includeInherited is off")
		return nil, errors.New("unexpected resolve call")
	}
}

// hostWithEffective mirrors the flagged host_get output: the unchanged detail
// keys plus effective_macros.
type hostWithEffective struct {
	ID              int                       `json:"id"`
	Macros          []centreon.HostMacro      `json:"macros"`
	EffectiveMacros []centreon.EffectiveMacro `json:"effective_macros"`
}

// inheritedFixture is the detail and fakes shared by the includeInherited tests.
type inheritedFixture struct {
	detail     *centreon.HostDetail
	getDetail  func(context.Context, int) (*centreon.HostDetail, error)
	failByID   func(context.Context, int) (*centreon.Host, error)
	osVal      string
	communityV string
}

func newInheritedFixture(t *testing.T) *inheritedFixture {
	t.Helper()
	f := &inheritedFixture{osVal: "linux", communityV: "snmp"}
	f.detail = &centreon.HostDetail{ID: 7, Name: "web01", Macros: []centreon.HostMacro{{Name: "OS", Value: &f.osVal}}}
	f.getDetail = func(_ context.Context, _ int) (*centreon.HostDetail, error) { return f.detail, nil }
	f.failByID = func(_ context.Context, _ int) (*centreon.Host, error) {
		t.Error("getByID must not be called")
		return nil, errors.New("unexpected getByID call")
	}
	return f
}

var includeInherited = HostGetInput{ID: 7, IncludeInherited: true}

// TestHostGetHandlerFn_IncludeInherited_Success pins the opt-in effective_macros
// output: the unchanged detail keys (direct macros only) plus the effective set,
// and no structured copy next to the fenced text.
func TestHostGetHandlerFn_IncludeInherited_Success(t *testing.T) {
	f := newInheritedFixture(t)
	resolve := func(_ context.Context, id int) ([]centreon.EffectiveMacro, error) {
		if id != 7 {
			t.Errorf("resolve id = %d, want 7", id)
		}
		return []centreon.EffectiveMacro{
			{Name: "OS", Value: &f.osVal, Source: centreon.NamedRef{ID: 7, Name: "web01"}},
			{Name: "COMMUNITY", Value: &f.communityV, Inherited: true, Source: centreon.NamedRef{ID: 10, Name: "tpl-snmp"}},
			{Name: "SECRET", IsPassword: true, Inherited: true, Source: centreon.NamedRef{ID: 10, Name: "tpl-snmp"}},
		}, nil
	}
	res, out, err := hostGetHandlerFn(f.getDetail, f.failByID, resolve, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, includeInherited)
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
	}
	if out != nil {
		t.Errorf("handler output = %#v, want nil so no unfenced StructuredContent is emitted", out)
	}
	var got hostWithEffective
	unmarshalFenced(t, res, &got)
	if got.ID != 7 {
		t.Errorf("id = %d, want the flattened detail id 7", got.ID)
	}
	if len(got.Macros) != 1 || got.Macros[0].Name != "OS" {
		t.Errorf("macros = %+v, want the direct macro only", got.Macros)
	}
	if len(got.EffectiveMacros) != 3 {
		t.Fatalf("effective_macros = %+v, want 3 entries", got.EffectiveMacros)
	}
	if em := got.EffectiveMacros[1]; em.Name != "COMMUNITY" || !em.Inherited || em.Source.ID != 10 {
		t.Errorf("inherited entry = %+v, want COMMUNITY inherited from template 10", em)
	}
	if em := got.EffectiveMacros[2]; em.Value != nil || !em.IsPassword {
		t.Errorf("password entry = %+v, want a nil value", em)
	}
}

// TestHostGetHandlerFn_IncludeInherited_EmptyIsArray pins that no effective macros
// serialize as [] and not null.
func TestHostGetHandlerFn_IncludeInherited_EmptyIsArray(t *testing.T) {
	f := newInheritedFixture(t)
	resolve := func(_ context.Context, _ int) ([]centreon.EffectiveMacro, error) { return nil, nil }
	res, _, err := hostGetHandlerFn(f.getDetail, f.failByID, resolve, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, includeInherited)
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
	}
	if !strings.Contains(textOf(t, res), `"effective_macros": []`) {
		t.Errorf("want an empty effective_macros array, got: %s", textOf(t, res))
	}
}

// TestHostGetHandlerFn_IncludeInherited_ResolveErrorNeverEchoesCredential pins the
// resolve error sink: a mis-parsed base-URL credential reaches neither the
// response nor the log.
func TestHostGetHandlerFn_IncludeInherited_ResolveErrorNeverEchoesCredential(t *testing.T) {
	f := newInheritedFixture(t)
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	resolve := func(_ context.Context, _ int) ([]centreon.EffectiveMacro, error) { return nil, misparsedClientErr() }
	res, _, err := hostGetHandlerFn(f.getDetail, f.failByID, resolve, logger)(t.Context(), &mcp.CallToolRequest{}, includeInherited)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected an error result when resolving fails")
	}
	assertNoCredential(t, textOf(t, res))
	assertNoCredential(t, buf.String())
}

// TestHostGetHandlerFn_IncludeInherited_Detail404IsError pins that the flag never
// degrades silently: a detail 404 is an error with a hint, and neither the list
// fallback nor resolve runs.
func TestHostGetHandlerFn_IncludeInherited_Detail404IsError(t *testing.T) {
	f := newInheritedFixture(t)
	notFound := func(_ context.Context, _ int) (*centreon.HostDetail, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: "No route found"}
	}
	res, _, err := hostGetHandlerFn(notFound, f.failByID, failResolve(t), testLogger(t))(t.Context(), &mcp.CallToolRequest{}, includeInherited)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected an error result: the flag must not be silently ignored")
	}
	if !strings.Contains(textOf(t, res), "retry without includeInherited") {
		t.Errorf("want the retry hint, got: %s", textOf(t, res))
	}
}

// TestHostGetHandlerFn_IncludeInherited_DetailRouteNotFoundHint pins that a
// routing 404 on the detail GET with includeInherited is classified with
// versionSensitiveReason: the error carries the precise "API route not present"
// wording. Swapping versionSensitiveReason for redact.Reason on that path turns
// this red.
func TestHostGetHandlerFn_IncludeInherited_DetailRouteNotFoundHint(t *testing.T) {
	f := newInheritedFixture(t)
	routeMissing := func(_ context.Context, _ int) (*centreon.HostDetail, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: `No route found for "GET /centreon/api/latest/configuration/hosts/7"`}
	}
	res, _, err := hostGetHandlerFn(routeMissing, f.failByID, failResolve(t), testLogger(t))(t.Context(), &mcp.CallToolRequest{}, includeInherited)
	if err != nil || !res.IsError {
		t.Fatalf("want an error result, got err=%v res=%s", err, textOf(t, res))
	}
	if txt := textOf(t, res); !strings.Contains(txt, "API route not present") || !strings.Contains(txt, "retry without includeInherited") {
		t.Errorf("want the precise routing hint and the retry hint, got: %s", txt)
	}
}

// TestHostGetHandlerFn_IncludeInherited_ResolveRouteNotFoundHint pins that a
// resolve failure is classified with versionSensitiveReason: a routing 404 (a
// host template detail route absent on an older Centreon) renders the precise
// "API route not present" wording. Swapping versionSensitiveReason for
// redact.Reason in hostGetWithInherited turns this red.
func TestHostGetHandlerFn_IncludeInherited_ResolveRouteNotFoundHint(t *testing.T) {
	f := newInheritedFixture(t)
	resolve := func(_ context.Context, _ int) ([]centreon.EffectiveMacro, error) {
		return nil, &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: `No route found for "GET /centreon/api/latest/configuration/hosts/templates/10"`}
	}
	res, _, err := hostGetHandlerFn(f.getDetail, f.failByID, resolve, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, includeInherited)
	if err != nil || !res.IsError {
		t.Fatalf("want an error result, got err=%v res=%s", err, textOf(t, res))
	}
	if txt := textOf(t, res); !strings.Contains(txt, "API route not present") || !strings.Contains(txt, "failed to resolve inherited macros for host 7") {
		t.Errorf("want the resolve error with the precise routing hint, got: %s", txt)
	}
}

// TestHostGet_SessionAcceptsIncludeInherited calls centreon_host_get over a real
// MCP session against a fake Centreon serving host 7 (template 10) and template
// 10, so the generated input schema and its JSON names decide whether
// includeInherited reaches the handler. Renaming or dropping the includeInherited
// JSON tag on HostGetInput makes the call fail or drops effective_macros from the
// output, either of which turns this red.
func TestHostGet_SessionAcceptsIncludeInherited(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/configuration/hosts/templates/10"):
			_, _ = w.Write([]byte(`{"id":10,"name":"tpl-snmp","macros":[{"name":"COMMUNITY","value":"snmp","is_password":false}]}`))
		case strings.HasSuffix(r.URL.Path, "/configuration/hosts/7"):
			_, _ = w.Write([]byte(`{"id":7,"name":"web01","templates":[{"id":10,"name":"tpl-snmp"}],"macros":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	ctx := t.Context()
	cs := registerAllSession(t, ctx, client, false)
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "centreon_host_get", Arguments: map[string]any{
		"id":               7,
		"includeInherited": true,
	}})
	if err != nil {
		t.Fatalf("CallTool returned a protocol error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	var got hostWithEffective
	unmarshalFenced(t, res, &got)
	if len(got.EffectiveMacros) != 1 || got.EffectiveMacros[0].Name != "COMMUNITY" || !got.EffectiveMacros[0].Inherited {
		t.Errorf("effective_macros = %+v, want the inherited COMMUNITY macro", got.EffectiveMacros)
	}
}

// ---- Host update: comment, setMacros, removeMacros ----

const macroWireHostDetail = `{"id":7,"name":"web01","macros":[` +
	`{"id":1,"name":"A","value":"a-stored-value","is_password":false,"description":"d"},` +
	`{"id":2,"name":"PW","value":null,"is_password":true},` +
	`{"id":3,"name":"B","value":"b-stored-value","is_password":false}]}`

// macroWire records what a fake Centreon saw for one resource path.
type macroWire struct {
	getCalls   int
	patchCalls int
	patchBody  map[string]json.RawMessage
}

// newMacroWireClient serves detailJSON for GET and records the PATCH body for the
// one resource path, using a real client so the request goes through the client's
// own JSON encoding.
func newMacroWireClient(t *testing.T, resourcePath, detailJSON string) (*centreon.Client, *macroWire) {
	t.Helper()
	w := &macroWire{}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, resourcePath) {
			t.Errorf("unexpected path %q, want suffix %q", r.URL.Path, resourcePath)
			http.NotFound(rw, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			w.getCalls++
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(detailJSON))
		case http.MethodPatch:
			w.patchCalls++
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, &w.patchBody); err != nil {
				t.Errorf("PATCH body is not a JSON object: %v: %s", err, raw)
			}
			rw.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	t.Cleanup(srv.Close)
	client, err := centreon.NewClient(srv.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return client, w
}

// assertMacroEditOutcome checks the shared expectations of the host and service
// wire tests: one GET, one PATCH carrying the exact merged macros and comment,
// and a success text that echoes names but no macro value.
func assertMacroEditOutcome(t *testing.T, w *macroWire, res *mcp.CallToolResult, wantMacros, updated string) {
	t.Helper()
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	if w.getCalls != 1 || w.patchCalls != 1 {
		t.Fatalf("GET calls = %d, PATCH calls = %d, want 1 and 1", w.getCalls, w.patchCalls)
	}
	if got := string(w.patchBody["macros"]); got != wantMacros {
		t.Errorf("PATCH macros =\n%s\nwant\n%s", got, wantMacros)
	}
	if got := string(w.patchBody["comment"]); got != `"managed"` {
		t.Errorf("PATCH comment = %s, want \"managed\"", got)
	}
	text := textOf(t, res)
	if !strings.Contains(text, updated) || !strings.Contains(text, "NEW") {
		t.Errorf("success text = %q, want %q and the macro names", text, updated)
	}
	for _, secret := range []string{"fresh-value", "brand-new-value", "a-stored-value", "b-stored-value"} {
		if strings.Contains(text, secret) {
			t.Errorf("success text leaks macro value %q: %s", secret, text)
		}
	}
}

const wantMergedMacros = `[{"name":"A","value":"fresh-value","is_password":false,"description":"d"},` +
	`{"name":"PW","value":null,"is_password":true,"description":""},` +
	`{"name":"NEW","value":"brand-new-value","is_password":false,"description":""}]`

// TestHostUpdateHandler_MergesMacrosOnTheWire drives the real handler and client:
// the PATCH must carry the full merged direct set (untouched PW as null, B
// removed, NEW appended last) with all four keys per macro, plus the comment.
// Sending only the edited macros, dropping the null, or reordering turns it red.
func TestHostUpdateHandler_MergesMacrosOnTheWire(t *testing.T) {
	client, w := newMacroWireClient(t, "/configuration/hosts/7", macroWireHostDetail)
	comment := "managed"
	in := UpdateHostInput{
		ID:      7,
		Comment: &comment,
		SetMacros: []SetMacroInput{
			{Name: "a", Value: new("fresh-value")},
			{Name: "NEW", Value: new("brand-new-value")},
		},
		RemoveMacros: []string{"B"},
	}
	res, _, err := hostUpdateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	assertMacroEditOutcome(t, w, res, wantMergedMacros, "Updated host 7")
}

// TestHostUpdate_SessionAcceptsPartialMacroEntries calls centreon_host_update over
// a real MCP session, so the generated input schema validates the arguments. A
// setMacros entry with only a name and a description (no value, no isPassword)
// must pass validation and keep the stored password as null; a schema that marked
// the optional pointer fields required would reject the call before the handler.
func TestHostUpdate_SessionAcceptsPartialMacroEntries(t *testing.T) {
	client, w := newMacroWireClient(t, "/configuration/hosts/7", macroWireHostDetail)
	ctx := t.Context()
	cs := registerAllSession(t, ctx, client, false)
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "centreon_host_update", Arguments: map[string]any{
		"id":           7,
		"setMacros":    []any{map[string]any{"name": "pw", "description": "rotated"}},
		"removeMacros": []any{"B"},
	}})
	if err != nil {
		t.Fatalf("CallTool returned a protocol error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	want := `[{"name":"A","value":"a-stored-value","is_password":false,"description":"d"},` +
		`{"name":"PW","value":null,"is_password":true,"description":"rotated"}]`
	if got := string(w.patchBody["macros"]); got != want {
		t.Errorf("PATCH macros =\n%s\nwant\n%s", got, want)
	}
}

// hostUpdateCase is one row of TestHostUpdateHandlerFn_NoPatchCases.
type hostUpdateCase struct {
	name       string
	in         UpdateHostInput
	detailErr  error
	wantGet    bool
	wantUpdate bool
	wantError  bool
	wantText   string
	check      func(t *testing.T, req *centreon.UpdateHostRequest)
}

func runHostUpdateCase(t *testing.T, tc *hostUpdateCase) {
	t.Helper()
	detail := &centreon.HostDetail{ID: 7, Macros: []centreon.HostMacro{{Name: "A", Value: new("1")}}}
	var gets, updates int
	var sent *centreon.UpdateHostRequest
	getDetail := func(_ context.Context, id int) (*centreon.HostDetail, error) {
		gets++
		if id != 7 {
			t.Errorf("detail id = %d, want 7", id)
		}
		if tc.detailErr != nil {
			return nil, tc.detailErr
		}
		return detail, nil
	}
	update := func(_ context.Context, _ int, req *centreon.UpdateHostRequest) error {
		updates++
		sent = req
		return nil
	}
	res, _, err := hostUpdateHandlerFn(getDetail, update, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, tc.in)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if res.IsError != tc.wantError {
		t.Fatalf("IsError = %v, want %v: %s", res.IsError, tc.wantError, textOf(t, res))
	}
	if (gets > 0) != tc.wantGet {
		t.Errorf("detail GET calls = %d, want called=%v", gets, tc.wantGet)
	}
	if (updates > 0) != tc.wantUpdate {
		t.Errorf("update calls = %d, want called=%v", updates, tc.wantUpdate)
	}
	if !strings.Contains(textOf(t, res), tc.wantText) {
		t.Errorf("text = %q, want it to contain %q", textOf(t, res), tc.wantText)
	}
	if tc.check != nil {
		tc.check(t, sent)
	}
}

// TestHostUpdateHandlerFn_NoPatchCases pins when the handler must not write, and
// that a comment-only edit never reads or sends macros.
func TestHostUpdateHandlerFn_NoPatchCases(t *testing.T) {
	routeNotFound := &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: `No route found for "GET /centreon/api/latest/configuration/hosts/7"`}
	comment := "only a comment"
	tests := []hostUpdateCase{
		{
			name:      "routing 404 on the detail GET",
			in:        UpdateHostInput{ID: 7, SetMacros: []SetMacroInput{{Name: "A", Value: new("2")}}},
			detailErr: routeNotFound,
			wantGet:   true,
			wantError: true,
			wantText:  "requires a Centreon version with GET /configuration/hosts/{id}; nothing was changed",
		},
		{
			name:      "other detail failure uses the redacted reason",
			in:        UpdateHostInput{ID: 7, RemoveMacros: []string{"A"}},
			detailErr: &centreon.APIError{HTTPStatus: http.StatusInternalServerError},
			wantGet:   true,
			wantError: true,
			wantText:  "HTTP 500",
		},
		{
			name:      "merge validation error after the read",
			in:        UpdateHostInput{ID: 7, SetMacros: []SetMacroInput{{Name: "NEW"}}},
			wantGet:   true,
			wantError: true,
			wantText:  "a new macro needs a value",
		},
		{
			name:      "input validation error before any read",
			in:        UpdateHostInput{ID: 7, SetMacros: []SetMacroInput{{Name: " ", Value: new("x")}}},
			wantError: true,
			wantText:  "a macro name must not be empty",
		},
		{
			name:     "setting the stored values writes nothing",
			in:       UpdateHostInput{ID: 7, SetMacros: []SetMacroInput{{Name: "a", Value: new("1")}}},
			wantGet:  true,
			wantText: "No changes for host 7",
		},
		{
			name:       "an unchanged macro edit still sends another field",
			in:         UpdateHostInput{ID: 7, Name: new("renamed"), SetMacros: []SetMacroInput{{Name: "a", Value: new("1")}}},
			wantGet:    true,
			wantUpdate: true,
			wantText:   "Updated host 7",
			check: func(t *testing.T, req *centreon.UpdateHostRequest) {
				t.Helper()
				if req.Macros != nil {
					t.Errorf("Macros = %+v, want nil: the edit changed nothing", req.Macros)
				}
				if req.Name == nil || *req.Name != "renamed" {
					t.Errorf("Name = %v, want the rename to be sent", req.Name)
				}
			},
		},
		{
			name:     "removing a macro that is not direct writes nothing and says so",
			in:       UpdateHostInput{ID: 7, RemoveMacros: []string{"INHERITED"}},
			wantGet:  true,
			wantText: "not defined directly on the host",
		},
		{
			name:       "an unchanged macro edit still sends the templates",
			in:         UpdateHostInput{ID: 7, Templates: &[]int{3, 5}, SetMacros: []SetMacroInput{{Name: "a", Value: new("1")}}},
			wantGet:    true,
			wantUpdate: true,
			wantText:   "Updated host 7",
			check: func(t *testing.T, req *centreon.UpdateHostRequest) {
				t.Helper()
				if req.Macros != nil {
					t.Errorf("Macros = %+v, want nil: the edit changed nothing", req.Macros)
				}
				if req.Templates == nil || len(*req.Templates) != 2 || (*req.Templates)[0] != 3 || (*req.Templates)[1] != 5 {
					t.Errorf("Templates = %v, want [3 5] to be sent", req.Templates)
				}
			},
		},
		{
			name:       "comment only neither reads nor sends macros",
			in:         UpdateHostInput{ID: 7, Comment: &comment},
			wantUpdate: true,
			wantText:   "Updated host 7",
			check: func(t *testing.T, req *centreon.UpdateHostRequest) {
				t.Helper()
				if req.Macros != nil {
					t.Errorf("Macros = %+v, want nil so the stored macros are untouched", req.Macros)
				}
				if req.Comment == nil || *req.Comment != comment {
					t.Errorf("Comment = %v, want %q", req.Comment, comment)
				}
			},
		},
		{
			name:       "a call with no fields keeps sending the empty update",
			in:         UpdateHostInput{ID: 7},
			wantUpdate: true,
			wantText:   "Updated host 7",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { runHostUpdateCase(t, &tc) })
	}
}

// ---- Host template get ----

// TestHostTemplateGetHandler_SendsPathAndFences pins the wiring to the per-template
// detail route and that the macros and parent templates reach the model only inside
// the untrusted-data fence, with no structured copy.
func TestHostTemplateGetHandler_SendsPathAndFences(t *testing.T) {
	var gotMethod, gotPath string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":9,"name":"tpl-linux","macros":[{"id":1,"name":"SNMPCOMMUNITY","value":null,"is_password":true}],"templates":[{"id":3,"name":"tpl-base"}]}`))
	}))
	defer fake.Close()
	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	res, out, err := hostTemplateGetHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 9})
	if err != nil || res.IsError {
		t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
	}
	if out != nil {
		t.Errorf("handler output = %#v, want nil so no unfenced StructuredContent is emitted", out)
	}
	if gotMethod != http.MethodGet || !strings.HasSuffix(gotPath, "/configuration/hosts/templates/9") {
		t.Errorf("request = %s %s, want GET .../configuration/hosts/templates/9", gotMethod, gotPath)
	}
	var got centreon.HostTemplateDetail
	unmarshalFenced(t, res, &got)
	if len(got.Macros) != 1 || got.Macros[0].Name != "SNMPCOMMUNITY" || got.Macros[0].Value != nil {
		t.Errorf("macros = %+v, want the masked SNMPCOMMUNITY macro", got.Macros)
	}
	if len(got.Templates) != 1 || got.Templates[0].ID != 3 {
		t.Errorf("templates = %+v, want parent template 3", got.Templates)
	}
}

// TestHostTemplateGetHandlerFn_Errors pins the error sinks: a routing 404 gets the
// precise version wording, and a credential-bearing error is classified.
func TestHostTemplateGetHandlerFn_Errors(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	fail := func(err error) func(context.Context, int) (*centreon.HostTemplateDetail, error) {
		return func(_ context.Context, _ int) (*centreon.HostTemplateDetail, error) { return nil, err }
	}
	res, _, _ := hostTemplateGetHandlerFn(fail(&centreon.APIError{HTTPStatus: http.StatusNotFound, Message: `No route found for "GET /x"`}), logger)(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 9})
	if !res.IsError || !strings.Contains(textOf(t, res), "API route not present") {
		t.Errorf("want the precise route hint, got: %s", textOf(t, res))
	}
	res, _, _ = hostTemplateGetHandlerFn(fail(misparsedClientErr()), logger)(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 9})
	if !res.IsError {
		t.Fatal("expected an error result")
	}
	assertNoCredential(t, textOf(t, res))
	assertNoCredential(t, buf.String())
}

// TestHostUpdateHandler_RemovingLastMacroSendsEmptyArray pins that removing the
// only direct macro sends "macros":[] and not null or an absent key.
func TestHostUpdateHandler_RemovingLastMacroSendsEmptyArray(t *testing.T) {
	client, w := newMacroWireClient(t, "/configuration/hosts/7",
		`{"id":7,"name":"web01","macros":[{"id":1,"name":"A","value":"a-stored-value","is_password":false,"description":"d"}]}`)
	res, _, err := hostUpdateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, UpdateHostInput{ID: 7, RemoveMacros: []string{"a"}})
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

// assertTemplatesOnTheWire sends in through the real handler and client and checks
// the PATCH: wantTemplates is the raw templates value, or "" when the key must be
// absent. It also checks that no host read and no macros key happen.
func assertTemplatesOnTheWire(t *testing.T, in *UpdateHostInput, wantTemplates string) {
	t.Helper()
	client, w := newMacroWireClient(t, "/configuration/hosts/7", macroWireHostDetail)
	res, _, err := hostUpdateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, *in)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	if w.getCalls != 0 || w.patchCalls != 1 {
		t.Fatalf("GET calls = %d, PATCH calls = %d, want 0 and 1", w.getCalls, w.patchCalls)
	}
	got, present := w.patchBody["templates"]
	switch {
	case wantTemplates == "" && present:
		t.Errorf("PATCH has templates = %s, want the key absent", got)
	case wantTemplates != "" && string(got) != wantTemplates:
		t.Errorf("PATCH templates = %s, want %s", got, wantTemplates)
	}
	if _, present := w.patchBody["macros"]; present {
		t.Errorf("PATCH has a macros key: %s", w.patchBody["macros"])
	}
}

// TestHostUpdateHandler_TemplatesOnTheWire pins what centreon_host_update sends
// for templates. The omitted row guards the destructive case: a pointer to a nil
// slice would be sent as [] and detach every template.
func TestHostUpdateHandler_TemplatesOnTheWire(t *testing.T) {
	tests := []struct {
		name          string
		in            UpdateHostInput
		wantTemplates string
	}{
		{"repeats removed, first occurrence order kept", UpdateHostInput{ID: 7, Templates: &[]int{12, 4, 12, 9}}, `[12,4,9]`},
		{"empty list clears", UpdateHostInput{ID: 7, Templates: &[]int{}}, `[]`},
		{"omitted sends no key", UpdateHostInput{ID: 7, Comment: new("x")}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertTemplatesOnTheWire(t, &tc.in, tc.wantTemplates)
		})
	}
}
