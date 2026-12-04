package cmd

// hadron-cli#3480 (server #5704): the CLI shows alarm.relaunch-stuck and reads
// and sets relaunchAlarmMinutes in `team stall-schedule`. Rows follow the
// issue's acceptance 1-5.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

func relaunchStuckEvent3480(t *testing.T, payload any, ack bool) string {
	t.Helper()
	raw := alarmEventFieldsJSON
	if ack {
		raw = ackedAlarmEventFieldsJSON
	}
	var e map[string]any
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	e["type"] = "alarm.relaunch-stuck"
	e["taskId"] = nil
	e["payload"] = payload
	b, _ := json.Marshal(e)
	return string(b)
}

func eventsOut3480(t *testing.T, raw string, extra ...string) string {
	t.Helper()
	r := taskResponses()
	r["AgentTeamEventsPage"] = `{"data":{"agentTeamEventsPage":{"events":[` + raw + `],"hasMore":false,"nextCursor":null}}}`
	_, out, err := runTeamTask(t, r, append([]string{"team", "events", "--alarms"}, extra...)...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Acceptance 1: the three cells; unknown codes and extra strings print none.
func TestRelaunchStuckCells3480(t *testing.T) {
	cases := []struct {
		name    string
		payload map[string]any
		want    string
		notWant []string
	}{
		{"both codes", map[string]any{"repair": "RELAUNCH_REFUSED", "repairReason": "NO_LAUNCHER_PROFILE", "limitMinutes": 60}, "worker Rufus (RELAUNCH_REFUSED: NO_LAUNCHER_PROFILE)", nil},
		{"no reason", map[string]any{"repair": "CAP_REACHED", "limitMinutes": 60}, "worker Rufus (CAP_REACHED)", []string{"CAP_REACHED:"}},
		{"withheld", map[string]any{"limitMinutes": 60}, "worker Rufus", []string{"Rufus (", "limitMinutes"}},
		{"unknown reason", map[string]any{"repair": "RELAUNCH_REFUSED", "repairReason": "SOMETHING_NEW"}, "worker Rufus", []string{"SOMETHING_NEW", "RELAUNCH_REFUSED"}},
		{"unknown repair", map[string]any{"repair": "WHO_KNOWS", "repairReason": "PAUSED"}, "worker Rufus", []string{"WHO_KNOWS", "PAUSED"}},
		{"extra strings", map[string]any{"repair": "RELAUNCH_FAILED", "repairReason": "TIMEOUT", "detail": "free text here", "path": "/secret"}, "worker Rufus (RELAUNCH_FAILED: TIMEOUT)", []string{"free text", "/secret"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := eventsOut3480(t, relaunchStuckEvent3480(t, tc.payload, false))
			if !strings.Contains(out, tc.want) {
				t.Fatalf("want %q and no dash:\n%s", tc.want, out)
			}
			for _, n := range tc.notWant {
				if strings.Contains(out, n) {
					t.Fatalf("%q must not print:\n%s", n, out)
				}
			}
		})
	}
}

// Acceptance 2: the ack receipt names the worker.
func TestRelaunchStuckAckNamesTheWorker3480(t *testing.T) {
	raw := relaunchStuckEvent3480(t, map[string]any{"repair": "CAP_REACHED", "limitMinutes": 60}, true)
	r := taskResponses()
	r["AlarmAcknowledge"] = `{"data":{"acknowledgeAlarm":` + raw + `}}`
	_, out, err := runTeamTask(t, r, "team", "alarm", "ack", "evt2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "alarm.relaunch-stuck on worker Rufus") || strings.Contains(out, "on task") {
		t.Fatalf("receipt: %q", out)
	}
}

// Acceptance 3: --json carries the payload keys unchanged.
func TestRelaunchStuckJSONKeepsPayload3480(t *testing.T) {
	out := eventsOut3480(t, relaunchStuckEvent3480(t, map[string]any{"repair": "RELAUNCH_REFUSED", "repairReason": "NO_LAUNCHER_PROFILE", "limitMinutes": 60}, false), "--json")
	for _, k := range []string{`"repair": "RELAUNCH_REFUSED"`, `"repairReason": "NO_LAUNCHER_PROFILE"`, `"limitMinutes": 60`} {
		if !strings.Contains(out, k) {
			t.Fatalf("missing %s:\n%s", k, out)
		}
	}
}

// Acceptance 4: get shows the value; set sends 90 / null; a non-number sends nothing.
func TestStallScheduleRelaunchGetAndSet3480(t *testing.T) {
	_, out, err := runTeamTask(t, stallResponses(), "team", "stall-schedule", "get")
	if err != nil || !strings.Contains(out, "relaunch alarm") || !strings.Contains(out, "60 min") {
		t.Fatalf("%v\n%s", err, out)
	}
	_, out, err = runTeamTask(t, stallResponses(), "team", "stall-schedule", "get", "--json")
	if err != nil || !strings.Contains(out, `"relaunchAlarmMinutes": 60`) {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, tc := range []struct {
		val  string
		want any
	}{{"90", float64(90)}, {"default", nil}} {
		calls, _, err := runStallSet(t, "--relaunch-alarm-minutes", tc.val)
		if err != nil {
			t.Fatal(err)
		}
		in := stallSetInput(t, calls)
		got, present := in["relaunchAlarmMinutes"]
		if !present || got != tc.want || len(in) != 1 {
			t.Fatalf("%s: input %v", tc.val, in)
		}
	}
	calls, _, err := runStallSet(t, "--relaunch-alarm-minutes", "soon")
	if err == nil || exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("want a usage error, got %v", err)
	}
	assertNoSetCall(t, calls)
}

const skewBody3480 = `{"errors":[{"message":"Cannot query field \"relaunchAlarmMinutes\" on type \"AgentTaskStallSchedule\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`

// legacyStallJSON3480 is a schedule a server without relaunchAlarmMinutes
// returns. It fails the test if the fixture edit changed nothing, so a drifted
// fragment cannot leave the field in and make the legacy tests vacuous.
func legacyStallJSON3480(t testing.TB) string {
	t.Helper()
	legacy := strings.Replace(stallScheduleJSON, `"relaunchAlarmMinutes":60,`, "", 1)
	if legacy == stallScheduleJSON {
		t.Fatal("fixture edit changed nothing: stallScheduleJSON no longer carries relaunchAlarmMinutes:60")
	}
	return legacy
}

func oldStallResponses3480(t testing.TB) map[string]string {
	t.Helper()
	r := stallResponses()
	legacy := legacyStallJSON3480(t)
	r["TeamStallScheduleRelaunch"] = skewBody3480
	r["TeamStallScheduleSetRelaunch"] = skewBody3480
	r["TeamStallScheduleSetInstructedRelaunch"] = skewBody3480
	r["TeamStallSchedule"] = `{"data":{"agentTaskStallSchedule":` + legacy + `}}`
	r["TeamStallScheduleSet"] = `{"data":{"setAgentTaskStallSchedule":` + legacy + `}}`
	return r
}

// Acceptance 5: an older server.
func TestStallScheduleRelaunchOlderServer3480(t *testing.T) {
	_, out, err := runTeamTask(t, oldStallResponses3480(t), "team", "stall-schedule", "get", "--json")
	if err != nil || !strings.Contains(out, `"relaunchAlarmMinutes": null`) || !strings.Contains(out, `"assignmentMinutes": 30`) {
		t.Fatalf("%v\n%s", err, out)
	}
	_, out, err = runTeamTask(t, oldStallResponses3480(t), "team", "stall-schedule", "get")
	if err != nil || !strings.Contains(out, "not available") || !strings.Contains(out, "30 min") {
		t.Fatalf("%v\n%s", err, out)
	}
	// set with the new flag: schema skew, nothing written.
	calls, _, err := runTeamTask(t, oldStallResponses3480(t), "team", "stall-schedule", "set", "--relaunch-alarm-minutes", "90")
	if err == nil || exitCodeFor(err) != exitcode.Unavailable {
		t.Fatalf("want unavailable, got %v", err)
	}
	for _, c := range *calls {
		if c.Op == "TeamStallScheduleSet" {
			t.Fatalf("nothing may be written: %v", c.Vars)
		}
	}
	// the other flags still work.
	calls, _, err = runStallSetWith3480(t, oldStallResponses3480(t), "--assignment-minutes", "30")
	if err != nil {
		t.Fatal(err)
	}
	if in := stallSetInputOp3480(t, calls, "TeamStallScheduleSet"); in["assignmentMinutes"] != float64(30) {
		t.Fatalf("input %v", in)
	}
}

func runStallSetWith3480(t *testing.T, r map[string]string, argv ...string) (*[]attnCall, string, error) {
	t.Helper()
	return runTeamTask(t, r, append([]string{"team", "stall-schedule", "set"}, argv...)...)
}

func stallSetInputOp3480(t *testing.T, calls *[]attnCall, op string) map[string]any {
	t.Helper()
	for _, c := range *calls {
		if c.Op == op {
			in, _ := c.Vars["input"].(map[string]any)
			return in
		}
	}
	t.Fatalf("no %s call", op)
	return nil
}

// Blind F1 (#3575): the --instruction branches of set take the same skew rules.
func TestStallScheduleRelaunchInstructedOlderServer3480(t *testing.T) {
	const claim = "live-chat:opaque"
	t.Run("relaunch flag: unavailable, no legacy write", func(t *testing.T) {
		calls, _, err := runTeamTask(t, oldStallResponses3480(t), "team", "stall-schedule", "set", "--relaunch-alarm-minutes", "90", "--instruction", claim)
		if err == nil || exitCodeFor(err) != exitcode.Unavailable {
			t.Fatalf("want unavailable, got %v", err)
		}
		for _, c := range *calls {
			if c.Op == "TeamStallScheduleSetInstructed" {
				t.Fatalf("nothing may be written: %v", c.Vars)
			}
		}
	})
	t.Run("other flag: legacy instructed write", func(t *testing.T) {
		r := oldStallResponses3480(t)
		r["TeamStallScheduleSetInstructed"] = `{"data":{"setAgentTaskStallSchedule":` + legacyStallJSON3480(t) + `}}`
		calls, _, err := runTeamTask(t, r, "team", "stall-schedule", "set", "--assignment-minutes", "30", "--instruction", claim)
		if err != nil {
			t.Fatal(err)
		}
		if in := stallSetInputOp3480(t, calls, "TeamStallScheduleSetInstructed"); in["assignmentMinutes"] != float64(30) {
			t.Fatalf("input %v", in)
		}
	})
}

// A non-skew refusal from the new document is passed through, not retried.
func TestStallScheduleRelaunchServerRefusalNotRetried3480(t *testing.T) {
	r := stallResponses()
	r["TeamStallScheduleSetRelaunch"] = `{"errors":[{"message":"relaunchAlarmMinutes must be between 1 and 10080","extensions":{"code":"BAD_USER_INPUT"}}]}`
	calls, _, err := runTeamTask(t, r, "team", "stall-schedule", "set", "--relaunch-alarm-minutes", "99999")
	if err == nil || exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("want usage, got %v", err)
	}
	sets := 0
	for _, c := range *calls {
		if c.Op == "TeamStallScheduleSet" {
			t.Fatalf("a refusal must not be retried on the old document: %v", c.Vars)
		}
		if c.Op == "TeamStallScheduleSetRelaunch" || c.Op == "TeamStallScheduleSetInstructedRelaunch" {
			sets++
		}
	}
	if sets != 1 {
		t.Fatalf("want exactly one set mutation, got %d", sets)
	}
}
