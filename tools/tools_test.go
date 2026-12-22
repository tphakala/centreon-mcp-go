package tools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

func TestTextResult(t *testing.T) {
	res, anyVal := textResult("hello %s", "world")
	if anyVal != nil {
		t.Error("expected nil anyVal")
	}
	if res.IsError {
		t.Error("expected IsError false")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatal("expected TextContent")
	}
	if tc.Text != "hello world" {
		t.Errorf("expected 'hello world', got %q", tc.Text)
	}
}

func TestErrorResult(t *testing.T) {
	res, anyVal := errorResult("fail: %d", 42)
	if anyVal != nil {
		t.Error("expected nil anyVal")
	}
	if !res.IsError {
		t.Error("expected IsError true")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatal("expected TextContent")
	}
	if tc.Text != "fail: 42" {
		t.Errorf("expected 'fail: 42', got %q", tc.Text)
	}
}

func TestJsonResult(t *testing.T) {
	data := map[string]string{"key": "value"}
	res, anyVal := jsonResult(data)
	// anyVal must be nil: a non-nil handler output value would be marshaled by the
	// go-sdk into an UNFENCED structuredContent copy (#80). The fence middleware
	// strips such a copy from a served result, but jsonResult emits none.
	if anyVal != nil {
		t.Errorf("expected nil anyVal so no unfenced structuredContent is emitted, got %T", anyVal)
	}
	if res.IsError {
		t.Error("expected IsError false")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatal("expected TextContent")
	}
	if tc.Text == "" {
		t.Error("expected non-empty text")
	}
}

func TestBuildListOptions_Defaults(t *testing.T) {
	in := ListInput{}
	opts := buildListOptions(in, nameFilter)
	// Should have at least the limit option
	if len(opts) == 0 {
		t.Error("expected at least one option")
	}
}

func TestBuildListOptions_ClampsMaxPageSize(t *testing.T) {
	in := ListInput{Limit: 500}
	opts := buildListOptions(in, nameFilter)
	// We can't inspect the options directly, but we can verify no panic
	if len(opts) == 0 {
		t.Error("expected at least one option")
	}
}

func TestBuildListOptions_WrapsSearchWithWildcards(t *testing.T) {
	in := ListInput{Search: "testmon"}
	opts := buildListOptions(in, nameFilter)
	// Should have limit + search = at least 2 options
	if len(opts) < 2 {
		t.Errorf("expected at least 2 options (limit + search), got %d", len(opts))
	}
}

func TestBuildListOptions_DoesNotDoubleWrapWildcards(t *testing.T) {
	in := ListInput{Search: "%testmon%"}
	opts := buildListOptions(in, nameFilter)
	if len(opts) < 2 {
		t.Errorf("expected at least 2 options (limit + search), got %d", len(opts))
	}
}

// TestListTools_SearchField pins the field a list tool's search is matched
// against on the wire. Acknowledgements and downtimes have no name, and Centreon
// answers a search on an unknown field with HTTP 500.
func TestListTools_SearchField(t *testing.T) {
	var gotSearch string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSearch = r.URL.Query().Get("search")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":[],"meta":{}}`))
	}))
	defer fake.Close()

	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	ctx := t.Context()
	cs := registerAllSession(t, ctx, client, true)

	const comment = `{"comment":{"$lk":"%x%"}}`
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"centreon_host_list", map[string]any{}, `{"name":{"$lk":"%x%"}}`},
		{"centreon_monitoring_resource_lookup", map[string]any{"filter": "hostGroups"}, `{"name":{"$lk":"%x%"}}`},
		{"centreon_acknowledgement_list", map[string]any{}, comment},
		{"centreon_downtime_list", map[string]any{}, `{"$or":[{"host.name":{"$lk":"%x%"}},` + comment + `]}`},
		{"centreon_downtime_host_list", map[string]any{"hostID": 1}, comment},
		{"centreon_downtime_service_list", map[string]any{"hostID": 1, "serviceID": 2}, comment},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			gotSearch = ""
			tc.args["search"] = "x"
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil || res.IsError {
				t.Fatalf("call failed: err=%v res=%s", err, resultText(res))
			}
			if gotSearch != tc.want {
				t.Errorf("search param = %s, want %s", gotSearch, tc.want)
			}
		})
	}
}

func TestBuildMonitoringListOptions_OnlyLimitAndPage(t *testing.T) {
	in := MonitoringListInput{Limit: 10}
	opts := buildMonitoringListOptions(in)
	// Should only have limit option (no search field exists on MonitoringListInput)
	if len(opts) != 1 {
		t.Errorf("expected 1 option (limit only), got %d", len(opts))
	}
}

func TestBuildMonitoringListOptions_SetsLimitAndPage(t *testing.T) {
	in := MonitoringListInput{Page: 2, Limit: 10}
	opts := buildMonitoringListOptions(in)
	if len(opts) != 2 {
		t.Errorf("expected 2 options (limit + page), got %d", len(opts))
	}
}

// TestListTool_AcceptsIntegerArgsInFloatNotation pins that integer tool
// arguments written as 2.0 or 1e1 reach the handler as integers. go-sdk v1.9.0
// accepted them in schema validation and then failed to unmarshal them into the
// int Page and Limit fields; v1.9.1 normalizes them.
func TestListTool_AcceptsIntegerArgsInFloatNotation(t *testing.T) {
	var gotPage, gotLimit string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPage = r.URL.Query().Get("page")
		gotLimit = r.URL.Query().Get("limit")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":[],"meta":{"page":2,"limit":10,"total":0}}`))
	}))
	defer fake.Close()

	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	ctx := t.Context()
	cs := registerAllSession(t, ctx, client, false)

	// json.RawMessage keeps the literals as written; a map[string]any would
	// marshal float64(2) as 2.
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "centreon_host_list",
		Arguments: json.RawMessage(`{"page":2.0,"limit":1e1}`),
	})
	if err != nil {
		t.Fatalf("CallTool returned a protocol error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", textOf(t, res))
	}
	if gotPage != "2" || gotLimit != "10" {
		t.Errorf("paging params: page=%q limit=%q, want 2/10", gotPage, gotLimit)
	}
}
