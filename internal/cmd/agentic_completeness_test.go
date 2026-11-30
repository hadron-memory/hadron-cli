package cmd

import (
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/cmd/agentic"
)

// TestAgenticUsageDocumentsEveryCommand keeps the embedded agentic-usage.md — the
// authoritative command contract — from drifting behind the command tree: every
// leaf command must appear on its group's `hadron <group>` surface line, in the
// part before the line's first `#` (cli#3302, which tightened the match; the
// exact class of gap that let `spec use` ship undocumented). Add a command,
// document it here, or the build fails.
//
// Exceptions:
//   - cobra built-ins (help, completion + its per-shell leaves) — auto-generated.
//   - groups documented in prose without a surface line — a proseGroups entry
//     requires a DEDICATED SECTION heading naming the group (cli#3290); the
//     bare word in ordinary prose is not documentation.
func TestAgenticUsageDocumentsEveryCommand(t *testing.T) {
	doc := agentic.Doc()

	// Groups intentionally covered in prose rather than a `hadron <group>` line.
	// Empty since cli#3290: every group is on a surface line. A future entry is
	// legitimate only with a dedicated `## <group>` section — hasProseSection
	// enforces that; the old bare-word check passed vacuously for `access`,
	// which shipped with no surface line and no section at all.
	proseGroups := map[string]bool{}
	// Whole subtrees to skip (cobra-generated, not part of the contract).
	skipGroup := map[string]bool{"help": true, "completion": true}

	f, _ := testFactory(t)
	root := NewRootCmd(f)

	// Index the surface lines by their group (first word after "hadron ").
	groupLine := map[string]string{}
	for _, ln := range strings.Split(doc, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(ln), "hadron "); ok {
			if fields := strings.Fields(rest); len(fields) > 0 {
				groupLine[fields[0]] += " " + surfacePart(ln)
			}
		}
	}

	// Collect leaf commands (no subcommands). The doc may name a leaf by any of
	// its aliases (e.g. `ls` for `list`, `add` for `create`), so we match against
	// the primary name OR any alias.
	type leaf struct {
		group string
		names []string // primary + aliases
	}
	var leaves []leaf
	var visit func(c *cobra.Command, group string)
	visit = func(c *cobra.Command, group string) {
		subs := c.Commands()
		if len(subs) == 0 {
			leaves = append(leaves, leaf{group: group, names: append([]string{c.Name()}, c.Aliases...)})
			return
		}
		for _, sc := range subs {
			g := group
			if group == "" {
				g = sc.Name() // a top-level command is its own group
			}
			visit(sc, g)
		}
	}
	visit(root, "")

	for _, lf := range leaves {
		if skipGroup[lf.group] {
			continue
		}
		if proseGroups[lf.group] {
			if !hasProseSection(doc, lf.group) {
				t.Errorf("prose group %q has no dedicated section heading in agentic-usage.md — the bare word in prose is not documentation (cli#3290)", lf.group)
			}
			continue
		}
		line, ok := groupLine[lf.group]
		if !ok {
			t.Errorf("command group %q has no `hadron %s …` surface line in agentic-usage.md", lf.group, lf.group)
			continue
		}
		documented := false
		for _, n := range lf.names {
			if wordRE(n).MatchString(line) {
				documented = true
				break
			}
		}
		if !documented {
			t.Errorf("`hadron %s %s` is not on the %q surface line in agentic-usage.md — add it (or update the doc)", lf.group, lf.names[0], lf.group)
		}
	}
}

// surfacePart is the part of a surface line that documents commands: everything
// before its first `#`. The hash starts the line's trailing `# …` comment, and
// also any `cli#NNNN` issue reference in a parenthetical, so a verb chain
// continues past prose only by moving the prose to the comment. A leaf named
// only after the first hash is not on the surface (cli#3302): the prose after it
// is about the line, and a command whose name is also an ordinary word ("check",
// "list") would otherwise pass on a sentence alone.
func surfacePart(line string) string {
	before, _, _ := strings.Cut(line, "#")
	return before
}

// wordRE matches a command name as a whole token, tolerating the
// `|`-separated shorthand of the surface lines (e.g. "create|ls|validate",
// "| use <urn>").
func wordRE(w string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[^a-zA-Z0-9-])` + regexp.QuoteMeta(w) + `([^a-zA-Z0-9-]|$)`)
}

// hasProseSection reports whether agentic-usage.md carries a dedicated section
// heading naming the group. A prose-group exemption is a claim that the group
// is documented in prose instead of on a surface line, so the doc must have an
// actual section for it: the bare group word appearing in ordinary prose is
// NOT documentation. The looser strings.Contains check passed vacuously for
// `access` — the word showed up in unrelated sentences while `hadron access
// check` shipped with no surface line and no section at all (cli#3290).
//
// The heading match is case-insensitive because the doc's headings are
// title-case ("## Error text from the server") while group names are
// lowercase cobra tokens; the word boundary still applies, so
// "## Accessory commands" does not name the group `access`.
//
// Lines inside a fenced code block do not count: the command-surface fence
// carries "# …" continuation lines that are prose about a line, not
// headings. An unclosed fence swallows the rest of the doc — the ambiguity
// resolves toward NOT exempting, the direction that keeps detecting.
func hasProseSection(doc, group string) bool {
	re := regexp.MustCompile(`(?i)(^|[^a-zA-Z0-9-])` + regexp.QuoteMeta(group) + `([^a-zA-Z0-9-]|$)`)
	inFence := false
	for _, ln := range strings.Split(doc, "\n") {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if !inFence && strings.HasPrefix(trimmed, "#") && re.MatchString(trimmed) {
			return true
		}
	}
	return false
}

// TestProseGroupSectionRequiresHeading pins the Arm B half of cli#3290: a
// kept prose-group exemption demands a dedicated section heading. The bare
// word in prose must not satisfy it — that vacuous pass is exactly how
// `access` stayed exempt while undocumented.
func TestProseGroupSectionRequiresHeading(t *testing.T) {
	// The word appears twice in ordinary prose, never as a heading.
	proseOnly := "Error text says which case it is: ask for access elsewhere.\n\n" +
		"## Other commands\n\nA caller may hold write access, so check it.\n"
	if hasProseSection(proseOnly, "access") {
		t.Errorf("bare word in prose satisfied the prose-group check — a dedicated section heading is required (cli#3290)")
	}
	if !hasProseSection("## Access permissions\n\nWho may check, and the grants.\n", "access") {
		t.Errorf("a dedicated heading naming the group must satisfy the prose-group check")
	}
	// Whole-token, same shape as the surface-line match: `accessory` is not
	// `access`.
	if hasProseSection("## Accessory commands\n", "access") {
		t.Errorf("a heading naming a longer word is not a heading naming the group")
	}
	// A "# …" line inside the command-surface fence is prose about a surface
	// line, not a section heading (the hiding place this guard closes).
	fenced := "```\nhadron access check <user> <resource>\n# access is read-only\n```\n\n## Real headings elsewhere\n"
	if hasProseSection(fenced, "access") {
		t.Errorf("a fence-interior # comment satisfied the prose-group check — only a heading outside a code fence is a section")
	}
	// An unclosed fence swallows the rest of the doc: resolve toward NOT
	// exempting.
	unclosed := "```\n## access prose\nstill fenced\n"
	if hasProseSection(unclosed, "access") {
		t.Errorf("an unclosed fence must not yield a section — the ambiguity resolves toward detecting")
	}
}

// TestRefTakingCommandsAdvertiseRef keeps the DISCOVERY surfaces honest about
// which arguments accept a URN.
//
// hadron-server#789 made `updateAgent`/`deleteAgent` accept a PK **or** a
// fully-qualified URN (they were PK-only). The CLI already forwarded whatever
// the user typed, so the capability worked the moment the server shipped — but
// `agent update <id>` / `agent rm <id>` in the help, and the same wording in
// agentic-usage.md, still told callers to pre-resolve an ID. A capability
// nobody can discover is not shipped (Codex review, hadron-cli#342).
//
// `<ref>` is the established spelling for a PK-or-URN positional across this
// CLI (`agent get <ref>`, `memory get <memoryRef>`), so pin it.
func TestRefTakingCommandsAdvertiseRef(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)

	// group -> leaf commands whose first positional accepts a PK or a URN.
	refTaking := map[string][]string{
		"agent": {"get", "update", "rm"},
	}

	for group, leaves := range refTaking {
		var groupCmd *cobra.Command
		for _, c := range root.Commands() {
			if c.Name() == group {
				groupCmd = c
				break
			}
		}
		if groupCmd == nil {
			t.Fatalf("command group %q not found", group)
		}
		for _, leaf := range leaves {
			var cmd *cobra.Command
			for _, c := range groupCmd.Commands() {
				if c.Name() == leaf {
					cmd = c
					break
				}
			}
			if cmd == nil {
				t.Fatalf("%s %s not found", group, leaf)
			}
			// Use line must say <ref>, never <id> — the latter tells a caller
			// (or a shelling agent) that a URN will be rejected.
			if strings.Contains(cmd.Use, "<id>") {
				t.Errorf("`%s %s` Use is %q — a PK-or-URN positional must be spelled <ref>", group, leaf, cmd.Use)
			}
			if !strings.Contains(cmd.Use, "<ref>") {
				t.Errorf("`%s %s` Use is %q — expected a <ref> positional", group, leaf, cmd.Use)
			}
		}
	}

	// agentic-usage.md is the contract a shelling agent reads; it must not
	// still advertise the ID-only form for these.
	doc := agentic.Doc()
	for _, banned := range []string{"agent update <id>", "agent rm <id>"} {
		if strings.Contains(doc, banned) {
			t.Errorf("agentic-usage.md still advertises %q — #789 made it accept a URN", banned)
		}
	}
}

// TestTeamSessionVocabularyIsQualified pins the worker-session / chat-session
// distinction in the surfaces a confused human actually reads (#467,
// hadron-server#1034).
//
// "Session" names two independent things: the WORKER SESSION is the Hadron
// binding that holds the worker; the CHAT SESSION is the conversation the human
// is in. Ending the second does not end the first, and the failure is silent —
// someone archives their window, assumes the worker is free, and the next
// driver meets a takeover prompt they cannot interpret. This App has already
// lost a worker to it for 19 hours.
//
// Prose is the one part of a command that can rot without anything going red,
// so this is a guard rather than a nicety: the distinction has to survive every
// future edit to these help texts.
func TestTeamSessionVocabularyIsQualified(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)

	find := func(path ...string) *cobra.Command {
		t.Helper()
		cur := root
		for _, name := range path {
			var next *cobra.Command
			for _, c := range cur.Commands() {
				if c.Name() == name {
					next = c
					break
				}
			}
			if next == nil {
				t.Fatalf("command %v not found", path)
			}
			cur = next
		}
		return cur
	}

	// Both surfaces must state that the two are different AND that closing one
	// does not end the other — the second half is the load-bearing one.
	//
	// This used to pin the literal phrase "does not release the worker", which
	// hadron-server#1050 made WRONG: `release` is now a term of art for
	// clearing the HOLD, and closing a chat session does not end the SESSION
	// either — a stronger and more accurate claim. Pinning the intent ("ending
	// one does not end the other") rather than the sentence, because the
	// sentence was overtaken by a model change and the guard should survive the
	// next one (hadron-cli#495).
	for _, tc := range []struct {
		path  []string
		wants []string
	}{
		{[]string{"team", "session"}, []string{"worker session", "chat session", "does not end the worker session"}},
		{[]string{"team", "session", "end"}, []string{"WORKER SESSION", "CHAT SESSION", "does not do this"}},
		// The new half: ending a session frees the SESSION, never the HOLD.
		// Without this, "taken" and "held" collapse back into one word — the
		// conflation hadron-cli#487 tracks and #492 was caused by.
		{[]string{"team", "session"}, []string{"TAKEN is not HELD", "worker release"}},
	} {
		cmd := find(tc.path...)
		help := cmd.Long + " " + cmd.Short
		for _, want := range tc.wants {
			if !strings.Contains(help, want) {
				t.Errorf("`%s` help must carry %q — the distinction is the whole point of #467:\n%s",
					strings.Join(tc.path, " "), want, cmd.Long)
			}
		}
	}

	// Copy rule 2 (hadron-server#1034): in this team "the chat" is the TEAM
	// chat, so a bare "the chat" in team help is ambiguous with a chat session.
	// Checked across the whole team tree rather than the files touched here, so
	// a future command cannot reintroduce it.
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		// Short as well as Long: the guard's stated intent is "no team help
		// reintroduces this", and Short is help (PR #485 review).
		help := strings.ToLower(c.Long + " " + c.Short)
		for _, phrase := range []string{"close the chat", "end the chat", "closing the chat."} {
			if strings.Contains(help, phrase) {
				t.Errorf("`%s` help says %q — always qualify: \"team chat\" or \"chat session\"",
					c.CommandPath(), phrase)
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(find("team"))
}

// surfacePart is the rule cli#3302 added; pin it directly so the motivating
// gap (a verb named only after the hash) cannot come back unnoticed even if
// no embedded surface line happens to carry a comment.
func TestSurfacePart3302(t *testing.T) {
	for name, c := range map[string]struct{ line, want string }{
		"no hash":                {"hadron access check <user> <resource>", "hadron access check <user> <resource>"},
		"trailing comment":       {"hadron access check <user>   # who may check", "hadron access check <user>   "},
		"verb only in a comment": {"hadron memory list   # share create", "hadron memory list   "},
		"inline issue ref":       {"hadron memory list | get <id> (cli#1014: notes) | set <id>", "hadron memory list | get <id> (cli"},
		"first hash wins":        {"hadron a b # one # two", "hadron a b "},
	} {
		if got := surfacePart(c.line); got != c.want {
			t.Errorf("%s: surfacePart(%q) = %q, want %q", name, c.line, got, c.want)
		}
	}
	// The motivating regression, end to end: a leaf named only in the comment
	// is not on the surface part.
	if !wordRE("chek").MatchString(surfacePart("hadron access chek <u>")) {
		t.Error("the typo is on the surface part, so it matches itself")
	}
	if wordRE("check").MatchString(surfacePart("hadron access chek <u>   # who may check")) {
		t.Error("a leaf named only in the trailing comment must not count as documented")
	}
}
