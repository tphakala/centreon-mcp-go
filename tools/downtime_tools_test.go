package tools

import (
	"fmt"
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

// TestDowntimeCancelByOwner pins centreon_downtime_host_cancel and
// centreon_downtime_service_cancel: they read the downtimes of that host or service
// and cancel the ones not cancelled yet. The result stays conditional, because the
// client does not report whether there was anything to cancel.
func TestDowntimeCancelByOwner(t *testing.T) {
	const (
		hostPath    = "/monitoring/hosts/5/downtimes"
		servicePath = "/monitoring/hosts/5/services/9/downtimes"
		none        = `[]`
		mixed       = `[{"id":11,"is_cancelled":false},{"id":12,"is_cancelled":true},{"id":13,"is_cancelled":false}]`
		hostText    = "Centreon accepted the request to cancel every open downtime it lists for host 5 itself, if any; those of its services stay in place"
		serviceText = "Centreon accepted the request to cancel every open downtime it lists for service 9 on host 5, if any"
	)
	host := map[string]any{"hostID": 5}
	service := map[string]any{"hostID": 5, "serviceID": 9}
	cases := []struct {
		name     string
		tool     string
		args     map[string]any
		listPath string
		list     string
		want     []string
		text     string
	}{
		{"host without downtimes", "centreon_downtime_host_cancel", host, hostPath, none, nil, hostText},
		{"host with downtimes", "centreon_downtime_host_cancel", host, hostPath, mixed, []string{"11", "13"}, hostText},
		{"service without downtimes", "centreon_downtime_service_cancel", service, servicePath, none, nil, serviceText},
		{"service with downtimes", "centreon_downtime_service_cancel", service, servicePath, mixed, []string{"11", "13"}, serviceText},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var cancelled []string
			mux := http.NewServeMux()
			mux.HandleFunc("GET /centreon/api/latest"+tc.listPath, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"result":%s,"meta":{"page":1,"limit":100,"total":3}}`, tc.list)
			})
			mux.HandleFunc("DELETE /centreon/api/latest/monitoring/downtimes/{id}", func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				cancelled = append(cancelled, r.PathValue("id"))
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			})
			fake := httptest.NewServer(mux)
			defer fake.Close()
			client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
			if err != nil {
				t.Fatalf("new client: %v", err)
			}
			cs := registerAllSession(t, t.Context(), client, false)

			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil {
				t.Fatalf("CallTool returned a protocol error: %v", err)
			}
			if text := textOf(t, res); res.IsError || text != tc.text {
				t.Errorf("IsError = %v, result = %q, want %q", res.IsError, text, tc.text)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(cancelled, tc.want) {
				t.Errorf("cancelled %v, want %v", cancelled, tc.want)
			}
		})
	}
}

// TestDowntimeAndAcknowledgementTools_ClaimOnlyAcceptance pins the request path and
// the success text of the tools that write one downtime or acknowledgement. Centreon
// queues each of these for the monitoring engine and answers at once (EngineService.php
// in Centreon Web 25.10.20 and 26.10.2), so the text must not say that it is done.
func TestDowntimeAndAcknowledgementTools_ClaimOnlyAcceptance(t *testing.T) {
	rec := &opRecorder{}
	fake := httptest.NewServer(rec)
	defer fake.Close()
	client, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	cs := registerAllSession(t, t.Context(), client, false)

	window := map[string]any{"hostID": 5, "comment": "x", "startTime": "2030-01-01T00:00:00Z", "endTime": "2030-01-01T01:00:00Z"}
	comment := map[string]any{"hostID": 5, "comment": "x"}
	service := map[string]any{"serviceID": 9}
	withServices := map[string]any{"withServices": true}
	cases := []struct {
		tool  string
		args  map[string]any
		extra map[string]any
		path  string
		text  string // after "Centreon accepted the request to "
	}{
		{"centreon_downtime_cancel", map[string]any{"id": 7}, nil, "/monitoring/downtimes/7", "cancel downtime 7"},
		{"centreon_downtime_host_create", window, nil, "/monitoring/hosts/5/downtimes", "schedule the downtime for host 5 without its services"},
		{"centreon_downtime_host_create", window, withServices, "/monitoring/hosts/5/downtimes", "schedule the downtime for host 5 and its services"},
		{"centreon_downtime_service_create", window, service, "/monitoring/hosts/5/services/9/downtimes", "schedule the downtime for service 9 on host 5"},
		{"centreon_acknowledgement_host_create", comment, nil, "/monitoring/hosts/5/acknowledgements", "acknowledge host 5 without its services"},
		{"centreon_acknowledgement_host_create", comment, withServices, "/monitoring/hosts/5/acknowledgements", "acknowledge host 5 and its services"},
		{"centreon_acknowledgement_service_create", comment, service, "/monitoring/hosts/5/services/9/acknowledgements", "acknowledge service 9 on host 5"},
		{"centreon_acknowledgement_host_cancel", map[string]any{"hostID": 5}, nil, "/monitoring/hosts/5/acknowledgements", "remove the acknowledgement of host 5 itself; those of its services stay in place"},
		{"centreon_acknowledgement_service_cancel", map[string]any{"hostID": 5}, service, "/monitoring/hosts/5/services/9/acknowledgements", "remove the acknowledgement of service 9 on host 5"},
	}
	for _, tc := range cases {
		t.Run(tc.tool+"/"+tc.text, func(t *testing.T) {
			args := maps.Clone(tc.args)
			maps.Copy(args, tc.extra)
			rec.reset()
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: args})
			if err != nil {
				t.Fatalf("CallTool returned a protocol error: %v", err)
			}
			if text, want := textOf(t, res), "Centreon accepted the request to "+tc.text; res.IsError || text != want {
				t.Errorf("IsError = %v, result = %q, want %q", res.IsError, text, want)
			}
			if got := rec.requests(); len(got) != 1 || !strings.HasSuffix(got[0].path, tc.path) {
				t.Errorf("requests = %+v, want one to %s", got, tc.path)
			}
		})
	}
}
