package cmd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestTaskScheduleCreate3386(t *testing.T) {
	r := taskResponses()
	r["PRSchedule"] = `{"data":{"setReviewSchedule":{"task":{"id":"task1","handle":"AT0.7","status":"PENDING"},"action":{"code":"review.scheduled","state":"WITHHELD","taskLoc":null,"taskUrn":null}}}}`
	calls, out, err := runTeamTask(t, r, "team", "task", "create", "build", "--schedule", "local,qa:portal,custom", "--json")
	if err != nil {
		t.Fatalf("create: %v output=%s", err, out)
	}
	if len(callsOf1565(calls, "AgentTaskCreate")) != 1 || len(callsOf1565(calls, "PRSchedule")) != 1 {
		t.Fatalf("calls: %+v", *calls)
	}
	var vars struct {
		TaskRef string   `json:"taskRef"`
		Slots   []string `json:"slots"`
	}
	if err := json.Unmarshal(callsOf1565(calls, "PRSchedule")[0].RawVars, &vars); err != nil || vars.TaskRef != "task1" || !reflect.DeepEqual(vars.Slots, []string{"local", "qa:portal", "custom"}) {
		t.Fatalf("schedule vars: %+v (%v)", vars, err)
	}
}

func TestTaskScheduleInvalidBeforeCreate3386(t *testing.T) {
	for _, slots := range []string{"", "local,", ":bad", "local,local", "bad slot", strings.Repeat("a", 65)} {
		t.Run(slots, func(t *testing.T) {
			calls, _, err := runTeamTask(t, taskResponses(), "team", "task", "create", "build", "--schedule", slots)
			if exitCodeFor(err) != 2 || !strings.Contains(errText(err), "slot") || len(callsOf1565(calls, "AgentTaskCreate")) != 0 {
				t.Fatalf("err=%v calls=%+v", err, *calls)
			}
		})
	}
}

func TestTaskScheduleRefusalReportsCreatedTask3386(t *testing.T) {
	for _, jsonFlag := range []bool{false, true} {
		r := taskResponses()
		r["PRSchedule"] = errorResponse1565("TASK_NOT_OWNER", "schedule refused", nil)
		args := []string{"team", "task", "create", "build", "--schedule", "local,blind"}
		if jsonFlag {
			args = append(args, "--json")
		}
		calls, out, err := runTeamTask(t, r, args...)
		if err == nil || len(callsOf1565(calls, "AgentTaskCreate")) != 1 || len(callsOf1565(calls, "PRSchedule")) != 1 || !strings.Contains(out, "task1") || !strings.Contains(out, "team pr schedule") {
			t.Fatalf("json=%t err=%v out=%q calls=%+v", jsonFlag, err, out, *calls)
		}
		if jsonFlag && !json.Valid([]byte(out)) {
			t.Fatalf("invalid JSON: %q", out)
		}
	}
}
