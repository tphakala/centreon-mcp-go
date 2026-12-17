package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

// checkToolTDQS asserts the tier-A invariants for one tool: a substantive
// description, annotations carrying a title, no em or en dashes, and a trailing
// read/write marker consistent with the readOnly hint (so the description never
// contradicts the annotation, a TDQS hard-gate failure).
func checkToolTDQS(t *testing.T, tool *mcp.Tool) {
	t.Helper()
	const (
		minDescLen      = 40
		emDash     rune = 0x2014
		enDash     rune = 0x2013
	)
	name := tool.Name

	if len(strings.TrimSpace(tool.Description)) < minDescLen {
		t.Errorf("%s: description too short to be specific: %q", name, tool.Description)
	}
	if tool.Annotations == nil {
		t.Errorf("%s: missing annotations", name)
		return
	}
	if strings.TrimSpace(tool.Annotations.Title) == "" {
		t.Errorf("%s: missing annotation title", name)
	}
	for _, field := range []string{tool.Description, tool.Annotations.Title} {
		if strings.ContainsRune(field, emDash) || strings.ContainsRune(field, enDash) {
			t.Errorf("%s: contains em/en dash: %q", name, field)
		}
	}

	// jsonschema-go has no enum tag syntax: an "enum=" fragment in a struct tag
	// is copied into the description verbatim instead of producing an enum.
	if schema, err := json.Marshal(tool.InputSchema); err != nil {
		t.Errorf("%s: marshal input schema: %v", name, err)
	} else if strings.Contains(string(schema), "enum=") {
		t.Errorf("%s: input schema contains literal enum= text: %s", name, schema)
	}

	readOnly := tool.Annotations.ReadOnlyHint
	endsRead := strings.HasSuffix(tool.Description, "Read-only.")
	endsWrite := strings.HasSuffix(tool.Description, "Writes to Centreon.")
	switch {
	case !endsRead && !endsWrite:
		t.Errorf("%s: description missing Read-only./Writes to Centreon. marker", name)
	case readOnly && endsWrite:
		t.Errorf("%s: readOnly tool claims Writes to Centreon", name)
	case !readOnly && endsRead:
		t.Errorf("%s: write tool claims Read-only", name)
	}
}

// TestTDQS_ToolDefinitionsQuality lists every registered tool over a real
// in-memory MCP session (confirming annotations serialize end to end) and
// checks the tier-A invariants on each. A zero-value client is enough because
// registration only binds handler method values; tools/list never calls them.
func TestTDQS_ToolDefinitionsQuality(t *testing.T) {
	const wantTools = 100

	ctx := t.Context()

	s := mcp.NewServer(&mcp.Implementation{Name: "centreon-mcp-go", Version: "test"}, nil)
	RegisterAll(s, &centreon.Client{}, nil, "https://tdqs.example.com", false)

	cs := connectServerSession(t, ctx, s)

	count := 0
	for tool, iterErr := range cs.Tools(ctx, nil) {
		if iterErr != nil {
			t.Fatalf("listing tools: %v", iterErr)
		}
		count++
		checkToolTDQS(t, tool)
	}

	if count < wantTools {
		t.Errorf("expected at least %d registered tools, got %d", wantTools, count)
	}
}
