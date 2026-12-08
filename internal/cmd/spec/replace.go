package spec

import (
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// specReplaceFieldDTO / specReplaceNodeDTO / specReplaceResultDTO are the stable
// --json shape — the citation-keyed analogue of `hadron replace text`'s output.
type specReplaceFieldDTO struct {
	Field   string `json:"field"`
	Matches int    `json:"matches"`
}

type specReplaceNodeDTO struct {
	Citation     string                `json:"citation"`
	NodeID       string                `json:"nodeId"`
	Replacements int                   `json:"replacements"`
	Fields       []specReplaceFieldDTO `json:"fields"`
}

type specReplaceSkipDTO struct {
	Citation string   `json:"citation"`
	NodeID   string   `json:"nodeId"`
	Reason   string   `json:"reason"`
	Kinds    []string `json:"governedKinds"`
}

type specReplaceResultDTO struct {
	// SpecsInScope is how many specs the CLI selected and sent (#659), and
	// SpecsGoverned counts selected governed nodes. The generic door SKIPS
	// them; the spec door can search nodes governed only as specs.
	SpecsInScope      int                  `json:"specsInScope"`
	SpecsGoverned     int                  `json:"specsGoverned"`
	SpecsScanned      int                  `json:"specsScanned"`
	SpecsSkipped      *int                 `json:"specsSkipped,omitempty"`
	SpecsChanged      int                  `json:"specsChanged"`
	TotalReplacements int                  `json:"totalReplacements"`
	DryRun            bool                 `json:"dryRun"`
	Results           []specReplaceNodeDTO `json:"results"`
	// Spec-door preview token and node-addressed protected selections.
	Plan     *string               `json:"plan,omitempty"`
	Skips    *[]specReplaceSkipDTO `json:"skips,omitempty"`
	SpecDoor bool                  `json:"-"`
	// Lint is the post-replace lint of the changed specs — populated only on a
	// real (non-dry) run. Completeness is carried separately in RelintStatus.
	Lint         []lintFindingDTO `json:"lint,omitempty"`
	RelintStatus string           `json:"relintStatus,omitempty"`
	RelintError  *string          `json:"relintError,omitempty"`
}

func newCmdReplace(f *cmdutil.Factory) *cobra.Command {
	var memory, prefix, field, reason string
	var useRegex, ignoreCase, dryRun, yes bool
	wordBoundary := true
	var maxSpecs int
	cmd := &cobra.Command{
		Use:   "replace <pattern> <replacement> [-m <memory>]",
		Short: "Bulk find/replace across spec bodies + abstracts",
		Long: `Search-and-replace a token across every spec's body and abstract in one
call — the spec-scoped, citation-aware analogue of ` + "`hadron replace text`" + `.

The server's spec-only bulk door may rewrite governed specs.
A real run first computes the same preview as --dry-run, shows it (or, with
--yes, just counts it), and then applies exactly that plan: if a spec changed
in between, the server refuses with no writes and you run it again. --yes
approves that one run; it does not carry a plan from an earlier --dry-run.
An older server may not offer that door for this selection. The generic bulk
door is used then, and it does NOT search governed specs; find their text with ` + "`hadron spec grep`" + ` and edit with ` + "`hadron spec edit`" + `.
The report distinguishes searched and skipped specs so zero matches cannot
be mistaken for a search of the whole scope.

Matching is a literal token, and by default it is WORD-BOUNDARY-AWARE: only
whole-token occurrences are rewritten, so renaming ` + "`h-read-node`" + ` never
touches ` + "`h-read-nodes`" + ` or ` + "`h-read-next-node`" + `. Pass
--word-boundary=false for a raw substring replace, or --regex to treat
<pattern> as a regular expression (<replacement> may use $1/$& backrefs); in
--regex mode you control the boundaries yourself. -i folds case.

By default both the body and the abstract are rewritten; restrict with --field
content|abstract.

A real run previews the affected specs and per-citation match counts, then asks
for confirmation (or pass --yes; required non-interactively); --dry-run previews
without writing, and --max-specs N refuses a run that would change more than N
specs. Every change is saved to version history. After a real run the changed
specs are re-linted and any findings are reported — a bulk body rewrite can, for
example, leave an abstract out of sync with its content. A failed re-lint does
not undo the replacement: the report says re-lint incomplete; after an applied replacement, JSON carries
relintStatus (complete|incomplete) and relintError when incomplete.`,
		Example: `  # Preview a corpus-wide rename
  hadron spec replace h-read-node hadron_get_node -m hrn:mem:hadronmemory.com:specs --dry-run

  # Apply it (whole-token only), across one module
  hadron spec replace h-read-node hadron_get_node -m hrn:mem:hadronmemory.com:specs --prefix cor:api --yes

  # Regex with a backref
  hadron spec replace 'h-chat-(\w+)' 'hadron_chatbot_$1' -m hrn:mem:hadronmemory.com:specs --regex --yes`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			prefix, err := validateSpecPrefix(prefix, cmd.Flags().Changed("prefix"))
			if err != nil {
				return err
			}
			pattern, replacement := args[0], args[1]
			if pattern == "" {
				return exitcode.Newf(exitcode.Usage, "<pattern> must not be empty")
			}
			fields, err := parseReplaceFields(field)
			if err != nil {
				return err
			}
			if maxSpecs < 0 {
				return exitcode.Newf(exitcode.Usage, "--max-specs must be zero (no limit) or a positive integer")
			}
			// Fail fast for agents: a real write without --yes is only allowed
			// interactively (where we prompt). Mirrors the destructive-flow rule.
			if !dryRun && !yes && !f.IOStreams.IsInputTerminal() {
				return exitcode.Newf(exitcode.Usage,
					"refusing to write without --yes in non-interactive mode; pass --dry-run to preview or --yes to apply")
			}

			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			memURN, err := specMemoryURN(f, cmd, client, memory)
			if err != nil {
				return err
			}
			// The governed spec door, unless the server refuses it at the first
			// preview (see olderServerRefusesSpecDoor).
			specDoor := true
			// Scope the rewrite to the SPEC nodes explicitly: searchReplaceInNodes
			// with memoryIds would rewrite every live node in the memory (the
			// register, any non-spec node), but this command is citation-aware. So
			// list the tag/role union in scope (--prefix narrows here and on
			// the wire) and pass their ids as nodeIds. Doubles as the id set for
			// the re-lint below. The spec door can edit spec-governed nodes; the
			// older generic door skips them (#659).
			var prefixPtr *string
			if prefix != "" {
				prefixPtr = &prefix
			}
			all, err := scanAllSpecNodes(cmd.Context(), client, &memURN, prefixPtr)
			if err != nil {
				return err
			}
			specIDs := make([]string, 0, len(all))
			governed := 0
			for _, n := range all {
				if n == nil || !underPrefix(n.Loc, prefix) {
					continue // the server's prefix is character-wise; keep the branch
				}
				specIDs = append(specIDs, n.Id)
				if isGovernedKind(n.Role, n.IsRunnable) {
					governed++
				}
			}
			if len(specIDs) == 0 {
				fmt.Fprintln(f.IOStreams.ErrOut, "No specs in scope — nothing to replace.")
				return writeSpecReplaceReport(f, specReplaceResultDTO{DryRun: dryRun, Results: []specReplaceNodeDTO{}})
			}

			run := func(dry bool, expectedPlan *string) (specReplaceResultDTO, error) {
				if specDoor {
					input := gen.SpecSearchReplaceInput{
						AuthoredWith: cmdutil.AuthoredWith(cmd.Context()),
						MemoryRef:    memURN, NodeRefs: specIDs, OldText: pattern,
						NewText: replacement, Fields: specReplaceFields(fields),
						CaseInsensitive: &ignoreCase, Regex: &useRegex,
						WordBoundary: &wordBoundary, DryRun: &dry,
						ExpectedPlan: expectedPlan,
					}
					if maxSpecs > 0 {
						input.MaxNodesChanged = &maxSpecs
					}
					if r := strings.TrimSpace(reason); r != "" {
						input.Reason = &r
					}
					resp, err := gen.SearchReplaceInSpecNodes(cmd.Context(), client, &input)
					switch {
					case err != nil && dry && expectedPlan == nil && olderServerRefusesSpecDoor(err):
						specDoor = false // nothing was written; use the generic door
					case err != nil:
						return specReplaceResultDTO{}, api.MapError(err)
					case resp.SearchReplaceInSpecNodes == nil:
						return specReplaceResultDTO{}, exitcode.Newf(exitcode.Error, "spec replacement returned no report")
					default:
						dto := specDoorReplaceDTO(resp.SearchReplaceInSpecNodes)
						dto.SpecsInScope, dto.SpecsGoverned = len(specIDs), governed
						return dto, nil
					}
				}
				oldText, regexFlag := buildReplacePattern(pattern, useRegex, wordBoundary)
				input := gen.SearchReplaceInNodesInput{
					AuthoredWith:    cmdutil.AuthoredWith(cmd.Context()),
					OldText:         oldText,
					NewText:         replacement,
					Fields:          fields,
					NodeRefs:        specIDs,
					CaseInsensitive: &ignoreCase,
					Regex:           &regexFlag,
					DryRun:          &dry,
				}
				if r := strings.TrimSpace(reason); r != "" {
					input.Reason = &r
				}
				resp, err := gen.SearchReplaceInNodes(cmd.Context(), client, &input)
				if err != nil {
					return specReplaceResultDTO{}, api.MapError(err)
				}
				if resp.SearchReplaceInNodes == nil {
					return specReplaceResultDTO{}, exitcode.Newf(exitcode.Error, "spec replacement returned no report")
				}
				dto := specReplaceDTO(resp.SearchReplaceInNodes)
				dto.SpecsInScope, dto.SpecsGoverned = len(specIDs), governed
				return dto, nil
			}

			// Preview-only.
			if dryRun {
				dto, err := run(true, nil)
				if err != nil {
					return err
				}
				return writeSpecReplaceReport(f, dto)
			}

			// Real write. ALWAYS preview first — the affected count is the only
			// signal of blast radius, and an over-broad scope (a wrong -m, or a
			// forgotten --prefix) can rewrite the whole corpus in one call.
			preview, err := run(true, nil)
			if err != nil {
				return err
			}
			if preview.TotalReplacements == 0 {
				// Not "No matches" when ANY in-scope spec went unsearched —
				// governed or unexplained alike: that reads as an all-clear over
				// a corpus the server skipped (#659; PR #677 review).
				if preview.SpecsScanned < preview.SpecsInScope {
					fmt.Fprintf(f.IOStreams.ErrOut, "No matches in the %d spec(s) searched — nothing replaced.\n", preview.SpecsScanned)
				} else {
					fmt.Fprintln(f.IOStreams.ErrOut, "No matches — nothing to replace.")
				}
				preview.DryRun = false
				return writeSpecReplaceReport(f, preview)
			}
			if maxSpecs > 0 && preview.SpecsChanged > maxSpecs {
				return exitcode.Newf(exitcode.Usage,
					"SEARCH_REPLACE_MAX_NODES_CHANGED: refusing to replace across %d spec(s): exceeds --max-specs=%d — narrow the scope with --prefix, or raise --max-specs",
					preview.SpecsChanged, maxSpecs)
			}
			if specDoor && (preview.Plan == nil || *preview.Plan == "") {
				return exitcode.Newf(exitcode.Error, "spec replacement preview returned no plan; refusing to apply")
			}
			if yes {
				fmt.Fprintf(f.IOStreams.ErrOut, "Replacing %d occurrence(s) across %d spec(s) (--yes)...\n",
					preview.TotalReplacements, preview.SpecsChanged)
			} else {
				_ = renderSpecReplaceReport(f.IOStreams.ErrOut, preview)
				prompt := fmt.Sprintf("Replace %d occurrence(s) across %d spec(s)? Changes are saved to version history.",
					preview.TotalReplacements, preview.SpecsChanged)
				if err := cmdutil.Confirm(f.IOStreams, yes, prompt); err != nil {
					return err
				}
			}

			dto, err := run(false, preview.Plan)
			if err != nil {
				return err
			}
			// Re-lint the specs we just rewrote and fold any findings into the
			// result — a bulk body rewrite can, e.g., desync an abstract from its
			// content (abstract-stale). Best-effort: a lint read error doesn't
			// undo a successful replace, so it's surfaced as a note, not an error.
			dto.Lint, dto.RelintError = relintChanged(cmd, client, dto.Results, f, memURN)
			dto.RelintStatus = "complete"
			if dto.RelintError != nil {
				dto.RelintStatus = "incomplete"
			}
			return writeSpecReplaceReport(f, dto)
		},
	}
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "memory ID or fully-qualified URN (defaults to the memory set by hadron spec use, then the active memory)")
	cmd.Flags().StringVar(&prefix, "prefix", "", "restrict to a citation prefix (that node + its descendants)")
	cmd.Flags().StringVar(&field, "field", "", "restrict to one field: content or abstract (default: both)")
	cmd.Flags().BoolVar(&useRegex, "regex", false, "treat <pattern> as a regular expression and <replacement> as a pattern ($1/$&)")
	cmd.Flags().BoolVar(&wordBoundary, "word-boundary", true, "match whole tokens only (ignored with --regex)")
	cmd.Flags().BoolVarP(&ignoreCase, "ignore-case", "i", false, "match case-insensitively")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview affected specs + match counts without writing")
	cmd.Flags().BoolVar(&yes, "yes", false, "skip the confirmation prompt (required in non-interactive use)")
	cmd.Flags().IntVar(&maxSpecs, "max-specs", 0, "refuse to apply if more than N specs would change (0 = no limit)")
	cmd.Flags().StringVar(&reason, "reason", "", "why this change was made (recorded in version history)")
	return cmd
}

// parseReplaceFields maps the --field flag to the server enum. Empty rewrites
// both content and abstract (the whole prose surface of a spec).
func parseReplaceFields(field string) ([]gen.NodeTextField, error) {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "":
		return []gen.NodeTextField{gen.NodeTextFieldContent, gen.NodeTextFieldAbstract}, nil
	case "content", "body":
		return []gen.NodeTextField{gen.NodeTextFieldContent}, nil
	case "abstract":
		return []gen.NodeTextField{gen.NodeTextFieldAbstract}, nil
	default:
		return nil, exitcode.Newf(exitcode.Usage, "unknown --field (valid: content, abstract, or omit for both)")
	}
}

func specReplaceFields(fields []gen.NodeTextField) []gen.SpecTextField {
	out := make([]gen.SpecTextField, 0, len(fields))
	for _, field := range fields {
		out = append(out, gen.SpecTextField(strings.ToLower(string(field))))
	}
	return out
}

// buildReplacePattern turns the CLI flags into the (oldText, regex) pair the
// server's searchReplaceInNodes wants. --regex passes the pattern through
// untouched — the server (a JS RegExp, not Go's RE2) is the source of truth for
// its validity, so a malformed pattern surfaces as the server's error rather
// than a Go/JS engine-mismatch false-reject here. Otherwise the literal is
// quoted, and (by default) wrapped in \b so only whole tokens match — sent as a
// regex because that is how word boundaries are expressed. --word-boundary=false
// is a plain literal replace.
func buildReplacePattern(pattern string, useRegex, wordBoundary bool) (oldText string, regex bool) {
	switch {
	case useRegex:
		return pattern, true
	case wordBoundary:
		// \b asserts a boundary between a word char ([A-Za-z0-9_]) and a non-word
		// char, so it is only meaningful next to a word char. Anchor each end only
		// when its outermost rune is a word char — otherwise a leading/trailing
		// non-word char (e.g. "@handle", "h-read-node!") would make \b fail to
		// match and the replace silently do nothing. The escaped form is valid in
		// the server's RegExp engine too. (Internal '-' in a token like
		// h-read-node is fine — only the outer boundaries are anchored.)
		out := regexp.QuoteMeta(pattern)
		r := []rune(pattern)
		if len(r) > 0 {
			if isWordRune(r[0]) {
				out = `\b` + out
			}
			if isWordRune(r[len(r)-1]) {
				out += `\b`
			}
		}
		return out, true
	default:
		return pattern, false
	}
}

// isWordRune reports whether r is a regex word character ([A-Za-z0-9_]) — the
// class \b is defined against.
func isWordRune(r rune) bool {
	return r == '_' ||
		(r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9')
}

// specReplaceDTO folds the server result into the citation-keyed shape.
func specReplaceDTO(r *gen.SearchReplaceInNodesSearchReplaceInNodesSearchReplaceResult) specReplaceResultDTO {
	dto := specReplaceResultDTO{
		SpecsScanned:      r.NodesScanned,
		SpecsChanged:      r.NodesChanged,
		TotalReplacements: r.TotalReplacements,
		DryRun:            r.DryRun,
		Results:           []specReplaceNodeDTO{},
	}
	for _, n := range r.Results {
		nd := specReplaceNodeDTO{Citation: n.Loc, NodeID: n.NodeId, Replacements: n.Replacements}
		for _, fres := range n.Fields {
			nd.Fields = append(nd.Fields, specReplaceFieldDTO{Field: string(fres.Field), Matches: fres.Matches})
		}
		dto.Results = append(dto.Results, nd)
	}
	sort.Slice(dto.Results, func(i, j int) bool { return dto.Results[i].Citation < dto.Results[j].Citation })
	return dto
}

// olderServerRefusesSpecDoor reports a server that cannot run the governed spec
// door on this selection: one without the mutation, or one older than
// hadron-server#6252 refusing a corpus past draft. It must be the whole answer:
// any other error beside it is reported, not stepped around.
func olderServerRefusesSpecDoor(err error) bool {
	return api.IsGraphQLValidationOnlyFor(err, "searchReplaceInSpecNodes", "SpecSearchReplaceInput") ||
		api.OnlyErrorCodes(err, "SEARCH_REPLACE_NOT_DRAFT")
}

func specDoorReplaceDTO(r *gen.SearchReplaceInSpecNodesSearchReplaceInSpecNodesSearchReplaceResult) specReplaceResultDTO {
	dto := specReplaceResultDTO{
		SpecsScanned: r.NodesScanned, SpecsSkipped: &r.NodesSkipped,
		SpecsChanged: r.NodesChanged, TotalReplacements: r.TotalReplacements,
		DryRun: r.DryRun, Plan: r.Plan, SpecDoor: true,
		Results: []specReplaceNodeDTO{},
	}
	skips := []specReplaceSkipDTO{}
	dto.Skips = &skips
	for _, n := range r.Results {
		if n == nil {
			continue
		}
		nd := specReplaceNodeDTO{Citation: n.Loc, NodeID: n.NodeId, Replacements: n.Replacements, Fields: []specReplaceFieldDTO{}}
		for _, field := range n.Fields {
			if field != nil {
				nd.Fields = append(nd.Fields, specReplaceFieldDTO{Field: string(field.Field), Matches: field.Matches})
			}
		}
		dto.Results = append(dto.Results, nd)
	}
	for _, skip := range r.Skips {
		if skip != nil {
			*dto.Skips = append(*dto.Skips, specReplaceSkipDTO{
				Citation: skip.Loc, NodeID: skip.NodeId,
				Reason: string(skip.Reason), Kinds: append([]string{}, skip.GovernedKinds...),
			})
		}
	}
	sort.Slice(dto.Results, func(i, j int) bool { return dto.Results[i].Citation < dto.Results[j].Citation })
	sort.Slice(*dto.Skips, func(i, j int) bool { return (*dto.Skips)[i].Citation < (*dto.Skips)[j].Citation })
	return dto
}

// relintChanged re-lints the specs a real replace rewrote, in a single bulk
// nodeBatch read (not a per-spec fetch loop), returning their findings sorted by
// citation. Best-effort: a read error or an unreadable spec is noted on stderr,
// never fatal — the replace already succeeded.
func relintChanged(cmd *cobra.Command, client graphql.Client, changed []specReplaceNodeDTO, f *cmdutil.Factory, memURN string) ([]lintFindingDTO, *string) {
	ids := make([]string, 0, len(changed))
	for _, c := range changed {
		if c.NodeID != "" {
			ids = append(ids, c.NodeID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	nodes, unavailable, err := api.CollectNodeBatch(ids, func(chunk []string) (*gen.NodeBatchNodeBatchNodeBatchResult, error) {
		resp, err := api.ReadNodeBatch(cmd.Context(), client, chunk, nil, nil)
		if err != nil {
			return nil, api.MapError(err)
		}
		if resp == nil {
			return nil, nil
		}
		return resp.NodeBatch, nil
	})
	if err != nil {
		message := "re-lint read failed; replacement succeeded, verify the rewritten specs with hadron spec lint"
		if api.IsNodeBatchEdgeCapRefusal(err) {
			message = err.Error()
		}
		fmt.Fprintf(f.IOStreams.ErrOut, "note: re-lint incomplete: %s\n", message)
		return nil, &message
	}
	if len(unavailable) > 0 {
		message := fmt.Sprintf("%d rewritten spec(s) unreadable; replacement succeeded, re-lint incomplete", len(unavailable))
		fmt.Fprintf(f.IOStreams.ErrOut, "note: %s\n", message)
		return nil, &message
	}
	remaining := make(map[string]bool, len(ids))
	for _, id := range ids {
		remaining[id] = true
	}
	for _, n := range nodes {
		if n != nil {
			delete(remaining, n.Id)
		}
	}
	if len(remaining) > 0 {
		message := "re-lint did not return every rewritten spec; replacement succeeded, re-lint incomplete"
		fmt.Fprintf(f.IOStreams.ErrOut, "note: %s\n", message)
		return nil, &message
	}
	var findings []lintFindingDTO
	for _, n := range nodes {
		if n == nil {
			continue
		}
		findings = append(findings, lintNode(nodeFromBatch(n), memURN)...)
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].Citation < findings[j].Citation })
	return findings, nil
}

func writeSpecReplaceReport(f *cmdutil.Factory, dto specReplaceResultDTO) error {
	return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
		return renderSpecReplaceReport(w, dto)
	})
}

func renderSpecReplaceReport(w io.Writer, dto specReplaceResultDTO) error {
	verb, suffix := "Replaced", "."
	if dto.DryRun {
		verb, suffix = "Would replace", " (dry run — nothing written)."
	}
	fmt.Fprintf(w, "%s %d occurrence(s) across %d of %d spec(s) scanned%s\n",
		verb, dto.TotalReplacements, dto.SpecsChanged, dto.SpecsScanned, suffix)
	renderUnsearchedNote(w, dto)
	if len(dto.Results) > 0 {
		t := output.NewTable(w, "CITATION", "REPLACEMENTS", "FIELDS")
		for _, n := range dto.Results {
			parts := make([]string, 0, len(n.Fields))
			for _, fr := range n.Fields {
				parts = append(parts, fmt.Sprintf("%s:%d", fr.Field, fr.Matches))
			}
			t.Row(output.SafeCell(n.Citation), fmt.Sprintf("%d", n.Replacements), output.SafeCell(strings.Join(parts, " ")))
		}
		if err := t.Flush(); err != nil {
			return err
		}
	}
	// Post-replace lint (real runs only).
	if !dto.DryRun {
		if dto.RelintStatus == "incomplete" {
			fmt.Fprintln(w, "⚠ re-lint incomplete (replacement succeeded)")
		} else if len(dto.Lint) == 0 {
			fmt.Fprintln(w, "✓ re-lint clean")
		} else {
			fmt.Fprintf(w, "\n⚠ re-lint found %d issue(s) in the rewritten spec(s):\n", len(dto.Lint))
			lt := output.NewTable(w, "CITATION", "SEVERITY", "RULE", "MESSAGE")
			for _, fnd := range dto.Lint {
				lt.Row(output.SafeCell(fnd.Citation), fnd.Severity, fnd.Rule, output.SafeCell(fnd.Message))
			}
			if err := lt.Flush(); err != nil {
				return err
			}
		}
	}
	return nil
}

// isGovernedKind reports whether a node is of a kind the server's bulk replace
// skips: a runnable task, or a spec or review by role (cor:acl:130:01). This is
// the mapping the client already holds to route writes (api.SpecNodeRole,
// api.ReviewNodeRole); it is used here only to EXPLAIN a count, never to
// refuse, so a kind the server later un-governs costs an inaccurate note, not
// a blocked command.
func isGovernedKind(role *string, isRunnable *bool) bool {
	if isRunnable != nil && *isRunnable {
		return true
	}
	return api.RoleInFamily(role, api.SpecNodeRole) || api.RoleInFamily(role, api.ReviewNodeRole)
}

// renderUnsearchedNote says which specs in scope the server did not search, so
// a zero is never mistaken for "the text is not there" (#659). Governed specs
// are named as the cause, by rule; any remainder is reported as unexplained
// rather than attributed to a cause the CLI cannot see.
func renderUnsearchedNote(w io.Writer, dto specReplaceResultDTO) {
	if dto.SpecDoor {
		skipped := 0
		if dto.SpecsSkipped != nil {
			skipped = *dto.SpecsSkipped
		}
		if skipped > 0 {
			fmt.Fprintf(w, "note: %d of %d spec(s) in scope were protected and NOT searched by the spec door.\n", skipped, dto.SpecsInScope)
			for _, skip := range *dto.Skips {
				fmt.Fprintf(w, "  %s: %s", skip.Citation, skip.Reason)
				if len(skip.Kinds) > 0 {
					fmt.Fprintf(w, " (%s)", strings.Join(skip.Kinds, ", "))
				}
				fmt.Fprintln(w)
			}
		}
		if other := dto.SpecsInScope - skipped - dto.SpecsScanned; other > 0 {
			fmt.Fprintf(w, "note: %d more spec(s) in scope were not searched by the server.\n", other)
		}
		return
	}
	if dto.SpecsGoverned > 0 {
		fmt.Fprintf(w, "note: %d of %d spec(s) in scope are governed and were NOT searched — bulk replace skips governed nodes (cor:acl:130:02). "+
			"Find the text in them with `hadron spec grep`, and change it with `hadron spec edit`.\n",
			dto.SpecsGoverned, dto.SpecsInScope)
	}
	if other := dto.SpecsInScope - dto.SpecsGoverned - dto.SpecsScanned; other > 0 {
		fmt.Fprintf(w, "note: %d more spec(s) in scope were not searched by the server, for a reason it does not report.\n", other)
	}
}
