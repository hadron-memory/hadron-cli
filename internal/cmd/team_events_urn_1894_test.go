package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// cli#1894 (server#3941): `team events` shows each event's server-computed
// appevent URN. It is displayed and passed through, never built or parsed. A
// server that predates AgentTeamEvent.urn rejects the URN-selecting document in
// validation, and only that refusal falls back to the existing document.
const (
	urnOpEvents   = "AgentTeamEventsPageUrn"
	urnOpFallback = "AgentTeamEventsPage"
	urnEvent1     = "hrn:appevent:acme.com:eng-team:01a1d71218bb78b3ae92d8cdcc49c962"
)

func urnEventsPage(urn1 string) string {
	ev := func(id, urn string) string {
		return `{"id":"` + id + `","appId":"capp100000000000000000000","taskId":null,"taskHandle":null,
	"type":"availability.changed","severity":null,"createdAt":"2026-12-01T10:00:00Z",
	"actor":null,"actorRunId":null,"subjectWorker":null,"payload":{},"acknowledgedAt":null,
	"acknowledgedBy":null,"episodeStart":null,"chain":null,"wakes":null` + urn + `}`
	}
	return `{"data":{"agentTeamEventsPage":{"events":[` +
		ev("evtWith", `,"urn":"`+urn1+`"`) + `,` + ev("evtNull", `,"urn":null`) +
		`],"hasMore":false,"nextCursor":null}}}`
}

// plainEventsPage is the answer of the non-URN document: no urn key at all.
func plainEventsPage() string {
	return strings.ReplaceAll(strings.ReplaceAll(urnEventsPage("x"), `,"urn":"x"`, ""), `,"urn":null`, "")
}

const urnValidationRefusal = `{"errors":[{"message":"Cannot query field \"urn\" on type \"AgentTeamEvent\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`

func urnEventRows(t *testing.T, out string) []map[string]json.RawMessage {
	t.Helper()
	var page struct {
		Events []map[string]json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal([]byte(out), &page); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return page.Events
}

func urnOpCalls(calls []attnCall, op string) int {
	n := 0
	for _, c := range calls {
		if c.Op == op {
			n++
		}
	}
	return n
}

func TestTeamEventsShowsServerURN1894(t *testing.T) {
	r := taskResponses()
	r[urnOpEvents] = urnEventsPage(urnEvent1)
	calls, out, err := runTeamTask(t, r, "team", "events", "--json")
	if err != nil {
		t.Fatal(err)
	}
	rows := urnEventRows(t, out)
	if len(rows) != 2 {
		t.Fatalf("rows: %s", out)
	}
	if got := string(rows[0]["urn"]); got != `"`+urnEvent1+`"` {
		t.Fatalf("urn of the first row = %s, want the server's value verbatim", got)
	}
	if got, ok := rows[1]["urn"]; !ok || string(got) != "null" {
		t.Fatalf(`a null urn must be present as null on every row, got %q (present %v)`, got, ok)
	}
	if n := urnOpCalls(*calls, urnOpFallback); n != 0 {
		t.Fatalf("the non-URN document ran %d times against a server that answered", n)
	}
	_, text, err := runTeamTask(t, r, "team", "events")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "URN") || !strings.Contains(tableLine(t, text, "evtWith"), urnEvent1) {
		t.Fatalf("text shows the URN in its row:\n%s", text)
	}
	if strings.Contains(tableLine(t, text, "evtNull"), "hrn:") {
		t.Fatalf("a null urn prints nothing:\n%s", text)
	}
}

func TestTeamEventsOlderServerFallsBackOnURNValidationOnly1894(t *testing.T) {
	r := taskResponses()
	r[urnOpEvents] = urnValidationRefusal
	r[urnOpFallback] = plainEventsPage()
	calls, out, err := runTeamTask(t, r, "team", "events", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if urnOpCalls(*calls, urnOpEvents) != 1 || urnOpCalls(*calls, urnOpFallback) != 1 {
		t.Fatalf("want the URN document once, then the plain one once: %+v", *calls)
	}
	rows := urnEventRows(t, out)
	if len(rows) != 2 {
		t.Fatalf("the fallback must still list the events: %s", out)
	}
	for _, row := range rows {
		if got, ok := row["urn"]; !ok || string(got) != "null" {
			t.Fatalf(`fallback rows carry "urn": null, got %q (present %v)`, got, ok)
		}
	}
	_, text, err := runTeamTask(t, r, "team", "events")
	if err != nil || !strings.Contains(text, "evtWith") || strings.Contains(text, "hrn:appevent") {
		t.Fatalf("fallback text lists events without a URN: err=%v\n%s", err, text)
	}
}

func TestTeamEventsOtherFailuresNeverFallBack1894(t *testing.T) {
	for name, refusal := range map[string]string{
		"authorization":   `{"errors":[{"message":"forbidden","extensions":{"code":"FORBIDDEN"}}]}`,
		"resolver":        `{"errors":[{"message":"boom","path":["agentTeamEventsPage"],"extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`,
		"other field":     `{"errors":[{"message":"Cannot query field \"taskHandle\" on type \"AgentTeamEvent\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`,
		"mixed envelope":  `{"errors":[{"message":"Cannot query field \"urn\" on type \"AgentTeamEvent\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},{"message":"forbidden","extensions":{"code":"FORBIDDEN"}}]}`,
		"urn in resolver": `{"errors":[{"message":"bad \"urn\"","path":["x"],"extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`,
	} {
		r := taskResponses()
		r[urnOpEvents] = refusal
		r[urnOpFallback] = plainEventsPage()
		calls, _, err := runTeamTask(t, r, "team", "events", "--json")
		if err == nil {
			t.Errorf("%s: want an error, the command succeeded", name)
		}
		if n := urnOpCalls(*calls, urnOpFallback); n != 0 {
			t.Errorf("%s: the fallback ran %d times; only a validation refusal naming urn may trigger it", name, n)
		}
	}
}
