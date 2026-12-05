// Package coding lints the coding-workflow graph: the review:* checklist tree
// and the preflight router. Both are executable infrastructure — a malformed
// edge label makes a check or a route silently stop firing — so the defects are
// mechanically detectable and worth a linter. See
// docs/plans/coding-command-group.md.
package coding

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmd/team"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// Severity levels, spelled as `spec lint` spells them so the two linters'
// --json output is interchangeable.
const (
	sevError   = "error"
	sevWarning = "warning"
)

// Loc of the two roots this group lints. Both are conventional names in a
// coding-workflow memory, overridable per command with --root.
const (
	reviewRootLoc    = "review"
	preflightRootLoc = "preflight"
)

// findingDTO is the --json contract, mirroring spec's lintFindingDTO (node loc,
// rule, severity, message) so agents can treat both linters the same.
type findingDTO struct {
	Node     string `json:"node"`
	Rule     string `json:"rule"`
	Severity string `json:"severity"` // error | warning
	Message  string `json:"message"`
}

// checkNode is the lint-friendly projection of a node — decoupled from the
// genqlient types so the rule engines unit-test without a server.
type checkNode struct {
	Loc         string
	Name        string
	Description string
	// Content is the node body. The shared NodeBatch operation already selects
	// it, so carrying it costs no extra round trip — it is what lets a label
	// finding quote the trigger paragraph the body already states (#331).
	Content string
	// PortalURL is the server's own link for the node, empty when this
	// deployment has no portal configured. Never synthesised — an absent link
	// stays absent rather than becoming a guess.
	PortalURL  string
	Tags       []string
	Seq        *int
	IsRunnable bool
}

// graphEdge is one edge incident to a lint root. Other* describe the far
// endpoint — the edge's source for the review tree's incoming edges, its target
// for preflight's outgoing routes (see docs/plans/coding-command-group.md,
// Decision 3: the two subcommands read opposite ends).
//
// OtherID is the endpoint's node id, which is what the far node is read by: a
// route may legitimately cross into another memory, so rebuilding a URN from
// the root's memory would look the wrong node up (or miss it entirely).
// OtherLoc is empty when the server redacted the endpoint projection — an
// unreadable endpoint the linter must report, not skip.
type graphEdge struct {
	ID       string
	Label    string
	Loc      string // the edge's own (usually name-derived) loc
	OtherID  string
	Other    string // the far endpoint's loc; "" when the projection was redacted
	MemoryID string // the far endpoint's memory id, for the moved-memory route check
	// CrossMemory is the route marker (cli#2736): the edge's own data says the route
	// is an INTENTIONAL cross-memory route, so the moved-memory check skips it.
	CrossMemory bool
}

// endpointName identifies an edge in a finding when its far endpoint has no
// loc to name it by.
func (e graphEdge) endpointName() string {
	if e.Other != "" {
		return e.Other
	}
	if e.Label != "" {
		return "(unreadable target of " + strconv.Quote(e.Label) + ")"
	}
	return "(unreadable target of edge " + e.ID + ")"
}

// NewCmdCoding builds the `hadron coding` group.
func NewCmdCoding(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "coding <command>",
		Short: "Coding workflow: the review checklist, the preflight router and PR review records",
		Long: `Read, extend and lint the coding-workflow graph in a Hadron memory.

The review:* checklist tree and the preflight router are executable
infrastructure, not prose: each check carries an "Applies when …" edge label
back to the review parent, which is what a reviewer triages against, and
preflight routes symptom → finding along its outgoing edges. A malformed edge
label makes the check or route silently stop firing — the node still exists and
never matches again.

Triage itself is the reader's, not this command's. Some memories also carry a
` + "`tasks:review-changes`" + ` node describing how to walk the tree, but it is a
convenience and not a requirement: nothing here depends on that node existing,
and ` + "`review list`" + ` shows every check and its trigger without it.

` + "`list`" + ` shows the tree or the router as its readers see it; ` + "`create`" + ` adds
a node with every edge that makes it discoverable, in one run; ` + "`preflight route`" + `
does the same wiring for a node that already exists, including one in another
memory; ` + "`lint`" + ` detects the silent-skip defects mechanically — lint errors
exit 5, and --strict promotes warnings to errors.

` + "`pr`" + ` records a pull request's review on team tasks (schedule, freeze, seat,
verdict, withdraw, readiness, ready); it takes no -m/--memory, and
` + "`hadron coding pr --help`" + ` describes it. The rest of this page is about ` + "`review`" + `
and ` + "`preflight`" + `.

Every ` + "`review`" + ` and ` + "`preflight`" + ` subcommand takes -m/--memory, and none requires it: run from a
checkout and the memory is resolved from the repository, in this order —

  1. -m/--memory
  2. ` + "`memory`" + ` (or ` + "`coding.memory`" + `) in .hadron/config.json, searched
     upward from the working directory
  3. the configured memory (` + "`hadron config set memory …`" + `)
  4. the git remote's repository name, matched against the memories you can
     read — exactly, never fuzzily, and an ambiguous match lists the
     candidates rather than picking one

When an AMBIENT branch answers — anything but -m — the resolved memory and its
source are printed to stderr before the output, because the same bare command in
two checkouts otherwise does different things and looks identical doing them.
Passing -m prints nothing: you are looking at the answer already.`,
	}
	cmd.AddCommand(newCmdReview(f))
	cmd.AddCommand(newCmdPreflight(f))
	cmd.AddCommand(team.NewCmdPR(f))
	return cmd
}

func newCmdReview(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "review <command>",
		Short: "Work with the review:* checklist tree",
	}
	cmd.AddCommand(newCmdReviewList(f))
	cmd.AddCommand(newCmdReviewRun(f))
	cmd.AddCommand(newCmdReviewAdd(f))
	cmd.AddCommand(newCmdReviewLint(f))
	return cmd
}

func newCmdPreflight(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "preflight <command>",
		Short: "Work with the preflight router",
	}
	cmd.AddCommand(newCmdPreflightList(f))
	cmd.AddCommand(newCmdPreflightAdd(f))
	cmd.AddCommand(newCmdPreflightRoute(f))
	cmd.AddCommand(newCmdPreflightLint(f))
	return cmd
}

// codingMemory holds the two spellings of the target memory this package needs:
// the canonical ref the server's memory(ref:) dispatch wants, and the raw
// <org>::<slug> pair that node URNs are composed from. They are NOT
// interchangeable — CanonicalMemoryRef emits the flat hrn:mem:<root>:<slug>
// form, so pasting a loc onto it yields a ref that resolves to nothing.
type codingMemory struct {
	Ref string // for filters and memory(ref:)
	raw string // as the user spelled it, for cmdutil.NodeURN
}

// newCodingMemory builds the pair from a ref however it was spelled — v2 flat,
// legacy `<org>::<slug>`, or an id (#239: input stays Postel-liberal).
//
// It replaced `codingMemoryURN`, whose whole body was this construction plus a
// "-m is required" refusal. That refusal moved to resolveCodingMemory, which is
// the only thing that can now say a memory is missing: emptiness stopped meaning
// "the caller forgot" the moment three other sources could answer.
func newCodingMemory(ref string) codingMemory {
	ref = strings.TrimSpace(ref)
	return codingMemory{Ref: cmdutil.CanonicalMemoryRef(ref), raw: ref}
}

// nodeRef composes the fully-qualified node URN for a bare loc in this memory.
func (m codingMemory) nodeRef(loc string) (string, error) {
	if u := cmdutil.NodeURN(m.raw, loc); u != "" {
		return u, nil
	}
	return "", exitcode.Newf(exitcode.Usage,
		"-m/--memory (the value given is not shown) must name a memory as hrn:mem:<root>:<slug> to address nodes by bare loc")
}

// fetchRootEdges reads a lint root and projects the edges on the requested
// side. incoming=true reads incomingEdges (whose far endpoint is `source`),
// incoming=false reads outgoingEdges (far endpoint `target`).
// It also returns the root's own memory id, which is the only value comparable
// against an endpoint's MemoryId — both come from the same projection, whereas
// the -m flag's canonical ref is a URN and would never match.
func fetchRootEdges(ctx context.Context, client graphql.Client, mem codingMemory, rootLoc string, incoming bool) ([]graphEdge, string, error) {
	g, err := fetchRootGraph(ctx, client, mem, rootLoc)
	if err != nil {
		return nil, "", err
	}
	if incoming {
		return g.Incoming, g.MemoryID, nil
	}
	return g.Outgoing, g.MemoryID, nil
}

// rootGraph is a lint root with BOTH edge sets projected, plus its body. The
// leaf route model (cli#1025) reads both directions from the one GetNode.
type rootGraph struct {
	Incoming, Outgoing []graphEdge
	MemoryID           string
	Content            string
}

func fetchRootGraph(ctx context.Context, client graphql.Client, mem codingMemory, rootLoc string) (rootGraph, error) {
	ref, err := mem.nodeRef(rootLoc)
	if err != nil {
		return rootGraph{}, err
	}
	resp, err := gen.GetNode(ctx, client, ref)
	if err != nil {
		return rootGraph{}, api.MapError(err)
	}
	if resp.Node == nil {
		return rootGraph{}, exitcode.Newf(exitcode.NotFound,
			"no such root node in the memory (the loc and memory given are not shown) — nothing to lint")
	}
	g := rootGraph{MemoryID: resp.Node.MemoryId}
	if resp.Node.Content != nil {
		g.Content = *resp.Node.Content
	}
	for _, e := range resp.Node.IncomingEdges {
		if e == nil {
			continue
		}
		ge := graphEdge{ID: e.Id, Loc: e.Loc, CrossMemory: edgeCrossMemory(e.Data)}
		if e.Name != nil {
			ge.Label = *e.Name
		}
		if e.Source != nil {
			ge.OtherID, ge.Other, ge.MemoryID = e.Source.Id, e.Source.Loc, e.Source.MemoryId
		}
		g.Incoming = append(g.Incoming, ge)
	}
	for _, e := range resp.Node.OutgoingEdges {
		if e == nil {
			continue
		}
		ge := graphEdge{ID: e.Id, Loc: e.Loc, CrossMemory: edgeCrossMemory(e.Data)}
		if e.Name != nil {
			ge.Label = *e.Name
		}
		if e.Target != nil {
			ge.OtherID, ge.Other, ge.MemoryID = e.Target.Id, e.Target.Loc, e.Target.MemoryId
		}
		g.Outgoing = append(g.Outgoing, ge)
	}
	return g, nil
}

// fetchNodes bulk-reads locs into the lint model. The second return is the refs
// the server would not hand back: a node can list but be unreadable, and
// CLAUDE.md requires those be surfaced rather than silently dropped.
// Nodes are addressed by **id**, never by a URN rebuilt from the root's memory:
// an edge may legitimately cross into another memory, and rebuilding the ref
// would then look up the wrong memory — reporting a live node as unresolvable,
// or silently linting a same-loc node from the home memory instead.
// wantContent retains node bodies. Only `review lint` reads them (to quote a
// check's scope paragraph, #331); `preflight lint` never does, so it opts out
// rather than holding every route target's body for the run.
func fetchNodes(ctx context.Context, client graphql.Client, byID map[string]string, wantContent bool) (map[string]checkNode, []string, error) {
	if len(byID) == 0 {
		return map[string]checkNode{}, nil, nil
	}
	// Keep ref → loc, so an unavailable ref maps back to the loc every other
	// row is keyed by.
	locByRef := make(map[string]string, len(byID))
	refs := make([]string, 0, len(byID))
	for id, loc := range byID {
		locByRef[id] = loc
		refs = append(refs, id)
	}
	sort.Strings(refs) // deterministic batching
	nodes, unavailable, err := api.CollectNodeBatch(refs, func(chunk []string) (*gen.NodeBatchNodeBatchNodeBatchResult, error) {
		resp, ferr := api.ReadNodeBatchContent(ctx, client, chunk)
		if ferr != nil {
			return nil, api.MapError(ferr)
		}
		return resp.NodeBatch, nil
	})
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string]checkNode, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		cn := checkNode{Loc: n.Loc, Name: n.Name, Tags: n.Tags, Seq: n.Seq}
		// The portal link is READ, never composed (#551). NodeBatch already
		// selects it, so carrying it costs nothing — and building one from the
		// URN would risk pointing at the wrong host, which is why every node
		// read prints the server's own URL line instead.
		if n.PortalUrl != nil {
			cn.PortalURL = *n.PortalUrl
		}
		if n.Description != nil {
			cn.Description = *n.Description
		}
		if wantContent && n.Content != nil {
			cn.Content = *n.Content
		}
		if n.IsRunnable != nil {
			cn.IsRunnable = *n.IsRunnable
		}
		out[n.Loc] = cn
	}
	// Report unavailable refs by loc, not by the fully-qualified ref, so the
	// finding lines up with every other row in the table.
	bare := make([]string, 0, len(unavailable))
	for _, u := range unavailable {
		if loc, ok := locByRef[u]; ok {
			bare = append(bare, loc)
			continue
		}
		bare = append(bare, u) // unrecognised spelling — report it verbatim
	}
	return out, bare, nil
}

// scanPrefix pages every node under a loc prefix to exhaustion. An unbounded
// query returns one page and silently drops the rest (#23), so the sweep must
// paginate.
//
// Scoped by prefix rather than listing the whole memory: membership is decided
// by the lint root's child prefix, so anything outside it can never be a
// checklist item and need not be fetched.
func scanPrefix(ctx context.Context, client graphql.Client, mem codingMemory, locPrefix string) ([]*api.ListNode, error) {
	const pageSize = 200
	var all []*api.ListNode
	pfx := locPrefix
	err := api.PageNodes(pageSize, func(limit, offset int) ([]*api.ListNode, error) {
		page, err := api.FindNodes(ctx, client, nil, nil,
			&gen.NodeFilter{MemoryRefs: []string{mem.Ref}, LocPrefix: &pfx}, nil, nil, &limit, &offset)
		if err != nil {
			return nil, api.MapError(err)
		}
		return page.Nodes, nil
	}, func(n *api.ListNode) bool {
		all = append(all, n)
		return true
	})
	if err != nil {
		return nil, err
	}
	return all, nil
}

// hasTag reports whether tags contains want, case-insensitively.
func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if strings.EqualFold(strings.TrimSpace(t), want) {
			return true
		}
	}
	return false
}

// unresolvedEndpoint is an inbound trigger edge whose far end the lint could
// not read, plus WHY — which decides whether the reader has anything to do.
//
// Redacted means the server withheld the endpoint projection: no ref, no node,
// no operation that helps. Otherwise the edge names an endpoint that simply did
// not come back, which carries an edge id and therefore a remedy.
//
// The distinction is about what the CLIENT knows, never about what the server
// disclosed: `nodeBatch` merges denied and not-found refs deliberately
// (cor:api:040 — "indistinguishable, so the result never discloses whether an
// unreadable node exists"), so nothing here may claim a node was deleted.
type unresolvedEndpoint struct {
	Name     string // how the finding names it — the loc when there is one
	EdgeID   string
	Redacted bool
}

// sortedUnresolved orders endpoints by the name their finding is keyed on, so
// lint output stays deterministic.
func sortedUnresolved(in []unresolvedEndpoint) []unresolvedEndpoint {
	out := append([]unresolvedEndpoint(nil), in...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// unresolvedNames projects endpoints down to the names a --json consumer
// already receives. The `run` and `list` surfaces report WHICH endpoints could
// not be read; only `lint` reports why, so their shapes do not move (#380).
func unresolvedNames(in []unresolvedEndpoint) []string {
	out := make([]string, 0, len(in))
	for _, u := range sortedUnresolved(in) {
		out = append(out, u.Name)
	}
	return out
}
