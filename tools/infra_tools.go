package tools

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/ruori/policy"
)

// RegisterInfraTools registers all infrastructure tools.
func RegisterInfraTools(s *policy.Registrar, client *centreon.Client, logger *slog.Logger) {
	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_server_list",
		Description: "Retrieve the monitoring servers (pollers) that run checks and collect results across the Centreon platform, each with its identifier and configuration state. Use this to discover poller IDs before pushing stored configuration to one with centreon_poller_apply; it does not return check commands (centreon_command_list) or time periods (centreon_time_period_list). Supports name search and pagination (page 1, limit 30, max 100). Read-only.",
		Annotations: readOnlyTool("List monitoring servers"),
	}, serverListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_command_list",
		Description: "Retrieve the command definitions (checks, notifications, and other plugin invocations) that hosts and services reference to run their monitoring plugins. Use this to find command names and IDs when configuring monitoring; for one command in full use centreon_command_get, and to add one use centreon_command_create; on Centreon 26.10 each row also counts the hosts, services, and templates that use the command (used_hosts_count and the like); unlike centreon_server_list (pollers) or centreon_time_period_list (schedules), these are the executable command templates. Supports name search and pagination (page 1, limit 30, max 100). Read-only.",
		Annotations: readOnlyTool("List commands"),
	}, commandListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_command_get",
		Description: "Fetch one command definition by its numeric id: its name, type, command line, and whether it is active. Use this once you have an id from centreon_command_list, for example to see what centreon_command_update or centreon_command_delete would change. On Centreon 26.10 it also returns the shell flag, connector, comment, and macros, which the 26.10 list leaves out; an older server returns only what its list shows. It does not say how many hosts and services use the command; on 26.10 centreon_command_list does. Read-only.",
		Annotations: readOnlyTool("Get command"),
	}, commandGetHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_command_create",
		Description: "Define a new command, the plugin invocation that hosts, services and their templates run as a check or that Centreon runs for notifications, from a name, a type, and a command line, and return its numeric ID. Use this to add the check command for a new or updated template before pointing the template at it; to find existing commands use centreon_command_list. type is check, notification, miscellaneous, or discovery (centreon_command_list shows them as 2, 1, 3 and 4). connectorID runs the command through a connector from centreon_connector_list, and comment needs Centreon 26.10 or later. A name that already exists fails with HTTP 409. Changing or removing the command later with centreon_command_update or centreon_command_delete also needs Centreon 26.10, so on an older server check the name and command line first. The command stays configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: createTool("Create command"),
	}, commandCreateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_command_update",
		Description: "Modify selected fields of an existing command (name, command line, shell flag, active flag, connector, or comment) and return the command as Centreon stored it. Fields you leave out keep their value, with two exceptions on every update: Centreon clears the descriptions stored for the command's arguments and macros, which no tool here can show or restore, and it trims the name and turns spaces inside it into underscores. Use this to correct a command in place, which affects every host, service, and template that uses it; to try a change on a copy first use centreon_command_duplicate, and to add a new command use centreon_command_create. Needs Centreon 26.10 or later. Requires id and at least one field to change. The type cannot be changed. Read the stored name from the result; a name another command uses fails with HTTP 409. Centreon refuses most changes to a command that comes from a monitoring connector (is_from_monitoring_connector), but connectorID 0 can still remove its connector. The change stays configuration-only until pushed live with centreon_poller_apply. Destructive: the values it replaces cannot be restored, so read the current ones first with centreon_command_get, which does not return those descriptions. Writes to Centreon.",
		Annotations: updateTool("Update command"),
	}, commandUpdateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_command_duplicate",
		Description: "Copy one or more existing commands by id, and return the id of each copy plus the reason for each source that was not copied. Use this to start a variant from a working command, then rename and edit the copy with centreon_command_update; to define a command from scratch use centreon_command_create. Needs Centreon 26.10 or later. Requires ids. Centreon names each copy after its source plus a unique suffix, so call centreon_command_get for the name, and it does not say which source a copy came from, so copy one command at a time when that matters. A copy lacks the descriptions stored for its source's arguments and macros, the argument example, and the graph template. An id given twice is copied once. When only some sources could be copied the call succeeds and lists the rest under failures; when none could, it is an error. Each call makes new copies, which stay configuration-only until pushed live with centreon_poller_apply. Writes to Centreon.",
		Annotations: createTool("Duplicate commands"),
	}, commandDuplicateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_command_delete",
		Description: "Permanently remove one command by its numeric id. Centreon does not refuse when the command is in use, and whatever uses it is left without it: hosts, services, and templates (check command or event handler), contacts (notification command), pollers (commands run after a restart), and the global event handlers of the monitoring engine. Check used_hosts_count, used_host_templates_count, used_services_count, and used_service_templates_count in centreon_command_list first. They count the hosts, services, and templates that use it as check command or event handler; this server can give those another check command but not another event handler, and it cannot show which contacts, pollers, or global event handlers use a command, so ask the operator to check those in Centreon before deleting. Use this to retire an unused command; to correct one in place use centreon_command_update. Needs Centreon 26.10 or later. A command that comes from a monitoring connector cannot be deleted. The deletion stays configuration-only until pushed live with centreon_poller_apply. Destructive: the command and its links cannot be restored. Writes to Centreon.",
		Annotations: deleteTool("Delete command"),
	}, commandDeleteHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_connector_list",
		Description: "Retrieve the connectors (such as the Perl or SSH connector), the long-running processes that execute commands without starting a new program for each check. Use this to find the id for connectorID of centreon_command_create or centreon_command_update; for the commands themselves use centreon_command_list. Supports name search and pagination (page 1, limit 30, max 100). Read-only.",
		Annotations: readOnlyTool("List connectors"),
	}, connectorListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_time_period_list",
		Description: "Retrieve the time period definitions that control when checks run and notifications are sent, such as 24x7 or workhours schedules. Use this to find time period IDs, then centreon_time_period_get for the full weekday range detail of one; these are schedules, distinct from pollers (centreon_server_list) and commands (centreon_command_list). Supports name search and pagination (page 1, limit 30, max 100). Read-only.",
		Annotations: readOnlyTool("List time periods"),
	}, timePeriodListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_time_period_get",
		Description: "Fetch one time period by its numeric id, returning its name, alias, and full set of weekday time ranges. Use this once you have an id from centreon_time_period_list and need the complete schedule detail rather than a summary row. Requires the id parameter. Read-only.",
		Annotations: readOnlyTool("Get time period"),
	}, timePeriodGetHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_time_period_create",
		Description: "Define a new time period from a name and a list of weekday time ranges (alias optional), returning the new numeric id. Use this to add a schedule; to change one that already exists use centreon_time_period_update, and to review current schedules first use centreon_time_period_list. Run centreon_poller_apply afterward to push the configuration live. Writes to Centreon.",
		Annotations: createTool("Create time period"),
	}, timePeriodCreateHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_time_period_update",
		Description: "Replace the time period identified by id with the supplied name, alias, weekday ranges, and inherited templates as a full overwrite (omitted optional fields are cleared). Use this to change a schedule that already exists; to add a brand-new one use centreon_time_period_create. Run centreon_poller_apply afterward to push the configuration live. Destructive: the values it replaces cannot be restored. Writes to Centreon.",
		Annotations: updateTool("Update time period"),
	}, timePeriodUpdateHandler(client, logger))

	addTool(s, policy.Delete, &mcp.Tool{
		Name:        "centreon_time_period_delete",
		Description: "Permanently remove the time period with the given id from the stored configuration. Use this to retire a schedule; to change it in place instead use centreon_time_period_update. Requires the id parameter; run centreon_poller_apply afterward to push the change live. Writes to Centreon.",
		Annotations: deleteTool("Delete time period"),
	}, timePeriodDeleteHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_poller_apply",
		Description: "Generate and reload the monitoring configuration for a single poller identified by pollerID, pushing stored config changes into the running engine and reloading that poller. Use this after create, update, or delete operations to make them take effect on one poller; to apply to every poller at once use centreon_poller_apply_all. Requires pollerID and may briefly reload the poller. Destructive: the reload replaces the running monitoring configuration. Writes to Centreon.",
		Annotations: updateTool("Apply poller config"),
	}, pollerApplyHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_poller_apply_all",
		Description: "Generate and reload the monitoring configuration for every poller on the platform, pushing all pending stored config changes into the running engines. Use this to activate configuration changes fleet-wide after edits; to target just one poller by id use centreon_poller_apply. Takes no arguments and may briefly reload each poller. Destructive: the reload replaces the running monitoring configuration. Writes to Centreon.",
		Annotations: updateTool("Apply all poller configs"),
	}, pollerApplyAllHandler(client, logger))
}

// TimePeriodDayInput represents a day range in a time period.
type TimePeriodDayInput struct {
	Day       int    `json:"day"        jsonschema:"Day of week (1=Monday through 7=Sunday)"`
	TimeRange string `json:"timeRange"  jsonschema:"Time range (e.g. 00:00-24:00)"`
}

// CreateTimePeriodInput is the input for the centreon_time_period_create tool.
type CreateTimePeriodInput struct {
	Name  string               `json:"name"                jsonschema:"Time period name"`
	Alias string               `json:"alias,omitempty"     jsonschema:"Time period alias"`
	Days  []TimePeriodDayInput `json:"days" jsonschema:"Day definitions (required, use empty array [] if none)"`
}

// UpdateTimePeriodInput is the input for the centreon_time_period_update tool.
type UpdateTimePeriodInput struct {
	ID        int                  `json:"id"                  jsonschema:"Time period ID"`
	Name      string               `json:"name"                jsonschema:"Time period name"`
	Alias     string               `json:"alias,omitempty"     jsonschema:"Time period alias"`
	Days      []TimePeriodDayInput `json:"days"                jsonschema:"Day definitions (required, use empty array [] if none)"`
	Templates []int                `json:"templates,omitempty" jsonschema:"Template IDs to inherit from"`
}

// PollerApplyInput is the input for the centreon_poller_apply tool.
type PollerApplyInput struct {
	PollerID int `json:"pollerID" jsonschema:"Poller (monitoring server) ID"`
}

func pollerApplyHandlerFn(
	fn func(context.Context, int) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in PollerApplyInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PollerApplyInput) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_poller_apply", "pollerID", in.PollerID)
		if err := fn(ctx, in.PollerID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_poller_apply", "error", reason, "pollerID", in.PollerID)
			res, anyVal := errorResult("failed to apply configuration for poller %d: %s", in.PollerID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_poller_apply", "Applied configuration for poller %d", in.PollerID)
		return res, anyVal, nil
	}
}

func pollerApplyAllHandlerFn(
	fn func(context.Context) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_poller_apply_all")
		if err := fn(ctx); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_poller_apply_all", "error", reason)
			res, anyVal := errorResult("failed to apply configuration for all pollers: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_poller_apply_all", "Applied configuration for all pollers")
		return res, anyVal, nil
	}
}

func pollerApplyHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in PollerApplyInput) (*mcp.CallToolResult, any, error) {
	return pollerApplyHandlerFn(client.MonitoringServers.GenerateAndReload, logger)
}

func pollerApplyAllHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, any, error) {
	return pollerApplyAllHandlerFn(client.MonitoringServers.GenerateAndReloadAll, logger)
}

func serverListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_server_list", in, client.MonitoringServers.List)
	}
}

func commandListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_command_list", in, client.Commands.List)
	}
}

func connectorListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_connector_list", in, client.Connectors.List)
	}
}

func timePeriodListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_time_period_list", in, client.TimePeriods.List)
	}
}

func timePeriodGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_time_period_get", "id", in.ID)
		tp, err := client.TimePeriods.Get(ctx, in.ID)
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_time_period_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get time period %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(tp)
		return res, anyVal, nil
	}
}

func timePeriodCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateTimePeriodInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateTimePeriodInput) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_time_period_create", "name", in.Name)
		days := make([]centreon.TimePeriodDay, 0, len(in.Days))
		for _, d := range in.Days {
			days = append(days, centreon.TimePeriodDay{Day: d.Day, TimeRange: d.TimeRange})
		}
		id, err := client.TimePeriods.Create(ctx, &centreon.CreateTimePeriodRequest{
			Name:  in.Name,
			Alias: in.Alias,
			Days:  days,
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_time_period_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create time period %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_time_period_create", "Created time period with ID %d", id)
		return res, anyVal, nil
	}
}

func timePeriodUpdateHandlerFn(
	fn func(context.Context, int, *centreon.UpdateTimePeriodRequest) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateTimePeriodInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateTimePeriodInput) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_time_period_update", "id", in.ID)
		days := make([]centreon.TimePeriodDay, 0, len(in.Days))
		for _, d := range in.Days {
			days = append(days, centreon.TimePeriodDay{Day: d.Day, TimeRange: d.TimeRange})
		}
		if err := fn(ctx, in.ID, &centreon.UpdateTimePeriodRequest{
			Name:      in.Name,
			Alias:     in.Alias,
			Days:      days,
			Templates: in.Templates,
		}); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_time_period_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update time period %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_time_period_update", "Updated time period %d", in.ID)
		return res, anyVal, nil
	}
}

func timePeriodUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateTimePeriodInput) (*mcp.CallToolResult, any, error) {
	return timePeriodUpdateHandlerFn(client.TimePeriods.Update, logger)
}

func timePeriodDeleteHandlerFn(
	fn func(context.Context, int) error,
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_time_period_delete", "id", in.ID)
		if err := fn(ctx, in.ID); err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_time_period_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete time period %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_time_period_delete", "Deleted time period %d", in.ID)
		return res, anyVal, nil
	}
}

func timePeriodDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return timePeriodDeleteHandlerFn(client.TimePeriods.Delete, logger)
}

// CreateCommandInput is the input for the centreon_command_create tool.
type CreateCommandInput struct {
	Name        string `json:"name"                  jsonschema:"Command name"`
	Type        string `json:"type"                  jsonschema:"Command type: check, notification, miscellaneous, or discovery"`
	CommandLine string `json:"commandLine"           jsonschema:"Command line, for example $USER1$/check_nrpe -H $HOSTADDRESS$ -c $ARG1$"`
	IsShell     bool   `json:"isShell,omitempty"     jsonschema:"Run the command through a shell (default false)"`
	ConnectorID int    `json:"connectorID,omitempty" jsonschema:"ID of the connector that runs the command (see centreon_connector_list). Omit for none"`
	Comment     string `json:"comment,omitempty"     jsonschema:"Comment on the command. Needs Centreon 26.10 or later; an older server refuses the call"`
}

// UpdateCommandInput is the input for the centreon_command_update tool.
type UpdateCommandInput struct {
	ID          int     `json:"id"                    jsonschema:"Command ID"`
	Name        *string `json:"name,omitempty"        jsonschema:"Command name"`
	CommandLine *string `json:"commandLine,omitempty" jsonschema:"Command line, replacing the current one"`
	IsShell     *bool   `json:"isShell,omitempty"     jsonschema:"Run the command through a shell"`
	IsActivated *bool   `json:"isActivated,omitempty" jsonschema:"Whether the command is active"`
	ConnectorID *int    `json:"connectorID,omitempty" jsonschema:"ID of the connector that runs the command (see centreon_connector_list); 0 removes the connector"`
	Comment     *string `json:"comment,omitempty"     jsonschema:"Comment on the command; an empty string clears it"`
}

// DuplicateCommandInput is the input for the centreon_command_duplicate tool.
type DuplicateCommandInput struct {
	IDs []int `json:"ids" jsonschema:"IDs of the commands to copy, at least one"`
}

// parseCommandType maps a command type name to the client constant. The match
// ignores case and surrounding spaces. Unknown names return false so the handler
// can refuse before any request: the client sends CommandTypeUnknown (0) as is on
// Centreon 25.10 (client commands.go:219-223 at v2.5.0 rejects it only on 26.10).
func parseCommandType(s string) (centreon.CommandType, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "check":
		return centreon.CommandTypeCheck, true
	case "notification":
		return centreon.CommandTypeNotification, true
	case "miscellaneous":
		return centreon.CommandTypeMiscellaneous, true
	case "discovery":
		return centreon.CommandTypeDiscovery, true
	}
	return centreon.CommandTypeUnknown, false
}

// negativeConnectorMsg refuses a connector ID the client would reject with an
// error that carries no usable reason.
const negativeConnectorMsg = "connectorID must not be negative"

// commandHints holds the fixed text a command tool adds for an HTTP status.
type commandHints map[int]string

// commandNameTakenHint explains an HTTP 409 on a command write.
const commandNameTakenHint = "a command with this name may already exist"

// connectorMissingHint explains a refused connectorID on create.
const connectorMissingHint = "the connector in connectorID may not exist"

// commandReason classifies the error of a command tool, adding the version a
// refused operation needs, or the hint for its HTTP status. Like redact.Reason it
// emits only fixed text and the status, never Centreon's message.
func commandReason(err error, hints commandHints) string {
	if errors.Is(err, centreon.ErrRequiresNewerCentreon) {
		return redact.Reason(err) + " (26.10 or later)"
	}
	if centreon.IsRouteNotFound(err) {
		return versionSensitiveReason(err)
	}
	reason := redact.Reason(err)
	if apiErr, ok := errors.AsType[*centreon.APIError](err); ok {
		if hint := hints[apiErr.HTTPStatus]; hint != "" {
			reason += "; " + hint
		}
	}
	return reason
}

func commandGetHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		logger.Debug("centreon_command_get", "id", in.ID)
		cmd, err := client.Commands.Get(ctx, in.ID)
		if err != nil {
			reason := commandReason(err, nil)
			logger.Error("failed: centreon_command_get", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to get command %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := jsonResult(cmd)
		return res, anyVal, nil
	}
}

// commandCreateHandlerFn implements centreon_command_create. The command line is
// never logged because it can carry credentials. create is injected for testing.
func commandCreateHandlerFn(
	create func(context.Context, centreon.CreateCommandRequest) (*centreon.Command, error),
	logger *slog.Logger,
) func(ctx context.Context, req *mcp.CallToolRequest, in CreateCommandInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateCommandInput) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_command_create", "name", in.Name, "type", in.Type)
		cmdType, ok := parseCommandType(in.Type)
		if !ok {
			logger.Error("failed: centreon_command_create", "error", "unknown command type", "name", in.Name)
			res, anyVal := errorResult("failed to create command %q: type must be check, notification, miscellaneous, or discovery", in.Name)
			return res, anyVal, nil
		}
		if in.ConnectorID < 0 {
			logger.Error("failed: centreon_command_create", "error", "negative connector ID", "name", in.Name)
			res, anyVal := errorResult("failed to create command %q: %s", in.Name, negativeConnectorMsg)
			return res, anyVal, nil
		}
		cmd, err := create(ctx, centreon.CreateCommandRequest{
			Name:        in.Name,
			Type:        cmdType,
			CommandLine: in.CommandLine,
			IsShell:     in.IsShell,
			ConnectorID: in.ConnectorID,
			Comment:     in.Comment,
		})
		if err != nil {
			hints := commandHints{http.StatusConflict: commandNameTakenHint}
			if in.ConnectorID != 0 {
				// An unknown connector is a 409 on Centreon 25.10
				// (AddCommandValidation.php:123-131, CommandException.php:132-141 in
				// 25.10.20) and a 404 on 26.10 (centreon-go-client v2.7.0
				// commands.go:285-286).
				hints[http.StatusConflict] += ", or " + connectorMissingHint
				hints[http.StatusNotFound] = connectorMissingHint
			}
			reason := commandReason(err, hints)
			logger.Error("failed: centreon_command_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create command %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_command_create", "Created command with ID %d", cmd.ID)
		return res, anyVal, nil
	}
}

func commandCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateCommandInput) (*mcp.CallToolResult, any, error) {
	return commandCreateHandlerFn(client.Commands.Create, logger)
}

// commandUpdateHandler implements centreon_command_update. A call that sets no field
// sends nothing. Otherwise the stored command goes back inside the fence, because
// Centreon rewrites the name. Only the ID is logged, because the command line can
// carry credentials.
func commandUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateCommandInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateCommandInput) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_command_update", "id", in.ID)
		if in.ConnectorID != nil && *in.ConnectorID < 0 {
			logger.Error("failed: centreon_command_update", "error", "negative connector ID", "id", in.ID)
			res, anyVal := errorResult("failed to update command %d: %s", in.ID, negativeConnectorMsg)
			return res, anyVal, nil
		}
		change := centreon.UpdateCommandRequest{
			Name:        in.Name,
			CommandLine: in.CommandLine,
			IsShell:     in.IsShell,
			IsActivated: in.IsActivated,
			Comment:     in.Comment,
			ConnectorID: in.ConnectorID,
		}
		if change == (centreon.UpdateCommandRequest{}) {
			// Not sent: Centreon rewrites the argument and macro rows without their
			// descriptions on every PATCH, an empty one included
			// (DbalCommandRepository.php:410-456 in Centreon Web 26.10.2).
			res, anyVal := successResult(logger, "centreon_command_update", "No changes for command %d", in.ID)
			return res, anyVal, nil
		}
		cmd, err := client.Commands.Update(ctx, in.ID, &change)
		if err != nil {
			// A 404 is a *NotFoundError for the command unless the request set a
			// connector: then either may be missing (centreon-go-client v2.7.0
			// commands.go:361-366).
			reason := commandReason(err, commandHints{
				http.StatusBadRequest: "Centreon refuses a value it does not accept, and most changes to a command from a monitoring connector",
				http.StatusNotFound:   "the command or the connector in connectorID does not exist",
				http.StatusConflict:   commandNameTakenHint,
			})
			logger.Error("failed: centreon_command_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update command %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		logger.Info("centreon_command_update succeeded", "id", in.ID)
		res, anyVal := jsonResult(cmd)
		return res, anyVal, nil
	}
}

func commandDeleteHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in IDInput) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_command_delete", "id", in.ID)
		if err := client.Commands.Delete(ctx, in.ID); err != nil {
			reason := commandReason(err, commandHints{
				http.StatusBadRequest: "Centreon refuses to delete a command from a monitoring connector",
			})
			logger.Error("failed: centreon_command_delete", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to delete command %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_command_delete", "Deleted command %d", in.ID)
		return res, anyVal, nil
	}
}

// commandDuplicates is the result of centreon_command_duplicate.
type commandDuplicates struct {
	Copies   []commandCopy        `json:"copies"`
	Failures []commandCopyFailure `json:"failures"`
}

// commandCopy names one new command. ID is 0 when Centreon's reference to the copy
// does not end in an ID; Href still names it.
type commandCopy struct {
	ID   int    `json:"id"`
	Href string `json:"href"`
}

// commandCopyFailure is one source that was not copied. Only Message says which
// one, in Centreon's words.
type commandCopyFailure struct {
	Status  int    `json:"status"`
	Message string `json:"message"`
}

func newCommandDuplicates(results []centreon.BulkResult) commandDuplicates {
	out := commandDuplicates{Copies: []commandCopy{}, Failures: []commandCopyFailure{}}
	for _, r := range results {
		if r.OK() {
			out.Copies = append(out.Copies, commandCopy{ID: r.ID, Href: r.Href})
		} else {
			out.Failures = append(out.Failures, commandCopyFailure{Status: r.Status, Message: r.Message})
		}
	}
	return out
}

// commandDuplicateHandler implements centreon_command_duplicate. A *BulkError
// comes with the full results, so the copies that were made are reported next to
// the failures. The messages are Centreon's text: they leave inside the fence and
// only the counts are logged.
func commandDuplicateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in DuplicateCommandInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in DuplicateCommandInput) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_command_duplicate", "ids", in.IDs)
		if len(in.IDs) == 0 {
			res, anyVal := errorResult("failed to duplicate commands: ids must hold at least one command ID")
			return res, anyVal, nil
		}
		results, err := client.Commands.Duplicate(ctx, in.IDs...)
		if _, partial := errors.AsType[*centreon.BulkError](err); err != nil && !partial {
			reason := commandReason(err, nil)
			logger.Error("failed: centreon_command_duplicate", "error", reason, "ids", in.IDs)
			res, anyVal := errorResult("failed to duplicate commands: %s", reason)
			return res, anyVal, nil
		}
		out := newCommandDuplicates(results)
		logger.Info("centreon_command_duplicate completed", "copied", len(out.Copies), "failed", len(out.Failures))
		res, anyVal := jsonResult(out)
		if len(out.Copies) == 0 {
			res.IsError = true
		}
		return res, anyVal, nil
	}
}
