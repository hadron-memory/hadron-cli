package cmd

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#2607: the team grant, register and role help follow-ups, each a literal the page must carry.
func TestTeamGrantRegisterRoleHelpFollowUps2607(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	longOf := func(path ...string) string {
		c, _, err := root.Find(path)
		if err != nil {
			t.Fatal(err)
		}
		return c.Long
	}
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for _, c := range []struct {
		path []string
		want []string
	}{
		// 1, 15: the request page states its local refusal and drops the contradiction.
		{[]string{"team", "grant", "request"}, []string{`"pass --holder-id"`, "With --holder-id it sends"}},
		// 2: unbound, list and get refuse locally.
		{[]string{"team", "grant", "list"}, []string{"require a worker session"}},
		{[]string{"team", "grant", "get"}, []string{"require a worker session"}},
		// 8: the group says what the three things are.
		{[]string{"team", "grant"}, []string{"Three groups of commands"}},
		// 10: register pick prints one worker, or one entry per manager.
		{[]string{"team", "register", "pick"}, []string{"one entry per manager"}},
		// 11: the id of a grant is a <grant-id>, the signing request's is a <request-id>.
		{[]string{"team", "grant", "signing-request", "get"}, []string{"<grant-id>", "<request-id>"}},
		{[]string{"team", "grant", "request-signature"}, []string{"<grant-id> is the id that 'hadron team grant request' printed"}},
		// 12: the role-create suggestion is omitted when display sanitising would alter its argument.
		{[]string{"team", "role", "list"}, []string{"omitted when display sanitising would change the role name"}},
		// review (blind P2/P3 on #2703): --json holds the URL as a JSON string, so the
		// claim is that decoding it gives the URL, not that the raw bytes match;
		// the leave-alone field list names each key once.
		{[]string{"team", "grant", "request-signature"}, []string{"the decoded JSON string is the URL exactly"}},
		{[]string{"team", "worker", "leave-alone"}, []string{"workerId, leaveAlone, reason, by and at (each null when the server withholds it)"}},
		// 13: the removed-flag history lists --name-convention.
		{[]string{"team", "role"}, []string{"--name-convention"}},
		// 16: these phrases already stand on the pages (the slice only reflowed
		// them); the pin makes a reword deliberate, and the sweep-runs columns
		// are the field names the sweep-mode sentence uses.
		{[]string{"team", "app", "sweep-mode"}, []string{"planned, applied, skipped or failed"}},
		{[]string{"team", "host", "sweep-runs"}, []string{"PLANNED, APPLIED, SKIPPED, FAILED"}},
	} {
		got := flat(longOf(c.path...))
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%v help lacks %q", c.path, w)
			}
		}
	}
	if strings.Contains(flat(longOf("team", "grant", "request-signature")), "byte for byte") {
		t.Error("request-signature still claims the JSON URL is carried byte for byte")
	}
	// local review P3 on #2703: an unbound list is refused, not an empty page.
	if strings.Contains(flat(longOf("team", "grant", "list")), "this worktree is bound") {
		t.Error("team grant list still tells an unbound caller to expect an empty page")
	}
	// 3: get opens with what it does.
	if !strings.HasPrefix(longOf("team", "grant", "get"), "Read one worker grant") {
		t.Error("team grant get does not open with what it does")
	}
	// 9: the list page is list-only, it carries get's not-found exit.
	if strings.Contains(longOf("team", "grant", "list"), "exit 4") {
		t.Error("team grant list mentions get's not-found exit 4")
	}
	// 4: one version string on the rm page.
	c, _, err := root.Find([]string{"team", "grant", "rm"})
	if err != nil {
		t.Fatal(err)
	}
	instructionFlag := c.Flags().Lookup("instruction")
	if instructionFlag == nil {
		t.Fatal("team grant rm has no --instruction flag")
	}
	usage := instructionFlag.Usage
	if !strings.Contains(c.Long, "Needs server 2026-11-04 or later") || !strings.Contains(usage, "Needs server 2026-11-04 or later") || strings.Contains(usage, "4bac6127") || strings.Contains(c.Long, "4bac6127") {
		t.Errorf("team grant rm names two versions: long %q, flag %q", flat(c.Long), usage)
	}
}

// cli#2607 item 14: the prose of the revised team grant and team register
// pages names a team grant or team register command with its "hadron" prefix,
// so it can be copied. The pin is scoped to those two families (not to every
// command named on the role pages).
func TestTeamGrantRegisterHelpUsesHadronPrefix2607(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	for _, path := range [][]string{{"team", "grant"}, {"team", "grant", "add"}, {"team", "grant", "rm"}, {"team", "grant", "request"}, {"team", "grant", "signing-request", "get"}, {"team", "register", "pick"}, {"team", "register", "candidates"}} {
		c, _, err := root.Find(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Fields(c.CommandPath()); strings.Join(got[1:], " ") != strings.Join(path, " ") {
			t.Fatalf("Find(%v) returned %q", path, c.CommandPath())
		}
		for _, bare := range bareTeamCommandRefs2607(c.Long) {
			t.Errorf("%v: bare command %q in prose", path, bare)
		}
	}
}

// bareTeamRef2607 matches a bare team grant / team register reference: an
// opening quote, then "team <family>" ending at a word boundary. The quote
// directly before "team" is what excludes the "hadron"-prefixed forms, and the
// boundary stops "team grants" while accepting a following space, comma or
// closing quote (cli#2821).
var bareTeamRef2607 = regexp.MustCompile(`'team (?:grant|register)\b`)

// bareTeamCommandRefs2607 returns the bare (no "hadron" prefix) team grant and
// team register references in a help page's prose, whitespace-normalized so a
// line wrap cannot split one. Each reference is reported once, however it is
// opened or closed (cli#2752, cli#2821).
func bareTeamCommandRefs2607(long string) []string {
	prose := strings.Join(strings.Fields(long), " ")
	return append([]string{}, bareTeamRef2607.FindAllString(prose, -1)...)
}

// cli#2752: the pin's patterns catch a bare reference however it is closed,
// including the command name followed directly by the closing quote, and
// never flag the "hadron"-prefixed forms.
func TestBareTeamCommandRefs2752(t *testing.T) {
	for _, tc := range []struct {
		prose string
		want  int // bare references reported
	}{
		{"run 'team grant' now", 1},
		{"run 'team register' now", 1},
		{"see ('team grant') first", 1},
		{"see ('team register') first", 1},
		{"run 'team\n  grant' now", 1},
		{"run 'team grant add --action a' now", 1},
		{"run 'team register pick' now", 1},
		{"run 'hadron team grant' now", 0},
		{"run 'hadron team register' now", 0},
		{"run 'hadron team grant add --action a' now", 0},
		{"see ('hadron team register pick') first", 0},
		// cli#2821 F1: one reference is reported once, however it is closed.
		{"see ('team grant') first", 1},
		// cli#2821 F2: a comma before the closing quote is still bare.
		{"run 'team grant, then wait' now", 1},
		{"run 'team register, then wait' now", 1},
		// cli#2821 F2: longer words are not the command.
		{"see ('team grants') first", 0},
		{"see ('team granting') first", 0},
		{"see ('team registered') first", 0},
		// cli#2821 F4: several references are each reported once.
		{"run 'team grant' then ('team register') and 'team grant add'", 3},
		{"run 'team grant' and 'hadron team grant' and 'team grants'", 1},
	} {
		if got := len(bareTeamCommandRefs2607(tc.prose)); got != tc.want {
			t.Errorf("%q: bare references = %d, want %d", tc.prose, got, tc.want)
		}
	}
}

// requestCounter is a loopback server that answers nothing useful and counts
// what reaches it, so a test can assert that a refusal sent no request.
func requestCounter(t *testing.T) (url string, count func() int32) {
	t.Helper()
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() int32 { return atomic.LoadInt32(&n) }
}

// cli#2607 item 15: the CLI refuses fast, so the help may say so. With no
// binding and no --holder-id nothing is sent and the exit is 2.
func TestTeamGrantRequestUnboundWithoutHolderIDRefusesLocally2607(t *testing.T) {
	teamGitDir(t) // an empty git dir: no binding
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	url, sent := requestCounter(t)
	root.SetArgs([]string{"team", "grant", "request", "--action", "a.b", "--values", "{}", "--reason", "r", "--server", url})
	err := root.Execute()
	if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "pass --holder-id") {
		t.Fatalf("want a local usage refusal naming --holder-id, got %v", err)
	}
	if n := sent(); n != 0 {
		t.Errorf("the refusal sent %d request(s), want 0", n)
	}
}

// cli#2607 item 6: pickerHelp's two verbs keep their order wording, so a
// reword is deliberate.
func TestPickerHelpKeyPhrases2607(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	for _, c := range []struct {
		verb string
		want []string
	}{
		{"pick", []string{"stops at the first match", "the worker you name with --worker", "the one least recently assigned", "a fallback holder the server chooses", "the App's managers", "nearest first"}},
		{"candidates", []string{"equally near", "a worker's own Agent is depth 0 and each base link adds one", "all readable workers tied at the nearest depth"}},
	} {
		cmd, _, err := root.Find([]string{"team", "register", c.verb})
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Join(strings.Fields(cmd.Long), " ")
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("register %s help lacks %q", c.verb, w)
			}
		}
	}
}

// cli#2607 item 2 (blind P2#1): the claim "unbound, list and get refuse
// locally" is behaviour, so it is run: exit 2, the stated message, nothing sent.
func TestTeamGrantListAndGetUnboundRefuseLocally2607(t *testing.T) {
	for _, argv := range [][]string{{"team", "grant", "list"}, {"team", "grant", "get", "g1"}} {
		teamGitDir(t) // an empty git dir: no binding
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		url, sent := requestCounter(t)
		root.SetArgs(append(argv, "--server", url))
		err := root.Execute()
		if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "worker-bound grants require a worker session") {
			t.Errorf("%v: want a local usage refusal, got %v", argv, err)
		}
		if n := sent(); n != 0 {
			t.Errorf("%v: the refusal sent %d request(s), want 0", argv, n)
		}
	}
}
