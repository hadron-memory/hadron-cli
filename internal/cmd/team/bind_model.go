package team

import (
	"fmt"
	"io"
	"strings"

	"github.com/hadron-memory/hadron-cli/internal/modelreport"
)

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
	case modelreport.IsAlias(model):
		_, _ = fmt.Fprintln(errOut, noteModelAlias)
		return ""
	}
	return model
}

const (
	noteModelNotApplied = "note: --model not reported: this launch's run settings were not applied, so it may name the model the start asked for rather than the one running; the running model is recorded only once `hadron team session sync-model` or `set-model` reports it"
	noteModelAlias      = "note: --model not reported: it is a model alias (such as sonnet or fable), not a full model id; the running model is recorded only once `hadron team session sync-model` or `set-model` reports it"
)
