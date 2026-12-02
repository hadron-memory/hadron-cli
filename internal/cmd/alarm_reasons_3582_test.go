package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// hadron-cli#3582: --alarm-reasons / --clear-alarm-reasons on `ticker` and
// `agent ticker-templates`, over hadron-server#5794. The field is tri-state on
// the wire: omitted = no variable, a list sets, an EMPTY list clears.

const tickerWithAlarms3582 = `{"id":"cticker000000000000000000","urn":null,"name":"daily","slug":"daily","app":{"id":"app1"},"cadenceSeconds":600,"anchorAt":"2026-10-19T00:00:00Z","quietHours":null,"channels":[],"relevance":"ALL","reasons":["EVERY_TICK"],"alarmReasons":["alarm:stall.no-progress","alarm:alarm.lead-cadence"],"enabled":true,"owner":null,"nextTickAt":null,"lastTickAt":null,"createdAt":"2026-10-19T00:00:00Z","updatedAt":null}`
const tickerNoAlarms3582 = `{"id":"cticker000000000000000000","urn":null,"name":"daily","slug":"daily","app":{"id":"app1"},"cadenceSeconds":600,"anchorAt":"2026-10-19T00:00:00Z","quietHours":null,"channels":[],"relevance":"ALL","reasons":["EVERY_TICK"],"alarmReasons":[],"enabled":true,"owner":null,"nextTickAt":null,"lastTickAt":null,"createdAt":"2026-10-19T00:00:00Z","updatedAt":null}`

// runTicker3582 runs `hadron ticker <args>` against a capturing fake; it returns the
// raw captured request of `op`, stdout, stderr and the error.
func runTicker3582(t *testing.T, responses map[string]string, op string, args ...string) (map[string]any, string, string, error) {
	t.Helper()
	gql, captured := captureGraphQL(t, responses)
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append(append([]string{"ticker"}, args...), "--app", "acme.com:ops", "--server", gql.URL))
	err := root.Execute()
	var v struct{ Input map[string]any }
	if raw, ok := captured[op]; ok {
		_ = json.Unmarshal(raw, &v)
	}
	return v.Input, out.String(), f.IOStreams.ErrOut.(*strings.Builder).String(), err
}

func wire3582(t *testing.T, in map[string]any, key string) string {
	t.Helper()
	v, ok := in[key]
	if !ok {
		return "<absent>"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func TestTickerAlarmReasonsCreateWire3582(t *testing.T) {
	resp := map[string]string{"CreateTicker": `{"data":{"createTicker":` + tickerWithAlarms3582 + `}}`}
	in, _, _, err := runTicker3582(t, resp, "CreateTicker", "create", "--name", "daily", "--cadence-seconds", "600", "--alarm-reasons", "alarm:stall.no-progress, alarm:alarm.lead-cadence", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if got := wire3582(t, in, "alarmReasons"); got != `["alarm:stall.no-progress","alarm:alarm.lead-cadence"]` {
		t.Fatalf("flag dropped or reshaped on create: %s", got)
	}
	in, _, _, err = runTicker3582(t, resp, "CreateTicker", "create", "--name", "daily", "--cadence-seconds", "600", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if got := wire3582(t, in, "alarmReasons"); got != "<absent>" {
		t.Fatalf("a default was sent on omit: %s", got)
	}
}

func TestTickerAlarmReasonsUpdateWire3582(t *testing.T) {
	resp := map[string]string{"UpdateTicker": `{"data":{"updateTicker":` + tickerWithAlarms3582 + `}}`}
	in, _, _, err := runTicker3582(t, resp, "UpdateTicker", "update", tickerRef, "--alarm-reasons", "alarm:stall.no-progress")
	if err != nil {
		t.Fatal(err)
	}
	if got := wire3582(t, in, "alarmReasons"); got != `["alarm:stall.no-progress"]` {
		t.Fatalf("flag dropped on update: %s", got)
	}
	// Omitted on update: no variable at all (omitted preserves; null or [] would clear).
	in, _, _, err = runTicker3582(t, resp, "UpdateTicker", "update", tickerRef, "--name", "renamed")
	if err != nil {
		t.Fatal(err)
	}
	if got := wire3582(t, in, "alarmReasons"); got != "<absent>" {
		t.Fatalf("default sent on omit: %s", got)
	}
	// --clear-alarm-reasons is the only way to the empty list, and it must reach the wire as [].
	in, _, _, err = runTicker3582(t, resp, "UpdateTicker", "update", tickerRef, "--clear-alarm-reasons")
	if err != nil {
		t.Fatal(err)
	}
	if got := wire3582(t, in, "alarmReasons"); got != `[]` {
		t.Fatalf("clear must send an empty list, not omit or null: %s", got)
	}
}

func TestTickerAlarmReasonsUsage3582(t *testing.T) {
	for _, args := range [][]string{
		{"update", tickerRef, "--alarm-reasons="},
		{"update", tickerRef, "--alarm-reasons", " , "},
		{"update", tickerRef, "--alarm-reasons", "alarm:a,", "--clear-alarm-reasons"},
		{"update", tickerRef, "--alarm-reasons", "alarm:a", "--clear-alarm-reasons"},
		{"create", "--name", "n", "--cadence-seconds", "600", "--alarm-reasons="},
		{"update", tickerRef, "--clear-alarm-reasons=false"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			calls := 0
			gql, _ := captureGraphQLFunc(t, func(op string) string {
				calls++
				return `{"data":{"createTicker":` + tickerNoAlarms3582 + `,"updateTicker":` + tickerNoAlarms3582 + `}}`
			})
			f, _ := testFactory(t)
			r := NewRootCmd(f)
			r.SetArgs(append(append([]string{"ticker"}, args...), "--app", "acme.com:ops", "--server", gql.URL))
			err := r.Execute()
			if exitCodeFor(err) != 2 || calls != 0 || strings.Contains(err.Error(), "unknown flag") {
				t.Fatalf("want the command's own usage refusal before the network, got %v (calls %d)", err, calls)
			}
		})
	}
}

func TestTickerAlarmReasonsReadOutput3582(t *testing.T) {
	// --json: alarmReasons beside the unchanged reasons; [] never null, also when the server sends null.
	for name, row := range map[string]string{"empty": tickerNoAlarms3582, "null": strings.Replace(tickerNoAlarms3582, `"alarmReasons":[]`, `"alarmReasons":null`, 1)} {
		t.Run(name, func(t *testing.T) {
			resp := map[string]string{"GetTicker": `{"data":{"ticker":` + row + `}}`, "TickerSubscribers": `{"data":{"ticker":{"subscribers":{"items":[],"hasNextPage":false,"endCursor":null}}}}`}
			_, out, _, err := runTicker3582(t, resp, "GetTicker", "get", tickerRef, "--json")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, `"alarmReasons": []`) || !strings.Contains(out, `"reasons": [`) {
				t.Fatalf("json: %s", out)
			}
			_, out, _, err = runTicker3582(t, resp, "GetTicker", "get", tickerRef)
			if err != nil || !strings.Contains(out, "alarm reasons none") {
				t.Fatalf("text must show an empty list as none: %v %s", err, out)
			}
		})
	}
	resp := map[string]string{"GetTicker": `{"data":{"ticker":` + tickerWithAlarms3582 + `}}`, "TickerSubscribers": `{"data":{"ticker":{"subscribers":{"items":[],"hasNextPage":false,"endCursor":null}}}}`}
	_, out, _, err := runTicker3582(t, resp, "GetTicker", "get", tickerRef)
	if err != nil || !strings.Contains(out, "alarm reasons alarm:stall.no-progress+alarm:alarm.lead-cadence") {
		t.Fatalf("text read: %v %s", err, out)
	}
	_, out, _, err = runTicker3582(t, resp, "GetTicker", "get", tickerRef, "--json")
	if err != nil || !strings.Contains(out, `"alarm:stall.no-progress"`) {
		t.Fatalf("json read: %v %s", err, out)
	}
}

// The grammar check is a hint: warn on stderr, still send, never exclude team.dark client-side.
func TestTickerAlarmReasonsGrammarIsAHint3582(t *testing.T) {
	resp := map[string]string{"CreateTicker": `{"data":{"createTicker":` + tickerWithAlarms3582 + `}}`}
	for _, bad := range []string{"stall.no-progress", "alarm:", "ALARM:x", "alarm:team.dark"} {
		t.Run(bad, func(t *testing.T) {
			in, _, errOut, err := runTicker3582(t, resp, "CreateTicker", "create", "--name", "daily", "--cadence-seconds", "600", "--alarm-reasons", bad, "--json")
			if err != nil {
				t.Fatalf("a hint must not refuse: %v", err)
			}
			if got := wire3582(t, in, "alarmReasons"); got != `["`+bad+`"]` {
				t.Fatalf("the value must still be sent verbatim: %s", got)
			}
			if bad == "alarm:team.dark" {
				if strings.Contains(errOut, "warning") {
					t.Fatalf("team.dark is the server's refusal, not a client hint: %s", errOut)
				}
			} else if !strings.Contains(errOut, "warning") || !strings.Contains(errOut, "alarm:<event-type>") {
				t.Fatalf("expected a grammar warning on stderr, got %q", errOut)
			}
		})
	}
	_, _, errOut, err := runTicker3582(t, resp, "CreateTicker", "create", "--name", "daily", "--cadence-seconds", "600", "--alarm-reasons", "alarm:stall.no-progress", "--json")
	if err != nil || strings.Contains(errOut, "warning") {
		t.Fatalf("a well-formed value must not warn: %v %q", err, errOut)
	}
}

// The server's refusal reaches the user verbatim and is not rewritten.
func TestTickerAlarmReasonsServerRefusalVerbatim3582(t *testing.T) {
	const msg = "alarm reason alarm:team.dark is not a ticker kind: it wakes nobody"
	resp := map[string]string{"CreateTicker": `{"errors":[{"message":"` + msg + `","extensions":{"code":"BAD_USER_INPUT"}}]}`}
	_, _, _, err := runTicker3582(t, resp, "CreateTicker", "create", "--name", "daily", "--cadence-seconds", "600", "--alarm-reasons", "alarm:team.dark", "--json")
	if err == nil || !strings.Contains(err.Error(), msg) || exitCodeFor(err) != 2 {
		t.Fatalf("refusal must carry the server text and exit 2: %v", err)
	}
}

// ---- Agent ticker templates ----

const templateAlarms3582 = `{"id":"tpl1","revision":3,"shapeVersion":1,"name":"Heartbeat","tickCode":"heartbeat","cadenceSeconds":60,"quietHours":null,"relevance":"ALL","reasons":["EVERY_TICK"],"alarmReasons":["alarm:stall.no-progress"],"createdAt":"2026-10-31T00:00:00Z","updatedAt":null,"agent":{"id":"a1","name":"Worker Agent"}}`

func templateResponses3582(row string) map[string]string {
	return map[string]string{
		"AgentTickerTemplates":      `{"data":{"agentTickerTemplates":[` + row + `]}}`,
		"CreateAgentTickerTemplate": `{"data":{"createAgentTickerTemplate":` + row + `}}`,
		"UpdateAgentTickerTemplate": `{"data":{"updateAgentTickerTemplate":` + row + `}}`,
	}
}

func templateWire3582(t *testing.T, op string, args ...string) (string, error) {
	t.Helper()
	calls, _, err := runTeamTask(t, templateResponses3582(templateAlarms3582), append([]string{"agent", "ticker-templates"}, append(args, "--json")...)...)
	got := stopCalls(calls, op)
	if err != nil {
		return "", err
	}
	if len(got) != 1 {
		t.Fatalf("calls %v", got)
	}
	return wire3582(t, got[0].Vars["input"].(map[string]any), "alarmReasons"), nil
}

func TestTemplateAlarmReasonsWire3582(t *testing.T) {
	for _, tc := range []struct {
		args []string
		op   string
		want string
	}{
		{[]string{"create", "a1", "--name", "H", "--cadence-seconds", "60", "--alarm-reasons", "alarm:stall.no-progress,alarm:alarm.lead-cadence"}, "CreateAgentTickerTemplate", `["alarm:stall.no-progress","alarm:alarm.lead-cadence"]`},
		{[]string{"create", "a1", "--name", "H", "--cadence-seconds", "60"}, "CreateAgentTickerTemplate", "<absent>"},
		{[]string{"update", "tpl1", "--expected-revision", "3", "--alarm-reasons", "alarm:stall.no-progress"}, "UpdateAgentTickerTemplate", `["alarm:stall.no-progress"]`},
		{[]string{"update", "tpl1", "--expected-revision", "3", "--name", "New"}, "UpdateAgentTickerTemplate", "<absent>"},
		{[]string{"update", "tpl1", "--expected-revision", "3", "--clear-alarm-reasons"}, "UpdateAgentTickerTemplate", `[]`},
	} {
		got, err := templateWire3582(t, tc.op, tc.args...)
		if err != nil || got != tc.want {
			t.Fatalf("%v: want %s got %s (%v)", tc.args, tc.want, got, err)
		}
	}
}

func TestTemplateAlarmReasonsUsage3582(t *testing.T) {
	for _, args := range [][]string{
		{"update", "tpl1", "--expected-revision", "3", "--alarm-reasons="},
		{"update", "tpl1", "--expected-revision", "3", "--alarm-reasons", "alarm:a", "--clear-alarm-reasons"},
		{"create", "a1", "--name", "N", "--cadence-seconds", "60", "--alarm-reasons="},
		{"update", "tpl1", "--expected-revision", "3", "--clear-alarm-reasons=false"},
	} {
		calls, _, err := runTeamTask(t, templateResponses3582(templateAlarms3582), append([]string{"agent", "ticker-templates"}, args...)...)
		if exitCodeFor(err) != 2 || len(*calls) != 0 || strings.Contains(err.Error(), "unknown flag") {
			t.Fatalf("args%v err%v calls%v", args, err, *calls)
		}
	}
}

func TestTemplateAlarmReasonsReadOutput3582(t *testing.T) {
	_, out, err := runTeamTask(t, templateResponses3582(templateAlarms3582), "agent", "ticker-templates", "list", "a1", "--json")
	if err != nil || !strings.Contains(out, `"alarmReasons": [`) || !strings.Contains(out, `"alarm:stall.no-progress"`) {
		t.Fatalf("%v %s", err, out)
	}
	empty := strings.Replace(templateAlarms3582, `"alarmReasons":["alarm:stall.no-progress"]`, `"alarmReasons":null`, 1)
	_, out, err = runTeamTask(t, templateResponses3582(empty), "agent", "ticker-templates", "list", "a1", "--json")
	if err != nil || !strings.Contains(out, `"alarmReasons": []`) {
		t.Fatalf("null must read as []: %v %s", err, out)
	}
	_, out, err = runTeamTask(t, templateResponses3582(templateAlarms3582), "agent", "ticker-templates", "list", "a1")
	if err != nil || !strings.Contains(out, "ALARM REASONS") || !strings.Contains(out, "alarm:stall.no-progress") {
		t.Fatalf("%v %s", err, out)
	}
	_, out, err = runTeamTask(t, templateResponses3582(empty), "agent", "ticker-templates", "list", "a1")
	if err != nil || !strings.Contains(out, "none") {
		t.Fatalf("empty must read as none: %v %s", err, out)
	}
}

func TestTemplateAlarmReasonsHintAndRefusal3582(t *testing.T) {
	calls, _, errOut, err := runTeamTaskAll1524(t, templateResponses3582(templateAlarms3582), "agent", "ticker-templates", "create", "a1", "--name", "H", "--cadence-seconds", "60", "--alarm-reasons", "stall.no-progress", "--json")
	if err != nil || !strings.Contains(errOut, "warning") {
		t.Fatalf("grammar hint expected: %v %q", err, errOut)
	}
	if got := wire3582(t, stopCalls(calls, "CreateAgentTickerTemplate")[0].Vars["input"].(map[string]any), "alarmReasons"); got != `["stall.no-progress"]` {
		t.Fatalf("hinted value must still be sent: %s", got)
	}
	const msg = "alarm reason alarm:team.dark is not a ticker kind"
	r := templateResponses3582(templateAlarms3582)
	r["CreateAgentTickerTemplate"] = `{"errors":[{"message":"` + msg + `","extensions":{"code":"BAD_USER_INPUT"}}]}`
	_, _, err = runTeamTask(t, r, "agent", "ticker-templates", "create", "a1", "--name", "H", "--cadence-seconds", "60", "--alarm-reasons", "alarm:team.dark")
	if err == nil || !strings.Contains(err.Error(), msg) {
		t.Fatalf("server refusal must reach the user verbatim: %v", err)
	}
}

// TickerPatch is one generated type shared by UpdateTicker and UpdateTickerInstructed
// (--instruction): the instructed operation must keep the same tri-state, or a
// clear is dropped (an empty list omitted) or an omission is sent as null.
func TestTickerAlarmReasonsInstructedUpdateWire3582(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--clear-alarm-reasons"}, `[]`},
		{[]string{"--alarm-reasons", "alarm:stall.no-progress"}, `["alarm:stall.no-progress"]`},
		{[]string{"--name", "renamed"}, "<absent>"},
	} {
		c := tk2773Case{"update", "UpdateTicker", "UpdateTickerInstructed", "updateTicker", tickerWithAlarms3582, append([]string{"ticker", "update", tickerRef}, tc.args...)}
		captured, err := tk2773Run(t, c, "--instruction", tk2773Claim)
		if err != nil {
			t.Fatal(err)
		}
		var v struct{ Input map[string]any }
		if err := json.Unmarshal(captured["UpdateTickerInstructed"], &v); err != nil {
			t.Fatalf("%v: %s", tc.args, captured["UpdateTickerInstructed"])
		}
		if got := wire3582(t, v.Input, "alarmReasons"); got != tc.want {
			t.Fatalf("%v: want %s got %s", tc.args, tc.want, got)
		}
	}
}
