package tools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

// createWire records the one POST a fake Centreon received on a create route.
type createWire struct {
	posts int
	body  map[string]json.RawMessage
}

// newCreateWireClient answers POST on resourcePath with {"id":31} and records the
// body, using a real client so the request goes through the client's own JSON
// encoding.
func newCreateWireClient(t *testing.T, resourcePath string) (*centreon.Client, *createWire) {
	t.Helper()
	w := &createWire{}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, resourcePath) || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s, want POST ...%s", r.Method, r.URL.Path, resourcePath)
			http.NotFound(rw, r)
			return
		}
		w.posts++
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &w.body); err != nil {
			t.Errorf("POST body is not a JSON object: %v: %s", err, raw)
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusCreated)
		_, _ = rw.Write([]byte(`{"id":31}`))
	}))
	t.Cleanup(srv.Close)
	client, err := centreon.NewClient(srv.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return client, w
}

// assertCreateBody checks that the POST body has exactly the wanted keys with the
// wanted raw JSON values.
func assertCreateBody(t *testing.T, w *createWire, want map[string]string) {
	t.Helper()
	if w.posts != 1 {
		t.Fatalf("POST calls = %d, want 1", w.posts)
	}
	gotKeys := slices.Sorted(maps.Keys(w.body))
	wantKeys := slices.Sorted(maps.Keys(want))
	if !slices.Equal(gotKeys, wantKeys) {
		t.Errorf("body keys = %v, want %v", gotKeys, wantKeys)
	}
	for k, v := range want {
		if got := string(w.body[k]); got != v {
			t.Errorf("body %s = %s, want %s", k, got, v)
		}
	}
}

const wantTemplateMacro = `[{"name":"M","value":"v","is_password":false,"description":"d"}]`

// TestHostTemplateCreateHandler_SendsBody pins the create body through the real
// client. The first row catches a missing alias, a wrong input-to-request mapping,
// and a repeated parent ID that is not removed. The second catches an input that
// was not sent turning into a key on the wire (an empty non-nil slice survives
// omitzero).
func TestHostTemplateCreateHandler_SendsBody(t *testing.T) {
	tests := []struct {
		name     string
		in       CreateHostTemplateInput
		wantBody map[string]string
	}{
		{
			name: "every field",
			in: CreateHostTemplateInput{
				Name: "tpl", Alias: "Template", CheckCommandID: 12, CheckCommandArgs: []string{"-p", "5666"},
				Templates: []int{3, 1, 3}, Categories: []int{5},
				Macros: []MacroInput{{Name: "M", Value: "v", Description: "d"}},
			},
			wantBody: map[string]string{
				"name": `"tpl"`, "alias": `"Template"`, "check_command_id": `12`,
				"check_command_args": `["-p","5666"]`, "categories": `[5]`, "templates": `[3,1]`,
				"macros": wantTemplateMacro,
			},
		},
		{
			name:     "name and alias only",
			in:       CreateHostTemplateInput{Name: "tpl", Alias: "Template"},
			wantBody: map[string]string{"name": `"tpl"`, "alias": `"Template"`},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, w := newCreateWireClient(t, "/configuration/hosts/templates")
			res, _, err := hostTemplateCreateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, tc.in)
			if err != nil || res.IsError {
				t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
			}
			if got := textOf(t, res); got != "Created host template with ID 31" {
				t.Errorf("text = %q", got)
			}
			assertCreateBody(t, w, tc.wantBody)
		})
	}
}

// TestServiceTemplateCreateHandler_SendsBody is the service template twin of the
// host test: parent ID, linked host templates (repeats removed) and categories.
func TestServiceTemplateCreateHandler_SendsBody(t *testing.T) {
	tests := []struct {
		name     string
		in       CreateServiceTemplateInput
		wantBody map[string]string
	}{
		{
			name: "every field",
			in: CreateServiceTemplateInput{
				Name: "tpl", Alias: "Template", CheckCommandID: 12, CheckCommandArgs: []string{"-w", "80"},
				ServiceTemplateID: 8, HostTemplates: []int{4, 2, 4}, ServiceCategories: []int{7},
				Macros: []MacroInput{{Name: "M", Value: "v", Description: "d"}},
			},
			wantBody: map[string]string{
				"name": `"tpl"`, "alias": `"Template"`, "check_command_id": `12`,
				"check_command_args": `["-w","80"]`, "service_template_id": `8`,
				"host_templates": `[4,2]`, "service_categories": `[7]`, "macros": wantTemplateMacro,
			},
		},
		{
			name:     "name and alias only",
			in:       CreateServiceTemplateInput{Name: "tpl", Alias: "Template"},
			wantBody: map[string]string{"name": `"tpl"`, "alias": `"Template"`},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, w := newCreateWireClient(t, "/configuration/services/templates")
			res, _, err := serviceTemplateCreateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, tc.in)
			if err != nil || res.IsError {
				t.Fatalf("unexpected failure: err=%v res=%s", err, textOf(t, res))
			}
			if got := textOf(t, res); got != "Created service template with ID 31" {
				t.Errorf("text = %q", got)
			}
			assertCreateBody(t, w, tc.wantBody)
		})
	}
}

// TestTemplateHandlers_RejectBlankNames drives the four create and update handlers
// with a blank name or alias, or a bad serviceTemplateID, and checks that the call
// is refused with the reason before any injected function runs. The update rows
// carry a RemoveMacros entry so a check placed after the macro read would call
// getDetail and fail the test.
func TestTemplateHandlers_RejectBlankNames(t *testing.T) {
	blank := "  "
	zero, minusOne := 0, -1
	remove := []string{"A"}
	type row struct {
		name     string
		run      func(calls *int) *mcp.CallToolResult
		wantText string
	}
	hostCreate := func(in CreateHostTemplateInput) func(*int) *mcp.CallToolResult {
		return func(calls *int) *mcp.CallToolResult {
			h := hostTemplateCreateHandlerFn(func(context.Context, centreon.CreateHostTemplateRequest) (int, error) {
				*calls++
				return 1, nil
			}, testLogger(t))
			res, _, _ := h(t.Context(), &mcp.CallToolRequest{}, in)
			return res
		}
	}
	serviceCreate := func(in CreateServiceTemplateInput) func(*int) *mcp.CallToolResult {
		return func(calls *int) *mcp.CallToolResult {
			h := serviceTemplateCreateHandlerFn(func(context.Context, centreon.CreateServiceTemplateRequest) (int, error) {
				*calls++
				return 1, nil
			}, testLogger(t))
			res, _, _ := h(t.Context(), &mcp.CallToolRequest{}, in)
			return res
		}
	}
	hostUpdate := func(in UpdateHostTemplateInput) func(*int) *mcp.CallToolResult {
		return func(calls *int) *mcp.CallToolResult {
			h := hostTemplateUpdateHandlerFn(
				func(context.Context, int) (*centreon.HostTemplateDetail, error) {
					*calls++
					return &centreon.HostTemplateDetail{}, nil
				},
				func(context.Context, int, centreon.UpdateHostTemplateRequest) error {
					*calls++
					return nil
				}, testLogger(t))
			res, _, _ := h(t.Context(), &mcp.CallToolRequest{}, in)
			return res
		}
	}
	serviceUpdate := func(in UpdateServiceTemplateInput) func(*int) *mcp.CallToolResult {
		return func(calls *int) *mcp.CallToolResult {
			h := serviceTemplateUpdateHandlerFn(
				func(context.Context, int) (*centreon.ServiceTemplateDetail, error) {
					*calls++
					return &centreon.ServiceTemplateDetail{}, nil
				},
				func(context.Context, int, centreon.UpdateServiceTemplateRequest) error {
					*calls++
					return nil
				}, testLogger(t))
			res, _, _ := h(t.Context(), &mcp.CallToolRequest{}, in)
			return res
		}
	}
	rows := []row{
		{"host create blank alias", hostCreate(CreateHostTemplateInput{Name: "n", Alias: blank}), "alias must not be empty"},
		{"host create blank name", hostCreate(CreateHostTemplateInput{Name: blank, Alias: "a"}), "name must not be empty"},
		{"service create blank alias", serviceCreate(CreateServiceTemplateInput{Name: "n", Alias: blank}), "alias must not be empty"},
		{"service create blank name", serviceCreate(CreateServiceTemplateInput{Name: blank, Alias: "a"}), "name must not be empty"},
		{"service create negative serviceTemplateID", serviceCreate(CreateServiceTemplateInput{Name: "n", Alias: "a", ServiceTemplateID: -1}), "serviceTemplateID must not be negative"},
		{"host update blank alias", hostUpdate(UpdateHostTemplateInput{ID: 9, Alias: &blank, RemoveMacros: remove}), "alias must not be empty"},
		{"host update blank name", hostUpdate(UpdateHostTemplateInput{ID: 9, Name: &blank, RemoveMacros: remove}), "name must not be empty"},
		{"service update blank alias", serviceUpdate(UpdateServiceTemplateInput{ID: 9, Alias: &blank, RemoveMacros: remove}), "alias must not be empty"},
		{"service update blank name", serviceUpdate(UpdateServiceTemplateInput{ID: 9, Name: &blank, RemoveMacros: remove}), "name must not be empty"},
		{"service update serviceTemplateID 0", serviceUpdate(UpdateServiceTemplateInput{ID: 9, ServiceTemplateID: &zero, RemoveMacros: remove}), "serviceTemplateID must be a positive"},
		{"service update serviceTemplateID -1", serviceUpdate(UpdateServiceTemplateInput{ID: 9, ServiceTemplateID: &minusOne, RemoveMacros: remove}), "serviceTemplateID must be a positive"},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			res := tc.run(&calls)
			if !res.IsError || !strings.Contains(textOf(t, res), tc.wantText) {
				t.Errorf("result = %q (IsError %v), want an error containing %q", textOf(t, res), res.IsError, tc.wantText)
			}
			if calls != 0 {
				t.Errorf("injected functions were called %d times, want 0", calls)
			}
		})
	}
}

// wireTemplateDetail is a template detail with the macros of macroWireHostDetail.
const wireTemplateDetail = `{"id":9,"name":"tpl","macros":[` +
	`{"id":1,"name":"A","value":"a-stored-value","is_password":false,"description":"d"},` +
	`{"id":2,"name":"PW","value":null,"is_password":true},` +
	`{"id":3,"name":"B","value":"b-stored-value","is_password":false}]}`

// assertTemplateEditOutcome checks one GET and one PATCH carrying the merged
// macros, no is_locked key, and a success text that echoes names but no macro value.
func assertTemplateEditOutcome(t *testing.T, w *macroWire, res *mcp.CallToolResult, updated string) {
	t.Helper()
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	if w.getCalls != 1 || w.patchCalls != 1 {
		t.Fatalf("GET calls = %d, PATCH calls = %d, want 1 and 1", w.getCalls, w.patchCalls)
	}
	if got := string(w.patchBody["macros"]); got != wantMergedMacros {
		t.Errorf("PATCH macros =\n%s\nwant\n%s", got, wantMergedMacros)
	}
	if _, present := w.patchBody["is_locked"]; present {
		t.Errorf("PATCH carries is_locked, which Centreon's schema rejects: %s", w.patchBody["is_locked"])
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

func templateMacroEdits() (set []SetMacroInput, remove []string) {
	return []SetMacroInput{{Name: "a", Value: new("fresh-value")}, {Name: "NEW", Value: new("brand-new-value")}}, []string{"B"}
}

// TestHostTemplateUpdateHandler_MergesMacrosAndReplacesParents drives the real
// handler and client: the PATCH carries the full merged direct macro set read from
// the template's own detail route, the deduplicated parent list, and no is_locked.
func TestHostTemplateUpdateHandler_MergesMacrosAndReplacesParents(t *testing.T) {
	client, w := newMacroWireClient(t, "/configuration/hosts/templates/9", wireTemplateDetail)
	set, remove := templateMacroEdits()
	in := UpdateHostTemplateInput{ID: 9, Templates: &[]int{4, 4, 2}, SetMacros: set, RemoveMacros: remove}
	res, _, err := hostTemplateUpdateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	assertTemplateEditOutcome(t, w, res, "Updated host template 9")
	if got := string(w.patchBody["templates"]); got != `[4,2]` {
		t.Errorf("PATCH templates = %s, want [4,2]", got)
	}
}

// TestServiceTemplateUpdateHandler_MergesMacrosAndReplacesHostTemplates is the
// service template twin: host_templates deduplicated, service_template_id sent.
func TestServiceTemplateUpdateHandler_MergesMacrosAndReplacesHostTemplates(t *testing.T) {
	client, w := newMacroWireClient(t, "/configuration/services/templates/9", wireTemplateDetail)
	set, remove := templateMacroEdits()
	in := UpdateServiceTemplateInput{ID: 9, HostTemplates: &[]int{6, 6}, ServiceTemplateID: new(8), SetMacros: set, RemoveMacros: remove}
	res, _, err := serviceTemplateUpdateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	assertTemplateEditOutcome(t, w, res, "Updated service template 9")
	if got := string(w.patchBody["host_templates"]); got != `[6]` {
		t.Errorf("PATCH host_templates = %s, want [6]", got)
	}
	if got := string(w.patchBody["service_template_id"]); got != `8` {
		t.Errorf("PATCH service_template_id = %s, want 8", got)
	}
}

// hostTemplateUpdateCase is one row of TestHostTemplateUpdateHandlerFn_Cases.
type hostTemplateUpdateCase struct {
	name       string
	in         UpdateHostTemplateInput
	detailErr  error
	wantGet    bool
	wantUpdate bool
	wantError  bool
	wantText   string
	check      func(t *testing.T, req *centreon.UpdateHostTemplateRequest)
}

func runHostTemplateUpdateCase(t *testing.T, tc *hostTemplateUpdateCase) {
	t.Helper()
	detail := &centreon.HostTemplateDetail{ID: 9, Macros: []centreon.HostMacro{{Name: "A", Value: new("1")}}}
	var gets, updates int
	var sent centreon.UpdateHostTemplateRequest
	getDetail := func(_ context.Context, id int) (*centreon.HostTemplateDetail, error) {
		gets++
		if id != 9 {
			t.Errorf("detail id = %d, want 9", id)
		}
		if tc.detailErr != nil {
			return nil, tc.detailErr
		}
		return detail, nil
	}
	update := func(_ context.Context, _ int, req centreon.UpdateHostTemplateRequest) error {
		updates++
		sent = req
		return nil
	}
	res, _, err := hostTemplateUpdateHandlerFn(getDetail, update, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, tc.in)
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
		tc.check(t, &sent)
	}
}

// TestHostTemplateUpdateHandlerFn_Cases pins when the handler must not write, and
// that a list field the caller did not send is never sent (a pointer to a nil slice
// would clear it).
func TestHostTemplateUpdateHandlerFn_Cases(t *testing.T) {
	routeNotFound := &centreon.APIError{HTTPStatus: http.StatusNotFound, Message: `No route found for "GET /centreon/api/latest/configuration/hosts/templates/9"`}
	tests := []hostTemplateUpdateCase{
		{
			name:      "routing 404 on the detail GET",
			in:        UpdateHostTemplateInput{ID: 9, SetMacros: []SetMacroInput{{Name: "A", Value: new("2")}}},
			detailErr: routeNotFound,
			wantGet:   true,
			wantError: true,
			wantText:  "requires a Centreon version with GET /configuration/hosts/templates/{id}; nothing was changed",
		},
		{
			name:     "setting the stored value writes nothing",
			in:       UpdateHostTemplateInput{ID: 9, SetMacros: []SetMacroInput{{Name: "a", Value: new("1")}}},
			wantGet:  true,
			wantText: "No changes for host template 9",
		},
		{
			name:       "templates only neither reads nor sends macros",
			in:         UpdateHostTemplateInput{ID: 9, Templates: &[]int{4, 2}},
			wantUpdate: true,
			wantText:   "Updated host template 9",
			check: func(t *testing.T, req *centreon.UpdateHostTemplateRequest) {
				t.Helper()
				if req.Templates == nil || !slices.Equal(*req.Templates, []int{4, 2}) {
					t.Errorf("Templates = %v, want [4 2]", req.Templates)
				}
				if req.Macros != nil {
					t.Errorf("Macros = %+v, want nil", req.Macros)
				}
			},
		},
		{
			name:       "omitted list fields stay nil when another field changes",
			in:         UpdateHostTemplateInput{ID: 9, Name: new("renamed")},
			wantUpdate: true,
			wantText:   "Updated host template 9",
			check: func(t *testing.T, req *centreon.UpdateHostTemplateRequest) {
				t.Helper()
				if req.Templates != nil || req.Categories != nil || req.CheckCommandArgs != nil {
					t.Errorf("Templates=%v Categories=%v CheckCommandArgs=%v, want all nil", req.Templates, req.Categories, req.CheckCommandArgs)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { runHostTemplateUpdateCase(t, &tc) })
	}
}

type deleteHandler = func(context.Context, *mcp.CallToolRequest, IDInput) (*mcp.CallToolResult, any, error)

func runDelete(t *testing.T, h deleteHandler) *mcp.CallToolResult {
	t.Helper()
	res, _, err := h(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 9})
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	return res
}

// TestTemplateDeleteHandlers covers both delete handlers: the ID reaches the
// client, and the locked-template hint is specific to the service template
// delete, which is where Centreon answers HTTP 500 for a locked template.
func TestTemplateDeleteHandlers(t *testing.T) {
	log := testLogger(t)
	handlers := []struct {
		kind  string
		build func(func(context.Context, int) error) deleteHandler
		hint  bool
	}{
		{"host template", func(f func(context.Context, int) error) deleteHandler { return hostTemplateDeleteHandlerFn(f, log) }, false},
		{"service template", func(f func(context.Context, int) error) deleteHandler { return serviceTemplateDeleteHandlerFn(f, log) }, true},
	}
	for _, h := range handlers {
		t.Run(h.kind+" success", func(t *testing.T) {
			var got int
			res := runDelete(t, h.build(func(_ context.Context, id int) error { got = id; return nil }))
			if res.IsError || got != 9 || textOf(t, res) != "Deleted "+h.kind+" 9" {
				t.Errorf("IsError = %v, id = %d, text = %q", res.IsError, got, textOf(t, res))
			}
		})
		t.Run(h.kind+" HTTP 500", func(t *testing.T) {
			res := runDelete(t, h.build(func(context.Context, int) error {
				return &centreon.APIError{HTTPStatus: http.StatusInternalServerError, Message: "SECRET-BACKEND-TEXT"}
			}))
			text := textOf(t, res)
			if !res.IsError || !strings.Contains(text, "HTTP 500") || strings.Contains(text, "SECRET-BACKEND-TEXT") {
				t.Errorf("text = %q, want a tool error with the status and no backend text", text)
			}
			if got := strings.Contains(text, "locked"); got != h.hint {
				t.Errorf("text mentions locked = %v, want %v: %s", got, h.hint, text)
			}
		})
		t.Run(h.kind+" other failure has no hint", func(t *testing.T) {
			res := runDelete(t, h.build(func(context.Context, int) error { return errors.New("boom") }))
			if !res.IsError || strings.Contains(textOf(t, res), "locked") {
				t.Errorf("text = %q, want an error without the locked hint", textOf(t, res))
			}
		})
	}
}
