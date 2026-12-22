package tools

import (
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

func testLogger(t *testing.T) *slog.Logger {
	t.Helper()
	return slog.Default()
}

// pollerApplyStub implements the generate-and-reload calls for testing.
type pollerApplyStub struct {
	applyErr    error
	applyAllErr error
	calledID    int
	calledAll   bool
}

func (s *pollerApplyStub) generateAndReload(_ context.Context, id int) error {
	s.calledID = id
	return s.applyErr
}

func (s *pollerApplyStub) generateAndReloadAll(_ context.Context) error {
	s.calledAll = true
	return s.applyAllErr
}

func TestPollerApplyHandler_Success(t *testing.T) {
	stub := &pollerApplyStub{}
	handler := pollerApplyHandlerFn(stub.generateAndReload, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, PollerApplyInput{PollerID: 42})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error result: %v", res.Content)
	}
	if stub.calledID != 42 {
		t.Errorf("expected calledID=42, got %d", stub.calledID)
	}
}

func TestPollerApplyHandler_Error(t *testing.T) {
	stub := &pollerApplyStub{applyErr: errors.New("server down")}
	handler := pollerApplyHandlerFn(stub.generateAndReload, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, PollerApplyInput{PollerID: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestPollerApplyAllHandler_Success(t *testing.T) {
	stub := &pollerApplyStub{}
	handler := pollerApplyAllHandlerFn(stub.generateAndReloadAll, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, struct{}{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error result: %v", res.Content)
	}
	if !stub.calledAll {
		t.Error("expected generateAndReloadAll to be called")
	}
}

func TestPollerApplyAllHandler_Error(t *testing.T) {
	stub := &pollerApplyStub{applyAllErr: errors.New("timeout")}
	handler := pollerApplyAllHandlerFn(stub.generateAndReloadAll, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, struct{}{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestTimePeriodUpdateHandlerFn_Success(t *testing.T) {
	var calledID int
	var calledReq *centreon.UpdateTimePeriodRequest
	fn := func(_ context.Context, id int, req *centreon.UpdateTimePeriodRequest) error {
		calledID = id
		calledReq = req
		return nil
	}
	handler := timePeriodUpdateHandlerFn(fn, testLogger(t))
	in := UpdateTimePeriodInput{
		ID:        7,
		Name:      "workhours",
		Alias:     "Work Hours",
		Days:      []TimePeriodDayInput{{Day: 1, TimeRange: "08:00-17:00"}},
		Templates: []int{1, 2},
	}
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledID != 7 {
		t.Errorf("expected calledID=7, got %d", calledID)
	}
	if calledReq == nil || calledReq.Name != "workhours" {
		t.Errorf("unexpected request: %+v", calledReq)
	}
	if len(calledReq.Days) != 1 || calledReq.Days[0].Day != 1 {
		t.Errorf("unexpected days: %+v", calledReq.Days)
	}
	if calledReq.Alias != "Work Hours" {
		t.Errorf("expected alias='Work Hours', got %q", calledReq.Alias)
	}
	if len(calledReq.Templates) != 2 || calledReq.Templates[0] != 1 {
		t.Errorf("unexpected templates: %+v", calledReq.Templates)
	}
}

func TestTimePeriodUpdateHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ int, _ *centreon.UpdateTimePeriodRequest) error {
		return errors.New("not found")
	}
	handler := timePeriodUpdateHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, UpdateTimePeriodInput{ID: 1, Name: "x", Days: nil})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

func TestTimePeriodDeleteHandlerFn_Success(t *testing.T) {
	var calledID int
	fn := func(_ context.Context, id int) error {
		calledID = id
		return nil
	}
	handler := timePeriodDeleteHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 5})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Errorf("expected success, got error: %v", res.Content)
	}
	if calledID != 5 {
		t.Errorf("expected calledID=5, got %d", calledID)
	}
}

func TestTimePeriodDeleteHandlerFn_Error(t *testing.T) {
	fn := func(_ context.Context, _ int) error {
		return errors.New("in use")
	}
	handler := timePeriodDeleteHandlerFn(fn, testLogger(t))
	res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, IDInput{ID: 3})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error result")
	}
}

// TestCommandListHandler_TrailingBackslashSearchOn2610 runs the real client
// against a fake Centreon 26.10, where the client refuses a name pattern whose
// closing % is escaped. A search ending in a backslash or in \% must still
// reach the commands endpoint as a %...% pattern.
func TestCommandListHandler_TrailingBackslashSearchOn2610(t *testing.T) {
	var gotLk string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/platform/versions"):
			_, _ = w.Write([]byte(versions2610))
		case strings.HasSuffix(r.URL.Path, "/configuration/commands"):
			gotLk = r.URL.Query().Get("name[lk]")
			_, _ = w.Write([]byte(`{"member":[],"totalItems":0}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)

	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	handler := commandListHandler(client, testLogger(t))

	for _, tc := range []struct{ search, want string }{
		{`check\`, `%check\\%`},
		{`check\%`, `%check\%%`},
	} {
		t.Run(tc.search, func(t *testing.T) {
			gotLk = ""
			res, _, err := handler(t.Context(), &mcp.CallToolRequest{}, ListInput{Search: tc.search})
			if err != nil || res.IsError {
				t.Fatalf("handler: err=%v, result=%s", err, textOf(t, res))
			}
			if gotLk != tc.want {
				t.Errorf("name[lk] sent = %q, want %q", gotLk, tc.want)
			}
		})
	}
}

// TestCommandCreateHandler_SendsBodyOn2510 runs the real client against a fake
// Centreon 25.10 and pins the POST body the tool produces (the type as the
// 25.10 integer) and that the success text echoes the ID but not the command
// line, which can carry credentials.
func TestCommandCreateHandler_SendsBodyOn2510(t *testing.T) {
	var gotBody map[string]json.RawMessage
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/platform/versions"):
			_, _ = w.Write([]byte(versions2510))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/configuration/commands"):
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, &gotBody); err != nil {
				t.Errorf("POST body is not a JSON object: %v: %s", err, raw)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":77,"name":"check_nrpe4","type":2,"command_line":"x"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)

	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	const line = "$USER1$/check_nrpe -H $HOSTADDRESS$"
	in := CreateCommandInput{Name: "check_nrpe4", Type: "check", CommandLine: line, IsShell: true, ConnectorID: 3}
	res, _, err := commandCreateHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	want := map[string]string{
		"name":         `"check_nrpe4"`,
		"type":         `2`,
		"command_line": `"` + line + `"`,
		"is_shell":     `true`,
		"connector_id": `3`,
	}
	if len(gotBody) != len(want) {
		t.Errorf("POST body keys = %v, want exactly %d keys", gotBody, len(want))
	}
	for k, v := range want {
		if got := string(gotBody[k]); got != v {
			t.Errorf("POST %s = %s, want %s", k, got, v)
		}
	}
	text := textOf(t, res)
	if !strings.Contains(text, "Created command with ID 77") {
		t.Errorf("text = %q, want it to contain the new ID", text)
	}
	if strings.Contains(text, "check_nrpe -H") {
		t.Errorf("text echoes the command line: %q", text)
	}
}

// runCommandCreate calls the handler with an injected create and returns the
// result, the number of create calls and the last request it saw.
func runCommandCreate(t *testing.T, typ string, createErr error) (res *mcp.CallToolResult, calls int, got centreon.CreateCommandRequest) {
	t.Helper()
	create := func(_ context.Context, req centreon.CreateCommandRequest) (*centreon.Command, error) {
		calls++
		got = req
		if createErr != nil {
			return nil, createErr
		}
		return &centreon.Command{ID: 5}, nil
	}
	in := CreateCommandInput{Name: "c", Type: typ, CommandLine: "run", IsShell: true}
	res, _, err := commandCreateHandlerFn(create, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, in)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	return res, calls, got
}

// TestCommandCreateHandlerFn_TypeMapping covers the type-name mapping, trim and
// case included: each row catches a swapped constant.
func TestCommandCreateHandlerFn_TypeMapping(t *testing.T) {
	tests := []struct {
		typ  string
		want centreon.CommandType
	}{
		{"check", centreon.CommandTypeCheck},
		{"notification", centreon.CommandTypeNotification},
		{"miscellaneous", centreon.CommandTypeMiscellaneous},
		{"discovery", centreon.CommandTypeDiscovery},
		{" Check ", centreon.CommandTypeCheck},
	}
	for _, tc := range tests {
		t.Run(tc.typ, func(t *testing.T) {
			res, calls, got := runCommandCreate(t, tc.typ, nil)
			if res.IsError || calls != 1 {
				t.Fatalf("IsError = %v, create calls = %d, want success and 1: %s", res.IsError, calls, textOf(t, res))
			}
			if got.Type != tc.want || got.Name != "c" || got.CommandLine != "run" || !got.IsShell {
				t.Errorf("request = %+v, want type %v and the input fields passed through", got, tc.want)
			}
		})
	}
}

// TestCommandCreateHandlerFn_Errors covers the refusal of an unknown type before
// any call and the 409 hint, which must not echo Centreon's message.
func TestCommandCreateHandlerFn_Errors(t *testing.T) {
	t.Run("unknown type is refused before any call", func(t *testing.T) {
		res, calls, _ := runCommandCreate(t, "service", nil)
		if !res.IsError || calls != 0 || !strings.Contains(textOf(t, res), "type must be") {
			t.Errorf("IsError = %v, create calls = %d, text = %q, want a refusal with no call", res.IsError, calls, textOf(t, res))
		}
	})
	t.Run("conflict carries a hint", func(t *testing.T) {
		res, _, _ := runCommandCreate(t, "check", &centreon.APIError{HTTPStatus: http.StatusConflict, Message: "secret detail"})
		text := textOf(t, res)
		if !res.IsError || !strings.Contains(text, "HTTP 409") || !strings.Contains(text, "may already exist") {
			t.Errorf("text = %q (IsError %v), want HTTP 409 and the name hint", text, res.IsError)
		}
		if strings.Contains(text, "secret detail") {
			t.Errorf("error echoes the Centreon message: %q", text)
		}
	})
}

// TestCommandCreateHandlerFn_NeverLogsCommandLine drives the unknown type, a 409
// and a 500 plus a success with a command line holding a secret, and checks that
// neither the log output nor the result text contains it.
func TestCommandCreateHandlerFn_NeverLogsCommandLine(t *testing.T) {
	const secret = "s3cr3t-token"
	tests := []struct {
		name      string
		typ       string
		createErr error
	}{
		{"success", "check", nil},
		{"unknown type", "service", nil},
		{"conflict", "check", &centreon.APIError{HTTPStatus: http.StatusConflict, Message: "x -p " + secret}},
		{"server error", "check", &centreon.APIError{HTTPStatus: http.StatusInternalServerError, Message: "x -p " + secret}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var logs strings.Builder
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			create := func(context.Context, centreon.CreateCommandRequest) (*centreon.Command, error) {
				if tc.createErr != nil {
					return nil, tc.createErr
				}
				return &centreon.Command{ID: 5}, nil
			}
			in := CreateCommandInput{Name: "c", Type: tc.typ, CommandLine: "check_x -p " + secret}
			res, _, err := commandCreateHandlerFn(create, logger)(t.Context(), &mcp.CallToolRequest{}, in)
			if err != nil {
				t.Fatalf("handler returned error: %v", err)
			}
			if logs.Len() == 0 {
				t.Fatal("handler logged nothing, so the log check proves nothing")
			}
			if strings.Contains(logs.String(), secret) || strings.Contains(textOf(t, res), secret) {
				t.Errorf("command line leaked: logs = %q, result = %q", logs.String(), textOf(t, res))
			}
		})
	}
}

// commandFake is a fake Centreon that reports version and answers every commands
// request with status and body, recording the last one.
type commandFake struct {
	version string
	status  int
	body    string

	method, path string
	sent         map[string]json.RawMessage
	requests     int
}

func (f *commandFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/platform/versions") {
		_, _ = w.Write([]byte(f.version))
		return
	}
	f.requests++
	f.method, f.path = r.Method, r.URL.Path
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &f.sent)
	w.WriteHeader(f.status)
	_, _ = w.Write([]byte(f.body))
}

// callCommandTool calls a command tool through a session against f and returns
// the result and everything the tools logger wrote.
func callCommandTool(t *testing.T, f *commandFake, tool string, args map[string]any) (res *mcp.CallToolResult, logged string) {
	t.Helper()
	if f.version == "" {
		f.version = versions2610
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	client, err := centreon.NewClient(srv.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	var logs strings.Builder
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := t.Context()
	cs := connectServerSession(t, ctx, newToolServer("command-test", client, logger, "https://c.example.com", false))
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("protocol error: %v", err)
	}
	return res, logs.String()
}

// TestCommandUpdate_SendsSetFieldsAndReturnsStoredCommand pins that only the
// fields the caller set are sent, that "" and 0 clear the comment and the
// connector, that the stored command comes back fenced, and that the command line
// reaches no log record.
func TestCommandUpdate_SendsSetFieldsAndReturnsStoredCommand(t *testing.T) {
	const secret = "s3cr3t-token"
	f := &commandFake{status: http.StatusOK, body: `{"id":7,"name":"my_cmd","type":"Check","command_line":"run -p ` + secret + `","is_activated":true}`}
	res, logged := callCommandTool(t, f, "centreon_command_update", map[string]any{
		"id": 7, "name": "my cmd", "commandLine": "run -p " + secret, "comment": "", "connectorID": 0, "isShell": true, "isActivated": false,
	})
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	if f.method != http.MethodPatch || !strings.HasSuffix(f.path, "/configuration/commands/7") {
		t.Errorf("request = %s %s, want PATCH .../configuration/commands/7", f.method, f.path)
	}
	want := map[string]string{
		"name": `"my cmd"`, "command_line": `"run -p ` + secret + `"`, "comment": `""`, "connector": `null`,
		"is_shell_enabled": `true`, "is_activated": `false`,
	}
	if len(f.sent) != len(want) {
		t.Errorf("PATCH body = %s, want exactly the keys of %v", f.sent, want)
	}
	for k, v := range want {
		if got := string(f.sent[k]); got != v {
			t.Errorf("PATCH %s = %s, want %s", k, got, v)
		}
	}
	if got := fencedField(t, res, "name"); got != `"my_cmd"` {
		t.Errorf("returned name = %s, want the stored name", got)
	}
	if !strings.Contains(logged, "centreon_command_update succeeded") || strings.Contains(logged, secret) {
		t.Errorf("logs must record the update without the command line: %q", logged)
	}
}

// TestCommandCreate_SendsConnectorAndCommentOn2610 pins the two fields a create
// gained, in the form Centreon 26.10 takes them.
func TestCommandCreate_SendsConnectorAndCommentOn2610(t *testing.T) {
	f := &commandFake{status: http.StatusCreated, body: `{"id":8,"name":"c","type":"Check","command_line":"run","is_activated":true}`}
	res, _ := callCommandTool(t, f, "centreon_command_create", map[string]any{
		"name": "c", "type": "check", "commandLine": "run", "connectorID": 3, "comment": "why",
	})
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	if connector, comment := string(f.sent["connector"]), string(f.sent["comment"]); connector != `"/api/configuration/connectors/3"` || comment != `"why"` {
		t.Errorf("connector = %s, comment = %s, want the connector 3 and the comment", connector, comment)
	}
}

// TestConnectorList_ReadsConnectors pins the collection behind the connector list,
// whose IDs go into connectorID.
func TestConnectorList_ReadsConnectors(t *testing.T) {
	f := &commandFake{status: http.StatusOK, body: `{"member":[{"id":3,"name":"Perl Connector"}],"totalItems":1}`}
	res, _ := callCommandTool(t, f, "centreon_connector_list", map[string]any{})
	if res.IsError || !strings.HasSuffix(f.path, "/configuration/connectors") {
		t.Errorf("path = %q, result = %s, want the connectors collection", f.path, textOf(t, res))
	}
}

// TestCommandUpdate_NoFieldsSendsNothing pins that an update without a field to
// change makes no request: Centreon rewrites the command on every PATCH, an empty
// one included, and clears the descriptions of its arguments and macros.
func TestCommandUpdate_NoFieldsSendsNothing(t *testing.T) {
	f := &commandFake{status: http.StatusOK, body: `{"id":7,"name":"c","type":"Check","command_line":"run","is_activated":true}`}
	res, _ := callCommandTool(t, f, "centreon_command_update", map[string]any{"id": 7})
	if text := textOf(t, res); res.IsError || text != "No changes for command 7" {
		t.Errorf("IsError = %v, text = %q, want the no-change result", res.IsError, text)
	}
	if f.requests != 0 {
		t.Errorf("%d commands requests, want none", f.requests)
	}
}

// TestCommandWrites_ErrorHints pins the text a caller gets when Centreon refuses a
// command write: which object is missing, why a value was refused, and that an
// older Centreon is a version problem that sends no commands request. Centreon's
// own message stays out.
func TestCommandWrites_ErrorHints(t *testing.T) {
	const serverText = "server words"
	body := `{"code":0,"message":"` + serverText + `"}`
	for _, tc := range []struct {
		name string
		fake commandFake
		tool string
		args map[string]any
		want string
	}{
		{"update missing command", commandFake{status: http.StatusNotFound, body: body}, "centreon_command_update", map[string]any{"id": 7, "comment": "c"}, "resource not found"},
		{"update missing connector or command", commandFake{status: http.StatusNotFound, body: body}, "centreon_command_update", map[string]any{"id": 7, "connectorID": 3}, "the command or the connector in connectorID does not exist"},
		{"update refused value", commandFake{status: http.StatusBadRequest, body: body}, "centreon_command_update", map[string]any{"id": 7, "comment": "c"}, "and most changes to a command from a monitoring connector"},
		{"update name taken", commandFake{status: http.StatusConflict, body: body}, "centreon_command_update", map[string]any{"id": 7, "name": "x"}, "may already exist"},
		{"create name taken", commandFake{status: http.StatusConflict, body: body}, "centreon_command_create", map[string]any{"name": "c", "type": "check", "commandLine": "run"}, "(HTTP 409); a command with this name may already exist"},
		{"create conflict with connector", commandFake{status: http.StatusConflict, body: body}, "centreon_command_create", map[string]any{"name": "c", "type": "check", "commandLine": "run", "connectorID": 3}, "may already exist, or the connector in connectorID may not exist"},
		{"create missing connector", commandFake{status: http.StatusNotFound, body: body}, "centreon_command_create", map[string]any{"name": "c", "type": "check", "commandLine": "run", "connectorID": 3}, "(HTTP 404); the connector in connectorID may not exist"},
		{"create without connector answered with 404", commandFake{status: http.StatusNotFound, body: body}, "centreon_command_create", map[string]any{"name": "c", "type": "check", "commandLine": "run"}, "(HTTP 404)"},
		{"create negative connector", commandFake{}, "centreon_command_create", map[string]any{"name": "c", "type": "check", "commandLine": "run", "connectorID": -1}, "connectorID must not be negative"},
		{"update negative connector", commandFake{}, "centreon_command_update", map[string]any{"id": 7, "connectorID": -1}, "connectorID must not be negative"},
		{"update on 25.10", commandFake{version: versions2510}, "centreon_command_update", map[string]any{"id": 7, "comment": "c"}, "newer Centreon version (26.10 or later)"},
		{"delete from monitoring connector", commandFake{status: http.StatusBadRequest, body: body}, "centreon_command_delete", map[string]any{"id": 7}, "refuses to delete a command from a monitoring connector"},
		{"create comment on 25.10", commandFake{version: versions2510}, "centreon_command_create", map[string]any{"name": "c", "type": "check", "commandLine": "run", "comment": "c"}, "newer Centreon version (26.10 or later)"},
		{"delete route missing", commandFake{status: http.StatusNotFound, body: `{"code":0,"message":"No route found for ` + serverText + `"}`}, "centreon_command_delete", map[string]any{"id": 7}, "API route not present"},
		{"duplicate on 25.10", commandFake{version: versions2510}, "centreon_command_duplicate", map[string]any{"ids": []int{7}}, "newer Centreon version (26.10 or later)"},
		{"duplicate refused", commandFake{status: http.StatusForbidden, body: body}, "centreon_command_duplicate", map[string]any{"ids": []int{7}}, "centreon API error (HTTP 403)"},
		{"duplicate without ids", commandFake{}, "centreon_command_duplicate", map[string]any{"ids": []int{}}, "at least one command ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, logged := callCommandTool(t, &tc.fake, tc.tool, tc.args)
			text := textOf(t, res)
			if !res.IsError || !strings.Contains(text, tc.want) {
				t.Errorf("IsError = %v, text = %q, want an error with %q", res.IsError, text, tc.want)
			}
			if _, given := tc.args["connectorID"]; !given && tc.tool == "centreon_command_create" && strings.Contains(text, "connectorID") {
				t.Errorf("text = %q names a connector that was not given", text)
			}
			if strings.Contains(text, serverText) || strings.Contains(logged, serverText) {
				t.Errorf("Centreon's message leaked: text = %q, logs = %q", text, logged)
			}
			if tc.fake.status == 0 && tc.fake.requests != 0 {
				t.Errorf("%d commands requests, want none", tc.fake.requests)
			}
		})
	}
}

// TestCommandDuplicate_ReportsCopiesAndFailures pins the result of a duplicate:
// copies and failures both arrive, inside the fence, the call is an error only
// when nothing was copied, and Centreon's messages are not logged.
func TestCommandDuplicate_ReportsCopiesAndFailures(t *testing.T) {
	const (
		copied  = `{"command":"/centreon/api/latest/configuration/commands/12","status":204,"message":"Command duplicated successfully"}`
		missing = `{"command":null,"status":404,"message":"Command with ID 9 not found"}`
	)
	for _, tc := range []struct {
		name, body   string
		wantError    bool
		wantCopies   string
		wantFailures string
	}{
		{"all copied", `[` + copied + `]`, false, `[{"id":12,"href":"/centreon/api/latest/configuration/commands/12"}]`, `[]`},
		{"some copied", `[` + copied + `,` + missing + `]`, false, `[{"id":12,"href":"/centreon/api/latest/configuration/commands/12"}]`, `[{"status":404,"message":"Command with ID 9 not found"}]`},
		{"none copied", `[` + missing + `]`, true, `[]`, `[{"status":404,"message":"Command with ID 9 not found"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &commandFake{status: http.StatusOK, body: tc.body}
			res, logged := callCommandTool(t, f, "centreon_command_duplicate", map[string]any{"ids": []int{7, 9}})
			if res.IsError != tc.wantError {
				t.Errorf("IsError = %v, want %v", res.IsError, tc.wantError)
			}
			if got := fencedField(t, res, "copies"); got != tc.wantCopies {
				t.Errorf("copies = %s, want %s", got, tc.wantCopies)
			}
			if got := fencedField(t, res, "failures"); got != tc.wantFailures {
				t.Errorf("failures = %s, want %s", got, tc.wantFailures)
			}
			if strings.Contains(logged, "not found") {
				t.Errorf("Centreon's message was logged: %q", logged)
			}
		})
	}
}
