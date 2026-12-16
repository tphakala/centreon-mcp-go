package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	centreon "github.com/tphakala/centreon-go-client/v2"
)

// SetMacroInput is one entry of setMacros on the host, service, host template and
// service template update tools.
// Only name is required for an existing macro; the other fields are applied when
// present and left as stored when omitted.
type SetMacroInput struct {
	Name        string  `json:"name"                  jsonschema:"Macro name. Matched case-insensitively against the macros defined directly on the resource"`
	Value       *string `json:"value,omitempty"       jsonschema:"New value. Required for a new macro. Omit it to keep the stored value; for a password macro omitting it keeps the stored password"`
	IsPassword  *bool   `json:"isPassword,omitempty"  jsonschema:"Whether the value is a password. Omit to keep the current setting. Turning a stored password into a plain macro needs a new non-empty value"`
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
// without one because the stored value cannot be read back. A macro that ends up
// a password with no stored secret to keep must carry a non-empty value.
func applySetMacro(m *centreon.Macro, s SetMacroInput) error {
	password := m.IsPassword
	if s.IsPassword != nil {
		password = *s.IsPassword
	}
	switch {
	case s.Value != nil:
		if *s.Value == "" && m.KeepStoredPassword {
			return setMacroErr(s.Name, "a stored password cannot be replaced by an empty value; give a non-empty value, or omit value to keep it")
		}
		if *s.Value == "" && password {
			return setMacroErr(s.Name, "a password macro needs a non-empty value")
		}
		m.Value, m.KeepStoredPassword = *s.Value, false
	case m.KeepStoredPassword && !password:
		return setMacroErr(s.Name, "the stored password cannot be converted to a plain macro without a new non-empty value")
	case password && !m.KeepStoredPassword && m.Value == "":
		return setMacroErr(s.Name, "a password macro needs a non-empty value")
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

// macroPlan is the outcome of merging macro edits into the current direct macros.
type macroPlan struct {
	// requested is set when the call asked for a macro edit at all.
	requested bool
	merged    []centreon.Macro
	// changed is false when merged equals the current list, in which case the
	// caller sends no macros key.
	changed bool
	// removed and notDirect partition the remove names, as the caller wrote them
	// and each once: removed matched a direct macro, notDirect did not (a no-op, so
	// a retry after a lost response does not fail).
	removed   []string
	notDirect []string
}

// mergeMacros applies set and remove to the macros currently defined directly on a
// resource and returns the full direct list to send. Centreon deletes any direct
// macro missing from a PATCH macros list (Macro/Domain/Model/MacroDifference.php:
// 98-107, develop branch at 9165df98), so the merge always starts from the
// complete current list. Existing macros keep their stored name and position, new
// ones are appended in input order, and current is never modified. The edits must
// already have passed validateMacroEdits.
func mergeMacros(current []centreon.Macro, set []SetMacroInput, remove []string) (macroPlan, error) {
	work := slices.Clone(current)
	index := make(map[string]int, len(work))
	for i, m := range work {
		k := macroKey(m.Name)
		if _, dup := index[k]; !dup {
			index[k] = i
		}
	}
	for _, s := range set {
		if i, ok := index[macroKey(s.Name)]; ok {
			if err := applySetMacro(&work[i], s); err != nil {
				return macroPlan{}, err
			}
			continue
		}
		m, err := newMacroFromInput(s)
		if err != nil {
			return macroPlan{}, err
		}
		work = append(work, m)
	}
	drop, removed, notDirect := removalTargets(index, remove)
	merged := work
	if len(drop) > 0 {
		merged = slices.DeleteFunc(slices.Clone(work), func(m centreon.Macro) bool { return drop[macroKey(m.Name)] })
	}
	return macroPlan{
		requested: true,
		merged:    merged,
		changed:   !slices.Equal(current, merged),
		removed:   removed,
		notDirect: notDirect,
	}, nil
}

// removalTargets splits remove into the upper-cased names to drop, the names that
// matched a macro in index, and the names that did not, each name counted once.
func removalTargets(index map[string]int, remove []string) (drop map[string]bool, removed, notDirect []string) {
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
			removed = append(removed, name)
		} else {
			notDirect = append(notDirect, name)
		}
	}
	return drop, removed, notDirect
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

// macroEditCall is the macro part of one update tool call. The update handlers
// share it so the read, merge and error reporting stay in step.
type macroEditCall struct {
	tool     string // tool name, for the log
	kind     string // "host", "service", "host template" or "service template"
	id       int
	routeMsg string // fixed reason when the detail route is absent
	set      []SetMacroInput
	remove   []string
}

// run validates the edits, reads the current direct macros with getCurrent and
// merges. It returns the zero plan when no macro edit was requested. On failure it
// logs and returns the error result for the caller to return, and nothing has been
// written. The reason is safe to log and return: the fixed routeMsg for a routing
// 404, the versionSensitiveReason classification for any other read failure, or a
// validation message that carries only caller-supplied names.
func (c *macroEditCall) run(
	ctx context.Context,
	logger *slog.Logger,
	getCurrent func(context.Context) ([]centreon.Macro, error),
) (macroPlan, *mcp.CallToolResult) {
	if len(c.set) == 0 && len(c.remove) == 0 {
		return macroPlan{}, nil
	}
	plan, err := c.plan(ctx, getCurrent)
	if err != nil {
		logger.Error("failed: "+c.tool, "error", err.Error(), "id", c.id)
		res, _ := errorResult("failed to update %s %d: %s", c.kind, c.id, err.Error())
		return macroPlan{}, res
	}
	return plan, nil
}

func (c *macroEditCall) plan(ctx context.Context, getCurrent func(context.Context) ([]centreon.Macro, error)) (macroPlan, error) {
	if err := validateMacroEdits(c.set, c.remove); err != nil {
		return macroPlan{}, err
	}
	current, err := getCurrent(ctx)
	if err != nil {
		if centreon.IsRouteNotFound(err) {
			return macroPlan{}, errors.New(c.routeMsg)
		}
		return macroPlan{}, errors.New(versionSensitiveReason(err))
	}
	return mergeMacros(current, c.set, c.remove)
}

// notes builds the success-text suffix. It echoes only names the caller supplied,
// never stored names or values. The set and removed lists are reported only when
// the merge changed something.
func (c *macroEditCall) notes(plan *macroPlan) string {
	var b strings.Builder
	if plan.changed {
		if len(c.set) > 0 {
			names := make([]string, 0, len(c.set))
			for _, s := range c.set {
				names = append(names, s.Name)
			}
			fmt.Fprintf(&b, "; macros set: %s", strings.Join(names, ", "))
		}
		if len(plan.removed) > 0 {
			fmt.Fprintf(&b, "; macros removed: %s", strings.Join(plan.removed, ", "))
		}
	}
	if len(plan.notDirect) > 0 {
		fmt.Fprintf(&b, "; not defined directly on the %s, nothing removed: %s (it may be inherited from a template, which this tool does not change)",
			c.kind, strings.Join(plan.notDirect, ", "))
	}
	return b.String()
}
