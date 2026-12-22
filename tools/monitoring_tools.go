package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/ruori/policy"
)

// resourceFilterHelp describes the filters of ResourceFilterInput in the
// descriptions of the resource list and count tools.
const resourceFilterHelp = "search (resource name, like match), hostName (a host and its services, like match), monitoringServer (exact poller name); resourceTypes (host, service, metaservice), statuses (OK, WARNING, CRITICAL, DOWN, ...), statusTypes (hard, soft), states (unhandled_problems, acknowledged, in_downtime, ...; leave it out for any state); hostGroups, serviceGroups, hostCategories, serviceCategories, and either hostSeverities or serviceSeverities, not both (exact name, any of; look the names up with centreon_monitoring_resource_lookup)"

// RegisterMonitoringTools registers all monitoring tools.
func RegisterMonitoringTools(s *policy.Registrar, client *centreon.Client, logger *slog.Logger) {
	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_host_list",
		Description: "Retrieve the real-time monitoring state of all hosts (current status, plugin output, acknowledgement, and downtime flags) as reported by the pollers. Use this for live health across many hosts; for one host by ID use centreon_monitoring_host_get, and for stored host configuration instead of live state use centreon_host_list. Reflects current engine state, not saved config; paginates with page (default 1) and limit (default 30, max 100). Read-only.",
		Annotations: readOnlyTool("List monitoring hosts"),
	}, monitoringHostListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_host_get",
		Description: "Fetch the real-time monitoring state of one host by its numeric monitoring ID, including current status, last check, plugin output, and active problem flags. Use this when you already know the host ID; to browse or page through many hosts use centreon_monitoring_host_list, and for the alternative unified resource view use centreon_monitoring_resource_host_get. Requires id; returns live engine state rather than stored configuration. Read-only.",
		Annotations: readOnlyTool("Get monitoring host"),
	}, monitoringHostGetHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_host_services",
		Description: "List the real-time monitoring state of every service attached to one host, given its hostID. Use this to see all checks on a single host; to list services across all hosts use centreon_monitoring_service_list, and to fetch one specific service use centreon_monitoring_resource_service_get. Requires hostID; paginates with page (default 1) and limit (default 30, max 100) and reflects current engine state, not stored config. Read-only.",
		Annotations: readOnlyTool("List host services"),
	}, monitoringHostServicesHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_host_timeline",
		Description: "Retrieve the chronological event history for one host (state changes, notifications, acknowledgements, downtime, and comments) given its hostID. Use this to investigate what happened over time; for the current point-in-time snapshot instead use centreon_monitoring_host_get. Requires hostID; paginates with page (default 1) and limit (default 30, max 100) over live monitoring events. Read-only.",
		Annotations: readOnlyTool("Get host timeline"),
	}, monitoringHostTimelineHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_host_status_counts",
		Description: "Summarize how many hosts are currently in each monitoring state (up, down, unreachable, pending) as a single aggregate, taking no arguments. Use this for a quick host health total; for the per-host detail behind the numbers use centreon_monitoring_host_list, and for hosts plus services plus servers in one call use centreon_platform_status. Reflects current engine state, not stored configuration. Read-only.",
		Annotations: readOnlyTool("Host status counts"),
	}, monitoringHostStatusCountsHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_service_list",
		Description: "Retrieve the real-time monitoring state of all services across every host (current status, plugin output, acknowledgement, and downtime flags). Use this for live health across many services; to limit to one host's services use centreon_monitoring_host_services, and for stored service configuration instead of live state use centreon_service_list. Paginates with page (default 1) and limit (default 30, max 100) and reflects current engine state, not saved config. Read-only.",
		Annotations: readOnlyTool("List monitoring services"),
	}, monitoringServiceListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_service_status_counts",
		Description: "Summarize how many services are currently in each monitoring state (ok, warning, critical, unknown, pending) as a single aggregate, taking no arguments. Use this for a quick service health total; for the host-side equivalent use centreon_monitoring_host_status_counts, and for the per-service detail behind the numbers use centreon_monitoring_service_list. Reflects current engine state, not stored configuration. Read-only.",
		Annotations: readOnlyTool("Service status counts"),
	}, monitoringServiceStatusCountsHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_service_metrics",
		Description: "Retrieve the current performance metric values for one service, given its hostID and serviceID: each metric's name, unit, current value, and warning/critical thresholds. Use this to answer 'what is the current CPU load / disk usage / latency', which the status tools do not report; for the service's event history use centreon_monitoring_service_timeline. Requires hostID and serviceID. A service with no performance data returns an empty list, not an error; a nonexistent host or service id also returns an empty list, since Centreon does not distinguish the two here. Reflects current engine state, not stored configuration. Read-only.",
		Annotations: readOnlyTool("Get service metrics"),
	}, monitoringServiceMetricsHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_service_timeline",
		Description: "Retrieve the chronological event history for one service (state changes, notifications, acknowledgements, downtime, and comments), given its hostID and serviceID. This is the service-scoped mirror of centreon_monitoring_host_timeline; use it to investigate a single flapping or failing service without filtering the host-wide timeline. Requires hostID and serviceID; paginates with page (default 1) and limit (default 30, max 100) over live monitoring events. Read-only.",
		Annotations: readOnlyTool("Get service timeline"),
	}, monitoringServiceTimelineHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_resource_list",
		Description: "List hosts and services together in Centreon's unified resource view, each with its real-time monitoring status. Use this when you want hosts and services in one combined stream; for only hosts use centreon_monitoring_host_list and for only services use centreon_monitoring_service_list. Optional filters: " + resourceFilterHelp + "; plus sortBy (name, status, last_status_change) with sortOrder (ASC or DESC). Multiple values in one filter match any of them, and the filters then apply together. When is_approximate is true in meta, more resources match than total says, and later pages still return them; use centreon_monitoring_resource_count for the exact number. Paginates with page (default 1) and limit (default 30, max 100) and reflects current engine state, not stored configuration. Read-only.",
		Annotations: readOnlyTool("List monitoring resources"),
	}, monitoringResourceListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_resource_count",
		Description: "Count the hosts, services, and metaservices that match a set of filters and return the exact number, without the resources themselves. Use this when only the number matters, or when centreon_monitoring_resource_list reports is_approximate as true in its meta, which means its total is too low; to see the resources use that list, and for totals per status without filters use centreon_monitoring_host_status_counts and centreon_monitoring_service_status_counts. Takes the same optional filters as the list: " + resourceFilterHelp + ". Multiple values in one filter match any of them, and the filters then apply together; with no filter it counts every resource. A count with search or hostName can take several seconds on a large platform. Reflects current engine state, not stored configuration. Read-only.",
		Annotations: readOnlyTool("Count monitoring resources"),
	}, monitoringResourceCountHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_resource_lookup",
		Description: "Look up the exact names that the group, category, and severity filters of centreon_monitoring_resource_list and centreon_monitoring_resource_count take, limited to those a monitored resource uses. Set filter to the input you want names for (hostGroups, serviceGroups, hostCategories, serviceCategories, hostSeverities, or serviceSeverities) and pass a returned name to that same input; set it to serviceNames for the distinct names of the monitored services, which go into the search input, where a name also matches every longer name that contains it. For the stored configuration of these objects, unused ones included, use centreon_host_group_list, centreon_service_group_list, centreon_host_category_list, centreon_service_category_list, centreon_host_severity_list, or centreon_service_severity_list; saved user filters are a different thing, see centreon_user_filter_list. Centreon leaves out a severity that has no icon. Supports name search and pagination (page 1, limit 30, max 100). Read-only.",
		Annotations: readOnlyTool("Look up resource filter names"),
	}, monitoringResourceLookupHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_resource_host_get",
		Description: "Fetch one host's real-time monitoring status through Centreon's unified resource API, given its numeric id. Use this for the resource-view representation of a host; for the host-endpoint representation of the same live state use centreon_monitoring_host_get. Requires id; returns live engine state rather than stored configuration. Read-only.",
		Annotations: readOnlyTool("Get resource host"),
	}, monitoringResourceHostGetHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_monitoring_resource_service_get",
		Description: "Fetch one service's real-time monitoring status through Centreon's unified resource API, given both its hostID and serviceID. This is the only tool that returns a single monitoring service by ID; to list services instead use centreon_monitoring_service_list or, scoped to one host, centreon_monitoring_host_services. Requires hostID and serviceID; returns live engine state rather than stored configuration. Read-only.",
		Annotations: readOnlyTool("Get resource service"),
	}, monitoringResourceServiceGetHandler(client, logger))
}

func monitoringHostListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in MonitoringListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in MonitoringListInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_host_list", "page", in.Page, "limit", in.Limit)
		opts := buildMonitoringListOptions(in)
		resp, err := client.MonitoringHosts.List(ctx, opts...)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_monitoring_host_list", "error", reason)
			res, anyVal := errorResult("failed: centreon_monitoring_host_list: %s", reason)
			return res, anyVal, nil
		}
		logger.Debug("centreon_monitoring_host_list completed", "results", len(resp.Result), "total", resp.Meta.Total)
		res, anyVal := listResult(resp)
		return res, anyVal, nil
	}
}

func monitoringHostGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_host_get", "id", in.ID)
		host, err := client.MonitoringHosts.Get(ctx, in.ID)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_monitoring_host_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get monitoring host %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(host)
		return res, anyVal, nil
	}
}

func monitoringHostServicesHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in MonitoringHostIDListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in MonitoringHostIDListInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_host_services", "hostID", in.HostID, "page", in.Page, "limit", in.Limit)
		listIn := MonitoringListInput{Page: in.Page, Limit: in.Limit}
		opts := buildMonitoringListOptions(listIn)
		resp, err := client.MonitoringHosts.Services(ctx, in.HostID, opts...)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_monitoring_host_services", "error", reason, "hostID", in.HostID)
			res, anyVal := errorResult("failed to list services for host %d: %s", in.HostID, reason)
			return res, anyVal, nil
		}
		res, anyVal := listResult(resp)
		return res, anyVal, nil
	}
}

func monitoringHostTimelineHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in MonitoringHostIDListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in MonitoringHostIDListInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_host_timeline", "hostID", in.HostID, "page", in.Page, "limit", in.Limit)
		listIn := MonitoringListInput{Page: in.Page, Limit: in.Limit}
		opts := buildMonitoringListOptions(listIn)
		resp, err := client.MonitoringHosts.Timeline(ctx, in.HostID, opts...)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_monitoring_host_timeline", "error", reason, "hostID", in.HostID)
			res, anyVal := errorResult("failed to get timeline for host %d: %s", in.HostID, reason)
			return res, anyVal, nil
		}
		res, anyVal := listResult(resp)
		return res, anyVal, nil
	}
}

func monitoringHostStatusCountsHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_host_status_counts")
		counts, err := client.MonitoringHosts.StatusCounts(ctx)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_monitoring_host_status_counts", "error", reason)
			res, anyVal := errorResult("failed to get host status counts: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(counts)
		return res, anyVal, nil
	}
}

func monitoringServiceListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in MonitoringListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in MonitoringListInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_service_list", "page", in.Page, "limit", in.Limit)
		opts := buildMonitoringListOptions(in)
		resp, err := client.MonitoringServices.List(ctx, opts...)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_monitoring_service_list", "error", reason)
			res, anyVal := errorResult("failed: centreon_monitoring_service_list: %s", reason)
			return res, anyVal, nil
		}
		logger.Debug("centreon_monitoring_service_list completed", "results", len(resp.Result), "total", resp.Meta.Total)
		res, anyVal := listResult(resp)
		return res, anyVal, nil
	}
}

func monitoringServiceStatusCountsHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_service_status_counts")
		counts, err := client.MonitoringServices.StatusCounts(ctx)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_monitoring_service_status_counts", "error", reason)
			res, anyVal := errorResult("failed to get service status counts: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(counts)
		return res, anyVal, nil
	}
}

func monitoringServiceMetricsHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in HostServiceInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in HostServiceInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_service_metrics", "hostID", in.HostID, "serviceID", in.ServiceID)
		metrics, err := client.MonitoringServices.Metrics(ctx, in.HostID, in.ServiceID)
		if err != nil {
			reason := versionSensitiveReason(err)
			logger.Error("failed: centreon_monitoring_service_metrics", "error", reason, "hostID", in.HostID, "serviceID", in.ServiceID)
			res, anyVal := errorResult("failed to get metrics for service (host=%d, service=%d): %s", in.HostID, in.ServiceID, reason)
			return res, anyVal, nil
		}
		// The client returns a nil slice for a service with no performance data;
		// emit an empty JSON array rather than null so the model sees a list.
		if metrics == nil {
			metrics = []centreon.Metric{}
		}
		res, anyVal := jsonResult(metrics)
		return res, anyVal, nil
	}
}

func monitoringServiceTimelineHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in MonitoringHostServiceListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in MonitoringHostServiceListInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_service_timeline", "hostID", in.HostID, "serviceID", in.ServiceID, "page", in.Page, "limit", in.Limit)
		opts := buildMonitoringListOptions(MonitoringListInput{Page: in.Page, Limit: in.Limit})
		resp, err := client.MonitoringServices.Timeline(ctx, in.HostID, in.ServiceID, opts...)
		if err != nil {
			reason := versionSensitiveReason(err)
			logger.Error("failed: centreon_monitoring_service_timeline", "error", reason, "hostID", in.HostID, "serviceID", in.ServiceID)
			res, anyVal := errorResult("failed to get timeline for service (host=%d, service=%d): %s", in.HostID, in.ServiceID, reason)
			return res, anyVal, nil
		}
		res, anyVal := listResult(resp)
		return res, anyVal, nil
	}
}

// searchFieldName is the Centreon "name" search field, shared by the config-endpoint
// search (buildListOptions) and the monitoring/resources search; sortDirAsc and
// sortDirDesc are the accepted sort directions.
const (
	searchFieldName = "name"
	sortDirAsc      = "ASC"
	sortDirDesc     = "DESC"
)

// resourceSortFields maps user-facing sort keys to the Centreon monitoring/resources
// sort fields. "status" sorts by severity. Field names verified against centreon-web
// DbReadResourceRepository.php; NOT measured against a live instance.
var resourceSortFields = map[string]string{
	searchFieldName:      searchFieldName,
	"status":             "status_severity_code",
	"last_status_change": "last_status_change",
}

// ResourceFilterInput holds the filters shared by
// centreon_monitoring_resource_list and centreon_monitoring_resource_count. It is
// embedded, so both tools take the same inputs with the same descriptions. The
// array filters map to the structured query parameters of the resources endpoint,
// which combines multiple values within one filter as OR and different filters as
// AND (per its documented behavior; not verified against a live instance here).
// The two severity filters are the exception, see buildResourceFilterOptions.
type ResourceFilterInput struct {
	Search           string `json:"search,omitempty"           jsonschema:"Filter by resource name (like match on host and service names)"`
	HostName         string `json:"hostName,omitempty"         jsonschema:"Filter by host name (like match); matches the host and every service on it"`
	MonitoringServer string `json:"monitoringServer,omitempty" jsonschema:"Filter by monitoring server (poller) name (exact match)"`

	ResourceTypes     []string `json:"resourceTypes,omitempty"     jsonschema:"Filter by resource type: host, service, metaservice, or a type that a Centreon module adds, such as anomaly-detection"`
	Statuses          []string `json:"statuses,omitempty"          jsonschema:"Filter by status (uppercase). Allowed: OK, UP, WARNING, DOWN, CRITICAL, UNREACHABLE, UNKNOWN, PENDING"`
	StatusTypes       []string `json:"statusTypes,omitempty"       jsonschema:"Filter by status type. Allowed: hard, soft"`
	States            []string `json:"states,omitempty"            jsonschema:"Filter by state. Allowed: unhandled_problems, resources_problems, in_downtime, acknowledged, in_flapping. Omit for resources in any state"`
	HostGroups        []string `json:"hostGroups,omitempty"        jsonschema:"Filter by host group name (exact match, any of)"`
	ServiceGroups     []string `json:"serviceGroups,omitempty"     jsonschema:"Filter by service group name (exact match, any of)"`
	HostCategories    []string `json:"hostCategories,omitempty"    jsonschema:"Filter by host category name (exact match, any of)"`
	ServiceCategories []string `json:"serviceCategories,omitempty" jsonschema:"Filter by service category name (exact match, any of)"`
	HostSeverities    []string `json:"hostSeverities,omitempty"    jsonschema:"Filter by host severity name (exact match, any of); matches the host and every service on it. Cannot be combined with serviceSeverities"`
	ServiceSeverities []string `json:"serviceSeverities,omitempty" jsonschema:"Filter by service severity name (exact match, any of). Cannot be combined with hostSeverities"`
}

// MonitoringResourceListInput is the input for centreon_monitoring_resource_list.
// The unified resources endpoint honors search and sort_by, so this tool exposes
// filters and sorting, unlike the other monitoring list tools.
type MonitoringResourceListInput struct {
	Page  int `json:"page,omitempty"  jsonschema:"Page number (default 1)"`
	Limit int `json:"limit,omitempty" jsonschema:"Results per page (default 30, max 100)"`

	ResourceFilterInput

	SortBy    string `json:"sortBy,omitempty"    jsonschema:"Sort field: name, status, or last_status_change (status sorts by severity)"`
	SortOrder string `json:"sortOrder,omitempty" jsonschema:"Sort direction: ASC (default) or DESC; requires sortBy"`
}

// The values Centreon accepts for the enumerated resource filters. Any other value
// is answered with HTTP 500, "all" for states included
// (FindResourcesRequestValidator.php:87-111 in Centreon Web 25.10.20 and 26.10.2).
// The match is case-sensitive. resourceTypes has no list here, because a Centreon
// module can add a type (:159-164 there).
var (
	resourceStatuses    = []string{"OK", "UP", "WARNING", "DOWN", "CRITICAL", "UNREACHABLE", "UNKNOWN", "PENDING"}
	resourceStatusTypes = []string{"hard", "soft"}
	resourceStates      = []string{"unhandled_problems", "resources_problems", "in_downtime", "acknowledged", "in_flapping"}
)

// buildMonitoringResourceListOptions converts a MonitoringResourceListInput into
// centreon.ListOption values for the unified monitoring/resources endpoint. It
// returns an error for an invalid filter value, sort field or direction so the
// handler can reject the request before calling the API.
func buildMonitoringResourceListOptions(in *MonitoringResourceListInput) ([]centreon.ListOption, error) {
	filters, err := buildResourceFilterOptions(&in.ResourceFilterInput)
	if err != nil {
		return nil, err
	}
	return appendResourceSort(append(pagingOptions(in.Page, in.Limit), filters...), in.SortBy, in.SortOrder)
}

// buildResourceFilterOptions converts the filters into centreon.ListOption values,
// for the list and the count alike. Blank entries are dropped, and a filter with
// no surviving value emits no query parameter. A value outside an enumerated
// filter is refused here, so the caller learns which values are allowed instead of
// getting Centreon's HTTP 500.
func buildResourceFilterOptions(in *ResourceFilterInput) ([]centreon.ListOption, error) {
	// Centreon puts both severity filters into one condition: any of the names, on
	// either type, on the resource or its host (DbReadResourceRepository.php:1568-1690
	// in Centreon Web 25.10.20 and 26.10.2). Together they would match more than
	// either one alone instead of less.
	if nonEmptyTrimmed(in.HostSeverities) != nil && nonEmptyTrimmed(in.ServiceSeverities) != nil {
		return nil, errors.New("hostSeverities and serviceSeverities cannot be combined: Centreon would return the resources that match either one")
	}
	var opts []centreon.ListOption
	if f := buildResourceSearchFilter(in); f != nil {
		opts = append(opts, centreon.WithSearch(f))
	}
	for _, f := range []struct {
		name    string
		values  []string
		allowed []string // nil when the values are not checked here
		option  func(...string) centreon.ListOption
	}{
		// Not a search condition: Centreon maps monitoring_server_name to a column
		// alias that SQL cannot filter on (DbReadResourceRepository.php:118, :203 and
		// :1888-1910 in Centreon Web 25.10.20 and 26.10.2).
		{"monitoringServer", []string{in.MonitoringServer}, nil, centreon.WithMonitoringServerNames},
		{"resourceTypes", in.ResourceTypes, nil, centreon.WithResourceTypes},
		{"statuses", in.Statuses, resourceStatuses, centreon.WithStatuses},
		{"statusTypes", in.StatusTypes, resourceStatusTypes, centreon.WithStatusTypes},
		{"states", in.States, resourceStates, centreon.WithStates},
		{"hostGroups", in.HostGroups, nil, centreon.WithHostGroupNames},
		{"serviceGroups", in.ServiceGroups, nil, centreon.WithServiceGroupNames},
		{"hostCategories", in.HostCategories, nil, centreon.WithHostCategoryNames},
		{"serviceCategories", in.ServiceCategories, nil, centreon.WithServiceCategoryNames},
		{"hostSeverities", in.HostSeverities, nil, centreon.WithHostSeverityNames},
		{"serviceSeverities", in.ServiceSeverities, nil, centreon.WithServiceSeverityNames},
	} {
		values := nonEmptyTrimmed(f.values)
		if values == nil {
			continue
		}
		if f.allowed != nil {
			if err := checkFilterValues(f.name, values, f.allowed); err != nil {
				return nil, err
			}
		}
		opts = append(opts, f.option(values...))
	}
	return opts, nil
}

// checkFilterValues refuses the first value that is not in allowed.
func checkFilterValues(name string, values, allowed []string) error {
	for _, v := range values {
		if !slices.Contains(allowed, v) {
			return fmt.Errorf("invalid %s value %q: must be one of %s (omit %s to match any)", name, v, strings.Join(allowed, ", "), name)
		}
	}
	return nil
}

// nonEmptyTrimmed returns the space-trimmed, non-blank entries of vals in order,
// or nil when nothing survives, so a filter of only blank values emits no param.
func nonEmptyTrimmed(vals []string) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// versionSensitiveReason is redact.Reason, except a Centreon 404 is rendered as a
// hint that the resource may be missing or the endpoint may not exist on the
// connected Centreon version. A routing 404 the client has classified as an
// absent route (IsRouteNotFound) gets the precise "API route not present"
// wording; any other 404 keeps the ambiguous wording, because a resource-404 and
// an older-Centreon-404 are indistinguishable without that route signal. It suits
// tools whose endpoint may be absent on an older Centreon; like redact.Reason it
// emits only fixed strings and the status classification (IsRouteNotFound returns
// only a bool after the client vets the response body), never a credential-bearing
// message from the error.
func versionSensitiveReason(err error) string {
	if centreon.IsRouteNotFound(err) {
		return "unsupported on this Centreon version (API route not present)"
	}
	if isNotFoundStatus(err) {
		return "not found, or unsupported on this Centreon version"
	}
	return redact.Reason(err)
}

// buildResourceSearchFilter combines the optional name and host filters in a fixed
// order for deterministic output. It returns nil when no filter is set.
func buildResourceSearchFilter(in *ResourceFilterInput) centreon.Filter {
	var filters []centreon.Filter
	if s := strings.TrimSpace(in.Search); s != "" {
		filters = append(filters, centreon.Lk(searchFieldName, wrapLikePattern(s)))
	}
	if s := strings.TrimSpace(in.HostName); s != "" {
		filters = append(filters, centreon.Lk("h.name", wrapLikePattern(s)))
	}
	switch len(filters) {
	case 0:
		return nil
	case 1:
		return filters[0]
	default:
		return centreon.And(filters...)
	}
}

// appendResourceSort appends a WithSort option for the given sort field and
// direction. It leaves opts unchanged when sortBy is empty, and errors on an
// unknown field, an invalid direction, or a direction supplied without a field.
func appendResourceSort(opts []centreon.ListOption, sortBy, sortOrder string) ([]centreon.ListOption, error) {
	sortBy = strings.TrimSpace(sortBy)
	sortOrder = strings.TrimSpace(sortOrder)
	if sortBy == "" {
		if sortOrder != "" {
			return nil, fmt.Errorf("sortOrder %q requires sortBy", sortOrder)
		}
		return opts, nil
	}
	field, ok := resourceSortFields[strings.ToLower(sortBy)]
	if !ok {
		return nil, fmt.Errorf("unknown sortBy %q (want name, status, or last_status_change)", sortBy)
	}
	dir := sortDirAsc
	if sortOrder != "" {
		dir = strings.ToUpper(sortOrder)
		if dir != sortDirAsc && dir != sortDirDesc {
			return nil, fmt.Errorf("invalid sortOrder %q (want ASC or DESC)", sortOrder)
		}
	}
	return append(opts, centreon.WithSort(map[string]string{field: dir})), nil
}

func monitoringResourceListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in MonitoringResourceListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in MonitoringResourceListInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_resource_list", "page", in.Page, "limit", in.Limit, "search", in.Search, "hostName", in.HostName, "monitoringServer", in.MonitoringServer, "sortBy", in.SortBy, "sortOrder", in.SortOrder)
		opts, err := buildMonitoringResourceListOptions(&in)
		if err != nil {
			logger.Error("failed: centreon_monitoring_resource_list", "error", err)
			res, anyVal := errorResult("centreon_monitoring_resource_list: invalid input: %v", err)
			return res, anyVal, nil
		}
		resp, err := client.Monitoring.List(ctx, opts...)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_monitoring_resource_list", "error", reason)
			res, anyVal := errorResult("failed: centreon_monitoring_resource_list: %s", reason)
			return res, anyVal, nil
		}
		logger.Debug("centreon_monitoring_resource_list completed", "results", len(resp.Result), "total", resp.Meta.Total)
		res, anyVal := listResult(resp)
		return res, anyVal, nil
	}
}

// resourceCount is the result of centreon_monitoring_resource_count.
type resourceCount struct {
	Count int `json:"count"`
}

func monitoringResourceCountHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ResourceFilterInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ResourceFilterInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_resource_count", "search", in.Search, "hostName", in.HostName, "monitoringServer", in.MonitoringServer)
		opts, err := buildResourceFilterOptions(&in)
		if err != nil {
			logger.Error("failed: centreon_monitoring_resource_count", "error", err)
			res, anyVal := errorResult("centreon_monitoring_resource_count: invalid input: %v", err)
			return res, anyVal, nil
		}
		count, err := client.Monitoring.Count(ctx, opts...)
		if err != nil {
			reason := versionSensitiveReason(err)
			logger.Error("failed: centreon_monitoring_resource_count", "error", reason)
			res, anyVal := errorResult("failed: centreon_monitoring_resource_count: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(resourceCount{Count: count})
		return res, anyVal, nil
	}
}

// ResourceLookupInput is the input for centreon_monitoring_resource_lookup.
type ResourceLookupInput struct {
	Filter string `json:"filter"           jsonschema:"Which names to look up: hostGroups, serviceGroups, hostCategories, serviceCategories, hostSeverities, serviceSeverities, or serviceNames"`
	Page   int    `json:"page,omitempty"   jsonschema:"Page number (default 1)"`
	Limit  int    `json:"limit,omitempty"  jsonschema:"Results per page (default 30, max 100)"`
	Search string `json:"search,omitempty" jsonschema:"Filter by name (like match)"`
}

// resourceLookup is one lookup list of centreon_monitoring_resource_lookup. filter
// is the value that selects it: the JSON name of the ResourceFilterInput field
// that takes the names, or serviceNames.
type resourceLookup struct {
	filter string
	list   func(ctx context.Context, logger *slog.Logger, in ListInput) (*mcp.CallToolResult, any, error)
}

// newResourceLookup binds one lookup list of the client. Every list takes a search
// on name (centreon-go-client v2.7.0 monitoring_lookups.go:56-60).
func newResourceLookup[T any](filter string, svc *centreon.MonitoringLookupService[T]) resourceLookup {
	return resourceLookup{filter, func(ctx context.Context, logger *slog.Logger, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_monitoring_resource_lookup", in, svc.List)
	}}
}

func monitoringResourceLookupHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ResourceLookupInput) (*mcp.CallToolResult, any, error) {
	lookups := []resourceLookup{
		newResourceLookup("hostGroups", client.MonitoringHostGroups),
		newResourceLookup("serviceGroups", client.MonitoringServiceGroups),
		newResourceLookup("hostCategories", client.MonitoringHostCategories),
		newResourceLookup("serviceCategories", client.MonitoringServiceCategories),
		newResourceLookup("hostSeverities", client.MonitoringHostSeverities),
		newResourceLookup("serviceSeverities", client.MonitoringServiceSeverities),
		newResourceLookup("serviceNames", client.MonitoringServiceNames),
	}
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ResourceLookupInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_resource_lookup", "filter", in.Filter)
		allowed := make([]string, 0, len(lookups))
		for _, l := range lookups {
			if l.filter == in.Filter {
				return l.list(ctx, logger, ListInput{Page: in.Page, Limit: in.Limit, Search: in.Search})
			}
			allowed = append(allowed, l.filter)
		}
		res, anyVal := errorResult("invalid filter %q: must be one of %s", in.Filter, strings.Join(allowed, ", "))
		return res, anyVal, nil
	}
}

func monitoringResourceHostGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_resource_host_get", "id", in.ID)
		host, err := client.Monitoring.GetHost(ctx, in.ID)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_monitoring_resource_host_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get monitoring resource host %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(host)
		return res, anyVal, nil
	}
}

func monitoringResourceServiceGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in HostServiceInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in HostServiceInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_monitoring_resource_service_get", "hostID", in.HostID, "serviceID", in.ServiceID)
		svc, err := client.Monitoring.GetService(ctx, in.HostID, in.ServiceID)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_monitoring_resource_service_get", "error", reason, "hostID", in.HostID, "serviceID", in.ServiceID)
			res, anyVal := errorResult("failed to get monitoring resource service (host=%d, service=%d): %s", in.HostID, in.ServiceID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(svc)
		return res, anyVal, nil
	}
}
