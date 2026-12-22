package tools

import (
	"context"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/ruori/policy"
)

// RegisterUserTools registers all user and contact tools.
func RegisterUserTools(s *policy.Registrar, client *centreon.Client, logger *slog.Logger) {
	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_user_list",
		Description: "Retrieve Centreon users (contacts), returning each user's id, name, alias, email, admin flag, and activation state, with an optional name search. To change a user's name, alias, or email use centreon_user_update (unavailable on Centreon 25.10, where users are read-only via the API); for the related grouping and template objects use centreon_contact_group_list or centreon_contact_template_list. Defaults to page 1 with 30 results per page (max 100) and matches the search term as a name substring. Read-only.",
		Annotations: readOnlyTool("List users"),
	}, userListHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_user_update",
		Description: "Apply a partial update to one existing user (contact) identified by its numeric id, changing only the name, alias, or email fields you supply and leaving the rest untouched. Use this after locating the target with centreon_user_list; to save user-scoped resource filters instead use centreon_user_filter_create. Sends a PATCH, so omitted fields are preserved, and reports the updated user id. On Centreon 25.10 the v2 REST API registers no user-write route, so this reports users as read-only there. Destructive: the values it replaces cannot be restored. Writes to Centreon.",
		Annotations: updateTool("Update user"),
	}, userUpdateHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_contact_group_list",
		Description: "List Centreon contact groups, the named collections of users used as notification recipients, with an optional name search. Use this to discover contact group names and ids that appear in notification policies from centreon_notification_policy_host_get; for the individual members use centreon_user_list. Defaults to page 1 with 30 results per page (max 100) and matches the search term as a name substring. Read-only.",
		Annotations: readOnlyTool("List contact groups"),
	}, contactGroupListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_contact_template_list",
		Description: "List Centreon contact templates, the reusable configuration presets that users (contacts) inherit their settings from, with an optional name search. Use this to find template names and ids that describe contact defaults; for concrete users use centreon_user_list and for user groupings use centreon_contact_group_list. Defaults to page 1 with 30 results per page (max 100) and matches the search term as a name substring. Read-only.",
		Annotations: readOnlyTool("List contact templates"),
	}, contactTemplateListHandler(client, logger))

	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_user_filter_list",
		Description: "List saved user filters, the named sets of resource-status search criteria stored per user, returning each filter's id, name, and criteria, with an optional name search. Use this to review or find an existing filter before saving a new one with centreon_user_filter_create. Defaults to page 1 with 30 results per page (max 100) and matches the search term as a name substring. Read-only.",
		Annotations: readOnlyTool("List user filters"),
	}, userFilterListHandler(client, logger))

	addTool(s, policy.Write, &mcp.Tool{
		Name:        "centreon_user_filter_create",
		Description: "Save a new user filter from a required name and an optional list of resource-status criteria, returning the new filter's numeric id. Use this to persist a reusable filter; to review existing filters first call centreon_user_filter_list, and to edit users themselves use centreon_user_update (unavailable on Centreon 25.10, where users are read-only via the API). Adds a new record without altering existing filters. Writes to Centreon.",
		Annotations: createTool("Create user filter"),
	}, userFilterCreateHandler(client, logger))
}

// UpdateUserInput is the input for the centreon_user_update tool.
type UpdateUserInput struct {
	ID    int     `json:"id"             jsonschema:"User ID"`
	Name  *string `json:"name,omitempty" jsonschema:"User name"`
	Alias *string `json:"alias,omitempty" jsonschema:"User alias"`
	Email *string `json:"email,omitempty" jsonschema:"User email address"`
}

// FilterCriterionInput is one criterion of a user filter. It has the fields and
// JSON tags of centreon.FilterCriteria, which carries no jsonschema tags, so the
// tool's input schema can describe each one.
type FilterCriterionInput struct {
	Name       string                 `json:"name"                  jsonschema:"Criterion name as Centreon stores it in a user filter"`
	Type       string                 `json:"type"                  jsonschema:"Criterion type as Centreon stores it in a user filter"`
	Value      any                    `json:"value"                 jsonschema:"Criterion value: a string, an integer, an object, a list or null, in the shape Centreon expects for the criterion; Centreon refuses a boolean"`
	ObjectType string                 `json:"object_type,omitzero"  jsonschema:"Optional object type the criterion applies to"`
	SearchData *FilterSearchDataInput `json:"search_data,omitempty" jsonschema:"Optional search data stored with the criterion, in the form centreon_user_filter_list returns it"`
}

// FilterSearchDataInput is the search data of a user filter criterion, with the
// fields and JSON tags of centreon.FilterSearchData.
type FilterSearchDataInput struct {
	Field  string           `json:"field"  jsonschema:"Field the search applies to"`
	ID     string           `json:"id"     jsonschema:"Search ID"`
	Type   string           `json:"type"   jsonschema:"Search type"`
	Values []map[string]any `json:"values" jsonschema:"Selected values; Centreon requires the keys id (string), value (string) and valueId (integer) in each one"`
}

// toFilterCriteria converts c to the client type. Struct conversions ignore tags
// but need the same fields, so a field added to centreon.FilterCriteria or
// centreon.FilterSearchData breaks the build here instead of being dropped
// silently.
func toFilterCriteria(c FilterCriterionInput) centreon.FilterCriteria {
	return centreon.FilterCriteria(struct {
		Name       string
		Type       string
		Value      any
		ObjectType string
		SearchData *centreon.FilterSearchData
	}{c.Name, c.Type, c.Value, c.ObjectType, (*centreon.FilterSearchData)(c.SearchData)})
}

// CreateUserFilterInput is the input for the centreon_user_filter_create tool.
type CreateUserFilterInput struct {
	Name     string                 `json:"name"               jsonschema:"Filter name"`
	Criteria []FilterCriterionInput `json:"criteria,omitempty" jsonschema:"Filter criteria"`
}

func userListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_user_list", in, client.Users.List)
	}
}

func userUpdateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in UpdateUserInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in UpdateUserInput) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_user_update", "id", in.ID)
		req := centreon.UpdateUserRequest{
			Name:  in.Name,
			Alias: in.Alias,
			Email: in.Email,
		}
		if err := client.Users.Update(ctx, in.ID, req); err != nil {
			if centreon.IsRouteNotFound(err) {
				// Centreon 25.10 registers no user-write route: PATCH
				// /configuration/users/{id} returns a routing 404, so users and
				// contacts are read-only through the v2 REST API there (client
				// users.go, live-verified on 25.10.16). Report that plainly instead
				// of a bare "HTTP 404". IsRouteNotFound returns only a bool after
				// the client vets the response body, so no error message reaches the
				// log or the result (CWE-532).
				const msg = "user update route not registered on this Centreon version (users are read-only via the v2 REST API, e.g. on 25.10)"
				logger.Error("failed: centreon_user_update", "error", msg, "id", in.ID)
				res, anyVal := errorResult("failed to update user %d: %s", in.ID, msg)
				return res, anyVal, nil
			}
			reason := redact.Reason(err)
			logger.Error("failed: centreon_user_update", "error", reason, "id", in.ID)
			res, anyVal := errorResult("failed to update user %d: %s", in.ID, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_user_update", "Updated user %d", in.ID)
		return res, anyVal, nil
	}
}

func contactGroupListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_contact_group_list", in, client.ContactGroups.List)
	}
}

func contactTemplateListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_contact_template_list", in, client.ContactTemplates.List)
	}
}

func userFilterListHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListInput) (*mcp.CallToolResult, any, error) {
		return commonListHandler(ctx, logger, "centreon_user_filter_list", in, client.UserFilters.List)
	}
}

func userFilterCreateHandler(client *centreon.Client, logger *slog.Logger) func(ctx context.Context, req *mcp.CallToolRequest, in CreateUserFilterInput) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in CreateUserFilterInput) (*mcp.CallToolResult, any, error) {
		logger.Info("centreon_user_filter_create", "name", in.Name)
		criteria := make([]centreon.FilterCriteria, len(in.Criteria))
		for i, c := range in.Criteria {
			criteria[i] = toFilterCriteria(c)
		}
		id, err := client.UserFilters.Create(ctx, centreon.CreateUserFilterRequest{
			Name:     in.Name,
			Criteria: criteria,
		})
		if err != nil {
			reason := redact.Reason(err)
			logger.Error("failed: centreon_user_filter_create", "error", reason, "name", in.Name)
			res, anyVal := errorResult("failed to create user filter %q: %s", in.Name, reason)
			return res, anyVal, nil
		}
		res, anyVal := successResult(logger, "centreon_user_filter_create", "Created user filter with ID %d", id)
		return res, anyVal, nil
	}
}
