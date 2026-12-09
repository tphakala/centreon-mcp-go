package tools

import (
	"slices"
	"strings"
	"testing"

	centreon "github.com/tphakala/centreon-go-client/v2"
)

// keepPW is the stored password macro PW as ToMacro returns it (value masked).
func keepPW(desc string) centreon.Macro {
	return centreon.Macro{Name: "PW", IsPassword: true, KeepStoredPassword: true, Description: desc}
}

// mergeCase is one row of TestMergeMacros.
type mergeCase struct {
	name          string
	current       []centreon.Macro
	set           []SetMacroInput
	remove        []string
	want          []centreon.Macro
	wantChanged   bool
	wantNotDirect []string
	wantErr       string
}

func TestMergeMacros(t *testing.T) {
	tests := []mergeCase{
		{
			name:        "upsert is case insensitive and keeps the stored name",
			current:     []centreon.Macro{{Name: "HOSTVAR", Value: "old", Description: "d"}},
			set:         []SetMacroInput{{Name: "hostvar", Value: new("new")}},
			want:        []centreon.Macro{{Name: "HOSTVAR", Value: "new", Description: "d"}},
			wantChanged: true,
		},
		{
			name:        "a new macro is appended after the existing ones",
			current:     []centreon.Macro{{Name: "A", Value: "1"}, {Name: "B", Value: "2"}},
			set:         []SetMacroInput{{Name: "NEW", Value: new("x"), Description: new("why")}},
			want:        []centreon.Macro{{Name: "A", Value: "1"}, {Name: "B", Value: "2"}, {Name: "NEW", Value: "x", Description: "why"}},
			wantChanged: true,
		},
		{
			name:        "remove a direct macro",
			current:     []centreon.Macro{{Name: "A", Value: "1"}, {Name: "B", Value: "2"}},
			remove:      []string{"b"},
			want:        []centreon.Macro{{Name: "A", Value: "1"}},
			wantChanged: true,
		},
		{
			name:          "remove of a non-direct name is reported and changes nothing",
			current:       []centreon.Macro{{Name: "A", Value: "1"}},
			remove:        []string{"ZZ"},
			want:          []centreon.Macro{{Name: "A", Value: "1"}},
			wantNotDirect: []string{"ZZ"},
		},
		{
			name:        "duplicate remove names collapse",
			current:     []centreon.Macro{{Name: "A", Value: "1"}, {Name: "B", Value: "2"}},
			remove:      []string{"a", "A"},
			want:        []centreon.Macro{{Name: "B", Value: "2"}},
			wantChanged: true,
		},
		{
			name:        "an untouched password stays keep while another macro changes",
			current:     []centreon.Macro{keepPW(""), {Name: "A", Value: "1"}},
			set:         []SetMacroInput{{Name: "A", Value: new("2")}},
			want:        []centreon.Macro{keepPW(""), {Name: "A", Value: "2"}},
			wantChanged: true,
		},
		{
			name:        "description only change on a password keeps the stored value",
			current:     []centreon.Macro{keepPW("old")},
			set:         []SetMacroInput{{Name: "pw", Description: new("new")}},
			want:        []centreon.Macro{keepPW("new")},
			wantChanged: true,
		},
		{
			name:    "password to plain without a value is rejected",
			current: []centreon.Macro{keepPW("")},
			set:     []SetMacroInput{{Name: "PW", IsPassword: new(false)}},
			wantErr: `setMacros: macro "PW": the stored password cannot be converted to a plain macro without a new non-empty value`,
		},
		{
			name:        "password to plain with a new value is accepted",
			current:     []centreon.Macro{keepPW("")},
			set:         []SetMacroInput{{Name: "PW", IsPassword: new(false), Value: new("visible")}},
			want:        []centreon.Macro{{Name: "PW", Value: "visible"}},
			wantChanged: true,
		},
		{
			name:        "plain to password without a value carries the known value",
			current:     []centreon.Macro{{Name: "A", Value: "known"}},
			set:         []SetMacroInput{{Name: "A", IsPassword: new(true)}},
			want:        []centreon.Macro{{Name: "A", Value: "known", IsPassword: true}},
			wantChanged: true,
		},
		{
			name:    "plain macro with an empty value cannot become a password without a value",
			current: []centreon.Macro{{Name: "A", Value: ""}},
			set:     []SetMacroInput{{Name: "A", IsPassword: new(true)}},
			wantErr: `setMacros: macro "A": a password macro needs a non-empty value`,
		},
		{
			name:        "a new password macro with a value",
			current:     nil,
			set:         []SetMacroInput{{Name: "P", Value: new("s3"), IsPassword: new(true)}},
			want:        []centreon.Macro{{Name: "P", Value: "s3", IsPassword: true}},
			wantChanged: true,
		},
		{
			name:    "a new macro without a value is rejected",
			current: []centreon.Macro{{Name: "A", Value: "1"}},
			set:     []SetMacroInput{{Name: "NEW"}},
			wantErr: `setMacros: macro "NEW": a new macro needs a value`,
		},
		{
			name:    "a new password macro with an empty value is rejected",
			set:     []SetMacroInput{{Name: "P", Value: new(""), IsPassword: new(true)}},
			wantErr: `setMacros: macro "P": a password macro needs a non-empty value`,
		},
		{
			name:    "an explicit empty value on a stored password is rejected",
			current: []centreon.Macro{keepPW("")},
			set:     []SetMacroInput{{Name: "PW", Value: new("")}},
			wantErr: `setMacros: macro "PW": a stored password cannot be replaced by an empty value`,
		},
		{
			name:    "an explicit empty plain value on a stored password is rejected",
			current: []centreon.Macro{keepPW("")},
			set:     []SetMacroInput{{Name: "PW", IsPassword: new(false), Value: new("")}},
			wantErr: `setMacros: macro "PW": a stored password cannot be replaced by an empty value`,
		},
		{
			name:    "an empty value turning a plain macro into a password is rejected",
			current: []centreon.Macro{{Name: "A", Value: "1"}},
			set:     []SetMacroInput{{Name: "A", Value: new(""), IsPassword: new(true)}},
			wantErr: `setMacros: macro "A": a password macro needs a non-empty value`,
		},
		{
			name:    "a duplicate set name differing in case is rejected",
			current: []centreon.Macro{{Name: "A", Value: "1"}},
			set:     []SetMacroInput{{Name: "A", Value: new("2")}, {Name: "a", Value: new("3")}},
			wantErr: `setMacros: macro "a" is listed more than once`,
		},
		{
			name:    "set and remove naming the same macro is rejected",
			current: []centreon.Macro{{Name: "A", Value: "1"}},
			set:     []SetMacroInput{{Name: "A", Value: new("2")}},
			remove:  []string{"a"},
			wantErr: `macro "a" is in both setMacros and removeMacros`,
		},
		{
			name:    "a blank set name is rejected",
			set:     []SetMacroInput{{Name: "  ", Value: new("x")}},
			wantErr: "setMacros: a macro name must not be empty",
		},
		{
			name:    "a blank remove name is rejected",
			remove:  []string{""},
			wantErr: "removeMacros: a macro name must not be empty",
		},
		{
			name:    "setting the values already stored changes nothing",
			current: []centreon.Macro{{Name: "A", Value: "1", Description: "d"}, keepPW("")},
			set: []SetMacroInput{
				{Name: "a", Value: new("1"), Description: new("d")},
				{Name: "pw", IsPassword: new(true)},
			},
			want: []centreon.Macro{{Name: "A", Value: "1", Description: "d"}, keepPW("")},
		},
		{
			name:        "a re-sent password value always counts as a change",
			current:     []centreon.Macro{keepPW("")},
			set:         []SetMacroInput{{Name: "PW", Value: new("same-as-before")}},
			want:        []centreon.Macro{{Name: "PW", Value: "same-as-before", IsPassword: true}},
			wantChanged: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { runMergeCase(t, &tc) })
	}
}

func runMergeCase(t *testing.T, tc *mergeCase) {
	t.Helper()
	before := slices.Clone(tc.current)
	err := validateMacroEdits(tc.set, tc.remove)
	var plan macroPlan
	if err == nil {
		plan, err = mergeMacros(tc.current, tc.set, tc.remove)
	}
	if !slices.Equal(tc.current, before) {
		t.Fatalf("mergeMacros mutated its current slice: %+v, was %+v", tc.current, before)
	}
	if tc.wantErr != "" {
		if err == nil {
			t.Fatalf("want error %q, got none (merged %+v)", tc.wantErr, plan.merged)
		}
		if !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("error = %q, want it to contain %q", err.Error(), tc.wantErr)
		}
		return
	}
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(plan.merged, tc.want) {
		t.Errorf("merged = %+v, want %+v", plan.merged, tc.want)
	}
	if plan.changed != tc.wantChanged {
		t.Errorf("changed = %v, want %v", plan.changed, tc.wantChanged)
	}
	if !slices.Equal(plan.notDirect, tc.wantNotDirect) {
		t.Errorf("notDirect = %v, want %v", plan.notDirect, tc.wantNotDirect)
	}
}

// storedAfter simulates what Centreon keeps and the detail GET returns after a
// write: names are upper-cased, and a password macro comes back masked, which
// ToMacro turns into a KeepStoredPassword macro.
func storedAfter(merged []centreon.Macro) []centreon.Macro {
	out := make([]centreon.Macro, 0, len(merged))
	for _, m := range merged {
		m.Name = strings.ToUpper(m.Name)
		if m.IsPassword {
			m.Value = ""
			m.KeepStoredPassword = true
		}
		out = append(out, m)
	}
	return out
}

// TestMergeMacros_IdempotentAcrossRuns pins the idempotence the updateTool hint
// promises: after one edit is applied and read back from storage, repeating the
// same edit reports no change, so the macros key is not sent again. A merge that
// compared names case-sensitively, or treated a masked password as different from
// its Keep form, turns this red.
func TestMergeMacros_IdempotentAcrossRuns(t *testing.T) {
	current := []centreon.Macro{{Name: "A", Value: "1", Description: "d"}, keepPW("pw desc"), {Name: "B", Value: "2"}}
	edits := []struct {
		name   string
		set    []SetMacroInput
		remove []string
	}{
		{"add a plain macro and a description", []SetMacroInput{{Name: "new", Value: new("x"), Description: new("n")}, {Name: "a", Description: new("e")}}, nil},
		{"remove a direct and a non-direct macro", nil, []string{"b", "nope"}},
		{"convert a plain macro to a password without a value", []SetMacroInput{{Name: "a", IsPassword: new(true)}}, nil},
		{"describe the stored password", []SetMacroInput{{Name: "pw", Description: new("rotated")}}, nil},
	}
	for _, e := range edits {
		t.Run(e.name, func(t *testing.T) {
			first, err := mergeMacros(current, e.set, e.remove)
			if err != nil {
				t.Fatalf("first run: %v", err)
			}
			if !first.changed {
				t.Fatal("first run reported no change; the edit does not exercise the merge")
			}
			stored := storedAfter(first.merged)
			second, err := mergeMacros(stored, e.set, e.remove)
			if err != nil {
				t.Fatalf("second run: %v", err)
			}
			if second.changed {
				t.Errorf("second run reported a change against the stored state: %+v", second.merged)
			}
			if !slices.Equal(second.merged, stored) {
				t.Errorf("second run output = %+v, want the stored state %+v", second.merged, stored)
			}
		})
	}
}

// TestMacroEditNotes pins the success-text suffix: it names each requested macro
// once, separates removed names from non-direct ones, never lists a value, and
// reports set and removed names only when the merge changed something.
func TestMacroEditNotes(t *testing.T) {
	set := []SetMacroInput{{Name: "NEW", Value: new("do-not-print")}}
	remove := []string{"b", "B", "zz"}
	plan, err := mergeMacros([]centreon.Macro{{Name: "B", Value: "1"}}, set, remove)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	c := macroEditCall{kind: "host", set: set, remove: remove}

	got := c.notes(&plan)
	want := "; macros set: NEW; macros removed: b; not defined directly on the host, nothing removed: zz (it may be inherited from a template, which this tool does not change)"
	if got != want {
		t.Errorf("changed notes =\n%s\nwant\n%s", got, want)
	}

	c.kind = "service"
	got = c.notes(&macroPlan{notDirect: []string{"zz"}})
	want = "; not defined directly on the service, nothing removed: zz (it may be inherited from a template, which this tool does not change)"
	if got != want {
		t.Errorf("unchanged notes =\n%s\nwant\n%s", got, want)
	}
}
