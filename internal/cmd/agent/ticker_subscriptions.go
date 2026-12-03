package agent

import (
	"context"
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

type tickerSubscriptionDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// tickerSubscriptionChangeDTO echoes the two arguments as typed: the server
// returns neither.
type tickerSubscriptionChangeDTO struct {
	AgentRef           string `json:"agentRef"`
	Name               string `json:"name"`
	Changed            bool   `json:"changed"`
	AnnouncementFailed bool   `json:"announcementFailed"`
}

const tickerSubscriptionsHelp = `A role Agent's list of ticker names. It is not a ticker template (see
"agent ticker-templates") and not one worker's subscription (see "ticker
subscribe"): these commands neither change nor cancel a worker's own
subscriptions.

A name resolves to the ticker of that name in each App where the Agent is
installed. A name with no ticker wakes nobody and is not an error. The server
trims the name and matches it ignoring case.

Reading needs read access to the Agent. Writing needs managing it (managing an
App is not enough) and is refused from a worker session: from a bound worktree,
add and remove send that session and the server refuses it. A manager runs them
outside the bound worktree.

Exit codes: 2 for bad input or an unusable worktree binding, 4 when the Agent
is missing or not readable, 8 when you may not manage it or the write comes
from a worker session.`

func newCmdAgentTickerSubscriptions(f *cmdutil.Factory) *cobra.Command {
	group := &cobra.Command{
		Use:     "ticker-subscriptions",
		Aliases: []string{"ticker-subscription"},
		Short:   "Read and edit a role Agent's list of ticker names",
		Long:    tickerSubscriptionsHelp,
	}
	group.AddCommand(newTickerSubscriptionList(f), newTickerSubscriptionWrite(f, false), newTickerSubscriptionWrite(f, true))
	return group
}

// nonBlankArgs refuses a blank argument before any request. The values are
// still sent unchanged: the server is the only judge of them.
func nonBlankArgs(names []string, args []string) error {
	for i, a := range args {
		if strings.TrimSpace(a) == "" {
			return exitcode.Newf(exitcode.Usage, "%s must not be blank", names[i])
		}
	}
	return nil
}

func newTickerSubscriptionList(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:     "list <agent-ref>",
		Aliases: []string{"ls"},
		Short:   "List this Agent's own ticker names",
		Long: `List this Agent's own names; inherited names are not shown. Rows keep the
server's order. Prints a table with id and name; --json prints an array of
{id,name} ([] when empty).
Requires read access to the Agent. No worker session is sent.
See "hadron agent ticker-subscriptions --help" for what a name does.`,
		Example: `  hadron agent ticker-subscriptions list hrn:agent:acme.com:iris --json`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := nonBlankArgs([]string{"<agent-ref>"}, args); err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			resp, err := gen.AgentTickerSubscriptions(cmd.Context(), client, args[0])
			if err != nil {
				return api.MapError(err)
			}
			if resp == nil || resp.AgentTickerSubscriptions == nil {
				return exitcode.Newf(exitcode.Error, "server returned no ticker-name list")
			}
			rows := []tickerSubscriptionDTO{}
			for _, r := range resp.AgentTickerSubscriptions {
				if r == nil || r.Id == "" || r.Name == "" {
					return exitcode.Newf(exitcode.Error, "server returned an incomplete ticker name")
				}
				rows = append(rows, tickerSubscriptionDTO{ID: r.Id, Name: r.Name})
			}
			return output.Write(f.IOStreams, f.JSON, rows, func(w io.Writer) error {
				table := output.NewTable(w, "ID", "NAME")
				for _, r := range rows {
					table.Row(output.SafeCell(r.ID), output.SafeCell(r.Name))
				}
				return table.Flush()
			})
		},
	}
}

func newTickerSubscriptionWrite(f *cmdutil.Factory, remove bool) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "add <agent-ref> <name>",
		Short: "Add a ticker name to a role Agent's list",
		Long: `Add one ticker name to the Agent's own list. No ticker of that name has to
exist. A name already in the list, in any letter case, changes nothing (exit 0).
Prints one line, or {agentRef,name,changed,announcementFailed} with --json
(agentRef and name as typed). announcementFailed means the change is stored but
a team-chat notice failed: a warning on stderr, exit 0.
Requires managing the Agent, outside a bound worktree.
See "hadron agent ticker-subscriptions --help" for shared rules.`,
		Example: `  hadron agent ticker-subscriptions add hrn:agent:acme.com:iris check-in`,
		Args:    cobra.ExactArgs(2),
	}
	if remove {
		cmd.Use = "remove <agent-ref> <name>"
		cmd.Aliases = []string{"rm"}
		cmd.Short = "Remove one of the Agent's own ticker names"
		cmd.Long = `Remove one name from the Agent's own list. An inherited name stays in effect.
A name that is not in the Agent's own list changes nothing (exit 0). Workers of
the Agent that get the name only from this list stop being woken by it, in every
App. Their own subscriptions are untouched.
Prompts on a TTY; non-interactive callers need --yes. Prints one line, or
{agentRef,name,changed,announcementFailed} with --json (agentRef and name as
typed). announcementFailed means the change is stored but a team-chat notice
failed: a warning on stderr, exit 0.
Requires managing the Agent, outside a bound worktree.
See "hadron agent ticker-subscriptions --help" for shared rules.`
		cmd.Example = `  hadron agent ticker-subscriptions remove hrn:agent:acme.com:iris check-in --yes`
		cmd.Flags().BoolVar(&yes, "yes", false, "Confirm the removal without prompting")
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := nonBlankArgs([]string{"<agent-ref>", "<name>"}, args); err != nil {
			return err
		}
		agentRef, name := args[0], args[1]
		prompt := fmt.Sprintf("Remove ticker name %s from %s? Workers that get it only from this list stop being woken by it.", output.SafeCell(name), output.SafeCell(agentRef))
		// Off a terminal Confirm refuses at once, before anything is read or sent.
		if remove && !yes && !f.IOStreams.IsInputTerminal() {
			return cmdutil.Confirm(f.IOStreams, yes, prompt)
		}
		// Resolved before the prompt, so an unusable binding refuses without
		// asking and a change during the prompt is seen.
		session, err := f.ResolveImplicitWorkerSession(cmd.Context())
		if err != nil {
			return err
		}
		if remove {
			if err := cmdutil.Confirm(f.IOStreams, yes, prompt); err != nil {
				return err
			}
		}
		client, err := f.GraphQLClient()
		if err != nil {
			return err
		}
		ctx, err := tickerSubscriptionWriteContext(cmd.Context(), f, session)
		if err != nil {
			return err
		}
		dto := tickerSubscriptionChangeDTO{AgentRef: agentRef, Name: name}
		if remove {
			resp, err := gen.RemoveAgentTickerSubscription(ctx, client, agentRef, name)
			if err != nil {
				return api.MapError(err)
			}
			if resp == nil || resp.RemoveAgentTickerSubscription == nil || resp.RemoveAgentTickerSubscription.Changed == nil || resp.RemoveAgentTickerSubscription.AnnouncementFailed == nil {
				return exitcode.Newf(exitcode.Error, "server returned no complete result; list the names to see whether it was removed")
			}
			dto.Changed, dto.AnnouncementFailed = *resp.RemoveAgentTickerSubscription.Changed, *resp.RemoveAgentTickerSubscription.AnnouncementFailed
		} else {
			resp, err := gen.AddAgentTickerSubscription(ctx, client, agentRef, name)
			if err != nil {
				return api.MapError(err)
			}
			if resp == nil || resp.AddAgentTickerSubscription == nil || resp.AddAgentTickerSubscription.Changed == nil || resp.AddAgentTickerSubscription.AnnouncementFailed == nil {
				return exitcode.Newf(exitcode.Error, "server returned no complete result; list the names to see whether it was added")
			}
			dto.Changed, dto.AnnouncementFailed = *resp.AddAgentTickerSubscription.Changed, *resp.AddAgentTickerSubscription.AnnouncementFailed
		}
		if dto.AnnouncementFailed {
			_, _ = fmt.Fprintln(f.IOStreams.ErrOut, "warning: the change was made, but announcing it failed in at least one App's team chat; running the command again will not announce it.")
		}
		return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
			_, err := fmt.Fprintln(w, tickerSubscriptionChangeLine(remove, dto.Changed, output.SafeCell(agentRef), output.SafeCell(name)))
			return err
		})
	}
	return cmd
}

// tickerSubscriptionWriteContext runs immediately before the mutation. It is a
// check at that moment, not a lock: a binding made between it and the send is
// not seen. A bound
// worktree's session is re-verified; an unbound one is looked at again, so a
// binding made during the prompt is never written past as the person.
func tickerSubscriptionWriteContext(ctx context.Context, f *cmdutil.Factory, session cmdutil.WorkerWriteContext) (context.Context, error) {
	if session != nil {
		return session(ctx)
	}
	now, err := f.ResolveImplicitWorkerSession(ctx)
	if err != nil {
		return nil, err
	}
	if now != nil {
		return nil, exitcode.Newf(exitcode.Usage, "this worktree was bound to a worker session during the run; nothing was sent")
	}
	return ctx, nil
}

func tickerSubscriptionChangeLine(remove, changed bool, agentRef, name string) string {
	switch {
	case remove && changed:
		return fmt.Sprintf("Removed ticker name %s from %s. Inherited names stay in effect.", name, agentRef)
	case remove:
		return fmt.Sprintf("%s is not in %s's own list; nothing changed. An inherited name stays in effect.", name, agentRef)
	case changed:
		return fmt.Sprintf("Added ticker name %s to %s.", name, agentRef)
	default:
		return fmt.Sprintf("%s is already in %s's list; nothing changed.", name, agentRef)
	}
}
