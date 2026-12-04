package node

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

type listInheritedFromDTO struct {
	AgentID  string `json:"agentId"`
	AgentURN string `json:"agentUrn"`
}

// nodeListDTO is the `node list` row: the shared nodeDTO plus the two JSONB
// columns, which arrive only when --with-properties / --with-data asked for
// them (#602).
//
// A SEPARATE type rather than two more fields on nodeDTO, for two reasons.
// nodeDetailDTO already declares `data` and `properties` at depth 0, so adding
// them to the embedded nodeDTO would shadow rather than extend — two same-named
// fields at different depths, where a reader cannot see which one is live
// (`Seq` is already shadowed that way, and once is enough). And an unset column
// keeps the listing's payload BYTE-IDENTICAL for every existing caller that
// does not pass a projection flag, which is what makes this additive against
// the --json contract.
//
// NON-POINTER json.RawMessage, and that is the load-bearing choice. The key
// must distinguish three states, and a *json.RawMessage collapses two of them:
//
//	not requested      -> key ABSENT   (nil, len 0 — omitempty drops it)
//	requested, a value -> key = value
//	requested, null    -> key = null   (the 4-byte literal, len 4 — survives)
//
// A pointer cannot express the third, because encoding/json sets a *RawMessage
// to nil for a JSON `null` — MEASURED, not assumed. The column would then vanish
// from the payload exactly as an unrequested one does, so a caller who asked for
// `data` and got no `data` key could not tell "this node has none" from "you did
// not ask" — which is #602's own defect, reintroduced inside its fix. It is also
// the #306 lesson already written down on nodeDetailDTO.AbstractOriginHash:
// `jq` returns null for a key that is not there.
//
// Because the two are indistinguishable on the wire, the FLAG decides what is
// present here, never the returned value. See fill below.
type nodeListDTO struct {
	nodeDTO
	InheritedFrom  *listInheritedFromDTO  `json:"inheritedFrom,omitempty"`
	Properties     json.RawMessage        `json:"properties,omitempty"`
	Data           json.RawMessage        `json:"data,omitempty"`
	CommentSummary *listCommentSummaryDTO `json:"commentSummary,omitempty"`
	oldestAge      string
}

// lsPageSize bounds one page of the exhaustive browse scan. The server caps an
// unspecified limit at its default page and drops the rest (#23), so any
// "whole-collection" listing — here, --seq-gt / --sort-seq, which filter and
// sort client-side — must page explicitly to exhaustion (#319).
const lsPageSize = 500

// CommentListNow is the age clock; sampled once for an opted-in listing.
var CommentListNow = time.Now

// paginateAllNodes runs a browse fetch to exhaustion, returning every node in
// scope. The fetch is injected so the loop is unit-testable without a server.
// It stops only on an empty page or a reached total, advancing by the rows
// actually received, so a server that serves fewer rows than lsPageSize per
// page can neither end the scan early nor skip rows (cli#967).
func paginateAllNodes(fetch func(limit, offset int) ([]*api.ListNode, *int, error)) ([]*api.ListNode, error) {
	return api.CollectPages(lsPageSize, fetch)
}

func newCmdLs(f *cmdutil.Factory) *cobra.Command {
	var (
		memory                string
		install               string
		prefix                string
		childrenOf            string
		nodeType              string
		nodeTypes             []string
		locs                  []string
		objectType            string
		runnable              bool
		hasUnresolvedComments bool
		tags                  []string
		search                string
		where                 string
		sortProp              string
		limit                 int
		offset                int
		sortSeq               string
		seqGt                 int
		withProperties        bool
		withData              bool
		lf                    nodeListFilters
	)
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List nodes",
		Long: `List the nodes of a memory, one row each: loc, name, type, seq and whether it
is runnable. Use node get to read a node's content.

Inherited system-memory nodes keep the base's canonical URN and name the base
Agent. A mixed/inherited table adds URN and INHERITED FROM columns; projected
--with-data/--with-properties blocks add those metadata lines. An own-only table
keeps its existing layout. JSON carries the server's urn and, for inherited
rows, inheritedFrom {agentId,agentUrn}. Do not build a child-memory URN from an
inherited loc. A base address grants no extra access: reading/editing the base
still needs its permissions; writing at that loc through the child creates a
child-owned override, as before. No memory-id guessing or extra node reads.

  hadron node list -m hrn:mem:acme.com:kb
  hadron node list -m hrn:mem:acme.com:kb --prefix findings:

-m takes a memory id or URN (hrn:mem:<root>:<slug>); without it the list
covers every memory you can read. --prefix keeps nodes whose loc starts with
the text (findings: is one branch). --children-of <loc> lists
direct children only: the nodes exactly one level below that loc, grandchildren
excluded (--children-of "" lists the top-level nodes). It is judged on loc text alone,
so a child whose parent has no node of its own is still listed, and it
combines with --prefix and the other filters (all must match). --type, --tag, --runnable and --search
(words in the name or description) narrow it further.

--locs keeps the nodes whose loc is exactly one of the given locs: never a
prefix or a child, any one of the list, and combined with every other filter
(all must match). The server refuses an empty list, more than 200 entries and a
malformed loc. One loc can match one node in each memory in scope, so up to
200 locs can match more rows than one page: --limit still applies, and with it
one call may not return every match. Without --limit or --offset every page is
read.

Without --limit or --offset you get every matching node. --limit and --offset
fetch one page instead.

Some nodes, such as chat messages, carry a seq: a number that counts up as
they are added (ordinary notes have none, so the column is empty). --sort-seq
asc|desc sorts by it, and --seq-gt N keeps nodes whose seq is above N (for
example, messages newer than the last one you read). With either flag the
whole memory is read first and filtered; only --sort-seq sorts (without it the
server's order is kept), and --limit then means "the first N" of that list.

Records: --object-type keeps one collection (for example competitor). --where
filters on a record's fields with a JSON condition, in the same form as
search --where: a path plus one test (eq, ne, in, lt, lte, gt, gte, between,
exists, contains), combined with and/or/not. It reads the "properties" fields
unless the condition says "field":"data", so a condition on the data object
must say so or it usually finds nothing. --sort-property orders by one field,
with the same "field" rule. --with-properties / --with-data add those fields
to each row (the table becomes one block per node).

More filters: --created-by <user id> keeps one author's nodes; --role keeps a
role family (spec matches spec and spec.*, never special); --updated-after and
--updated-before take RFC 3339 times (2026-10-01T00:00:00Z); --include-deleted
adds soft-deleted nodes; --memory-class (repeatable: app, group, knowledge,
personal, private, system) keeps those classes of memory. System memories are
left out unless you name one with -m or pass --memory-class system.

Node types: a search leaves out system and chat-message nodes unless you ask
for them, so listing the children of a system folder can print nothing.
--types names other types (--types system,info, repeatable or comma-separated);
--all-types includes every type. It changes only this node-type filter. The
server rejects --all-types combined with --type or --types, and the CLI sends
the combination unchanged. Omit both and the request is unchanged. memory loc-segments differs: it shows
every node type by default.

Unresolved feedback: --has-unresolved-comments keeps nodes with a live open
thread; =false keeps nodes with none. Omit it for the existing listing. The
filter runs on the server before each page, including search, install and seq
modes; the CLI does not scan threads. With either boolean, OPEN THREADS and
OLDEST follow the normal columns (or the metadata in projected blocks, before
data/properties). OLDEST is the oldest open root's age, floored to minutes,
hours or days; under one minute or a future timestamp is <1m, and no open
thread is -. --json adds commentSummary {openThreads, oldestOpenThreadAt},
keeping the server's timestamp string, not the displayed age. Without the
flag neither the query nor the output gains that summary. A malformed summary
fails the whole command (exit 1, no partial rows); an older provider refusing
the field is schema skew (exit 2), with no unfiltered retry. Needs a server
released after 2026-11-05.

Groom boot prompts with --has-unresolved-comments --memory-class system
--role boot-prompt; role tasks with --has-unresolved-comments --memory-class
system --runnable; processes with --has-unresolved-comments -m <team system
memory> --prefix processes:. System memories are excluded by default unless
-m names one or --memory-class system is given. Resolve a thread after applying
or rejecting the feedback, rather than deleting it, so grooming history stays.

Details:

` + installReadDetails() + ``,
		Example: `  hadron node list --memory hrn:mem:hadronmemory.com:dev
  hadron node list -m hrn:mem:hadronmemory.com:dev --prefix findings: --json
  hadron node list -m hrn:mem:hadronmemory.com:dev --children-of findings
  hadron node list -m hrn:mem:hadronmemory.com:dev --children-of ""
  hadron node list -m hrn:mem:hadronmemory.com:dev --locs preflight,instructions
  hadron node list -m hrn:mem:hadronmemory.com:dev --seq-gt 42 --sort-seq asc
  hadron node list -m hrn:mem:acme.com:kb --object-type insight --where '{"path":["source"],"eq":"substack"}'
  hadron node list -m hrn:mem:acme.com:team --where '{"field":"data","path":["authorName"],"exists":true}' --with-data
  # groom unresolved feedback on system boot prompts
  hadron node list --has-unresolved-comments --memory-class system --role boot-prompt

  hadron node list -m hrn:mem:acme.com:kb --sort-property '{"path":["rank"],"as":"number","direction":"desc"}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := installTarget(cmd, install, nil)
			if err != nil {
				return err
			}
			whereArg, err := cmdutil.ParseNodeWhere(where)
			if err != nil {
				return err
			}
			sortPropArg, err := cmdutil.ParseNodePropertySort(sortProp)
			if err != nil {
				return err
			}
			if err := lf.validate(cmd); err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}

			if target != nil {
				memory, err = cmdutil.InstallMemoryRef(cmd.Context(), client, target)
				if err != nil {
					return err
				}
			}

			var searchArg *string
			var limitArg, offsetArg *int
			// Build the structured findNodes filter. Tri-state --runnable:
			// --runnable filters to runnable nodes, --runnable=false to nodes
			// explicitly marked non-runnable; omitting it (the common case)
			// constrains nothing. The server reads NULL isRunnable as neither,
			// so --runnable=false excludes the many NULL nodes too.
			var filter gen.NodeFilter
			var filterSet bool
			if cmd.Flags().Changed("runnable") {
				filter.IsRunnable = &runnable
				filterSet = true
			}
			withCommentSummary := cmd.Flags().Changed("has-unresolved-comments")
			if withCommentSummary {
				filter.HasOpenThreads = &hasUnresolvedComments
				filterSet = true
			}
			if memory != "" {
				filter.MemoryRefs = []string{memory}
				filterSet = true
			}
			if prefix != "" {
				filter.LocPrefix = &prefix
				filterSet = true
			}
			// "" is a value (the top level), so presence comes from Changed, not
			// from the string: a nil pointer is omitted on the wire, &"" is sent.
			if cmd.Flags().Changed("children-of") {
				filter.ChildrenOf = &childrenOf
				filterSet = true
			}
			if nodeType != "" {
				filter.NodeType = &nodeType
				filterSet = true
			}
			if cmd.Flags().Changed("types") {
				filter.NodeTypes = &nodeTypes
				filterSet = true
			}
			// Presence from Changed, as --types: --locs "" must arrive as []
			// (the server refuses it); an absent or null key lists everything.
			if cmd.Flags().Changed("locs") {
				filter.Locs = &locs
				filterSet = true
			}
			if objectType != "" {
				filter.ObjectType = &objectType
				filterSet = true
			}
			if len(tags) > 0 {
				filter.Tags = tags
				filterSet = true
			}
			if whereArg != nil {
				filter.Where = whereArg
				filterSet = true
			}
			if lf.apply(&filter) {
				filterSet = true
			}
			// Pass nil (not an empty &{}) when nothing is constrained, so a bare
			// `node list` sends no filter object at all — mirroring newNodeFilter
			// in the spec package.
			var filterArg *gen.NodeFilter
			if filterSet {
				filterArg = &filter
			}
			// A --search term ranks (keyword mode); without it the list is a
			// deterministic loc-ordered browse.
			var mode *gen.FindNodesMode
			var sortArg *gen.NodeSort
			if search != "" {
				searchArg = &search
				m := gen.FindNodesModeKeyword
				mode = &m
			} else {
				s := gen.NodeSortLoc
				sortArg = &s
			}
			if limit > 0 {
				limitArg = &limit
			}
			if offset > 0 {
				offsetArg = &offset
			}

			// --seq-gt / --sort-seq post-process client-side, so they must see the
			// WHOLE collection — not the server's default first page, which
			// silently hid the newest nodes once a collection exceeded one page
			// (#319: --seq-gt read empty as "no new messages"). Whenever either is
			// set — browse OR a ranked --search (there, --search is the filter and
			// seq the sort, so its later high-seq matches must be paged in too) —
			// page to exhaustion and apply --limit/--offset client-side, after the
			// seq filter/sort.
			seqMode := seqGt > 0 || sortSeq != ""

			// With neither --limit nor --offset the user asked for the list, not
			// for "whatever one server page holds" (cli#967): drain it. An
			// explicit --limit/--offset stays one deliberate page.
			drain := seqMode || (!cmd.Flags().Changed("limit") && !cmd.Flags().Changed("offset"))

			fetchPage := api.FindNodesProjected
			if withCommentSummary {
				fetchPage = api.FindNodesCommentSummaryProjected
			}
			var rawNodes []*api.ListNode
			if drain {
				rawNodes, err = paginateAllNodes(func(lim, off int) ([]*api.ListNode, *int, error) {
					l, o := lim, off
					page, err := fetchPage(cmd.Context(), client, searchArg, mode, filterArg, sortArg, sortPropArg, &l, &o, withProperties, withData)
					if err != nil {
						return nil, nil, err
					}
					return page.Nodes, page.Total, nil
				})
			} else {
				var page *api.FindNodesPage
				page, err = fetchPage(cmd.Context(), client, searchArg, mode, filterArg, sortArg, sortPropArg, limitArg, offsetArg, withProperties, withData)
				if err == nil {
					rawNodes = page.Nodes
				}
			}
			if err != nil {
				return api.MapError(err)
			}

			// How many rows the PREDICATE matched — what #603's note actually
			// asks, and not the same as how many rows get displayed.
			//
			// The server will not answer it: `findNodes.total` is nullable and
			// this one leaves it NULL even when rows match — measured live, on
			// both the browse and the ranked path, after a first attempt built
			// the note on it and went silently dead. So the row count is all
			// there is, and it answers the question only when nothing narrowed
			// the result AFTER the predicate ran:
			//
			//	seq mode  — we page to exhaustion under our own offsets, so
			//	            rawNodes is the whole match set; --seq-gt and
			//	            --limit/--offset are applied below, client-side.
			//	            Trustworthy always.
			//	otherwise — the server applied --offset, so an empty page past
			//	            the last row says nothing about the predicate
			//	            (@codex, PR #604). Trustworthy only at offset 0.
			//
			// --limit never empties a non-empty match, so it does not disturb
			// either arm: zero rows under a limit really is zero matches.
			var matched *int
			if seqMode || offset == 0 {
				n := len(rawNodes)
				matched = &n
			}

			var now time.Time
			if withCommentSummary {
				now = CommentListNow()
			}
			nodes := make([]nodeListDTO, 0, len(rawNodes))
			for _, n := range rawNodes {
				row := nodeListDTO{nodeDTO: nodeDTO{
					ID:         n.Id,
					URN:        n.Urn,
					MemoryID:   n.MemoryId,
					Loc:        n.Loc,
					Name:       n.Name,
					NodeType:   n.NodeType,
					Tags:       n.Tags,
					Seq:        n.Seq,
					IsRunnable: boolVal(n.IsRunnable),
					Role:       n.Role,
					UpdatedAt:  n.UpdatedAt,
				}}
				if n.InheritedFrom != nil {
					if n.Urn == "" || n.InheritedFrom.AgentId == "" || n.InheritedFrom.AgentUrn == "" {
						return exitcode.Newf(exitcode.Error, "server returned incomplete inherited-node provenance")
					}
					row.InheritedFrom = &listInheritedFromDTO{AgentID: n.InheritedFrom.AgentId, AgentURN: n.InheritedFrom.AgentUrn}
				}
				// Keyed off the FLAG, not off whether the server sent a value:
				// an unselected column and a selected-but-null one both arrive
				// as a nil pointer, so the response cannot tell them apart and
				// only the flag knows which was asked for (#602).
				if withProperties {
					row.Properties = cmdutil.ProjectedColumn(n.Properties)
				}
				if withData {
					row.Data = cmdutil.ProjectedColumn(n.Data)
				}
				if withCommentSummary {
					summary, age, err := listCommentSummary(n, now)
					if err != nil {
						return err
					}
					row.CommentSummary = summary
					row.oldestAge = age
				}
				nodes = append(nodes, row)
			}

			// Filter by seq > N
			if seqGt > 0 {
				filtered := make([]nodeListDTO, 0, len(nodes))
				for i := range nodes {
					if nodes[i].Seq != nil && *nodes[i].Seq > seqGt {
						filtered = append(filtered, nodes[i])
					}
				}
				nodes = filtered
			}

			// Sort by seq
			switch sortSeq {
			case "asc":
				sort.Slice(nodes, func(i, j int) bool {
					seqI := nodes[i].Seq
					seqJ := nodes[j].Seq
					if seqI == nil && seqJ == nil {
						return false
					}
					if seqI == nil {
						return false
					}
					if seqJ == nil {
						return true
					}
					return *seqI < *seqJ
				})
			case "desc":
				sort.Slice(nodes, func(i, j int) bool {
					seqI := nodes[i].Seq
					seqJ := nodes[j].Seq
					if seqI == nil && seqJ == nil {
						return false
					}
					if seqI == nil {
						return true
					}
					if seqJ == nil {
						return false
					}
					return *seqI > *seqJ
				})
			}

			// In seq mode the server page was bypassed (we paged to exhaustion),
			// so --limit/--offset are applied here — over the seq-filtered, sorted
			// result, i.e. "the top N by seq" rather than an arbitrary first page.
			if seqMode {
				if offset > 0 {
					if offset >= len(nodes) {
						nodes = nodes[:0]
					} else {
						nodes = nodes[offset:]
					}
				}
				if limit > 0 && limit < len(nodes) {
					nodes = nodes[:limit]
				}
			}

			// The silent-zero note (#603). Printed in BOTH output modes, unlike
			// search's degraded note, which is text-only because --json already
			// carries degraded/reason in its envelope. This listing marshals a
			// bare array with nowhere to put a caveat, so suppressing the note
			// under --json would leave an agent holding exactly the unqualified
			// `0` the note exists to qualify. It goes to stderr, so the --json
			// contract on stdout is untouched.
			if note := cmdutil.WhereDefaultColumnNote(whereArg, matched); note != "" {
				fmt.Fprintf(f.IOStreams.ErrOut, "note: %s\n", note)
			}

			return output.Write(f.IOStreams, f.JSON, nodes, func(w io.Writer) error {
				// A projected listing cannot use the table: the JSON values are
				// arbitrarily long, and a column would have to truncate them —
				// which is the same defect as not showing them, in a costume
				// that looks like an answer.
				if withProperties || withData {
					return writeProjected(w, nodes)
				}
				showInheritance := false
				for _, n := range nodes {
					if n.InheritedFrom != nil {
						showInheritance = true
						break
					}
				}
				headers := []string{"LOC", "NAME", "TYPE", "SEQ", "RUN"}
				if showInheritance {
					headers = append(headers, "URN", "INHERITED FROM")
				}
				if withCommentSummary && len(nodes) > 0 {
					headers = append(headers, "OPEN THREADS", "OLDEST")
				}
				t := output.NewTable(w, headers...)
				for _, n := range nodes {
					seqStr := ""
					if n.Seq != nil {
						seqStr = fmt.Sprint(*n.Seq)
					}
					runStr := ""
					if n.IsRunnable {
						runStr = "✓"
					}
					cells := []string{output.SafeCell(n.Loc), output.SafeCell(n.Name), output.SafeCell(n.NodeType), seqStr, runStr}
					if showInheritance {
						base := ""
						if n.InheritedFrom != nil {
							base = n.InheritedFrom.AgentURN
						}
						cells = append(cells, output.SafeCell(n.URN), output.SafeCell(base))
					}
					if n.CommentSummary != nil {
						cells = append(cells, fmt.Sprint(n.CommentSummary.OpenThreads), n.oldestAge)
					}
					t.Row(cells...)
				}
				return t.Flush()
			})
		},
	}
	cmd.Flags().StringVar(&install, "install", "", installFlagHelp)
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "scope to a memory (ID or URN)")
	cmd.Flags().StringVar(&prefix, "prefix", "", "filter by node loc prefix")
	cmd.Flags().StringVar(&childrenOf, "children-of", "", "list only the direct children of this loc (grandchildren excluded); \"\" is the top level")
	cmd.Flags().StringVar(&nodeType, "type", "", "filter by node type")
	cmd.Flags().StringSliceVar(&nodeTypes, "types", nil, "filter by a union of node types (repeatable or comma-separated; exact values; server validates empty lists, --type conflicts, comment and the 20-entry cap)")
	cmd.Flags().StringSliceVar(&locs, "locs", nil, "only nodes at exactly one of the given locs (repeatable or comma-separated; the server validates the list and caps it at 200 entries)")
	cmd.Flags().StringVar(&objectType, "object-type", "", "filter by objectType collection facet (e.g. competitor)")
	cmd.Flags().BoolVar(&runnable, "runnable", false, "filter by runnable status (--runnable / --runnable=false); omit for all")
	cmd.Flags().Lookup("runnable").NoOptDefVal = "true"
	cmd.Flags().BoolVar(&hasUnresolvedComments, "has-unresolved-comments", false, "filter nodes with live unresolved threads (false: none); omit for unchanged listing")
	cmd.Flags().StringArrayVar(&tags, "tag", nil, "filter by tag (repeatable)")
	cmd.Flags().StringVar(&search, "search", "", "keyword filter on name/description")
	cmd.Flags().StringVar(&where, "where", "", cmdutil.WhereFlagUsage)
	cmd.Flags().StringVar(&sortProp, "sort-property", "", cmdutil.SortPropertyFlagUsage)
	cmd.Flags().IntVar(&limit, "limit", 0, "maximum number of nodes")
	cmd.Flags().IntVar(&offset, "offset", 0, "pagination offset")
	cmd.Flags().StringVar(&sortSeq, "sort-seq", "", "sort by seq: 'asc' or 'desc'")
	cmd.Flags().IntVar(&seqGt, "seq-gt", 0, "filter to nodes with seq > N")
	cmd.Flags().BoolVar(&withProperties, "with-properties", false, "include each node's properties JSONB in the output")
	cmd.Flags().BoolVar(&withData, "with-data", false, "include each node's data JSONB in the output")
	lf.register(cmd)
	return cmd
}

// writeProjected renders the per-node block used when --with-properties or
// --with-data is set: the loc/name/type header, then each requested JSON column
// indented beneath it, whole and untruncated.
//
// A column that was requested but is null on the node prints `null` rather than
// being skipped, for the same reason the JSON key stays present: an absent line
// reads as "not requested", and the reader has no way to tell that from "this
// node has none". The DTO has already encoded that distinction — a requested
// column is non-empty here even when its value is null — so this loop tests the
// field's length and never needs the flags.
func writeProjected(w io.Writer, nodes []nodeListDTO) error {
	for i, n := range nodes {
		if i > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		seqStr := ""
		if n.Seq != nil {
			seqStr = fmt.Sprintf("  seq %d", *n.Seq)
		}
		if _, err := fmt.Fprintf(w, "%s  %s  (%s)%s\n", n.Loc, n.Name, n.NodeType, seqStr); err != nil {
			return err
		}
		if n.InheritedFrom != nil {
			if _, err := fmt.Fprintf(w, "  URN: %s\n  INHERITED FROM: %s\n", output.SafeCell(n.URN), output.SafeCell(n.InheritedFrom.AgentURN)); err != nil {
				return err
			}
		}
		if n.CommentSummary != nil {
			if _, err := fmt.Fprintf(w, "  OPEN THREADS: %d  OLDEST: %s\n", n.CommentSummary.OpenThreads, n.oldestAge); err != nil {
				return err
			}
		}
		for _, col := range []struct {
			label string
			raw   json.RawMessage
		}{{"properties", n.Properties}, {"data", n.Data}} {
			if len(col.raw) == 0 {
				continue
			}
			if _, err := fmt.Fprintf(w, "  %s: %s\n", col.label, compactJSON(col.raw)); err != nil {
				return err
			}
		}
	}
	return nil
}

// compactJSON strips insignificant whitespace so one column is one line. A value
// json.Compact cannot parse is returned VERBATIM rather than dropped or
// error-rendered: it came off the wire as the node's stored column, and showing
// it as-is is strictly more informative than showing nothing.
func compactJSON(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

// nodeListFilters are the findNodes filter fields node list used to drop
// (cli#1341). Each is sent only when its flag was passed; an explicit empty
// value is refused, not read as "no filter".
type nodeListFilters struct {
	createdBy, role             string
	updatedAfter, updatedBefore string
	includeDeleted              bool
	allTypes                    bool
	memoryClasses               []string
	classes                     []gen.MemoryClass
	set                         map[string]bool
}

func (l *nodeListFilters) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&l.createdBy, "created-by", "", "only nodes created by this user id")
	cmd.Flags().StringVar(&l.role, "role", "", "only nodes of this role family (spec matches spec and spec.*)")
	cmd.Flags().StringVar(&l.updatedAfter, "updated-after", "", "only nodes updated after this RFC 3339 time")
	cmd.Flags().StringVar(&l.updatedBefore, "updated-before", "", "only nodes updated before this RFC 3339 time")
	cmd.Flags().BoolVar(&l.includeDeleted, "include-deleted", false, "include soft-deleted nodes")
	cmd.Flags().BoolVar(&l.allTypes, "all-types", false, "include every node type, system and chat-message too (the server refuses it with --type or --types)")
	cmd.Flags().StringArrayVar(&l.memoryClasses, "memory-class", nil, "only nodes in memories of this class (repeatable; naming system includes system memories)")
}

func (l *nodeListFilters) validate(cmd *cobra.Command) error {
	l.set = map[string]bool{}
	for _, name := range []string{"created-by", "role", "updated-after", "updated-before", "include-deleted", "all-types", "memory-class"} {
		l.set[name] = cmd.Flags().Changed(name)
	}
	for name, v := range map[string]string{"created-by": l.createdBy, "role": l.role, "updated-after": l.updatedAfter, "updated-before": l.updatedBefore} {
		if l.set[name] && strings.TrimSpace(v) == "" {
			return exitcode.Newf(exitcode.Usage, "--%s is empty: give a value, or drop the flag. Nothing was sent", name)
		}
	}
	for name, v := range map[string]string{"updated-after": l.updatedAfter, "updated-before": l.updatedBefore} {
		if l.set[name] {
			if _, err := time.Parse(time.RFC3339, strings.TrimSpace(v)); err != nil {
				return exitcode.Newf(exitcode.Usage, "--%s is not an RFC 3339 time (e.g. 2026-10-01T00:00:00Z). Nothing was sent", name)
			}
		}
	}
	l.classes = nil
	for _, c := range l.memoryClasses {
		mc := gen.MemoryClass(strings.ToLower(strings.TrimSpace(c)))
		if !slices.Contains(gen.AllMemoryClass, mc) {
			return exitcode.Newf(exitcode.Usage, "invalid --memory-class (want app, group, knowledge, personal, private or system). Nothing was sent")
		}
		l.classes = append(l.classes, mc)
	}
	return nil
}

// apply writes the passed filters into f and reports whether it set any.
func (l *nodeListFilters) apply(f *gen.NodeFilter) bool {
	setAny := false
	str := func(name, v string, dst **string) {
		if l.set[name] {
			x := strings.TrimSpace(v)
			*dst = &x
			setAny = true
		}
	}
	str("created-by", l.createdBy, &f.CreatedBy)
	str("role", l.role, &f.Role)
	str("updated-after", l.updatedAfter, &f.UpdatedAfter)
	str("updated-before", l.updatedBefore, &f.UpdatedBefore)
	if l.set["include-deleted"] {
		v := l.includeDeleted
		f.IncludeDeleted = &v
		setAny = true
	}
	if l.set["all-types"] {
		v := l.allTypes
		f.AllNodeTypes = &v
		setAny = true
	}
	if len(l.classes) > 0 {
		f.MemoryClasses = l.classes
		setAny = true
	}
	return setAny
}
