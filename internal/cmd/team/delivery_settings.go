package team

import (
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/instruction"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// Explicit DTO: schema regeneration must not change this JSON contract.
type deliverySettingsDTO struct {
	DarkAlarmWindowSeconds int `json:"darkAlarmWindowSeconds"`
	HostAlarmWindowSeconds int `json:"hostAlarmWindowSeconds"`
	BatchWindowSeconds     int `json:"batchWindowSeconds"`
	BusyDelaySeconds       int `json:"busyDelaySeconds"`
	StuckWindowSeconds     int `json:"stuckWindowSeconds"`
	CheckPeriodSeconds     int `json:"checkPeriodSeconds"`
	FailedChecksToOverdue  int `json:"failedChecksToOverdue"`
}

// The host-delivery alarm window's bounds (hadron-server#5735, spec
// cor:agt:070:11: default 600, 300..86400 seconds). The spec marks the bounds
// Proposed: the server stays authoritative, so this client check only turns an
// obvious slip into a Usage refusal before any call. If the spec's bounds move,
// move these with them, or the CLI refuses values the server accepts.
const (
	hostAlarmWindowMin = 300
	hostAlarmWindowMax = 86400
)

// deliverySettingFlags names every field flag of `set`, so "was any field
// supplied" is one list rather than two hand-copied chains.
var deliverySettingFlags = []string{
	"batch-window-seconds", "busy-delay-seconds", "stuck-window-seconds",
	"check-period-seconds", "failed-checks-to-overdue",
	"dark-alarm-window-seconds", "host-alarm-window-seconds",
}

const deliverySettingsHelp = `In use: how the server decides a worker has gone quiet.
A worker expected to check the team channel has a check period (default 600
seconds). After failed checks to overdue (default 2, minimum 1) missed periods,
plus 5 minutes of slack, the server marks it OVERDUE; the server derives that
status, these commands do not calculate it. A ticker is the schedule that wakes
workers to check the chat ("hadron ticker --help"). When you change the check
period, also set the team ticker's cadence to the same value, for example
"hadron ticker update <ticker-id> --cadence-seconds <seconds>": this command does
not edit tickers.

A host alarm is the alert raised for a host that held a worker's due wake with
no acknowledged delivery. It uses the host alarm window (default 600 seconds,
bounds 300–86400); the server is the authority on the bounds.

A dark alarm is the alert raised for a worker that has gone silent. It uses the
dark alarm window (default 1800 seconds, server bounds 300–86400). A task-less
alarm names the worker and whether it is overdue or has an unacknowledged wake.
Acknowledging it does not end the episode.

Deprecated, kept for compatibility (leave these alone unless you need the
ticker floor): the batch window, busy delay and stuck window were push-delivery
settings and have no new checking consumer. The batch window is still the
ticker cadence floor: no ticker or self-subscription may tick faster than it.
Lowering it allows faster tickers. Existing tickers keep their cadence. Raising
it above a live ticker's cadence is refused, naming the tickers to slow or
delete first. Managers change this shared floor; minimum 60 seconds, default
120. It also limits the normal wake rate. Defaults for busy delay and stuck
window are 600 and 900 seconds.

The server rejects values outside its current limits: busy delay 1–86400
seconds, stuck window 1–604800 seconds, and stuck must exceed busy plus the
batch window. It also checks the self-subscription cadence. These busy/stuck
limits and write rights describe current server behavior.

A successful settings write does not mean anything was delivered.`

func newCmdTeamDeliverySettings(f *cmdutil.Factory) *cobra.Command {
	c := &cobra.Command{Use: "delivery-settings <command>", Short: "Read or change the App's delivery settings", Long: deliverySettingsHelp}
	c.AddCommand(newCmdTeamDeliverySettingsAction(f, false), newCmdTeamDeliverySettingsAction(f, true))
	return c
}

func newCmdTeamDeliverySettingsAction(f *cmdutil.Factory, set bool) *cobra.Command {
	use, short := "get", "Show the App's delivery settings"
	help := "Any App participant may read these settings.\n\n" + deliverySettingsHelp
	if set {
		use, short = "set", "Change the App's delivery settings"
		help = "Change only the fields you pass; omitted fields keep their values.\nNo null or reset values are accepted.\nWith no field flags, set returns current setting values but still requires\nmanager write permission. Use get for a read.\n\nThe server checks App-manager authority. Without --instruction, the call\nuses your ordinary authenticated caller with no worker session. With the\nflag, the binding and instruction behavior below apply.\n\n" + deliverySettingsHelp
	}
	c := &cobra.Command{Use: use, Short: short, Long: help, Args: cobra.NoArgs}
	if set {
		c.Example = `  hadron team delivery-settings set --check-period-seconds 900
  hadron ticker update <ticker-id> --cadence-seconds 900
  hadron team delivery-settings set --dark-alarm-window-seconds 3600
  hadron team delivery-settings set --host-alarm-window-seconds 900`
	}
	var batch, busy, stuck, checkPeriod, failedChecks, darkWindow, hostWindow string
	if set {
		c.Flags().StringVar(&batch, "batch-window-seconds", "", "Shared ticker cadence floor and batch window, whole seconds (minimum 60); existing tickers keep their cadence; raising above a live ticker is refused")
		c.Flags().StringVar(&busy, "busy-delay-seconds", "", "Busy delay in whole seconds; the server checks its current limits")
		c.Flags().StringVar(&stuck, "stuck-window-seconds", "", "Stuck window in whole seconds; the server checks its current limits and joint relation")
		c.Flags().StringVar(&checkPeriod, "check-period-seconds", "", "Expected team-channel check period in whole seconds; coordinate it with the team ticker cadence")
		c.Flags().StringVar(&failedChecks, "failed-checks-to-overdue", "", "Missed check periods before OVERDUE (server minimum 1), plus 5 minutes slack")
		c.Flags().StringVar(&darkWindow, "dark-alarm-window-seconds", "", "Dark-worker alarm window in whole seconds (server bounds 300–86400)")
		c.Flags().StringVar(&hostWindow, "host-alarm-window-seconds", "", "Host-delivery alarm window in whole seconds, 300..86400 (default 600); how long a host may hold a due wake with no acknowledged delivery")
	}
	if set {
		// One server statement per page: the body says 2026-11-04, so the flag
		// does too instead of a commit hash.
		instruction.AddManagerFlag(c, deliverySettingsInstructionMinimum)
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		var claim *gen.ActInstructionInput
		var instructed InstructedWrite
		if set {
			var err error
			claim, instructed, err = managerInstruction(cmd, f)
			if err != nil {
				return err
			}
		}
		input := struct {
			BatchWindowSeconds, BusyDelaySeconds, StuckWindowSeconds, CheckPeriodSeconds, FailedChecksToOverdue, DarkAlarmWindowSeconds, HostAlarmWindowSeconds *int
		}{}
		if set {
			for _, v := range []struct {
				name, raw string
				dst       **int
			}{
				{"batch-window-seconds", batch, &input.BatchWindowSeconds},
				{"busy-delay-seconds", busy, &input.BusyDelaySeconds},
				{"stuck-window-seconds", stuck, &input.StuckWindowSeconds},
				{"check-period-seconds", checkPeriod, &input.CheckPeriodSeconds},
				{"failed-checks-to-overdue", failedChecks, &input.FailedChecksToOverdue},
				{"dark-alarm-window-seconds", darkWindow, &input.DarkAlarmWindowSeconds},
				{"host-alarm-window-seconds", hostWindow, &input.HostAlarmWindowSeconds},
			} {
				if !cmd.Flags().Changed(v.name) {
					continue
				}
				// GraphQL Int is signed 32-bit. Ranges/relations stay server-owned.
				n, err := strconv.ParseInt(v.raw, 10, 32)
				if err != nil {
					if v.name == "host-alarm-window-seconds" {
						return exitcode.Newf(exitcode.Usage, "--%s must be a whole number of seconds in %d..%d; no null or default value", v.name, hostAlarmWindowMin, hostAlarmWindowMax)
					}
					return exitcode.Newf(exitcode.Usage, "--%s takes a whole number (maximum 2147483647); no null or default value", v.name)
				}
				if v.name == "host-alarm-window-seconds" && (n < hostAlarmWindowMin || n > hostAlarmWindowMax) {
					return exitcode.Newf(exitcode.Usage, "--%s must be a whole number of seconds in %d..%d", v.name, hostAlarmWindowMin, hostAlarmWindowMax)
				}
				value := int(n)
				*v.dst = &value
			}
		}
		ctx := cmd.Context()
		b, err := readBindingOrNilWithApp(ctx, f)
		if err != nil {
			return err
		}
		scope, err := resolveTeamAppScope(ctx, f, b)
		if err != nil {
			return err
		}
		client, err := f.GraphQLClient()
		if err != nil {
			return err
		}
		var fields *gen.AppDeliverySettingsFields
		if set {
			writeCtx, e := managerWriteContext(cmd, scope.Ref, claim, instructed)
			if e != nil {
				return e
			}
			r, e := setManagerDeliverySettings(writeCtx, client, scope.Ref, input.BatchWindowSeconds, input.BusyDelaySeconds, input.StuckWindowSeconds, input.CheckPeriodSeconds, input.DarkAlarmWindowSeconds, input.HostAlarmWindowSeconds, input.FailedChecksToOverdue, claim)
			if e != nil {
				return api.MapError(e)
			}
			if r != nil && r.SetAppDeliverySettings != nil {
				fields = &r.SetAppDeliverySettings.AppDeliverySettingsFields
			}
		} else {
			r, e := gen.TeamDeliverySettings(ctx, client, scope.Ref)
			if e != nil {
				return api.MapError(e)
			}
			if r != nil && r.AppDeliverySettings != nil {
				fields = &r.AppDeliverySettings.AppDeliverySettingsFields
			}
		}
		if fields == nil {
			return exitcode.Newf(exitcode.Error, "server returned no delivery settings")
		}
		dto := deliverySettingsDTO{
			BatchWindowSeconds: fields.BatchWindowSeconds, BusyDelaySeconds: fields.BusyDelaySeconds,
			StuckWindowSeconds:     fields.StuckWindowSeconds,
			DarkAlarmWindowSeconds: fields.DarkAlarmWindowSeconds,
			HostAlarmWindowSeconds: fields.HostAlarmWindowSeconds,
			CheckPeriodSeconds:     fields.CheckPeriodSeconds, FailedChecksToOverdue: fields.FailedChecksToOverdue,
		}
		label := lazyAppLabel(ctx, f, scope)
		return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
			if _, err := fmt.Fprintf(w, "app: %s\n", label()); err != nil {
				return err
			}
			supplied := false
			for _, name := range deliverySettingFlags {
				if set && cmd.Flags().Changed(name) {
					supplied = true
				}
			}
			if set && !supplied {
				if _, err := fmt.Fprintln(w, "No setting fields supplied. Current setting values (manager-only set):"); err != nil {
					return err
				}
			}
			if supplied {
				if _, err := fmt.Fprintln(w, "Delivery settings updated."); err != nil {
					return err
				}
			}
			t := output.NewTable(w, "SETTING", "SERVER VALUE")
			t.Row("dark alarm window", fmt.Sprintf("%d s", dto.DarkAlarmWindowSeconds))
			t.Row("host alarm window", fmt.Sprintf("%d s", dto.HostAlarmWindowSeconds))
			t.Row("check period", fmt.Sprintf("%d s", dto.CheckPeriodSeconds))
			t.Row("failed checks to overdue", strconv.Itoa(dto.FailedChecksToOverdue))
			t.Row("batch window / ticker cadence floor (deprecated)", fmt.Sprintf("%d s", dto.BatchWindowSeconds))
			t.Row("busy delay (deprecated)", fmt.Sprintf("%d s", dto.BusyDelaySeconds))
			t.Row("stuck window (deprecated)", fmt.Sprintf("%d s", dto.StuckWindowSeconds))
			return t.Flush()
		})
	}
	return c
}
