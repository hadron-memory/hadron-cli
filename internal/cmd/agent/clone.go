package agent

import (
	"fmt"
	"io"
	"strings"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
	"github.com/spf13/cobra"
)

// clonedAgent is `agent clone`'s --json shape: the Agent fields as before plus
// the grant-request report beside them (cli#3645; additive fields).
type clonedAgent struct {
	agentDTO
	cmdutil.GrantReportOutcome
}

func newCmdClone(f *cmdutil.Factory) *cobra.Command {
	var target, name, slug string
	cmd := &cobra.Command{
		Use:   "clone <source> --to <org> [--name N] [--slug S]",
		Short: "Clone an Agent into an organization you administer",
		Long: `Clone a PUBLIC Agent, or one you manage in its own organization, into an
organization you administer. The server creates a new PERSONAL-draft Agent
with its own copy of the system memory, and copies its links and imports.
Linked memories stay links, not copied knowledge. The target must be an
organization. Optional name and slug overrides are decided by the server.

Prints the new Agent URN returned by the server; --json returns the normal
Agent fields plus grantRequestsStatus (reported, unavailable or missing) and,
when a report came back, grantRequests.

One clone mutation is sent (cloneAgentWithGrantReport). Only if the server rejects that
field as unknown (nothing ran) does the older cloneAgent run instead. Otherwise:
no install, no manual-copy fallback and no automatic retry.
A typed refusal means nothing was created: fix the cause and rerun. A
source-changed conflict may be marked retryable by the server, but is never
retried for you. If the connection is lost, or the server answers without the
new Agent, the outcome is unknown (exit 7) and the clone may exist: run
'hadron agent list --org <org> --visibility PERSONAL' before cloning again.
Without --name the clone carries the source's name.

It also prints the Agent's grant-request report, covering only the
Apps you manage, so an empty report does not mean nothing was written; a server
that predates it gets the older call and the output says "no report from this
server". A failed call is never retried or repeated with the older one.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(args[0]) == "" || strings.TrimSpace(target) == "" {
				return exitcode.Newf(exitcode.Usage, "give a nonempty source and --to organization")
			}
			var nameArg, slugArg *string
			if cmd.Flags().Changed("name") {
				nameArg = &name
			}
			if cmd.Flags().Changed("slug") {
				slugArg = &slug
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			// cli#3645: the successor mutation answers the clone plus the grant
			// request report. Only the framework's unknown-field refusal of the
			// successor (nothing ran) selects the legacy cloneAgent; any other
			// failure is returned as it is, never retried: the clone may exist.
			made, _, err := cmdutil.WithGrantReportFallback("cloneAgentWithGrantReport",
				func() (*clonedAgent, error) {
					resp, err := gen.CloneAgentWithGrantReport(cmd.Context(), client, args[0], target, nameArg, slugArg)
					if err != nil {
						return nil, err
					}
					p := resp.CloneAgentWithGrantReport
					if p == nil || p.Agent == nil {
						return nil, api.CloneOutcomeUnknownError("the server answered without the cloned Agent")
					}
					return &clonedAgent{agentDTOFromFields(p.Agent.AgentFields), cmdutil.GrantReportFrom(p.GrantRequests)}, nil
				},
				func() (*clonedAgent, error) {
					resp, err := gen.CloneAgent(cmd.Context(), client, args[0], target, nameArg, slugArg)
					if err != nil {
						return nil, err
					}
					if resp == nil || resp.CloneAgent == nil {
						return nil, api.CloneOutcomeUnknownError("the server answered without the cloned Agent")
					}
					return &clonedAgent{agentDTOFromFields(resp.CloneAgent.AgentFields), cmdutil.GrantReportUnavailableOutcome()}, nil
				})
			if err != nil {
				return api.MapCloneAgentError(err)
			}
			return output.Write(f.IOStreams, f.JSON, made, func(w io.Writer) error {
				if _, err := fmt.Fprintln(w, made.URN); err != nil {
					return err
				}
				return cmdutil.WriteGrantReportOutcome(w, made.GrantReportOutcome)
			})
		},
	}
	cmd.Flags().StringVar(&target, "to", "", "destination organization id or URN (required)")
	cmd.Flags().StringVar(&name, "name", "", "name for the clone (server default when omitted)")
	cmd.Flags().StringVar(&slug, "slug", "", "slug for the clone (server default when omitted)")
	return cmd
}
