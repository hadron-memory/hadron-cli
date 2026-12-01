package cmd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const externalTasksReportBody = `{"data":{"reportExternalTasks":{"appId":"app-1","exist":%s,"reportedAt":"2026-11-30T03:00:00.000Z"}}}`

func externalTasksResp(exist string) string {
	return strings.Replace(externalTasksReportBody, "%s", exist, 1)
}

// cli#3039: one mutation, the bound App and the boolean, the server's answer
// printed, exit 0.
func TestTeamExternalTasksReport3039SendsOneMutation(t *testing.T) {
	for flag, want := range map[string]bool{"--exist": true, "--none": false} {
		r := taskResponses()
		r["TeamExternalTasksReport"] = externalTasksResp(map[bool]string{true: "true", false: "false"}[want])
		calls, out, err := runTeamTask(t, r, "team", "external-tasks", "report", flag, "--json")
		if err != nil {
			t.Fatalf("%s: %v", flag, err)
		}
		var dto map[string]any
		if err = json.Unmarshal([]byte(out), &dto); err != nil {
			t.Fatal(err, out)
		}
		wantDTO := map[string]any{"appId": "app-1", "exist": want, "reportedAt": "2026-11-30T03:00:00.000Z"}
		if !reflect.DeepEqual(dto, wantDTO) {
			t.Fatalf("%s: dto %#v want %#v", flag, dto, wantDTO)
		}
		n := 0
		for _, c := range *calls {
			if c.Op != "TeamExternalTasksReport" {
				continue
			}
			n++
			if c.Vars["appRef"] == nil || c.Vars["appRef"] == "" {
				t.Fatalf("no appRef: %#v", c.Vars)
			}
			if c.Vars["exist"] != want {
				t.Fatalf("%s: exist %#v want %v", flag, c.Vars["exist"], want)
			}
			if _, has := c.Vars["instruction"]; has {
				t.Fatalf("instruction sent: %#v", c.Vars)
			}
		}
		if n != 1 {
			t.Fatalf("%s: %d mutations", flag, n)
		}
	}
}

func TestTeamExternalTasksReport3039Text(t *testing.T) {
	r := taskResponses()
	r["TeamExternalTasksReport"] = externalTasksResp("false")
	_, out, err := runTeamTask(t, r, "team", "external-tasks", "report", "--none")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"app:", "external tasks: none", "2026-11-30T03:00:00.000Z"} {
		if !strings.Contains(out, s) {
			t.Fatalf("missing %q in %q", s, out)
		}
	}
}

// Exactly one of --exist / --none: anything else is a usage refusal with no
// request, so a script never reports a fact it did not state.
func TestTeamExternalTasksReport3039NeedsExactlyOneFact(t *testing.T) {
	for _, argv := range [][]string{
		{"team", "external-tasks", "report"},
		{"team", "external-tasks", "report", "--exist", "--none"},
	} {
		calls, _, err := runTeamTask(t, taskResponses(), argv...)
		if exitCodeFor(err) != 2 {
			t.Fatalf("%v: exit %d err %v", argv, exitCodeFor(err), err)
		}
		for _, c := range *calls {
			if c.Op == "TeamExternalTasksReport" {
				t.Fatalf("%v: request sent", argv)
			}
		}
	}
}

// A refusal maps through the usual codes, with one request and no retry.
func TestTeamExternalTasksReport3039Refusal(t *testing.T) {
	for code, exit := range map[string]int{"APP_MANAGER_REQUIRED": 8, "APP_NOT_FOUND": 4} {
		r := taskResponses()
		r["TeamExternalTasksReport"] = `{"errors":[{"message":"refused","extensions":{"code":"` + code + `"}}]}`
		calls, out, err := runTeamTask(t, r, "team", "external-tasks", "report", "--exist")
		if exitCodeFor(err) != exit {
			t.Fatalf("%s: exit %d err %v", code, exitCodeFor(err), err)
		}
		if strings.Contains(out, "external tasks:") {
			t.Fatalf("out %q", out)
		}
		n := 0
		for _, c := range *calls {
			if c.Op == "TeamExternalTasksReport" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%s: %d requests", code, n)
		}
	}
}

func TestTeamExternalTasksReport3039Help(t *testing.T) {
	_, out, err := runTeamTask(t, taskResponses(), "team", "external-tasks", "report", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"cadence alarm", "first report", "however old", "--none", "--exist"} {
		if !strings.Contains(out, s) {
			t.Fatalf("help missing %q:\n%s", s, out)
		}
	}
}

// Blind review P2: a null reportExternalTasks (or one with no recorded answer)
// is a clean exit 1, not a panic and not a printed "success".
func TestTeamExternalTasksReport3039NullAnswerIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"null report": `{"data":{"reportExternalTasks":null}}`,
		"null exist":  `{"data":{"reportExternalTasks":{"appId":"app-1","exist":null,"reportedAt":null}}}`,
	} {
		r := taskResponses()
		r["TeamExternalTasksReport"] = body
		_, out, err := runTeamTask(t, r, "team", "external-tasks", "report", "--exist")
		if exitCodeFor(err) != 1 {
			t.Fatalf("%s: exit %d err %v", name, exitCodeFor(err), err)
		}
		if strings.Contains(out, "external tasks:") {
			t.Fatalf("%s: printed %q", name, out)
		}
	}
}

// Blind review P1: the help states what the server says — --none only stops new
// alarms — and never that a none report switches the alarm on.
func TestTeamExternalTasksReport3039HelpMatchesServer(t *testing.T) {
	_, out, err := runTeamTask(t, taskResponses(), "team", "external-tasks", "report", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"only stops NEW alarms", "once\nthe latest report says --exist"} {
		if !strings.Contains(out, s) {
			t.Fatalf("help missing %q:\n%s", s, out)
		}
	}
	for _, bad := range []string{"opts in", "turns the lead cadence alarm on"} {
		if strings.Contains(out, bad) {
			t.Fatalf("help still says %q:\n%s", bad, out)
		}
	}
}
