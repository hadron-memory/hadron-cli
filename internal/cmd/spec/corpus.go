package spec

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// The spec corpus operations (hadron-server#1447, cli#777): reserve a citation,
// renumber a spec and rewrite the references to it, and inspect references.
// The server owns each operation's state checks and refuses incompatible writes
// with typed errors (exit 5).

const memoryFlagHelp = "memory ID or fully-qualified URN (defaults to the memory set by hadron spec use, then the active memory)"

// referenceDTO is one reference to a spec in a corpus (the --json shape
// shared by `spec backlinks` and `spec unresolved`).
type referenceDTO struct {
	// Kind is URN (a node URN in the corpus text, inside URLs too) or EDGE
	// (a real edge from a corpus node).
	Kind string `json:"kind"`
	// Field is the text field the URN was found in; "edge" for an edge,
	// "pendingEdge" for an edge whose target is not a node yet.
	Field string `json:"field"`
	// Reason is MISSING or PLACEHOLDER; set only by `spec unresolved`.
	Reason       string `json:"reason,omitempty"`
	SourceLoc    string `json:"sourceLoc"`
	SourceNodeID string `json:"sourceNodeId"`
	TargetLoc    string `json:"targetLoc"`
	// Text is the URN as written (kind URN) or the edge's relationship name.
	Text string `json:"text,omitempty"`
}

type specReference interface {
	GetKind() *gen.SpecReferenceKind
	GetField() *string
	GetSourceLoc() *string
	GetSourceNodeId() *string
	GetTargetLoc() *string
	GetText() *string
}

// Required-field presence is checked before converting to the stable DTO.
// Empty strings and nullable text/reason retain their existing semantics.
func referenceFrom(r specReference, reason *gen.SpecReferenceProblem) (referenceDTO, error) {
	if r.GetKind() == nil || r.GetField() == nil || r.GetSourceLoc() == nil || r.GetSourceNodeId() == nil || r.GetTargetLoc() == nil {
		return referenceDTO{}, invalidReferencePage("missing required item field")
	}
	d := referenceDTO{Kind: string(*r.GetKind()), Field: *r.GetField(), SourceLoc: *r.GetSourceLoc(), SourceNodeID: *r.GetSourceNodeId(), TargetLoc: *r.GetTargetLoc()}
	if t := r.GetText(); t != nil {
		d.Text = *t
	}
	if reason != nil {
		d.Reason = string(*reason)
	}
	return d, nil
}

func renderReferences(w io.Writer, refs []referenceDTO, withReason bool) error {
	cols := []string{"FROM", "KIND", "FIELD", "TO", "TEXT"}
	if withReason {
		cols = []string{"FROM", "KIND", "FIELD", "TO", "PROBLEM", "TEXT"}
	}
	t := output.NewTable(w, cols...)
	for _, r := range refs {
		if withReason {
			t.Row(output.SafeCell(r.SourceLoc), output.SafeCell(r.Kind), output.SafeCell(r.Field), output.SafeCell(r.TargetLoc), output.SafeCell(r.Reason), output.SafeCell(r.Text))
		} else {
			t.Row(output.SafeCell(r.SourceLoc), output.SafeCell(r.Kind), output.SafeCell(r.Field), output.SafeCell(r.TargetLoc), output.SafeCell(r.Text))
		}
	}
	return t.Flush()
}

// ── spec reserve ─────────────────────────────────────────────────────────

type reserveDTO struct {
	Memory      string `json:"memory"`
	ID          string `json:"id"`
	Loc         string `json:"loc"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	Placeholder bool   `json:"placeholder"`
}

func newCmdReserve(f *cmdutil.Factory) *cobra.Command {
	var memory, name string
	cmd := &cobra.Command{
		Use:   "reserve <citation>",
		Short: "Reserve a citation as a placeholder spec",
		Long: `Reserve a citation in any spec corpus: the server creates a placeholder
spec at <citation>, marked as a placeholder by the server (not by an empty
body). Other specs can link to the placeholder now, so ` + "`spec backlinks`" + ` sees
those links, and the placeholders still left are the corpus's to-do list.

Writing the spec — ` + "`spec edit <citation>`" + ` with real content — turns the
placeholder into a real spec at the same citation.

A citation that already holds a live node is refused (exit 5).`,
		Example: `  hadron spec reserve pas:010:04 -m hrn:mem:micromentor.org:specs-draft
  hadron spec reserve pas:010:04 --name "Vacation mode can end by itself" --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			loc, err := validateSpecLoc(args[0])
			if err != nil {
				return err
			}
			var nameArg *string
			if cmd.Flags().Changed("name") {
				n := strings.TrimSpace(name)
				if n == "" {
					return exitcode.Newf(exitcode.Usage, "--name is blank; omit it to let the server name the placeholder")
				}
				nameArg = &n
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			memID, memURN, err := specMemoryID(f, cmd, client, memory)
			if err != nil {
				return err
			}
			resp, err := gen.ReserveSpecCitation(cmd.Context(), client, memID, loc, nameArg)
			if err != nil {
				return api.MapError(err)
			}
			n := resp.ReserveSpecCitation
			if n == nil {
				return exitcode.Newf(exitcode.Error, "server returned no node for the reserved citation")
			}
			dto := reserveDTO{Memory: memURN, ID: n.Id, Loc: n.Loc, Name: n.Name, Placeholder: n.IsPlaceholder}
			if n.Role != nil {
				dto.Role = *n.Role
			}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "✓ reserved %s as a placeholder (%s)\n  write it with `hadron spec edit %s`\n", dto.Loc, dto.Name, dto.Loc)
				return err
			})
		},
	}
	cmd.Flags().StringVarP(&memory, "memory", "m", "", memoryFlagHelp)
	cmd.Flags().StringVar(&name, "name", "", "the placeholder's name (omit to let the server name it)")
	return cmd
}

// ── spec backlinks ───────────────────────────────────────────────────────

type backlinksDTO struct {
	Memory     string         `json:"memory"`
	Loc        string         `json:"loc"`
	References []referenceDTO `json:"references"`
}

func newCmdBacklinks(f *cmdutil.Factory) *cobra.Command {
	var memory string
	cmd := &cobra.Command{
		Use:   "backlinks <citation>",
		Short: "List what refers to a spec in a corpus",
		Long: `List what refers to the spec at <citation> in a spec corpus: every node
URN in the corpus text that names it — in a name, description, abstract or
body, inside a URL too — and every real edge from a corpus node to it.

The citation is matched exactly; references to its descendants are not
included. A citation written only as bare text (a link label like
"[pas:010:01]") is not a reference and is not listed.

Results are read to completion in pages of 20 before output; a failed page
fails the command. A server too old to serve these pages fails it too, as a
version mismatch (exit 2); the CLI never reads the whole list in one call.
Pages are not a cross-request snapshot.`,
		Example: `  hadron spec backlinks pas:010:01 -m hrn:mem:micromentor.org:specs-draft
  hadron spec backlinks pas:010:01 --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			loc, err := validateSpecLoc(args[0])
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			memID, memURN, err := specMemoryID(f, cmd, client, memory)
			if err != nil {
				return err
			}
			refs, err := readReferences(cmd.Context(), client, memID, referenceBacklinks, loc)
			if err != nil {
				return api.MapError(err)
			}
			dto := backlinksDTO{Memory: memURN, Loc: loc, References: refs}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				if len(dto.References) == 0 {
					_, err := fmt.Fprintf(w, "nothing in the corpus refers to %s\n", loc)
					return err
				}
				return renderReferences(w, dto.References, false)
			})
		},
	}
	cmd.Flags().StringVarP(&memory, "memory", "m", "", memoryFlagHelp)
	return cmd
}

// ── spec unresolved ──────────────────────────────────────────────────────

type unresolvedDTO struct {
	Memory     string         `json:"memory"`
	References []referenceDTO `json:"references"`
}

func newCmdUnresolved(f *cmdutil.Factory) *cobra.Command {
	var memory string
	cmd := &cobra.Command{
		Use:   "unresolved",
		Short: "List references in a corpus that don't reach a written spec",
		Long: `List the references in a spec corpus that don't reach a written spec:
a node URN or edge naming a citation with no spec (MISSING), or one that is
only a placeholder (PLACEHOLDER), and pending edges whose target isn't a
written node yet.

These are the corpus's open references. It exits 0 either way: listing them is
not a failure.

Results are read to completion in pages of 20 before output; a failed page
fails the command. A server too old to serve these pages fails it too, as a
version mismatch (exit 2); the CLI never reads the whole list in one call.
Pages are not a cross-request snapshot.`,
		Example: `  hadron spec unresolved -m hrn:mem:micromentor.org:specs-draft
  hadron spec unresolved --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			memID, memURN, err := specMemoryID(f, cmd, client, memory)
			if err != nil {
				return err
			}
			refs, err := readReferences(cmd.Context(), client, memID, referenceUnresolved, "")
			if err != nil {
				return api.MapError(err)
			}
			dto := unresolvedDTO{Memory: memURN, References: refs}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				if len(dto.References) == 0 {
					_, err := fmt.Fprintln(w, "✓ every reference reaches a written spec")
					return err
				}
				return renderReferences(w, dto.References, true)
			})
		},
	}
	cmd.Flags().StringVarP(&memory, "memory", "m", "", memoryFlagHelp)
	return cmd
}

// ── spec renumber ────────────────────────────────────────────────────────

type renumberMoveDTO struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type renumberRewriteDTO struct {
	NodeID string   `json:"nodeId"`
	Loc    string   `json:"loc"`
	Status string   `json:"status"`
	Fields []string `json:"fields"`
	Count  int      `json:"count"`
	Error  string   `json:"error,omitempty"`
}

type textCitationDTO struct {
	SourceNodeID string `json:"sourceNodeId"`
	SourceLoc    string `json:"sourceLoc"`
	Field        string `json:"field"`
	Citation     string `json:"citation"`
	Excerpt      string `json:"excerpt"`
}

type renumberDTO struct {
	Memory   string               `json:"memory"`
	From     string               `json:"from"`
	To       string               `json:"to"`
	DryRun   bool                 `json:"dryRun"`
	Moved    []renumberMoveDTO    `json:"moved"`
	Rewrites []renumberRewriteDTO `json:"rewrites"`
	// TextCitations are bare-text copies of a moved citation (a link label,
	// a node name, prose). Reported, never rewritten.
	TextCitations []textCitationDTO `json:"textCitations"`
	// Failed counts rewrites the server reported FAILED: the move stands, and
	// those nodes still name the old citation.
	Failed int `json:"failed"`
}

func newCmdRenumber(f *cmdutil.Factory) *cobra.Command {
	var (
		memory string
		dryRun bool
	)
	cmd := &cobra.Command{
		Use:   "renumber <from-citation> <to-citation>",
		Short: "Renumber a spec and rewrite the references to it",
		Long: `Renumber a spec, in any memory: move the spec at <from-citation>, and its
subtree, to <to-citation>, then rewrite every node URN in the corpus that names
one of the moved specs. Each rewrite is a normal edit with revision history.
The move records no URN alias for the old citation, so a reference the rewrite
cannot see stops resolving.

A citation that appears only as TEXT — a link label like "[pas:010:01]", a
node's name, prose — can't be told apart from other characters, so it is
REPORTED under "text citations", never rewritten. Review those yourself.

The move is atomic. Each rewrite is a separate guarded edit: one that is
refused, or keeps conflicting with a concurrent edit, is reported FAILED
without undoing the move, and the command exits 1 so a script doesn't read a
clean success. --dry-run shows the plan and writes nothing.

After exit 1 the spec is already at its new citation; running the command
again does not undo it. Recover by hand: the report names each FAILED node, so
open it (` + "`hadron spec get <citation>`" + `), fix the old citation in its text with
` + "`hadron spec edit`" + `, and use ` + "`hadron spec unresolved`" + ` and ` + "`hadron spec backlinks <new-citation>`" + `
to confirm nothing still points at the old one.`,
		Example: `  hadron spec renumber pas:010:04 pas:010:02 -m hrn:mem:micromentor.org:specs-draft --dry-run
  hadron spec renumber pas:010:04 pas:010:02 --json`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			from, err := validateSpecLoc(args[0])
			if err != nil {
				return err
			}
			to, err := validateSpecLoc(args[1])
			if err != nil {
				return err
			}
			if from == to {
				return exitcode.Newf(exitcode.Usage, "<from-citation> and <to-citation> are the same (not shown); nothing to renumber")
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			memID, memURN, err := specMemoryID(f, cmd, client, memory)
			if err != nil {
				return err
			}
			resp, err := gen.RenumberSpec(cmd.Context(), client, memID, from, to, dryRun)
			if err != nil {
				return api.MapError(err)
			}
			r := resp.RenumberSpec
			if r == nil {
				return exitcode.Newf(exitcode.Error, "server returned no renumber result")
			}
			dto := renumberDTO{
				Memory: memURN, From: from, To: to, DryRun: r.DryRun,
				Moved: []renumberMoveDTO{}, Rewrites: []renumberRewriteDTO{}, TextCitations: []textCitationDTO{},
			}
			for _, m := range r.Moved {
				if m != nil {
					dto.Moved = append(dto.Moved, renumberMoveDTO{From: m.FromLoc, To: m.ToLoc})
				}
			}
			for _, rw := range r.Rewrites {
				if rw == nil {
					continue
				}
				d := renumberRewriteDTO{NodeID: rw.NodeId, Loc: rw.Loc, Status: string(rw.Status), Fields: []string{}, Count: rw.Count}
				d.Fields = append(d.Fields, rw.Fields...)
				if rw.Error != nil {
					d.Error = *rw.Error
				}
				if rw.Status == gen.SpecRewriteStatusFailed {
					dto.Failed++
				}
				dto.Rewrites = append(dto.Rewrites, d)
			}
			for _, tc := range r.TextCitations {
				if tc != nil {
					dto.TextCitations = append(dto.TextCitations, textCitationDTO{
						SourceNodeID: tc.SourceNodeId, SourceLoc: tc.SourceLoc, Field: tc.Field,
						Citation: tc.Citation, Excerpt: tc.Excerpt,
					})
				}
			}
			if err := output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				return renderRenumber(w, dto)
			}); err != nil {
				return err
			}
			if dto.Failed > 0 {
				return exitcode.Newf(exitcode.Error,
					"the spec moved (the citations given are not shown), but %d reference rewrite(s) FAILED — those nodes still name the old citation; see the rewrites above",
					dto.Failed)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&memory, "memory", "m", "", memoryFlagHelp)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show the plan and write nothing")
	return cmd
}

func renderRenumber(w io.Writer, d renumberDTO) error {
	verb := "renumbered"
	if d.DryRun {
		verb = "would renumber (dry run, nothing written)"
	}
	fmt.Fprintf(w, "%s %s → %s\n", verb, d.From, d.To)
	for _, m := range d.Moved {
		fmt.Fprintf(w, "  move  %s → %s\n", m.From, m.To)
	}
	if len(d.Rewrites) == 0 {
		fmt.Fprintln(w, "  no URN references to rewrite")
	} else {
		fmt.Fprintln(w, "reference rewrites:")
		t := output.NewTable(w, "NODE", "STATUS", "COUNT", "FIELDS", "ERROR")
		for _, rw := range d.Rewrites {
			t.Row(output.SafeCell(rw.Loc), output.SafeCell(rw.Status), fmt.Sprint(rw.Count), output.SafeCell(strings.Join(rw.Fields, ",")), output.SafeCell(rw.Error))
		}
		if err := t.Flush(); err != nil {
			return err
		}
	}
	if len(d.TextCitations) > 0 {
		fmt.Fprintln(w, "text citations (reported, NOT rewritten — review these):")
		t := output.NewTable(w, "NODE", "FIELD", "CITATION", "EXCERPT")
		for _, tc := range d.TextCitations {
			t.Row(output.SafeCell(tc.SourceLoc), output.SafeCell(tc.Field), output.SafeCell(tc.Citation), output.SafeCell(tc.Excerpt))
		}
		return t.Flush()
	}
	return nil
}

// ── placeholder awareness for the read commands (cli#777 slice 2) ────────

// corpusInfo is what lint/list/get/describe need to know about a corpus.
type corpusInfo struct {
	// ScansPlaceholders is false only on a server too old to say which specs
	// are placeholders; the generic read path is taken there.
	ScansPlaceholders bool
	// Placeholders are the locs of reserved, unwritten specs.
	Placeholders map[string]bool
	// Missing: the server answered but no memory exists (or is readable) at
	// the ref — a fully-qualified -m is never looked up otherwise (#799).
	Missing bool
}

// loadCorpusInfo checks the memory exists and reads its placeholders under
// prefix ("" = the whole corpus).
func loadCorpusInfo(ctx context.Context, client graphql.Client, memRef, prefix string) (corpusInfo, error) {
	info := corpusInfo{Placeholders: map[string]bool{}}
	mem, err := gen.SpecMemory(ctx, client, memRef)
	switch {
	case err != nil:
		return info, api.MapError(err)
	case mem.Memory == nil:
		info.Missing = true
		return info, nil
	}
	info.ScansPlaceholders = true
	var prefixArg *string
	if prefix != "" {
		prefixArg = &prefix
	}
	filter := newNodeFilter(&memRef, prefixArg, nil)
	role := api.SpecNodeRole
	filter.Role = &role
	seenLocs := map[string]bool{}
	for offset := 0; ; {
		resp, err := gen.SpecPlaceholderScan(ctx, client, filter, gen.NodeSortLoc, nodesPageSize, offset)
		if err != nil {
			// A server older than #1452 has no isPlaceholder. Keep its generic
			// read behaviour rather than fail list/get/lint over a marker it
			// cannot report.
			if api.IsGraphQLValidationFor(err, "isPlaceholder") {
				return corpusInfo{Placeholders: map[string]bool{}}, nil
			}
			return info, api.MapError(err)
		}
		if resp.FindNodes == nil {
			return info, nil
		}
		fresh := 0
		for _, h := range resp.FindNodes.Hits {
			if h == nil || h.Node == nil || seenLocs[h.Node.Loc] {
				continue
			}
			seenLocs[h.Node.Loc] = true
			fresh++
			if h.Node.IsPlaceholder {
				info.Placeholders[h.Node.Loc] = true
			}
		}
		// Stop only on an EMPTY page (a short page may be a server clamp, so a
		// placeholder past it would read as resolved, cli#967) ; a
		// non-empty page with nothing new (a server ignoring the offset) is a failed read.
		if len(resp.FindNodes.Hits) == 0 {
			return info, nil
		}
		if fresh == 0 {
			return info, api.ListNotAdvancing(offset)
		}
		offset += len(resp.FindNodes.Hits)
	}
}

// unresolvedFindings turns a corpus's unresolved references into lint warnings
// at the citing spec, for the specs in scope. Warnings, not errors: an open
// reference is work in progress (`--strict` escalates them like any warning).
func unresolvedFindings(ctx context.Context, client graphql.Client, memRef string, inScope map[string]bool) ([]lintFindingDTO, error) {
	refs, err := readReferences(ctx, client, memRef, referenceUnresolved, "")
	if err != nil {
		// A server older than hadron-server#6252 may refuse this report for a
		// corpus that is no longer a draft; lint never reported it there.
		if api.OnlyErrorCodes(err, "SPEC_CORPUS_NOT_DRAFT") {
			return nil, nil
		}
		// No other ordinary-rules-only fallback (cli#1766): a server that
		// cannot serve the report fails the lint as a version mismatch, so a
		// corpus is never reported clean without its references checked.
		return nil, api.MapError(err)
	}
	var out []lintFindingDTO
	for _, r := range refs {
		if !inScope[r.SourceLoc] {
			continue
		}
		what := "which has no spec"
		if r.Reason == string(gen.SpecReferenceProblemPlaceholder) {
			what = "which is only a placeholder"
		}
		how := "a URN in its " + r.Field
		switch r.Field {
		case "edge":
			how = "an edge"
		case "pendingEdge":
			how = "a pending edge"
		}
		out = append(out, lintFindingDTO{Citation: r.SourceLoc, Rule: "unresolved-reference", Severity: sevWarning,
			Message: fmt.Sprintf("refers to %s, %s (%s)", r.TargetLoc, what, how)})
	}
	return out, nil
}

// placeholderFinding is the one lint finding a placeholder gets, from `spec
// lint` and `spec get` alike.
func placeholderFinding(loc string) lintFindingDTO {
	return lintFindingDTO{Citation: loc, Rule: "placeholder", Severity: sevWarning,
		Message: fmt.Sprintf("reserved placeholder, not yet written — write it with `hadron spec edit %s`", loc)}
}

// placeholderLabel is a list row's NAME, marked when the spec is a placeholder.
func placeholderLabel(s specDTO) string {
	if s.Placeholder {
		return s.Name + "  [placeholder]"
	}
	return s.Name
}
