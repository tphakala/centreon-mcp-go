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
			_, _ = w.Write([]byte(`{"web":{"version":"26.10.2","major":"26","minor":"10","fix":"2"},"modules":{},"widgets":{}}`))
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
			_, _ = w.Write([]byte(`{"web":{"version":"25.10.20","major":"25","minor":"10","fix":"20"},"modules":{},"widgets":{}}`))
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
	in := CreateCommandInput{Name: "check_nrpe4", Type: "check", CommandLine: line, IsShell: true}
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
