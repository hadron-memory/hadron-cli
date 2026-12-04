package team

// `team stall-schedule` — an App's stall schedule (#864 over server
// #1706/#1707 and #1863): the four stall windows (cor:agt:050:14–:17), the
// host-registration lapse count (cor:agt:070:01), and (#983) the session-end
// grace (cor:agt:050:10) and host report timeout (cor:agt:070:02). `get` is
// any participant's read; `set` is whoever manages the App.

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/api/gqltypes"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// stallScheduleInspectHint is the hint for a set that answered null, shared by
// the plain and the instructed call (#2552).
const stallScheduleInspectHint = "check `team stall-schedule get`"

type stallScheduleDTO struct {
	AppID                string `json:"appId"`
	AssignmentMinutes    int    `json:"assignmentMinutes"`
	NotStartedMinutes    int    `json:"notStartedMinutes"`
	NoProgressMinutes    int    `json:"noProgressMinutes"`
	OwnerReactionMinutes int    `json:"ownerReactionMinutes"`
	HostLapseCheckIns    int    `json:"hostLapseCheckIns"`
	// #983: effective values as the server returns them (defaults 10 and 60
	// today) — never computed here.
	SessionEndGraceMinutes   int `json:"sessionEndGraceMinutes"`
	HostReportTimeoutMinutes int `json:"hostReportTimeoutMinutes"`
	// #3480: minutes a host may report a worker it cannot bring back before
	// alarm.relaunch-stuck is raised — the server's effective value, never
	// computed here. nil (JSON null) when the server predates the field.
	RelaunchAlarmMinutes *int    `json:"relaunchAlarmMinutes"`
	UpdatedAt            *string `json:"updatedAt"`
}

func stallScheduleDTOFrom(s *gen.AgentTaskStallScheduleFields) stallScheduleDTO {
	return stallScheduleDTO{
		AppID:                    s.AppId,
		AssignmentMinutes:        s.AssignmentMinutes,
		NotStartedMinutes:        s.NotStartedMinutes,
		NoProgressMinutes:        s.NoProgressMinutes,
		OwnerReactionMinutes:     s.OwnerReactionMinutes,
		HostLapseCheckIns:        s.HostLapseCheckIns,
		SessionEndGraceMinutes:   s.SessionEndGraceMinutes,
		HostReportTimeoutMinutes: s.HostReportTimeoutMinutes,
		UpdatedAt:                s.UpdatedAt,
	}
}

func newCmdTeamStallSchedule(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stall-schedule <command>",
		Short: "An App's stall windows, host timings and session-end grace",
		Long: `The App's stall schedule: how long a task may sit before each stall alarm,
how many missed host check-ins lapse a host's registration, how long a host
has to report an operation it collected, and how long a worker asked to end
its session has before the platform ends it. Each has a platform
default the App can change. ` + "`get`" + ` shows it to any participant;
` + "`set`" + ` changes it and is for whoever manages the App.`,
	}
	cmd.AddCommand(newCmdTeamStallScheduleGet(f))
	cmd.AddCommand(newCmdTeamStallScheduleSet(f))
	return cmd
}

func newCmdTeamStallScheduleGet(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "get",
		Short: "Show the App's stall schedule",
		Long:  `Show the App's four stall windows, in minutes, its host-lapse count, in check-ins, its host report timeout and session-end grace, in minutes, and when the App last changed them. Every value is the one the server returns, the platform default included.`,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			b, err := readBindingOrNilWithApp(ctx, f)
			if err != nil {
				return err
			}
			scope, err := resolveTeamAppScope(ctx, f, b)
			if err != nil {
				return err
			}
			appLabel := lazyAppLabel(ctx, f, scope)
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			var dto stallScheduleDTO
			resp, legacy, usedLegacy, err := callWithSkewFallback(
				func() (*gen.TeamStallScheduleRelaunchResponse, error) {
					return gen.TeamStallScheduleRelaunch(ctx, client, scope.Ref)
				},
				func() (*gen.TeamStallScheduleResponse, error) {
					return gen.TeamStallSchedule(ctx, client, scope.Ref)
				},
				false, api.MapError)
			if err != nil {
				return err
			}
			// A success answer can still carry a null selected read (cli#2537,
			// the class of cli#2477): a command error, never a panic.
			switch {
			case !usedLegacy && resp.AgentTaskStallSchedule != nil:
				dto = stallScheduleDTOFrom(&resp.AgentTaskStallSchedule.AgentTaskStallScheduleFields)
				v := resp.AgentTaskStallSchedule.RelaunchAlarmMinutes
				dto.RelaunchAlarmMinutes = &v
			case usedLegacy && legacy.AgentTaskStallSchedule != nil:
				// The value stays null / "not available".
				dto = stallScheduleDTOFrom(&legacy.AgentTaskStallSchedule.AgentTaskStallScheduleFields)
			default:
				return exitcode.Newf(exitcode.Error, "the server returned no stall schedule and no error; the read cannot be trusted")
			}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				if _, err := fmt.Fprintf(w, "app: %s\n", appLabel()); err != nil {
					return err
				}
				return renderStallSchedule(w, dto)
			})
		},
	}
}

// stallScheduleFlag is one settable field: its flag, its wire key, and the
// setter on the bound input. min/max, when set (#983), are that field's own
// range, checked before any call; a zero max leaves the range to the server,
// as the windows and the lapse count always have.
type stallScheduleFlag struct {
	name     string
	usage    string
	set      func(*gqltypes.AgentTaskStallScheduleInput, json.RawMessage)
	min, max int
}

var stallScheduleFlags = []stallScheduleFlag{
	{"assignment-minutes", "minutes a task may go unassigned before its alarm, or default",
		func(in *gqltypes.AgentTaskStallScheduleInput, v json.RawMessage) { in.AssignmentMinutes = v }, 0, 0},
	{"not-started-minutes", "minutes an assigned task may go unstarted, or default",
		func(in *gqltypes.AgentTaskStallScheduleInput, v json.RawMessage) { in.NotStartedMinutes = v }, 0, 0},
	{"no-progress-minutes", "minutes a started task may go without progress, or default",
		func(in *gqltypes.AgentTaskStallScheduleInput, v json.RawMessage) { in.NoProgressMinutes = v }, 0, 0},
	{"owner-reaction-minutes", "minutes an owner may leave a finished or cancelled child unanswered, or default",
		func(in *gqltypes.AgentTaskStallScheduleInput, v json.RawMessage) { in.OwnerReactionMinutes = v }, 0, 0},
	{"host-lapse-check-ins", "missed host check-ins before a registration lapses, or default",
		func(in *gqltypes.AgentTaskStallScheduleInput, v json.RawMessage) { in.HostLapseCheckIns = v }, 0, 0},
	{"relaunch-alarm-minutes", "minutes a host may report a worker it cannot bring back before alarm.relaunch-stuck is raised (1–10080, platform default 60), or default",
		func(in *gqltypes.AgentTaskStallScheduleInput, v json.RawMessage) { in.RelaunchAlarmMinutes = v }, 0, 0},
	{"host-report-timeout-minutes", "minutes a host has to report an operation it collected (5–1440, platform default 60), or default",
		func(in *gqltypes.AgentTaskStallScheduleInput, v json.RawMessage) { in.HostReportTimeoutMinutes = v }, 5, 1440},
	{"session-end-grace-minutes", "minutes a worker asked to end its session has before the platform ends it (1–1440, platform default 10), or default",
		func(in *gqltypes.AgentTaskStallScheduleInput, v json.RawMessage) { in.SessionEndGraceMinutes = v }, 1, 1440},
}

// stallScheduleValue reads one flag's value onto the wire: a whole number is
// sent as itself, `default` as an explicit null (the server's "return to the
// platform default"). Anything else — an empty value included, which is not
// the same as leaving the flag out — is refused here. For the windows and
// the lapse count the range (1–10080 minutes, 2–10 check-ins) is the
// server's rule and its BAD_USER_INPUT says it; a flag with its own range
// (#983) is held to it here, so an out-of-range value sends nothing.
func stallScheduleValue(fl stallScheduleFlag, raw string) (json.RawMessage, error) {
	if strings.EqualFold(raw, "default") {
		return json.RawMessage("null"), nil
	}
	n, err := strconv.Atoi(raw)
	if fl.max > 0 && (err != nil || n < fl.min || n > fl.max) {
		return nil, exitcode.Newf(exitcode.Usage, "--%s takes a whole number of minutes from %d to %d, or default (the platform default)", fl.name, fl.min, fl.max)
	}
	if err != nil {
		return nil, exitcode.Newf(exitcode.Usage, "--%s takes a whole number or default (the platform default)", fl.name)
	}
	return json.RawMessage(strconv.Itoa(n)), nil
}

func newCmdTeamStallScheduleSet(f *cmdutil.Factory) *cobra.Command {
	values := make([]string, len(stallScheduleFlags))
	var rawInstruction string
	cmd := &cobra.Command{
		Use:   "set [--assignment-minutes N|default] [--not-started-minutes N|default] [--no-progress-minutes N|default] [--owner-reaction-minutes N|default] [--host-lapse-check-ins N|default] [--relaunch-alarm-minutes N|default] [--host-report-timeout-minutes N|default] [--session-end-grace-minutes N|default]",
		Short: "Change the App's stall schedule",
		Long: `Change one or more of the App's stall-schedule values. A flag you leave
out keeps its current value; ` + "`default`" + ` returns that value to the
platform default. Each window is a whole number of minutes from 1 to 10080
(a week); the host-lapse count is a whole number of check-ins from 2 to 10;
the relaunch alarm limit (how long a host may report a worker it cannot bring
back before alarm.relaunch-stuck is raised) is 1 to 10080 minutes, the host
report timeout 5 to 1440 minutes and the session-end grace 1 to 1440 minutes. Those last two are checked here, before anything is sent, so a
set with any value out of its range changes nothing.
The CLI does not check the relaunch alarm limit's range; the server does.
Only whoever manages the App may set it (APP_MANAGER_REQUIRED otherwise).

Without --instruction the write is the signed-in person's, including from a
bound worktree. --instruction opens the App-manager's held-worker path; the
server decides admission. Only set accepts this flag; get stays a read.
Needs server ` + taskInstructionFloor + ` or later;
--relaunch-alarm-minutes also needs a server that has the setting: on an older
one it fails and changes nothing (the other flags still work there).

` + instructionHelpFor(taskInstructionFloor),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			var input gqltypes.AgentTaskStallScheduleInput
			changed := false
			for i, fl := range stallScheduleFlags {
				if !cmd.Flags().Changed(fl.name) {
					continue
				}
				v, err := stallScheduleValue(fl, values[i])
				if err != nil {
					return err
				}
				fl.set(&input, v)
				changed = true
			}
			if !changed {
				return exitcode.Newf(exitcode.Usage, "name at least one value to change: --assignment-minutes, --not-started-minutes, --no-progress-minutes, --owner-reaction-minutes, --host-lapse-check-ins, --relaunch-alarm-minutes, --host-report-timeout-minutes or --session-end-grace-minutes")
			}
			claim, err := taskClaim(cmd, rawInstruction)
			if err != nil {
				return err
			}
			var finishInstruction InstructedWrite
			if claim != nil {
				finishInstruction = BeginInstructedWrite(f)(ctx)
				ctx = withAsPerson(ctx)
			}
			b, err := readBindingOrNilWithApp(ctx, f)
			if err != nil {
				return err
			}
			scope, err := resolveTeamAppScope(ctx, f, b)
			if err != nil {
				return err
			}
			appLabel := lazyAppLabel(ctx, f, scope)
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			var fields gen.AgentTaskStallScheduleFields
			var relaunch *int
			if claim == nil {
				resp, legacy, usedLegacy, callErr := callWithSkewFallback(
					func() (*gen.TeamStallScheduleSetRelaunchResponse, error) {
						return gen.TeamStallScheduleSetRelaunch(ctx, client, scope.Ref, &input)
					},
					func() (*gen.TeamStallScheduleSetResponse, error) {
						return gen.TeamStallScheduleSet(ctx, client, scope.Ref, &input)
					},
					input.RelaunchAlarmMinutes != nil, api.MapError)
				if callErr != nil {
					return callErr
				}
				if usedLegacy {
					if legacy.SetAgentTaskStallSchedule == nil {
						return nullMutationResult("setAgentTaskStallSchedule", "stall schedule", stallScheduleInspectHint)
					}
					fields = legacy.SetAgentTaskStallSchedule.AgentTaskStallScheduleFields
				} else {
					if resp.SetAgentTaskStallSchedule == nil {
						return nullMutationResult("setAgentTaskStallSchedule", "stall schedule", stallScheduleInspectHint)
					}
					fields = resp.SetAgentTaskStallSchedule.AgentTaskStallScheduleFields
					v := resp.SetAgentTaskStallSchedule.RelaunchAlarmMinutes
					relaunch = &v
				}
			} else {
				// InstructedWrite's contract (instruction.go): targetAppID is
				// "" because this command holds the App as a ref (scope.Ref),
				// not an id, and the write resolves it; the discarded bool is
				// whether the worker session was attached — unused here
				// because admission is the server's either way, and a
				// fallback-to-person note was already printed if one applied
				// (#2505 F3).
				ctx, _, err = finishInstruction(ctx, "", scope.Ref)
				if err != nil {
					return err
				}
				resp, legacy, usedLegacy, callErr := callWithSkewFallback(
					func() (*gen.TeamStallScheduleSetInstructedRelaunchResponse, error) {
						return gen.TeamStallScheduleSetInstructedRelaunch(ctx, client, scope.Ref, &input, claim)
					},
					func() (*gen.TeamStallScheduleSetInstructedResponse, error) {
						return gen.TeamStallScheduleSetInstructed(ctx, client, scope.Ref, &input, claim)
					},
					input.RelaunchAlarmMinutes != nil, api.MapErrorKeepingCode)
				if callErr != nil {
					return callErr
				}
				if usedLegacy {
					if legacy.SetAgentTaskStallSchedule == nil {
						return nullMutationResult("setAgentTaskStallSchedule", "stall schedule", stallScheduleInspectHint)
					}
					fields = legacy.SetAgentTaskStallSchedule.AgentTaskStallScheduleFields
				} else {
					if resp.SetAgentTaskStallSchedule == nil {
						return nullMutationResult("setAgentTaskStallSchedule", "stall schedule", stallScheduleInspectHint)
					}
					fields = resp.SetAgentTaskStallSchedule.AgentTaskStallScheduleFields
					v := resp.SetAgentTaskStallSchedule.RelaunchAlarmMinutes
					relaunch = &v
				}
			}
			dto := stallScheduleDTOFrom(&fields)
			dto.RelaunchAlarmMinutes = relaunch
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				if _, err := fmt.Fprintf(w, "✓ stall schedule set for %s\n", appLabel()); err != nil {
					return err
				}
				return renderStallSchedule(w, dto)
			})
		},
	}
	cmd.Flags().StringVar(&rawInstruction, "instruction", "", taskInstructionFlagUsage)
	for i, fl := range stallScheduleFlags {
		cmd.Flags().StringVar(&values[i], fl.name, "", fl.usage)
	}
	return cmd
}

func renderStallSchedule(w io.Writer, dto stallScheduleDTO) error {
	t := output.NewTable(w, "SETTING", "VALUE", "SPEC")
	t.Row("assignment", fmt.Sprintf("%d min", dto.AssignmentMinutes), "cor:agt:050:17")
	t.Row("not started", fmt.Sprintf("%d min", dto.NotStartedMinutes), "cor:agt:050:14")
	t.Row("no progress", fmt.Sprintf("%d min", dto.NoProgressMinutes), "cor:agt:050:15")
	t.Row("owner reaction", fmt.Sprintf("%d min", dto.OwnerReactionMinutes), "cor:agt:050:16")
	t.Row("host lapse", fmt.Sprintf("%d check-ins", dto.HostLapseCheckIns), "cor:agt:070:01")
	relaunch := "not available (older server)"
	if dto.RelaunchAlarmMinutes != nil {
		relaunch = fmt.Sprintf("%d min", *dto.RelaunchAlarmMinutes)
	}
	t.Row("relaunch alarm", relaunch, "cor:agt:070:01")
	t.Row("host report timeout", fmt.Sprintf("%d min", dto.HostReportTimeoutMinutes), "cor:agt:070:02")
	t.Row("session-end grace", fmt.Sprintf("%d min", dto.SessionEndGraceMinutes), "cor:agt:050:10")
	if err := t.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "updated: %s\n", strOr(dto.UpdatedAt))
	return err
}

// relaunchSkewError is --relaunch-alarm-minutes against a server that has no
// relaunchAlarmMinutes (#3480): the server rejected the document before running
// it, so nothing was written.
func relaunchSkewError() error {
	return exitcode.Newf(exitcode.Unavailable, "this server does not have the relaunch alarm limit (--relaunch-alarm-minutes), so nothing was changed: upgrade the server, or leave the flag out")
}

// callWithSkewFallback runs newCall; when the server rejects its document as
// schema skew (#3480: a server without relaunchAlarmMinutes, #5704) it runs
// legacyCall instead and reports usedLegacy. refuseFallback is true for a write
// that carries relaunchAlarmMinutes: the legacy document would silently drop
// the value, so the skew is returned as relaunchSkewError and nothing is
// retried. Only api.IsSchemaSkew falls back; every other error, and a legacy
// call's own error, goes through mapErr.
func callWithSkewFallback[N, L any](newCall func() (N, error), legacyCall func() (L, error), refuseFallback bool, mapErr func(error) error) (n N, l L, usedLegacy bool, err error) {
	n, err = newCall()
	if err == nil {
		return n, l, false, nil
	}
	if !api.IsSchemaSkew(err) {
		return n, l, false, mapErr(err)
	}
	if refuseFallback {
		return n, l, false, relaunchSkewError()
	}
	l, err = legacyCall()
	if err != nil {
		return n, l, true, mapErr(err)
	}
	return n, l, true, nil
}
