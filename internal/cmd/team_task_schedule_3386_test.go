package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	var result map[string]any
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	schedule, ok := result["schedule"].(map[string]any)
	if !ok || schedule["recorded"] != true || schedule["retryCommand"] != nil || !reflect.DeepEqual(schedule["slots"], []any{"local", "qa:portal", "custom"}) {
		t.Fatalf("schedule: %v", result["schedule"])
	}
	if _, ok := schedule["error"]; ok {
		t.Fatalf("unexpected error: %v", schedule)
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
		if err == nil || len(callsOf1565(calls, "AgentTaskCreate")) != 1 || len(callsOf1565(calls, "PRSchedule")) != 1 || !strings.Contains(out, "task1") || !strings.Contains(out, "coding pr schedule") {
			t.Fatalf("json=%t err=%v out=%q calls=%+v", jsonFlag, err, out, *calls)
		}
		if jsonFlag {
			var result map[string]any
			if err := json.Unmarshal([]byte(out), &result); err != nil {
				t.Fatalf("invalid JSON %q: %v", out, err)
			}
			schedule, ok := result["schedule"].(map[string]any)
			if !ok || schedule["recorded"] != false || !reflect.DeepEqual(schedule["slots"], []any{"local", "blind"}) || !strings.Contains(schedule["retryCommand"].(string), "--slot local --slot blind") || !reflect.DeepEqual(schedule["error"], map[string]any{"code": "TASK_NOT_OWNER", "message": "schedule refused"}) {
				t.Fatalf("schedule: %v", result["schedule"])
			}
		}
	}
}

func TestTaskScheduleUnknownOutcome3386(t *testing.T) {
	r := taskResponses()
	r["PRSchedule"] = `{"data":{"setReviewSchedule":null}}`
	calls, out, err := runTeamTask(t, r, "team", "task", "create", "build", "--schedule", "local", "--json")
	if exitCodeFor(err) == 0 || len(callsOf1565(calls, "AgentTaskCreate")) != 1 {
		t.Fatalf("err=%v calls=%+v", err, *calls)
	}
	var result map[string]any
	if e := json.Unmarshal([]byte(out), &result); e != nil {
		t.Fatalf("json %q: %v", out, e)
	}
	schedule, ok := result["schedule"].(map[string]any)
	if !ok || schedule["recorded"] != nil || schedule["retryCommand"] == nil {
		t.Fatalf("unknown schedule: %v", result["schedule"])
	}
}

func TestTaskScheduleAbsentAndBatch3386(t *testing.T) {
	calls, out, err := runTeamTask(t, taskResponses(), "team", "task", "create", "build", "--json")
	if err != nil || len(callsOf1565(calls, "PRSchedule")) != 0 {
		t.Fatalf("err=%v calls=%+v", err, *calls)
	}
	var result map[string]any
	if e := json.Unmarshal([]byte(out), &result); e != nil {
		t.Fatal(e)
	}
	if _, ok := result["schedule"]; ok {
		t.Fatalf("unexpected schedule: %s", out)
	}
	path := filepath.Join(t.TempDir(), "batch.json")
	if err := os.WriteFile(path, []byte(`[{"task":{"title":"build"}}]`), 0600); err != nil {
		t.Fatal(err)
	}
	calls, _, err = runTeamTask(t, batchResponses1565(1, ""), "team", "task", "create", "--batch-file", path)
	if err != nil || len(callsOf1565(calls, "AgentTaskCreateBatch")) != 1 {
		t.Fatalf("valid batch: err=%v calls=%+v", err, *calls)
	}
	calls, _, err = runTeamTask(t, batchResponses1565(1, ""), "team", "task", "create", "--batch-file", path, "--schedule", "local")
	if exitCodeFor(err) != 2 || !strings.Contains(errText(err), "--schedule") || len(callsOf1565(calls, "AgentTaskCreateBatch")) != 0 {
		t.Fatalf("err=%v calls=%+v", err, *calls)
	}
}

func TestTaskScheduleInternalErrorIsUnknown3386(t *testing.T) {
	r := taskResponses()
	r["PRSchedule"] = errorResponse1565("INTERNAL_SERVER_ERROR", "internal failure", nil)
	_, out, err := runTeamTask(t, r, "team", "task", "create", "build", "--schedule", "local", "--json")
	if err == nil {
		t.Fatal("expected non-zero exit")
	}
	var result map[string]any
	if e := json.Unmarshal([]byte(out), &result); e != nil {
		t.Fatal(e)
	}
	schedule := result["schedule"].(map[string]any)
	if schedule["recorded"] != nil {
		t.Fatalf("internal error cannot prove refusal: %v", schedule)
	}
}
