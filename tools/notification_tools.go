package tools

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/ruori/policy"
)

// RegisterNotificationTools registers all notification policy tools.
func RegisterNotificationTools(s *policy.Registrar, client *centreon.Client, logger *slog.Logger) {
	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_notification_policy_host_get",
		Description: "Fetch the notification policy of one host identified by its numeric hostID: whether notifications are enabled and which users and contact groups are notified. The recipient lists are the effective ones Centreon resolves on the server after host template inheritance and the platform inheritance mode, so templates have no separate recipient list to look up. Only active users and contact groups are listed, and with a non-admin token only those visible through the caller's ACL groups, so an empty list can be legitimate: notifications are disabled on the host, the recipients are inactive, or none is in the caller's ACL scope. is_notification_enabled reflects the monitoring engine and is false when notifications are disabled on the host or on its poller, and a host not yet deployed to a poller returns HTTP 404. For a service use centreon_notification_policy_service_get; to resolve recipients use centreon_user_list or centreon_contact_group_list. Read-only.",
		Annotations: readOnlyTool("Get host notification policy"),
	}, notificationPolicyHostGetHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_notification_policy_service_get",
		Description: "Fetch the notification policy of one service, identified by both its numeric hostID and serviceID: whether notifications are enabled and which users and contact groups are notified. The recipient lists are the effective ones Centreon resolves on the server after service template inheritance and the platform inheritance mode, and they fall back to the host's recipients when the service uses only host contacts or resolves none of its own. Only active users and contact groups are listed, and with a non-admin token only those visible through the caller's ACL groups, so an empty list can be legitimate: the recipients are inactive, or none is in the caller's ACL scope. is_notification_enabled reflects the monitoring engine and is false when notifications are disabled on the service or on its poller. Centreon cannot return a policy for a deactivated service (is_activated false in centreon_service_list_by_host), so skip those; when the tool can confirm it, its error says the service is deactivated. For the host-level policy use centreon_notification_policy_host_get; to resolve recipients use centreon_user_list or centreon_contact_group_list. Read-only.",
		Annotations: readOnlyTool("Get service notification policy"),
	}, notificationPolicyServiceGetHandler(client, logger))
}

// notificationPolicyServerErrorHint is appended to the classified reason when a
// notification policy read fails with HTTP 500. Centreon raises 500 on these
// endpoints for specific hosts or services because of server-side defects (the
// client documents one at notification_policies.go:17-23 in centreon-go-client
// v2.3.0; a deactivated service is another, found by reading Centreon
// develop 9165df98 and not observed live), so the hint keeps a caller from
// reading it as an outage. It is a fixed string: the Centreon message is never echoed.
const notificationPolicyServerErrorHint = "; Centreon is known to fail with HTTP 500 on this endpoint for specific hosts or services because of Centreon defects, so if other hosts or services succeed this is not an outage"

// deactivatedServicePolicyReason replaces the reason when the policy read failed
// with HTTP 500 and the service list confirms the service is deactivated.
const deactivatedServicePolicyReason = "the service is deactivated, and Centreon fails with HTTP 500 instead of computing a notification policy for a deactivated service (a Centreon defect, not an outage); the policy can be read only while the service is activated"

// notificationPolicyReason classifies a policy read failure. It is redact.Reason
// plus the fixed defect hint for HTTP 500; it never reads the error message.
func notificationPolicyReason(err error) string {
	reason := redact.Reason(err)
	if hasHTTPStatus(err, http.StatusInternalServerError) {
		reason += notificationPolicyServerErrorHint
	}
	return reason
}

// maxActivationLookupPages bounds how many list requests serviceDeactivated
// makes (pages of maxPageSize), whatever each page yields.
const maxActivationLookupPages = 10

// serviceDeactivated reports whether the host's service list positively shows
// the service as deactivated. It returns true only when the lookup succeeds and
// yields the service with is_activated false; a lookup error, a missing service
// or an active service all return false, so the caller keeps the original
// reason. A service beyond the first maxActivationLookupPages pages of the host
// is not found, so it keeps the original reason too. The lookup error is logged
// through redact.Reason and never rendered.
//
// It reads the host's service list rather than Services.Get because the detail
// payload of Centreon SaaS has no is_activated field (so the client decodes it
// as nil for every service), while both list presenters emit it; the list route
// exists from Centreon 23.10 (Centreon develop 9165df98). It pages with
// Services.List rather than Services.All so the request count is bounded even
// when a page comes back empty while meta.total says more remain.
func serviceDeactivated(ctx context.Context, client *centreon.Client, hostID, serviceID int, logger *slog.Logger) bool {
	for page := 1; page <= maxActivationLookupPages; page++ {
		resp, err := client.Services.List(ctx,
			centreon.WithSearch(centreon.Eq("host.id", hostID)),
			centreon.WithLimit(maxPageSize),
			centreon.WithPage(page))
		if err != nil {
			logger.Debug("centreon_notification_policy_service_get: activation lookup failed",
				"error", redact.Reason(err), "hostID", hostID, "serviceID", serviceID)
			return false
		}
		for i := range resp.Result {
			if resp.Result[i].ID == serviceID {
				return !resp.Result[i].IsActivated
			}
		}
		pageSize := resp.Meta.Limit
		if pageSize <= 0 {
			pageSize = maxPageSize
		}
		if lastActivationLookupPage(page, pageSize, resp.Meta.Total, len(resp.Result)) {
			return false
		}
	}
	return false
}

// lastActivationLookupPage reports whether the lookup has seen the host's last
// page, given the page size the server reports: an empty page ends it, a
// positive total ends it once the pages read cover the total, and without a
// total a short page ends it.
func lastActivationLookupPage(page, pageSize, total, count int) bool {
	if count == 0 {
		return true
	}
	if total > 0 {
		return page*pageSize >= total
	}
	return count < pageSize
}

func notificationPolicyHostGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in HostIDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in HostIDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_notification_policy_host_get")
		logger.Debug("centreon_notification_policy_host_get", "hostID", in.HostID)
		np, err := client.NotificationPolicies.GetForHost(ctx, in.HostID)
		if err != nil {
			reason := notificationPolicyReason(err)
			logger.Error("failed: centreon_notification_policy_host_get", "error", reason, "hostID", in.HostID)
			res, anyVal := errorResult("failed to get notification policy for host %d: %s", in.HostID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(np)
		return res, anyVal, nil
	}
}

func notificationPolicyServiceGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in HostServiceInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in HostServiceInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_notification_policy_service_get")
		logger.Debug("centreon_notification_policy_service_get", "hostID", in.HostID, "serviceID", in.ServiceID)
		np, err := client.NotificationPolicies.GetForService(ctx, in.HostID, in.ServiceID)
		if err != nil {
			reason := notificationPolicyReason(err)
			if hasHTTPStatus(err, http.StatusInternalServerError) &&
				serviceDeactivated(ctx, client, in.HostID, in.ServiceID, logger) {
				reason = deactivatedServicePolicyReason
			}
			logger.Error("failed: centreon_notification_policy_service_get", "error", reason, "hostID", in.HostID, "serviceID", in.ServiceID)
			res, anyVal := errorResult("failed to get notification policy for service (host=%d, service=%d): %s", in.HostID, in.ServiceID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(np)
		return res, anyVal, nil
	}
}
