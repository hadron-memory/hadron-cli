package cmd

import (
	"encoding/json"
	"reflect"
	"slices"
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
				// cli#3588: a named flag probes the server once, before the
				// write; an omitted one does not probe at all.
				var order []string
				for _, call := range *calls {
					if call.Op == "AgentTaskFinishWithChildProbe" || call.Op == verb.op {
						order = append(order, call.Op)
					}
				}
				wantOrder := []string{"AgentTaskFinishWithChildProbe", verb.op}
				if c.want == nil {
					wantOrder = []string{verb.op}
				}
				if !slices.Equal(order, wantOrder) {
					t.Fatalf("calls = %v, want %v", order, wantOrder)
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

// cli#3588: against a server without the field, a command that leaves the flag
// out asks nothing about it and still writes.
func TestFinishWithChild3588OldServerOmittedSendsNoProbe(t *testing.T) {
	for _, verb := range []struct {
		name, op string
		args     []string
	}{
		{"create", "AgentTaskCreate", []string{"create", "T"}},
		{"update", "AgentTaskUpdate", []string{"update", "task1", "--title", "T"}},
		{"clone", "AgentTaskClone", []string{"clone", "task1"}},
	} {
		t.Run(verb.name, func(t *testing.T) {
			r := taskResponses()
			r["AgentTaskFinishWithChildProbe"] = `{"errors":[{"message":"Cannot query field \"finishWithChild\" on type \"AgentTask\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
			r["AgentTaskUpdate"] = `{"data":{"updateAgentTask":` + taskFieldsJSON + `}}`
			r["AgentTaskClone"] = `{"data":{"cloneAgentTask":` + taskFieldsJSON + `}}`
			calls, _, err := runTeamTask(t, r, append([]string{"team", "task"}, verb.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			writes := 0
			for _, call := range *calls {
				switch call.Op {
				case "AgentTaskFinishWithChildProbe":
					t.Fatal("probe sent without the flag")
				case verb.op:
					writes++
				}
			}
			if writes != 1 {
				t.Fatalf("%s sent %d times", verb.op, writes)
			}
		})
	}
}

// cli#3588: the fallback read loses only the finish-with-child choice. Every
// other part of the task, its dependency pages and clone links included, prints
// as it does from a server that has the field.
func TestFinishWithChild3588LegacyGetKeepsWholeTask(t *testing.T) {
	const task = `{"id":"task1","handle":"AT0.7","taskNumber":"7","appId":"capp100000000000000000000",
		"priority":2,"blocked":true,
		"blockedBy":{"total":2,"hasMore":true,"items":[{"id":"b1","handle":"AT0.5","title":"first","status":"STARTED"}]},
		"blocks":{"total":1,"hasMore":false,"items":[{"id":"b2","handle":"AT0.9","title":"later","status":"PENDING"}]},
		"title":"Fix the build","description":"it flakes","status":"STARTED","queued":false,"waitingOnChildren":true,
		"owner":{"id":"wkr1","kind":"WORKER","name":"Iris","urn":"hrn:worker:acme.com:eng:iris"},
		"assignee":{"id":"wkr2","kind":"WORKER","name":"Rufus","urn":"hrn:worker:acme.com:eng:rufus"},
		"assignedBy":{"id":"u1","kind":"USER","name":"holger","urn":null},
		"createdBy":{"id":"u1","kind":"USER","name":"holger","urn":null},
		"isProject":false,"parentTaskId":"parent1","tags":["ci"],"source":"https://github.com/acme/app/issues/12",
		"externalId":"acme/app#12","references":[{"kind":"pull-request","target":"https://github.com/acme/app/pull/13","label":"fix"}],
		"startBy":"2026-10-13T09:00:00Z","finishBy":"2026-10-14T09:00:00Z","createdAt":"2026-10-12T00:00:00Z",
		"updatedAt":"2026-10-12T01:00:00Z","startedAt":"2026-10-12T01:00:00Z","closeSessionWhenDone":true,
		"requirements":{"role":"qa","familyIn":["claude"],"excludeWorkerIds":["wkr9"]},
		"properties":{"review":"local"},
		"clonedFrom":{"id":"src1","handle":"AT0.3","title":"the old one","status":"FINISHED"},
		"clones":{"total":3,"hasMore":true,"items":[{"id":"c1","handle":"AT0.20","title":"copy","status":"PENDING"}]}`
	current := taskResponses()
	current["AgentTaskGet"] = `{"data":{"agentTask":` + task + `,"finishWithChild":true}}}`
	old := taskResponses()
	old["AgentTaskGet"] = `{"errors":[{"message":"Cannot query field \"finishWithChild\" on type \"AgentTask\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	old["AgentTaskGetLegacy"] = `{"data":{"agentTask":` + task + `}}}`

	get := func(r map[string]string, extra ...string) (*[]attnCall, string) {
		t.Helper()
		args := append([]string{"team", "task", "get", "task1", "--clones-limit", "1", "--clones-offset", "2"}, extra...)
		calls, out, err := runTeamTask(t, r, args...)
		if err != nil {
			t.Fatal(err)
		}
		return calls, out
	}

	_, wantText := get(current)
	calls, gotText := get(old)
	wantText = strings.Replace(wantText, "finish with child: yes", "finish with child: unknown (older server)", 1)
	if gotText != wantText {
		t.Fatalf("legacy text:\n%s\nwant:\n%s", gotText, wantText)
	}
	for _, part := range []string{"AT0.5", "AT0.9", "replaces: AT0.3", "AT0.20"} {
		if !strings.Contains(gotText, part) {
			t.Fatalf("text missing %q:\n%s", part, gotText)
		}
	}
	for _, call := range *calls {
		if call.Op == "AgentTaskGetLegacy" && (call.Vars["clonesLimit"] != float64(1) || call.Vars["clonesOffset"] != float64(2)) {
			t.Fatalf("legacy paging vars = %v", call.Vars)
		}
	}

	decode := func(r map[string]string) map[string]any {
		t.Helper()
		_, out := get(r, "--json")
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, out)
		}
		return m
	}
	want, got := decode(current), decode(old)
	// Without these the comparison could pass with both sides empty.
	for _, key := range []string{"blockedBy", "blocks", "clonedFrom", "clones", "references", "requirements", "properties"} {
		if got[key] == nil {
			t.Fatalf("%s is missing from the legacy JSON: %v", key, got)
		}
	}
	want["finishWithChild"] = nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("legacy JSON = %v\nwant %v", got, want)
	}
}

// cli#3588: the flag alone is enough for an update, and is all it sends.
func TestFinishWithChild3588UpdateFlagOnly(t *testing.T) {
	for flag, want := range map[string]bool{"--finish-with-child": true, "--finish-with-child=false": false} {
		t.Run(flag, func(t *testing.T) {
			r := taskResponses()
			r["AgentTaskFinishWithChildProbe"] = `{"data":{}}`
			r["AgentTaskUpdate"] = `{"data":{"updateAgentTask":` + taskFieldsJSON + `}}`
			calls, _, err := runTeamTask(t, r, "team", "task", "update", "task1", flag)
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range *calls {
				if call.Op == "AgentTaskUpdate" {
					if got := call.Vars["input"]; !reflect.DeepEqual(got, map[string]any{"finishWithChild": want}) {
						t.Fatalf("input = %v", got)
					}
					return
				}
			}
			t.Fatal("no AgentTaskUpdate call")
		})
	}
}
