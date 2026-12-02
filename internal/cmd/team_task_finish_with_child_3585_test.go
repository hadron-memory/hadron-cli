package cmd

import (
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
				calls, _, err := runTeamTask(t, taskResponses(), args...)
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
