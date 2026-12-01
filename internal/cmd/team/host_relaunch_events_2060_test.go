package team

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/hostpoller"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

func TestRelaunchEventIdentifiesWorkerWithoutFakeOperation2060(t *testing.T) {
	var out bytes.Buffer
	f := &cmdutil.Factory{JSON: true, IOStreams: &output.IOStreams{Out: &out}}
	stamp := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	hostEventPrinter(f)(hostpoller.Event{Time: stamp, CheckedAt: stamp, Kind: "relaunch", Type: "worker.relaunch", Outcome: "applied", WorkerID: "w", SessionID: "still-open", TerminalHandle: "own-terminal", Reason: "TERMINAL_MISSING", Attempt: 1, LocalCause: "private setup failed", NoticeFailed: true, ForeignUIDSkipped: 7})
	var row map[string]any
	if err := json.Unmarshal(out.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{"workerId": "w", "sessionId": "still-open", "terminalHandle": "own-terminal", "reason": "TERMINAL_MISSING", "attempt": float64(1), "checkedAt": stamp.Format(time.RFC3339Nano), "operation": "", "localCause": "private setup failed", "noticeFailed": true, "foreignUidSkipped": float64(7)} {
		if row[k] != want {
			t.Fatalf("%s=%v want%v: %s", k, row[k], want, out.String())
		}
	}
}
func TestLegacyPollerEventsKeepTheirJSONShape2060(t *testing.T) {
	var out bytes.Buffer
	f := &cmdutil.Factory{JSON: true, IOStreams: &output.IOStreams{Out: &out}}
	hostEventPrinter(f)(hostpoller.Event{Kind: "registered"})
	var row map[string]any
	if err := json.Unmarshal(out.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if len(row) != 6 {
		t.Fatalf("legacy shape changed: %s", out.String())
	}
}

func TestForeignUIDCountTextReceipt2195(t *testing.T) {
	var out bytes.Buffer
	f := &cmdutil.Factory{IOStreams: &output.IOStreams{Out: &out}}
	hostEventPrinter(f)(hostpoller.Event{Kind: "relaunch", Type: "worker.relaunch", Reason: "RELAUNCH_AGENT_PRESENT", ForeignUIDSkipped: 7})
	if !strings.Contains(out.String(), "foreignUidSkipped=7") {
		t.Fatalf("receipt lost census exclusions: %s", out.String())
	}
}

func TestZeroForeignUIDCountKeepsLegacyText2197(t *testing.T) {
	var out bytes.Buffer
	f := &cmdutil.Factory{IOStreams: &output.IOStreams{Out: &out}}
	stamp := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	hostEventPrinter(f)(hostpoller.Event{Time: stamp, Kind: "relaunch", Type: "worker.relaunch", WorkerID: "worker", Outcome: "skipped", Detail: "RELAUNCH_AGENT_PRESENT"})
	want := "12:00:00 relaunch worker.relaunch worker skipped: RELAUNCH_AGENT_PRESENT\n"
	if out.String() != want {
		t.Fatalf("legacy text changed: got %q want %q", out.String(), want)
	}
}

func TestRelaunchAttemptBudgetOutput3526(t *testing.T) {
	stamp := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	for _, budget := range []string{"crash", "proven-reset"} {
		for _, jsonMode := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/json=%t", budget, jsonMode), func(t *testing.T) {
				e := hostpoller.Event{Time: stamp, Kind: "relaunch", Type: "worker.relaunch", WorkerID: "w", Outcome: "applied", Detail: "ok", Attempt: 2}
				v := reflect.ValueOf(&e).Elem().FieldByName("AttemptBudget")
				if v.IsValid() && v.CanSet() {
					v.SetString(budget)
				}
				var out bytes.Buffer
				hostEventPrinter(&cmdutil.Factory{JSON: jsonMode, IOStreams: &output.IOStreams{Out: &out}})(e)
				if jsonMode {
					var row map[string]any
					if err := json.Unmarshal(out.Bytes(), &row); err != nil {
						t.Fatal(err)
					}
					if row["attemptBudget"] != budget || row["attempt"] != float64(2) {
						t.Fatalf("event: %s", out.String())
					}
				} else if !strings.HasSuffix(out.String(), fmt.Sprintf(" (attemptBudget=%s, attempt=2)\n", budget)) {
					t.Fatalf("event: %q", out.String())
				}
			})
		}
	}
}

func TestRelaunchAttemptBudgetOmissionAndJSONCompatibility3526(t *testing.T) {
	stamp := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	base := hostpoller.Event{Time: stamp, Kind: "relaunch", Type: "worker.relaunch", WorkerID: "w", Outcome: "applied", Detail: "ok", Attempt: 2}
	printEvent := func(e hostpoller.Event, jsonMode bool) string {
		var out bytes.Buffer
		hostEventPrinter(&cmdutil.Factory{JSON: jsonMode, IOStreams: &output.IOStreams{Out: &out}})(e)
		return out.String()
	}
	baseline := printEvent(base, true)
	for _, budget := range []string{"crash", "proven-reset"} {
		e := base
		e.AttemptBudget = budget
		got := printEvent(e, true)
		if strings.Replace(got, `,"attemptBudget":"`+budget+`"`, "", 1) != baseline {
			t.Fatalf("other JSON fields changed: %s vs %s", got, baseline)
		}
	}
	for _, tc := range []struct {
		budget  string
		attempt int
		typ     string
	}{{"", 2, "worker.relaunch"}, {"unknown", 2, "worker.relaunch"}, {"crash", 0, "worker.relaunch"}, {"crash", 2, "other"}} {
		e := base
		e.AttemptBudget, e.Attempt, e.Type = tc.budget, tc.attempt, tc.typ
		if got := printEvent(e, true); strings.Contains(got, "attemptBudget") {
			t.Errorf("unexpected JSON kind: %s", got)
		}
		if got := printEvent(e, false); strings.Contains(got, "attemptBudget") {
			t.Errorf("unexpected text kind: %s", got)
		}
	}
}
