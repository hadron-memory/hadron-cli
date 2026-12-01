package cmd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3441: follow-ups from the #3440 review of `hadron agent tasks lint` (cli#3263). Each pin here fails when the
// path it names is changed: the sanitised text layout, the blank-ref refusal and the --deep refusal's --json envelope.
// The help pins check facts (the server floor, each exit code, the trim, --deep=false) as short fragments, not whole
// sentences; a fact stated in several sentences (exit 2) is pinned by its own clause. The refusal tests pin a stable
// fragment of the CLI's own message, so a test shows which guard fired (cli#3448).

// A finding with hostile controls, including a deliberately invalid severity, exercises every text field.
// Each must render on one line without controls; --json keeps the server values unchanged.
const lint3441HostileJSON = `{"data":{"agentTaskLint":{"taskCount":1,"errorCount":0,"findings":[
 {"severity":"WARN\u009bing\u007f\u202eX","rule":"near\nduplicate","taskUrns":["hrn:node:acme.com:eng-system:tasks:a\rX","hrn:node:acme.com:eng-system:tasks:b\u001b[2J"],
  "quote":"first\nsecond\r\nthird \u001b[31mred\u001b[0m","message":"line one\nline two\r\u001b]0;title\u0007end"}]}}}`

func TestAgentTasksLint3441TextLayoutIsSanitised(t *testing.T) {
	out, _, err := runLint3263(t, lint3441HostileJSON)
	if err != nil {
		t.Fatalf("exit %d (%v), want 0 (no ERROR finding)", exitCodeFor(err), err)
	}
	// The counts line, then the head, the quote and the message: four lines, whatever the server's strings hold.
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("one finding must print as head + quote + message after the counts line (4 lines), got %d:\n%q", len(lines), out)
	}
	for _, bad := range []string{"\r", "\x1b", "\x07", "\u009b", "\x7f", "\u202e"} {
		if strings.Contains(out, bad) {
			t.Errorf("the text output carries %q, a byte the server sent and the CLI must neutralise:\n%q", bad, out)
		}
	}
	// Each line exactly (cli#3448): every neutralised character becomes one space where it stood, so the severity's
	// own fragments are pinned in place, not matched anywhere in the output. The sanitiser neutralises control
	// characters; it does not promise to remove an escape sequence's printable payload, so "[2J", "[31m" and
	// "]0;title" stay as plain text.
	want := []string{
		"WARN ing  X near duplicate hrn:node:acme.com:eng-system:tasks:a X hrn:node:acme.com:eng-system:tasks:b [2J",
		"  first second  third  [31mred [0m",
		"  line one line two  ]0;title end",
	}
	for i, w := range want {
		if lines[i+1] != w {
			t.Errorf("line %d = %q, want %q", i+1, lines[i+1], w)
		}
	}
}

// --json is the server's report: the hostile strings arrive unchanged (escaped by JSON, never neutralised).
func TestAgentTasksLint3441JSONKeepsServerStrings(t *testing.T) {
	out, _, err := runLint3263(t, lint3441HostileJSON, "--json")
	if err != nil {
		t.Fatalf("exit %d (%v)", exitCodeFor(err), err)
	}
	var got taskLintReport3441
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("--json is not JSON: %v\n%s", err, out)
	}
	if len(got.Findings) != 1 {
		t.Fatalf("findings = %d, want 1:\n%s", len(got.Findings), out)
	}
	fd := got.Findings[0]
	if fd.Severity != "WARN\u009bing\u007f\u202eX" || fd.Rule != "near\nduplicate" || fd.Quote == nil || *fd.Quote != "first\nsecond\r\nthird \x1b[31mred\x1b[0m" ||
		fd.Message != "line one\nline two\r\x1b]0;title\x07end" || !reflect.DeepEqual(fd.TaskUrns, []string{"hrn:node:acme.com:eng-system:tasks:a\rX", "hrn:node:acme.com:eng-system:tasks:b\x1b[2J"}) {
		t.Errorf("--json must carry the server's strings unchanged: %+v", fd)
	}
}

type taskLintReport3441 struct {
	Findings []struct {
		Severity string   `json:"severity"`
		Rule     string   `json:"rule"`
		TaskUrns []string `json:"taskUrns"`
		Quote    *string  `json:"quote"`
		Message  string   `json:"message"`
	} `json:"findings"`
}

// An empty or whitespace-only agent reference is a usage error (exit 2) and nothing is sent, in text and --json.
func TestAgentTasksLint3441BlankRefRefusedWithoutRequest(t *testing.T) {
	for _, ref := range []string{"", "   ", "\t\n"} {
		for _, mode := range [][]string{nil, {"--json"}} {
			gql, captured := captureGraphQL(t, map[string]string{"AgentTaskLint": lint3263CleanJSON})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append([]string{"agent", "tasks", "lint", ref, "--server", gql.URL}, mode...))
			err := root.Execute()
			if got := exitCodeFor(err); got != exitcode.Usage {
				t.Errorf("ref %q %v: exit = %d (%v), want %d", ref, mode, got, err, exitcode.Usage)
			}
			if err == nil || !strings.Contains(err.Error(), "agent reference is empty") {
				t.Errorf("ref %q %v: wrong refusal: %v", ref, mode, err)
			}
			if len(captured) != 0 {
				t.Errorf("ref %q %v: sent %v; a blank ref must send nothing", ref, mode, keys3263(captured))
			}
			if out.String() != "" {
				t.Errorf("ref %q %v: stdout %q, want nothing", ref, mode, out.String())
			}
		}
	}
}

// Any surrounding whitespace is trimmed, Unicode whitespace included (cli#3448): spaces, tab, newline, CR, NBSP and
// the ideographic space.
func TestAgentTasksLint3441PaddedRefIsTrimmedOnWire(t *testing.T) {
	for _, pad := range [][2]string{{"  ", "\t"}, {"\n", "\n"}, {"\r\n", " \n"}, {"\u00a0", "\u3000"}} {
		gql, captured := captureGraphQL(t, map[string]string{"AgentTaskLint": lint3263CleanJSON})
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs([]string{"agent", "tasks", "lint", pad[0] + lint3263Agent + pad[1], "--server", gql.URL})
		if err := root.Execute(); err != nil {
			t.Fatalf("pad %q: %v", pad, err)
		}
		if got := string(captured["AgentTaskLint"]); got != `{"ref":"`+lint3263Agent+`"}` {
			t.Errorf("pad %q: variables = %s; want the trimmed agent ref", pad, got)
		}
	}
}

// An older server rejects the unknown field as schema validation (exit 2). The message a person reads names the
// version skew and carries the server's own words (cli#3448).
func TestAgentTasksLint3441OlderServerValidationExit(t *testing.T) {
	resp := `{"errors":[{"message":"Cannot query field \"agentTaskLint\" on type \"Query\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	out, _, err := runLint3263(t, resp)
	if got := exitCodeFor(err); got != exitcode.Usage || out != "" {
		t.Fatalf("old server: exit = %d (%v), stdout %q; want exit 2, no output", got, err, out)
	}
	for _, want := range []string{"schema versions are out of sync", `Cannot query field "agentTaskLint"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("old server: the message must contain %q: %v", want, err)
		}
	}
}

// The --deep refusal in --json mode is the CLI's own usage error: the envelope's code is 2, its message names --deep,
// and it carries no serverCode. That absence is how a script tells it from ROLE_TASK_LINT_TOO_LARGE, also exit 2.
// --deep=false is refused the same way: the flag is refused in every form.
func TestAgentTasksLint3441DeepRefusalJSONEnvelope(t *testing.T) {
	for _, flag := range []string{"--deep", "--deep=true", "--deep=false"} {
		out, captured, err := runLint3263(t, lint3263CleanJSON, flag, "--json")
		if len(captured) != 0 || out != "" {
			t.Fatalf("%s: sent %v, stdout %q; the refusal sends and prints nothing", flag, keys3263(captured), out)
		}
		env := envelope2846(t, err)
		if code, _ := env["code"].(float64); int(code) != exitcode.Usage {
			t.Errorf("%s: envelope code = %v, want %d: %v", flag, env["code"], exitcode.Usage, env)
		}
		if msg, _ := env["message"].(string); !strings.Contains(msg, "--deep") || !strings.Contains(msg, "nothing was sent") {
			t.Errorf("%s: envelope message must name --deep and say nothing was sent: %v", flag, env)
		}
		if _, has := env["serverCode"]; has {
			t.Errorf("%s: the CLI's own refusal must carry no serverCode (only a server refusal does): %v", flag, env)
		}
	}
}

// The help states the facts a caller needs: the server floor, every exit code, the trim of the ref and that
// --deep=false is refused too. Fragments, not sentences, so the wording can move. Exit 2 is stated in four sentences
// (too many tasks, a blank ref, --deep, an older server), so each is pinned by its own clause, subject included: a
// bare "exit 2" would stay matched by the others when one sentence loses it (cli#3457). The count over Long catches a
// fifth sentence added without a pin, or one dropped whose clause was reworded into another.
func TestAgentTasksLint3441HelpStatesFloorExitsTrimAndDeep(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"agent", "tasks", "lint", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	help := strings.Join(strings.Fields(out.String()), " ")
	facts := []string{"0.71.0 or later", "exit 0", "exit 1", "exit 4", "exit 5", "whitespace around <agentRef> is dropped"}
	exit2Clauses := []string{
		"more tasks than the server lints at once is refused with the server's message (exit 2)",
		"an empty or blank reference is refused with exit 2",
		"The flag is refused in every form, --deep=false included, with exit 2",
		"an older server refuses the call (exit 2)",
	}
	for _, want := range append(facts, exit2Clauses...) {
		if !strings.Contains(help, want) {
			t.Errorf("agent tasks lint --help must state %q:\n%s", want, out.String())
		}
	}
	cmd, _, err := root.Find([]string{"agent", "tasks", "lint"})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Join(strings.Fields(cmd.Long), " ")
	if got := strings.Count(long, "exit 2"); got != len(exit2Clauses) {
		t.Errorf("agent tasks lint Long states exit 2 %d times, want %d (one per pinned clause):\n%s", got, len(exit2Clauses), cmd.Long)
	}
	// The --deep flag's own usage line restates the refusal, outside Long (cli#3469 LOCAL P3).
	if usage := cmd.Flag("deep").Usage; !strings.Contains(usage, "refused in every form (--deep=false too) with exit 2") {
		t.Errorf("--deep usage must state its refusal and exit 2: %q", usage)
	}
}

// The agentic-usage entry states the same floor and the exit 1 path.
func TestAgentTasksLint3441AgenticUsageStatesFloorAndExit1(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"agentic-usage"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var entry string
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "hadron agent tasks lint ") {
			entry = line
			break
		}
	}
	if entry == "" {
		t.Fatal("agentic-usage has no `hadron agent tasks lint` entry")
	}
	for _, want := range []string{"0.71.0 or later", "exit 1", "--deep=false", "whitespace"} {
		if !strings.Contains(entry, want) {
			t.Errorf("the agentic-usage entry must state %q:\n%s", want, entry)
		}
	}
}
