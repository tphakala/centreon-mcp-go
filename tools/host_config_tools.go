package tools

import (
	"context"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/ruori/policy"
)

// RegisterHostConfigTools registers all host configuration tools.
func RegisterHostConfigTools(s *policy.Registrar, client *centreon.Client, logger *slog.Logger) {
	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_host_list",
		Description: "Retrieve a paginated list of configured hosts (the machines and devices Centreon monitors) with their IDs, names, and addresses. Use this to discover host IDs or browse the inventory; for one host's full configuration by ID use centreon_host_get, and for live up/down state use centreon_monitoring_host_list. Supports page (default 1), limit (default 30, max 100), and name search, and returns stored configuration only. Read-only.",
		Annotations: readOnlyTool("List hosts"),
	}, hostListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_host_get",
		Description: "Fetch the full stored configuration of a single host by its numeric ID, including address, templates, groups, categories, check settings, and the custom macros defined directly on the host. Use this when you already know the host ID; to search or page through hosts use centreon_host_list (which omits macros), and for current up/down monitoring state use centreon_monitoring_host_get. Requires id and returns configuration only, never live status. Custom macros come from the per-host detail endpoint added in Centreon 25.10; against an older Centreon the tool still returns the host but without the macros field. The macros field lists only the macros defined directly on the host. Set includeInherited to true to add effective_macros, the macros that apply to the host: each entry has name, value, is_password, description, inherited, and source (the host itself, or the template that owns the winning definition). Password values are always null because Centreon never returns them, an inherited macro hidden by a macro of the same name that comes first is omitted, and check command macros are not included. With includeInherited the call costs one extra request for the host plus one per template, and it fails instead of falling back when the detail route is missing; retry without it then. Read-only.",
		Annotations: readOnlyTool("Get host"),
	}, hostGetHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_host_create",
		Description: "Define a new host by attaching it to a monitoring server with a name and an IP address or FQDN, plus optional templates, groups, categories, and macros. Use this to add a machine to monitoring; to change an existing host use centreon_host_update, and to remove one use centreon_host_delete. Requires monitoringServerID, name, and address, and the new host stays configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: createTool("Create host"),
	}, hostCreateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_host_update",
		Description: "Modify selected fields of an existing host such as name, address, comment, check command, check intervals, or activation, leaving unspecified fields untouched, and add, change, or remove its custom macros with setMacros and removeMacros. templates replaces the host's templates with the given host template IDs in inheritance order (find them with centreon_host_template_list), and an empty list removes all of them. When the same call changes macros, Centreon compares them against the new templates. Some newer Centreon versions (the develop branch, not 25.10) also delete the host's services that use service templates only a removed template linked, including services created by hand, so review the host's services before removing a template. Use this to edit a host previously added with centreon_host_create; to create a host use centreon_host_create and to remove one use centreon_host_delete. Requires id, applies a partial update, and the change stays configuration-only until pushed live with centreon_poller_apply. Macro edits are merged into the macros defined directly on the host, so untouched macros and stored passwords are kept: setMacros matches names case-insensitively and needs a value only for a new macro or a new password, and removeMacros ignores a name that is not a direct macro (it may be inherited from a template). Centreon does not keep a direct macro whose value and password flag equal the inherited one, nor a non-password direct macro with an empty value that the check command defines, and removing a direct macro makes the inherited value, if any, effective. Macro edits first read the host and then write its full macro set, so a concurrent edit made between the read and the write can be overwritten, and they need the per-host detail route, which the other fields do not. Destructive: the values it replaces cannot be restored. Writes to Centreon.",
		Annotations: updateTool("Update host"),
	}, hostUpdateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_host_delete",
		Description: "Permanently remove a host from the configuration by its numeric ID. Use this to decommission a machine; to change it instead of removing it use centreon_host_update, and to inspect it first use centreon_host_get. Requires id, and the deletion stays configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: deleteTool("Delete host"),
	}, hostDeleteHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_host_group_list",
		Description: "Retrieve a paginated list of host groups, the named collections that bundle related hosts together for dashboards and filtering. Use this to discover host group IDs; for one group's details by ID use centreon_host_group_get. Supports page (default 1), limit (default 30, max 100), and name search, and returns stored configuration only. Read-only.",
		Annotations: readOnlyTool("List host groups"),
	}, hostGroupListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_host_group_get",
		Description: "Fetch the stored configuration of a single host group by its numeric ID, including its name and alias. Use this when you already know the group ID; to search or page through host groups use centreon_host_group_list. Requires id and returns configuration only. Read-only.",
		Annotations: readOnlyTool("Get host group"),
	}, hostGroupGetHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_host_group_create",
		Description: "Define a new host group, a named container for organizing hosts, with a name and optional alias. Use this to add a grouping; to rename an existing group use centreon_host_group_update, and to remove one use centreon_host_group_delete. Requires name, and the new group stays configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: createTool("Create host group"),
	}, hostGroupCreateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_host_group_update",
		Description: "Overwrite the name and alias of an existing host group identified by its numeric ID. Use this to rename or re-describe a group added with centreon_host_group_create; to create a group use centreon_host_group_create and to remove one use centreon_host_group_delete. Requires id and name, replaces both fields, and the change stays configuration-only until pushed live with centreon_poller_apply. Destructive: the values it replaces cannot be restored. Writes to Centreon.",
		Annotations: updateTool("Update host group"),
	}, hostGroupUpdateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_host_group_delete",
		Description: "Remove a host group by its numeric ID, dissolving the grouping while leaving the member hosts in place. Use this to drop an unused collection; to rename it instead use centreon_host_group_update, and to inspect it first use centreon_host_group_get. Requires id, and the deletion stays configuration-only until pushed live with centreon_poller_apply. Destructive: the deleted group cannot be restored. Writes to Centreon.",
		Annotations: deleteTool("Delete host group"),
	}, hostGroupDeleteHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_host_category_list",
		Description: "Retrieve a paginated list of host categories, the classification tags used to label and organize hosts independently of host groups. Use this to discover category IDs; for one category's details by ID use centreon_host_category_get. Supports page (default 1), limit (default 30, max 100), and name search, and returns stored configuration only. Read-only.",
		Annotations: readOnlyTool("List host categories"),
	}, hostCategoryListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_host_category_get",
		Description: "Fetch the stored configuration of a single host category by its numeric ID, including its name and alias. Use this when you already know the category ID; to search or page through categories use centreon_host_category_list. Requires id and returns configuration only. Read-only.",
		Annotations: readOnlyTool("Get host category"),
	}, hostCategoryGetHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_host_category_create",
		Description: "Define a new host category, a label for classifying hosts, with a name and optional alias. Use this to add a classification; to rename an existing category use centreon_host_category_update, and to remove one use centreon_host_category_delete. Requires name, and the new category stays configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: createTool("Create host category"),
	}, hostCategoryCreateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_host_category_update",
		Description: "Overwrite the name and alias of an existing host category identified by its numeric ID. Use this to relabel a category added with centreon_host_category_create; to create a category use centreon_host_category_create and to remove one use centreon_host_category_delete. Requires id and name, replaces both fields, and the change stays configuration-only until pushed live with centreon_poller_apply. Destructive: the values it replaces cannot be restored. Writes to Centreon.",
		Annotations: updateTool("Update host category"),
	}, hostCategoryUpdateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_host_category_delete",
		Description: "Remove a host category by its numeric ID, unassigning that label from any hosts that carried it. Use this to drop an unused classification; to rename it instead use centreon_host_category_update, and to inspect it first use centreon_host_category_get. Requires id, and the deletion stays configuration-only until pushed live with centreon_poller_apply. Destructive: the deleted category cannot be restored. Writes to Centreon.",
		Annotations: deleteTool("Delete host category"),
	}, hostCategoryDeleteHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_host_severity_list",
		Description: "Retrieve a paginated list of host severities, the ranked priority levels (each carrying a level value and an icon) that mark how critical a host is. Use this to discover severity IDs; for one severity's details by ID use centreon_host_severity_get. Supports page (default 1), limit (default 30, max 100), and name search, and returns stored configuration only. Read-only.",
		Annotations: readOnlyTool("List host severities"),
	}, hostSeverityListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_host_severity_get",
		Description: "Fetch the stored configuration of a single host severity by its numeric ID, including its name, level, and icon. Use this when you already know the severity ID; to search or page through severities use centreon_host_severity_list. Requires id and returns configuration only. Read-only.",
		Annotations: readOnlyTool("Get host severity"),
	}, hostSeverityGetHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_host_severity_create",
		Description: "Define a new host severity, a priority tier with a name, a numeric level where lower is more severe, and an icon. Use this to add a ranking tier; to change an existing severity use centreon_host_severity_update, and to remove one use centreon_host_severity_delete. Requires name, level, and iconID, and the new severity stays configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: createTool("Create host severity"),
	}, hostSeverityCreateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_host_severity_update",
		Description: "Overwrite the name, alias, level, and icon of an existing host severity identified by its numeric ID. Use this to re-rank a severity added with centreon_host_severity_create; to create a severity use centreon_host_severity_create and to remove one use centreon_host_severity_delete. Requires id, name, level, and iconID, replaces those fields, and the change stays configuration-only until pushed live with centreon_poller_apply. Destructive: the values it replaces cannot be restored. Writes to Centreon.",
		Annotations: updateTool("Update host severity"),
	}, hostSeverityUpdateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_host_severity_delete",
		Description: "Remove a host severity by its numeric ID, clearing that priority tier from any hosts assigned to it. Use this to drop an unused tier; to re-rank it instead use centreon_host_severity_update, and to inspect it first use centreon_host_severity_get. Requires id, and the deletion stays configuration-only until pushed live with centreon_poller_apply. Destructive: the deleted severity cannot be restored. Writes to Centreon.",
		Annotations: deleteTool("Delete host severity"),
	}, hostSeverityDeleteHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_host_template_list",
		Description: "Retrieve a paginated list of host templates, the reusable blueprints that hosts inherit checks, macros, and settings from. Use this to find template IDs to pass in the templates field of centreon_host_create or centreon_host_update, or to centreon_host_template_get, which returns one template's macros and parent templates; to define, change, or remove a template use centreon_host_template_create, centreon_host_template_update, or centreon_host_template_delete. Supports page (default 1), limit (default 30, max 100), and name search, and returns stored configuration only. Read-only.",
		Annotations: readOnlyTool("List host templates"),
	}, hostTemplateListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_host_template_get",
		Description: "Fetch the stored configuration of a single host template by its numeric ID, including the custom macros defined on it (password values are null because Centreon never returns them) and its parent templates in the templates field. Use this to see what a template contributes to the hosts that inherit from it; to find template IDs use centreon_host_template_list. Requires id and returns configuration only. On a Centreon without the per-template detail route the tool reports it as unsupported on this Centreon version. Templates expose no notification recipients; for the effective recipients use centreon_notification_policy_host_get or centreon_notification_policy_service_get on a host or service. Read-only.",
		Annotations: readOnlyTool("Get host template"),
	}, hostTemplateGetHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_host_template_create",
		Description: "Define a new host template, a reusable blueprint that hosts and other host templates inherit checks, macros, and settings from, with a name and an alias plus an optional check command and arguments, parent templates in inheritance order, categories, and macros, and return its numeric ID. Use this when rolling out a new template; to change one use centreon_host_template_update, to apply it to a host use the templates field of centreon_host_create or centreon_host_update, and to find existing templates use centreon_host_template_list. Requires name and a non-empty alias. Repeated template IDs are removed. The template stays configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: createTool("Create host template"),
	}, hostTemplateCreateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_host_template_update",
		Description: "Modify selected fields of an existing host template such as name, alias, check command and arguments, check period, check intervals, parent templates, or categories, leaving unspecified fields untouched, and add, change, or remove its custom macros with setMacros and removeMacros. templates replaces the template's parents with the given host template IDs in inheritance order (find them with centreon_host_template_list), an empty list removes all of them, and repeated IDs are removed. categories replaces the categories you can see with the given host category IDs. Use this to edit a template created with centreon_host_template_create; to create one use that tool and to remove one use centreon_host_template_delete. Requires id, applies a partial update, and the change stays configuration-only until pushed live with centreon_poller_apply. Macro edits are merged into the macros defined directly on the template, so untouched macros and stored passwords are kept: setMacros matches names case-insensitively and needs a value only for a new macro or a new password, and removeMacros ignores a name that is not a direct macro (it may be inherited from a parent template). Centreon does not keep a direct macro whose value and password flag equal the inherited one, nor a non-password direct macro with an empty value that the check command defines, and removing a direct macro makes the inherited value, if any, effective. Centreon applies parent and check command changes before it compares macros, so in a call that also changes templates or checkCommandID, a direct macro equal to what the new parents or command provide is dropped. Macro edits first read the template and then write its full macro set, so a concurrent edit made between the read and the write can be overwritten, and they need the per-template detail route, which the other fields do not. Destructive: the values it replaces cannot be restored. Writes to Centreon.",
		Annotations: updateTool("Update host template"),
	}, hostTemplateUpdateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_host_template_delete",
		Description: "Permanently remove a host template by its numeric ID. Hosts and host templates that inherit from it lose it as a parent, so they stop inheriting its settings and macros, and its service template attachments are removed. Centreon refuses to delete a locked template (is_locked in centreon_host_template_get). Use this to retire a template after moving hosts off it with centreon_host_update, and review each host's services before that move: on some newer Centreon versions (the develop branch, not 25.10) removing a template from a host also deletes the host's services that use service templates only that template linked, including services created by hand. To inspect the template first use centreon_host_template_get. The deletion stays configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: deleteTool("Delete host template"),
	}, hostTemplateDeleteHandler(client, logger))
}

// MacroInput represents a custom macro.
type MacroInput struct {
	Name        string `json:"name"                    jsonschema:"Macro name"`
	Value       string `json:"value,omitempty"         jsonschema:"Macro value"`
	IsPassword  bool   `json:"isPassword,omitempty"    jsonschema:"Whether the value is a password"`
	Description string `json:"description"             jsonschema:"Macro description"`
}

// CreateHostInput is the input for the centreon_host_create tool.
type CreateHostInput struct {
	MonitoringServerID int          `json:"monitoringServerID"         jsonschema:"Monitoring server ID"`
	Name               string       `json:"name"                       jsonschema:"Host name"`
	Address            string       `json:"address"                    jsonschema:"Host IP address or FQDN"`
	Alias              string       `json:"alias,omitempty"            jsonschema:"Host alias"`
	CheckCommandID     int          `json:"checkCommandID,omitempty"   jsonschema:"Check command ID"`
	Templates          []int        `json:"templates,omitempty"        jsonschema:"Host template IDs to inherit services and config from"`
	Groups             []int        `json:"groups,omitempty"           jsonschema:"Host group IDs"`
	Categories         []int        `json:"categories,omitempty"       jsonschema:"Host category IDs"`
	Macros             []MacroInput `json:"macros,omitempty"     jsonschema:"Custom macros"`
}

// UpdateHostInput is the input for the centreon_host_update tool.
type UpdateHostInput struct {
	ID                  int     `json:"id"                              jsonschema:"Host ID"`
	Name                *string `json:"name,omitempty"                  jsonschema:"Host name"`
	Alias               *string `json:"alias,omitempty"                 jsonschema:"Host alias"`
	Address             *string `json:"address,omitempty"               jsonschema:"Host IP address or FQDN"`
	CheckCommandID      *int    `json:"checkCommandID,omitempty"        jsonschema:"Check command ID"`
	MaxCheckAttempts    *int    `json:"maxCheckAttempts,omitempty"      jsonschema:"Maximum check attempts"`
	NormalCheckInterval *int    `json:"normalCheckInterval,omitempty"   jsonschema:"Normal check interval, in interval-length units (60 seconds each with Centreon's default interval_length)"`
	RetryCheckInterval  *int    `json:"retryCheckInterval,omitempty"    jsonschema:"Retry check interval, in interval-length units (60 seconds each with Centreon's default interval_length)"`
	ActiveCheckEnabled  *int    `json:"activeCheckEnabled,omitempty"    jsonschema:"Active check toggle (0=default, 1=enabled, 2=disabled)"`
	IsActivated         *bool   `json:"isActivated,omitempty"           jsonschema:"Whether the host is activated"`
	Comment             *string `json:"comment,omitempty"               jsonschema:"Host comment"`
	Templates           *[]int  `json:"templates,omitempty"             jsonschema:"Host template IDs that replace all of the host's templates, in inheritance order (the first wins). Repeated IDs are removed. An empty list removes every template, which on some newer Centreon versions also deletes services built from their service templates. Omit to keep the current templates"`

	SetMacros    []SetMacroInput `json:"setMacros,omitempty"    jsonschema:"Macros to add or change on the host. Names match case-insensitively. A value is needed only for a new macro or a new password; omit it to keep what is stored"`
	RemoveMacros []string        `json:"removeMacros,omitempty" jsonschema:"Names of macros defined directly on the host to remove, matched case-insensitively. A name that is not a direct macro is ignored"`
}

// HostGetInput is the input for the centreon_host_get tool.
type HostGetInput struct {
	ID               int  `json:"id"                         jsonschema:"Host ID"`
	IncludeInherited bool `json:"includeInherited,omitempty" jsonschema:"Also return effective_macros: the host's own macros plus those inherited from its templates. Costs one extra request for the host plus one per template"`
}

// CreateHostGroupInput is the input for the centreon_host_group_create tool.
type CreateHostGroupInput struct {
	Name  string `json:"name"            jsonschema:"Host group name"`
	Alias string `json:"alias,omitempty" jsonschema:"Host group alias"`
}

// UpdateHostGroupInput is the input for the centreon_host_group_update tool.
type UpdateHostGroupInput struct {
	ID    int    `json:"id"              jsonschema:"Host group ID"`
	Name  string `json:"name"            jsonschema:"Host group name"`
	Alias string `json:"alias,omitempty" jsonschema:"Host group alias"`
}

// CreateHostCategoryInput is the input for the centreon_host_category_create tool.
type CreateHostCategoryInput struct {
	Name  string `json:"name"            jsonschema:"Host category name"`
	Alias string `json:"alias,omitempty" jsonschema:"Host category alias"`
}

// UpdateHostCategoryInput is the input for the centreon_host_category_update tool.
type UpdateHostCategoryInput struct {
	ID    int    `json:"id"              jsonschema:"Host category ID"`
	Name  string `json:"name"            jsonschema:"Host category name"`
	Alias string `json:"alias,omitempty" jsonschema:"Host category alias"`
}

// CreateHostSeverityInput is the input for the centreon_host_severity_create tool.
type CreateHostSeverityInput struct {
	Name   string `json:"name"            jsonschema:"Host severity name"`
	Alias  string `json:"alias,omitempty" jsonschema:"Host severity alias"`
	Level  int    `json:"level"           jsonschema:"Severity level (lower = more severe)"`
	IconID int    `json:"iconID"          jsonschema:"Icon ID"`
}

// UpdateHostSeverityInput is the input for the centreon_host_severity_update tool.
type UpdateHostSeverityInput struct {
	ID     int    `json:"id"              jsonschema:"Host severity ID"`
	Name   string `json:"name"            jsonschema:"Host severity name"`
	Alias  string `json:"alias,omitempty" jsonschema:"Host severity alias"`
	Level  int    `json:"level"           jsonschema:"Severity level (lower = more severe)"`
	IconID int    `json:"iconID"          jsonschema:"Icon ID"`
}

func hostListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_host_list", in, client.Hosts.List)
	}
}

// hostGetHandlerFn implements centreon_host_get. It prefers the per-host detail
// GET (getDetail, Centreon 25.10+), which includes custom macros. That endpoint
// is absent on older Centreon and answers 404, and it also answers 404 for a
// genuinely missing host on 25.10; in either 404 case the handler falls back to
// getByID, the version-independent list lookup that returns the host without
// macros (and answers its own not-found error when the host really is gone). Any
// non-404 detail error is returned as-is, without a second call.
//
// With includeInherited the handler adds effective_macros through resolve. That
// path never falls back: a detail 404 is an error with a hint, because silently
// dropping the flag would hand the caller a result that looks complete.
func hostGetHandlerFn(
	getDetail func(context.Context, int) (*centreon.HostDetail, error),
	getByID func(context.Context, int) (*centreon.Host, error),
	resolve func(context.Context, int) ([]centreon.EffectiveMacro, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in HostGetInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in HostGetInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_get")
		logger.Debug("centreon_host_get", "id", in.ID, "includeInherited", in.IncludeInherited)

		detail, err := getDetail(ctx, in.ID)
		if err == nil {
			if in.IncludeInherited {
				return hostGetWithInherited(ctx, logger, resolve, in.ID, detail)
			}
			res, anyVal := jsonResult(detail)
			return res, anyVal, nil
		}
		if !isNotFoundStatus(err) {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get host %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		if in.IncludeInherited {
			reason := versionSensitiveReason(err)
			logger.Error("failed: centreon_host_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get host %d: %s; retry without includeInherited", in.ID, reason)
			return res, anyVal, nil
		}

		// Detail GET unavailable (older Centreon) or the host is missing: fall
		// back to the macro-free list lookup, which distinguishes the two.
		logger.Debug("centreon_host_get: per-host detail unavailable, falling back without macros", "id", in.ID)
		host, ferr := getByID(ctx, in.ID)
		if ferr != nil {
			reason := redact.Reason(ferr)
			logger.Error("failed: centreon_host_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get host %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(host)
		return res, anyVal, nil
	}
}

// hostDetailWithEffective is the centreon_host_get output with includeInherited:
// the unchanged HostDetail keys (the embedded pointer flattens) plus
// effective_macros.
type hostDetailWithEffective struct {
	*centreon.HostDetail
	EffectiveMacros []centreon.EffectiveMacro `json:"effective_macros"`
}

// hostGetWithInherited resolves the effective macros for a host whose detail was
// read, and returns the detail with effective_macros added. A resolve failure is an
// error, classified with versionSensitiveReason because a template detail route can
// be absent on an older Centreon.
func hostGetWithInherited(
	ctx context.Context,
	logger *slog.Logger,
	resolve func(context.Context, int) ([]centreon.EffectiveMacro, error),
	id int,
	detail *centreon.HostDetail,
) (*mcp.CallToolResult, any, error) {
	eff, err := resolve(ctx, id)
	if err != nil {
		reason := versionSensitiveReason(err)
		logger.Error("failed: centreon_host_get", "error", reason, "id", id)
		res, anyVal := errorResult("failed to resolve inherited macros for host %d: %s; retry without includeInherited", id, reason)
		return res, anyVal, nil
	}
	if eff == nil {
		eff = []centreon.EffectiveMacro{}
	}
	res, anyVal := jsonResult(hostDetailWithEffective{HostDetail: detail, EffectiveMacros: eff})
	return res, anyVal, nil
}

func hostGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in HostGetInput) (*mcp.CallToolResult, any, error) {
	return hostGetHandlerFn(client.Hosts.Get, client.Hosts.GetByID, client.Hosts.ResolveMacros, logger)
}

func hostCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateHostInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateHostInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_create")
		logger.Info("centreon_host_create", "name", in.Name, "address", in.Address)
		macros := make([]centreon.Macro, 0, len(in.Macros))
		for _, m := range in.Macros {
			macros = append(macros, centreon.Macro{
				Name: m.Name, Value: m.Value, IsPassword: m.IsPassword, Description: m.Description,
			})
		}
		id, err := client.Hosts.Create(ctx, &centreon.CreateHostRequest{
			MonitoringServerID: in.MonitoringServerID,
			Name:               in.Name,
			Address:            in.Address,
			Alias:              in.Alias,
			CheckCommandID:     in.CheckCommandID,
			Templates:          in.Templates,
			Groups:             in.Groups,
			Categories:         in.Categories,
			Macros:             macros,
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create host %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_create", "Created host with ID %d", id)
		return res, anyVal, nil
	}
}

// hostUpdateRouteMsg is the fixed reason when a macro edit cannot read the host.
const hostUpdateRouteMsg = "editing macros requires a Centreon version with GET /configuration/hosts/{id}; nothing was changed"

// buildUpdateHostRequest maps the scalar input fields to the client request. It
// never sets Macros (that is the merge's decision) and sets Templates only when
// the caller sent the field: a pointer to a nil slice would go out as [] and
// detach every template (client hosts.go:409 at v2.5.0).
func buildUpdateHostRequest(in *UpdateHostInput) centreon.UpdateHostRequest {
	req := centreon.UpdateHostRequest{
		Name:                in.Name,
		Alias:               in.Alias,
		Address:             in.Address,
		Comment:             in.Comment,
		CheckCommandID:      in.CheckCommandID,
		MaxCheckAttempts:    in.MaxCheckAttempts,
		NormalCheckInterval: in.NormalCheckInterval,
		RetryCheckInterval:  in.RetryCheckInterval,
		ActiveCheckEnabled:  in.ActiveCheckEnabled,
		IsActivated:         in.IsActivated,
	}
	if in.Templates != nil {
		t := dedupeIDs(*in.Templates)
		req.Templates = &t
	}
	return req
}

// hostUpdateHandlerFn implements centreon_host_update. A macro edit (setMacros or
// removeMacros) first reads the host's direct macros through getDetail, merges the
// edit into them, and sends the full merged list only when it differs from what is
// stored. A failed read or an invalid edit returns an error before any write, so
// the call is all or nothing, and without a macro edit there is no read and no
// macros key. When a macro edit changes nothing and no other field is set, no
// update is sent; a call without any field keeps sending the empty update it always
// did. getDetail and update are injected for testing.
func hostUpdateHandlerFn(
	getDetail func(context.Context, int) (*centreon.HostDetail, error),
	update func(context.Context, int, *centreon.UpdateHostRequest) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateHostInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateHostInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_update")
		logger.Info("centreon_host_update", "id", in.ID, "setMacros", len(in.SetMacros), "removeMacros", len(in.RemoveMacros))
		req := buildUpdateHostRequest(&in)
		edit := macroEditCall{tool: "centreon_host_update", kind: "host", id: in.ID, routeMsg: hostUpdateRouteMsg, set: in.SetMacros, remove: in.RemoveMacros}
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
		if plan.requested && !plan.changed && req == (centreon.UpdateHostRequest{}) {
			res, anyVal := successResult(logger, "centreon_host_update", "No changes for host %d%s", in.ID, edit.notes(&plan))
			return res, anyVal, nil
		}
		if err := update(ctx, in.ID, &req); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update host %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_update", "Updated host %d%s", in.ID, edit.notes(&plan))
		return res, anyVal, nil
	}
}

func hostUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateHostInput) (*mcp.CallToolResult, any, error) {
	return hostUpdateHandlerFn(client.Hosts.Get, client.Hosts.Update, logger)
}

func hostDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_delete")
		logger.Info("centreon_host_delete", "id", in.ID)
		if err := client.Hosts.Delete(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete host %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_delete", "Deleted host %d", in.ID)
		return res, anyVal, nil
	}
}

func hostGroupListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_host_group_list", in, client.HostGroups.List)
	}
}

func hostGroupGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_group_get")
		logger.Debug("centreon_host_group_get", "id", in.ID)
		hg, err := client.HostGroups.Get(ctx, in.ID)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_group_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get host group %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(hg)
		return res, anyVal, nil
	}
}

func hostGroupCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateHostGroupInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateHostGroupInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_group_create")
		logger.Info("centreon_host_group_create", "name", in.Name)
		id, err := client.HostGroups.Create(ctx, centreon.CreateHostGroupRequest{
			Name:  in.Name,
			Alias: in.Alias,
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_group_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create host group %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_group_create", "Created host group with ID %d", id)
		return res, anyVal, nil
	}
}

func hostGroupUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateHostGroupInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateHostGroupInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_group_update")
		logger.Info("centreon_host_group_update", "id", in.ID)
		if err := client.HostGroups.Update(ctx, in.ID, centreon.UpdateHostGroupRequest{
			Name:  in.Name,
			Alias: in.Alias,
		}); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_group_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update host group %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_group_update", "Updated host group %d", in.ID)
		return res, anyVal, nil
	}
}

func hostGroupDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_group_delete")
		logger.Info("centreon_host_group_delete", "id", in.ID)
		if err := client.HostGroups.Delete(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_group_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete host group %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_group_delete", "Deleted host group %d", in.ID)
		return res, anyVal, nil
	}
}

func hostCategoryListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_host_category_list", in, client.HostCategories.List)
	}
}

func hostCategoryGetHandlerFn(
	fn func(context.Context, int) (*centreon.HostCategory, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_category_get")
		logger.Debug("centreon_host_category_get", "id", in.ID)
		cat, err := fn(ctx, in.ID)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_category_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get host category %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(cat)
		return res, anyVal, nil
	}
}

func hostCategoryGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return hostCategoryGetHandlerFn(client.HostCategories.Get, logger)
}

func hostCategoryCreateHandlerFn(
	fn func(context.Context, centreon.CreateHostCategoryRequest) (int, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in CreateHostCategoryInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateHostCategoryInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_category_create")
		logger.Info("centreon_host_category_create", "name", in.Name)
		id, err := fn(ctx, centreon.CreateHostCategoryRequest{
			Name:  in.Name,
			Alias: in.Alias,
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_category_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create host category %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_category_create", "Created host category with ID %d", id)
		return res, anyVal, nil
	}
}

func hostCategoryCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateHostCategoryInput) (*mcp.CallToolResult, any, error) {
	return hostCategoryCreateHandlerFn(client.HostCategories.Create, logger)
}

func hostCategoryUpdateHandlerFn(
	fn func(context.Context, int, centreon.UpdateHostCategoryRequest) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateHostCategoryInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateHostCategoryInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_category_update")
		logger.Info("centreon_host_category_update", "id", in.ID)
		if err := fn(ctx, in.ID, centreon.UpdateHostCategoryRequest{
			Name:  in.Name,
			Alias: in.Alias,
		}); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_category_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update host category %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_category_update", "Updated host category %d", in.ID)
		return res, anyVal, nil
	}
}

func hostCategoryUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateHostCategoryInput) (*mcp.CallToolResult, any, error) {
	return hostCategoryUpdateHandlerFn(client.HostCategories.Update, logger)
}

func hostCategoryDeleteHandlerFn(
	fn func(context.Context, int) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_category_delete")
		logger.Info("centreon_host_category_delete", "id", in.ID)
		if err := fn(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_category_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete host category %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_category_delete", "Deleted host category %d", in.ID)
		return res, anyVal, nil
	}
}

func hostCategoryDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return hostCategoryDeleteHandlerFn(client.HostCategories.Delete, logger)
}

func hostSeverityGetHandlerFn(
	fn func(context.Context, int) (*centreon.HostSeverity, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_severity_get")
		logger.Debug("centreon_host_severity_get", "id", in.ID)
		sev, err := fn(ctx, in.ID)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_severity_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get host severity %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(sev)
		return res, anyVal, nil
	}
}

func hostSeverityGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return hostSeverityGetHandlerFn(client.HostSeverities.Get, logger)
}

func hostSeverityCreateHandlerFn(
	fn func(context.Context, centreon.CreateHostSeverityRequest) (int, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in CreateHostSeverityInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateHostSeverityInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_severity_create")
		logger.Info("centreon_host_severity_create", "name", in.Name)
		id, err := fn(ctx, centreon.CreateHostSeverityRequest{
			Name:   in.Name,
			Alias:  in.Alias,
			Level:  in.Level,
			IconID: in.IconID,
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_severity_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create host severity %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_severity_create", "Created host severity with ID %d", id)
		return res, anyVal, nil
	}
}

func hostSeverityCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateHostSeverityInput) (*mcp.CallToolResult, any, error) {
	return hostSeverityCreateHandlerFn(client.HostSeverities.Create, logger)
}

func hostSeverityUpdateHandlerFn(
	fn func(context.Context, int, centreon.UpdateHostSeverityRequest) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateHostSeverityInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateHostSeverityInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_severity_update")
		logger.Info("centreon_host_severity_update", "id", in.ID)
		if err := fn(ctx, in.ID, centreon.UpdateHostSeverityRequest{
			Name:   in.Name,
			Alias:  in.Alias,
			Level:  in.Level,
			IconID: in.IconID,
		}); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_severity_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update host severity %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_severity_update", "Updated host severity %d", in.ID)
		return res, anyVal, nil
	}
}

func hostSeverityUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateHostSeverityInput) (*mcp.CallToolResult, any, error) {
	return hostSeverityUpdateHandlerFn(client.HostSeverities.Update, logger)
}

func hostSeverityDeleteHandlerFn(
	fn func(context.Context, int) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_severity_delete")
		logger.Info("centreon_host_severity_delete", "id", in.ID)
		if err := fn(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_severity_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete host severity %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_severity_delete", "Deleted host severity %d", in.ID)
		return res, anyVal, nil
	}
}

func hostSeverityDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return hostSeverityDeleteHandlerFn(client.HostSeverities.Delete, logger)
}

func hostSeverityListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_host_severity_list", in, client.HostSeverities.List)
	}
}

func hostTemplateListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_host_template_list", in, client.HostTemplates.List)
	}
}

// hostTemplateGetHandlerFn implements centreon_host_template_get. The per-template
// detail route may be absent on an older Centreon, so errors use
// versionSensitiveReason.
func hostTemplateGetHandlerFn(
	getDetail func(context.Context, int) (*centreon.HostTemplateDetail, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_template_get")
		logger.Debug("centreon_host_template_get", "id", in.ID)
		detail, err := getDetail(ctx, in.ID)
		if err != nil {
			reason := versionSensitiveReason(err)
			logger.Error("failed: centreon_host_template_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get host template %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(detail)
		return res, anyVal, nil
	}
}

func hostTemplateGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return hostTemplateGetHandlerFn(client.HostTemplates.Get, logger)
}

// CreateHostTemplateInput is the input for the centreon_host_template_create tool.
type CreateHostTemplateInput struct {
	Name             string       `json:"name"                       jsonschema:"Host template name"`
	Alias            string       `json:"alias"                      jsonschema:"Host template alias. Centreon requires a non-empty alias"`
	CheckCommandID   int          `json:"checkCommandID,omitempty"   jsonschema:"Check command ID"`
	CheckCommandArgs []string     `json:"checkCommandArgs,omitempty" jsonschema:"Check command arguments, in $ARG1$, $ARG2$ order"`
	Templates        []int        `json:"templates,omitempty"        jsonschema:"Parent host template IDs in inheritance order (the first wins). Repeated IDs are removed"`
	Categories       []int        `json:"categories,omitempty"       jsonschema:"Host category IDs"`
	Macros           []MacroInput `json:"macros,omitempty"           jsonschema:"Custom macros"`
}

// UpdateHostTemplateInput is the input for the centreon_host_template_update tool.
type UpdateHostTemplateInput struct {
	ID                  int       `json:"id"                            jsonschema:"Host template ID"`
	Name                *string   `json:"name,omitempty"                jsonschema:"Host template name"`
	Alias               *string   `json:"alias,omitempty"               jsonschema:"Host template alias; must not be empty"`
	CheckCommandID      *int      `json:"checkCommandID,omitempty"      jsonschema:"Check command ID"`
	CheckCommandArgs    *[]string `json:"checkCommandArgs,omitempty"    jsonschema:"Check command arguments, replacing the current ones"`
	CheckTimeperiodID   *int      `json:"checkTimeperiodID,omitempty"   jsonschema:"Check time period ID"`
	MaxCheckAttempts    *int      `json:"maxCheckAttempts,omitempty"    jsonschema:"Maximum check attempts"`
	NormalCheckInterval *int      `json:"normalCheckInterval,omitempty" jsonschema:"Normal check interval, in interval-length units (60 seconds each with Centreon's default interval_length)"`
	RetryCheckInterval  *int      `json:"retryCheckInterval,omitempty"  jsonschema:"Retry check interval, in interval-length units (60 seconds each with Centreon's default interval_length)"`
	Templates           *[]int    `json:"templates,omitempty"           jsonschema:"Parent host template IDs that replace all current parents, in inheritance order. Repeated IDs are removed; an empty list removes every parent"`
	Categories          *[]int    `json:"categories,omitempty"          jsonschema:"Host category IDs that replace the current categories"`

	SetMacros    []SetMacroInput `json:"setMacros,omitempty"    jsonschema:"Macros to add or change on the template. Names match case-insensitively. A value is needed only for a new macro or a new password; omit it to keep what is stored"`
	RemoveMacros []string        `json:"removeMacros,omitempty" jsonschema:"Names of macros defined directly on the template to remove, matched case-insensitively. A name that is not a direct macro is ignored"`
}

// hostTemplateCreateHandlerFn implements centreon_host_template_create. Name and
// alias are checked first because Centreon requires both. Lists and macros stay nil
// when the caller sent none, so the create body carries only what was asked for.
func hostTemplateCreateHandlerFn(
	create func(context.Context, centreon.CreateHostTemplateRequest) (int, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in CreateHostTemplateInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateHostTemplateInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_template_create")
		logger.Info("centreon_host_template_create", "name", in.Name)
		if err := validateTemplateNames(&in.Name, &in.Alias); err != nil {
			logger.Error("failed: centreon_host_template_create", "error", err.Error(), "name", in.Name)
			res, anyVal := errorResult("failed to create host template %q: %s", in.Name, err.Error())
			return res, anyVal, nil
		}
		id, err := create(ctx, centreon.CreateHostTemplateRequest{
			Name:             in.Name,
			Alias:            in.Alias,
			CheckCommandID:   in.CheckCommandID,
			CheckCommandArgs: in.CheckCommandArgs,
			Categories:       optionalIDs(in.Categories),
			Templates:        optionalIDs(in.Templates),
			Macros:           optionalMacros(in.Macros),
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_template_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create host template %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_template_create", "Created host template with ID %d", id)
		return res, anyVal, nil
	}
}

func hostTemplateCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateHostTemplateInput) (*mcp.CallToolResult, any, error) {
	return hostTemplateCreateHandlerFn(client.HostTemplates.Create, logger)
}

// hostTemplateUpdateRouteMsg is the fixed reason when a macro edit cannot read the template.
const hostTemplateUpdateRouteMsg = "editing macros requires a Centreon version with GET /configuration/hosts/templates/{id}; nothing was changed"

// buildUpdateHostTemplateRequest maps the input fields to the client request. It
// never sets Macros (that is the merge's decision) and never sets IsLocked, which
// Centreon's PATCH schema rejects. A list field is set only when the caller sent
// it: a pointer to a nil slice would go out as [] and clear the field (client
// host_templates.go Update at v2.6.0).
func buildUpdateHostTemplateRequest(in *UpdateHostTemplateInput) centreon.UpdateHostTemplateRequest {
	req := centreon.UpdateHostTemplateRequest{
		Name:                in.Name,
		Alias:               in.Alias,
		CheckCommandID:      in.CheckCommandID,
		CheckTimeperiodID:   in.CheckTimeperiodID,
		MaxCheckAttempts:    in.MaxCheckAttempts,
		NormalCheckInterval: in.NormalCheckInterval,
		RetryCheckInterval:  in.RetryCheckInterval,
		CheckCommandArgs:    in.CheckCommandArgs,
	}
	if in.Templates != nil {
		t := dedupeIDs(*in.Templates)
		req.Templates = &t
	}
	if in.Categories != nil {
		c := dedupeIDs(*in.Categories)
		req.Categories = &c
	}
	return req
}

// hostTemplateUpdateHandlerFn implements centreon_host_template_update with the same
// macro flow as hostUpdateHandlerFn: read the template's direct macros, merge, send
// the full list only when it changed, and write nothing when the read or the merge
// fails. A blank name or alias is refused before any read. getDetail and update are
// injected for testing.
//
// At Centreon develop 9165df980c the parent step of this use case only deletes and
// re-adds the template's parent links (PartialUpdateHostTemplate.php:554-581) and
// the use case references no service repository, unlike the host use case's
// cleanServicesFromRemovedTemplates call (PartialUpdateHost.php:588, under
// centreon/src/Core/Host/Application/UseCase/PartialUpdateHost). Other versions are
// NOT MEASURED.
func hostTemplateUpdateHandlerFn(
	getDetail func(context.Context, int) (*centreon.HostTemplateDetail, error),
	update func(context.Context, int, centreon.UpdateHostTemplateRequest) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateHostTemplateInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateHostTemplateInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_template_update")
		logger.Info("centreon_host_template_update", "id", in.ID, "setMacros", len(in.SetMacros), "removeMacros", len(in.RemoveMacros))
		if err := validateTemplateNames(in.Name, in.Alias); err != nil {
			logger.Error("failed: centreon_host_template_update", "error", err.Error(), "id", in.ID)
			res, anyVal := errorResult("failed to update host template %d: %s", in.ID, err.Error())
			return res, anyVal, nil
		}
		req := buildUpdateHostTemplateRequest(&in)
		edit := macroEditCall{tool: "centreon_host_template_update", kind: "host template", id: in.ID, routeMsg: hostTemplateUpdateRouteMsg, set: in.SetMacros, remove: in.RemoveMacros}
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
		if plan.requested && !plan.changed && req == (centreon.UpdateHostTemplateRequest{}) {
			res, anyVal := successResult(logger, "centreon_host_template_update", "No changes for host template %d%s", in.ID, edit.notes(&plan))
			return res, anyVal, nil
		}
		if err := update(ctx, in.ID, req); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_template_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update host template %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_template_update", "Updated host template %d%s", in.ID, edit.notes(&plan))
		return res, anyVal, nil
	}
}

func hostTemplateUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateHostTemplateInput) (*mcp.CallToolResult, any, error) {
	return hostTemplateUpdateHandlerFn(client.HostTemplates.Get, client.HostTemplates.Update, logger)
}

func hostTemplateDeleteHandlerFn(
	fn func(context.Context, int) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_host_template_delete")
		logger.Info("centreon_host_template_delete", "id", in.ID)
		if err := fn(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_host_template_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete host template %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_host_template_delete", "Deleted host template %d", in.ID)
		return res, anyVal, nil
	}
}

func hostTemplateDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return hostTemplateDeleteHandlerFn(client.HostTemplates.Delete, logger)
}
