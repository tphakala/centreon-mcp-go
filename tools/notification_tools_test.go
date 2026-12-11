package tools

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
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
	// listBodyFn, when set, builds the list body from the requested page and
	// replaces listBody.
	listBodyFn func(page int) string
}

// newPolicyClient starts a fake Centreon and returns a client for it, the
// number of service list requests it saw, and the query (a url.Values) of the
// last list request.
func newPolicyClient(t *testing.T, f policyFake) (client *centreon.Client, listCalls *atomic.Int64, listQuery *atomic.Value) {
	t.Helper()
	listCalls = &atomic.Int64{}
	listQuery = &atomic.Value{}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/notification-policy"):
			w.WriteHeader(f.policyStatus)
			_, _ = w.Write([]byte(f.policyBody))
		case strings.HasSuffix(r.URL.Path, "/configuration/services"):
			listCalls.Add(1)
			listQuery.Store(r.URL.Query())
			body := f.listBody
			if f.listBodyFn != nil {
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				body = f.listBodyFn(page)
			}
			w.WriteHeader(f.listStatus)
			_, _ = w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	c, err := centreon.NewClient(fake.URL, centreon.WithAPIToken("t"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return c, listCalls, listQuery
}

func listBodyOf(items string) string {
	return `{"result":[` + items + `],"meta":{"page":1,"limit":100,"total":1}}`
}

// callServicePolicy runs the service policy handler for host 2, service 7 and
// returns the result with its text.
func callServicePolicy(t *testing.T, client *centreon.Client) (res *mcp.CallToolResult, anyVal any, text string) {
	t.Helper()
	res, anyVal, err := notificationPolicyServiceGetHandler(client, testLogger(t))(t.Context(), &mcp.CallToolRequest{}, HostServiceInput{HostID: 2, ServiceID: 7})
	if err != nil {
		t.Fatalf("handler returned a Go error: %v", err)
	}
	return res, anyVal, textOf(t, res)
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
	client, listCalls, listQuery := newPolicyClient(t, policyFake{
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
	q, _ := listQuery.Load().(url.Values)
	if got := q.Get("search"); got != `{"host.id":{"$eq":2}}` {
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

// pagedListBody serves full pages of services that are not the one under test,
// and puts the deactivated service 7 on page targetPage. The meta total is far
// above any cap, so only the caller stops the walk.
func pagedListBody(targetPage int) func(page int) string {
	return func(page int) string {
		var b strings.Builder
		b.WriteString(`{"result":[`)
		if page == targetPage {
			b.WriteString(`{"id":7,"name":"svc","is_activated":false}`)
		} else {
			for i := range maxPageSize {
				if i > 0 {
					b.WriteString(",")
				}
				b.WriteString(`{"id":` + strconv.Itoa(1000+page*maxPageSize+i) + `,"name":"other","is_activated":true}`)
			}
		}
		b.WriteString(`],"meta":{"page":` + strconv.Itoa(page) + `,"limit":100,"total":100000}}`)
		return b.String()
	}
}

func TestNotificationPolicyServiceGet_ActivationLookupStopsAtPageCap(t *testing.T) {
	// The lookup reads ten pages of 100 services and then gives up; service 7
	// sits on page 11.
	const cappedPages = maxActivationLookupPages
	client, listCalls, _ := newPolicyClient(t, policyFake{
		policyStatus: http.StatusInternalServerError,
		policyBody:   phpTypeErrorBody,
		listStatus:   http.StatusOK,
		listBodyFn:   pagedListBody(cappedPages + 1),
	})

	res, _, text := callServicePolicy(t, client)
	if !res.IsError {
		t.Fatal("want IsError")
	}
	if got := listCalls.Load(); got != cappedPages {
		t.Errorf("list requests = %d, want exactly %d", got, cappedPages)
	}
	checkContains(t, text, []string{"centreon API error (HTTP 500)", "not an outage"}, []string{"deactivated"})
}

func TestNotificationPolicyServiceGet_ActivationLookupStopsOnEmptyPage(t *testing.T) {
	// An empty page ends the lookup even when meta.total claims far more
	// services, so the error path makes one list request, not total/limit.
	client, listCalls, _ := newPolicyClient(t, policyFake{
		policyStatus: http.StatusInternalServerError,
		policyBody:   phpTypeErrorBody,
		listStatus:   http.StatusOK,
		listBodyFn: func(page int) string {
			return `{"result":[],"meta":{"page":` + strconv.Itoa(page) + `,"limit":100,"total":100000}}`
		},
	})

	res, _, text := callServicePolicy(t, client)
	if !res.IsError {
		t.Fatal("want IsError")
	}
	if got := listCalls.Load(); got != 1 {
		t.Errorf("list requests = %d, want 1", got)
	}
	checkContains(t, text, []string{"centreon API error (HTTP 500)", "not an outage"}, []string{"deactivated"})
}

// otherServicesBody returns a list page holding n active services that are not
// service 7, with the given meta limit and total.
func otherServicesBody(n, limit, total int) string {
	var b strings.Builder
	b.WriteString(`{"result":[`)
	for i := range n {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"id":` + strconv.Itoa(1000+i) + `,"name":"other","is_activated":true}`)
	}
	b.WriteString(`],"meta":{"page":1,"limit":` + strconv.Itoa(limit) + `,"total":` + strconv.Itoa(total) + `}}`)
	return b.String()
}

func TestNotificationPolicyServiceGet_ActivationLookupLastPageRules(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		wantCalls int64
	}{
		// Without a total, a page shorter than the page size is the last one.
		{name: "short page without total", body: otherServicesBody(3, 100, 0), wantCalls: 1},
		// Without a reported page size, the requested size decides what is short.
		{name: "short page without limit or total", body: otherServicesBody(3, 0, 0), wantCalls: 1},
		// A full page whose count reaches the total is the last one.
		{name: "full page covering total", body: otherServicesBody(100, 100, 100), wantCalls: 1},
		// The server's page size counts, not the requested one: 50 of 100
		// services read means a second page.
		{name: "server page size below request", body: otherServicesBody(50, 50, 100), wantCalls: 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, listCalls, _ := newPolicyClient(t, policyFake{
				policyStatus: http.StatusInternalServerError,
				policyBody:   phpTypeErrorBody,
				listStatus:   http.StatusOK,
				listBody:     tc.body,
			})

			res, _, text := callServicePolicy(t, client)
			if !res.IsError {
				t.Fatal("want IsError")
			}
			if got := listCalls.Load(); got != tc.wantCalls {
				t.Errorf("list requests = %d, want %d", got, tc.wantCalls)
			}
			checkContains(t, text, []string{"centreon API error (HTTP 500)"}, []string{"deactivated"})
		})
	}
}

func TestNotificationPolicyServiceGet_ActivationLookupFollowsPages(t *testing.T) {
	client, listCalls, listQuery := newPolicyClient(t, policyFake{
		policyStatus: http.StatusInternalServerError,
		policyBody:   phpTypeErrorBody,
		listStatus:   http.StatusOK,
		listBodyFn:   pagedListBody(2),
	})

	res, _, text := callServicePolicy(t, client)
	if !res.IsError {
		t.Fatal("want IsError")
	}
	checkContains(t, text, []string{"the service is deactivated"}, nil)
	if got := listCalls.Load(); got != 2 {
		t.Errorf("list requests = %d, want 2", got)
	}
	q, _ := listQuery.Load().(url.Values)
	if got := q.Get("limit"); got != "100" {
		t.Errorf("list limit = %q, want 100", got)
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
		{"403", http.StatusForbidden, `{"code":403,"message":"Forbidden"}`, true},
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
	text := textOf(t, res)
	checkContains(t, text, []string{"centreon API error (HTTP 500)", "Centreon defects", "not an outage"}, []string{"must be of type array"})
	if got := listCalls.Load(); got != 0 {
		t.Errorf("host policy made %d list requests, want 0", got)
	}
}
