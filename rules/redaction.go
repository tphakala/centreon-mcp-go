//go:build ruleguard

package gorules

import "github.com/quasilyte/go-ruleguard/dsl"

// HostLogNotRedacted flags a "host" key-value pair in a structured log call
// whose value is not a call to safeHost or displayHost.
//
// A Centreon host URL can carry credentials (https://user:pass@host), and in
// gateway mode it comes from a caller-supplied header, so every log line that
// names a host must redact it first:
//
//	logger.Error("gateway: host rejected", "host", host)           // flagged
//	logger.Error("gateway: host rejected", "host", safeHost(host)) // ok
//
// It matches the level methods (Debug, Info, Warn, Error and their Context
// forms) on a *slog.Logger and in the slog package, with "host" written as a
// literal key argument. It does not see With, Log, LogAttrs, a value-typed
// slog.Logger, or attributes built with slog.String, slog.Any or slog.Attr. A
// value redacted earlier into a variable is flagged; pass safeHost(...) inline.
func HostLogNotRedacted(m dsl.Matcher) {
	m.Import("log/slog")

	m.Match(`$l.Debug($*before, "host", $v, $*after)`, `$l.Info($*before, "host", $v, $*after)`, `$l.Warn($*before, "host", $v, $*after)`, `$l.Error($*before, "host", $v, $*after)`,
		`$l.DebugContext($*before, "host", $v, $*after)`, `$l.InfoContext($*before, "host", $v, $*after)`, `$l.WarnContext($*before, "host", $v, $*after)`, `$l.ErrorContext($*before, "host", $v, $*after)`).
		Where(m["l"].Type.Is("*slog.Logger") && !m["v"].Text.Matches(`^(safeHost|displayHost)\(.*\)$`)).
		Report(`log attribute "host" must be redacted with safeHost(...) or displayHost(...)`)

	m.Match(`slog.Debug($*before, "host", $v, $*after)`, `slog.Info($*before, "host", $v, $*after)`, `slog.Warn($*before, "host", $v, $*after)`, `slog.Error($*before, "host", $v, $*after)`,
		`slog.DebugContext($*before, "host", $v, $*after)`, `slog.InfoContext($*before, "host", $v, $*after)`, `slog.WarnContext($*before, "host", $v, $*after)`, `slog.ErrorContext($*before, "host", $v, $*after)`).
		Where(!m["v"].Text.Matches(`^(safeHost|displayHost)\(.*\)$`)).
		Report(`log attribute "host" must be redacted with safeHost(...) or displayHost(...)`)
}
