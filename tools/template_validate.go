package tools

import (
	"errors"
	"strings"

	centreon "github.com/tphakala/centreon-go-client/v2"
)

// validateTemplateNames refuses a name or alias that is blank after trimming. A
// nil pointer is an omitted field and passes. Centreon trims both and asserts them
// non-empty in the domain model (NewHostTemplate.php:131 and :139-140), and the
// host template PATCH use case turns every exception other than HostTemplateException
// into an ErrorResponse (PartialUpdateHostTemplate.php:158-169), which JsonFormatter
// answers with HTTP 500 (JsonFormatter.php:64-67); all at Centreon develop
// 9165df980c under centreon/src/Core. Whether a blank value really reaches that
// assertion on update is NOT MEASURED, so the check runs before any read or write.
func validateTemplateNames(name, alias *string) error {
	if name != nil && strings.TrimSpace(*name) == "" {
		return errors.New("name must not be empty")
	}
	if alias != nil && strings.TrimSpace(*alias) == "" {
		return errors.New("alias must not be empty")
	}
	return nil
}

// optionalIDs returns nil for an empty list and dedupeIDs of it otherwise. The
// create requests tag their list fields omitzero, which omits a nil slice but
// not an empty one, so an omitted input must stay nil to keep the key off the wire.
func optionalIDs(ids []int) []int {
	if len(ids) == 0 {
		return nil
	}
	return dedupeIDs(ids)
}

// optionalMacros converts macro inputs for a create request, returning nil for
// none, for the same omitzero reason as optionalIDs.
func optionalMacros(in []MacroInput) []centreon.Macro {
	if len(in) == 0 {
		return nil
	}
	out := make([]centreon.Macro, 0, len(in))
	for _, m := range in {
		out = append(out, centreon.Macro{Name: m.Name, Value: m.Value, IsPassword: m.IsPassword, Description: m.Description})
	}
	return out
}
