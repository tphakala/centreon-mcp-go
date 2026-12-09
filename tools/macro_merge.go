package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	centreon "github.com/tphakala/centreon-go-client/v2"
)

// SetMacroInput is one entry of setMacros on the host and service update tools.
// Only name is required for an existing macro; the other fields are applied when
// present and left as stored when omitted.
type SetMacroInput struct {
	Name        string  `json:"name"                  jsonschema:"Macro name. Matched case-insensitively against the macros defined directly on the resource"`
	Value       *string `json:"value,omitempty"       jsonschema:"New value. Required for a new macro. Omit it to keep the stored value; for a password macro omitting it keeps the stored password"`
	IsPassword  *bool   `json:"isPassword,omitempty"  jsonschema:"Whether the value is a password. Omit to keep the current setting. Turning a stored password into a plain macro needs a new value"`
	Description *string `json:"description,omitempty" jsonschema:"Macro description. Omit to keep the current description"`
}

// macroKey upper-cases a macro name for matching. Centreon upper-cases macro names
// with mb_strtoupper (Macro/Domain/Model/Macro.php:66 and
// Host/Application/UseCase/PartialUpdateHost/HostMacroFactory.php:51, develop
// branch at 9165df98), so matching is case-insensitive. strings.ToUpper differs
// from it for a few non-ASCII letters; whether that matters is NOT MEASURED.
func macroKey(name string) string { return strings.ToUpper(name) }

// validateMacroEdits rejects input that is wrong regardless of what is stored:
// blank names, a name listed twice in set (case-insensitively), and a name in both
// set and remove. Duplicates inside remove are not an error; mergeMacros collapses
// them. The messages carry only caller-supplied names.
func validateMacroEdits(set []SetMacroInput, remove []string) error {
	seen := make(map[string]bool, len(set))
	for _, s := range set {
		if strings.TrimSpace(s.Name) == "" {
			return errors.New("setMacros: a macro name must not be empty")
		}
		k := macroKey(s.Name)
		if seen[k] {
			return fmt.Errorf("setMacros: macro %q is listed more than once", s.Name)
		}
		seen[k] = true
	}
	for _, name := range remove {
		if strings.TrimSpace(name) == "" {
			return errors.New("removeMacros: a macro name must not be empty")
		}
		if seen[macroKey(name)] {
			return fmt.Errorf("macro %q is in both setMacros and removeMacros", name)
		}
	}
	return nil
}

func setMacroErr(name, msg string) error {
	return fmt.Errorf("setMacros: macro %q: %s", name, msg)
}

// applySetMacro applies one set entry to a macro that already exists directly on
// the resource. A stored password (KeepStoredPassword) is never overwritten unless
// the caller supplies a new non-empty value, and it cannot become a plain macro
// without one because the stored value cannot be read back.
func applySetMacro(m *centreon.Macro, s SetMacroInput) error {
	password := m.IsPassword
	if s.IsPassword != nil {
		password = *s.IsPassword
	}
	switch {
	case s.Value != nil:
		if password && *s.Value == "" {
			if m.KeepStoredPassword {
				return setMacroErr(s.Name, "omit value to keep the stored password")
			}
			return setMacroErr(s.Name, "a password macro needs a non-empty value")
		}
		m.Value, m.KeepStoredPassword = *s.Value, false
	case m.KeepStoredPassword && !password:
		return setMacroErr(s.Name, "the stored password cannot be converted to a plain macro without a new value")
	}
	m.IsPassword = password
	if s.Description != nil {
		m.Description = *s.Description
	}
	return nil
}

// newMacroFromInput builds a macro that does not exist yet. It needs a value, and
// a password macro needs a non-empty one.
func newMacroFromInput(s SetMacroInput) (centreon.Macro, error) {
	if s.Value == nil {
		return centreon.Macro{}, setMacroErr(s.Name, "a new macro needs a value")
	}
	m := centreon.Macro{Name: s.Name, Value: *s.Value}
	if s.IsPassword != nil {
		m.IsPassword = *s.IsPassword
	}
	if m.IsPassword && m.Value == "" {
		return centreon.Macro{}, setMacroErr(s.Name, "a password macro needs a non-empty value")
	}
	if s.Description != nil {
		m.Description = *s.Description
	}
	return m, nil
}

// mergeMacros applies set and remove to the macros currently defined directly on a
// resource and returns the full direct list to send. Centreon deletes any direct
// macro missing from a PATCH macros list (Macro/Domain/Model/MacroDifference.php:
// 98-107, develop branch at 9165df98), so the merge always starts from the
// complete current list.
// Existing macros keep their stored name and position, new ones are appended in
// input order, and current is never modified. notDirect lists the remove names
// that matched no direct macro (as the caller wrote them): they are a no-op, so a
// retry after a lost response does not fail. changed is false when the merged list
// equals current, in which case the caller sends no macros key.
func mergeMacros(current []centreon.Macro, set []SetMacroInput, remove []string) (merged []centreon.Macro, changed bool, notDirect []string, err error) {
	if verr := validateMacroEdits(set, remove); verr != nil {
		return nil, false, nil, verr
	}
	work := slices.Clone(current)
	index := make(map[string]int, len(work))
	for i, m := range work {
		if _, dup := index[macroKey(m.Name)]; !dup {
			index[macroKey(m.Name)] = i
		}
	}
	for _, s := range set {
		if i, ok := index[macroKey(s.Name)]; ok {
			if aerr := applySetMacro(&work[i], s); aerr != nil {
				return nil, false, nil, aerr
			}
			continue
		}
		m, nerr := newMacroFromInput(s)
		if nerr != nil {
			return nil, false, nil, nerr
		}
		work = append(work, m)
	}
	drop, notDirect := removalTargets(index, remove)
	merged = make([]centreon.Macro, 0, len(work))
	for _, m := range work {
		if !drop[macroKey(m.Name)] {
			merged = append(merged, m)
		}
	}
	return merged, !slices.Equal(current, merged), notDirect, nil
}

// removalTargets splits remove into the upper-cased names to drop (those that
// exist in index) and the names that do not exist, each name counted once.
func removalTargets(index map[string]int, remove []string) (drop map[string]bool, notDirect []string) {
	drop = make(map[string]bool, len(remove))
	seen := make(map[string]bool, len(remove))
	for _, name := range remove {
		k := macroKey(name)
		if seen[k] {
			continue
		}
		seen[k] = true
		if _, ok := index[k]; ok {
			drop[k] = true
		} else {
			notDirect = append(notDirect, name)
		}
	}
	return drop, notDirect
}

// macroPlan is the outcome of reading the current macros and merging the edits.
type macroPlan struct {
	merged    []centreon.Macro
	changed   bool
	notDirect []string
}

// macroConverter is satisfied by centreon.HostMacro and centreon.ServiceMacro.
type macroConverter interface {
	ToMacro() centreon.Macro
}

// toMacros converts macros read from the API into request macros. A masked
// password becomes a KeepStoredPassword macro, so it is resent as null.
func toMacros[T macroConverter](in []T) []centreon.Macro {
	out := make([]centreon.Macro, 0, len(in))
	for _, m := range in {
		out = append(out, m.ToMacro())
	}
	return out
}

// planMacroEdit validates the edits, reads the current direct macros with
// getCurrent and merges. The returned error text is safe to log and return: it is
// the fixed routeMsg for a routing 404, the versionSensitiveReason or redact.Reason
// classification for any other read failure, or a validation message that carries
// only caller-supplied names. No write has happened when it returns an error.
func planMacroEdit(
	ctx context.Context,
	getCurrent func(context.Context) ([]centreon.Macro, error),
	routeMsg string,
	set []SetMacroInput,
	remove []string,
) (macroPlan, error) {
	if err := validateMacroEdits(set, remove); err != nil {
		return macroPlan{}, err
	}
	current, err := getCurrent(ctx)
	if err != nil {
		if centreon.IsRouteNotFound(err) {
			return macroPlan{}, errors.New(routeMsg)
		}
		return macroPlan{}, errors.New(versionSensitiveReason(err))
	}
	merged, changed, notDirect, err := mergeMacros(current, set, remove)
	if err != nil {
		return macroPlan{}, err
	}
	return macroPlan{merged: merged, changed: changed, notDirect: notDirect}, nil
}

// macroEditNotes builds the success-text suffix. It echoes only names the caller
// supplied, never stored names or values. The set and removed lists are reported
// only when the merge changed something. kind is "host" or "service".
func macroEditNotes(kind string, set []SetMacroInput, remove []string, plan macroPlan) string {
	var b strings.Builder
	if plan.changed {
		if len(set) > 0 {
			names := make([]string, 0, len(set))
			for _, s := range set {
				names = append(names, s.Name)
			}
			fmt.Fprintf(&b, "; macros set: %s", strings.Join(names, ", "))
		}
		if removed := removedNames(remove, plan.notDirect); len(removed) > 0 {
			fmt.Fprintf(&b, "; macros removed: %s", strings.Join(removed, ", "))
		}
	}
	if len(plan.notDirect) > 0 {
		fmt.Fprintf(&b, "; not defined directly on the %s, nothing removed: %s (it may be inherited from a template, which this tool does not change)",
			kind, strings.Join(plan.notDirect, ", "))
	}
	return b.String()
}

// removedNames returns the remove names that were actually removed: each name once,
// minus those reported as not direct.
func removedNames(remove, notDirect []string) []string {
	skip := make(map[string]bool, len(remove)+len(notDirect))
	for _, n := range notDirect {
		skip[macroKey(n)] = true
	}
	var out []string
	for _, n := range remove {
		k := macroKey(n)
		if skip[k] {
			continue
		}
		skip[k] = true
		out = append(out, n)
	}
	return out
}
