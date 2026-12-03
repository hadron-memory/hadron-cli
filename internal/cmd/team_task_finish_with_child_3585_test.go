package cmd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestFinishWithChild3585Wire(t *testing.T) {
	for _, verb := range []struct {
		name, op string
		args     []string
	}{
		{"create", "AgentTaskCreate", []string{"create", "T"}},
		{"update", "AgentTaskUpdate", []string{"update", "task1", "--title", "T"}},
		{"clone", "AgentTaskClone", []string{"clone", "task1"}},
	} {
		for _, c := range []struct {
			name  string
			flags []string
			want  any
		}{
			{"omitted", nil, nil}, {"enabled", []string{"--finish-with-child"}, true}, {"disabled", []string{"--finish-with-child=false"}, false},
		} {
			t.Run(verb.name+"/"+c.name, func(t *testing.T) {
				args := append([]string{"team", "task"}, verb.args...)
				args = append(args, c.flags...)
				responses := taskResponses()
				responses["AgentTaskFinishWithChildProbe"] = `{"data":{}}`
				responses["AgentTaskUpdate"] = `{"data":{"updateAgentTask":` + taskFieldsJSON + `}}`
				responses["AgentTaskClone"] = `{"data":{"cloneAgentTask":` + taskFieldsJSON + `}}`
				calls, _, err := runTeamTask(t, responses, args...)
				if err != nil {
					t.Fatal(err)
				}
				for _, call := range *calls {
					if call.Op == verb.op {
						input, _ := call.Vars["input"].(map[string]any)
						got, ok := input["finishWithChild"]
						if c.want == nil {
							if ok {
								t.Fatalf("unexpected field: %v", got)
							}
						} else if !ok || got != c.want {
							t.Fatalf("field = %v (present %v), want %v", got, ok, c.want)
						}
						return
					}
				}
				t.Fatalf("no %s call", verb.op)
			})
		}
	}
}

func TestFinishWithChild3585Get(t *testing.T) {
	r := taskResponses()
	r["AgentTaskGet"] = `{"data":{"agentTask":` + strings.TrimSuffix(taskFieldsJSON, "}") + `,"finishWithChild":true}}}`
	_, out, err := runTeamTask(t, r, "team", "task", "get", "task1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "finish with child: yes") {
		t.Fatalf("missing choice: %s", out)
	}
	_, out, err = runTeamTask(t, r, "team", "task", "get", "task1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"finishWithChild": true`) {
		t.Fatalf("missing JSON choice: %s", out)
	}
}

func TestFinishWithChild3585OldServerRefusesBeforeWrite(t *testing.T) {
	for _, verb := range []string{"create", "update", "clone"} {
		t.Run(verb, func(t *testing.T) {
			r := taskResponses()
			r["AgentTaskFinishWithChildProbe"] = `{"errors":[{"message":"Cannot query field \"finishWithChild\" on type \"AgentTask\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
			calls, _, err := runTeamTask(t, r, "team", "task", verb, "task1", "--finish-with-child=false")
			if err == nil || !strings.Contains(err.Error(), "newer server") {
				t.Fatalf("error = %v", err)
			}
			for _, call := range *calls {
				if call.Op == "AgentTaskCreate" || call.Op == "AgentTaskUpdate" || call.Op == "AgentTaskClone" {
					t.Fatalf("write sent: %s", call.Op)
				}
			}
		})
	}
}

func TestFinishWithChild3585OldServerGet(t *testing.T) {
	r := taskResponses()
	r["AgentTaskGet"] = `{"errors":[{"message":"Cannot query field \"finishWithChild\" on type \"AgentTask\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	r["AgentTaskGetNoEndConditions"] = r["AgentTaskGet"] // cli#3612: the middle rung rejects it too
	r["AgentTaskGetLegacy"] = `{"data":{"agentTask":` + taskFieldsJSON + `}}`
	_, out, err := runTeamTask(t, r, "team", "task", "get", "task1")
	if err != nil || !strings.Contains(out, "finish with child: unknown") {
		t.Fatalf("output %q error %v", out, err)
	}
	_, out, err = runTeamTask(t, r, "team", "task", "get", "task1", "--json")
	if err != nil || !strings.Contains(out, `"finishWithChild": null`) {
		t.Fatalf("output %q error %v", out, err)
	}
}

const finishWithChildSkew3588 = `{"errors":[{"message":"Cannot query field \"finishWithChild\" on type \"AgentTask\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`

func finishWithChildVerbs3588() []struct {
	name, op string
	args     []string
} {
	return []struct {
		name, op string
		args     []string
	}{
		{"create", "AgentTaskCreate", []string{"create", "T"}},
		{"update", "AgentTaskUpdate", []string{"update", "task1", "--title", "T"}},
		{"clone", "AgentTaskClone", []string{"clone", "task1"}},
	}
}

func finishWithChildResponses3588() map[string]string {
	r := taskResponses()
	r["AgentTaskFinishWithChildProbe"] = `{"data":{}}`
	r["AgentTaskUpdate"] = `{"data":{"updateAgentTask":` + taskFieldsJSON + `}}`
	r["AgentTaskClone"] = `{"data":{"cloneAgentTask":` + taskFieldsJSON + `}}`
	return r
}

func opIndex3588(calls []attnCall, op string) (first, count int) {
	first = -1
	for i, c := range calls {
		if c.Op == op {
			if first < 0 {
				first = i
			}
			count++
		}
	}
	return first, count
}

// A server that has the field is asked once, and before the write: the probe
// validates without changing a task, so a write that lands first would defeat it.
func TestFinishWithChild3588ProbePrecedesWrite(t *testing.T) {
	for _, verb := range finishWithChildVerbs3588() {
		for _, flag := range []string{"--finish-with-child", "--finish-with-child=false"} {
			t.Run(verb.name+"/"+flag, func(t *testing.T) {
				args := append(append([]string{"team", "task"}, verb.args...), flag)
				calls, _, err := runTeamTask(t, finishWithChildResponses3588(), args...)
				if err != nil {
					t.Fatal(err)
				}
				probe, probes := opIndex3588(*calls, "AgentTaskFinishWithChildProbe")
				write, writes := opIndex3588(*calls, verb.op)
				if probes != 1 || writes != 1 {
					t.Fatalf("probes %d, writes %d, want 1 and 1", probes, writes)
				}
				if probe > write {
					t.Fatalf("the probe (call %d) must precede the %s write (call %d)", probe, verb.op, write)
				}
			})
		}
	}
}

// An older server is never asked about a field the caller did not use: with the
// flag omitted nothing is probed and the write goes through.
func TestFinishWithChild3588OmittedFlagSendsNoProbeToOlderServer(t *testing.T) {
	for _, verb := range finishWithChildVerbs3588() {
		t.Run(verb.name, func(t *testing.T) {
			r := finishWithChildResponses3588()
			r["AgentTaskFinishWithChildProbe"] = finishWithChildSkew3588
			calls, _, err := runTeamTask(t, r, append([]string{"team", "task"}, verb.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if _, probes := opIndex3588(*calls, "AgentTaskFinishWithChildProbe"); probes != 0 {
				t.Fatalf("%d probes sent with the flag omitted", probes)
			}
			if _, writes := opIndex3588(*calls, verb.op); writes != 1 {
				t.Fatalf("writes = %d, want 1", writes)
			}
		})
	}
}

// The legacy read is the same task: against a server without finishWithChild,
// get returns everything it returns against one that has it (the dependency
// pages and the clone links included) except the choice, which is null.
func TestFinishWithChild3588OldServerGetKeepsTheWholeTask(t *testing.T) {
	task := strings.Replace(priorityTask1135(), `"result":null}`,
		`"result":null,"clonedFrom":{"id":"src1","handle":"AT1.1","title":"Source","status":"FINISHED"},`+
			`"clones":{"items":[{"id":"cl1","handle":"AT1.9","title":"Clone","status":"PENDING"}],"total":1,"hasMore":false}}`, 1)
	if !strings.Contains(task, `"clonedFrom"`) || !strings.Contains(task, `"clones"`) || !strings.Contains(task, `"id":"b1"`) {
		t.Fatal("fixture lacks the clone links or a dependency")
	}
	var legacyQuery string // the document the legacy rung sent (cli#3622)
	read := func(r map[string]string) map[string]any {
		t.Helper()
		calls, out, err := runTeamTask(t, r, "team", "task", "get", "task1", "--json")
		for _, c := range *calls {
			if c.Op == "AgentTaskGetLegacy" {
				legacyQuery = c.Query
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return m
	}
	newer := taskResponses()
	newer["AgentTaskGet"] = `{"data":{"agentTask":` + strings.TrimSuffix(task, "}") + `,"finishWithChild":true}}}`
	older := taskResponses()
	older["AgentTaskGet"] = finishWithChildSkew3588
	older["AgentTaskGetNoEndConditions"] = finishWithChildSkew3588 // cli#3612: the middle rung rejects it too
	older["AgentTaskGetLegacy"] = `{"data":{"agentTask":` + task + `}}`

	want, got := read(newer), read(older)
	// The fake answers by operation name and ignores the selection set, so the
	// output checks below prove the request only through the generated decoder.
	// Pin the request itself: dropping a selection from the legacy document must
	// fail here, not only by the decode dropping it (cli#3622).
	for _, sel := range []string{"clonedFrom {", "clones(limit: $clonesLimit, offset: $clonesOffset)"} {
		if !strings.Contains(legacyQuery, sel) {
			t.Fatalf("the legacy request does not select %q:\n%s", sel, legacyQuery)
		}
	}
	if strings.Contains(legacyQuery, "finishWithChild") {
		t.Fatalf("the legacy request must not select finishWithChild:\n%s", legacyQuery)
	}
	if want["finishWithChild"] != true || got["finishWithChild"] != nil {
		t.Fatalf("choice: newer %v, older %v", want["finishWithChild"], got["finishWithChild"])
	}
	want["finishWithChild"] = nil
	want["endConditions"] = nil // cli#3612: unknown on a server that lacks the field, [] on the newer one
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("legacy get changed the task:\nnewer %v\nolder %v", want, got)
	}
	// Equal maps alone would pass if both reads dropped the same thing: name what
	// the legacy read must still carry.
	if from, _ := got["clonedFrom"].(map[string]any); from["id"] != "src1" || from["handle"] != "AT1.1" {
		t.Fatalf("clonedFrom lost on the legacy read: %v", got["clonedFrom"])
	}
	clones, _ := got["clones"].(map[string]any)
	if items, _ := clones["items"].([]any); len(items) != 1 || clones["total"] != float64(1) {
		t.Fatalf("clones lost on the legacy read: %v", got["clones"])
	}
	blockedBy, _ := got["blockedBy"].(map[string]any)
	if items, _ := blockedBy["items"].([]any); len(items) != 1 {
		t.Fatalf("blockedBy lost on the legacy read: %v", got["blockedBy"])
	}
}

// update takes the flag as its only field: it is a change in itself, not a
// modifier that needs another flag beside it.
func TestFinishWithChild3588UpdateFlagAlone(t *testing.T) {
	for _, c := range []struct {
		flag string
		want bool
	}{{"--finish-with-child", true}, {"--finish-with-child=false", false}} {
		t.Run(c.flag, func(t *testing.T) {
			calls, _, err := runTeamTask(t, finishWithChildResponses3588(), "team", "task", "update", "task1", c.flag)
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range *calls {
				if call.Op != "AgentTaskUpdate" {
					continue
				}
				input, _ := call.Vars["input"].(map[string]any)
				if len(input) != 1 || input["finishWithChild"] != c.want {
					t.Fatalf("input = %v, want only finishWithChild=%v", input, c.want)
				}
				return
			}
			t.Fatal("no AgentTaskUpdate call")
		})
	}
}
