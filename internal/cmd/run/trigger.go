package run

import (
	"context"
	"io"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// pollInterval is how often `--wait` re-reads the run's status. A package var so
// tests can shorten it.
var pollInterval = 2 * time.Second

func newCmdTrigger(f *cmdutil.Factory) *cobra.Command {
	var (
		app, entry, aiConfig, agent string
		args                        []string
		asSelf, wait                bool
		waitTimeout                 time.Duration
		budget                      cmdutil.BudgetFlags
	)
	cmd := &cobra.Command{
		Use:   "trigger --app <ref> --entry <node-urn> [--arg k=v ...]",
		Short: "Trigger a headless App run now (MANUAL)",
		Long: `Trigger a headless App run now — a MANUAL run of an entry node under the App's
identity. Prints the run id.

--as-self runs on behalf of YOU (required to reach your personal memories, and
only usable by an authenticated user — an App-key caller gets UNAUTHENTICATED).
--arg sets template args (repeatable; value parsed as JSON or string). Args
reach the model only through {{name}} placeholders in the flow node's text (the
entry node is the common case); on a model step, a placeholder that gets no
value renders empty, with no error.
--ai-config selects a named AI config for the run, instead of the one the server
would otherwise pick. --wait polls the run to a terminal status before returning,
then exits non-zero if it ended in a non-COMPLETED status (FAILED/TIMED_OUT/
CANCELLED), so a script can branch on the run's outcome.

--agent names the installed Agent the run is served as (an ID or URN). Omitted,
the App's single installed Agent serves it; an App with several refuses until
you name one.

--budget-tokens / --budget-actions cap this run (positive whole numbers; omitted =
the platform default). A value above the platform default is refused by the
server. Needs a server version that supports budgets.`,
		Example: `  hadron run trigger --app acme.com:ops --entry hrn:node:acme.com:ops:tasks:nightly-digest
  hadron run trigger --app acme.com:ops --entry hrn:node:acme.com:ops:tasks:brief \
    --arg topic=security --as-self --wait --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, cmdArgs []string) error {
			appRef, err := cmdutil.ResolveAppRef(f, app)
			if err != nil {
				return err
			}
			entryURN, err := cmdutil.CanonicalNodeURN(entry)
			if err != nil {
				return err
			}
			eventData, err := cmdutil.KeyValsToJSON(args, "arg")
			if err != nil {
				return err
			}
			budgetTokens, budgetActions, err := budget.Values(cmd)
			if err != nil {
				return err
			}
			agentRef, err := cmdutil.RunAgentFlag(cmd, agent)
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}

			input := &gen.TriggerAppRunInput{
				AppRef:        appRef,
				EntryNodeUrn:  entryURN,
				EventData:     eventData,
				BudgetTokens:  budgetTokens,
				BudgetActions: budgetActions,
				AgentRef:      agentRef,
			}
			if asSelf {
				input.RunAsSelf = &asSelf
			}
			if aiConfig != "" {
				input.AiConfigName = &aiConfig
			}

			ctx, shape := api.WithGraphQLErrorShape(cmd.Context())
			resp, err := gen.TriggerAppRun(ctx, client, input)
			if err != nil {
				return api.MapAppRunFieldsError(err, shape)
			}
			if resp.TriggerAppRun == nil {
				return exitcode.Newf(exitcode.Error, "server returned no run")
			}
			dto := dtoFromFields(resp.TriggerAppRun.AppRunFields)

			var waitErr error
			if wait && !isTerminal(dto.Status) {
				polled, perr := pollToTerminal(cmd, client, dto.ID, waitTimeout)
				// Keep the freshest observed state; on an early timeout (nothing
				// polled yet) fall back to the just-created run so a wait error
				// still leaves a run record to print.
				if polled.ID != "" {
					dto = polled
				}
				waitErr = perr
			}

			// Print the run record FIRST — the run was created, so a --wait that
			// timed out or hit a poll error must still leave the caller a record
			// (id/status) to inspect, especially under --json.
			if err := output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				return writeRunDetail(w, dto)
			}); err != nil {
				return err
			}
			// Then surface the wait outcome via the exit code so scripts can
			// branch on it: a timeout / poll error returns that coded error, and
			// a run that ended in any non-COMPLETED terminal status is a failure
			// (the record — including its failure payload — is already printed,
			// so the terminal-status error is silent).
			switch {
			case waitErr != nil:
				return waitErr
			case wait && isTerminal(dto.Status) && dto.Status != "COMPLETED":
				return exitcode.Silent(exitcode.Error)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&app, "app", "", "App to run (ID or URN; defaults to the App context)")
	cmd.Flags().StringVar(&entry, "entry", "", "fully-qualified entry node URN to run (required)")
	cmd.Flags().BoolVar(&asSelf, "as-self", false, "run on behalf of you (reaches your personal memories; authenticated user only)")
	cmd.Flags().StringArrayVar(&args, "arg", nil, "template arg key=value (repeatable; value parsed as JSON or string)")
	cmd.Flags().StringVar(&aiConfig, "ai-config", "", "named AI config for the run, instead of the one the server would otherwise pick")
	cmd.Flags().StringVar(&agent, "agent", "", "installed Agent (ID or URN) the run is served as; required when the App has several")
	cmd.Flags().BoolVar(&wait, "wait", false, "poll the run to a terminal status before returning")
	cmd.Flags().DurationVar(&waitTimeout, "wait-timeout", 5*time.Minute, "max time to wait with --wait")
	budget.Add(cmd, false)
	_ = cmd.MarkFlagRequired("entry")
	return cmd
}

// pollToTerminal re-reads a run until it reaches a terminal status or the
// timeout elapses. The timeout bounds the whole wait — including a single hung
// poll request — via a deadline context, so `--wait-timeout` is honored even if
// the server stalls. A timeout returns the last-seen run plus a Cancelled-coded
// error so callers/scripts can tell "still running" from "finished".
func pollToTerminal(cmd *cobra.Command, client graphql.Client, runID string, timeout time.Duration) (appRunDTO, error) {
	ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
	defer cancel()
	var last appRunDTO
	timedOut := func() error {
		return exitcode.Newf(exitcode.Cancelled, "run %s did not finish within %s (last status %s)", runID, timeout, statusOr(last))
	}
	// One reused ticker rather than a fresh time.After timer per iteration; the
	// first status read fires immediately (no initial pollInterval delay).
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		// A zero/already-elapsed --wait-timeout must not even issue a poll.
		if ctx.Err() != nil {
			return last, timedOut()
		}
		pollCtx, shape := api.WithGraphQLErrorShape(ctx)
		resp, err := gen.AppRun(pollCtx, client, runID)
		if err != nil {
			if ctx.Err() != nil { // the deadline cancelled an in-flight poll
				return last, timedOut()
			}
			return last, api.MapAppRunFieldsError(err, shape)
		}
		if resp.AppRun == nil {
			return last, exitcode.Newf(exitcode.NotFound, "run %q not found", runID)
		}
		last = dtoFromFields(resp.AppRun.AppRunFields)
		if isTerminal(last.Status) {
			return last, nil
		}
		select {
		case <-ctx.Done():
			return last, timedOut()
		case <-ticker.C:
		}
	}
}
