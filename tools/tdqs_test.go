package tools

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/ruori/mcptest"
)

// checkReadWriteMarker requires the description to end with "Read-only." for a
// tool annotated read-only and with "Writes to Centreon." for any other tool, so
// the description never contradicts the annotation, a TDQS hard-gate failure.
func checkReadWriteMarker(tool *mcp.Tool) error {
	if tool.Annotations == nil {
		return errors.New("missing annotations")
	}
	endsRead := strings.HasSuffix(tool.Description, "Read-only.")
	endsWrite := strings.HasSuffix(tool.Description, "Writes to Centreon.")
	switch {
	case !endsRead && !endsWrite:
		return errors.New("description missing Read-only./Writes to Centreon. marker")
	case tool.Annotations.ReadOnlyHint && endsWrite:
		return errors.New("readOnly tool claims Writes to Centreon")
	case !tool.Annotations.ReadOnlyHint && endsRead:
		return errors.New("write tool claims Read-only")
	}
	return nil
}

// checkNoDashes rejects an em or en dash in the description or the annotation
// title; the repo bans them in text.
func checkNoDashes(tool *mcp.Tool) error {
	fields := []string{tool.Description}
	if tool.Annotations != nil {
		fields = append(fields, tool.Annotations.Title)
	}
	for _, field := range fields {
		if strings.ContainsAny(field, "\u2013\u2014") {
			return fmt.Errorf("contains an em or en dash: %q", field)
		}
	}
	return nil
}

// TestToolQuality_RegisteredTools lints every registered tool with mcptest. The
// options pin the repo's conventions: no output schema, an explicit false
// DestructiveHint on read tools, a title in the annotations, and the read/write
// description marker.
// A zero-value client is enough because registration only binds handlers;
// listing never calls them.
func TestToolQuality_RegisteredTools(t *testing.T) {
	const wantTools = 108

	r := NewRegistrar(&centreon.Client{}, nil, "https://tdqs.example.com", false)
	registered, err := r.Tools(t.Context())
	if err != nil {
		t.Fatalf("listing tools: %v", err)
	}
	if len(registered) < wantTools {
		t.Errorf("expected at least %d registered tools, got %d", wantTools, len(registered))
	}
	for _, f := range mcptest.Lint(registered,
		mcptest.OutputSchema(mcptest.SchemaForbidden),
		mcptest.ReadDestructiveHint(mcptest.HintFalse),
		mcptest.TitleIn(mcptest.TitleAnnotations),
		mcptest.Check("rw-marker", checkReadWriteMarker),
		mcptest.Check("no-dashes", checkNoDashes),
	) {
		t.Error(f)
	}
}

// TestToolGolden_FullAccess pins the whole tool surface a full-access server
// lists: names, titles, descriptions, annotations and input schemas, with no
// output schemas. The lint above checks rules; this test fails on any change to
// what a client sees, so a refactor of the registration helpers has to leave
// the golden file untouched. After an intended change, refresh it with
// MCPTEST_UPDATE_GOLDEN=1 go test ./tools -run TestToolGolden_FullAccess and
// review the diff like code.
func TestToolGolden_FullAccess(t *testing.T) {
	r := NewRegistrar(&centreon.Client{}, nil, "https://golden.example.com", false)
	registered, err := r.Tools(t.Context())
	if err != nil {
		t.Fatalf("listing tools: %v", err)
	}
	mcptest.AssertGolden(t, registered, filepath.Join("testdata", "tools.golden.json"))
}
