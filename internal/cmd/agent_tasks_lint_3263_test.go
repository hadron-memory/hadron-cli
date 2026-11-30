package cmd

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3263: `hadron agent tasks lint <agent>` is a thin wrapper over hadron-server#5170's agentTaskLint read. The CLI
// computes nothing: every finding, severity, rule id, URN, quote and message is the server's, rendered as given. It owns
// only the text layout and the exit code: non-zero (5) exactly when the run has an ERROR finding, in text and --json
// alike. --deep is refused before any request (exit 2, "the server does not offer this"), never a silent default run.

const lint3263Agent = "hrn:agent:acme.com:engineer"

// Two findings: an ERROR dead-link (into a memory the caller cannot read, which the server words exactly like a link to
// a missing node) and a WARNING near-duplicate naming two tasks.
const lint3263WithErrorJSON = `{"data":{"agentTaskLint":{"taskCount":7,"errorCount":1,"findings":[
 {"severity":"ERROR","rule":"dead-link","taskUrns":["hrn:node:acme.com:eng-system:tasks:ship"],"quote":"[[hrn:node:acme.com:secret:tasks:x]]","message":"This link does not resolve to a live node you can read; remove it or point it at the task that replaced it."},
 {"severity":"WARNING","rule":"near-duplicate","taskUrns":["hrn:node:acme.com:eng-system:tasks:a","hrn:node:acme.com:eng-system:tasks:b"],"quote":null,"message":"Two abstracts overlap; merge one into the other."}]}}}`

const lint3263CleanJSON = `{"data":{"agentTaskLint":{"taskCount":4,"errorCount":0,"findings":[
 {"severity":"INFO","rule":"abstract-stale","taskUrns":["hrn:node:acme.com:eng-system:tasks:a"],"quote":null,"message":"The abstract may no longer match the body; re-read it and rewrite it if it drifted."}]}}}`

func runLint3263(t *testing.T, resp string, extra ...string) (string, map[string]json.RawMessage, error) {
	t.Helper()
	gql, captured := captureGraphQL(t, map[string]string{"AgentTaskLint": resp})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append([]string{"agent", "tasks", "lint", lint3263Agent, "--server", gql.URL}, extra...))
	err := root.Execute()
	return out.String(), captured, err
}

// Acceptance 1 (red): the server's findings are printed, every field of each, and an ERROR finding exits 5.
func TestAgentTasksLintPrintsFindingsAndExitsOnError(t *testing.T) {
	out, captured, err := runLint3263(t, lint3263WithErrorJSON)
	if got := exitCodeFor(err); got != exitcode.Conflict {
		t.Fatalf("exit = %d (%v), want %d: an ERROR finding exits non-zero", got, err, exitcode.Conflict)
	}
	if got := string(captured["AgentTaskLint"]); got != `{"ref":"`+lint3263Agent+`"}` {
		t.Errorf("variables = %s, want only the agent ref", got)
	}
	for _, want := range []string{
		"ERROR", "dead-link", "hrn:node:acme.com:eng-system:tasks:ship", "[[hrn:node:acme.com:secret:tasks:x]]",
		"This link does not resolve to a live node you can read; remove it or point it at the task that replaced it.",
		"WARNING", "near-duplicate", "hrn:node:acme.com:eng-system:tasks:a", "hrn:node:acme.com:eng-system:tasks:b",
		"Two abstracts overlap; merge one into the other.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// Acceptance 1: no ERROR finding exits 0, even with INFO or WARNING findings printed.
func TestAgentTasksLintExitsZeroWithoutErrors(t *testing.T) {
	out, _, err := runLint3263(t, lint3263CleanJSON)
	if err != nil {
		t.Fatalf("exit %d (%v), want 0 without an ERROR finding", exitCodeFor(err), err)
	}
	if !strings.Contains(out, "abstract-stale") {
		t.Errorf("the INFO finding must still print:\n%s", out)
	}
}

// Acceptance 2: --json is the server's report field for field (rule ids as given), and the exit rule is the same.
func TestAgentTasksLintJSONMatchesServerAndExitRule(t *testing.T) {
	for _, tc := range []struct {
		resp string
		exit int
	}{{lint3263WithErrorJSON, exitcode.Conflict}, {lint3263CleanJSON, exitcode.OK}} {
		out, _, err := runLint3263(t, tc.resp, "--json")
		if got := exitCodeFor(err); got != tc.exit {
			t.Fatalf("--json exit = %d (%v), want %d", got, err, tc.exit)
		}
		var server struct {
			Data struct {
				AgentTaskLint any `json:"agentTaskLint"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(tc.resp), &server); err != nil {
			t.Fatal(err)
		}
		var got any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("--json output is not JSON: %v\n%s", err, out)
		}
		wantB, _ := json.Marshal(server.Data.AgentTaskLint)
		gotB, _ := json.Marshal(got)
		if string(gotB) != string(wantB) {
			t.Errorf("--json = %s\nwant the server's report %s", gotB, wantB)
		}
	}
}

// Acceptance 2: an empty findings list is [] in --json, never null.
func TestAgentTasksLintJSONEmptyFindingsIsArray(t *testing.T) {
	out, _, err := runLint3263(t, `{"data":{"agentTaskLint":{"taskCount":0,"errorCount":0,"findings":[]}}}`, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"findings": []`) && !strings.Contains(out, `"findings":[]`) {
		t.Errorf("findings must render as []:\n%s", out)
	}
}

// Acceptance 3: two runs over one answer print byte-identical output (no clock, ordering or randomness of the CLI's).
func TestAgentTasksLintIsDeterministic(t *testing.T) {
	for _, mode := range [][]string{nil, {"--json"}} {
		a, _, errA := runLint3263(t, lint3263WithErrorJSON, mode...)
		b, _, errB := runLint3263(t, lint3263WithErrorJSON, mode...)
		// cli#3441: both runs must exit as the report says (5, an ERROR finding) and print the report, so two
		// identical failures (or two empty outputs) never pass as determinism.
		if exitCodeFor(errA) != exitcode.Conflict || exitCodeFor(errB) != exitcode.Conflict {
			t.Errorf("%v: exits = %d, %d (%v, %v), want %d for both", mode, exitCodeFor(errA), exitCodeFor(errB), errA, errB, exitcode.Conflict)
		}
		if !strings.Contains(a, "dead-link") || !strings.Contains(a, "near-duplicate") {
			t.Errorf("%v: the output lacks the report's findings:\n%s", mode, a)
		}
		if a == "" || a != b {
			t.Errorf("%v: two runs differ or are empty:\n%s\n---\n%s", mode, a, b)
		}
	}
}

// Acceptance 4: a dead link into an unreadable memory renders byte-identically to a dead link to a missing node when the
// server answers them alike. The CLI resolves nothing and adds no gloss: the only bytes that differ are the quote's.
func TestAgentTasksLintDeadLinkNeverEnriched(t *testing.T) {
	finding := func(target string) string {
		return `{"data":{"agentTaskLint":{"taskCount":1,"errorCount":1,"findings":[{"severity":"ERROR","rule":"dead-link","taskUrns":["hrn:node:acme.com:eng-system:tasks:ship"],"quote":"[[` + target + `]]","message":"This link does not resolve to a live node you can read; remove it or point it at the task that replaced it."}]}}}`
	}
	const unreadable, missing = "hrn:node:acme.com:secret:tasks:x", "hrn:node:acme.com:eng-system:tasks:y"
	for _, mode := range [][]string{nil, {"--json"}} {
		a, capA, errA := runLint3263(t, finding(unreadable), mode...)
		b, _, errB := runLint3263(t, finding(missing), mode...)
		// cli#3441: both are an ERROR run (exit 5) that prints the finding; an empty output would pass the
		// comparison and the gloss check below vacuously.
		if exitCodeFor(errA) != exitcode.Conflict || exitCodeFor(errB) != exitcode.Conflict {
			t.Errorf("%v: exits = %d, %d (%v, %v), want %d for both", mode, exitCodeFor(errA), exitCodeFor(errB), errA, errB, exitcode.Conflict)
		}
		if !strings.Contains(a, unreadable) || !strings.Contains(b, missing) || !strings.Contains(a, "dead-link") {
			t.Errorf("%v: each output must print its finding:\n%s\n---\n%s", mode, a, b)
		}
		if strings.ReplaceAll(a, unreadable, missing) != b {
			t.Errorf("%v: the two dead links render differently beyond their quoted target:\n%s\n---\n%s", mode, a, b)
		}
		if len(capA) != 1 {
			t.Errorf("%v: the CLI must send only the lint read (no lookup of the target), sent %v", mode, keys3263(capA))
		}
		for _, gloss := range []string{"deleted", "not readable", "unreadable", "forbidden", "missing"} {
			if strings.Contains(strings.ToLower(a), gloss) {
				t.Errorf("%v: the CLI added %q to a finding the server left plain:\n%s", mode, gloss, a)
			}
		}
	}
}

// Acceptance 5 (red): --deep is refused before any request, on exit 2, and never falls back to the default run.
func TestAgentTasksLintDeepRefusedWithoutRequest(t *testing.T) {
	for _, mode := range [][]string{{"--deep"}, {"--deep", "--json"}} {
		out, captured, err := runLint3263(t, lint3263CleanJSON, mode...)
		if got := exitCodeFor(err); got != exitcode.Usage {
			t.Fatalf("%v: exit = %d (%v), want %d (the server does not offer this)", mode, got, err, exitcode.Usage)
		}
		if exitcode.Usage == exitcode.Conflict {
			t.Fatal("the --deep refusal must be distinguishable from an error-findings exit")
		}
		if len(captured) != 0 {
			t.Errorf("%v: --deep sent %v; it must send nothing", mode, keys3263(captured))
		}
		if strings.Contains(out, "abstract-stale") {
			t.Errorf("%v: --deep fell back to the default run:\n%s", mode, out)
		}
		if err == nil || !strings.Contains(err.Error(), "--deep") {
			t.Errorf("%v: the refusal must name --deep: %v", mode, err)
		}
	}
}

// Acceptance 6: the server's typed refusals reach the caller with the server's message and the mapped exit; the CLI adds
// no text that would tell an unknown Agent from an unreadable one, and sends one request.
func TestAgentTasksLintRefusalsPassThrough(t *testing.T) {
	for _, tc := range []struct {
		code string
		want int
	}{{"AGENT_NOT_FOUND", exitcode.NotFound}, {"FORBIDDEN", exitcode.Forbidden}, {"UNAUTHENTICATED", exitcode.AuthRequired}} {
		msg := "server says: " + tc.code
		out, captured, err := runLint3263(t, `{"errors":[{"message":"`+msg+`","extensions":{"code":"`+tc.code+`"}}]}`)
		if got := exitCodeFor(err); got != tc.want {
			t.Errorf("%s: exit = %d (%v), want %d", tc.code, got, err, tc.want)
		}
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: the server's message must reach the caller: %v", tc.code, err)
		}
		if out != "" || len(captured) != 1 {
			t.Errorf("%s: out=%q requests=%v", tc.code, out, keys3263(captured))
		}
	}
}

// The size cap is the server's typed refusal too: passed through on exit 2 (codeForExtension's _TOO_LARGE rule, as
// documented), never read as an all-clear.
func TestAgentTasksLintTooLargeIsNotAnAllClear(t *testing.T) {
	msg := "This Agent has 1501 tasks; the linter reads at most 1500 at once."
	out, _, err := runLint3263(t, `{"errors":[{"message":"`+msg+`","extensions":{"code":"ROLE_TASK_LINT_TOO_LARGE","limit":1500,"count":1501}}]}`)
	if exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), msg) {
		t.Fatalf("ROLE_TASK_LINT_TOO_LARGE must fail with the server's message on exit 2 (the _TOO_LARGE rule): exit %d, %v", exitCodeFor(err), err)
	}
	if out != "" {
		t.Errorf("nothing may print on stdout: %q", out)
	}
}

// Fail closed: an ERROR finding exits non-zero even if the server's errorCount disagrees, and errorCount above zero
// exits non-zero even with no ERROR row. The CLI never reads a run with an error as clean.
func TestAgentTasksLintExitFailsClosed(t *testing.T) {
	for name, resp := range map[string]string{
		"error row, count 0": `{"data":{"agentTaskLint":{"taskCount":1,"errorCount":0,"findings":[{"severity":"ERROR","rule":"structure-loc","taskUrns":["u"],"quote":"x","message":"m"}]}}}`,
		"count 1, no row":    `{"data":{"agentTaskLint":{"taskCount":1,"errorCount":1,"findings":[]}}}`,
	} {
		_, _, err := runLint3263(t, resp)
		if exitCodeFor(err) != exitcode.Conflict {
			t.Errorf("%s: exit = %d (%v), want %d", name, exitCodeFor(err), err, exitcode.Conflict)
		}
	}
}

func keys3263(m map[string]json.RawMessage) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	return out
}

// An answer with no report (null or absent) is a failure, never a crash and never an all-clear exit 0.
func TestAgentTasksLintMissingReportIsNotAnAllClear(t *testing.T) {
	for _, resp := range []string{`{"data":{}}`, `{"data":{"agentTaskLint":null}}`} {
		for _, mode := range [][]string{nil, {"--json"}} {
			out, _, err := runLint3263(t, resp, mode...)
			if exitCodeFor(err) != exitcode.Error || out != "" {
				t.Errorf("%s %v: exit=%d (%v) out=%q, want exit 1 and nothing on stdout", resp, mode, exitCodeFor(err), err, out)
			}
		}
	}
}

// A refusal keeps the server's code for the --json error envelope (serverCode): ROLE_TASK_LINT_TOO_LARGE and the --deep
// refusal share exit 2, so the code is how a script tells them apart.
func TestAgentTasksLintRefusalKeepsServerCode(t *testing.T) {
	_, _, err := runLint3263(t, `{"errors":[{"message":"too many","extensions":{"code":"ROLE_TASK_LINT_TOO_LARGE","limit":1500,"count":1501}}]}`, "--json")
	var coded interface{ ServerCode() string }
	if !errors.As(err, &coded) || coded.ServerCode() != "ROLE_TASK_LINT_TOO_LARGE" {
		t.Fatalf("the refusal must carry serverCode ROLE_TASK_LINT_TOO_LARGE: %v", err)
	}
}

// The counts line is the server's taskCount and errorCount and the number of findings it sent.
func TestAgentTasksLintCountsLine(t *testing.T) {
	out, _, _ := runLint3263(t, lint3263WithErrorJSON)
	if first := strings.SplitN(out, "\n", 2)[0]; first != "tasks: 7, findings: 2, errors: 1" {
		t.Errorf("first line = %q", first)
	}
}
