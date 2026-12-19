package tools

import (
	"context"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/internal/redact"
	"github.com/tphakala/ruori/policy"
)

// RegisterConnectionTools registers all connection tools. host is the
// credential-redacted Centreon host named in the success result; the caller
// supplies it already redacted (see RegisterAll).
func RegisterConnectionTools(s *policy.Registrar, client *centreon.Client, logger *slog.Logger, host string) {
	addTool(s, policy.Read, &mcp.Tool{
		Name:        "centreon_connection_test",
		Description: "Verify that the configured Centreon API credentials authenticate and the API is reachable with a lightweight read of the current user's allowed actions, which any authenticated API user may call. On success the result names the connected Centreon host, with any embedded credentials redacted, or reports the literal (redacted host) when the configured URL is shaped so that the host cannot be identified without risking exposure of a credential, or when its IPv6 zone uses characters other than ASCII letters, digits, hyphen, period, underscore and tilde. Takes no arguments; call this first to confirm connectivity before using other tools. Read-only.",
		Annotations: readOnlyTool("Test connection"),
	}, connectionTestHandler(client, logger, host))
}

func connectionTestHandler(client *centreon.Client, logger *slog.Logger, host string) func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, any, error) {
	return connectionTestHandlerFn(client.CurrentUser.GetACLActions, logger, host)
}

// connectionTestHandlerFn builds the connection-test handler from the
// credential probe as a function value, so it is unit-testable without a live
// client. host is the already-redacted display host named on success; it is
// never included on the failure path, and no credential ever reaches it.
func connectionTestHandlerFn(probe func(context.Context) (*centreon.ACLActions, error), logger *slog.Logger, host string) func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		ctx = centreon.WithToolName(ctx, "centreon_connection_test")
		logger.Debug("centreon_connection_test")
		_, err := probe(ctx)
		if err != nil {
			// Classify the error before it reaches the log or the client: an
			// upstream *url.Error can embed the base-URL credential (CWE-532;
			// #63, #71), and neither sink may carry it.
			reason := redact.Reason(err)
			logger.Error("failed: centreon_connection_test", "error", reason)
			res, anyVal := errorResult("connection failed: %s", reason)
			return res, anyVal, nil
		}
		res, anyVal := textResult("Connection successful (host: %s)", host)
		return res, anyVal, nil
	}
}
