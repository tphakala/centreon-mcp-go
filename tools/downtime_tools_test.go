package tools

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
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
		hostText    = "Cancelled every open downtime of host 5 itself, if there was one; those of its services stay in place"
		serviceText = "Cancelled every open downtime of service 9 on host 5, if there was one"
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
