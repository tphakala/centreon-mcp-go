package tools

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/ruori/policy"
)

// RegisterOperationsTools registers all bulk operation tools.
func RegisterOperationsTools(s *policy.Registrar, client *centreon.Client, logger *slog.Logger) {
	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_resource_acknowledge",
		Description: "Acknowledge an active problem on a monitored host, service, or metaservice so Centreon stops repeat notifications while someone investigates, identifying the resource by type (host, service, or metaservice) and id, plus the parent host id for a service, and attaching a required comment. Use this for an ongoing incident; use centreon_resource_downtime to silence a resource during planned maintenance, or centreon_resource_comment to annotate without suppressing notifications. A host is acknowledged alone unless withServices is true, which also acknowledges every service on it and is refused for any other type. Optional flags keep the acknowledgement sticky until recovery, notify contacts, persist the comment, and set whether Centreon checks the resource at once (forceActiveChecks; omit it to keep the Centreon setting). Centreon reports success even when it skips a resource that does not exist or that the user may not acknowledge, or leaves out the services because the user may not act on services, so confirm with centreon_monitoring_resource_list. Clear the acknowledgement later with centreon_resource_acknowledgement_cancel. Writes to Centreon.",
		Annotations: createTool("Acknowledge resource"),
	}, bulkAcknowledgeHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_resource_acknowledgement_cancel",
		Description: "Remove the acknowledgement from a monitored host, service, or metaservice so its problem notifications resume while the problem lasts, identifying the resource by type (host, service, or metaservice) and id, plus the parent host id for a service. Use this to reverse centreon_resource_acknowledge, and for a metaservice, which no other tool can clear; centreon_acknowledgement_host_cancel and centreon_acknowledgement_service_cancel do the same for one host or one service. A host is cleared alone unless withServices is true, which also clears every service on it, including acknowledgements made separately, and is refused for any other type; to keep those, clear the services one by one. Centreon reports success even when there was nothing to remove, the resource does not exist, or the user may not act on it or on services, so confirm with centreon_monitoring_resource_list. Destructive: a removed acknowledgement cannot be restored, only created again. Writes to Centreon.",
		Annotations: deleteTool("Cancel resource acknowledgement"),
	}, bulkAcknowledgementCancelHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_resource_downtime",
		Description: "Schedule a maintenance downtime window on a monitored host, service, or metaservice to suppress its alerts and notifications between an RFC3339 start and end time, identifying the resource by type (host, service, or metaservice) and id, plus the parent host id for a service. Use this for planned maintenance; use centreon_resource_acknowledge to silence an unplanned problem that is already active. A host gets the downtime alone unless withServices is true, which also schedules it on every service of the host and is refused for any other type. Fixed downtime covers the whole window while flexible downtime starts on the first problem and runs for the given duration. Centreon reports success even when it skips a resource the user may not act on, or leaves out the services because the user may not act on services, so confirm with centreon_downtime_list. To cancel it later, search centreon_downtime_list for the comment and cancel the entry by ID with centreon_downtime_cancel; each service included by withServices has an entry of its own. Other downtimes can have the same comment, so check the times and the target first: host_id, for a service also service_id, and for a metaservice a service_id equal to the host_id that centreon_monitoring_resource_list shows for it, which is its internal ID in Centreon and not its id. If the right entries stay unclear, ask the operator. centreon_downtime_host_cancel and centreon_downtime_service_cancel instead cancel every window of one host or one service, and a host cancel leaves those of its services in place. Writes to Centreon.",
		Annotations: createTool("Schedule resource downtime"),
	}, bulkDowntimeHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_resource_check",
		Description: "Force the monitoring engine to run an active check of a host or service right now instead of waiting for its next scheduled check, identifying the resource by type (host, service, or metaservice) and id, plus the parent host id for a service. Use this to refresh state on demand after a suspected recovery; use centreon_resource_submit instead to push an externally computed result rather than triggering the engine's own check. The check runs asynchronously and updates the resource's live status and output once it completes. Centreon reports success even when it skips a resource that does not exist or that the user may not check, so confirm with the last check time in centreon_monitoring_resource_list. Destructive: the new check result replaces the resource's current status and output. Writes to Centreon.",
		Annotations: forceCheckTool("Force resource check"),
	}, bulkCheckHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_resource_submit",
		Description: "Submit a passive check result for a host or service, setting its status (0=OK/UP, 1=WARNING/DOWN, 2=CRITICAL/UNREACHABLE, 3=UNKNOWN) with an output message and optional performance data, identifying the resource by type (host, service, or metaservice) and id, plus the parent host id for a service. Use this to report a result computed outside Centreon; use centreon_resource_check instead to make the engine run its own active check. The submitted status and output immediately replace the resource's live state without the engine re-checking it. Destructive: the submitted result replaces the resource's current status and output. Writes to Centreon.",
		Annotations: updateTool("Submit check result"),
	}, bulkSubmitHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_resource_comment",
		Description: "Attach a free-text comment to a monitored host or service to record context for operators, identifying the resource by type (host, service, or metaservice) and id, plus the parent host id for a service. Use this to annotate a resource without changing its state; use centreon_resource_acknowledge instead when you also want to suppress notifications for an active problem. The comment appears in the resource timeline and does not affect checks or alerting. Centreon reports success even when it cannot find the resource and adds nothing, so confirm a comment on a host or service with centreon_monitoring_host_timeline or centreon_monitoring_service_timeline. Writes to Centreon.",
		Annotations: createTool("Comment on resource"),
	}, bulkCommentHandler(client, logger))
}

// A host is the only resource type with services of its own, and a service the
// only one that needs its host to be found.
const (
	resourceTypeHost    = "host"
	resourceTypeService = "service"
)

// resourceTypes is the set of resource types the Centreon write endpoints
// behind the resource operation tools act on. Evidence: centreon/centreon
// dev-25.10.x at 5923ce6a, where Centreon\Domain\Monitoring\Resource defines
// TYPE_SERVICE, TYPE_HOST and TYPE_META ("metaservice") and each of the
// acknowledge, downtime, check, submit and comment endpoints has a TYPE_META
// branch. The JSON validators for those endpoints only require a string, and
// several endpoints answer 204 for an unknown type, so the tools check it here.
// Centreon compares with ===, so the match is case-sensitive.
var resourceTypes = []string{resourceTypeHost, resourceTypeService, "metaservice"}

// validateResource refuses a resource that Centreon cannot find, before any request
// is made: a type outside resourceTypes, and a service without its host. Centreon
// finds a service by both IDs. Without the host it would answer a comment with
// success and add nothing (CommentService.php:307), and fail for the others without
// naming what is missing (ResourceService.php:42; both in Centreon Web 25.10.20 and
// 26.10.2).
func validateResource(t string, parentID int) error {
	if !slices.Contains(resourceTypes, t) {
		return fmt.Errorf("invalid type %q: must be one of %s", t, strings.Join(resourceTypes, ", "))
	}
	if t == resourceTypeService && parentID == 0 {
		return fmt.Errorf("parentID is required for type %s: the ID of the host it runs on", resourceTypeService)
	}
	return nil
}

// validateResourceScope is validateResource for a tool that takes
// withServices, which it refuses for anything but a host. Centreon ignores the
// flag for the other types (AcknowledgementService.php:358 and :424,
// EngineService.php:215 in Centreon Web 25.10.20 and 26.10.2), so the call would
// report success for less than was asked.
func validateResourceScope(t string, parentID int, withServices bool) error {
	if err := validateResource(t, parentID); err != nil {
		return err
	}
	if withServices && t != resourceTypeHost {
		return fmt.Errorf("withServices applies only to type %s, not %s", resourceTypeHost, t)
	}
	return nil
}

// newResourceRef builds the reference of one resource. See newParentRef for
// parentID.
func newResourceRef(t string, id, parentID int) centreon.ResourceRef {
	return centreon.ResourceRef{Type: t, ID: id, Parent: newParentRef(parentID)}
}

// newParentRef builds the reference to the host of a service. An id of 0 means the
// resource has none.
func newParentRef(id int) *centreon.ParentRef {
	if id == 0 {
		return nil
	}
	return &centreon.ParentRef{ID: id}
}

// servicesNote words the scope that was asked of a host operation for a success
// text, and is empty for the other types. Centreon can apply less: it drops
// withServices without an error for a user who may not act on services
// (AcknowledgementController.php:714 and :773, DowntimeController.php:687 in
// Centreon Web 25.10.20 and 26.10.2).
func servicesNote(t string, withServices bool) string {
	switch {
	case t != resourceTypeHost:
		return ""
	case withServices:
		return " and its services"
	default:
		return " without its services"
	}
}

// BulkAcknowledgeInput is the input for the centreon_resource_acknowledge tool.
type BulkAcknowledgeInput struct {
	Type                string `json:"type"                          jsonschema:"Resource type: host, service, or metaservice"`
	ID                  int    `json:"id"                            jsonschema:"Resource ID"`
	ParentID            int    `json:"parentID,omitempty"            jsonschema:"Parent host ID (required for services)"`
	Comment             string `json:"comment"                       jsonschema:"Acknowledgement comment"`
	IsSticky            bool   `json:"isSticky,omitempty"            jsonschema:"Sticky (stays until recovery)"`
	IsNotifyContacts    bool   `json:"isNotifyContacts,omitempty"    jsonschema:"Notify contacts"`
	IsPersistentComment bool   `json:"isPersistentComment,omitempty" jsonschema:"Persistent comment"`
	WithServices        bool   `json:"withServices,omitempty"        jsonschema:"Also acknowledge every service on the host (default false; only for type host)"`
	ForceActiveChecks   *bool  `json:"forceActiveChecks,omitempty"   jsonschema:"Check the acknowledged resource at once (true) or not (false). Omit to keep the Centreon setting"`
}

// BulkAcknowledgementCancelInput is the input for the
// centreon_resource_acknowledgement_cancel tool.
type BulkAcknowledgementCancelInput struct {
	Type         string `json:"type"                   jsonschema:"Resource type: host, service, or metaservice"`
	ID           int    `json:"id"                     jsonschema:"Resource ID"`
	ParentID     int    `json:"parentID,omitempty"     jsonschema:"Parent host ID (required for services)"`
	WithServices bool   `json:"withServices,omitempty" jsonschema:"Also remove the acknowledgement of every service on the host (default false; only for type host)"`
}

func bulkAcknowledgeHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in BulkAcknowledgeInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in BulkAcknowledgeInput) (*mcp.CallToolResult, any, error) {
		if err := validateResourceScope(in.Type, in.ParentID, in.WithServices); err != nil {
			res, anyVal := errorResult("%v", err)
			return res, anyVal, nil
		}
		logger.Info("centreon_resource_acknowledge", "type", in.Type, "id", in.ID, "withServices", in.WithServices, "comment", in.Comment)
		req := &centreon.AcknowledgeRequest{
			Resources:           []centreon.ResourceRef{newResourceRef(in.Type, in.ID, in.ParentID)},
			Comment:             in.Comment,
			IsSticky:            in.IsSticky,
			IsNotifyContacts:    in.IsNotifyContacts,
			IsPersistentComment: in.IsPersistentComment,
			// Always explicit: without it Centreon applies its monitoring_ack_svc
			// setting, which a stock install has on (centreon-go-client v2.7.0
			// operations.go:33-38).
			WithServices:      &in.WithServices,
			ForceActiveChecks: in.ForceActiveChecks,
		}
		if err := client.Operations.Acknowledge(ctx, req); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_resource_acknowledge", "error", reason)
			res, anyVal := errorResult("failed to acknowledge: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_resource_acknowledge", "Centreon accepted the request to acknowledge %s %d%s", in.Type, in.ID, servicesNote(in.Type, in.WithServices))
		return res, anyVal, nil
	}
}

func bulkAcknowledgementCancelHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in BulkAcknowledgementCancelInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in BulkAcknowledgementCancelInput) (*mcp.CallToolResult, any, error) {
		if err := validateResourceScope(in.Type, in.ParentID, in.WithServices); err != nil {
			res, anyVal := errorResult("%v", err)
			return res, anyVal, nil
		}
		logger.Info("centreon_resource_acknowledgement_cancel", "type", in.Type, "id", in.ID, "withServices", in.WithServices)
		req := &centreon.DisacknowledgeRequest{
			Resources:    []centreon.ResourceRef{newResourceRef(in.Type, in.ID, in.ParentID)},
			WithServices: in.WithServices,
		}
		if err := client.Operations.Disacknowledge(ctx, req); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_resource_acknowledgement_cancel", "error", reason)
			res, anyVal := errorResult("failed to cancel acknowledgement: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_resource_acknowledgement_cancel", "Centreon accepted the request to remove any acknowledgement of %s %d%s", in.Type, in.ID, servicesNote(in.Type, in.WithServices))
		return res, anyVal, nil
	}
}

// BulkDowntimeInput is the input for the centreon_resource_downtime tool.
type BulkDowntimeInput struct {
	Type      string `json:"type"                jsonschema:"Resource type: host, service, or metaservice"`
	ID        int    `json:"id"                  jsonschema:"Resource ID"`
	ParentID  int    `json:"parentID,omitempty"  jsonschema:"Parent host ID (required for services)"`
	Comment   string `json:"comment"             jsonschema:"Downtime comment"`
	StartTime string `json:"startTime"           jsonschema:"Downtime start time (RFC3339 format, e.g. 2006-01-02T15:04:05Z)"`
	EndTime   string `json:"endTime"             jsonschema:"Downtime end time (RFC3339 format, e.g. 2006-01-02T15:04:05Z)"`
	IsFixed   bool   `json:"isFixed,omitempty"   jsonschema:"Fixed downtime (true) or flexible (false)"`
	Duration  int    `json:"duration,omitempty"  jsonschema:"Duration in seconds (for flexible downtime)"`

	WithServices bool `json:"withServices,omitempty" jsonschema:"Also schedule the downtime on every service of the host (default false; only for type host)"`
}

func bulkDowntimeHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in BulkDowntimeInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in BulkDowntimeInput) (*mcp.CallToolResult, any, error) {
		if err := validateResourceScope(in.Type, in.ParentID, in.WithServices); err != nil {
			res, anyVal := errorResult("%v", err)
			return res, anyVal, nil
		}
		logger.Info("centreon_resource_downtime", "type", in.Type, "id", in.ID, "withServices", in.WithServices, "start", in.StartTime, "end", in.EndTime)
		startTime, err := time.Parse(time.RFC3339, in.StartTime)
		if err != nil {
			res, anyVal := errorResult("invalid startTime %q: must be RFC3339 format: %v", in.StartTime, err)
			return res, anyVal, nil
		}
		endTime, err := time.Parse(time.RFC3339, in.EndTime)
		if err != nil {
			res, anyVal := errorResult("invalid endTime %q: must be RFC3339 format: %v", in.EndTime, err)
			return res, anyVal, nil
		}
		if !endTime.After(startTime) {
			res, anyVal := errorResult("endTime must be after startTime")
			return res, anyVal, nil
		}
		downtimeReq := &centreon.DowntimeRequest{
			Resources: []centreon.ResourceRef{newResourceRef(in.Type, in.ID, in.ParentID)},
			Comment:   in.Comment,
			StartTime: startTime,
			EndTime:   endTime,
			Fixed:     in.IsFixed,
			Duration:  in.Duration,

			WithServices: in.WithServices,
		}
		if err := client.Operations.Downtime(ctx, downtimeReq); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_resource_downtime", "error", reason)
			res, anyVal := errorResult("failed to schedule downtime: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_resource_downtime", "Centreon accepted the request to schedule the downtime for %s %d%s", in.Type, in.ID, servicesNote(in.Type, in.WithServices))
		return res, anyVal, nil
	}
}

// BulkCheckInput is the input for the centreon_resource_check tool.
type BulkCheckInput struct {
	Type     string `json:"type"               jsonschema:"Resource type: host, service, or metaservice"`
	ID       int    `json:"id"                 jsonschema:"Resource ID"`
	ParentID int    `json:"parentID,omitempty" jsonschema:"Parent host ID (required for services)"`
}

func bulkCheckHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in BulkCheckInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in BulkCheckInput) (*mcp.CallToolResult, any, error) {
		if err := validateResource(in.Type, in.ParentID); err != nil {
			res, anyVal := errorResult("%v", err)
			return res, anyVal, nil
		}
		logger.Info("centreon_resource_check", "type", in.Type, "id", in.ID)
		req := &centreon.CheckRequest{
			Resources: []centreon.ResourceRef{newResourceRef(in.Type, in.ID, in.ParentID)},
		}
		if err := client.Operations.Check(ctx, req); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_resource_check", "error", reason)
			res, anyVal := errorResult("failed to force check: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_resource_check", "Centreon accepted the request to check %s %d", in.Type, in.ID)
		return res, anyVal, nil
	}
}

// BulkSubmitInput is the input for the centreon_resource_submit tool.
type BulkSubmitInput struct {
	Type     string `json:"type"               jsonschema:"Resource type: host, service, or metaservice"`
	ID       int    `json:"id"                 jsonschema:"Resource ID"`
	ParentID int    `json:"parentID,omitempty" jsonschema:"Parent host ID (required for services)"`
	Status   int    `json:"status"             jsonschema:"Check result status (0=OK/UP, 1=WARNING/DOWN, 2=CRITICAL/UNREACHABLE, 3=UNKNOWN)"`
	Output   string `json:"output"             jsonschema:"Check output message"`
	PerfData string `json:"perfData,omitempty" jsonschema:"Performance data string"`
}

func bulkSubmitHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in BulkSubmitInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in BulkSubmitInput) (*mcp.CallToolResult, any, error) {
		if err := validateResource(in.Type, in.ParentID); err != nil {
			res, anyVal := errorResult("%v", err)
			return res, anyVal, nil
		}
		logger.Info("centreon_resource_submit", "type", in.Type, "id", in.ID, "status", in.Status)
		req := &centreon.SubmitResultRequest{
			Resources: []centreon.SubmitResource{
				{
					Type:     in.Type,
					ID:       in.ID,
					Parent:   newParentRef(in.ParentID),
					Status:   in.Status,
					Output:   in.Output,
					PerfData: in.PerfData,
				},
			},
		}
		if err := client.Operations.Submit(ctx, req); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_resource_submit", "error", reason)
			res, anyVal := errorResult("failed to submit check result: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_resource_submit", "Submitted check result for %s %d (status=%d)", in.Type, in.ID, in.Status)
		return res, anyVal, nil
	}
}

// BulkCommentInput is the input for the centreon_resource_comment tool.
type BulkCommentInput struct {
	Type     string `json:"type"               jsonschema:"Resource type: host, service, or metaservice"`
	ID       int    `json:"id"                 jsonschema:"Resource ID"`
	ParentID int    `json:"parentID,omitempty" jsonschema:"Parent host ID (required for services)"`
	Comment  string `json:"comment"            jsonschema:"Comment text"`
}

func bulkCommentHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in BulkCommentInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in BulkCommentInput) (*mcp.CallToolResult, any, error) {
		if err := validateResource(in.Type, in.ParentID); err != nil {
			res, anyVal := errorResult("%v", err)
			return res, anyVal, nil
		}
		logger.Info("centreon_resource_comment", "type", in.Type, "id", in.ID, "comment", in.Comment)
		req := &centreon.CommentRequest{
			Resources: []centreon.ResourceRef{newResourceRef(in.Type, in.ID, in.ParentID)},
			Comment:   in.Comment,
		}
		if err := client.Operations.Comment(ctx, req); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_resource_comment", "error", reason)
			res, anyVal := errorResult("failed to add comment: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_resource_comment", "Centreon accepted the comment on %s %d", in.Type, in.ID)
		return res, anyVal, nil
	}
}
