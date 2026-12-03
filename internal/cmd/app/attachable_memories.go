package app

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

// attachableMaxLimit is the server's cap (cor:api:120:02), passed through
// rather than invented: a larger --limit is refused here only to give a clean
// usage error; the server stays the judge of the paging.
const (
	attachableDefaultLimit = 20
	attachableMaxLimit     = api.PageLimit
)

// attachableMemoryDTO is one row of `app attachable-memories --json`.
type attachableMemoryDTO struct {
	ID    string `json:"id"`
	URN   string `json:"urn"`
	Name  string `json:"name"`
	Class string `json:"class"`
}

type attachableMemoriesDTO struct {
	Items []attachableMemoryDTO `json:"items"`
	Total int                   `json:"total"`
}

func newCmdAttachableMemories(f *cmdutil.Factory) *cobra.Command {
	var limit, offset int
	var query string
	var all bool
	cmd := &cobra.Command{
		Use:   "attachable-memories [<app-ref>] [--query TEXT] [--limit N] [--offset N] [--all]",
		Short: "List the memories you could attach to an App",
		Long: fmt.Sprintf(`List the memories that may be attached to an App: the candidates for
"hadron memory attach <memory> --app <app>", one page at a time. This only lists; it creates no
attachment.

"Attachable" is not "readable by the App": an attachment gives the App no read of
the memory. An App reads another memory only through a signed memory.read grant.

The candidates are the memories you read in your own right, except deleted ones,
system and app memories, and any memory already linked to the App (an inactive
link counts), so a memory with an attachment is never offered here.

--query TEXT keeps the memories whose name or URN contains the text, ignoring case;
omitted or blank applies no filter. Rows are ordered by name, then ID. --limit
0..%d (default %d) is the page size, and --offset N skips rows. --limit 0 returns
only the total. --all pages to the end of the list and prints every row (the walk
reads one page after another, so an attachment made meanwhile can shift rows); it
cannot be combined with --offset or --limit. Without --all, when more rows exist, stderr
says how to fetch the next page. --json prints {items, total}.

Give the App as the argument (ID or URN); leave it out to use --app or the App set
with "hadron app set-active". It lists for the same callers "memory attach" admits: a member of
the App, or the owner of a user-owned App with no membership row. An older server
refuses that owner with FORBIDDEN (exit 8). An unknown App, a deleted one and one
you are neither a member of nor (for a user-owned App) the owner of are refused
alike by the server (FORBIDDEN, exit 8); an uninstalled App answers APP_UNINSTALLED. The server's own text is shown.`, attachableMaxLimit, attachableDefaultLimit),
		Example: `  hadron app attachable-memories hrn:app:acme.com:eng-team
  hadron app attachable-memories hrn:app:acme.com:eng-team --query notes --json
  hadron app attachable-memories hrn:app:acme.com:eng-team --limit 0
  hadron app attachable-memories hrn:app:acme.com:eng-team --all`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 0 || limit > attachableMaxLimit {
				return exitcode.Newf(exitcode.Usage, "--limit must be between 0 and %d", attachableMaxLimit)
			}
			if offset < 0 {
				return exitcode.Newf(exitcode.Usage, "--offset must be non-negative")
			}
			if all && (cmd.Flags().Changed("offset") || cmd.Flags().Changed("limit")) {
				return exitcode.Newf(exitcode.Usage, "--all pages through the whole list: it cannot be combined with --offset or --limit")
			}
			appRef := ""
			if len(args) == 1 {
				var err error
				if appRef, err = cmdutil.CanonicalAppRef("<app-ref>", args[0]); err != nil {
					return err
				}
			} else {
				ambient, err := f.App()
				if err != nil {
					return err
				}
				appRef = ambient
			}
			if appRef == "" {
				return exitcode.Newf(exitcode.Usage,
					"no App — pass one as the argument, use --app <ref>, or set a default with `hadron app set-active`")
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			var queryArg *string
			if cmd.Flags().Changed("query") {
				queryArg = &query
			}
			fetch := func(pageLimit, pageOffset int) ([]attachableMemoryDTO, int, error) {
				var offsetArg *int
				if pageOffset > 0 {
					offsetArg = &pageOffset
				}
				resp, err := gen.AttachableMemories(cmd.Context(), client, appRef, &pageLimit, offsetArg, queryArg)
				if err != nil {
					return nil, 0, api.MapError(err)
				}
				if resp == nil || resp.AttachableMemories == nil || resp.AttachableMemories.Items == nil {
					return nil, 0, exitcode.Newf(exitcode.Error, "the server answered without an attachableMemories page; nothing is shown")
				}
				rows := make([]attachableMemoryDTO, 0, len(resp.AttachableMemories.Items))
				for i, it := range resp.AttachableMemories.Items {
					if it == nil {
						return nil, 0, exitcode.Newf(exitcode.Error, "the server returned a null row %d in the attachableMemories page; nothing is shown", pageOffset+i+1)
					}
					rows = append(rows, attachableMemoryDTO{ID: it.Id, URN: it.Urn, Name: it.Name, Class: string(it.Class)})
				}
				return rows, resp.AttachableMemories.Total, nil
			}

			page := attachableMemoriesDTO{Items: []attachableMemoryDTO{}}
			if all {
				// api.CollectAll walks offsets to the end at the server's cap (no drop,
				// no duplicate on a list that does not change during the walk).
				var lastTotal int
				rows, err := api.CollectAll(func(pageLimit, pageOffset int) ([]attachableMemoryDTO, int, error) {
					r, total, err := fetch(pageLimit, pageOffset)
					lastTotal = total
					return r, total, err
				})
				if err != nil {
					return err
				}
				page.Items, page.Total = rows, lastTotal
			} else {
				rows, total, err := fetch(limit, offset)
				if err != nil {
					return err
				}
				page.Items, page.Total = rows, total
				if next := offset + len(rows); len(rows) > 0 && next < total {
					// Repeat the same command (App, --query) with the new window.
					fmt.Fprintf(f.IOStreams.ErrOut, "showing %d of %d; next page: repeat this command with --offset %d --limit %d\n", len(rows), total, next, limit)
				}
			}
			return output.Write(f.IOStreams, f.JSON, page, func(w io.Writer) error {
				if len(page.Items) == 0 {
					if page.Total > 0 && !all && limit > 0 {
						_, err := fmt.Fprintf(w, "no rows at this offset (%d attachable memories in total)\n", page.Total)
						return err
					}
					_, err := fmt.Fprintf(w, "%d attachable memories\n", page.Total)
					return err
				}
				table := output.NewTable(w, "MEMORY", "NAME", "CLASS")
				for _, m := range page.Items {
					table.Row(output.SafeCell(m.URN), output.SafeCell(m.Name), output.SafeCell(m.Class))
				}
				return table.Flush()
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", attachableDefaultLimit, fmt.Sprintf("page size, 0..%d (0 returns only the total)", attachableMaxLimit))
	cmd.Flags().IntVar(&offset, "offset", 0, "rows to skip")
	cmd.Flags().StringVar(&query, "query", "", "keep memories whose name or URN contains this text (case-insensitive)")
	cmd.Flags().BoolVar(&all, "all", false, "page to the end and print every attachable memory")
	return cmd
}
