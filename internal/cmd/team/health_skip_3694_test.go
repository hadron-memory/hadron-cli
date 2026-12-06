package team

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/terminalstatus"
)

// cli#3694: one odd row must never discard the other workers' reports. Three
// registered workers (Iris w1, Juno w2, Kai w3) on this host.
const health3694Registrations = `{"data":{"hostRegistrations":[{"hostId":"own","live":true,"workers":[` +
	`{"workerId":"w1","worker":{"id":"w1","name":"Iris","urn":"hrn:worker:test:team:iris"},"worktrees":["iris"]},` +
	`{"workerId":"w2","worker":{"id":"w2","name":"Juno","urn":"hrn:worker:test:team:juno"},"worktrees":["juno"]},` +
	`{"workerId":"w3","worker":{"id":"w3","name":"Kai","urn":"hrn:worker:test:team:kai"},"worktrees":["kai"]}]}]}}`

func health3694Row(worker, status, prompt, reason string) string {
	r := "null"
	if reason != "" {
		r = fmt.Sprintf("%q", reason)
	}
	return fmt.Sprintf(`{"contract":"terminal-status@1","worker":%q,"terminal":"term_fake","status":%q,"prompt":%q,"reason":%s,"lastTurnAt":null,"checkedAt":"2026-12-06T07:40:00Z","detail":"PRIVATE_SCREEN"}`, worker, status, prompt, r)
}

func health3694Batch(rows ...string) string { return "[" + strings.Join(rows, ",") + "]" }

// health3694Stored answers the write for exactly the given worker ids.
func health3694Stored(ids ...string) string {
	stored := []string{}
	for _, id := range ids {
		stored = append(stored, fmt.Sprintf(`{"id":%q}`, id))
	}
	return `{"data":{"setHostWorkerTerminals":{"stored":[` + strings.Join(stored, ",") + `],"refused":[]}}}`
}

func health3694SentWorkers(t *testing.T, sent map[string]any) []string {
	t.Helper()
	input, _ := sent["input"].(map[string]any)
	reports, _ := input["reports"].([]any)
	out := []string{}
	for _, r := range reports {
		m, _ := r.(map[string]any)
		out = append(out, fmt.Sprint(m["worker"]))
	}
	return out
}

func TestHealth3694NewReasonsWriteAllRows(t *testing.T) {
	status := health3694Batch(
		health3694Row("Iris", "locked", "unknown", "multiple_terminals"),
		health3694Row("Juno", "locked", "unknown", "no_screen"),
		health3694Row("Kai", "idle", "empty", ""),
	)
	out, n, sent, err := health1181RunFixture(t, health3694Stored("w1", "w2", "w3"), 0, true, health3694Registrations, status, `{"hostId":"own"}`)
	if err != nil || n != 1 {
		t.Fatalf("err %v writes %d out %s", err, n, out)
	}
	if got := health3694SentWorkers(t, sent); !reflect.DeepEqual(got, []string{"w1", "w2", "w3"}) {
		t.Fatalf("sent %v", got)
	}
}

func TestHealth3694UnknownReasonSkipsOnlyThatRow(t *testing.T) {
	status := health3694Batch(
		health3694Row("Iris", "locked", "menu", "menu_or_question"),
		health3694Row("Juno", "locked", "unknown", "PRIVATE_SCREEN_reason"),
		health3694Row("Kai", "idle", "empty", ""),
	)
	out, n, sent, err := health1181RunFixture(t, health3694Stored("w1", "w3"), 0, true, health3694Registrations, status, `{"hostId":"own"}`)
	if err != nil || n != 1 {
		t.Fatalf("partial skip must exit 0 after the write: err %v writes %d", err, n)
	}
	if got := health3694SentWorkers(t, sent); !reflect.DeepEqual(got, []string{"w1", "w3"}) {
		t.Fatalf("a skipped row reached the server: sent %v", got)
	}
	var receipt map[string]any
	if e := json.Unmarshal([]byte(out), &receipt); e != nil {
		t.Fatalf("receipt %q: %v", out, e)
	}
	want := []any{map[string]any{"worker": "w2", "code": "INVALID_REASON"}}
	if !reflect.DeepEqual(receipt["invalidReports"], want) {
		t.Fatalf("invalidReports %#v", receipt["invalidReports"])
	}
	if strings.Contains(out, "PRIVATE_SCREEN") {
		t.Fatalf("row text in receipt: %s", out)
	}
	for _, r := range receipt["reports"].([]any) {
		if r.(map[string]any)["worker"] == "w2" {
			t.Fatalf("skipped row listed as sent: %s", out)
		}
	}
}

func TestHealth3694PerRowCodes(t *testing.T) {
	valid := health3694Row("Iris", "idle", "empty", "")
	for _, tc := range []struct{ name, row, code string }{
		{"status", health3694Row("Juno", "invented", "empty", ""), "INVALID_STATUS"},
		{"prompt", health3694Row("Juno", "idle", "invented", ""), "INVALID_PROMPT"},
		{"reason", health3694Row("Juno", "dark", "unknown", "invented"), "INVALID_REASON"},
		{"idle with reason", health3694Row("Juno", "idle", "empty", "no_agent"), "REASON_STATUS_MISMATCH"},
		{"locked without reason", health3694Row("Juno", "locked", "menu", ""), "REASON_STATUS_MISMATCH"},
		{"checkedAt", strings.Replace(health3694Row("Juno", "idle", "empty", ""), "2026-12-06T07:40:00Z", "not-a-time", 1), "INVALID_CHECKED_AT"},
		{"lastTurnAt unparsable", strings.Replace(health3694Row("Juno", "idle", "empty", ""), `"lastTurnAt":null`, `"lastTurnAt":"PRIVATE_SCREEN"`, 1), "INVALID_LAST_TURN_AT"},
		{"lastTurnAt after check", strings.Replace(health3694Row("Juno", "idle", "empty", ""), `"lastTurnAt":null`, `"lastTurnAt":"2026-12-07T00:00:00Z"`, 1), "INVALID_LAST_TURN_AT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := health3694Batch(valid, tc.row, health3694Row("Kai", "busy", "not_empty", ""))
			out, n, sent, err := health1181RunFixture(t, health3694Stored("w1", "w3"), 0, true, health3694Registrations, status, `{"hostId":"own"}`)
			if err != nil || n != 1 {
				t.Fatalf("err %v writes %d", err, n)
			}
			if got := health3694SentWorkers(t, sent); !reflect.DeepEqual(got, []string{"w1", "w3"}) {
				t.Fatalf("sent %v", got)
			}
			if !strings.Contains(out, `"code": "`+tc.code+`"`) {
				t.Fatalf("want code %s in %s", tc.code, out)
			}
		})
	}
}

// Every reason the server enum and this CLI's own producer know is accepted.
func TestHealth3694ReasonListMatchesSources(t *testing.T) {
	reasons := map[string]bool{}
	for _, r := range gen.AllWorkerTerminalReason {
		reasons[string(r)] = true
	}
	for _, r := range []terminalstatus.Reason{terminalstatus.Unrecognized, terminalstatus.MenuOrQuestion, terminalstatus.NoTurnForDueTicker, terminalstatus.NoTerminal, terminalstatus.BareShell, terminalstatus.NoAgent, terminalstatus.RateLimited, terminalstatus.NoScreen, terminalstatus.MultipleTerminals} {
		if !r.Valid() {
			t.Fatalf("fixture lists a reason the producer refuses: %s", r)
		}
		if !reasons[string(r)] {
			t.Fatalf("producer reason %s missing from the server enum", r)
		}
	}
	for r := range reasons {
		status := health3694Batch(health3694Row("Iris", "locked", "unknown", r), health3694Row("Juno", "idle", "empty", ""), health3694Row("Kai", "idle", "empty", ""))
		out, n, sent, err := health1181RunFixture(t, health3694Stored("w1", "w2", "w3"), 0, true, health3694Registrations, status, `{"hostId":"own"}`)
		if err != nil || n != 1 || len(health3694SentWorkers(t, sent)) != 3 {
			t.Fatalf("reason %s: err %v writes %d out %s", r, err, n, out)
		}
	}
}

// All registered rows invalid: nothing to send, exit 0, every row reported.
func TestHealth3694AllRowsSkippedSendsNothing(t *testing.T) {
	status := health3694Batch(
		health3694Row("Iris", "invented", "empty", ""),
		health3694Row("Juno", "invented", "empty", ""),
		health3694Row("Kai", "invented", "empty", ""),
	)
	out, n, _, err := health1181RunFixture(t, health3694Stored(), 0, false, health3694Registrations, status, `{"hostId":"own"}`)
	if err != nil || n != 0 {
		t.Fatalf("err %v writes %d", err, n)
	}
	for _, name := range []string{"Iris", "Juno", "Kai"} {
		if !strings.Contains(out, name+"  invalid  INVALID_STATUS\n") {
			t.Fatalf("text receipt missing %s: %q", name, out)
		}
	}
}

// The whole-batch refusals keep "nothing written".
func TestHealth3694WholeBatchRefusals(t *testing.T) {
	valid := health3694Row("Iris", "idle", "empty", "")
	for _, tc := range []struct{ name, status, diagnostic string }{
		{"malformed JSON", `[` + valid, "invalid terminal-status@1 report; nothing written"},
		{"wrong contract", health3694Batch(valid, strings.Replace(health3694Row("Juno", "idle", "empty", ""), "terminal-status@1", "terminal-status@2", 1), health3694Row("Kai", "idle", "empty", "")), "unsupported terminal status contract; expected terminal-status@1; nothing written"},
		{"over 8 MiB", `[` + valid + strings.Repeat(" ", 8<<20) + `]`, "invalid terminal-status@1 report; nothing written"},
		{"duplicate worker", health3694Batch(valid, health3694Row("Iris", "busy", "not_empty", ""), health3694Row("Juno", "idle", "empty", ""), health3694Row("Kai", "idle", "empty", "")), "invalid terminal-status@1 report; nothing written"},
		{"duplicate worker with an invalid row", health3694Batch(valid, health3694Row("Iris", "invented", "empty", ""), health3694Row("Juno", "idle", "empty", ""), health3694Row("Kai", "idle", "empty", "")), "invalid terminal-status@1 report; nothing written"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, n, _, err := health1181RunFixture(t, health3694Stored("w1", "w2", "w3"), 0, true, health3694Registrations, tc.status, `{"hostId":"own"}`)
			if n != 0 || exitcode.FromError(err) != exitcode.Error || err.Error() != tc.diagnostic {
				t.Fatalf("writes %d err %v", n, err)
			}
		})
	}
}
