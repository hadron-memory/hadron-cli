package team

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/hostpoller"
)

// hadron-cli#3740 over hadron-server#6262: the wake read carries the alarm's
// type and subject onto the task reason, an older server keeps every wake,
// and the stall source reads the window and one worker's standing with the
// host key, failing closed on anything off-contract.

// alarmWakePage is one due ALARM task wake for wkr1 with the given alarm JSON
// ("" omits the field, as DueWakesNoAlarm's answer does).
func alarmWakePage(alarm string) string {
	if alarm != "" {
		alarm = `,"alarm":` + alarm
	}
	now := time.Now().UTC()
	return fmt.Sprintf(`{"data":{"dueWakes":{"status":"OK","withheld":0,"dormant":[],
 "wakes":[{"proof":"WAKE-PROOF-ALARM","worker":{"id":"wkr1"},
  "deliverAfter":%q,"busyDeadline":%q,"channels":[],
  "reasons":[{"kind":"TASK","ticker":null,"task":{"eventId":"ev-9","chainIndex":0,"event":"ALARM","id":"task-1","handle":"AT1.2","title":"T","questionCode":null%s}}]}],
 "pageInfo":{"hasNextPage":false,"endCursor":null}}}}`,
		now.Add(-time.Minute).Format(time.RFC3339), now.Add(10*time.Minute).Format(time.RFC3339), alarm)
}

const alarmFieldRefused = `{"errors":[{"message":"Cannot query field \"alarm\" on type \"DueTaskReason\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`

func opsOf(calls []deliveryCall) []string {
	out := []string{}
	for _, c := range calls {
		out = append(out, c.op)
	}
	return out
}

func TestWakeReadMapsTheAlarmTypeAndSubject3740(t *testing.T) {
	for name, c := range map[string]struct {
		alarm, wantType, wantSubject string
	}{
		"type and subject": {`{"type":"stall.no-progress","subjectWorker":{"id":"wkr2","name":"Iris"}}`, "stall.no-progress", "wkr2"},
		// A null subject is never guessed from the task's assignee.
		"no subject": {`{"type":"stall.finish-by","subjectWorker":null}`, "stall.finish-by", ""},
		"no alarm":   {`null`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := firstWake(t, alarmWakePage(c.alarm))
			task := w.Reasons[0].Task
			if task == nil || task.AlarmType != c.wantType || task.SubjectWorkerID != c.wantSubject {
				t.Fatalf("task reason %+v, want type %q subject %q", task, c.wantType, c.wantSubject)
			}
		})
	}
}

// A server without #6262 rejects `alarm`: the read falls back to the old
// document, keeps the wake, pins the fallback, and tries again after
// refusedReprobeEvery.
func TestWakeReadFallsBackWhenTheServerLacksAlarm3740(t *testing.T) {
	s, calls := deliveryFake(t, map[string][]string{
		"DueWakes":        {alarmFieldRefused, alarmWakePage(`{"type":"stall.no-progress","subjectWorker":{"id":"wkr1","name":"Iris"}}`)},
		"DueWakesNoAlarm": {alarmWakePage(""), alarmWakePage("")},
	})
	now := deliveryNow
	s.now = func() time.Time { return now }
	for i, want := range []string{"", "", "stall.no-progress"} {
		page, err := s.Wakes(context.Background())
		if err != nil || len(page.Wakes) != 1 || page.Wakes[0].Proof != "WAKE-PROOF-ALARM" {
			t.Fatalf("read %d: page %+v err %v, want the wake kept", i, page, err)
		}
		if got := page.Wakes[0].Reasons[0].Task.AlarmType; got != want {
			t.Fatalf("read %d: alarm type %q, want %q", i, got, want)
		}
		if i == 1 {
			now = now.Add(refusedReprobeEvery)
		}
	}
	want := []string{"DueWakes", "DueWakesNoAlarm", "DueWakesNoAlarm", "DueWakes"}
	if got := opsOf(calls()); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("operations %v, want %v", got, want)
	}
}

// Any other refusal is the read's own error: no fallback, nothing typed.
func TestWakeReadNeverFallsBackOnAnotherRefusal3740(t *testing.T) {
	for name, body := range map[string]string{
		"denied":        `{"errors":[{"message":"denied","extensions":{"code":"FORBIDDEN"}}]}`,
		"another field": `{"errors":[{"message":"Cannot query field \"tickText\" on type \"DueWake\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`,
		"mixed":         `{"errors":[{"message":"Cannot query field \"alarm\" on type \"DueTaskReason\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},{"message":"denied","extensions":{"code":"FORBIDDEN"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, calls := deliveryFake(t, map[string][]string{"DueWakes": {body}})
			if _, err := s.Wakes(context.Background()); err == nil {
				t.Fatal("want the read's error")
			}
			if got := opsOf(calls()); len(got) != 1 {
				t.Fatalf("operations %v, want DueWakes alone", got)
			}
		})
	}
}

func windowBody(host string, seconds int) string {
	return fmt.Sprintf(`{"data":{"hostDesiredState":{"hostId":%q,"hostAlarmWindowSeconds":%d}}}`, host, seconds)
}

func TestStallSourceReadsTheAlarmWindow3740(t *testing.T) {
	s, calls := deliveryFake(t, map[string][]string{"HostAlarmWindow": {windowBody("host-1", 900)}})
	got, err := hostStallSource{srv: s, hostID: func() string { return "host-1" }}.AlarmWindow(context.Background())
	if err != nil || got != 900*time.Second {
		t.Fatalf("window %v err %v, want 15m", got, err)
	}
	c := calls()
	if len(c) != 1 || c[0].session != "" || string(c[0].vars["hostId"]) != `"host-1"` {
		t.Fatalf("calls %+v, want one sessionless read naming host-1", c)
	}
}

func TestStallSourceRefusesAnOffContractWindow3740(t *testing.T) {
	for name, body := range map[string]string{
		"below 300":     windowBody("host-1", 299),
		"above 86400":   windowBody("host-1", 86401),
		"another host":  windowBody("host-2", 900),
		"no state":      `{"data":{"hostDesiredState":null}}`,
		"server refuse": `{"errors":[{"message":"Cannot query field \"hostAlarmWindowSeconds\" on type \"HostDesiredState\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := deliveryFake(t, map[string][]string{"HostAlarmWindow": {body}})
			if got, err := (hostStallSource{srv: s, hostID: func() string { return "host-1" }}).AlarmWindow(context.Background()); err == nil {
				t.Fatalf("window %v, want an error", got)
			}
		})
	}
	for _, edge := range []int{300, 86400} {
		s, _ := deliveryFake(t, map[string][]string{"HostAlarmWindow": {windowBody("host-1", edge)}})
		if _, err := (hostStallSource{srv: s, hostID: func() string { return "host-1" }}).AlarmWindow(context.Background()); err != nil {
			t.Fatalf("%ds is in range: %v", edge, err)
		}
	}
}

// Before registration there is no host to name: no call, an error.
func TestStallSourceNeedsARegisteredHost3740(t *testing.T) {
	s, calls := deliveryFake(t, map[string][]string{})
	src := hostStallSource{srv: s, hostID: func() string { return "" }}
	if _, err := src.AlarmWindow(context.Background()); err == nil {
		t.Fatal("window: want an error")
	}
	if _, err := src.StallExempt(context.Background(), "wkr1"); err == nil {
		t.Fatal("standing: want an error")
	}
	if c := calls(); len(c) != 0 {
		t.Fatalf("calls %+v, want none", c)
	}
}

func standingBody(host string, rows ...string) string {
	return fmt.Sprintf(`{"data":{"hostDesiredState":{"hostId":%q,"workers":[%s]}}}`, host, strings.Join(rows, ","))
}

// standingRow is wkr1's row, LONG_LIVED, RUNNING, with an open session;
// over replaces fields.
func standingRow(over map[string]any) string {
	row := map[string]any{"workerId": "wkr1", "lifecycle": "LONG_LIVED", "reason": "RUNNING", "wouldBeReason": nil,
		"openSessionId": "sess-1", "dormant": false, "wakePausedUntil": nil}
	for k, v := range over {
		row[k] = v
	}
	b, _ := json.Marshal(row)
	return string(b)
}

func TestStallSourceMapsTheSkipSet3740(t *testing.T) {
	future := deliveryNow.Add(time.Hour).Format(time.RFC3339)
	past := deliveryNow.Add(-time.Hour).Format(time.RFC3339)
	for name, c := range map[string]struct {
		body   string
		exempt bool
	}{
		"a running worker is checked":      {standingBody("host-1", standingRow(nil)), false},
		"not this host's worker":           {standingBody("host-1"), true},
		"dormant":                          {standingBody("host-1", standingRow(map[string]any{"dormant": true})), true},
		"wake paused":                      {standingBody("host-1", standingRow(map[string]any{"wakePausedUntil": future})), true},
		"a pause that ran out":             {standingBody("host-1", standingRow(map[string]any{"wakePausedUntil": past})), false},
		"an unreadable pause holds":        {standingBody("host-1", standingRow(map[string]any{"wakePausedUntil": "soon"})), true},
		"paused worker":                    {standingBody("host-1", standingRow(map[string]any{"reason": "PAUSED"})), true},
		"masked by leave-alone":            {standingBody("host-1", standingRow(map[string]any{"reason": "LEAVE_ALONE", "wouldBeReason": "RUNNING"})), true},
		"masked halted under sweep off":    {standingBody("host-1", standingRow(map[string]any{"reason": "SWEEP_OFF", "wouldBeReason": "HALTED"})), true},
		"short-lived with no open session": {standingBody("host-1", standingRow(map[string]any{"lifecycle": "SHORT_LIVED", "openSessionId": nil})), true},
		"short-lived with an open session": {standingBody("host-1", standingRow(map[string]any{"lifecycle": "SHORT_LIVED"})), false},
		"long-lived with no open session":  {standingBody("host-1", standingRow(map[string]any{"openSessionId": nil})), false},
	} {
		t.Run(name, func(t *testing.T) {
			s, calls := deliveryFake(t, map[string][]string{"HostStallStanding": {c.body}})
			got, err := hostStallSource{srv: s, hostID: func() string { return "host-1" }}.StallExempt(context.Background(), "wkr1")
			if err != nil || got != c.exempt {
				t.Fatalf("exempt %v err %v, want %v", got, err, c.exempt)
			}
			cl := calls()
			if len(cl) != 1 || cl[0].session != "" || string(cl[0].vars["worker"]) != `"wkr1"` || string(cl[0].vars["hostId"]) != `"host-1"` {
				t.Fatalf("calls %+v, want one sessionless read naming wkr1 on host-1", cl)
			}
		})
	}
}

func TestStallSourceRefusesAnOffContractStanding3740(t *testing.T) {
	for name, body := range map[string]string{
		"another host":     standingBody("host-2", standingRow(nil)),
		"another worker":   standingBody("host-1", standingRow(map[string]any{"workerId": "wkr2"})),
		"the worker twice": standingBody("host-1", standingRow(nil), standingRow(nil)),
		"no state":         `{"data":{"hostDesiredState":null}}`,
		"denied":           `{"errors":[{"message":"denied","extensions":{"code":"FORBIDDEN"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := deliveryFake(t, map[string][]string{"HostStallStanding": {body}})
			if got, err := (hostStallSource{srv: s, hostID: func() string { return "host-1" }}).StallExempt(context.Background(), "wkr1"); err == nil {
				t.Fatalf("exempt %v, want an error", got)
			}
		})
	}
}

// Wired as `team host run` wires it: a stall alarm about a worker this host
// holds makes the poller read the window and the worker's standing, with the
// registered host id, after the owner's own wake.
func TestHostRunWiresVerifyThenWake3740(t *testing.T) {
	_, calls, _ := runWakeStepState(t, stepIdle, map[string][]string{
		"DueWakes":          {alarmWakePage(`{"type":"stall.no-progress","subjectWorker":{"id":"wkr1","name":"Iris"}}`), stepNoWakes},
		"AcknowledgeWakes":  {stepAcked},
		"HostAlarmWindow":   {windowBody("host-1", 600)},
		"HostStallStanding": {standingBody("host-1", standingRow(map[string]any{"dormant": true}))},
	}, &hostpoller.State{HostID: "host-1"})
	ops := opsOf(calls)
	ack, win, std := -1, -1, -1
	for i, op := range ops {
		switch op {
		case "AcknowledgeWakes":
			ack = i
		case "HostAlarmWindow":
			win = i
		case "HostStallStanding":
			std = i
		}
	}
	if ack < 0 || win < 0 || std < 0 || std < ack {
		t.Fatalf("operations %v, want the owner's wake acked, then the window and standing read", ops)
	}
	for _, c := range calls {
		if (c.op == "HostAlarmWindow" || c.op == "HostStallStanding") && string(c.vars["hostId"]) != `"host-1"` {
			t.Fatalf("%s named host %s, want host-1", c.op, c.vars["hostId"])
		}
	}
}

// The host key reads without worker attribution even when the context
// carries a session (cor:agt:070:04).
func TestStallSourceSendsNoWorkerSession3740(t *testing.T) {
	s, calls := deliveryFake(t, map[string][]string{
		"HostAlarmWindow":   {windowBody("host-1", 600)},
		"HostStallStanding": {standingBody("host-1", standingRow(nil))},
	})
	ctx := api.WithSession(context.Background(), "sess-worker")
	src := hostStallSource{srv: s, hostID: func() string { return "host-1" }}
	if _, err := src.AlarmWindow(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := src.StallExempt(ctx, "wkr1"); err != nil {
		t.Fatal(err)
	}
	for _, c := range calls() {
		if c.session != "" {
			t.Fatalf("%s sent session %q, want none", c.op, c.session)
		}
	}
}
