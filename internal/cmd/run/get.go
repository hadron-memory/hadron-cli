package run

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

func newCmdGet(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "Show a run in full (status, budgets, policy, failure)",
		Long: `Show one run in full — status, trigger, budgets, policy, and the failure
payload when present. This is "what ran last night, why, and what it cost".

A failed run also shows the server's plain reason (kind, what happened, who can
fix it, next step) under the status line. Cost is exact dollars from the run's
usage; "unknown" means the server has no figure (an older run, or one still in
flight), not zero. When a cost correction touched the run's usage, the
corrected cost shows beside the original, which never changes. Initial budgets
show next to the remaining ones when recorded.`,
		Example: `  hadron run get run_123 --json`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			ctx, shape := api.WithGraphQLErrorShape(cmd.Context())
			resp, err := gen.AppRun(ctx, client, args[0])
			if err != nil {
				return api.MapAppRunFieldsError(err, shape)
			}
			if resp.AppRun == nil {
				return exitcode.Newf(exitcode.NotFound, "run not found (the id given is not shown)")
			}
			dto := dtoFromFields(resp.AppRun.AppRunFields)
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				return writeRunDetail(w, dto)
			})
		},
	}
}
