package tools

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

// recordedOp is one request the fake Centreon received: its path, the type, id and
// parent id (0 for none) of the first resource in the JSON body, and the options
// object next to the resources ("acknowledgement", "disacknowledgement" or
// "downtime").
type recordedOp struct {
	path       string
	typ        string
	id, parent int
	options    map[string]any
}

// opRecorder is a fake Centreon that answers 204 and records every request.
type opRecorder struct {
	mu   sync.Mutex
	seen []recordedOp
}

func (r *opRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	var parsed struct {
		Resources []struct {
			Type   string `json:"type"`
			ID     int    `json:"id"`
			Parent struct {
				ID int `json:"id"`
			} `json:"parent"`
		} `json:"resources"`
		Acknowledgement    map[string]any `json:"acknowledgement"`
		Disacknowledgement map[string]any `json:"disacknowledgement"`
		Downtime           map[string]any `json:"downtime"`
	}
	_ = json.Unmarshal(body, &parsed)
	op := recordedOp{path: req.URL.Path}
	for _, o := range []map[string]any{parsed.Acknowledgement, parsed.Disacknowledgement, parsed.Downtime} {
		if o != nil {
			op.options = o
		}
	}
	if len(parsed.Resources) > 0 {
		op.typ, op.id, op.parent = parsed.Resources[0].Type, parsed.Resources[0].ID, parsed.Resources[0].Parent.ID
	}
	r.mu.Lock()
	r.seen = append(r.seen, op)
	r.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (r *opRecorder) reset() {
	r.mu.Lock()
	r.seen = nil
	r.mu.Unlock()
}

func (r *opRecorder) requests() []recordedOp {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// resourceTool is one tool of TestResourceOperationTools_ResourceValidation: the
// request path it uses, the start of its success text and the arguments it needs
// next to the resource.
type resourceTool struct {
	name    string
	suffix  string
	success string
	extra   map[string]any
}

// TestResourceOperationTools_ResourceValidation pins which resources reach Centreon:
// each type with the parent it needs. Any other type, and a service without its
// host, is refused before a request is made. It also pins that a success text claims
// no more than that Centreon accepted the request, because Centreon answers success
// for a resource it skipped. A submitted result is the exception: Centreon refuses
// that one when it cannot find the resource.
func TestResourceOperationTools_ResourceValidation(t *testing.T) {
	rec := &opRecorder{}
	fake := httptest.NewServer(rec)
	defer fake.Close()

	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	ctx := t.Context()
	cs := registerAllSession(t, ctx, client, false)

	tools := []resourceTool{
		{"centreon_resource_acknowledge", "/monitoring/resources/acknowledge", "Centreon accepted the request to acknowledge", map[string]any{"comment": "x"}},
		{"centreon_resource_acknowledgement_cancel", "/monitoring/resources/acknowledgements", "Centreon accepted the request to remove any acknowledgement", nil},
		{"centreon_resource_downtime", "/monitoring/resources/downtime", "Centreon accepted the request to schedule the downtime", map[string]any{
			"comment": "x", "startTime": "2030-01-01T00:00:00Z", "endTime": "2030-01-01T01:00:00Z",
		}},
		{"centreon_resource_check", "/monitoring/resources/check", "Centreon accepted the request to check", nil},
		{"centreon_resource_submit", "/monitoring/resources/submit", "Submitted check result", map[string]any{"status": 0, "output": "x"}},
		{"centreon_resource_comment", "/monitoring/resources/comments", "Centreon accepted the comment", map[string]any{"comment": "x"}},
	}
	resources := []struct {
		name    string
		typ     string
		parent  int
		refused string // in the error text; empty when the resource is accepted
	}{
		{"no type", "", 7, "invalid type"},
		{"type in another case", "Host", 7, "invalid type"},
		{"host", "host", 0, ""},
		{"service", "service", 7, ""},
		{"service without its host", "service", 0, "parentID"},
		{"metaservice", "metaservice", 0, ""},
	}

	for _, tool := range tools {
		for _, r := range resources {
			t.Run(tool.name+"/"+r.name, func(t *testing.T) {
				args := map[string]any{"type": r.typ, "id": 3}
				if r.parent != 0 {
					args["parentID"] = r.parent
				}
				maps.Copy(args, tool.extra)
				rec.reset()
				res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool.name, Arguments: args})
				if err != nil {
					t.Fatalf("CallTool returned a protocol error: %v", err)
				}
				got := rec.requests()
				if r.refused == "" {
					assertResourceAccepted(t, res, got, &tool, r.typ, r.parent)
				} else {
					assertResourceRefused(t, res, got, r.refused)
				}
			})
		}
	}
}

func assertResourceRefused(t *testing.T, res *mcp.CallToolResult, got []recordedOp, want string) {
	t.Helper()
	text := textOf(t, res)
	if !res.IsError {
		t.Fatalf("expected a tool error, got success %q", text)
	}
	if !strings.Contains(text, want) {
		t.Errorf("error text missing %q: %q", want, text)
	}
	if len(got) != 0 {
		t.Errorf("%d request(s) reached Centreon, want 0: %+v", len(got), got)
	}
}

func assertResourceAccepted(t *testing.T, res *mcp.CallToolResult, got []recordedOp, tool *resourceTool, typ string, parent int) {
	t.Helper()
	text := textOf(t, res)
	if res.IsError {
		t.Fatalf("unexpected tool error %q", text)
	}
	if !strings.HasPrefix(text, tool.success) {
		t.Errorf("success text %q, want it to start with %q", text, tool.success)
	}
	if len(got) != 1 {
		t.Fatalf("%d requests reached Centreon, want 1: %+v", len(got), got)
	}
	if !strings.HasSuffix(got[0].path, tool.suffix) {
		t.Errorf("request path %q, want suffix %q", got[0].path, tool.suffix)
	}
	if got[0].typ != typ || got[0].id != 3 || got[0].parent != parent {
		t.Errorf("resource on the wire = %s %d with parent %d, want %s 3 with parent %d", got[0].typ, got[0].id, got[0].parent, typ, parent)
	}
}

// TestResourceOperationTools_WithServices pins the scope each tool sends for a
// host: the host alone unless withServices is true. For an acknowledgement that
// has to be an explicit false, because Centreon fills a missing key from a setting
// that is on in a stock install. It also pins that withServices is refused before
// any request for another type, and that a result names the scope that was asked
// for without claiming that Centreon applied it.
func TestResourceOperationTools_WithServices(t *testing.T) {
	rec := &opRecorder{}
	fake := httptest.NewServer(rec)
	defer fake.Close()

	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	ctx := t.Context()
	cs := registerAllSession(t, ctx, client, false)

	const (
		ack      = "centreon_resource_acknowledge"
		cancel   = "centreon_resource_acknowledgement_cancel"
		downtime = "centreon_resource_downtime"
	)
	// want holds the expected value of each option key; nil means the key must be
	// absent. A nil map means the call is refused. text is part of the result.
	const refused = "withServices applies only to type host"
	for _, tc := range []struct {
		name string
		tool string
		args map[string]any
		want map[string]any
		text string
	}{
		{"acknowledge default", ack, map[string]any{"type": "host"}, map[string]any{"with_services": false, "force_active_checks": nil}, "accepted the request to acknowledge host 1 without its services"},
		{"acknowledge both set", ack, map[string]any{"type": "host", "withServices": true, "forceActiveChecks": false}, map[string]any{"with_services": true, "force_active_checks": false}, "accepted the request to acknowledge host 1 and its services"},
		{"cancel default", cancel, map[string]any{"type": "host"}, map[string]any{"with_services": false}, "accepted the request to remove any acknowledgement of host 1 without its services"},
		{"cancel with services", cancel, map[string]any{"type": "host", "withServices": true}, map[string]any{"with_services": true}, "accepted the request to remove any acknowledgement of host 1 and its services"},
		{"downtime default", downtime, map[string]any{"type": "host"}, map[string]any{"with_services": nil}, "accepted the request to schedule the downtime for host 1 without its services"},
		{"downtime with services", downtime, map[string]any{"type": "host", "withServices": true}, map[string]any{"with_services": true}, "accepted the request to schedule the downtime for host 1 and its services"},
		{"acknowledge service refused", ack, map[string]any{"type": "service", "parentID": 7, "withServices": true}, nil, refused},
		{"cancel metaservice refused", cancel, map[string]any{"type": "metaservice", "withServices": true}, nil, refused},
		{"downtime service refused", downtime, map[string]any{"type": "service", "parentID": 7, "withServices": true}, nil, refused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{"id": 1}
			if tc.tool != cancel {
				args["comment"] = "x"
			}
			if tc.tool == downtime {
				args["startTime"], args["endTime"] = "2030-01-01T00:00:00Z", "2030-01-01T01:00:00Z"
			}
			maps.Copy(args, tc.args)
			rec.reset()
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: args})
			if err != nil {
				t.Fatalf("CallTool returned a protocol error: %v", err)
			}
			if text := textOf(t, res); !strings.Contains(text, tc.text) {
				t.Errorf("result %q lacks %q", text, tc.text)
			}
			assertResourceOptions(t, res, rec.requests(), tc.want)
		})
	}
}

// assertResourceOptions requires one request carrying every option in want (nil
// means the key is absent), or, for a nil want, a refusal and no request.
func assertResourceOptions(t *testing.T, res *mcp.CallToolResult, got []recordedOp, want map[string]any) {
	t.Helper()
	text := textOf(t, res)
	if want == nil {
		if !res.IsError || len(got) != 0 {
			t.Errorf("IsError = %v, requests = %d, text = %q, want a refusal and no request", res.IsError, len(got), text)
		}
		return
	}
	if res.IsError || len(got) != 1 {
		t.Fatalf("IsError = %v, requests = %d, text = %q, want success and 1 request", res.IsError, len(got), text)
	}
	for key, value := range want {
		if have := got[0].options[key]; have != value {
			t.Errorf("%s = %v, want %v", key, have, value)
		}
	}
}
