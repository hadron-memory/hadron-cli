package team

import (
	"fmt"
	"io"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
	"github.com/spf13/cobra"
)

// externalTasksReportDTO is the --json shape of `team external-tasks report`
// (cli#3039). exist and reportedAt are pointers so a value the server leaves
// null renders null, not a made-up false or empty string.
type externalTasksReportDTO struct {
	AppID      string  `json:"appId"`
	Exist      *bool   `json:"exist"`
	ReportedAt *string `json:"reportedAt"`
}

func newCmdTeamExternalTasks(f *cmdutil.Factory) *cobra.Command {
	root := &cobra.Command{
		Use:   "external-tasks <command>",
		Short: "Report whether work exists outside Hadron",
		Long: `An App reports whether tasks exist outside Hadron, so the platform knows
whether the App's lead cadence alarm applies. This group holds the one report.`,
	}
	root.AddCommand(newCmdTeamExternalTasksReport(f))
	return root
}

func newCmdTeamExternalTasksReport(f *cmdutil.Factory) *cobra.Command {
	var exist, none bool
	c := &cobra.Command{
		Use:   "report (--exist | --none)",
		Short: "Report to the App whether external tasks exist",
		Long: `Report the one fact for the App: tasks exist outside Hadron (--exist) or none
do (--none). Pass exactly one; anything else is refused before any request.

The lead cadence alarm does not exist for an App until its first report; once
the latest report says --exist it does. A report of --none only stops NEW alarms:
an open alarm stays open until its lead assigns. The latest report counts
however old it is, and reporting the stored answer again changes nothing. The CLI adds no
schedule, retry or staleness handling, so whoever needs the report kept current
(a script, an Orca host) runs this command again.

Only whoever manages the App may report (APP_MANAGER_REQUIRED, exit 8,
otherwise). The App comes from --app, the App context or the worktree binding.
The command sends one request and prints what the server returned: the App id,
the recorded answer, and when the latest report that changed it was made. --json prints
{appId,exist,reportedAt}; reportedAt is null until a report has changed the answer.`,
		Example: "  hadron team external-tasks report --exist --app acme.com:eng\n  hadron team external-tasks report --none",
		Args:    cobra.NoArgs,
	}
	c.Flags().BoolVar(&exist, "exist", false, "report that external tasks exist")
	c.Flags().BoolVar(&none, "none", false, "report that no external tasks exist")
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		if exist == none {
			return exitcode.Newf(exitcode.Usage, "pass exactly one of --exist or --none; nothing was sent")
		}
		s, client, err := controlsClient(cmd, f)
		if err != nil {
			return err
		}
		r, err := gen.TeamExternalTasksReport(cmd.Context(), client, s.Ref, exist)
		if err != nil {
			return api.MapError(err)
		}
		if r == nil {
			return exitcode.Newf(exitcode.Error, "server returned no external tasks report")
		}
		v := r.ReportExternalTasks
		if v == nil {
			return exitcode.Newf(exitcode.Error, "server returned no external tasks report")
		}
		if v.Exist == nil {
			return exitcode.Newf(exitcode.Error, "server returned no recorded answer for the report")
		}
		d := externalTasksReportDTO{AppID: v.AppId, Exist: v.Exist, ReportedAt: v.ReportedAt}
		label := lazyAppLabel(cmd.Context(), f, s)
		return output.Write(f.IOStreams, f.JSON, d, func(w io.Writer) error {
			if _, e := fmt.Fprintf(w, "app: %s\n", label()); e != nil {
				return e
			}
			state := map[bool]string{true: "exist", false: "none"}[*d.Exist]
			at := "—"
			if d.ReportedAt != nil {
				at = output.SafeCell(*d.ReportedAt)
			}
			_, e := fmt.Fprintf(w, "external tasks: %s (answer last changed %s)\n", state, at)
			return e
		})
	}
	return c
}
