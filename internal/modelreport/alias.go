package modelreport

import "strings"

// claudeModelAliases are the names that follow the newest model of a tier,
// so they never say which model a session runs; a bind that passed one on
// would record "sonnet" as the worker's model (hadron-cli#3523,
// hadron-server#5791 R14). The list is Claude Code's own alias table
// (2.1.333: sonnet, opus, haiku, fable, best, opusplan, and the "[1m]" forms,
// which IsAlias strips), plus "default" (Claude Code's account default)
// and the tier name "mythos". A "[1m]" context suffix on an alias is still an
// alias.
var claudeModelAliases = map[string]bool{
	"sonnet": true, "opus": true, "haiku": true, "fable": true, "mythos": true,
	"best": true, "opusplan": true, "default": true,
}

// IsAlias reports whether a model value is a bare alias rather than a full
// model id. The bind (`team session start`) and the host poller's first prompt
// (hadron-cli#3524) share it, so they never disagree about what to report.
func IsAlias(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.IndexByte(m, '['); i > 0 && strings.HasSuffix(m, "]") {
		m = strings.TrimSpace(m[:i])
	}
	return claudeModelAliases[m]
}
