package tools

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

// recordedOp is one request the fake Centreon received: its path and the type
// of the first resource in the JSON body.
type recordedOp struct {
	path string
	typ  string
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
			Type string `json:"type"`
		} `json:"resources"`
	}
	_ = json.Unmarshal(body, &parsed)
	op := recordedOp{path: req.URL.Path}
	if len(parsed.Resources) > 0 {
		op.typ = parsed.Resources[0].Type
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

func TestResourceOperationTools_TypeValidation(t *testing.T) {
	rec := &opRecorder{}
	fake := httptest.NewServer(rec)
	defer fake.Close()

	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	ctx := t.Context()
	cs := registerAllSession(t, ctx, client, false)

	tools := []struct {
		name   string
		suffix string
		extra  map[string]any
	}{
		{"centreon_resource_acknowledge", "/monitoring/resources/acknowledge", map[string]any{"comment": "x"}},
		{"centreon_resource_downtime", "/monitoring/resources/downtime", map[string]any{
			"comment": "x", "startTime": "2030-01-01T00:00:00Z", "endTime": "2030-01-01T01:00:00Z",
		}},
		{"centreon_resource_check", "/monitoring/resources/check", nil},
		{"centreon_resource_submit", "/monitoring/resources/submit", map[string]any{"status": 0, "output": "x"}},
		{"centreon_resource_comment", "/monitoring/resources/comments", map[string]any{"comment": "x"}},
	}
	types := []struct {
		value string
		valid bool
	}{
		{"", false},
		{"Host", false},
		{"host", true},
		{"service", true},
		{"metaservice", true},
	}

	for _, tool := range tools {
		for _, ty := range types {
			t.Run(tool.name+"/type="+ty.value, func(t *testing.T) {
				args := map[string]any{"type": ty.value, "id": 1, "parentID": 1}
				for k, v := range tool.extra {
					args[k] = v
				}
				rec.reset()
				res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool.name, Arguments: args})
				if err != nil {
					t.Fatalf("CallTool returned a protocol error: %v", err)
				}
				got := rec.requests()
				if ty.valid {
					assertTypeAccepted(t, res, got, tool.suffix, ty.value)
				} else {
					assertTypeRefused(t, res, got, ty.value)
				}
			})
		}
	}
}

func assertTypeRefused(t *testing.T, res *mcp.CallToolResult, got []recordedOp, value string) {
	t.Helper()
	if !res.IsError {
		t.Fatalf("type %q: expected a tool error, got success %q", value, textOf(t, res))
	}
	if text := textOf(t, res); !strings.Contains(text, "invalid type") {
		t.Errorf("type %q: error text missing %q: %q", value, "invalid type", text)
	}
	if len(got) != 0 {
		t.Errorf("type %q: %d request(s) reached Centreon, want 0: %+v", value, len(got), got)
	}
}

func assertTypeAccepted(t *testing.T, res *mcp.CallToolResult, got []recordedOp, suffix, value string) {
	t.Helper()
	if res.IsError {
		t.Fatalf("type %q: unexpected tool error %q", value, textOf(t, res))
	}
	if len(got) != 1 {
		t.Fatalf("type %q: %d requests reached Centreon, want 1: %+v", value, len(got), got)
	}
	if !strings.HasSuffix(got[0].path, suffix) {
		t.Errorf("type %q: request path %q, want suffix %q", value, got[0].path, suffix)
	}
	if got[0].typ != value {
		t.Errorf("type on the wire = %q, want %q", got[0].typ, value)
	}
}
