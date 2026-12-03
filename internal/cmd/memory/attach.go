package memory

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

func newCmdAttach(f *cmdutil.Factory) *cobra.Command {
	var app string
	var agent string
	cmd := &cobra.Command{
		Use:   "attach <memoryRef> --app <app-id-or-urn> [--agent <agent-id-or-urn>]",
		Short: "Attach a memory you can read to an App",
		Long: `Attach a memory you can read to an App, so it is in the App's scope.
Attaching gives access to nobody: a person who could not read
the memory before cannot read it after, and the App's key and its runs get no
read from it. The App's key, or a run with no person behind it, reads an
attached memory only through a read grant given by the memory's manager (the
memory.read action in the access-control specs). An attached memory feeds no
run by itself.

The memory itself is unchanged: it keeps its name, URN, class, owner and
access. It may be attached to more than one App, and an attached memory does
not count toward the one-per-class limit on memories you create in an App. The
server decides which memories may be attached; a system memory is refused.
Attaching a memory the App's key can never reach succeeds silently, with no
warning.

If you stop reading the memory, or the App is uninstalled, the attachment stays:
it is listed as inactive to whoever may read the memory, it can still be
detached, and it counts again when the reason ends. Only a person can attach,
and only to an App you are a member of or, for a user-owned App, own; anyone
else is refused as Forbidden (exit 8). The owner of a user-owned App is admitted
with no membership row: the owner of a user-owned App needs no membership row to
create their own memory there or to attach a memory. An older server refuses that
owner with FORBIDDEN (exit 8); a membership row (installing the App normally gives
one) gets them past it. A user-owned App
(one with no organization) takes the same memories: there is no organization to
match, so your own personal or private memory (made with memory set --owner-me)
can be attached like any other memory you can read. Attaching the same memory
again changes nothing. To remove an attachment, use memory detach.

Memory and App references accept an ID or a URN, with or without the hrn:
prefix. --agent is ignored by current servers, which attach the memory to the
App as a whole; an older server still needs it.`,
		Example: `  hadron memory attach hrn:mem:acme.com:handbook --app hrn:app:acme.com:coach
  hadron memory attach hrn:mem:acme.com:team-wiki --app acme.com:coach --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if app == "" {
				return exitcode.Newf(exitcode.Usage, "memory attach requires --app")
			}
			appRef, err := cmdutil.CanonicalAppRef("--app", app)
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			memoryRef := cmdutil.CanonicalMemoryRef(args[0])
			// No client-side rule decides what may be attached (cor:api:240:01): the
			// server judges the class, the read and the membership.
			var agentRef *string
			if agent != "" {
				agentRef = &agent
			}
			resp, err := gen.AttachMemoryToApp(cmd.Context(), client, memoryRef, appRef, agentRef)
			if err != nil {
				// A server that predates attaching without an agent needs --agent: say so when the
				// schema-skew line is what came back and none was given.
				if agent == "" && api.IsSchemaSkew(err) {
					return api.WithCause(exitcode.Newf(exitcode.Usage, "%v; if the server predates attaching without an agent, pass --agent <agent>", api.MapError(err)), api.MapError(err))
				}
				// Keeps the server's code for the --json error's serverCode.
				return api.MapErrorKeepingCode(err)
			}
			if resp == nil || resp.AttachMemoryToApp == nil {
				return exitcode.Newf(exitcode.Error, "server returned no memory")
			}
			m := dtoFromMemory(resp.AttachMemoryToApp)
			return output.Write(f.IOStreams, f.JSON, m, func(w io.Writer) error {
				t := output.NewTable(w)
				t.Row("✓ attached", output.SafeCell(m.URN), "to", appRef)
				return t.Flush()
			})
		},
	}
	cmd.Flags().StringVar(&app, "app", "", "App ID or URN (required)")
	cmd.Flags().StringVar(&agent, "agent", "", "Agent ID or URN: ignored by current servers, needed only by an older one")
	return cmd
}
