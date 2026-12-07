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

// modelGroupDTO is one Agent model group as the server stored it (#1485 S1,
// cor:agt:060:12). It carries no origin: an Agent's own definition is the
// management read; the App-side effective list is where origins live.
type modelGroupDTO struct {
	Name      string   `json:"name"`
	Patterns  []string `json:"patterns"`
	UpdatedAt string   `json:"updatedAt"`
}

// modelGroupDeletedDTO confirms one deleteAgentModelGroup.
type modelGroupDeletedDTO struct {
	Agent   string `json:"agent"`
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}

func modelGroupFrom(name string, patterns []string, updatedAt string) modelGroupDTO {
	p := make([]string, 0, len(patterns))
	p = append(p, patterns...)
	return modelGroupDTO{Name: name, Patterns: p, UpdatedAt: updatedAt}
}

// patternsText renders a pattern list for humans; an empty list is "(none)",
// which is a real group that matches no one, not an absent one.
func patternsText(patterns []string) string {
	if len(patterns) == 0 {
		return "(none)"
	}
	cells := make([]string, len(patterns))
	for i, p := range patterns {
		cells[i] = output.SafeCell(p)
	}
	return strings.Join(cells, ", ")
}

const modelGroupLong = `A model group is a named list of model patterns (lowercase globs: * any run,
? one character) matched against a worker session's self-reported model. It is
a matching input only, never an authorization input. The Agent declares its
groups. An App that has this Agent as its Team Agent may override one by name
or add its own (see "hadron app model-group"). A Team Agent is the Agent a team
App installs to hold the team's shared definitions, such as its roles and its
team chat.

Names and patterns are sent exactly as given. The server lowercases them and
enforces the name grammar and its limits; the CLI decides nothing about them.
Only whoever manages the Agent may read or change its groups.`

// modelGroupWriteLong is added to set and delete only: list is a read, and the worker-session
// rule covers writes that manage an Agent (cor:agt:080:35).
const modelGroupWriteLong = `

From a bound worktree, set and delete send the worker session, and the server
refuses a worker managing an Agent (AGENT_MANAGEMENT_WORKER_SESSION_REFUSED,
exit 8); the Agent's manager runs them outside a bound worktree. A binding that
cannot be trusted (unreadable, incomplete or for another server) stops the
command before any mutation is sent; it never falls back to your own right.`

const (
	modelGroupWriteSubject = "this model-group write"
	modelGroupWriteRemedy  = "run it outside a bound worktree to act as yourself"
)

// modelGroupWriteContext is the context the one mutation is sent with (cli#3624,
// cor:agt:080:35): carrying the bound worker session when this worktree is bound, the person's
// own when it is not, and an error (exit 2, no mutation sent) when the binding cannot be trusted.
// It is the ticker-template writes' resolver (agentWriteSession) called at the moment of sending:
// for delete that is AFTER the confirmation, because the resolver may send its read of the bound
// session's end (#914) and the gate allows no request before the prompt is answered; delete guards
// the gap with a request-free binding snapshot taken before the prompt and compared after it.
func modelGroupWriteContext(ctx context.Context, f *cmdutil.Factory, approved *string) (context.Context, error) {
	// A non-empty snapshot with a blank session id is an incomplete binding, which the resolver
	// refuses. Were it removed while the resolver read, the resolver would take the worktree for
	// unbound and "" would equal the snapshot's blank session: refuse it before the resolver reads
	// anything (cli#3641).
	if approved != nil && *approved != "" && cmdutil.BindingSnapshotSession(*approved) == "" {
		return nil, exitcode.Newf(exitcode.Usage, "this worktree's session binding is incomplete (no session id), so no mutation was sent. Run it outside a bound worktree to act as yourself")
	}
	// A worker is refused these writes, so there is no "rerun as the worker" advice to give.
	wctx, err := agentWriteSession(ctx, f, modelGroupWriteSubject, modelGroupWriteRemedy,
		"The server refuses a worker this write; "+modelGroupWriteRemedy)
	if err != nil {
		return nil, err
	}
	sendCtx, err := templateWriteContext(ctx, wctx)
	if err != nil {
		return nil, err
	}
	// The resolver's own read selects the actor. When the caller approved a snapshot before a
	// prompt, the session the resolver chose must BE that snapshot's session (or none, for an
	// unbound snapshot): a binding removed, replaced or restored between two local snapshots
	// cannot then change who the delete is sent as, in any direction (bound to unbound, unbound
	// to bound, or bound to a different session).
	if approved != nil && api.SessionIn(sendCtx) != cmdutil.BindingSnapshotSession(*approved) {
		return nil, exitcode.Newf(exitcode.Usage, "this worktree's session binding changed while the delete was being prepared, so it was not sent; no mutation was sent. Run it again")
	}
	return sendCtx, nil
}

// modelGroupWriteError maps a write's error: SESSION_NOT_LIVE keeps its conflict mapping and fixed
// next step (as the template writes), every other code its own exit with the server code kept.
func modelGroupWriteError(err error) error {
	if api.OnlyErrorCodes(err, "SESSION_NOT_LIVE") {
		return templateWriteError(err)
	}
	return api.MapErrorKeepingCode(err)
}

func newCmdAgentModelGroup(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "model-group <command>",
		Aliases: []string{"model-groups"},
		Short:   "Manage the model groups an Agent declares",
		Long:    modelGroupLong,
	}
	cmd.AddCommand(newCmdAgentModelGroupList(f))
	cmd.AddCommand(newCmdAgentModelGroupSet(f))
	cmd.AddCommand(newCmdAgentModelGroupDelete(f))
	return cmd
}

func agentRefArg(arg string) (string, error) {
	ref := strings.TrimSpace(arg)
	if ref == "" {
		return "", exitcode.Newf(exitcode.Usage, "the agent reference is empty")
	}
	return ref, nil
}

func newCmdAgentModelGroupList(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:     "list <agent>",
		Aliases: []string{"ls"},
		Short:   "List the model groups an Agent declares",
		Long: `List the Agent's own model groups by name, as stored: name, patterns and
updatedAt. There is no origin here; App overrides are not applied. To see the
groups in force in an App, use hadron app model-group list.

This is a management read. An Agent you cannot read is not found (exit 4); one
you can read but do not manage is refused (exit 8).

JSON is an array of {name, patterns, updatedAt} ([] when there are none);
patterns is [] for a group with no patterns.

` + modelGroupLong,
		Example: `  hadron agent model-group list hrn:agent:acme.com:iris
  hadron agent model-group list hrn:agent:acme.com:iris --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := agentRefArg(args[0])
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			resp, err := gen.AgentModelGroups(cmd.Context(), client, ref)
			if err != nil {
				return api.MapErrorKeepingCode(err)
			}
			rows := []modelGroupDTO{}
			for _, g := range resp.AgentModelGroups {
				if g == nil {
					return exitcode.Newf(exitcode.Error, "the server returned a null model group")
				}
				rows = append(rows, modelGroupFrom(g.Name, g.Patterns, g.UpdatedAt))
			}
			return output.Write(f.IOStreams, f.JSON, rows, func(w io.Writer) error {
				if len(rows) == 0 {
					_, err := fmt.Fprintln(w, "This Agent declares no model groups.")
					return err
				}
				t := output.NewTable(w, "NAME", "PATTERNS", "UPDATED")
				for _, g := range rows {
					t.Row(output.SafeCell(g.Name), patternsText(g.Patterns), output.SafeCell(g.UpdatedAt))
				}
				return t.Flush()
			})
		},
	}
}

func newCmdAgentModelGroupSet(f *cmdutil.Factory) *cobra.Command {
	var patterns []string
	cmd := &cobra.Command{
		Use:   "set <agent> <name> [--pattern <glob>...]",
		Short: "Create an Agent model group or replace its whole pattern list",
		Long: `Create the named group, or replace its whole pattern list (no merge). Repeat
--pattern once per glob; each value is sent as one list item, never split on
commas. With no --pattern the group is set to an empty list, which the server
accepts: a group that matches no one.

Installs that override this group keep their own list. One mutation is sent
and never retried. JSON is the stored group {name, patterns, updatedAt}, as
the server returns it (lowercased).

` + modelGroupLong + modelGroupWriteLong,
		Example: `  hadron agent model-group set hrn:agent:acme.com:iris frontier --pattern 'claude-opus-*' --pattern 'gpt-6*'
  hadron agent model-group set hrn:agent:acme.com:iris parked`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := agentRefArg(args[0])
			if err != nil {
				return err
			}
			// Always a non-nil slice: genqlient marshals nil as null, and the
			// empty list is a real value here.
			list := append([]string{}, patterns...)
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			ctx, err := modelGroupWriteContext(cmd.Context(), f, nil)
			if err != nil {
				return err
			}
			resp, err := gen.SetAgentModelGroup(ctx, client, ref, args[1], list)
			if err != nil {
				return modelGroupWriteError(err)
			}
			g := resp.SetAgentModelGroup
			if g == nil {
				return exitcode.Newf(exitcode.Error, "the server did not return the model group; list the Agent's groups before retrying")
			}
			dto := modelGroupFrom(g.Name, g.Patterns, g.UpdatedAt)
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "✓ set model group %s on agent %s\n  patterns: %s\n", output.SafeCell(dto.Name), output.SafeCell(ref), patternsText(dto.Patterns))
				return err
			})
		},
	}
	cmd.Flags().StringArrayVar(&patterns, "pattern", nil, "a model glob; repeat for each (omit all for an empty list)")
	return cmd
}

// modelGroupDeleteSnapshot keeps snapshot failures specific to this person-only write. unsent is
// what the failure may truthfully say: a read after the resolver's request cannot say "nothing".
func modelGroupDeleteSnapshot(ctx context.Context, f *cmdutil.Factory, unsent string) (string, error) {
	snapshot, err := f.TakeBindingSnapshot(ctx)
	if err != nil {
		return "", exitcode.Newf(exitcode.Usage, "cannot read this worktree's session binding for this model-group delete; %s. Run it outside a bound worktree to act as yourself", unsent)
	}
	return snapshot, nil
}

func newCmdAgentModelGroupDelete(f *cmdutil.Factory) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete <agent> <name> [--yes]",
		Aliases: []string{"rm"},
		Short:   "Delete one of an Agent's model groups",
		Long: `Delete the Agent's group of this name. Installs that override it keep their
own list. A name the Agent does not declare is refused by the server
(MODEL_GROUP_NOT_FOUND). Confirmation is required; scripts pass --yes.

One mutation is sent and never retried. JSON is {agent, name, deleted}.

` + modelGroupLong + modelGroupWriteLong,
		Example: `  hadron agent model-group delete hrn:agent:acme.com:iris parked --yes`,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := agentRefArg(args[0])
			if err != nil {
				return err
			}
			name := args[1]
			// A request-free snapshot of the binding BEFORE the prompt, compared after it: the
			// resolver below may send a request, which the gate allows only once the prompt is
			// answered, yet a binding removed, created or replaced while it waited must not turn
			// a worker's delete into the person's (or the reverse).
			before, err := modelGroupDeleteSnapshot(cmd.Context(), f, "nothing was sent")
			if err != nil {
				return err
			}
			if err := cmdutil.ConfirmDeletion(f.IOStreams, yes, fmt.Sprintf("model group %q of agent %s", name, ref)); err != nil {
				return err
			}
			after, err := modelGroupDeleteSnapshot(cmd.Context(), f, "nothing was sent")
			if err != nil {
				return err
			}
			if after != before {
				return exitcode.Newf(exitcode.Usage, "this worktree's session binding changed while the confirmation waited, so the delete was not sent; nothing was sent. Run it again")
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			ctx, err := modelGroupWriteContext(cmd.Context(), f, &before)
			if err != nil {
				return err
			}
			// The resolver made a network read (the bound session's end), during which the binding
			// could change again: compare once more, request-free, before dispatching.
			if again, err := modelGroupDeleteSnapshot(cmd.Context(), f, "no mutation was sent"); err != nil {
				return err
			} else if again != before {
				return exitcode.Newf(exitcode.Usage, "this worktree's session binding changed while the delete was being prepared, so it was not sent; no mutation was sent. Run it again")
			}
			resp, err := gen.DeleteAgentModelGroup(ctx, client, ref, name)
			if err != nil {
				return modelGroupWriteError(err)
			}
			if !resp.DeleteAgentModelGroup {
				return exitcode.Newf(exitcode.Error, "the server did not confirm the deletion; list the Agent's groups before retrying")
			}
			dto := modelGroupDeletedDTO{Agent: ref, Name: name, Deleted: true}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "✓ deleted model group %s from agent %s\n", output.SafeCell(name), output.SafeCell(ref))
				return err
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "skip confirmation (required non-interactively)")
	return cmd
}
