package main

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"testing"

	centreon "github.com/tphakala/centreon-go-client/v2"
	"github.com/tphakala/centreon-mcp-go/v2/tools"
	"github.com/tphakala/ruori/mcptest"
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

// staleToolRefs returns, sorted, the tool references in text that match no name:
// an exact name that is not in names, and a prefix glob such as
// "centreon_resource_*" that no name starts with. It is the inverse of
// undocumentedTools, so text that names a tool the mode hides is flagged.
func staleToolRefs(text string, names []string) []string {
	var stale []string
	for _, ref := range instructionsToolRef.FindAllString(text, -1) {
		prefix, isGlob := strings.CutSuffix(ref, "*")
		matches := slices.ContainsFunc(names, func(n string) bool {
			if isGlob {
				return strings.HasPrefix(n, prefix)
			}
			return n == ref
		})
		if !matches {
			stale = append(stale, ref)
		}
	}
	slices.Sort(stale)
	return stale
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

// TestStaleToolRefs pins the matcher behind the reverse coverage check: text may
// not name a tool, or a family glob, that the mode does not expose.
func TestStaleToolRefs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		text  string
		names []string
		want  []string
	}{
		{"glob with a match is current", "centreon_host_* for hosts", []string{"centreon_host_list"}, nil},
		{"exact name that is exposed is current", "centreon_server_list lists pollers", []string{"centreon_server_list"}, nil},
		{"glob matching no exposed tool is stale", "centreon_resource_* for live resources", []string{"centreon_host_list"}, []string{"centreon_resource_*"}},
		{"exact name not exposed is stale", "centreon_poller_apply pushes configuration", []string{"centreon_poller_apply_all"}, []string{"centreon_poller_apply"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := staleToolRefs(tt.text, tt.names); !slices.Equal(got, tt.want) {
				t.Errorf("staleToolRefs(%q, %v) = %v, want %v", tt.text, tt.names, got, tt.want)
			}
		})
	}
}

// TestInstructionsFor_CoverExposedToolsOnly pins the instructions against the
// tools each mode exposes: every exposed tool is named by an exact name or a
// family glob, no name or glob refers to a hidden tool, the fence and truncation
// sentences are present, and only the full mode carries the write-safety text.
func TestInstructionsFor_CoverExposedToolsOnly(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("readOnly=%v", readOnly), func(t *testing.T) {
			names := tools.NewRegistrar(&centreon.Client{}, slog.New(slog.DiscardHandler), "https://instructions.example.com", readOnly).Exposed()
			if len(names) == 0 {
				t.Fatal("no tools exposed")
			}
			checkInstructionsCoverage(t, instructionsFor(readOnly), names)
			checkInstructionsPhrases(t, instructionsFor(readOnly), readOnly)
		})
	}
}

// checkInstructionsCoverage fails when text leaves an exposed tool undocumented
// or names a tool the mode does not expose.
func checkInstructionsCoverage(t *testing.T, text string, names []string) {
	t.Helper()
	if missing := undocumentedTools(text, names); len(missing) > 0 {
		t.Errorf("instructions do not cover exposed tools %v", missing)
	}
	if stale := staleToolRefs(text, names); len(stale) > 0 {
		t.Errorf("instructions name tools this mode does not expose: %v", stale)
	}
}

// checkInstructionsPhrases fails when text lacks a sentence every mode needs, or
// when the write-safety text appears in read-only mode or is missing otherwise.
func checkInstructionsPhrases(t *testing.T, text string, readOnly bool) {
	t.Helper()
	for _, want := range []string{tools.Fence().Instructions(), dataTrustInstructions, truncationInstructions} {
		if !strings.Contains(text, want) {
			t.Errorf("instructions missing %q", want)
		}
	}
	// The repo bans em and en dashes everywhere, Instructions included.
	if strings.ContainsAny(text, "\u2013\u2014") {
		t.Errorf("instructions contain an em or en dash")
	}
	hasSafety := strings.Contains(text, "Writes to Centreon.") && strings.Contains(text, "confirm operator intent")
	if hasSafety == readOnly {
		t.Errorf("safety text present = %v, want %v", hasSafety, !readOnly)
	}
	if readOnly && !strings.Contains(text, "MCP_READ_ONLY=true") {
		t.Errorf("read-only instructions do not name MCP_READ_ONLY=true")
	}
}

// TestToolQuality_ServerListsExposedTools pins the wiring of buildServer: a
// server built for each mode lists exactly the tools that mode exposes and
// carries the instructions for that mode. The expected names are derived from
// the annotations of a full registrar, not from the mode mapping under test.
// The seal itself is not observable here (a hidden tool is never installed, so it
// is absent with or without the seal); ruori's own tests pin the seal.
func TestToolQuality_ServerListsExposedTools(t *testing.T) {
	const host = "https://quality.example.com"
	discard := slog.New(slog.DiscardHandler)
	all, err := tools.NewRegistrar(&centreon.Client{}, discard, host, false).Tools(t.Context())
	if err != nil {
		t.Fatalf("listing tools: %v", err)
	}
	for _, readOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("readOnly=%v", readOnly), func(t *testing.T) {
			var want []string
			for _, tool := range all {
				if !readOnly || (tool.Annotations != nil && tool.Annotations.ReadOnlyHint) {
					want = append(want, tool.Name)
				}
			}
			if len(want) == 0 {
				t.Fatal("no tools expected")
			}
			s := buildServer(&centreon.Client{}, discard, host, readOnly)
			mcptest.AssertTools(t, s, mcptest.ExpectNames(want...))
			if got := mcptest.Connect(t, s).InitializeResult().Instructions; got != instructionsFor(readOnly) {
				t.Errorf("server instructions differ from instructionsFor(%v):\n got: %q\nwant: %q", readOnly, got, instructionsFor(readOnly))
			}
		})
	}
}
