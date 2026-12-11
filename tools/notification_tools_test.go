package tools

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

const phpTypeErrorBody = `{"code":500,"message":"Service::getContactGroups(): Argument #1 ($service) must be of type array, null given"}`

// policyFake describes how the fake Centreon answers the notification policy
// route and the service list route.
type policyFake struct {
	policyStatus int
	policyBody   string
	listStatus   int
	listBody     string
}

// newPolicyClient starts a fake Centreon and returns a client for it, the
// number of service list requests it saw, and the last `search` query value the
// list route received.
func newPolicyClient(t *testing.T, f policyFake) (client *centreon.Client, listCalls *atomic.Int64, listSearch *atomic.Value) {
	t.Helper()
	listCalls = &atomic.Int64{}
	listSearch = &atomic.Value{}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/notification-policy"):
			w.WriteHeader(f.policyStatus)
			_, _ = w.Write([]byte(f.policyBody))
		case strings.HasSuffix(r.URL.Path, "/configuration/services"):
			listCalls.Add(1)
			listSearch.Store(r.URL.Query().Get("search"))
			w.WriteHeader(f.listStatus)
			_, _ = w.Write([]byte(f.listBody))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	c, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return c, listCalls, listSearch
}

func listBodyOf(items string) string {
	return `{"result":[` + items + `],"meta":{"page":1,"limit":100,"total":1}}`
}

func resultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) != 1 {
		t.Fatalf("want 1 content item, got %d", len(res.Content))
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, want *mcp.TextContent", res.Content[0])
	}
	return tc.Text
}

// callServicePolicy runs the service policy handler for host 2, service 7 and
// returns the result with its text.
func callServicePolicy(t *testing.T, client *centreon.Client) (res *mcp.CallToolResult, anyVal any, text string) {
	t.Helper()
	res, anyVal, err := notificationPolicyServiceGetHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, HostServiceInput{HostID: 2, ServiceID: 7})
	if err != nil {
		t.Fatalf("handler returned a Go error: %v", err)
	}
	return res, anyVal, resultText(t, res)
}

func checkContains(t *testing.T, text string, want, notWant []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("text %q does not contain %q", text, w)
		}
	}
	for _, bad := range notWant {
		if strings.Contains(text, bad) {
			t.Errorf("text %q must not contain %q", text, bad)
		}
	}
}

func TestNotificationPolicyServiceGet_DeactivatedServiceReportsDeactivated(t *testing.T) {
	client, listCalls, listSearch := newPolicyClient(t, policyFake{
		policyStatus: http.StatusInternalServerError,
		policyBody:   phpTypeErrorBody,
		listStatus:   http.StatusOK,
		listBody:     listBodyOf(`{"id":7,"name":"svc","is_activated":false}`),
	})

	res, anyVal, text := callServicePolicy(t, client)
	if anyVal != nil {
		t.Errorf("anyVal = %v, want nil", anyVal)
	}
	if !res.IsError {
		t.Fatal("want IsError")
	}
	checkContains(t, text, []string{"the service is deactivated", "(host=2, service=7)"}, []string{"must be of type array"})
	if got := listCalls.Load(); got != 1 {
		t.Errorf("list requests = %d, want 1", got)
	}
	if got, _ := listSearch.Load().(string); got != `{"host.id":{"$eq":2}}` {
		t.Errorf("list search = %q, want the host.id equality filter", got)
	}
}

func TestNotificationPolicyServiceGet_500WithoutConfirmedDeactivationKeepsGenericReason(t *testing.T) {
	tests := []struct {
		name       string
		listStatus int
		listBody   string
		notWant    []string
	}{
		{
			name:       "service active",
			listStatus: http.StatusOK,
			listBody:   listBodyOf(`{"id":7,"name":"svc","is_activated":true}`),
		},
		{
			name:       "lookup fails",
			listStatus: http.StatusNotFound,
			listBody:   `{"code":404,"message":"No route found for \"GET /configuration/services\""}`,
			notWant:    []string{"HTTP 404", "No route found"},
		},
		{
			name:       "service not in host list",
			listStatus: http.StatusOK,
			listBody:   listBodyOf(`{"id":8,"name":"other","is_activated":false}`),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, listCalls, _ := newPolicyClient(t, policyFake{
				policyStatus: http.StatusInternalServerError,
				policyBody:   phpTypeErrorBody,
				listStatus:   tc.listStatus,
				listBody:     tc.listBody,
			})

			res, _, text := callServicePolicy(t, client)
			if !res.IsError {
				t.Fatal("want IsError")
			}
			if got := listCalls.Load(); got != 1 {
				t.Errorf("list requests = %d, want 1", got)
			}
			checkContains(t, text,
				[]string{"centreon API error (HTTP 500)", "not an outage"},
				append([]string{"deactivated", "must be of type array"}, tc.notWant...))
		})
	}
}

func TestNotificationPolicyServiceGet_NoFollowUpUnless500(t *testing.T) {
	tests := []struct {
		name         string
		policyStatus int
		policyBody   string
		wantError    bool
	}{
		{"success", http.StatusOK, `{"is_notification_enabled":true,"contacts":[],"contact_groups":[]}`, false},
		{"404", http.StatusNotFound, `{"code":404,"message":"Service not found"}`, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, listCalls, _ := newPolicyClient(t, policyFake{
				policyStatus: tc.policyStatus,
				policyBody:   tc.policyBody,
				listStatus:   http.StatusOK,
				listBody:     listBodyOf(`{"id":7,"name":"svc","is_activated":false}`),
			})

			res, anyVal, text := callServicePolicy(t, client)
			if got := listCalls.Load(); got != 0 {
				t.Errorf("list requests = %d, want 0", got)
			}
			if res.IsError != tc.wantError {
				t.Errorf("IsError = %v, want %v", res.IsError, tc.wantError)
			}
			if anyVal != nil {
				t.Errorf("anyVal = %v, want nil", anyVal)
			}
			if tc.wantError {
				checkContains(t, text, nil, []string{"not an outage"})
			} else {
				checkContains(t, text, []string{UntrustedBegin}, nil)
			}
		})
	}
}

func TestNotificationPolicyHostGet_500AddsDefectHint(t *testing.T) {
	client, listCalls, _ := newPolicyClient(t, policyFake{
		policyStatus: http.StatusInternalServerError,
		policyBody:   phpTypeErrorBody,
		listStatus:   http.StatusOK,
		listBody:     listBodyOf(``),
	})

	res, _, err := notificationPolicyHostGetHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, HostIDInput{HostID: 2})
	if err != nil {
		t.Fatalf("handler returned a Go error: %v", err)
	}
	if !res.IsError {
		t.Fatal("want IsError")
	}
	text := resultText(t, res)
	checkContains(t, text, []string{"centreon API error (HTTP 500)", "Centreon defects", "not an outage"}, []string{"must be of type array"})
	if got := listCalls.Load(); got != 0 {
		t.Errorf("host policy made %d list requests, want 0", got)
	}
}
