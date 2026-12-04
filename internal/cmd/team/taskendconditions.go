package team

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3612 (hadron-server#5971, cor:agt:050:08): task end conditions.
// The server owns who may set them and whether they hold; this file only
// spells the flag, refuses a malformed value before any call, and keeps the
// wording to what the server judges.

// endConditionHelp is the shared paragraph of create, update and clone. It says
// exactly what the server judges (Victor's FIT on cli#3612): PR_FROZEN and
// SEATS_STARTED are facts about a frozen head and started seats, never a claim
// that anything was "reviewed" or "approved".
const endConditionHelp = `--end-condition PR_FROZEN|SEATS_STARTED (repeatable, any case) states a condition
that must hold before the assignee may finish the task; "task finish" is refused
(TASK_END_CONDITION_UNMET, naming only the unmet ones) while one does not.
Cancel and hand-back are never gated. PR_FROZEN: the task's PR has a frozen head.
SEATS_STARTED: the PR has a frozen head and a review schedule, and every
scheduled review seat is started at the latest frozen head ("started" means its
task is STARTED or FINISHED; a seat that was superseded does not count). Only whoever may
edit the task sets them (the assignee alone is refused TASK_NOT_OWNER); the
server judges that, not the CLI. The task tools in the MCP surface do not take
them yet.`

// endConditionNames is the closed set the server accepts, in the order the
// schema lists it.
func endConditionNames() string {
	names := make([]string, len(gen.AllTaskEndCondition))
	for i, c := range gen.AllTaskEndCondition {
		names[i] = string(c)
	}
	return strings.Join(names, ", ")
}

// parseEndConditions turns the --end-condition values into the enum list. A
// blank, an unknown or a repeated value is a usage error here, before any call
// (a repeat would only come back BAD_USER_INPUT from the server).
func parseEndConditions(values []string) ([]gen.TaskEndCondition, error) {
	out := make([]gen.TaskEndCondition, 0, len(values))
	for _, v := range values {
		c := gen.TaskEndCondition(strings.ToUpper(strings.TrimSpace(v)))
		if !slices.Contains(gen.AllTaskEndCondition, c) {
			return nil, exitcode.Newf(exitcode.Usage, "--end-condition %q is not one of %s", v, endConditionNames())
		}
		if slices.Contains(out, c) {
			return nil, exitcode.Newf(exitcode.Usage, "--end-condition %s is given twice: name each condition once", c)
		}
		out = append(out, c)
	}
	return out, nil
}

// addEndConditionFlags registers --end-condition, and --clear-end-conditions on
// the commands that can clear (update, clone; a create has nothing to clear).
func addEndConditionFlags(cmd *cobra.Command, values *[]string, clear *bool, usage string) {
	cmd.Flags().StringArrayVar(values, "end-condition", nil, usage)
	if clear != nil {
		cmd.Flags().BoolVar(clear, "clear-end-conditions", false, "the task has no end conditions")
	}
}

// endConditionsWire resolves the pair into the wire value of an update or a
// clone: nil leaves the key out (preserve / keep the source's), a list replaces
// or sets, and --clear-end-conditions sends [] (never null). Naming both is
// refused.
func endConditionsWire(cmd *cobra.Command, values []string, clear bool) (json.RawMessage, error) {
	named := cmd.Flags().Changed("end-condition")
	if named && clear {
		return nil, exitcode.Newf(exitcode.Usage, "--end-condition and --clear-end-conditions contradict each other: replace the conditions or clear them")
	}
	switch {
	case clear:
		return json.RawMessage("[]"), nil
	case named:
		list, err := parseEndConditions(values)
		if err != nil {
			return nil, err
		}
		return mustJSON(list), nil
	}
	return nil, nil
}

// endConditionStrings is the display form of a conditions list.
func endConditionStrings(list []gen.TaskEndCondition) []string {
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = string(c)
	}
	return out
}

// maxEndConditionsShown bounds the names printed on one line: the enum has two
// values today, so a longer list is a hostile or broken response, not a task.
const maxEndConditionsShown = 8

// joinEndConditions joins at most maxEndConditionsShown names with ", " and says
// how many more there were, so a response cannot make one line unbounded
// (cli#3612 blind review). Callers sanitise each name first.
func joinEndConditions(names []string) string {
	extra := 0
	if len(names) > maxEndConditionsShown {
		extra = len(names) - maxEndConditionsShown
		names = names[:maxEndConditionsShown]
	}
	out := strings.Join(names, ", ")
	if extra > 0 {
		out += fmt.Sprintf(" (and %d more)", extra)
	}
	return out
}

// unmetMessage is the text of a refused finish: the unmet names, nothing else.
func unmetMessage(conditions []string) string {
	if len(conditions) == 0 {
		return "cannot finish: an end condition is not met"
	}
	return fmt.Sprintf("cannot finish: end condition not met: %s", joinEndConditions(conditions))
}

// unmetError carries the fixed-words message and keeps the server refusal in
// its chain, so the JSON envelope can still read the typed conditions from it.
type unmetError struct {
	msg   string
	cause error
}

func (e unmetError) Error() string { return e.msg }
func (e unmetError) Unwrap() error { return e.cause }
