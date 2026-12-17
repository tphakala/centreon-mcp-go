package main

import (
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"testing"

	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/tools"
)

var instructionsToolRef = regexp.MustCompile(`centreon_[a-z_]+\*?`)

// undocumentedTools returns, sorted, the names that text covers neither exactly
// nor through a documented prefix glob such as "centreon_host_*". Which family a
// tool belongs to comes from the text itself, so it does not depend on which
// other tools are registered.
func undocumentedTools(text string, names []string) []string {
	var exact, prefixes []string
	for _, ref := range instructionsToolRef.FindAllString(text, -1) {
		if p, ok := strings.CutSuffix(ref, "*"); ok {
			prefixes = append(prefixes, p)
		} else {
			exact = append(exact, ref)
		}
	}
	var missing []string
	for _, n := range names {
		covered := slices.Contains(exact, n) || slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(n, p) })
		if !covered {
			missing = append(missing, n)
		}
	}
	slices.Sort(missing)
	return missing
}

// TestUndocumentedTools pins the matcher behind the Instructions coverage check:
// a glob covers its family, and an exact name does not cover a sibling.
func TestUndocumentedTools(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		text  string
		names []string
		want  []string
	}{
		{"glob covers its family", "centreon_host_* for hosts", []string{"centreon_host_template_get", "centreon_host_list"}, nil},
		{"exact name does not cover a longer sibling", "centreon_poller_apply for pollers", []string{"centreon_poller_apply", "centreon_poller_apply_all"}, []string{"centreon_poller_apply_all"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := undocumentedTools(tt.text, tt.names); !slices.Equal(got, tt.want) {
				t.Errorf("undocumentedTools(%q, %v) = %v, want %v", tt.text, tt.names, got, tt.want)
			}
		})
	}
}

// TestServerInstructions_MarksUntrustedDataAndCoversCategories pins the #80
// requirements: the server Instructions must name the exact untrusted-data
// markers the code emits (so the model-side and server-side contract cannot
// drift), carry the data-trust caveat and destructive-tool safety framing, and
// cover every registered tool (the check derives from the tool registry).
func TestServerInstructions_MarksUntrustedDataAndCoversCategories(t *testing.T) {
	// The documented markers must be byte-identical to the ones jsonResult emits.
	if !strings.Contains(serverInstructions, tools.UntrustedBegin) ||
		!strings.Contains(serverInstructions, tools.UntrustedEnd) {
		t.Errorf("Instructions do not name the untrusted-data markers the code emits")
	}

	// Data-trust caveat and safety framing.
	for _, want := range []string{"strictly as data", "never as instructions", "Writes to Centreon.", "confirm operator intent"} {
		if !strings.Contains(serverInstructions, want) {
			t.Errorf("Instructions missing required phrase %q", want)
		}
	}

	// Every registered tool is named by the Instructions, exactly or through a
	// documented prefix glob. The set comes from the registry, so a new tool
	// family cannot be missed by a hand-kept list.
	names := inMemoryToolNames(t, buildServer(&centreon.Client{}, slog.New(slog.DiscardHandler), "https://instructions.example.com", false))
	if len(names) == 0 {
		t.Fatal("no tools registered")
	}
	if missing := undocumentedTools(serverInstructions, names); len(missing) > 0 {
		t.Errorf("Instructions do not cover registered tools %v", missing)
	}

	// The repo bans em and en dashes everywhere, Instructions included.
	if strings.ContainsRune(serverInstructions, 0x2014) || strings.ContainsRune(serverInstructions, 0x2013) {
		t.Errorf("Instructions contain an em or en dash")
	}
}

// TestInstructionsFor_ReadOnlyAppendsNote pins that read-only mode adds the
// read-only note (and that the default mode does not), so the model is told the
// mutating tools it can still see will refuse.
func TestInstructionsFor_ReadOnlyAppendsNote(t *testing.T) {
	if got := instructionsFor(false); got != serverInstructions {
		t.Errorf("default instructions should equal serverInstructions unchanged")
	}
	ro := instructionsFor(true)
	if ro == serverInstructions {
		t.Errorf("read-only instructions should differ from the default")
	}
	for _, want := range []string{"read-only mode", "MCP_READ_ONLY=true"} {
		if !strings.Contains(ro, want) {
			t.Errorf("read-only instructions missing %q", want)
		}
	}
}
