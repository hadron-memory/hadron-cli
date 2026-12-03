package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3612 (hadron-server#5971, cor:agt:050:08): task end conditions.
// --end-condition on create/update/clone, --clear-end-conditions on update and
// clone, the `task get` line and the `task finish` refusal.

func endConditionResponses3612() map[string]string {
	r := cloneResponses1565()
	r["AgentTaskUpdate"] = `{"data":{"updateAgentTask":` + taskFieldsJSON + `}}`
	return r
}

// inputOf3612 runs argv and returns the named mutation's input object.
func inputOf3612(t *testing.T, op string, argv ...string) map[string]json.RawMessage {
	t.Helper()
	calls, _, err := runTeamTask(t, endConditionResponses3612(), argv...)
	if err != nil {
		t.Fatalf("%v: %v", argv, err)
	}
	var v struct {
		Input map[string]json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(c2Mutation(t, calls, op).RawVars, &v); err != nil {
		t.Fatal(err)
	}
	return v.Input
}

func TestEndConditionsCreate3612(t *testing.T) {
	in := inputOf3612(t, "AgentTaskCreate", "team", "task", "create", "T")
	if _, ok := in["endConditions"]; ok {
		t.Fatalf("no flag must omit the field: %s", in)
	}
	in = inputOf3612(t, "AgentTaskCreate", "team", "task", "create", "T", "--end-condition", "seats_started", "--end-condition", "PR_FROZEN")
	if got := string(in["endConditions"]); got != `["SEATS_STARTED","PR_FROZEN"]` {
		t.Fatalf("endConditions = %s", got)
	}
}

func TestEndConditionsUpdate3612(t *testing.T) {
	// omitted: another field is sent, endConditions is absent (preserve)
	in := inputOf3612(t, "AgentTaskUpdate", "team", "task", "update", "AT0.12", "--title", "x")
	if _, ok := in["endConditions"]; ok {
		t.Fatalf("omitted must preserve: %s", in)
	}
	in = inputOf3612(t, "AgentTaskUpdate", "team", "task", "update", "AT0.12", "--end-condition", "PR_FROZEN")
	if got := string(in["endConditions"]); got != `["PR_FROZEN"]` || len(in) != 1 {
		t.Fatalf("list replaces: %s", in)
	}
	in = inputOf3612(t, "AgentTaskUpdate", "team", "task", "update", "AT0.12", "--clear-end-conditions")
	if got := string(in["endConditions"]); got != `[]` || len(in) != 1 {
		t.Fatalf("clear sends []: %s", in)
	}
}

func TestEndConditionsClone3612(t *testing.T) {
	in := inputOf3612(t, "AgentTaskClone", "team", "task", "clone", "AT0.12")
	if len(in) != 0 {
		t.Fatalf("omitted keeps the source's: %s", in)
	}
	in = inputOf3612(t, "AgentTaskClone", "team", "task", "clone", "AT0.12", "--end-condition", "SEATS_STARTED")
	if got := string(in["endConditions"]); got != `["SEATS_STARTED"]` || len(in) != 1 {
		t.Fatalf("list sets: %s", in)
	}
	in = inputOf3612(t, "AgentTaskClone", "team", "task", "clone", "AT0.12", "--clear-end-conditions")
	if got := string(in["endConditions"]); got != `[]` || len(in) != 1 {
		t.Fatalf("clear sends []: %s", in)
	}
}

// Contradictions, repeats and unknown values are refused before any call.
func TestEndConditionsRefusedBeforeAnyCall3612(t *testing.T) {
	for name, argv := range map[string][]string{
		"update both":     {"team", "task", "update", "AT0.12", "--end-condition", "PR_FROZEN", "--clear-end-conditions"},
		"clone both":      {"team", "task", "clone", "AT0.12", "--end-condition", "PR_FROZEN", "--clear-end-conditions"},
		"create repeat":   {"team", "task", "create", "T", "--end-condition", "PR_FROZEN", "--end-condition", "pr_frozen"},
		"update repeat":   {"team", "task", "update", "AT0.12", "--end-condition", "SEATS_STARTED", "--end-condition", "SEATS_STARTED"},
		"clone repeat":    {"team", "task", "clone", "AT0.12", "--end-condition", "PR_FROZEN", "--end-condition", "PR_FROZEN"},
		"create unknown":  {"team", "task", "create", "T", "--end-condition", "REVIEWED"},
		"update empty":    {"team", "task", "update", "AT0.12", "--end-condition", ""},
		"create no clear": {"team", "task", "create", "T", "--clear-end-conditions"},
	} {
		t.Run(name, func(t *testing.T) {
			calls, _, err := runTeamTask(t, endConditionResponses3612(), argv...)
			if err == nil {
				t.Fatal("must be refused")
			}
			if code := exitCodeFor(err); code != exitcode.Usage {
				t.Fatalf("exit %d, want %d (usage): %v", code, exitcode.Usage, err)
			}
			// Nothing about a task is read or written: no AgentTask operation at all.
			for _, c := range *calls {
				if strings.HasPrefix(c.Op, "AgentTask") {
					t.Fatalf("a task call was sent: %s", c.Op)
				}
			}
		})
	}
}

func withEndConditions3612(list string) string {
	return strings.TrimSuffix(taskFieldsJSON, "}") + `,"endConditions":` + list + `}`
}

func TestEndConditionsGet3612(t *testing.T) {
	for list, want := range map[string]string{
		`["PR_FROZEN","SEATS_STARTED"]`: "end conditions: PR_FROZEN, SEATS_STARTED",
		`[]`:                            "end conditions: none",
	} {
		r := taskResponses()
		r["AgentTaskGet"] = `{"data":{"agentTask":` + withEndConditions3612(list) + `}}`
		_, out, err := runTeamTask(t, r, "team", "task", "get", "task1")
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("text %q (%v), want %q", out, err, want)
		}
		_, out, err = runTeamTask(t, r, "team", "task", "get", "task1", "--json")
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			EndConditions []string `json:"endConditions"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil || got.EndConditions == nil {
			t.Fatalf("endConditions must be an array, never null: %s", out)
		}
		if want := strings.Count(list, `"`) / 2; len(got.EndConditions) != want {
			t.Fatalf("endConditions = %v, want %d", got.EndConditions, want)
		}
	}
}

func TestEndConditionsGetOlderServer3612(t *testing.T) {
	r := taskResponses()
	r["AgentTaskGet"] = `{"errors":[{"message":"Cannot query field \"endConditions\" on type \"AgentTask\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	r["AgentTaskGetNoEndConditions"] = `{"errors":[{"message":"Cannot query field \"finishWithChild\" on type \"AgentTask\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	r["AgentTaskGetLegacy"] = `{"data":{"agentTask":` + taskFieldsJSON + `}}`
	_, out, err := runTeamTask(t, r, "team", "task", "get", "task1")
	if err != nil || !strings.Contains(out, "end conditions: unknown (older server)") {
		t.Fatalf("output %q error %v", out, err)
	}
}

const unmet3612 = `{"data":null,"errors":[{"message":"A stated end condition does not hold.","path":["finishAgentTask"],"extensions":{"code":"TASK_END_CONDITION_UNMET","conditions":["SEATS_STARTED","PR_FROZEN"]}}]}`

func TestEndConditionsFinishRefusal3612(t *testing.T) {
	argv := []string{"team", "task", "finish", "task1", "--outcome", "done"}
	r := taskResponses()
	r["AgentTaskFinish"] = unmet3612
	for _, jsonMode := range []bool{false, true} {
		args := argv
		if jsonMode {
			args = append(append([]string{}, argv...), "--json")
		}
		run := runTeamTaskFactory(t, r, args...)
		if run.Err == nil {
			t.Fatal("must be refused")
		}
		var stderr bytes.Buffer
		run.Factory.IOStreams.ErrOut = &stderr
		code := renderFailure(run.Factory, args, run.Err)
		if code != exitcode.Conflict {
			t.Fatalf("exit %d, want %d (the task's state, not the argument)", code, exitcode.Conflict)
		}
		text := run.Out.String() + stderr.String()
		if !jsonMode {
			if !strings.Contains(text, "cannot finish: end condition not met: SEATS_STARTED, PR_FROZEN") {
				t.Fatalf("text %q", text)
			}
			continue
		}
		var env struct {
			Error struct {
				Extensions struct {
					Code       string   `json:"code"`
					Conditions []string `json:"conditions"`
				} `json:"extensions"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(text), &env); err != nil {
			t.Fatalf("%v: %s", err, text)
		}
		if e := env.Error.Extensions; e.Code != "TASK_END_CONDITION_UNMET" || strings.Join(e.Conditions, ",") != "SEATS_STARTED,PR_FROZEN" {
			t.Fatalf("envelope %s", text)
		}
	}
}

// Help says exactly what the server judges (cor:agt:050:08) and nothing more.
func TestEndConditionsHelp3612(t *testing.T) {
	for _, verb := range []string{"create", "update", "clone"} {
		out := helpText(t, verb)
		for _, want := range []string{"--end-condition", "PR_FROZEN", "SEATS_STARTED", "has a frozen head", "every scheduled review seat is started at the latest frozen head", "STARTED or FINISHED", "superseded"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s help missing %q", verb, want)
			}
		}
		if verb != "create" && !strings.Contains(out, "--clear-end-conditions") {
			t.Errorf("%s help missing --clear-end-conditions", verb)
		}
		// The issue number itself lives in agentic-usage and the PR: help carries no
		// issue numbers (help_citations_2525_test.go).
		if !strings.Contains(out, "MCP surface do not take them yet") {
			t.Errorf("%s help must say the MCP twin does not take end conditions", verb)
		}
	}
}

// A batch file's task object follows the generated create input, so a named
// endConditions reaches the wire by its API name and an unnamed one stays absent.
func TestEndConditionsBatchFilePassThrough3612(t *testing.T) {
	p := writeBatch1565(t, `[{"task":{"title":"a","endConditions":["PR_FROZEN"]}},{"task":{"title":"b"}}]`)
	calls, _, err := runTeamTask(t, batchResponses1565(2, ""), "team", "task", "create", "--batch-file", p)
	if err != nil {
		t.Fatal(err)
	}
	var v batchVars1565
	if err := json.Unmarshal(c2Mutation(t, calls, "AgentTaskCreateBatch").RawVars, &v); err != nil {
		t.Fatal(err)
	}
	if string(v.Tasks[0]) != `{"task":{"title":"a","endConditions":["PR_FROZEN"]}}` || string(v.Tasks[1]) != `{"task":{"title":"b"}}` {
		t.Fatalf("items = %s / %s", v.Tasks[0], v.Tasks[1])
	}
}

// The instructed documents carry the same wire value (their own annotations).
func TestEndConditionsInstructedWire3612(t *testing.T) {
	ins := []string{"--instruction", "team-chat-message:" + taskInstructionRef2422}
	r := endConditionResponses3612()
	r["AgentTaskCreateInstructed"] = `{"data":{"createAgentTask":` + taskFieldsJSON + `}}`
	r["AgentTaskUpdateInstructed"] = `{"data":{"updateAgentTask":` + taskFieldsJSON + `}}`
	for _, c := range []struct {
		op, want string
		argv     []string
	}{
		{"AgentTaskCreateInstructed", `["PR_FROZEN"]`, append([]string{"team", "task", "create", "T", "--source", "https://x/1", "--end-condition", "PR_FROZEN"}, ins...)},
		{"AgentTaskUpdateInstructed", `["SEATS_STARTED"]`, append([]string{"team", "task", "update", "task1", "--end-condition", "SEATS_STARTED"}, ins...)},
		{"AgentTaskUpdateInstructed", `[]`, append([]string{"team", "task", "update", "task1", "--clear-end-conditions"}, ins...)},
	} {
		calls, _, err := runTeamTask(t, r, c.argv...)
		if err != nil {
			t.Fatal(err)
		}
		var v struct {
			Input map[string]json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(c2Mutation(t, calls, c.op).RawVars, &v); err != nil {
			t.Fatal(err)
		}
		if got := string(v.Input["endConditions"]); got != c.want {
			t.Fatalf("%s endConditions = %s, want %s", c.op, got, c.want)
		}
	}
}

// The older-server ladder keeps what the server still has (cli#3612 review F1).
func TestEndConditionsGetLadder3612(t *testing.T) {
	const noEC = `{"errors":[{"message":"Cannot query field \"endConditions\" on type \"AgentTask\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	const noFWC = `{"errors":[{"message":"Cannot query field \"finishWithChild\" on type \"AgentTask\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	// finishWithChild without endConditions: the choice survives, the conditions are unknown.
	r := taskResponses()
	r["AgentTaskGet"] = noEC
	r["AgentTaskGetNoEndConditions"] = `{"data":{"agentTask":` + strings.TrimSuffix(taskFieldsJSON, "}") + `,"finishWithChild":true}}}`
	_, out, err := runTeamTask(t, r, "team", "task", "get", "task1")
	if err != nil || !strings.Contains(out, "finish with child: yes") || !strings.Contains(out, "end conditions: unknown (older server)") {
		t.Fatalf("text %q (%v)", out, err)
	}
	_, out, err = runTeamTask(t, r, "team", "task", "get", "task1", "--json")
	if err != nil || !strings.Contains(out, `"finishWithChild": true`) || !strings.Contains(out, `"endConditions": null`) {
		t.Fatalf("json %q (%v)", out, err)
	}
	// neither field: the legacy document, both unknown
	r = taskResponses()
	r["AgentTaskGet"] = noFWC
	r["AgentTaskGetNoEndConditions"] = noFWC
	r["AgentTaskGetLegacy"] = `{"data":{"agentTask":` + taskFieldsJSON + `}}`
	_, out, err = runTeamTask(t, r, "team", "task", "get", "task1")
	if err != nil || !strings.Contains(out, "finish with child: unknown") || !strings.Contains(out, "end conditions: unknown (older server)") {
		t.Fatalf("text %q (%v)", out, err)
	}
}

// A hostile condition name cannot reach the terminal (review F2); JSON stays faithful.
func TestEndConditionsGetSanitised3612(t *testing.T) {
	r := taskResponses()
	r["AgentTaskGet"] = `{"data":{"agentTask":` + withEndConditions3612(`["PR_FROZEN\u001b[31m","X\nINJECTED: line"]`) + `}}`
	_, out, err := runTeamTask(t, r, "team", "task", "get", "task1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(out, 0x1b) || strings.Contains(out, "\nINJECTED") {
		t.Fatalf("raw control or injected line reached the text output: %q", out)
	}
}

// A recognised refusal with no usable names still gets the fixed words (review F4).
func TestEndConditionsFinishRefusalWithoutNames3612(t *testing.T) {
	r := taskResponses()
	r["AgentTaskFinish"] = `{"data":null,"errors":[{"message":"A stated end condition does not hold.","path":["finishAgentTask"],"extensions":{"code":"TASK_END_CONDITION_UNMET"}}]}`
	run := runTeamTaskFactory(t, r, "team", "task", "finish", "task1", "--outcome", "done")
	if run.Err == nil || !strings.Contains(run.Err.Error(), "cannot finish: an end condition is not met") {
		t.Fatalf("error %v", run.Err)
	}
	if exitCodeFor(run.Err) != exitcode.Conflict {
		t.Fatalf("exit %d", exitCodeFor(run.Err))
	}
}

// The joined line is bounded however long the response's list is (blind review P2).
func TestEndConditionsLineBounded3612(t *testing.T) {
	names := make([]string, 40)
	for i := range names {
		names[i] = fmt.Sprintf(`"COND_%d"`, i)
	}
	r := taskResponses()
	r["AgentTaskGet"] = `{"data":{"agentTask":` + withEndConditions3612("["+strings.Join(names, ",")+"]") + `}}`
	_, out, err := runTeamTask(t, r, "team", "task", "get", "task1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "COND_7 (and 32 more)") || strings.Contains(out, "COND_8") {
		t.Fatalf("line not bounded: %q", out)
	}
	_, js, err := runTeamTask(t, r, "team", "task", "get", "task1", "--json")
	if err != nil || !strings.Contains(js, "COND_39") {
		t.Fatalf("json must stay faithful: %v %s", err, js)
	}
	// the finish refusal is bounded the same way
	cond := strings.Join(names, ",")
	r = taskResponses()
	r["AgentTaskFinish"] = `{"data":null,"errors":[{"message":"x","path":["finishAgentTask"],"extensions":{"code":"TASK_END_CONDITION_UNMET","conditions":[` + cond + `]}}]}`
	run := runTeamTaskFactory(t, r, "team", "task", "finish", "task1", "--outcome", "done")
	if run.Err == nil || !strings.Contains(run.Err.Error(), "COND_7 (and 32 more)") || strings.Contains(run.Err.Error(), "COND_8") {
		t.Fatalf("refusal not bounded: %v", run.Err)
	}
}
