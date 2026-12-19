package tools

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/ruori/policy"
)

// RegisterServiceConfigTools registers all service configuration tools.
func RegisterServiceConfigTools(s *policy.Registrar, client *centreon.Client, logger *slog.Logger) {
	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_service_list",
		Description: "Retrieve stored service configuration records across all hosts, with optional name search and pagination. Use this to inventory configured services; for live runtime status call centreon_monitoring_service_list instead, and to restrict the listing to one host use centreon_service_list_by_host. Returns page 1 with 30 results by default (maximum 100 per page) and reflects saved configuration only. Read-only.",
		Annotations: readOnlyTool("List services"),
	}, serviceListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_service_list_by_host",
		Description: "List the stored service configurations attached to one host, identified by its hostID, with optional name search and pagination. Use this instead of centreon_service_list when you already know the parent host, and to fetch one service's full stored configuration by its id use centreon_service_get. Returns page 1 with 30 results by default (maximum 100 per page) and reflects saved configuration, not live monitoring. Read-only.",
		Annotations: readOnlyTool("List services by host"),
	}, serviceListByHostHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_service_get",
		Description: "Fetch the full stored configuration of one service by its numeric id, including check, notification, and flapping settings plus the custom macros defined directly on the service (macros inherited from service templates are not included unless includeInherited is set, and command macros never are; centreon_service_template_get shows a template's own macros). Set includeInherited to true to add effective_macros, the $_SERVICE*$ macros that apply to the service: each entry has name, value, is_password, description, inherited, and source (the service itself, or the service template that owns the winning definition). Password values are always null, a macro hidden by an earlier one of the same name is omitted, host macros ($_HOST*$, get them with centreon_host_get includeInherited on the service's host_id) and check command macros are not included, and the call costs one extra request for the service plus one per template. It fails when the macros cannot be resolved, for example when a template route is missing or the template chain is too deep; retry without includeInherited then. Use this after finding the id with centreon_service_list or centreon_service_list_by_host; for live runtime status use centreon_monitoring_resource_service_get instead. The per-service detail endpoint exists on Centreon 25.10 and later only, so on an older Centreon the tool reports it as unsupported on this Centreon version. Read-only.",
		Annotations: readOnlyTool("Get service"),
	}, serviceGetHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_service_create",
		Description: "Add a new service configuration to a host, requiring the parent hostID and a service name, and optionally inheriting settings from a service template plus a check command, service groups, categories, and custom macros. Use this to define a service; to change an existing one call centreon_service_update, and to remove one call centreon_service_delete. The service is saved to configuration only and does not begin monitoring until centreon_poller_apply pushes the change to the pollers. Writes to Centreon.",
		Annotations: createTool("Create service"),
	}, serviceCreateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_service_update",
		Description: "Modify selected fields of an existing service configuration identified by its id, such as name, comment, check command, check intervals, active-check mode, or activation, leaving unspecified fields unchanged, and add, change, or remove its custom macros with setMacros and removeMacros. serviceTemplateID moves the service onto another service template (find IDs with centreon_service_template_list); it cannot remove the template. Use this to adjust a service already created with centreon_service_create; to add a new one use that tool and to remove one use centreon_service_delete. This is a partial update saved to configuration only, taking effect after centreon_poller_apply pushes it to the pollers. Macro edits are merged into the macros defined directly on the service, so untouched macros and stored passwords are kept: setMacros matches names case-insensitively and needs a value only for a new macro or a new password, and removeMacros ignores a name that is not a direct macro (it may be inherited from a template). Centreon does not keep a direct macro whose value and password flag equal the inherited one, nor a non-password direct macro with an empty value that the check command defines, and removing a direct macro makes the inherited value, if any, effective. Macro edits first read the service and then write its full macro set, so a concurrent edit made between the read and the write can be overwritten, and they need the per-service detail route, which the other fields do not. Destructive: the values it replaces cannot be restored. Writes to Centreon.",
		Annotations: updateTool("Update service"),
	}, serviceUpdateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_service_delete",
		Description: "Permanently remove a service configuration identified by its id. Use this to delete a service defined with centreon_service_create; to change one without removing it use centreon_service_update instead. The deletion is applied to configuration only and takes effect once centreon_poller_apply pushes it to the pollers. Writes to Centreon.",
		Annotations: deleteTool("Delete service"),
	}, serviceDeleteHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_service_group_list",
		Description: "List stored service group configurations, the named collections that bundle services together, with optional name search and pagination. Use this rather than centreon_service_list, which returns individual services; create a group with centreon_service_group_create and remove one with centreon_service_group_delete. Returns page 1 with 30 results by default (maximum 100 per page) and reflects saved configuration only. Read-only.",
		Annotations: readOnlyTool("List service groups"),
	}, serviceGroupListHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_service_group_create",
		Description: "Define a new service group, a named collection of services, requiring a group name and accepting an optional alias. Use this for grouping rather than centreon_service_create, which defines an individual service; list existing groups with centreon_service_group_list and remove one with centreon_service_group_delete. The group is saved to configuration only and takes effect after centreon_poller_apply pushes it to the pollers. Writes to Centreon.",
		Annotations: createTool("Create service group"),
	}, serviceGroupCreateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_service_group_delete",
		Description: "Remove a service group configuration identified by its id, deleting the grouping without affecting the member services themselves. Use this to undo a group created with centreon_service_group_create; to review existing groups first call centreon_service_group_list. The deletion is saved to configuration only and takes effect once centreon_poller_apply pushes it to the pollers. Destructive: the deleted group cannot be restored. Writes to Centreon.",
		Annotations: deleteTool("Delete service group"),
	}, serviceGroupDeleteHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_service_category_list",
		Description: "List stored service category configurations, the labels used to classify services for filtering and reporting, with optional name search and pagination. Use this rather than centreon_service_group_list, which returns groupings of services; create a category with centreon_service_category_create and remove one with centreon_service_category_delete. Returns page 1 with 30 results by default (maximum 100 per page) and reflects saved configuration only. Read-only.",
		Annotations: readOnlyTool("List service categories"),
	}, serviceCategoryListHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_service_category_create",
		Description: "Define a new service category, a classification label applied to services, requiring a category name and accepting an optional alias. Use this for classification rather than centreon_service_group_create, which builds a collection of services; list existing categories with centreon_service_category_list and remove one with centreon_service_category_delete. The category is saved to configuration only and takes effect after centreon_poller_apply pushes it to the pollers. Writes to Centreon.",
		Annotations: createTool("Create service category"),
	}, serviceCategoryCreateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_service_category_delete",
		Description: "Remove a service category configuration identified by its id, deleting the classification label without affecting the services that carried it. Use this to undo a category created with centreon_service_category_create; to review existing categories first call centreon_service_category_list. The deletion is saved to configuration only and takes effect once centreon_poller_apply pushes it to the pollers. Destructive: the deleted category cannot be restored. Writes to Centreon.",
		Annotations: deleteTool("Delete service category"),
	}, serviceCategoryDeleteHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_service_severity_list",
		Description: "List stored service severity configurations, the prioritization levels that rank how critical a service is, with optional name search and pagination. Use this rather than centreon_service_category_list, which returns classification labels; create a severity with centreon_service_severity_create, change one with centreon_service_severity_update, and remove one with centreon_service_severity_delete. Returns page 1 with 30 results by default (maximum 100 per page) and reflects saved configuration only. Read-only.",
		Annotations: readOnlyTool("List service severities"),
	}, serviceSeverityListHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_service_severity_create",
		Description: "Define a new service severity, a prioritization level for ranking services, requiring a name, a numeric level where a lower number is more severe, and an icon id, with an optional alias. Use this to add a severity; to overwrite an existing one call centreon_service_severity_update, and to remove one call centreon_service_severity_delete. The severity is saved to configuration only and takes effect after centreon_poller_apply pushes it to the pollers. Writes to Centreon.",
		Annotations: createTool("Create service severity"),
	}, serviceSeverityCreateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_service_severity_update",
		Description: "Overwrite an existing service severity identified by its id, replacing its name, numeric level (lower is more severe), icon id, and optional alias as a full update that sets every field, so supply all intended values. Use this to change a severity created with centreon_service_severity_create; to remove one instead call centreon_service_severity_delete. The change is saved to configuration only and takes effect after centreon_poller_apply pushes it to the pollers. Destructive: the values it replaces cannot be restored. Writes to Centreon.",
		Annotations: updateTool("Update service severity"),
	}, serviceSeverityUpdateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_service_severity_delete",
		Description: "Remove a service severity configuration identified by its id, deleting the prioritization level from the platform. Use this to undo a severity created with centreon_service_severity_create; to change one instead call centreon_service_severity_update. The deletion is saved to configuration only and takes effect once centreon_poller_apply pushes it to the pollers. Destructive: the deleted severity cannot be restored. Writes to Centreon.",
		Annotations: deleteTool("Delete service severity"),
	}, serviceSeverityDeleteHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_service_template_list",
		Description: "List stored service template configurations, the reusable presets that new services inherit their settings from, with optional name search and pagination. Use this to find a template id to pass to centreon_service_create, to serviceTemplateID of centreon_service_update, or to centreon_service_template_get, which returns one template's macros and parents; to define, change, or remove a template use centreon_service_template_create, centreon_service_template_update, or centreon_service_template_delete; for actual services rather than their templates use centreon_service_list. Returns page 1 with 30 results by default (maximum 100 per page) and reflects saved configuration only. Read-only.",
		Annotations: readOnlyTool("List service templates"),
	}, serviceTemplateListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_service_template_get",
		Description: "Fetch the stored configuration of a single service template by its numeric id, including the custom macros defined on it (password values are null because Centreon never returns them), its parent service template in service_template_id, and the host templates it is attached to in host_templates. Use this to see what a template contributes to the services that inherit from it; to find template ids use centreon_service_template_list. Requires id and returns configuration only. On a Centreon without the per-template detail route the tool reports it as unsupported on this Centreon version. Templates expose no notification recipients; for the effective recipients use centreon_notification_policy_host_get or centreon_notification_policy_service_get on a host or service. Read-only.",
		Annotations: readOnlyTool("Get service template"),
	}, serviceTemplateGetHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_service_template_create",
		Description: "Define a new service template, a reusable preset that services and other service templates inherit checks, macros, and settings from, with a name and an alias plus an optional check command and arguments, a parent service template (serviceTemplateID), the host templates it is linked to (hostTemplates), service categories, and macros, and return its numeric ID. Use this when rolling out a new template; to change one use centreon_service_template_update, to put existing services on it use serviceTemplateID of centreon_service_update, to create a service from it use centreon_service_create, and to find templates use centreon_service_template_list. Requires name and a non-empty alias. Repeated host template IDs are removed. The template stays configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: createTool("Create service template"),
	}, serviceTemplateCreateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_service_template_update",
		Description: "Modify selected fields of an existing service template such as name, alias, check command and arguments, check period, check intervals, parent service template, linked host templates, or service categories, leaving unspecified fields untouched, and add, change, or remove its custom macros with setMacros and removeMacros. serviceTemplateID replaces the parent service template (find IDs with centreon_service_template_list) and cannot remove it. hostTemplates replaces the host templates it is linked to with the given IDs, an empty list detaches all of them, and repeated IDs are removed. serviceCategories replaces the categories you can see with the given service category IDs. Use this to edit a template created with centreon_service_template_create; to create one use that tool and to remove one use centreon_service_template_delete. Requires id, applies a partial update, and the change stays configuration-only until pushed live with centreon_poller_apply. Macro edits are merged into the macros defined directly on the template, so untouched macros and stored passwords are kept: setMacros matches names case-insensitively and needs a value only for a new macro or a new password, and removeMacros ignores a name that is not a direct macro (it may be inherited from a parent service template). Centreon does not keep a direct macro whose value and password flag equal the inherited one, nor a non-password direct macro with an empty value that the check command defines, and removing a direct macro makes the inherited value, if any, effective. Macro edits first read the template and then write its full macro set, so a concurrent edit made between the read and the write can be overwritten, and they need the per-template detail route, which the other fields do not. Destructive: the values it replaces cannot be restored. Writes to Centreon.",
		Annotations: updateTool("Update service template"),
	}, serviceTemplateUpdateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_service_template_delete",
		Description: "Permanently remove a service template by its numeric ID. Centreon does not refuse the deletion when services or other service templates inherit from it, and it does not move them, so move them first with centreon_service_update or centreon_service_template_update. Centreon answers HTTP 500 instead of refusing cleanly when the template is locked (is_locked in centreon_service_template_get). Use this to retire a template; to inspect it first use centreon_service_template_get. The deletion stays configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: deleteTool("Delete service template"),
	}, serviceTemplateDeleteHandler(client, logger))
}

// CreateServiceInput is the input for the centreon_service_create tool.
type CreateServiceInput struct {
	HostID            int          `json:"hostID"                       jsonschema:"Host ID"`
	Name              string       `json:"name"                         jsonschema:"Service name"`
	CheckCommandID    int          `json:"checkCommandID,omitempty"     jsonschema:"Check command ID"`
	ServiceTemplateID int          `json:"serviceTemplateID,omitempty"  jsonschema:"Service template ID to inherit config from"`
	ServiceGroups     []int        `json:"serviceGroups,omitempty"      jsonschema:"Service group IDs"`
	ServiceCategories []int        `json:"serviceCategories,omitempty"  jsonschema:"Service category IDs"`
	Macros            []MacroInput `json:"macros,omitempty"             jsonschema:"Custom macros"`
}

// ServiceGetInput is the input for the centreon_service_get tool.
type ServiceGetInput struct {
	ID               int  `json:"id"                         jsonschema:"Service ID"`
	IncludeInherited bool `json:"includeInherited,omitempty" jsonschema:"Also return effective_macros: the service's own macros plus those inherited along its service template chain, $_SERVICE*$ macros only. Costs one extra request for the service plus one per template"`
}

// UpdateServiceInput is the input for the centreon_service_update tool.
type UpdateServiceInput struct {
	ID                  int     `json:"id"                              jsonschema:"Service ID"`
	Name                *string `json:"name,omitempty"                  jsonschema:"Service name"`
	CheckCommandID      *int    `json:"checkCommandID,omitempty"        jsonschema:"Check command ID"`
	MaxCheckAttempts    *int    `json:"maxCheckAttempts,omitempty"      jsonschema:"Maximum check attempts"`
	NormalCheckInterval *int    `json:"normalCheckInterval,omitempty"   jsonschema:"Normal check interval, in interval-length units (60 seconds each with Centreon's default interval_length)"`
	RetryCheckInterval  *int    `json:"retryCheckInterval,omitempty"    jsonschema:"Retry check interval, in interval-length units (60 seconds each with Centreon's default interval_length)"`
	ActiveCheckEnabled  *int    `json:"activeCheckEnabled,omitempty"    jsonschema:"Active check toggle (0=default, 1=enabled, 2=disabled)"`
	IsActivated         *bool   `json:"isActivated,omitempty"           jsonschema:"Whether the service is activated"`
	Comment             *string `json:"comment,omitempty"               jsonschema:"Service comment"`
	ServiceTemplateID   *int    `json:"serviceTemplateID,omitempty"     jsonschema:"Service template ID to move the service onto, replacing its current template. Must be positive; detaching a service from its template is not supported. Omit to keep the current template"`

	SetMacros    []SetMacroInput `json:"setMacros,omitempty"    jsonschema:"Macros to add or change on the service. Names match case-insensitively. A value is needed only for a new macro or a new password; omit it to keep what is stored"`
	RemoveMacros []string        `json:"removeMacros,omitempty" jsonschema:"Names of macros defined directly on the service to remove, matched case-insensitively. A name that is not a direct macro is ignored"`
}

// CreateServiceGroupInput is the input for the centreon_service_group_create tool.
type CreateServiceGroupInput struct {
	Name  string `json:"name"            jsonschema:"Service group name"`
	Alias string `json:"alias,omitempty" jsonschema:"Service group alias"`
}

// CreateServiceCategoryInput is the input for the centreon_service_category_create tool.
type CreateServiceCategoryInput struct {
	Name  string `json:"name"            jsonschema:"Service category name"`
	Alias string `json:"alias,omitempty" jsonschema:"Service category alias"`
}

// CreateServiceSeverityInput is the input for the centreon_service_severity_create tool.
type CreateServiceSeverityInput struct {
	Name   string `json:"name"            jsonschema:"Service severity name"`
	Alias  string `json:"alias,omitempty" jsonschema:"Service severity alias"`
	Level  int    `json:"level"           jsonschema:"Severity level (lower = more severe)"`
	IconID int    `json:"iconID"          jsonschema:"Icon ID"`
}

// UpdateServiceSeverityInput is the input for the centreon_service_severity_update tool.
type UpdateServiceSeverityInput struct {
	ID     int    `json:"id"              jsonschema:"Service severity ID"`
	Name   string `json:"name"            jsonschema:"Service severity name"`
	Alias  string `json:"alias,omitempty" jsonschema:"Service severity alias"`
	Level  int    `json:"level"           jsonschema:"Severity level (lower = more severe)"`
	IconID int    `json:"iconID"          jsonschema:"Icon ID"`
}

func serviceListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_service_list", in, client.Services.List)
	}
}

func serviceListByHostHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in HostIDListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in HostIDListInput) (*mcp.CallToolResult, any, error) {
		listIn := ListInput{Page: in.Page, Limit: in.Limit, Search: in.Search}
		return commonListHandler(ctx, logger, "centreon_service_list_by_host", listIn, func(ctx context.Context, opts ...centreon.ListOption) (*centreon.ListResponse[centreon.Service], error) {
			return client.Services.ListByHost(ctx, in.HostID, opts...)
		})
	}
}

// serviceGetHandlerFn backs centreon_service_get. The per-service detail GET
// carries custom macros but exists only on Centreon 25.10 and later; unlike
// hostGetHandlerFn there is no macro-free list fallback (ServiceService has no
// GetByID). On an older Centreon the per-id GET route is unregistered, so the
// call returns a routing 404 that versionSensitiveReason renders with the precise
// "API route not present" hint; a resource 404 (the service is genuinely missing)
// or a proxy that strips the route body falls back to the ambiguous wording.
//
// With includeInherited the handler adds effective_macros through resolve, after
// the detail GET succeeded. A resolve failure is an error with a hint, because
// dropping the flag would hand the caller a result that looks complete.
// getDetail and resolve are injected for testing.
func serviceGetHandlerFn(
	getDetail func(context.Context, int) (*centreon.ServiceDetail, error),
	resolve func(context.Context, int) ([]centreon.EffectiveMacro, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in ServiceGetInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ServiceGetInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_get")
		logger.Debug("centreon_service_get", "id", in.ID, "includeInherited", in.IncludeInherited)
		detail, err := getDetail(ctx, in.ID)
		if err != nil {
			reason := versionSensitiveReason(err)
			logger.Error("failed: centreon_service_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get service %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		if in.IncludeInherited {
			return serviceGetWithInherited(ctx, logger, resolve, in.ID, detail)
		}
		res, anyVal := jsonResult(detail)
		return res, anyVal, nil
	}
}

// serviceDetailWithEffective is the centreon_service_get output with
// includeInherited: the unchanged ServiceDetail keys (the embedded pointer
// flattens) plus effective_macros.
type serviceDetailWithEffective struct {
	*centreon.ServiceDetail
	EffectiveMacros []centreon.EffectiveMacro `json:"effective_macros"`
}

// serviceGetWithInherited resolves the effective macros for a service whose
// detail was read, and returns the detail with effective_macros added. A resolve
// failure is an error, classified with versionSensitiveReason because the
// service template detail route can be absent on an older Centreon.
func serviceGetWithInherited(
	ctx context.Context,
	logger *slog.Logger,
	resolve func(context.Context, int) ([]centreon.EffectiveMacro, error),
	id int,
	detail *centreon.ServiceDetail,
) (*mcp.CallToolResult, any, error) {
	eff, err := resolve(ctx, id)
	if err != nil {
		reason := versionSensitiveReason(err)
		logger.Error("failed: centreon_service_get", "error", reason, "id", id)
		res, anyVal := errorResult("failed to resolve inherited macros for service %d: %s; retry without includeInherited", id, reason)
		return res, anyVal, nil
	}
	if eff == nil {
		eff = []centreon.EffectiveMacro{}
	}
	res, anyVal := jsonResult(serviceDetailWithEffective{ServiceDetail: detail, EffectiveMacros: eff})
	return res, anyVal, nil
}

func serviceGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ServiceGetInput) (*mcp.CallToolResult, any, error) {
	return serviceGetHandlerFn(client.Services.Get, client.Services.ResolveMacros, logger)
}

func serviceCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateServiceInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateServiceInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_create")
		logger.Info("centreon_service_create", "name", in.Name, "hostID", in.HostID)
		macros := make([]centreon.Macro, 0, len(in.Macros))
		for _, m := range in.Macros {
			macros = append(macros, centreon.Macro{
				Name: m.Name, Value: m.Value, IsPassword: m.IsPassword, Description: m.Description,
			})
		}
		id, err := client.Services.Create(ctx, &centreon.CreateServiceRequest{
			HostID:            in.HostID,
			Name:              in.Name,
			CheckCommandID:    in.CheckCommandID,
			ServiceTemplateID: in.ServiceTemplateID,
			ServiceGroups:     in.ServiceGroups,
			ServiceCategories: in.ServiceCategories,
			Macros:            macros,
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create service %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_create", "Created service with ID %d", id)
		return res, anyVal, nil
	}
}

// serviceUpdateRouteMsg is the fixed reason when a macro edit cannot read the service.
const serviceUpdateRouteMsg = "editing macros requires a Centreon version with GET /configuration/services/{id}; nothing was changed"

// buildUpdateServiceRequest maps the scalar input fields, including the service
// template ID, to the client request. It never sets Macros: that is the merge's
// decision.
func buildUpdateServiceRequest(in *UpdateServiceInput) centreon.UpdateServiceRequest {
	return centreon.UpdateServiceRequest{
		Name:                in.Name,
		Comment:             in.Comment,
		CheckCommandID:      in.CheckCommandID,
		MaxCheckAttempts:    in.MaxCheckAttempts,
		NormalCheckInterval: in.NormalCheckInterval,
		RetryCheckInterval:  in.RetryCheckInterval,
		ActiveCheckEnabled:  in.ActiveCheckEnabled,
		IsActivated:         in.IsActivated,
		ServiceTemplateID:   in.ServiceTemplateID,
	}
}

// serviceUpdateHandlerFn implements centreon_service_update with the same macro
// flow as hostUpdateHandlerFn: read the direct macros, merge, send the full list
// only when it changed, and write nothing when the read or the merge fails. A
// serviceTemplateID that is not positive is refused before any read or write.
// getDetail and update are injected for testing.
func serviceUpdateHandlerFn(
	getDetail func(context.Context, int) (*centreon.ServiceDetail, error),
	update func(context.Context, int, *centreon.UpdateServiceRequest) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateServiceInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateServiceInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_update")
		logger.Info("centreon_service_update", "id", in.ID, "setMacros", len(in.SetMacros), "removeMacros", len(in.RemoveMacros))
		if in.ServiceTemplateID != nil && *in.ServiceTemplateID <= 0 {
			logger.Error("failed: centreon_service_update", "error", "non-positive serviceTemplateID", "id", in.ID)
			res, anyVal := errorResult("failed to update service %d: serviceTemplateID must be a positive service template ID; detaching a service from its template is not supported", in.ID)
			return res, anyVal, nil
		}
		req := buildUpdateServiceRequest(&in)
		edit := macroEditCall{tool: "centreon_service_update", kind: "service", id: in.ID, routeMsg: serviceUpdateRouteMsg, set: in.SetMacros, remove: in.RemoveMacros}
		plan, fail := edit.run(ctx, logger, func(ctx context.Context) ([]centreon.Macro, error) {
			detail, err := getDetail(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			return toMacros(detail.Macros), nil
		})
		if fail != nil {
			return fail, nil, nil
		}
		if plan.changed {
			req.Macros = &plan.merged
		}
		if plan.requested && !plan.changed && req == (centreon.UpdateServiceRequest{}) {
			res, anyVal := successResult(logger, "centreon_service_update", "No changes for service %d%s", in.ID, edit.notes(&plan))
			return res, anyVal, nil
		}
		if err := update(ctx, in.ID, &req); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update service %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_update", "Updated service %d%s", in.ID, edit.notes(&plan))
		return res, anyVal, nil
	}
}

func serviceUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateServiceInput) (*mcp.CallToolResult, any, error) {
	return serviceUpdateHandlerFn(client.Services.Get, client.Services.Update, logger)
}

func serviceDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_delete")
		logger.Info("centreon_service_delete", "id", in.ID)
		if err := client.Services.Delete(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete service %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_delete", "Deleted service %d", in.ID)
		return res, anyVal, nil
	}
}

func serviceGroupListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_service_group_list", in, client.ServiceGroups.List)
	}
}

func serviceGroupCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateServiceGroupInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateServiceGroupInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_group_create")
		logger.Info("centreon_service_group_create", "name", in.Name)
		id, err := client.ServiceGroups.Create(ctx, centreon.CreateServiceGroupRequest{
			Name:  in.Name,
			Alias: in.Alias,
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_group_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create service group %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_group_create", "Created service group with ID %d", id)
		return res, anyVal, nil
	}
}

func serviceGroupDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_group_delete")
		logger.Info("centreon_service_group_delete", "id", in.ID)
		if err := client.ServiceGroups.Delete(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_group_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete service group %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_group_delete", "Deleted service group %d", in.ID)
		return res, anyVal, nil
	}
}

func serviceCategoryListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_service_category_list", in, client.ServiceCategories.List)
	}
}

func serviceCategoryCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateServiceCategoryInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateServiceCategoryInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_category_create")
		logger.Info("centreon_service_category_create", "name", in.Name)
		id, err := client.ServiceCategories.Create(ctx, centreon.CreateServiceCategoryRequest{
			Name:  in.Name,
			Alias: in.Alias,
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_category_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create service category %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_category_create", "Created service category with ID %d", id)
		return res, anyVal, nil
	}
}

func serviceCategoryDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_category_delete")
		logger.Info("centreon_service_category_delete", "id", in.ID)
		if err := client.ServiceCategories.Delete(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_category_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete service category %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_category_delete", "Deleted service category %d", in.ID)
		return res, anyVal, nil
	}
}

func serviceSeverityListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_service_severity_list", in, client.ServiceSeverities.List)
	}
}

func serviceSeverityCreateHandlerFn(
	fn func(context.Context, centreon.CreateServiceSeverityRequest) (int, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in CreateServiceSeverityInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateServiceSeverityInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_severity_create")
		logger.Info("centreon_service_severity_create", "name", in.Name)
		id, err := fn(ctx, centreon.CreateServiceSeverityRequest{
			Name:   in.Name,
			Alias:  in.Alias,
			Level:  in.Level,
			IconID: in.IconID,
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_severity_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create service severity %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_severity_create", "Created service severity with ID %d", id)
		return res, anyVal, nil
	}
}

func serviceSeverityCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateServiceSeverityInput) (*mcp.CallToolResult, any, error) {
	return serviceSeverityCreateHandlerFn(client.ServiceSeverities.Create, logger)
}

func serviceSeverityUpdateHandlerFn(
	fn func(context.Context, int, centreon.UpdateServiceSeverityRequest) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateServiceSeverityInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateServiceSeverityInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_severity_update")
		logger.Info("centreon_service_severity_update", "id", in.ID)
		if err := fn(ctx, in.ID, centreon.UpdateServiceSeverityRequest{
			Name:   in.Name,
			Alias:  in.Alias,
			Level:  in.Level,
			IconID: in.IconID,
		}); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_severity_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update service severity %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_severity_update", "Updated service severity %d", in.ID)
		return res, anyVal, nil
	}
}

func serviceSeverityUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateServiceSeverityInput) (*mcp.CallToolResult, any, error) {
	return serviceSeverityUpdateHandlerFn(client.ServiceSeverities.Update, logger)
}

func serviceSeverityDeleteHandlerFn(
	fn func(context.Context, int) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_severity_delete")
		logger.Info("centreon_service_severity_delete", "id", in.ID)
		if err := fn(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_severity_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete service severity %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_severity_delete", "Deleted service severity %d", in.ID)
		return res, anyVal, nil
	}
}

func serviceSeverityDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return serviceSeverityDeleteHandlerFn(client.ServiceSeverities.Delete, logger)
}

func serviceTemplateListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_service_template_list", in, client.ServiceTemplates.List)
	}
}

// serviceTemplateGetHandlerFn implements centreon_service_template_get. The
// per-template detail route may be absent on an older Centreon, so errors use
// versionSensitiveReason.
func serviceTemplateGetHandlerFn(
	getDetail func(context.Context, int) (*centreon.ServiceTemplateDetail, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_template_get")
		logger.Debug("centreon_service_template_get", "id", in.ID)
		detail, err := getDetail(ctx, in.ID)
		if err != nil {
			reason := versionSensitiveReason(err)
			logger.Error("failed: centreon_service_template_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get service template %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(detail)
		return res, anyVal, nil
	}
}

func serviceTemplateGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return serviceTemplateGetHandlerFn(client.ServiceTemplates.Get, logger)
}

// CreateServiceTemplateInput is the input for the centreon_service_template_create tool.
type CreateServiceTemplateInput struct {
	Name              string       `json:"name"                        jsonschema:"Service template name"`
	Alias             string       `json:"alias"                       jsonschema:"Service template alias. Centreon requires a non-empty alias"`
	CheckCommandID    int          `json:"checkCommandID,omitempty"    jsonschema:"Check command ID"`
	CheckCommandArgs  []string     `json:"checkCommandArgs,omitempty"  jsonschema:"Check command arguments, in $ARG1$, $ARG2$ order"`
	ServiceTemplateID int          `json:"serviceTemplateID,omitempty" jsonschema:"Parent service template ID to inherit config from. Omit for none"`
	HostTemplates     []int        `json:"hostTemplates,omitempty"     jsonschema:"Host template IDs this service template is linked to. Repeated IDs are removed"`
	ServiceCategories []int        `json:"serviceCategories,omitempty" jsonschema:"Service category IDs"`
	Macros            []MacroInput `json:"macros,omitempty"            jsonschema:"Custom macros"`
}

// UpdateServiceTemplateInput is the input for the centreon_service_template_update tool.
type UpdateServiceTemplateInput struct {
	ID                  int       `json:"id"                            jsonschema:"Service template ID"`
	Name                *string   `json:"name,omitempty"                jsonschema:"Service template name"`
	Alias               *string   `json:"alias,omitempty"               jsonschema:"Service template alias; must not be empty"`
	CheckCommandID      *int      `json:"checkCommandID,omitempty"      jsonschema:"Check command ID"`
	CheckCommandArgs    *[]string `json:"checkCommandArgs,omitempty"    jsonschema:"Check command arguments, replacing the current ones"`
	CheckTimeperiodID   *int      `json:"checkTimeperiodID,omitempty"   jsonschema:"Check time period ID"`
	MaxCheckAttempts    *int      `json:"maxCheckAttempts,omitempty"    jsonschema:"Maximum check attempts"`
	NormalCheckInterval *int      `json:"normalCheckInterval,omitempty" jsonschema:"Normal check interval, in interval-length units (60 seconds each with Centreon's default interval_length)"`
	RetryCheckInterval  *int      `json:"retryCheckInterval,omitempty"  jsonschema:"Retry check interval, in interval-length units (60 seconds each with Centreon's default interval_length)"`
	ServiceTemplateID   *int      `json:"serviceTemplateID,omitempty"   jsonschema:"Parent service template ID to move the template onto, replacing its current parent. Must be positive; removing the parent is not supported. Omit to keep the current parent"`
	HostTemplates       *[]int    `json:"hostTemplates,omitempty"       jsonschema:"Host template IDs that replace all current host template links. Repeated IDs are removed; an empty list detaches every host template"`
	ServiceCategories   *[]int    `json:"serviceCategories,omitempty"   jsonschema:"Service category IDs that replace the current categories"`

	SetMacros    []SetMacroInput `json:"setMacros,omitempty"    jsonschema:"Macros to add or change on the template. Names match case-insensitively. A value is needed only for a new macro or a new password; omit it to keep what is stored"`
	RemoveMacros []string        `json:"removeMacros,omitempty" jsonschema:"Names of macros defined directly on the template to remove, matched case-insensitively. A name that is not a direct macro is ignored"`
}

// serviceTemplateCreateHandlerFn implements centreon_service_template_create. Name
// and alias are checked first because Centreon requires both, and a negative
// serviceTemplateID is refused (0 means no parent). Lists and macros stay nil when
// the caller sent none, so the create body carries only what was asked for.
func serviceTemplateCreateHandlerFn(
	create func(context.Context, centreon.CreateServiceTemplateRequest) (int, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in CreateServiceTemplateInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateServiceTemplateInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_template_create")
		logger.Info("centreon_service_template_create", "name", in.Name)
		err := validateTemplateNames(&in.Name, &in.Alias)
		if err == nil && in.ServiceTemplateID < 0 {
			err = errors.New("serviceTemplateID must not be negative")
		}
		if err != nil {
			logger.Error("failed: centreon_service_template_create", "error", err.Error(), "name", in.Name)
			res, anyVal := errorResult("failed to create service template %q: %s", in.Name, err.Error())
			return res, anyVal, nil
		}
		id, err := create(ctx, centreon.CreateServiceTemplateRequest{
			Name:              in.Name,
			Alias:             in.Alias,
			CheckCommandID:    in.CheckCommandID,
			CheckCommandArgs:  in.CheckCommandArgs,
			ServiceTemplateID: in.ServiceTemplateID,
			HostTemplates:     optionalIDs(in.HostTemplates),
			ServiceCategories: optionalIDs(in.ServiceCategories),
			Macros:            optionalMacros(in.Macros),
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_template_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create service template %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_template_create", "Created service template with ID %d", id)
		return res, anyVal, nil
	}
}

func serviceTemplateCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateServiceTemplateInput) (*mcp.CallToolResult, any, error) {
	return serviceTemplateCreateHandlerFn(client.ServiceTemplates.Create, logger)
}

// serviceTemplateUpdateRouteMsg is the fixed reason when a macro edit cannot read the template.
const serviceTemplateUpdateRouteMsg = "editing macros requires a Centreon version with GET /configuration/services/templates/{id}; nothing was changed"

// buildUpdateServiceTemplateRequest maps the input fields to the client request.
// It never sets Macros (that is the merge's decision) and never sets IsLocked,
// which Centreon's PATCH schema rejects. A list field is set only when the caller
// sent it: a pointer to a nil slice would go out as [] and clear the field (client
// service_templates.go Update at v2.6.0).
func buildUpdateServiceTemplateRequest(in *UpdateServiceTemplateInput) centreon.UpdateServiceTemplateRequest {
	req := centreon.UpdateServiceTemplateRequest{
		Name:                in.Name,
		Alias:               in.Alias,
		CheckCommandID:      in.CheckCommandID,
		CheckTimeperiodID:   in.CheckTimeperiodID,
		MaxCheckAttempts:    in.MaxCheckAttempts,
		NormalCheckInterval: in.NormalCheckInterval,
		RetryCheckInterval:  in.RetryCheckInterval,
		CheckCommandArgs:    in.CheckCommandArgs,
		ServiceTemplateID:   in.ServiceTemplateID,
	}
	if in.HostTemplates != nil {
		h := dedupeIDs(*in.HostTemplates)
		req.HostTemplates = &h
	}
	if in.ServiceCategories != nil {
		c := dedupeIDs(*in.ServiceCategories)
		req.ServiceCategories = &c
	}
	return req
}

// serviceTemplateUpdateHandlerFn implements centreon_service_template_update with
// the same macro flow as hostTemplateUpdateHandlerFn. A blank name or alias, or a
// serviceTemplateID that is not positive, is refused before any read or write.
// getDetail and update are injected for testing.
//
// At Centreon develop 9165df980c the host templates step of this use case only
// deletes and re-inserts the template's host_service_relation rows
// (PartialUpdateServiceTemplate.php:158-176 and DbWriteServiceTemplateRepository.php
// unlinkHosts :355 and linkToHosts :308, under centreon/src/Core/ServiceTemplate),
// and a change of service_template_id goes through the plain row update
// (writeRepository->update at PartialUpdateServiceTemplate.php:606); neither path
// deletes a service. Other versions are NOT MEASURED.
func serviceTemplateUpdateHandlerFn(
	getDetail func(context.Context, int) (*centreon.ServiceTemplateDetail, error),
	update func(context.Context, int, centreon.UpdateServiceTemplateRequest) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateServiceTemplateInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateServiceTemplateInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_template_update")
		logger.Info("centreon_service_template_update", "id", in.ID, "setMacros", len(in.SetMacros), "removeMacros", len(in.RemoveMacros))
		err := validateTemplateNames(in.Name, in.Alias)
		if err == nil && in.ServiceTemplateID != nil && *in.ServiceTemplateID <= 0 {
			err = errors.New("serviceTemplateID must be a positive service template ID; removing the parent is not supported")
		}
		if err != nil {
			logger.Error("failed: centreon_service_template_update", "error", err.Error(), "id", in.ID)
			res, anyVal := errorResult("failed to update service template %d: %s", in.ID, err.Error())
			return res, anyVal, nil
		}
		req := buildUpdateServiceTemplateRequest(&in)
		edit := macroEditCall{tool: "centreon_service_template_update", kind: "service template", id: in.ID, routeMsg: serviceTemplateUpdateRouteMsg, set: in.SetMacros, remove: in.RemoveMacros}
		plan, fail := edit.run(ctx, logger, func(ctx context.Context) ([]centreon.Macro, error) {
			detail, err := getDetail(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			return toMacros(detail.Macros), nil
		})
		if fail != nil {
			return fail, nil, nil
		}
		if plan.changed {
			req.Macros = &plan.merged
		}
		if plan.requested && !plan.changed && req == (centreon.UpdateServiceTemplateRequest{}) {
			res, anyVal := successResult(logger, "centreon_service_template_update", "No changes for service template %d%s", in.ID, edit.notes(&plan))
			return res, anyVal, nil
		}
		if err := update(ctx, in.ID, req); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_service_template_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update service template %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_template_update", "Updated service template %d%s", in.ID, edit.notes(&plan))
		return res, anyVal, nil
	}
}

func serviceTemplateUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateServiceTemplateInput) (*mcp.CallToolResult, any, error) {
	return serviceTemplateUpdateHandlerFn(client.ServiceTemplates.Get, client.ServiceTemplates.Update, logger)
}

// serviceTemplateLockedHint is appended to the classified reason when deleting a
// service template fails with HTTP 500. Centreon answers a locked template with an
// ErrorResponse, which its JsonFormatter maps to 500 (DeleteServiceTemplate.php:90-101
// and JsonFormatter.php:64-67 at Centreon develop 9165df980c, under centreon/src/Core),
// so the hint keeps a caller from reading it as an outage. It is a fixed string:
// the Centreon message is never echoed. Other causes of a 500 are not excluded,
// which the wording leaves open.
const serviceTemplateLockedHint = "; Centreon answers HTTP 500 when the service template is locked (a Centreon defect, not an outage), so check is_locked with centreon_service_template_get"

func serviceTemplateDeleteHandlerFn(
	fn func(context.Context, int) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_service_template_delete")
		logger.Info("centreon_service_template_delete", "id", in.ID)
		if err := fn(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			if hasHTTPStatus(err, http.StatusInternalServerError) {
				reason += serviceTemplateLockedHint
			}
			logger.Error("failed: centreon_service_template_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete service template %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_service_template_delete", "Deleted service template %d", in.ID)
		return res, anyVal, nil
	}
}

func serviceTemplateDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return serviceTemplateDeleteHandlerFn(client.ServiceTemplates.Delete, logger)
}
