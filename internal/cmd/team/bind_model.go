package team

import (
	"fmt"
	"io"
	"strings"
)

// claudeModelAliases are Claude Code's model aliases: names that follow the
// newest model of a tier, so they never say which model a session runs. The
// tier table (hostpoller tierModels) launches with three of them, and a bind
// that passes one on would record "sonnet" as the worker's model
// (hadron-cli#3523, hadron-server#5791 R14). A "[1m]" context suffix on an
// alias is still an alias.
var claudeModelAliases = map[string]bool{
	"opus": true, "sonnet": true, "haiku": true, "default": true, "opusplan": true,
}

// isModelAlias reports whether a --model value is a bare alias rather than a
// full model id.
func isModelAlias(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.IndexByte(m, '['); i > 0 && strings.HasSuffix(m, "]") {
		m = m[:i]
	}
	return claudeModelAliases[m]
}

// bindModel is the model a bind (session start or resume) reports, given the
// --model it was passed (hadron-cli#3523). The bind reports a model only when
// it is a full model id the session runs:
//
//   - a bare alias is dropped, with one stderr line: it names a tier, not a
//     model, and the observed full id arrives through sync-model or set-model;
//   - with settingsNotApplied (a launch whose host said it could not apply
//     the start's run settings, HADRON_START_SETTINGS_APPLIED=false) any
//     --model is dropped: the bind cannot tell the model it runs from the
//     model the start asked for, and the server keeps only what the bind
//     reports, so passing the request on would record it as run
//     (cor:agt:060:04, cor:agt:070:08). The model the session observably runs
//     still arrives afterwards through sync-model or set-model.
//
// An omitted value leaves the session's recorded model as it was, so dropping
// one never clears anything.
func bindModel(errOut io.Writer, model string, settingsNotApplied bool) string {
	if model == "" {
		return ""
	}
	switch {
	case settingsNotApplied:
		_, _ = fmt.Fprintln(errOut, "note: --model not reported: this launch's run settings were not applied, so it may name the model the start asked for rather than the one running; `hadron team session sync-model` or `set-model` reports the running model")
		return ""
	case isModelAlias(model):
		_, _ = fmt.Fprintln(errOut, "note: --model not reported: it is an alias (opus, sonnet, haiku), not a full model id; `hadron team session sync-model` or `set-model` reports the running model")
		return ""
	}
	return model
}
