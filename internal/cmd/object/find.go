package object

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// findDTO is the stable --json envelope for a collection query. Objects is always
// non-nil so an empty result renders [], not null.
type findDTO struct {
	Objects          []json.RawMessage `json:"objects"`
	Total            *int              `json:"total"`
	Degraded         string            `json:"degraded,omitempty"`
	EncryptedLeftOut []string          `json:"encryptedLeftOut,omitempty"`
}

// errMissingFindObjects is the answer to a successful response whose findObjects payload is missing (not a valid search with zero matches), which breaks the
// schema's ObjectList! contract (cli#3548). It is fixed text, so nothing the server sent is echoed, and it is
// never shown as an empty collection.
var errMissingFindObjects = exitcode.Newf(exitcode.Error, "object find: server returned an invalid empty result")

func newCmdFind(f *cmdutil.Factory) *cobra.Command {
	var (
		memory     string
		objectType string
		match      string
		where      string
		sort       string
		limit      int
		offset     int
	)
	cmd := &cobra.Command{
		Use:     "find -m <memory> --type <type>",
		Aliases: []string{"list", "ls"},
		Short:   "Query a collection",
		Long: `List the records of one collection in a memory, then a count line
("2 shown, 2 total"). With no filter, every record of the type matches.

--match keeps records whose fields equal the given values: a JSON object
{"field": value, ...}; all must match.
--where takes a full condition (greater than, less than, in, exists, and/or/not)
in the JSON grammar of search --where; the second example keeps records with
fundingUsd over 10,000,000. --where and --match can be combined (both must hold).
--sort orders by one field: {"<field>": "asc"} or {"<field>": "desc"}.

At most 20 records are returned per page unless --limit says otherwise (at
most 200). "shown" counts this page only. To page, add each page's "shown" to
--offset and run again; stop when --offset plus "shown" reaches "total", or
when a page shows 0.

When the server reports a degraded result, text adds a note on stderr after
this count; --json instead includes non-empty degraded and encryptedLeftOut
fields. Older servers without these fields return the prior output.`,
		Example: `  hadron object find -m hrn:mem:acme.com:market --type competitor --match '{"stage":"series-a"}'
  hadron object find -m hrn:mem:acme.com:market --type competitor \
    --where '{"path":["fundingUsd"],"as":"number","gt":10000000}' \
    --sort '{"fundingUsd":"desc"}' --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if objectType == "" {
				return exitcode.Newf(exitcode.Usage, "--type is required")
			}
			if limit < 0 || offset < 0 {
				return exitcode.Newf(exitcode.Usage, "--limit and --offset must be non-negative")
			}
			matchArg, err := resolveJSON("--match", match, "")
			if err != nil {
				return err
			}
			whereArg, err := resolveJSON("--where", where, "")
			if err != nil {
				return err
			}
			sortArg, err := resolveJSON("--sort", sort, "")
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			var limitArg, offsetArg *int
			if limit > 0 {
				limitArg = &limit
			}
			if offset > 0 {
				offsetArg = &offset
			}
			memoryRef := cmdutil.CanonicalMemoryRef(memory)
			resp, err := gen.FindObjectsWithNotice(cmd.Context(), client, memoryRef, objectType, matchArg, whereArg, sortArg, limitArg, offsetArg)
			dto := findDTO{Objects: []json.RawMessage{}}
			if api.IsFrameworkValidationOnlyFor(err, "degraded", "encryptedLeftOut") {
				legacy, legacyErr := gen.FindObjects(cmd.Context(), client, memoryRef, objectType, matchArg, whereArg, sortArg, limitArg, offsetArg)
				if legacyErr != nil {
					return api.MapError(legacyErr)
				}
				if legacy == nil || legacy.FindObjects == nil {
					return errMissingFindObjects
				}
				dto.Objects = append(dto.Objects, legacy.FindObjects.Objects...)
				dto.Total = legacy.FindObjects.Total
			} else if err != nil {
				return api.MapError(err)
			} else {
				if resp == nil || resp.FindObjects == nil {
					return errMissingFindObjects
				}
				dto.Objects = append(dto.Objects, resp.FindObjects.Objects...)
				dto.Total = resp.FindObjects.Total
				if resp.FindObjects.Degraded != nil {
					dto.Degraded = *resp.FindObjects.Degraded
				}
				dto.EncryptedLeftOut = resp.FindObjects.EncryptedLeftOut
			}

			err = output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				for _, o := range dto.Objects {
					if _, werr := fmt.Fprintln(w, string(o)); werr != nil {
						return werr
					}
				}
				total := "?"
				if dto.Total != nil {
					total = fmt.Sprint(*dto.Total)
				}
				_, werr := fmt.Fprintf(w, "\n%d shown, %s total\n", len(dto.Objects), total)
				return werr
			})
			if err != nil || f.JSON || (dto.Degraded == "" && len(dto.EncryptedLeftOut) == 0) {
				return err
			}
			note := "note: object find degraded"
			if dto.Degraded != "" {
				note += ": " + output.SafeCell(dto.Degraded)
			}
			if len(dto.EncryptedLeftOut) > 0 {
				left := make([]string, len(dto.EncryptedLeftOut))
				for i, urn := range dto.EncryptedLeftOut {
					left[i] = output.SafeCell(urn)
				}
				note += " (left out: " + strings.Join(left, ", ") + ")"
			}
			_, err = fmt.Fprintln(f.IOStreams.ErrOut, note)
			return err
		},
	}
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "memory ID or fully-qualified URN (required)")
	cmd.Flags().StringVar(&objectType, "type", "", "collection / object type (required)")
	cmd.Flags().StringVar(&match, "match", "", "equality shorthand: JSON object { field: value } ANDed into eq predicates")
	cmd.Flags().StringVar(&where, "where", "", "full structured predicate as JSON (same grammar as 'search --where')")
	cmd.Flags().StringVar(&sort, "sort", "", `single-field sort: {"<field>":"asc"|"desc"}`)
	cmd.Flags().IntVar(&limit, "limit", 0, "maximum number of records (default 20, at most 200)")
	cmd.Flags().IntVar(&offset, "offset", 0, "skip this many records (for the next page)")
	_ = cmd.MarkFlagRequired("memory")
	return cmd
}
