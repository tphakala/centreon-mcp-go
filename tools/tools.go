package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/ruori/fence"
	"github.com/tphakala/ruori/policy"
)

const (
	maxPageSize     = 100
	defaultPageSize = 30
)

// NewRegistrar returns a finished registrar holding every Centreon tool. host is
// the display-only Centreon host surfaced by the status and connection tools; it
// must already be stripped of credentials by the caller (displayHost in package
// main removes all userinfo), as the tools package prints it verbatim. readOnly
// selects policy.AccessRead: the tools that write to Centreon are then hidden
// (not listed, not callable). Otherwise the access level is policy.AccessFull.
// The handlers close over client, so a server that serves a different client
// needs its own registrar. The registrar names the called tool in each call's
// context (toolNameHook), so the client's log records carry it.
func NewRegistrar(client *centreon.Client, logger *slog.Logger, host string, readOnly bool) *policy.Registrar {
	access := policy.AccessFull
	if readOnly {
		access = policy.AccessRead
	}
	// The policy is a constant: it names no allow, deny or toolset entries, so
	// NewRegistrar and Finish have nothing to reject. A panic here would be a
	// programming error in this file and fires in every test that builds a server.
	r, err := policy.NewRegistrar(&policy.Policy{Classes: access.Classes()}, dataFence)
	if err != nil {
		panic(err)
	}
	r.Use(toolNameHook)
	RegisterAll(r, client, logger, host)
	if err := r.Finish(); err != nil {
		panic(err)
	}
	return r
}

// toolNameHook names the called tool in the context, so the Centreon client adds
// it as the tool attribute of every log record for the call
// (centreon-go-client v2.6.0 client.go:246-253, :504-535). The hook must pass
// next a context derived from its own (ruori v0.2.0 policy/hook.go:33, :80-83).
func toolNameHook(ctx context.Context, req *mcp.CallToolRequest, info policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
	return next(centreon.WithToolName(ctx, info.Name), req)
}

// RegisterAll registers all Centreon tools on r. See NewRegistrar for host. The
// tool name in the client's log records comes from the hook NewRegistrar adds, so
// a registrar built another way logs client calls without a tool name.
func RegisterAll(r *policy.Registrar, client *centreon.Client, logger *slog.Logger, host string) {
	if logger == nil {
		logger = slog.Default()
	}
	RegisterMonitoringTools(r, client, logger)
	RegisterOperationsTools(r, client, logger)
	RegisterDowntimeTools(r, client, logger)
	RegisterAcknowledgementTools(r, client, logger)
	RegisterHostConfigTools(r, client, logger)
	RegisterServiceConfigTools(r, client, logger)
	RegisterInfraTools(r, client, logger)
	RegisterUserTools(r, client, logger)
	RegisterNotificationTools(r, client, logger)
	RegisterStatusTools(r, client, logger, host)
	RegisterConnectionTools(r, client, logger, host)
}

// addTool registers t on r in access class c. It fixes the handler output type to
// any, so no tool gets an output schema; jsonResult returns a nil output, so the
// fenced text content is the only representation. The class is
// explicit at each call site because update and delete tools carry identical
// annotations (updateTool, deleteTool), so the annotations cannot decide it.
// policy.AddTool panics when the class contradicts the annotations (policy.Check).
func addTool[In any](r *policy.Registrar, c policy.Class, t *mcp.Tool, h func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, any, error)) {
	policy.AddTool[In, any](r, c, t, h)
}

// readOnlyTool annotates a tool that only reads from the Centreon API (open world).
// DestructiveHint is set false explicitly (redundant under ReadOnlyHint, but unambiguous for scanners).
func readOnlyTool(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, DestructiveHint: new(false), OpenWorldHint: new(true)}
}

// createTool annotates a tool that additively creates a record or submits an additive action.
func createTool(title string) *mcp.ToolAnnotations {
	return policy.AnnotateCreate(title)
}

// updateTool annotates a tool that overwrites an existing record or applies configuration changes.
func updateTool(title string) *mcp.ToolAnnotations {
	return policy.AnnotateUpdate(title)
}

// deleteTool annotates a tool that deletes a record or cancels a scheduled action.
func deleteTool(title string) *mcp.ToolAnnotations {
	return policy.AnnotateDelete(title)
}

// forceCheckTool annotates a tool that forces the monitoring engine to run an
// on-demand active check. It is destructive (it overwrites the resource's live
// status and output) but, unlike updateTool, NOT idempotent: each call schedules a
// fresh check, so a client that honors IdempotentHint must not auto-retry it (#91).
// It carries no ReadOnlyHint, so it is registered as a policy.Write tool and
// read-only mode hides it.
func forceCheckTool(title string) *mcp.ToolAnnotations {
	return policy.AnnotateNonIdempotentUpdate(title)
}

// ListInput is the common input for list tools.
type ListInput struct {
	Page   int    `json:"page,omitempty"   jsonschema:"Page number (default 1)"`
	Limit  int    `json:"limit,omitempty"  jsonschema:"Results per page (default 30, max 100)"`
	Search string `json:"search,omitempty" jsonschema:"Filter by name (like match)"`
}

// CommentListInput is ListInput for the acknowledgement and downtime lists, whose
// search matches the comment.
type CommentListInput struct {
	Page   int    `json:"page,omitempty"   jsonschema:"Page number (default 1)"`
	Limit  int    `json:"limit,omitempty"  jsonschema:"Results per page (default 30, max 100)"`
	Search string `json:"search,omitempty" jsonschema:"Filter by comment (like match). Use a part without double quotes or line breaks, because Centreon changes both when it stores a comment"`
}

// MonitoringListInput is the input for the host and service monitoring list tools,
// which support pagination only.
type MonitoringListInput struct {
	Page  int `json:"page,omitempty"  jsonschema:"Page number (default 1)"`
	Limit int `json:"limit,omitempty" jsonschema:"Results per page (default 30, max 100)"`
}

// MonitoringHostIDListInput is the input for host-scoped monitoring list tools
// (host services, host timeline and host acknowledgements), which support
// pagination only.
type MonitoringHostIDListInput struct {
	HostID int `json:"hostID"           jsonschema:"Host ID"`
	Page   int `json:"page,omitempty"   jsonschema:"Page number (default 1)"`
	Limit  int `json:"limit,omitempty"  jsonschema:"Results per page (default 30, max 100)"`
}

// MonitoringHostServiceListInput is the input for service-scoped monitoring list
// tools (service timeline and service acknowledgements), which support pagination
// only.
type MonitoringHostServiceListInput struct {
	HostID    int `json:"hostID"           jsonschema:"Host ID"`
	ServiceID int `json:"serviceID"        jsonschema:"Service ID"`
	Page      int `json:"page,omitempty"   jsonschema:"Page number (default 1)"`
	Limit     int `json:"limit,omitempty"  jsonschema:"Results per page (default 30, max 100)"`
}

// IDInput is the common input for single-resource tools.
type IDInput struct {
	ID int `json:"id" jsonschema:"Resource ID"`
}

// HostServiceInput is the input for service-scoped tools.
type HostServiceInput struct {
	HostID    int `json:"hostID"    jsonschema:"Host ID"`
	ServiceID int `json:"serviceID" jsonschema:"Service ID"`
}

// HostIDInput is the input for host-scoped tools.
type HostIDInput struct {
	HostID int `json:"hostID" jsonschema:"Host ID"`
}

// HostIDListInput is the input for host-scoped configuration list tools.
type HostIDListInput struct {
	HostID int    `json:"hostID"            jsonschema:"Host ID"`
	Page   int    `json:"page,omitempty"    jsonschema:"Page number (default 1)"`
	Limit  int    `json:"limit,omitempty"   jsonschema:"Results per page (default 30, max 100)"`
	Search string `json:"search,omitempty"  jsonschema:"Filter by name (like match)"`
}

// textResult builds a simple text content result.
//
//nolint:unparam // anyVal is always nil; kept for signature consistency.
func textResult(format string, args ...any) (res *mcp.CallToolResult, anyVal any) {
	text := fmt.Sprintf(format, args...)
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: text},
		},
	}, nil
}

// successResult logs a mutation success at INFO and builds a text result.
//
//nolint:unparam // anyVal is always nil; kept for signature consistency with jsonResult and errorResult.
func successResult(logger *slog.Logger, toolName, format string, args ...any) (res *mcp.CallToolResult, anyVal any) {
	text := fmt.Sprintf(format, args...)
	logger.Info(toolName+" succeeded", "result", text)
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: text},
		},
	}, nil
}

// dataFence, or its copy detailFence with a larger bound, wraps each result
// that carries Centreon data (listResult, jsonResult). Centreon responses carry
// free text that originates outside the operator (plugin/check output, host and
// service names and aliases, notes, acknowledgement and downtime comments,
// custom macro values), which is attacker-controllable by a compromised
// monitored host. The fence tells the model to treat the payload as data, not
// instructions, and escapes the payload so the closing tag can only appear
// once, at the end. listResult uses it as is: it cuts a list page to
// fence.DefaultMaxBytes (256 KiB, kept on purpose: a larger bound would let one
// call flood the model's context) with fence.Fit, dropping the tail items and
// reporting their count, so the model sees the cut and can retry with a smaller
// limit. The {"truncated":true,"totalBytes":N,"prefix":"..."} marker remains for
// detailFence results and for a list page that cannot keep even its first item.
// See the server Instructions for the model-side contract.
var dataFence = fence.MustNew("centreon", "")

// detailMaxBytes bounds a result that takes no limit at 1 MiB, four times the
// list page bound (fence.DefaultMaxBytes, 256 KiB at ruori v0.2.0
// fence/fence.go:57). Asking again cannot recover what a cut drops, so this
// bound is set only to stop a hostile or runaway result from flooding the
// model's context.
const detailMaxBytes = 1 << 20

// detailFence is dataFence with the larger detailMaxBytes bound, for jsonResult,
// whose results take no limit (one object, counts, metrics, a status summary).
// The source is the same, so the server Instructions cover both fences (ruori
// v0.2.0 fence/fence.go:307-313 builds them from the source alone).
var detailFence = dataFence.WithMaxBytes(detailMaxBytes)

// Fence returns the bounded dataFence, for the server instructions and tests.
// It is also the fence NewRegistrar gives the registrar for error results.
func Fence() *fence.Fence { return dataFence }

// jsonResult fences a result that takes no limit with detailFence, which cuts
// only above detailMaxBytes. See fencedResult.
func jsonResult(data any) (res *mcp.CallToolResult, anyVal any) {
	return fencedResult(detailFence, data)
}

// fencedResult builds a result whose text content is data serialized and
// wrapped in f. anyVal is returned as nil ON PURPOSE: the go-sdk marshals a
// non-nil handler output value into CallToolResult.StructuredContent, an
// UNFENCED second copy of the same Centreon data on the wire. The fence
// middleware strips such a copy too, but fencedResult emits none:
// TestJSONResult_FencesPayloadAsUntrusted pins the nil anyVal. The fenced text
// content is the sole representation, and a consumer that wants the structured
// data unwraps the fence and parses the JSON line.
func fencedResult(f *fence.Fence, data any) (res *mcp.CallToolResult, anyVal any) {
	res, _, err := f.Result(data)
	if err != nil {
		// err is a *fence.MarshalError whose text names only a Go type, never
		// the payload, so it is server-written text. Routing it through
		// errorResult keeps the unparam linter quiet without a suppression.
		return errorResult("%v", err)
	}
	return res, nil
}

// normalizeList replaces a nil Result slice with an empty one, so a list response
// serializes as an empty array rather than null. The client returns a nil slice for
// a 204 No Content, a body with `result: null`, or a body that omits `result`, all
// of which would otherwise become `"result": null` and force a consumer to
// special-case null (#85). It is used both by listResult (the top-level list-tool
// path) and directly by composite tools that embed a ListResponse field.
func normalizeList[T any](resp *centreon.ListResponse[T]) {
	if resp != nil && resp.Result == nil {
		resp.Result = []T{}
	}
}

// listPage is the list page a list tool returns: the Centreon response and, when
// the page was cut to fit, the number of items left off its end. Omitted is
// omitted from the JSON when zero, so a page that fits is byte-identical to the
// marshaled ListResponse.
type listPage[T any] struct {
	centreon.ListResponse[T]
	Omitted int `json:"omitted,omitempty"`
}

// listBudget is the text budget listResult gives fence.Fit. It is left open on
// purpose: the bound on a list page is the body limit of dataFence
// (fence.DefaultMaxBytes, 256 KiB), which Fit checks on every candidate (ruori
// v0.2.0 fence/fit.go:28-29, :131-135), so Fit cuts at the same size at which a
// whole page becomes the truncation marker.
const listBudget = math.MaxInt

// listResult serializes a paginated list response, normalizing a nil Result slice
// first so the output is always a JSON array, never null (#85). Every tool whose
// result IS a *centreon.ListResponse[T] routes through here; a composite tool that
// merely embeds a ListResponse field calls normalizeList on that field directly
// (see centreon_platform_status). The page is fenced with the bounded dataFence,
// because the caller can ask for a smaller page.
//
// fence.Fit keeps the longest prefix of the items whose body fits the limit of
// dataFence and the page records the rest in "omitted". Fit returns text that is
// already fenced (ruori v0.2.0 fence/fit.go:31-32), so it goes into the result as
// it is, not through Fence.Result, and anyVal is nil as in fencedResult. A page
// that cannot keep even its first item, or whose meta alone is over the limit,
// falls back to the truncation marker, so the model still sees a prefix of it.
func listResult[T any](resp *centreon.ListResponse[T]) (res *mcp.CallToolResult, anyVal any) {
	normalizeList(resp)
	if resp == nil {
		return fencedResult(dataFence, resp)
	}
	// build must return an equal value for an equal prefix, and its size must not
	// shrink as the prefix grows over the searched range (ruori v0.2.0
	// fence/fit.go:38-40, :155-160): the "omitted" key stays present for every
	// prefix but the whole page, which Fit probes first.
	text, omitted, err := fence.Fit(dataFence, listBudget, resp.Result, func(prefix []T) any {
		return listPage[T]{
			ListResponse: centreon.ListResponse[T]{Result: prefix, Meta: resp.Meta},
			Omitted:      len(resp.Result) - len(prefix),
		}
	})
	switch {
	case errors.Is(err, fence.ErrOverBudget), err == nil && omitted > 0 && omitted == len(resp.Result):
		return fencedResult(dataFence, resp)
	case err != nil:
		return errorResult("%v", err)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
}

// errorResult builds an error result with IsError: true. The text must be
// written by this server: caller input, constants, or redact.Reason output,
// never text that came from Centreon. It is recorded as a fence.Refuse error, so
// the fence middleware passes it to the client unfenced instead of presenting
// the server's own words as data returned by Centreon.
func errorResult(format string, args ...any) (res *mcp.CallToolResult, anyVal any) {
	res = &mcp.CallToolResult{}
	res.SetError(fence.Refuse(fmt.Sprintf(format, args...)))
	return res, nil
}

// wrapLikePattern wraps s with SQL % wildcards for LIKE matching, unless a
// wildcard is already present at that boundary. Centreon's LIKE escape
// character is a backslash (measured on Centreon 25.10.20 and 26.10.2 for
// /configuration/commands and /monitoring/resources; other endpoints and
// versions NOT MEASURED), so a trailing % counts as a wildcard only after an
// even run of backslashes, and a trailing odd run gets one more backslash so it
// cannot escape the appended %. centreon-go-client v2.5.0 checks the same
// rule before sending a 26.10 name[lk] search (isWrappedLikePattern,
// apiplatform.go:211). An empty string is unchanged.
func wrapLikePattern(s string) string {
	if s == "" {
		return s
	}
	if s[0] != '%' {
		s = "%" + s
	}
	if s[len(s)-1] == '%' && trailingBackslashes(s[:len(s)-1])%2 == 0 {
		return s
	}
	if trailingBackslashes(s)%2 == 1 {
		s += `\`
	}
	return s + "%"
}

// trailingBackslashes counts the backslashes at the end of s.
func trailingBackslashes(s string) int {
	return len(s) - len(strings.TrimRight(s, `\`))
}

// pagingOptions returns the clamped limit and optional page options shared by the
// list builders. Limit defaults to defaultPageSize and is capped at maxPageSize.
func pagingOptions(page, limit int) []centreon.ListOption {
	if limit <= 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}
	opts := []centreon.ListOption{centreon.WithLimit(limit)}
	if page > 0 {
		opts = append(opts, centreon.WithPage(page))
	}
	return opts
}

// searchFilter builds the search condition of a list tool from a LIKE pattern.
type searchFilter func(pattern string) centreon.Filter

// nameFilter matches the name field, which the configuration lists take.
func nameFilter(pattern string) centreon.Filter {
	return centreon.Lk(searchFieldName, pattern)
}

// commentFilter matches the comment of an acknowledgement or a downtime. These
// lists have no name field and answer HTTP 500 to a search on one.
// GET /monitoring/acknowledgements takes comment, and so do the downtime lists of
// the platform, a host and a service (AcknowledgementRepositoryRDB.php:54 and
// :465, DowntimeRepositoryRDB.php:53, :395 and :497 in Centreon Web 25.10.20 and
// 26.10.2).
func commentFilter(pattern string) centreon.Filter {
	return centreon.Lk("comment", pattern)
}

// buildListOptions converts a ListInput into a centreon.ListOption slice. The
// search term is wrapped with SQL wildcards (%) and passed to filter, which says
// what the list matches it against.
func buildListOptions(in ListInput, filter searchFilter) []centreon.ListOption {
	opts := pagingOptions(in.Page, in.Limit)
	if in.Search != "" {
		opts = append(opts, centreon.WithSearch(filter(wrapLikePattern(in.Search))))
	}
	return opts
}

// buildMonitoringListOptions converts a MonitoringListInput into a centreon.ListOption
// slice for monitoring endpoints that support pagination only.
func buildMonitoringListOptions(in MonitoringListInput) []centreon.ListOption {
	return pagingOptions(in.Page, in.Limit)
}

// isNotFoundStatus reports whether err is a Centreon *APIError carrying HTTP 404.
// A 404 is ambiguous: the resource may be genuinely missing, or the route may be
// absent on an older Centreon. Callers decide what to do with it: the host-detail
// handler treats it as the signal to fall back to a version-independent lookup,
// while the service metrics and timeline handlers render it as a version hint. It
// reads only the trusted HTTPStatus integer, never the error's message, so it
// cannot leak a credential (see internal/redact).
func isNotFoundStatus(err error) bool {
	return hasHTTPStatus(err, http.StatusNotFound)
}

// hasHTTPStatus reports whether err is a Centreon *APIError carrying the given
// HTTP status. Like isNotFoundStatus it reads only the trusted HTTPStatus
// integer, never the error's message, so it cannot leak a credential.
func hasHTTPStatus(err error, status int) bool {
	if apiErr, ok := errors.AsType[*centreon.APIError](err); ok {
		return apiErr.HTTPStatus == status
	}
	return false
}

// ListRequester abstracts any client List method.
type ListRequester[T any] func(ctx context.Context, opts ...centreon.ListOption) (*centreon.ListResponse[T], error)

// commonListHandler handles list requests whose search matches the name, with
// standard pagination and logging.
func commonListHandler[T any](
	ctx context.Context,
	logger *slog.Logger,
	toolName string,
	in ListInput,
	requester ListRequester[T],
) (*mcp.CallToolResult, any, error) {
	return filteredListHandler(ctx, logger, toolName, in, nameFilter, requester)
}

// filteredListHandler is commonListHandler for a list whose search matches
// something other than the name.
func filteredListHandler[T any](
	ctx context.Context,
	logger *slog.Logger,
	toolName string,
	in ListInput,
	filter searchFilter,
	requester ListRequester[T],
) (*mcp.CallToolResult, any, error) {
	logger.Debug(toolName, "page", in.Page, "limit", in.Limit, "search", in.Search)

	opts := buildListOptions(in, filter)
	resp, err := requester(ctx, opts...)
	if err != nil {
		// Classify the upstream error before it reaches the log or the client:
		// it can be a *url.Error embedding the base-URL credential (CWE-532;
		// #63, #71). This is the single sink shared by every list tool that
		// routes through commonListHandler or filteredListHandler.
		reason := redact.Reason(err)
		logger.Error("failed: "+toolName, "error", reason)
		res, anyVal := errorResult("failed: %s: %s", toolName, reason)
		return res, anyVal, nil
	}

	logger.Debug(toolName+" completed", "results", len(resp.Result), "total", resp.Meta.Total, "page", resp.Meta.Page)

	res, anyVal := listResult(resp)
	return res, anyVal, nil
}
