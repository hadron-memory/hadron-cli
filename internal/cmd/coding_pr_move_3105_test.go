package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// cli#3105: `hadron team pr` moves to `hadron coding pr`; `team pr` stays as a HIDDEN alias that
// prints one deprecation line on stderr only and is otherwise byte-identical.

var prVerbs3105 = []string{"schedule", "freeze", "seat", "verdict", "withdraw", "readiness", "ready"}

func findCmd3105(t *testing.T, root *cobra.Command, path ...string) *cobra.Command {
	t.Helper()
	c, _, err := root.Find(path)
	if err != nil || c == nil || c.Name() != path[len(path)-1] {
		t.Fatalf("command %v not found: %v", path, err)
	}
	return c
}

// P1: every subcommand of team pr exists under coding pr with the same Use, Short and flags.
func TestCodingPRHasEveryTeamPRSubcommand3105(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	for _, verb := range prVerbs3105 {
		newC := findCmd3105(t, root, "coding", "pr", verb)
		oldC := findCmd3105(t, root, "team", "pr", verb)
		if newC.Use != oldC.Use || newC.Short != oldC.Short {
			t.Errorf("%s: Use/Short differ: %q/%q vs %q/%q", verb, newC.Use, newC.Short, oldC.Use, oldC.Short)
		}
		flags := func(c *cobra.Command) string {
			var names []string
			c.LocalFlags().VisitAll(func(fl *pflag.Flag) { names = append(names, fl.Name+"="+fl.Usage+"|"+fl.DefValue) })
			return strings.Join(names, "\n")
		}
		if flags(newC) != flags(oldC) {
			t.Errorf("%s: flags differ", verb)
		}
	}
	if n, o := len(findCmd3105(t, root, "coding", "pr").Commands()), len(findCmd3105(t, root, "team", "pr").Commands()); n != o {
		t.Errorf("coding pr has %d subcommands, team pr %d", n, o)
	}
}

// P2/P3: team pr is hidden from team's help and from completion; coding offers pr.
func TestTeamPRIsAHiddenAlias3105(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	teamPR := findCmd3105(t, root, "team", "pr")
	if !teamPR.Hidden {
		t.Error("team pr must be Hidden")
	}
	for _, c := range findCmd3105(t, root, "team").Commands() {
		if c.IsAvailableCommand() && c.Name() == "pr" {
			t.Error("team pr is offered by team")
		}
	}
	complete := func(args ...string) string {
		f, out := testFactory(t)
		r := NewRootCmd(f)
		r.SetArgs(append([]string{"__complete"}, args...))
		if err := r.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	hasPR := func(s string) bool {
		for _, l := range strings.Split(s, "\n") {
			if l == "pr" || strings.HasPrefix(l, "pr\t") {
				return true
			}
		}
		return false
	}
	if hasPR(complete("team", "")) {
		t.Error("completion for `team` offers pr")
	}
	if !hasPR(complete("coding", "")) {
		t.Error("completion for `coding` does not offer pr")
	}
	for _, c := range append([]*cobra.Command{teamPR}, teamPR.Commands()...) {
		if c.PersistentPreRun != nil || c.PersistentPreRunE != nil {
			t.Errorf("alias %s defines a PersistentPreRun, which would shadow the root's", c.CommandPath())
		}
	}
}

// rootHookRefusal3105: the root's PersistentPreRunE reads --unlock passphrase flags before anything
// is sent; a pr path that shadowed it would let this run reach the server instead of refusing.
func TestTeamPRAliasKeepsTheRootHook3105(t *testing.T) {
	const task = "hrn:agenttask:hadronmemory.com:team:AT0.7"
	for _, group := range [][]string{{"coding", "pr"}, {"team", "pr"}} {
		r := runPRPath3105(t, group, "PRFreeze", `{"data":{}}`, "freeze", task, prHead1664, "--unlock-passphrase-file", "/nonexistent/passphrase")
		if r.code == 0 || r.calls != 0 {
			t.Errorf("%v: root hook did not run: exit %d, %d request(s)", group, r.code, r.calls)
		}
	}
}

type prRun3105 struct {
	stdout, stderr string
	code           int
	calls          int
	vars           string
	wire           string // every request: operation, session header and variables, in order
}

func runPRPath3105(t *testing.T, group []string, op, reply string, args ...string) prRun3105 {
	t.Helper()
	url, calls := mgHeaderServer1503(t, map[string]string{op: reply})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append(append([]string{}, group...), append(args, "--server", url)...))
	err := root.Execute()
	code := 0
	if err != nil {
		code = exitCodeFor(err)
		renderError(f, err)
	}
	var wire []string
	n := 0
	var vars string
	for _, c := range calls() {
		wire = append(wire, c.op+"|"+c.session+"|"+string(c.vars))
		if c.op == op {
			n++
			vars = string(c.vars)
		}
	}
	return prRun3105{out.String(), f.IOStreams.ErrOut.(*strings.Builder).String(), code, n, vars, strings.Join(wire, "\n")}
}

// P4/P5: for EVERY verb, in text and --json, on a success and a refusal: the same requests (operation,
// worker-session header, variables), byte-identical stdout and equal exit codes on both paths; the
// note is on the old path's stderr only, as exactly one extra leading line naming that verb.
func TestTeamPRAliasMatchesCodingPR3105(t *testing.T) {
	const task = "hrn:agenttask:hadronmemory.com:team:AT0.7"
	receipt := func(field string) string {
		return `{"data":{"` + field + `":{"task":{"id":"t1","handle":"AT0.7","status":"STARTED"},"action":{"code":"pr.ready","state":"WITHHELD","taskLoc":null,"taskUrn":null}}}}`
	}
	readiness := `{"data":{"pullRequestReadiness":{"ready":false,"head":"` + prHead1664 + `","slots":[{"slot":"local","currentTaskId":"s1","state":"FINISHED","verdict":"APPROVE","head":"` + prHead1664 + `","counts":true},{"slot":"qa","currentTaskId":null,"state":"MISSING","verdict":null,"head":null,"counts":false}]}}}`
	refused := `{"errors":[{"message":"nope","extensions":{"code":"PR_NOT_READY"}}],"data":null}`
	h := []string{task, "--head", prHead1664}
	cases := []struct {
		name, verb, op, reply string
		args                  []string
		code                  int
	}{
		{"schedule ok", "schedule", "PRSchedule", receipt("setReviewSchedule"), []string{task, "--slot", "local"}, 0},
		{"schedule no slot", "schedule", "PRSchedule", receipt("setReviewSchedule"), []string{task}, exitcode.Usage},
		{"schedule refused", "schedule", "PRSchedule", refused, []string{task, "--slot", "local"}, exitcode.Conflict},
		{"freeze ok", "freeze", "PRFreeze", receipt("freezePullRequestHead"), []string{task, prHead1664}, 0},
		{"freeze bad sha", "freeze", "PRFreeze", receipt("freezePullRequestHead"), []string{task, "nothex"}, exitcode.Usage},
		{"freeze refused", "freeze", "PRFreeze", refused, h, exitcode.Conflict},
		{"seat ok", "seat", "PRSeat", receipt("assignReviewSeat"), append([]string{"--slot", "local"}, h...), 0},
		{"seat bad slot", "seat", "PRSeat", receipt("assignReviewSeat"), append([]string{"--slot", "bad slot"}, h...), exitcode.Usage},
		{"seat refused", "seat", "PRSeat", refused, append([]string{"--slot", "local"}, h...), exitcode.Conflict},
		{"verdict ok", "verdict", "PRVerdict", receipt("recordReviewVerdict"), append([]string{"--verdict", "APPROVE"}, h...), 0},
		{"verdict bad verdict", "verdict", "PRVerdict", receipt("recordReviewVerdict"), append([]string{"--verdict", "MAYBE"}, h...), exitcode.Usage},
		{"verdict refused", "verdict", "PRVerdict", refused, append([]string{"--verdict", "APPROVE"}, h...), exitcode.Conflict},
		{"withdraw ok", "withdraw", "PRWithdraw", receipt("withdrawReviewVerdict"), h, 0},
		{"withdraw bad sha", "withdraw", "PRWithdraw", receipt("withdrawReviewVerdict"), []string{task, "nothex"}, exitcode.Usage},
		{"withdraw refused", "withdraw", "PRWithdraw", refused, h, exitcode.Conflict},
		{"readiness ok", "readiness", "PRReadiness", readiness, h, 0},
		{"readiness bad sha", "readiness", "PRReadiness", readiness, []string{task, "nothex"}, exitcode.Usage},
		{"readiness refused", "readiness", "PRReadiness", refused, h, exitcode.Conflict},
		{"ready ok", "ready", "PRReady", receipt("recordReadyCall"), h, 0},
		{"ready bad sha", "ready", "PRReady", receipt("recordReadyCall"), []string{task, "nothex"}, exitcode.Usage},
		{"ready refused", "ready", "PRReady", refused, h, exitcode.Conflict},
	}
	covered := map[string]bool{}
	for _, tc := range cases {
		covered[tc.verb] = true
		for _, asJSON := range []bool{false, true} {
			name := tc.name
			args := append([]string{tc.verb}, tc.args...)
			if asJSON {
				name += " json"
				args = append(args, "--json")
			}
			t.Run(name, func(t *testing.T) {
				n := runPRPath3105(t, []string{"coding", "pr"}, tc.op, tc.reply, args...)
				o := runPRPath3105(t, []string{"team", "pr"}, tc.op, tc.reply, args...)
				if n.stdout != o.stdout {
					t.Errorf("stdout differs:\nnew %q\nold %q", n.stdout, o.stdout)
				}
				if n.code != o.code || n.code != tc.code {
					t.Errorf("exit codes new=%d old=%d want %d", n.code, o.code, tc.code)
				}
				if n.wire != o.wire {
					t.Errorf("requests differ:\nnew %s\nold %s", n.wire, o.wire)
				}
				if (tc.code == exitcode.Usage) == (n.calls != 0) {
					t.Errorf("%d request(s) of %s for exit %d", n.calls, tc.op, tc.code)
				}
				if strings.Contains(n.stderr, "deprecated") {
					t.Errorf("coding pr printed a deprecation note: %q", n.stderr)
				}
				lines := strings.Split(strings.TrimSuffix(o.stderr, "\n"), "\n")
				if !strings.Contains(lines[0], "deprecated") || !strings.Contains(lines[0], "hadron coding pr "+tc.verb) || strings.Count(o.stderr, "deprecated") != 1 {
					t.Errorf("want exactly one deprecation line naming `hadron coding pr %s` first on stderr, got %q", tc.verb, o.stderr)
				}
				if rest := strings.TrimPrefix(o.stderr, lines[0]+"\n"); rest != n.stderr {
					t.Errorf("alias stderr beyond the note differs:\nnew %q\nold %q", n.stderr, rest)
				}
				if asJSON && tc.code == 0 {
					var v any
					if err := json.Unmarshal([]byte(o.stdout), &v); err != nil {
						t.Errorf("alias --json stdout is not clean JSON: %v", err)
					}
				}
			})
		}
	}
	for _, v := range prVerbs3105 {
		if !covered[v] {
			t.Errorf("verb %s has no parity case", v)
		}
	}
}

// P7: no help page under coding pr tells the reader to run `team pr`.
func TestCodingPRHelpNamesNoTeamPR3105(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, s := range []string{c.Short, c.Long, c.Example} {
			if strings.Contains(s, "team pr") {
				t.Errorf("%s help names `team pr`: %q", c.CommandPath(), s)
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(findCmd3105(t, root, "coding", "pr"))
	if !strings.Contains(findCmd3105(t, root, "coding").Long+findCmd3105(t, root, "coding").Short, "pr") {
		t.Error("coding help does not mention pr")
	}
}
