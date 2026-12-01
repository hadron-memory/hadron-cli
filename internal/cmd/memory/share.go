package memory

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

func newCmdShare(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "share <command>",
		Aliases: []string{"shares"},
		Short:   "Give one person access to your personal memory",
		Long: `Give one person access to a personal memory you own, as reader or writer. Only
you, the owner, may share it, change a share or remove one; the person can
leave a share themselves (share rm without --grantee). They find the memory
with memory list --shared-with-me.

` + accessHelp,
		Example: `  hadron memory share create hrn:mem:jane:notes --grantee @sam --role reader
  hadron memory share list hrn:mem:jane:notes
  hadron memory share rm hrn:mem:jane:notes --grantee @sam --yes`,
	}
	cmd.AddCommand(newCmdShareLs(f))
	cmd.AddCommand(newCmdShareCreate(f))
	cmd.AddCommand(newCmdShareSetRole(f))
	cmd.AddCommand(newCmdShareRm(f))
	return cmd
}

func newCmdShareLs(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:     "list <memoryRef>",
		Aliases: []string{"ls"},
		Short:   "List who a memory is shared with",
		Long: `List the people a personal memory is shared with: their user id, name,
email and role. These are shares of this memory, given by its owner. To see
the memories other people have shared with you, use memory list
--shared-with-me. Only the memory's owner can list its shares; anyone else gets
exit 8, not an empty list.`,
		Example: `  hadron memory share list hrn:mem:jane:notes
  hadron memory share list hrn:mem:jane:notes --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			memID, err := resolveMemoryID(cmd, client, args[0])
			if err != nil {
				return err
			}
			resp, err := gen.MemoryShares(cmd.Context(), client, memID)
			if err != nil {
				return api.MapError(err)
			}
			if resp.Memory == nil {
				return exitcode.Newf(exitcode.NotFound, "memory not found (the memory ref given is not shown)")
			}
			// shares is [] for everyone but the owner, so an empty list is only
			// real when the server says the caller may see it (cli#3565).
			if !resp.Memory.CanSeeShares {
				return exitcode.Newf(exitcode.Forbidden, "memory share list: only this memory's owner can see who it is shared with (exit 8)")
			}
			shares := make([]shareDTO, 0, len(resp.Memory.Shares))
			for _, s := range resp.Memory.Shares {
				if s == nil || s.Grantee == nil {
					continue
				}
				shares = append(shares, shareDTO{Role: string(s.Role), Grantee: userFromMemFields(s.Grantee.MemUserFields)})
			}
			return output.Write(f.IOStreams, f.JSON, shares, func(w io.Writer) error {
				t := output.NewTable(w, "GRANTEE ID", "NAME", "EMAIL", "ROLE")
				for _, s := range shares {
					t.Row(output.SafeCell(s.Grantee.ID), output.SafeCell(accessDash(s.Grantee.Name)), output.SafeCell(accessDash(s.Grantee.Email)), output.SafeCell(s.Role))
				}
				return t.Flush()
			})
		},
	}
}

func newCmdShareCreate(f *cmdutil.Factory) *cobra.Command {
	var grantee, role string
	cmd := &cobra.Command{
		Use:   "create <memoryRef> --grantee <user> --role <writer|reader>",
		Short: "Share a personal memory with one person, or change their role",
		Long: `Give one person access to a personal memory you own, as reader or writer.
If it is already shared with them, their role changes to the one you give. They
then find it with memory list --shared-with-me.

--grantee takes a user id, email, handle or hrn:user:<handle> URN. It names a
person just like --user on memory member; the flag is named for the person the
share is granted to.`,
		Example: `  hadron memory share create hrn:mem:jane:notes --grantee usr_789 --role reader
  hadron memory share create hrn:mem:jane:notes --grantee jane@acme.com --role writer
  hadron memory share create hrn:mem:jane:notes --grantee @jane --role reader`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := parseShareRole(role)
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			memID, err := resolveMemoryID(cmd, client, args[0])
			if err != nil {
				return err
			}
			granteeID, err := cmdutil.ResolveUserID(cmd, client, grantee)
			if err != nil {
				return err
			}
			resp, err := gen.CreateMemoryShare(cmd.Context(), client, memID, granteeID, r)
			if err != nil {
				return api.MapError(err)
			}
			if resp.CreateMemoryShare == nil || resp.CreateMemoryShare.MemoryShare == nil {
				return exitcode.Newf(exitcode.Error, "server returned no share")
			}
			s := resp.CreateMemoryShare.MemoryShare
			return emitShare(f, "✓ shared with", shareDTO{Role: string(s.Role), Grantee: userFromMemFields(s.Grantee.MemUserFields)})
		},
	}
	cmd.Flags().StringVar(&grantee, "grantee", "", "user to share with (ID, email, handle, or hrn:user:<handle>) (required)")
	cmd.Flags().StringVar(&role, "role", "", "role: writer or reader (required)")
	_ = cmd.MarkFlagRequired("grantee")
	_ = cmd.MarkFlagRequired("role")
	return cmd
}

func newCmdShareSetRole(f *cmdutil.Factory) *cobra.Command {
	var grantee, role string
	cmd := &cobra.Command{
		Use:     "set-role <memoryRef> --grantee <user> --role <writer|reader>",
		Short:   "Change a share's role",
		Example: `  hadron memory share set-role hrn:mem:jane:notes --grantee usr_789 --role writer`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := parseShareRole(role)
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			memID, err := resolveMemoryID(cmd, client, args[0])
			if err != nil {
				return err
			}
			granteeID, err := cmdutil.ResolveUserID(cmd, client, grantee)
			if err != nil {
				return err
			}
			resp, err := gen.UpdateMemoryShareRole(cmd.Context(), client, memID, granteeID, r)
			if err != nil {
				return api.MapError(err)
			}
			if resp.UpdateMemoryShareRole == nil || resp.UpdateMemoryShareRole.MemoryShare == nil {
				return exitcode.Newf(exitcode.Error, "server returned no share")
			}
			s := resp.UpdateMemoryShareRole.MemoryShare
			return emitShare(f, "✓ set", shareDTO{Role: string(s.Role), Grantee: userFromMemFields(s.Grantee.MemUserFields)})
		},
	}
	cmd.Flags().StringVar(&grantee, "grantee", "", "grantee user (ID, email, handle, or hrn:user:<handle>) (required)")
	cmd.Flags().StringVar(&role, "role", "", "new role: writer or reader (required)")
	_ = cmd.MarkFlagRequired("grantee")
	_ = cmd.MarkFlagRequired("role")
	return cmd
}

func newCmdShareRm(f *cmdutil.Factory) *cobra.Command {
	var grantee string
	var yes bool
	cmd := &cobra.Command{
		Use:     "rm <memoryRef> [--grantee <user>]",
		Aliases: []string{"revoke", "delete"},
		Short:   "Remove a share on a memory (yours, or a grantee's if you own it)",
		Long: `Remove a MemoryShare.

With --grantee, the memory's owner removes that user's share. Without it, you
remove YOUR OWN share of a memory someone shared with you (leave) — that path
needs no ownership, only that the share is yours.`,
		Example: `  hadron memory share rm hrn:mem:jane:notes --grantee usr_789 --yes
  hadron memory share rm hrn:mem:sam:notes --yes   # leave a memory shared with you`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			// deleteMemoryShare takes a memoryRef (id OR URN), so hand it the
			// canonical ref rather than pre-resolving through memory(ref:):
			// that lookup can't see a SOFT-DELETED memory, and leaving one is
			// a case the server explicitly supports (hadron-server#785) —
			// resolving first would fail the command before the mutation ran.
			memRef := cmdutil.CanonicalMemoryRef(args[0])
			// Resolve (and validate) the grantee ref before prompting, so a
			// typo fails fast rather than after the confirmation. No --grantee
			// means "mine": leave granteeID nil and the server keys the delete
			// on the caller.
			var granteeID *string
			target := "your share"
			if grantee != "" {
				id, err := cmdutil.ResolveUserID(cmd, client, grantee)
				if err != nil {
					return err
				}
				granteeID = &id
				target = "share for " + grantee
			}
			if err := cmdutil.ConfirmDeletion(f.IOStreams, yes, target+" on memory "+args[0]); err != nil {
				return err
			}
			if _, err := gen.DeleteMemoryShare(cmd.Context(), client, memRef, granteeID); err != nil {
				return api.MapError(err)
			}
			// "removed" matches the sibling rm commands (member rm, subscription
			// rm), but the retained `revoke` alias keeps emitting its published
			// "revoked" so scripts that branch on the JSON status don't break on
			// what is only a rename.
			status := "removed"
			verb := "removed"
			if cmd.CalledAs() == "revoke" {
				status, verb = "revoked", "revoked"
			}
			dto := map[string]string{"memory": args[0], "grantee": grantee, "status": status}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "✓ %s %s on memory %s\n", verb, target, args[0])
				return err
			})
		},
	}
	cmd.Flags().StringVar(&grantee, "grantee", "", "grantee user (ID, email, handle, or hrn:user:<handle>); omit to remove your own share")
	cmd.Flags().BoolVar(&yes, "yes", false, "skip the confirmation prompt")
	return cmd
}
