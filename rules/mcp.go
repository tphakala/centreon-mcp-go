//go:build ruleguard

package gorules

import "github.com/quasilyte/go-ruleguard/dsl"

// ToolAddedOutsideRegistrar flags a tool added to an MCP server directly. Every
// tool goes through policy.AddTool (tools.addTool), so the access policy, the
// annotation check and the seal see it.
func ToolAddedOutsideRegistrar(m dsl.Matcher) {
	m.Import("github.com/modelcontextprotocol/go-sdk/mcp")

	m.Match(`mcp.AddTool($*_)`, `mcp.AddTool[$_]($*_)`, `mcp.AddTool[$_, $_]($*_)`).
		Report(`add tools with policy.AddTool through the tools registrar, not mcp.AddTool`)

	m.Match(`$s.AddTool($*_)`).
		Where(m["s"].Type.Is("*mcp.Server")).
		Report(`add tools with policy.AddTool through the tools registrar, not Server.AddTool`)
}
