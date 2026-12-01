package team

import (
	"fmt"
	"io"
	"strings"
)

// claudeModelAliases are the names that follow the newest model of a tier,
// so they never say which model a session runs; a bind that passed one on
// would record "sonnet" as the worker's model (hadron-cli#3523,
// hadron-server#5791 R14). The list is Claude Code's own alias table
// (2.1.333: sonnet, opus, haiku, fable, best, opusplan, and the "[1m]" forms,
// which isModelAlias strips), plus "default" (Claude Code's account default)
// and the tier name "mythos". A "[1m]" context suffix on an alias is still an
// alias.
var claudeModelAliases = map[string]bool{
	"sonnet": true, "opus": true, "haiku": true, "fable": true, "mythos": true,
	"best": true, "opusplan": true, "default": true,
}

// isModelAlias reports whether a --model value is a bare alias rather than a
// full model id.
func isModelAlias(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.IndexByte(m, '['); i > 0 && strings.HasSuffix(m, "]") {
		m = strings.TrimSpace(m[:i])
	}
	return claudeModelAliases[m]
}

// bindModel is the model a bind (session start or resume) reports, given the
// --model it was passed (hadron-cli#3523). The bind reports a model only when
// it is a full model id the session runs:
//
//   - a blank value is treated as omitted;
//   - a bare alias is dropped, with one stderr line: it names a tier, not a
//     model;
//   - with settingsNotApplied (a launch whose host said it could not apply
//     the start's run settings, HADRON_START_SETTINGS_APPLIED=false) any
//     --model is dropped: the bind cannot tell the model it runs from the
//     model the start asked for, and the server keeps only what the bind
//     reports, so passing the request on would record it as run
//     (cor:agt:060:04, cor:agt:070:08).
//
// An omitted value leaves the session's recorded model as it was, so dropping
// one never clears anything; the running model is recorded only once
// sync-model or set-model reports it.
func bindModel(errOut io.Writer, model string, settingsNotApplied bool) string {
	if strings.TrimSpace(model) == "" {
		return ""
	}
	switch {
	case settingsNotApplied:
		_, _ = fmt.Fprintln(errOut, noteModelNotApplied)
		return ""
	case isModelAlias(model):
		_, _ = fmt.Fprintln(errOut, noteModelAlias)
		return ""
	}
	return model
}

const (
	noteModelNotApplied = "note: --model not reported: this launch's run settings were not applied, so it may name the model the start asked for rather than the one running; the running model is recorded only once `hadron team session sync-model` or `set-model` reports it"
	noteModelAlias      = "note: --model not reported: it is a model alias (such as sonnet or fable), not a full model id; the running model is recorded only once `hadron team session sync-model` or `set-model` reports it"
)
