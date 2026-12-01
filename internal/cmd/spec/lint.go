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

type lintReadFindingDTO struct {
	lintFindingDTO
	Governed *bool `json:"governed"`
}

const (
	sevError   = "error"
	sevWarning = "warning"
	sevInfo    = "info"
)

// abstractSoftMax is the corpus-convention upper bound on a spec abstract, in
// characters. It is deliberately well below the server's generic 2000-char cap
// (spec 031) but far above the 1000 originally proposed in #347: measured
// against the production embedding model (nomic-embed-text-v1.5), retrieval
// quality is a broad plateau from roughly 700 to 1700 characters, and only
// past ~2400 does added length measurably cost anything. 1600 marks the top of
// that plateau — the point where more text has stopped paying for itself —
// rather than an optimum. See docs/plans/spec-abstract-length.md.
const abstractSoftMax = 1600

// abstractHardMax is the server's cap (spec 031), past which a write is
// REJECTED with NodeAbstractTooLongError. The lint knew this number only in
// prose until #539 — it warned identically at 1601 and at 1990, so the wall
// arrived at write time with no warning that it was close.
//
// It is not this repo's number to choose: it is one constant on the server,
// documented identically across the SDL and both MCP tool schemas. Mirrored
// here only so the lint can report DISTANCE to it.
const abstractHardMax = 2000

var supersededWord = regexp.MustCompile(`(?i)\bsuperseded\b`)

// abstractTightHeadroom is how little room left counts as "you cannot edit this
// abstract any more" — roughly one sentence.
//
// The comparison is STRICTLY less than, so an abstract with exactly this much
// headroom does not escalate. The prose says "fewer than" rather than "inside
// the last N" for that reason (@copilot on #565): the second reads as inclusive
// and disagreed with the code at exactly one length.
//
// Below it the finding escalates, because the remedy changes. Comfortably past
// the soft bound, "distill it" is right. A sentence from the hard cap, distilling
// is the WRONG advice: on a spec whose sentences are all on-subject, cutting one
// drops a contract, and the real problem is that the node carries too much. That
// is a supersede-level split, which is a decision rather than an edit.
const abstractTightHeadroom = 150

func newCmdLint(f *cmdutil.Factory) *cobra.Command {
	var memory, product, module, prefixFlag string
	var all, strict, unwired, frame bool
	cmd := &cobra.Command{
		Use:     "lint [<citation>]",
		Aliases: []string{"check", "validate"},
		Short:   "Check specs' structure and stability rules",
		Long: fmt.Sprintf(`Validate one spec, a subtree, a product, a module, or the whole
corpus against the structural and stability rules. Lint is structural: it
checks content sections for the Hadron platform corpus (or with --frame),
reading type templates from hrn:mem:hadronmemory.com:specs-engineer-system.
Unreadable or malformed templates fail the check; no template lists are cached
or copied into the CLI. Other corpora retain their own structural checks. It
does not judge factual correctness or replace the independent spec review.
Outside the platform corpus or explicit --frame, it does not check a spec's content sections, which depend on its type.
Content checks live in each corpus's own authoring framework — its review
checks and review tasks (for the Hadron platform corpus,
hrn:mem:hadronmemory.com:specs-engineer-system).
Names may be human-readable; they need not start with the citation.

Governance requires a "spec" or "spec.*" role. A "spec" tag alone gets only
warning "not-governed", with no spec-shape checks; JSON adds governed: false.
Use hadron node update <node-urn> --role spec to enter governance. A node
that already has another governed role (review) is refused by that command
(one governed kind at a time): the warning says so instead, and changing the
existing role needs deliberate review. Lint never clears it.
This changes the role; lint itself writes nothing.
Without --strict this warning leaves the exit code unchanged.

Scope is one of: a single <citation> argument, --prefix <citation-prefix> (that
node plus its descendants — e.g. one feature and its rules), --product
<ppp>, --module <mmm> (optionally within --product), or --all. Errors
(structural/stability violations) exit with code 5; --strict promotes warnings
to errors too.

Rule abstract-length warns above ~%d characters. That is a ceiling, not
a target: retrieval holds up across roughly 700-1700 characters, so a long
abstract is only worth shortening once it has stopped being about one
subject. Off-topic sentences dilute the embedding far more than length.

The finding always reports the headroom left before the server's %d-character
HARD cap, and escalates to an error with fewer than %d characters of it. What
the cap rejects depends on the length: below it, an edit that grows the abstract
past the remaining headroom; at exactly it, any edit that lengthens the abstract
(an equal-length rewrite still succeeds); past it — legacy data only — any
update that REPLACES the abstract without bringing it back within the cap, while
an update that leaves the abstract alone, such as a body-only edit, still succeeds. Supersede now replaces the
abstract too; use a shorter --summary if its retirement lead would exceed the cap.

Distilling is the wrong remedy in all three: on a spec whose sentences are all
on-subject, cutting one drops a contract. What to do instead depends on the
TIER. On a rule or flow it is a granularity signal and the fix is a
supersede-level split. On a product, module or feature the abstract is an INDEX
of its children, so carrying many subjects is its job and a split is not even
available — it cannot move the children, because a citation is never renumbered
(an unminted one can, with "spec renumber", but routing is still the fix).
There, length means the abstract is restating its children instead of routing to
them, and the fix is to rewrite it as one clause per child.

A spec at any loc owes no parent, contract or index: the legacy tier checks
(parent-exists, toc-edge, inheritance-edge, index-incomplete) are removed. So is
the old content rubric: a missing abstract, a missing "what invalidates"
statement, a missing data.version, an unreplaced scaffold body and the
placeholder-contract exemption are no longer generic findings, at any loc.
The platform frame adds its own abstract requirement and 1,600-character
ceiling as errors, without restoring the old generic rubric.

--unwired is the repair report for specs whose edges were never written (a
create that failed half way). It looks only at legacy-grammar citations
and reports, as info, each edge legacy "spec new" (--product/--module/
--feature) plans that the spec lacks: the table-of-contents edge to its parent
and the inheritance edge to its contract, each when that target exists. Every
finding prints the exact command that adds the edge ("spec link", or "edge
create" when the target is not a spec); lint itself writes nothing. Info never fails --strict: a spec created at a loc on purpose, with no
edges, is not an error.

In a DRAFT corpus (one with no minted node yet), a reserved placeholder is
reported once as "placeholder" instead of being linted, and a
reference to a spec that doesn't exist or is only a placeholder is reported as
"unresolved-reference" at the citing spec. Both are warnings: "spec mint" is
the gate that refuses them. Reference pages (20 rows) are fully collected
before lint decides; a failed page fails the command without partial findings.
A server too old to serve these pages fails lint as a version mismatch (exit
2): the CLI never reads the whole list in one call, and never skips the check.
Pages are not a cross-request snapshot.

Two content checks come from the server, not the CLI: a Rule spec with no
"Why We Need This Rule" section (or an empty one) is an error
(rule-why-missing, rule-why-empty), and a sentence that restricts something
(excluded, never, refused, only, must not, hidden...) with no reason in its
paragraph (because, so that, since, why, or a link to a ruling or a Why
section) is a WARNING (limit-without-reason) naming the sentence. Warnings never
fail a run unless --strict. The rest of the report is computed here, so one
report mixes both. A server without Node.specLint cannot run these two; lint
then says so in an info finding (spec-lint-unavailable) instead of reporting a
clean result, and everything else still runs.`, abstractSoftMax, abstractHardMax, abstractTightHeadroom),
		Example: `  hadron spec lint msg:010:02 -m hrn:mem:micromentor.org:platform-specs
  hadron spec lint --prefix msg:010 -m hrn:mem:micromentor.org:platform-specs
  hadron spec lint --module msg -m hrn:mem:micromentor.org:platform-specs
  hadron spec lint --product cli -m hrn:mem:hadronmemory.com:platform-specs
  hadron spec lint --all -m hrn:mem:micromentor.org:platform-specs --strict`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Addresses are validated (and a prefix trimmed) before any
			// request, as on every other spec command (@codex, @copilot on #710).
			prefixFlag, err := validateSpecPrefix(prefixFlag, cmd.Flags().Changed("prefix"))
			if err != nil {
				return err
			}
			if len(args) == 1 {
				// Keep the normalized loc: the trimmed value is the one fetched,
				// or a padded argument passes here and is not found there
				// (@codex, @copilot on #710).
				loc, verr := validateSpecLoc(args[0])
				if verr != nil {
					return verr
				}
				args[0] = loc
			}
			if err := lintScopeError(len(args) == 1, prefixFlag, product, module, all); err != nil {
				return err
			}

			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			memURN, err := specMemoryURN(f, cmd, client, memory)
			if err != nil {
				return err
			}

			var nodes []specNode
			var corpus bool
			switch {
			case len(args) == 1:
				n, err := fetchSpecNode(cmd, client, memURN, args[0])
				if err != nil {
					return err
				}
				sn := nodeFromGQL(n)
				// The single-ref read COMPILES Mustache templates while
				// abstractOriginHash is over the source, so the abstract checks
				// cannot run on this body (PR #587 review, @copilot). Rather
				// than lose them for the single-citation form — the interactive
				// one, and the one the issue was filed from — re-read the SAME
				// node through the batch, which returns the body raw. One extra
				// call for one node, and only when a comparison is possible.
				if raw, rerr := rawSpecBody(cmd, client, n.Id); rerr == nil && raw != nil {
					sn.Content = raw
					sn.ContentIsRaw = true
				}
				nodes = []specNode{sn}
			case prefixFlag != "":
				// A citation prefix — that node plus its descendants (one feature
				// and its rules, a module, etc.). Mirrors `spec get --prefix`;
				// linted as a corpus so the cross-node checks run.
				nodes, err = scanPrefixDetail(cmd, client, memURN, prefixFlag)
				if err != nil {
					return err
				}
				if len(nodes) == 0 {
					return exitcode.Newf(exitcode.NotFound, "no specs found under the prefix (the value given is not shown)")
				}
				corpus = true
			case product != "" || module != "":
				if product != "" && !reModule.MatchString(product) {
					return exitcode.Newf(exitcode.Usage, "--product must be 3 lowercase letters")
				}
				if module != "" && !reModule.MatchString(module) {
					return exitcode.Newf(exitcode.Usage, "--module must be 3 lowercase letters")
				}
				prefix := module
				if product != "" {
					prefix = Citation{Product: product, Module: module}.Format()
				}
				nodes, err = scanPrefixDetail(cmd, client, memURN, prefix)
				if err != nil {
					return err
				}
				// A bare --module finds nothing in a product-rooted corpus because
				// the loc is <product>:<module>. Rather than dead-end, infer the
				// product when the memory declares exactly one; list them when it's
				// ambiguous (issue #99 item 4).
				if len(nodes) == 0 && product == "" {
					products, derr := discoverProducts(cmd, client, memURN)
					if derr != nil {
						return derr
					}
					switch len(products) {
					case 1:
						product = products[0]
						prefix = Citation{Product: product, Module: module}.Format()
						fmt.Fprintf(f.IOStreams.ErrOut, "note: inferred --product %s (the memory's only product)\n", product)
						nodes, err = scanPrefixDetail(cmd, client, memURN, prefix)
						if err != nil {
							return err
						}
					case 0:
						// A flat (or empty) corpus has no product to infer — the
						// module simply isn't here. Fail loudly without the
						// misleading "scope with --product" hint.
						return exitcode.Newf(exitcode.NotFound, "no specs found under the product or module (the value given is not shown)")
					default:
						return exitcode.Newf(exitcode.Usage,
							"the module (the value given is not shown) is ambiguous — the memory declares multiple products (%s); scope with --product <ppp>",
							strings.Join(products, ", "))
					}
				}
				// Reachable only with product set (given, or inferred above), so
				// no "scope with --product" hint is warranted here.
				if len(nodes) == 0 {
					return exitcode.Newf(exitcode.NotFound, "no specs found under the product or module (the value given is not shown)")
				}
				corpus = true
			case all:
				nodes, err = scanAllSpecsDetail(cmd, client, memURN)
				if err != nil {
					return err
				}
				corpus = true
			default:
				return exitcode.Newf(exitcode.Usage, "specify a <citation>, --prefix <citation>, --product <ppp>, --module <mmm>, or --all")
			}

			// Unknown/non-node findings have no governance fact to assert.
			governanceByLoc := map[string]bool{}
			for _, n := range nodes {
				if !n.Unavailable {
					governanceByLoc[n.Loc] = isGovernedSpec(n.Role)
				}
			}
			// Report tag-only candidates, but never run spec/corpus/draft rules on them.
			ungovernedFindings := []lintFindingDTO{}
			frameUngoverned := []specNode{}
			governedOrMalformed := make([]specNode, 0, len(nodes))
			for _, n := range nodes {
				if !n.Unavailable && isTagOnlySpec(n.Tags, n.Role) {
					ungovernedFindings = append(ungovernedFindings, lintReadNode(n, memURN)...)
					if frameH1.MatchString(derefStr(n.Content)) {
						frameUngoverned = append(frameUngoverned, n)
					}
					continue
				}
				governedOrMalformed = append(governedOrMalformed, n)
			}
			nodes = governedOrMalformed

			// Draft corpora (hadron-server#1447, cli#777 slice 2). One state read;
			// only a DRAFT is scanned for placeholders and unresolved references.
			// A placeholder is a reserved citation, not a malformed spec, so it
			// is reported once as `placeholder` instead of tripping the rules an
			// empty body would; the linted set keeps every scoped loc so an
			// unresolved reference FROM a placeholder is still in scope.
			memRef := cmdutil.CanonicalMemoryRef(memURN)
			draft, err := loadDraftInfo(cmd.Context(), client, memRef, "")
			if err != nil {
				return err
			}

			scoped := len(nodes)
			nodes, placeholders, inScope := partitionDraftLintNodes(nodes, draft)

			findings := []lintFindingDTO{}
			if corpus {
				findings = lintCorpus(nodes, memURN)
			} else {
				for _, n := range nodes {
					findings = append(findings, lintNode(n, memURN)...)
				}
			}
			// A spec corpus leans on the abstract being embedded for semantic
			// `spec find`; warn once if the memory has no vector index (#42).
			if vw := vectorIndexWarning(cmd, client, memURN); vw != nil {
				findings = append(findings, *vw)
			}
			if frame || cmdutil.CanonicalMemoryRef(memURN) == "hrn:mem:hadronmemory.com:specs" {
				extra, err := lintFrames(cmd, client, memURN, append(append([]specNode{}, nodes...), frameUngoverned...))
				if err != nil {
					return err
				}
				findings = append(findings, extra...)
			}
			// The server's two content checks (#3127): relayed, never recomputed.
			serverFs, err := serverLintFindings(cmd.Context(), client, nodes)
			if err != nil {
				return err
			}
			findings = append(findings, serverFs...)
			findings = append(findings, ungovernedFindings...)
			findings = append(findings, placeholders...)
			if draft.Draft {
				unresolved, err := unresolvedFindings(cmd.Context(), client, memRef, inScope)
				if err != nil {
					return err
				}
				findings = append(findings, unresolved...)
			}
			if unwired {
				fs, err := unwiredFindings(nodes, memURN, specLocExists(cmd, client, memURN, inScope, nodes))
				if err != nil {
					return err
				}
				findings = append(findings, fs...)
			}

			if strict {
				for i := range findings {
					if findings[i].Severity == sevWarning {
						findings[i].Severity = sevError
					}
				}
			}

			hasError := false
			for _, fnd := range findings {
				if fnd.Severity == sevError {
					hasError = true
					break
				}
			}

			report := make([]lintReadFindingDTO, 0, len(findings))
			for _, finding := range findings {
				var governed *bool
				if known, ok := governanceByLoc[finding.Citation]; ok {
					governed = &known
				}
				report = append(report, lintReadFindingDTO{lintFindingDTO: finding, Governed: governed})
			}
			if err := output.Write(f.IOStreams, f.JSON, report, func(w io.Writer) error {
				if len(findings) == 0 {
					fmt.Fprintf(w, "✓ %d spec(s) OK\n", scoped)
					return nil
				}
				t := output.NewTable(w, "CITATION", "SEVERITY", "RULE", "MESSAGE")
				for _, fnd := range findings {
					msg := fnd.Message
					if fnd.Line != nil {
						msg = fmt.Sprintf("line %d: %s", *fnd.Line, msg)
					}
					if fnd.Sentence != "" && !strings.Contains(msg, fnd.Sentence) {
						msg += ": " + fnd.Sentence
					}
					t.Row(output.SafeCell(fnd.Citation), fnd.Severity, fnd.Rule, output.SafeCell(msg))
				}
				return t.Flush()
			}); err != nil {
				return err
			}
			if hasError {
				return exitcode.Silent(exitcode.Conflict)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&frame, "frame", false, "also check the platform authoring frame, reading type templates from specs-engineer-system (automatic for hadronmemory.com:specs)")
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "memory ID or fully-qualified URN (defaults to the memory set by hadron spec use, then the active memory)")
	cmd.Flags().StringVar(&prefixFlag, "prefix", "", "lint every spec under this citation prefix (that node + its descendants, e.g. a feature: msg:010)")
	cmd.Flags().StringVar(&product, "product", "", "lint every spec under this product")
	cmd.Flags().StringVar(&module, "module", "", "lint every spec under this module (optionally within --product)")
	cmd.Flags().BoolVar(&all, "all", false, "lint every spec in the memory")
	cmd.Flags().BoolVar(&strict, "strict", false, "treat warnings as errors")
	cmd.Flags().BoolVar(&unwired, "unwired", false, "also report (as info) each legacy-citation spec missing an edge legacy spec new plans, with the command that adds it")
	return cmd
}

// partitionDraftLintNodes keeps unreadable listed nodes in the lint set even
// when the separate placeholder scan reports the same citation. The failed
// detail read is an error, not a placeholder warning.
func partitionDraftLintNodes(nodes []specNode, draft draftInfo) ([]specNode, []lintFindingDTO, map[string]bool) {
	inScope := map[string]bool{}
	var placeholders []lintFindingDTO
	written := make([]specNode, 0, len(nodes))
	for _, n := range nodes {
		inScope[n.Loc] = true
		if !n.Unavailable && draft.Placeholders[n.Loc] {
			placeholders = append(placeholders, placeholderFinding(n.Loc))
			continue
		}
		n.InDraft = draft.Draft
		written = append(written, n)
	}
	return written, placeholders, inScope
}

// lintScopeError enforces that exactly one scope selector is used: a positional
// <citation>, --prefix, --product/--module, or --all are mutually exclusive.
// Returns a usage error describing the conflict, or nil when the combination is
// valid (including the no-scope case, which the RunE switch's default handles).
func lintScopeError(hasCitationArg bool, prefixFlag, product, module string, all bool) error {
	if hasCitationArg && (product != "" || module != "" || all || prefixFlag != "") {
		return exitcode.Newf(exitcode.Usage, "a <citation> argument cannot be combined with --prefix/--product/--module/--all")
	}
	if prefixFlag != "" && (product != "" || module != "" || all) {
		return exitcode.Newf(exitcode.Usage, "--prefix cannot be combined with --product/--module/--all")
	}
	if all && (product != "" || module != "") {
		return exitcode.Newf(exitcode.Usage, "--all cannot be combined with --product/--module")
	}
	return nil
}

// lintReadNode distinguishes legacy candidates from law for the lint command.
// Other consumers (get/mint compatibility checks) retain lintNode's behavior.
func lintReadNode(n specNode, memURN string) []lintFindingDTO {
	if !n.Unavailable && isTagOnlySpec(n.Tags, n.Role) {
		ref := cmdutil.NodeURN(memURN, n.Loc)
		if ref == "" {
			ref = specNodeRef(memURN, n.Loc)
		}
		return []lintFindingDTO{{Citation: n.Loc, Rule: "not-governed", Severity: sevWarning, Message: "spec tag alone is not governed; " + governanceRemedy(cmdutil.ShellQuote(ref), n.Role)}}
	}
	return lintNode(n, memURN)
}

// lintNode runs the per-node rules and returns findings tagged with the
// node's citation. There is no content rubric at any depth (#708); the soft
// abstract-length advisory is the only check still tiered by legacy depth.
func lintNode(n specNode, memURN string) []lintFindingDTO {
	var fs []lintFindingDTO
	if cmdutil.CanonicalMemoryRef(memURN) == "hrn:mem:hadronmemory.com:specs" {
		fs = append(fs, frameBasics(n)...)
	}
	add := func(rule, sev, msg string) {
		fs = append(fs, lintFindingDTO{Citation: n.Loc, Rule: rule, Severity: sev, Message: msg})
	}
	if n.Unavailable {
		add("unavailable", sevError, "node was listed by the corpus scan but could not be read")
		return fs
	}

	// #708: a loc outside the legacy numbering is valid, so there is no
	// `loc-shape` finding any more (@copilot on #710: `spec get` and a replace
	// re-lint reported one for every such spec). ParseCitation only decides
	// whether the legacy tier rules below apply at all.
	c, err := ParseCitation(n.Loc)

	// #527: put every URN example's decomposition on screen, beside the prose
	// that claims a shape. Advisory only — see lint_urn.go for why this rule
	// must never gate, and for what it deliberately refuses to answer.
	//
	// ABOVE the legacy-tier early return, deliberately (@copilot, PR
	// #632). A product or module header is where a grammar gets EXPLAINED, so
	// it is more likely to carry worked URN examples than a leaf rule is — and
	// cor:urn, the module this whole issue came from, is exactly such a node.
	// Only the unavailable-node return stays above this: a body nobody could
	// read has no examples to scan.
	if n.Content != nil {
		for _, u := range lintURNExamples(*n.Content, memURN) {
			add(u.Rule, u.Severity, u.Message)
		}
	}
	if n.NodeType != "info" {
		add("nodetype-info", sevError, fmt.Sprintf("nodeType must be \"info\", got %q", n.NodeType))
	}
	// A governed spec role is a complete corpus marker (#684). Legacy
	// tag-only specs still pass, but a node with neither marker is malformed.
	if !hasTag(n.Tags, "spec") && !api.RoleInFamily(n.Role, api.SpecNodeRole) {
		add("tag-spec", sevError, `missing "spec" tag or spec-family role`)
	}

	// #545. A UNIVERSAL check, above the tier early-returns: one field having
	// absorbed another is corruption at any level, and a header node can be
	// corrupted exactly as a rule can. Error, not warning — the absorbed field
	// may be the only copy of what it held, so this must fail a corpus run
	// rather than accumulate in a warning list somebody skims.
	//
	// Reported per FIELD: knowing it is the abstract rather than the body is
	// what tells an author which one swallowed the other, and it is the first
	// thing they need before touching either.
	for _, field := range []struct {
		name string
		text *string
	}{{"abstract", n.Abstract}, {"body", n.Content}} {
		if field.text == nil {
			continue
		}
		if leaked := leakedMarkers(*field.text); len(leaked) > 0 {
			add("serialization-leak", sevError, fmt.Sprintf(
				"%s contains writing-tool markup (%s) — a field has absorbed another, and the absorbed one may be the only copy; recover it before editing, and do NOT truncate at the marker",
				field.name, strings.Join(leaked, ", ")))
		}
	}

	// THE HARD CAP BINDS EVERY TIER, so it is evaluated before the header early
	// return (@codex on #565). A module or feature abstract a sentence from the
	// cap is as unwritable as a rule's, and returning here reported neither the
	// headroom nor the fact that a replacement would be rejected. Only the
	// ADVISORY soft bound tiers down.
	if abstractWritten(n.Abstract) {
		if l := abstractLength(n.Abstract); abstractNearCap(l) {
			add("abstract-length", sevError, nearCapMessage(l, n.Name, c, err == nil, n.InDraft))
		}
	}

	retirementAbstract := strings.TrimSpace(derefStr(n.Abstract))
	if hasTag(n.Tags, supersededTag) && !supersededWord.MatchString(retirementAbstract) && !strings.HasPrefix(retirementAbstract, "RESCINDED (") && !strings.HasPrefix(retirementAbstract, "WITHDRAWN (") {
		add("superseded-abstract", sevWarning, "spec is tagged superseded but its abstract does not mention supersession or carry a RESCINDED/WITHDRAWN lead; repair the retirement abstract")
	}

	// ABSTRACT VERIFICATION (#335), above the tier early-return: a module or
	// feature abstract drifts from its body exactly as a rule's does, and the
	// abstract is the RAG RETRIEVAL SURFACE — an agent asking the corpus a
	// question gets the abstract, so a stale one answers authoritatively and
	// wrongly. The instance that prompted the issue had `cor:urn:010:01`'s body
	// saying v2 is emitted while its abstract said the platform "still EMITS
	// v1"; `spec lint` reported OK, and the MCP node read had been printing
	// `Source: abstract-stale` on the same node all along.
	//
	// The signal was already on the wire and thrown away: both GetNode and
	// NodeBatch select abstractOriginHash, so every lint run already paid for
	// it. (#306 has since put it in `node get --json` too, so a reader can
	// check one node without dropping to `hadron api`.)
	//
	// WARNING, not error, and the ratio is the argument: 176 of 264 spec nodes
	// were stale when this was measured. Stale means the body MOVED since the
	// abstract was fingerprinted — not that the abstract is wrong — so at 67%
	// an error would make `--all` permanently red and `--strict` unusable, the
	// same reasoning that made preflight's route-label-phrasing a warning
	// (#328).
	switch abstractVerification(n) {
	case abstractStale:
		add("abstract-stale", sevWarning, fmt.Sprintf(
			"the body has changed since the abstract was written (abstractOriginHash %s, content hash %s) — "+
				"a hash comparison, NOT proof the abstract is wrong; re-read it, and re-save it to clear this",
			*n.AbstractOriginHash, contentHash(*n.Content)))
	case abstractUnverified:
		// #1128, and it is the half the issue got wrong. Its proposal says a
		// null hash is "pre-spec-032, not a finding" — but the contract was
		// refreshed since: NULL on a node that has BOTH an abstract and content
		// means the abstract was written before the body existed and has never
		// been checked against it, which "reads as unverified, not as
		// verified". Null is only clean with no abstract, or no content for it
		// to describe. Reporting it as healthy is the reading that let this sit.
		add("abstract-unverified", sevWarning,
			"the abstract has never been checked against this body — it was written before the content existed and "+
				"carries no fingerprint (server #1128), so it is unverified rather than verified; re-save the abstract to fingerprint it")
	}

	if err != nil || c.Level() < 3 {
		return fs
	}

	// #708, Holger's ruling (#1681): the old content rubric is gone. No
	// mandatory abstract, "What invalidates" statement, data.version or
	// scaffold-body check, at any loc or depth — the sections a spec needs
	// differ by its type, so no one rule is right, and a spec written the
	// sanctioned way (specs:tasks:write-spec) failed it. Type-specific checks
	// return with spec roles (cli#684); until then each corpus's authoring
	// framework does them (cli#812). What stays is structural: every check
	// above, and the soft abstract-length advisory below, unchanged.
	if abstractWritten(n.Abstract) {
		if l := abstractLength(n.Abstract); l > abstractSoftMax && !abstractNearCap(l) {
			// The SOFT range only. The near-cap finding is raised earlier, above
			// the header early return, because the server's cap binds a module or
			// feature abstract exactly as it binds a rule's (@codex on #565) — the
			// advisory soft bound is what tiers down, not the wall.
			//
			// Length itself is a weak lever — an on-topic abstract costs almost
			// nothing up to the server's cap — so this is advisory even at the rule
			// tier, and info-level for flows. What actually dilutes the vector is
			// off-topic material, which the message points at.
			sev := sevWarning
			if c.Level() == 4 {
				sev = sevInfo
			}
			add("abstract-length", sev, fmt.Sprintf(
				"abstract is %d chars, %s of headroom before the %d-char hard cap — past ~%d added length stops paying for itself; distill it, and check every sentence is still about this spec (off-topic sentences dilute the vector far more than length does)",
				l, plural(abstractHardMax-l, "char"), abstractHardMax, abstractSoftMax))
		}
	}
	// #708: no `toc-edge` — a legacy-shaped loc no longer implies a parent
	// it must link to.
	return fs
}

// lintCorpus runs the per-node rules on every node plus the cross-node
// checks that hold at any loc (duplicate locs). The legacy tier obligations —
// a parent must exist, a node must inherit its tier's contract, an index must
// list its children — are gone (#708), and so is the flat/product
// `mixed-arity` warning (#709): `spec new <loc>` creates a spec with no
// parent or contract on purpose, and a memory no longer has a scheme.
// memURN is passed through to the per-node rules.
func lintCorpus(nodes []specNode, memURN string) []lintFindingDTO {
	fs := []lintFindingDTO{}
	locCount := map[string]int{}
	for _, n := range nodes {
		fs = append(fs, lintNode(n, memURN)...)
		locCount[n.Loc]++
	}

	dupReported := map[string]bool{}
	for _, n := range nodes {
		if n.Unavailable {
			continue
		}
		if locCount[n.Loc] > 1 && !dupReported[n.Loc] {
			dupReported[n.Loc] = true
			fs = append(fs, lintFindingDTO{Citation: n.Loc, Rule: "duplicate-loc", Severity: sevError, Message: "duplicate citation — two nodes share this loc"})
		}
	}
	fs = append(fs, productCodeFindings(nodes)...)
	return fs
}

var reProductLike = regexp.MustCompile(`^[a-z]+$`)

// productCodeFindings warns once per product code that the allocator cannot
// serve (#1147). `spec new` without an explicit loc numbers from a 3-letter
// product code, so a product-rooted corpus under any other code lints clean
// today and fails only at allocation. A corpus counts as product-rooted only
// when a loc reads <code>:<module>[:<feature>…] with a well-formed 3-letter
// module tail; short freeform locs are not flagged. Advisory: explicit locs
// still work, and the exit status is unchanged without --strict.
func productCodeFindings(nodes []specNode) []lintFindingDTO {
	var fs []lintFindingDTO
	seen := map[string]bool{}
	for _, n := range nodes {
		head, tail, ok := strings.Cut(n.Loc, ":")
		if !ok || !reProductLike.MatchString(head) || reModule.MatchString(head) || seen[head] {
			continue
		}
		if c, err := ParseCitation(tail); err != nil || c.Product != "" {
			continue
		}
		seen[head] = true
		fs = append(fs, lintFindingDTO{
			Citation: head, Rule: "product-code", Severity: sevWarning,
			Message: fmt.Sprintf("product code %q is not 3 lowercase letters — automatic numbering (`spec new` without an explicit loc) cannot serve this corpus; explicit locs still work", head),
		})
	}
	return fs
}

// vectorIndexWarning returns a memory-level warning when the target memory has
// no vector index: its spec abstracts are not embedded, so semantic `spec find`
// silently degrades to keyword search and the abstract — the documented RAG
// retrieval surface every spec must carry — isn't actually serving retrieval
// (issue #42). Best-effort: the node scan already proved the memory reachable,
// so a failed lookup skips the check rather than failing the lint.
func vectorIndexWarning(cmd *cobra.Command, client graphql.Client, memURN string) *lintFindingDTO {
	memID, _, err := resolveSpecMemoryID(cmd, client, memURN)
	if err != nil {
		return nil
	}
	resp, err := gen.GetMemory(cmd.Context(), client, memID)
	if err != nil || resp.Memory == nil || resp.Memory.VectorIndexEnabled {
		return nil
	}
	return &lintFindingDTO{
		Citation: "(memory)",
		Rule:     "vector-index",
		Severity: sevWarning,
		Message:  "memory has no vector index — spec abstracts are not embedded and semantic `spec find` degrades to keyword search",
	}
}

func sortedStringKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- small predicates ----

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

// abstractWritten reports whether the abstract carries any text at all,
// placeholder included — what the LENGTH checks gate on. They used to gate on
// abstractPresent, which reads a placeholder as absent; that was harmless while
// the rubric's `abstract` rule flagged placeholders, and after #708 it would
// have left a long placeholder abstract with no finding at all (@copilot on
// #728). The server's cap counts every character, placeholder or not.
func abstractWritten(a *string) bool {
	return a != nil && strings.TrimSpace(*a) != ""
}

func abstractPresent(a *string) bool {
	if a == nil {
		return false
	}
	s := strings.TrimSpace(*a)
	return s != "" && !strings.Contains(s, abstractPlaceholder)
}

// abstractLength counts the abstract as the SERVER counts it against its
// 2000-char cap — which is not what this function used to do, twice over
// (@codex on #565, verified against hadron-server `origin/main` 6968543,
// `normalizeAbstract` in src/mcp/server.ts):
//
//		if (raw.length > 2000) throw new NodeAbstractTooLongError(raw.length);
//		if (raw.trim() === '') return null;
//		return raw;
//
//	 1. The cap is checked on the RAW value, BEFORE the whitespace-only collapse,
//	    and a non-empty value "persists untrimmed so intentional surrounding
//	    whitespace on real paragraphs is lossless". This used to TrimSpace first,
//	    so an abstract carrying the final newline `--abstract-file` preserves was
//	    reported with one character more headroom than it has — and #539 exists
//	    precisely so that number can be trusted.
//	 2. JavaScript's `.length` is UTF-16 CODE UNITS, not runes. Every character a
//	    spec corpus actually carries (Latin, em-dashes, arrows) is one of each, so
//	    this only diverges above the BMP — but the old comment claimed to match
//	    the server and did not, which is the part worth not repeating.
//
// Counted without allocating: a corpus lint scans every node.
func abstractLength(a *string) int {
	if a == nil {
		return 0
	}
	n := 0
	for _, r := range *a {
		if r > 0xFFFF {
			n += 2 // a surrogate pair, which is what `.length` counts
		} else {
			n++
		}
	}
	return n
}

// ---- corpus scans (one Nodes query + per-node detail reads) ----

// scanPrefixDetail reads every node under a loc prefix (headers + specs) with
// full detail for linting. The prefix is any citation prefix — a product, a
// module, a product-qualified module, or a deeper subtree (e.g. "cli", "msg",
// "cli:cha", or a feature like "cor:api:140"). The scan pages to exhaustion so
// a subtree larger than one server page is linted whole (#23).
func scanPrefixDetail(cmd *cobra.Command, client graphql.Client, memURN, prefix string) ([]specNode, error) {
	all, err := scanAllNodes(cmd.Context(), client, &memURN, &prefix)
	if err != nil {
		return nil, err
	}
	var nodes []*api.ListNode
	for _, n := range all {
		if n == nil {
			continue
		}
		if n.Loc != prefix && !strings.HasPrefix(n.Loc, prefix+":") {
			continue // keep the scan scoped to the requested subtree
		}
		if lintSelects(n) || isTagOnlySpec(n.Tags, n.Role) {
			nodes = append(nodes, n)
		}
	}
	return fetchDetails(cmd, client, nodes)
}

// lintSelects selects nodes for spec-shape checks: governed roles at any
// loc, plus an untagged citation-shaped node, so the
// missing-spec-tag finding still reaches a legacy spec that lost its markers
// (#241). A spec outside the legacy numbering used to be dropped here, so a
// corpus lint came back clean without ever checking it (@codex on #710).
func lintSelects(n *api.ListNode) bool {
	if isTagOnlySpec(n.Tags, n.Role) {
		return false
	}
	if isGovernedSpec(n.Role) {
		return true
	}
	_, err := ParseCitation(n.Loc)
	return err == nil
}

// scanAllSpecsDetail reads every citation-shaped node in the memory with full
// detail; non-citation nodes (e.g. the register) are skipped. The scan is not
// pre-filtered by tag because lintNode itself validates the required "spec"
// tag, including on malformed corpus members (#241). The scan pages to
// exhaustion so a corpus larger than one server page is linted whole (#23).
func scanAllSpecsDetail(cmd *cobra.Command, client graphql.Client, memURN string) ([]specNode, error) {
	all, err := scanAllNodes(cmd.Context(), client, &memURN, nil)
	if err != nil {
		return nil, err
	}
	nodes := citationListNodes(all)
	return fetchDetails(cmd, client, nodes)
}

// scanAllCitationLocs reads every citation-shaped node in the memory. It is
// tag-agnostic so product discovery sees a product whose specs are missing
// their tag.
func scanAllCitationLocs(cmd *cobra.Command, client graphql.Client, memURN string) ([]string, error) {
	all, err := scanAllNodes(cmd.Context(), client, &memURN, nil)
	if err != nil {
		return nil, err
	}
	locs := make([]string, 0, len(all))
	for _, n := range all {
		if n == nil {
			continue
		}
		if _, err := ParseCitation(n.Loc); err == nil {
			locs = append(locs, n.Loc)
		}
	}
	return locs, nil
}

func citationListNodes(all []*api.ListNode) []*api.ListNode {
	nodes := make([]*api.ListNode, 0, len(all))
	for _, n := range all {
		if n != nil && (lintSelects(n) || isTagOnlySpec(n.Tags, n.Role)) {
			nodes = append(nodes, n)
		}
	}
	return nodes
}

// discoverProducts returns the distinct product codes present in the memory's
// spec corpus, sorted. It pages to exhaustion and reads only the loc (no
// per-node detail), so it's cheap enough to run on the --module dead-end path
// to infer or disambiguate the product (#99 item 4).
func discoverProducts(cmd *cobra.Command, client graphql.Client, memURN string) ([]string, error) {
	locs, err := scanAllCitationLocs(cmd, client, memURN)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, loc := range locs {
		if c, perr := ParseCitation(loc); perr == nil && c.Product != "" {
			set[c.Product] = true
		}
	}
	return sortedStringKeys(set), nil
}

func fetchDetails(cmd *cobra.Command, client graphql.Client, list []*api.ListNode) ([]specNode, error) {
	nodes, unavailable, err := fetchDetailsWithUnavailable(cmd, client, list)
	if err != nil {
		return nil, err
	}
	if len(unavailable) > 0 {
		nodes = append(nodes, unavailableSpecNodes(list, unavailable)...)
	}
	return nodes, nil
}

func fetchDetailsWithUnavailable(cmd *cobra.Command, client graphql.Client, list []*api.ListNode) ([]specNode, []string, error) {
	ids := make([]string, 0, len(list))
	for _, n := range list {
		if n == nil {
			continue
		}
		ids = append(ids, n.Id)
	}
	batched, unavailable, err := collectSpecDetails(cmd, client, ids)
	if err != nil {
		return nil, nil, err
	}
	out := make([]specNode, 0, len(list))
	for _, bn := range batched {
		if bn == nil {
			continue
		}
		// Built from a BATCH read, so the body is raw even though it goes
		// through the single-read projection to get there. Set explicitly:
		// rawness is a property of the QUERY, and this is the one place the
		// two are crossed.
		sn := nodeFromGQL(nodeByIDFromBatch(bn))
		sn.ContentIsRaw = true
		out = append(out, sn)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Loc < out[j].Loc })
	sort.Strings(unavailable)
	return out, unavailable, nil
}

func collectSpecDetails(cmd *cobra.Command, client graphql.Client, ids []string) ([]*gen.NodeBatchNodeBatchNodeBatchResultNodesNode, []string, error) {
	return collectSpecDetailBatch(ids, func(chunk []string) (*gen.NodeBatchNodeBatchNodeBatchResult, error) {
		resp, ferr := api.ReadNodeBatch(cmd.Context(), client, chunk, nil, nil)
		if ferr != nil {
			return nil, api.MapError(ferr)
		}
		return resp.NodeBatch, nil
	})
}

func collectSpecDetailBatch(
	ids []string,
	fetch func([]string) (*gen.NodeBatchNodeBatchNodeBatchResult, error),
) ([]*gen.NodeBatchNodeBatchNodeBatchResultNodesNode, []string, error) {
	batched, unavailable, err := api.CollectNodeBatch(ids, fetch)
	if err != nil {
		return nil, nil, err
	}
	return batched, unavailable, nil
}

func unavailableSpecNodes(list []*api.ListNode, unavailable []string) []specNode {
	if len(unavailable) == 0 {
		return nil
	}
	locByID := map[string]string{}
	for _, n := range list {
		if n == nil {
			continue
		}
		locByID[n.Id] = n.Loc
	}
	out := make([]specNode, 0, len(unavailable))
	for _, id := range unavailable {
		loc := locByID[id]
		if loc == "" {
			loc = "unavailable:" + id
		}
		out = append(out, specNode{Loc: loc, Unavailable: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Loc < out[j].Loc })
	return out
}

// serializationMarkers are field delimiters of the WRITING TOOL, never spec
// content (#545). Their presence means one field has absorbed another — and the
// absorbed one may be the only copy of it, which is what happened to
// cor:api:090:00: its provisions ended up inside its own abstract while its
// body stayed an unfilled scaffold. The obvious fix for the resulting
// abstract-length warning, truncating at the stray tag, would have destroyed
// them.
//
// Measured at zero occurrences across all 305 specs when this shipped. The
// corpus's legitimate angle brackets are grammar placeholders (<org>:<slug>,
// <actor>) and share no token with this list.
var serializationMarkers = []string{
	"</abstract>", "<abstract>",
	"</content>", "<content>",
	"<parameter name=", "</parameter>",
	"<function_calls>", "</function_calls>",
	"<invoke name=", "</invoke>",
}

// withoutCode removes FENCED CODE BLOCKS, and nothing else.
//
// This is the self-reference guard: a spec documenting this very leak would
// otherwise be reported as corrupted by the rule that documents it — the
// closing-keyword shape where quoting the thing re-triggers it.
//
// THE GOVERNING PROPERTY: this may cause a false positive, and must never cause
// a false negative. serialization-leak is an error-severity check on content
// that may be the only copy of itself. A spurious finding is loud, cheap and
// fixed in a minute; a suppressed one hides the corruption the rule exists to
// catch, and nothing ever says so.
//
// INLINE CODE SPANS ARE DELIBERATELY NOT STRIPPED, and that is the conclusion
// of five review rounds rather than an omission. Every false negative found in
// them came from pairing backticks: spans crossing newlines swallowed prose
// lines apart; a backtick inside a fence info string opened a fence that ate
// the marker; an escaped backtick opened a span that was never there. Each fix
// was correct about CommonMark and produced another hiding place, because a
// partial Markdown implementation cannot guarantee the property above — it can
// only be wrong in a new way.
//
// So the promise is smaller and keepable: a FENCED example is not scanned; an
// inline-quoted marker IS reported, and the remedy is to fence it. Fences are
// line-based, and an unclosed one restores its lines as prose rather than
// assuming everything after it is code, so no input can blind the rule.
//
// A four-space-indented line cannot OPEN a fence (CommonMark allows at most
// three); indented blocks are not stripped either, for the same reason.
func withoutCode(s string) string {
	lines := strings.Split(s, "\n")
	kept := make([]string, len(lines))
	open, openAt := "", -1
	for i, line := range lines {
		// A CRLF-authored body splits into lines ending in "\r", which the
		// close check below reads as a non-blank remainder — so every CRLF
		// fence stayed open and its documented marker was reported (cli#777;
		// the server's mint check splits on \r?\n, and the shared fixture
		// pins the case). The fence decisions use the line without it; the
		// kept text is unchanged.
		indent, trimmed := splitIndent(strings.TrimSuffix(line, "\r"))
		switch {
		case open != "":
			// A closing fence carries only SPACES OR TABS after its run — not
			// "whitespace" generally (CommonMark). strings.TrimSpace also trims
			// Unicode blanks such as NBSP, which closed a fence CommonMark
			// leaves open and reported its contents (@codex, PR #547).
			//
			// That direction is a false positive, which the property permits —
			// taken anyway because the fix is one argument and cannot introduce
			// blinding: a stricter close means a fence stays open, and an
			// unclosed fence is restored as prose below rather than suppressed.
			if run := fenceRun(trimmed); indent <= 3 && run != "" && run[0] == open[0] &&
				len(run) >= len(open) && strings.Trim(trimmed[len(run):], " \t") == "" {
				open = ""
			}
			kept[i] = ""
		case indent <= 3 && fenceOpener(trimmed) != "":
			open, openAt = fenceOpener(trimmed), i
			kept[i] = ""
		default:
			kept[i] = line
		}
	}
	if open != "" {
		// Never blind: restore from the opening fence onward and scan it.
		copy(kept[openAt:], lines[openAt:])
	}
	return strings.Join(kept, "\n")
}

// splitIndent returns the line's indentation width (a tab counting as 4, per
// CommonMark) and the line with that indentation removed.
func splitIndent(line string) (int, string) {
	w := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			w++
		case '\t':
			w += 4
		default:
			return w, line[i:]
		}
	}
	return w, ""
}

// fenceRun returns the leading delimiter run when the line opens or closes a
// fence — three or more backticks or tildes — and "" otherwise.
func fenceRun(trimmed string) string {
	if trimmed == "" {
		return ""
	}
	c := trimmed[0]
	if c != '`' && c != '~' {
		return ""
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == c {
		n++
	}
	if n < 3 {
		return ""
	}
	return trimmed[:n]
}

// fenceOpener returns the run when the line OPENS a fence, and "" otherwise.
//
// Distinct from fenceRun because opening is stricter than closing: a BACKTICK
// fence's info string may not contain a backtick (CommonMark), so such a line
// is not a fence at all. Accepting it opened a fence that the next ``` closed,
// stripping the prose between them — and a marker in that prose vanished
// (@codex, PR #547). A tilde fence has no such restriction.
func fenceOpener(trimmed string) string {
	run := fenceRun(trimmed)
	if run == "" {
		return ""
	}
	if run[0] == '`' && strings.Contains(trimmed[len(run):], "`") {
		return ""
	}
	return run
}

// leakedMarkers returns the serialization markers present in s outside code.
func leakedMarkers(s string) []string {
	prose := withoutCode(s)
	var found []string
	for _, m := range serializationMarkers {
		if strings.Contains(prose, m) {
			found = append(found, m)
		}
	}
	return found
}

// titleConjunction returns the conjunction a spec's title uses to join two
// subjects, or "" when the title names one thing.
//
// The evidence for this being a real signal is @Ada's on #539: three specs
// flagged for abstract length, three titles containing "and" — "allocation and
// permanence", "sessions, liveness and provenance". A title that names two
// subjects is the node telling you where the split goes, and it is available
// mechanically, so the near-cap finding can say something more useful than
// "distill it".
//
// It only ever ADDS a clause to a finding that already fired on length, and is
// never a finding of its own: plenty of single-subject titles legitimately
// contain "and" ("create and update"), so on its own it would be noise. Paired
// with an abstract a sentence from the cap, it is a lead worth printing.
func titleConjunction(title string) string {
	// A citation prefix is optional. Citation locs cannot contain any of the
	// separators below, so a human name can be inspected as-is, including its
	// first clause before an em dash.
	lower := strings.ToLower(title)
	for _, c := range []string{" and ", " & ", "/"} {
		if strings.Contains(lower, c) {
			return strings.TrimSpace(c)
		}
	}
	return ""
}

// plural renders a count with its unit, singularly when there is one of it.
//
// It exists for a one-character headroom (@copilot on #565): the message read
// "only 1 chars of headroom". The first correction went from "characters" to
// "chars" to dodge the mismatch, which fixed the long spelling and kept the
// short one — the round trip is the reason this is a function rather than a
// third choice of word.
func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// abstractNearCap reports whether an abstract is close enough to the server's
// cap that the finding escalates — including at or past it.
func abstractNearCap(l int) bool { return abstractHardMax-l < abstractTightHeadroom }

// nearCapMessage renders the escalated finding.
//
// THREE states, because the cap rejects values LONGER than it and the boundary
// is its own state (@codex on #565, three rounds — each correction re-stated the
// overclaim one case over, which is why this is one function rather than an
// expression repeated at two call sites).
// indexTier reports whether this citation's abstract is an INDEX of children
// (product root, module, feature) rather than a statement of one rule.
//
// CONTRACTS ARE EXCLUDED, and that exclusion is load-bearing (@codex + @copilot
// on PR #609, independently). A general-provisions contract parses to an index
// LEVEL — `cor:gen` is 1, `cor:api:000` is 2 — but it is inherited by its
// siblings rather than indexing any children, so both the diagnosis and the
// rewrite remedy are inapplicable to it. See contractRemedy.
func indexTier(c Citation) bool { return c.Level() <= 2 && !c.IsContract() }

// The three remedies. The abstract-length THRESHOLD is shared across every tier
// (the server's cap binds them all); only the advice differs (#605).
const (
	// A rule or flow states one rule, so many subjects really is a granularity
	// signal and a supersede-level split really is the remedy.
	splitRemedy = " Do not distill: on a spec whose sentences are all on-subject, cutting one drops a contract. This is a granularity signal — the node carries more than one subject, and the remedy is a supersede-level split"

	// splitRemedyDraft is splitRemedy in a DRAFT corpus (hadron-server#1447):
	// nothing is superseded before minting, so the split is a plain edit —
	// reserve the new citation, move the second subject there, renumber if the
	// numbering needs it.
	splitRemedyDraft = " Do not distill: on a spec whose sentences are all on-subject, cutting one drops a contract. This is a granularity signal — the node carries more than one subject, and the remedy is a split. This corpus is a DRAFT, so split it directly: `spec reserve` a citation for the second subject, move that subject there, and `spec renumber` if the numbering needs it — nothing is superseded before minting"

	// A contract is NEITHER. It indexes nothing, so it cannot be told to route;
	// and a split is not available to it either, because its loc is a RESERVED
	// atom — `gen`, `000`, `00` — of which there is exactly one per tier, so
	// there is nowhere for a second contract to go.
	//
	// What is left is the honest diagnosis: a contract that has grown this
	// large has usually absorbed provisions that are not shared, and the remedy
	// is to move them to the node that actually needs them.
	contractRemedy = " Do NOT split and do NOT distill: this is a general-provisions CONTRACT, inherited by its siblings rather than indexing any children, and its loc is a reserved atom with exactly one per tier — so there is nowhere a split could put a second one. At this tier length usually means the contract has absorbed provisions that are not actually shared. Move those down into the individual rules that need them, or up to the tier that does, and keep here only what every sibling inherits"
)

// indexRemedy is the advice for a product root, module or feature — a node
// whose abstract is an INDEX of its children.
//
// Following the rule-shaped advice here would be the single most expensive
// operation the corpus supports: a "split" cannot move children, because a
// citation is never renumbered, so it means superseding every one of them into
// a tombstone. @Vera hit this on `cor:agt:020` — 12 live rules, several cited
// the same day from other specs and from hadron-server#553.
//
// And it was the wrong diagnosis anyway. Measured across all 81 features,
// length did not track rule count: `cor:dmo:060` has MORE rules (14) and a
// SHORTER abstract (1388 vs 1940). The difference is that `cor:dmo:060` ROUTES
// — one clause per rule, naming what it is — while `cor:agt:020` RESTATED,
// reproducing each child's own abstract. That is a duplication defect, and it
// had already begun to drift: `020:09` was edited without its parent. Rewriting
// to route took it to 1427 with zero citations touched.
//
// In a DRAFT corpus (hadron-server#1447) a citation is not yet permanent, so
// the split IS available — `spec renumber` moves children — but routing is
// still the fix, and the advice says both rather than a false impossibility.
func indexRemedy(c Citation, draft bool) string {
	// At level 1 the children CANNOT be named, and saying so is the honest
	// option (@codex on #609). `ParseCitation` reads a lone atom as a flat
	// module, so a bare PRODUCT root — whose children are modules — arrives
	// here indistinguishable from a module, whose children are features.
	// Telling a product author its split "cannot move features" would send them
	// after the wrong inventory, and the distinction needs corpus context this
	// function does not have. Level 2 is unambiguous: a feature's children are
	// rules either way, flat corpus or product-rooted.
	tier, children := "product or module", "its children"
	if c.Level() == 2 {
		tier, children = "feature", "rules"
	}
	why := fmt.Sprintf("a split cannot move %s — a citation is never renumbered, so it would mean superseding every one of them", children)
	if draft {
		why = fmt.Sprintf("this corpus is a DRAFT, so a split could move %s with `spec renumber`, but it would still be the wrong fix", children)
	}
	return fmt.Sprintf(" Do NOT split and do NOT distill: a %s abstract is an INDEX of its children, so carrying many subjects is its job, and %s. At this tier length is a DUPLICATION signal: the abstract is probably restating what its children already say instead of ROUTING to them. Rewrite it as one clause per child naming what that child is, and check none is missing",
		tier, why)
}

func nearCapMessage(l int, title string, c Citation, legacy, draft bool) string {
	// One decision, two consequences. The conjunction hint below is SPLIT-SHAPED,
	// so it must be tied to the remedy actually chosen rather than re-derived
	// from the tier — deriving it separately is how a contract ended up being
	// told that the "and" in its title suggested a split it had just been told
	// it could not perform (caught by TestConjunctionHintIsRuleTierOnly when
	// contracts were excluded from indexTier).
	// The contract and index remedies are legacy-TIER advice, so only a legacy
	// citation gets them; any other loc gets the generic split remedy, never
	// index guidance for a zero-value Citation (@copilot on #710).
	remedy, splitShaped := splitRemedy, true
	if draft {
		remedy = splitRemedyDraft
	}
	switch {
	case !legacy:
	case c.IsContract():
		remedy, splitShaped = contractRemedy, false
	case indexTier(c):
		remedy, splitShaped = indexRemedy(c, draft), false
	}
	var msg string
	switch headroom := abstractHardMax - l; {
	case headroom > 0:
		msg = fmt.Sprintf(
			"abstract is %d chars — only %s of headroom before the %d-char hard cap, so any edit that grows it past that is rejected at write time.%s",
			l, plural(headroom, "char"), abstractHardMax, remedy)
	case headroom == 0:
		msg = fmt.Sprintf(
			"abstract is %d chars — exactly the %d-char hard cap, so any edit that lengthens it is rejected at write time (an equal-length rewrite still works).%s",
			l, abstractHardMax, remedy)
	default:
		// The claim is about ABSTRACT REPLACEMENTS, not about updates (@codex).
		// UpdateNodeInput preserves omitted fields, so a body-only edit goes
		// through while an abstract replacement over the cap does not.
		msg = fmt.Sprintf(
			"abstract is %d chars — already past the %d-char hard cap, so any update that REPLACES the abstract is rejected unless it brings it to %d or fewer; an update that leaves the abstract alone (a body-only edit) still succeeds. `spec supersede` writes a new abstract, so give it a short --summary.%s",
			l, abstractHardMax, abstractHardMax, remedy)
	}
	// A feature titled "workers and their names" is not telling you to split it
	// — naming several subjects is what an index title does — and appending
	// this anywhere the remedy is not a split would reinstate exactly the
	// advice that remedy exists to withhold (#605).
	if splitShaped {
		if conj := titleConjunction(title); conj != "" {
			// The mechanical half of the diagnosis (@Ada, #539): three specs
			// flagged for length all had a conjunction in the title. A title
			// that names two subjects is the node telling you what to split it
			// into.
			msg += fmt.Sprintf(`, which the %q in this spec's own title already suggests`, conj)
		}
	}
	return msg
}

// rawSpecBody re-reads one node through the BATCH query, which returns content
// uncompiled.
//
// It exists for the abstract checks only (#335): the single-ref read renders
// Mustache templates, and comparing a rendered body against a fingerprint taken
// over the source reports a template-backed spec as stale with nothing changed.
//
// BEST-EFFORT — a failure returns nil and the caller leaves ContentIsRaw false,
// which makes the comparison silent rather than wrong. Every OTHER rule keeps
// using the compiled body, which is what they want: they read structure and
// headings, and a reader of `spec lint` is asking about the spec as it renders.
func rawSpecBody(cmd *cobra.Command, client graphql.Client, id string) (*string, error) {
	resp, err := api.ReadNodeBatchContent(cmd.Context(), client, []string{id})
	if err != nil {
		return nil, err
	}
	for _, n := range resp.NodeBatch.Nodes {
		if n != nil && n.Id == id {
			return n.Content, nil
		}
	}
	return nil, nil
}
