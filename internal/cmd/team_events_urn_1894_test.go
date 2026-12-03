package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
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

// A 5xx can carry a validation-shaped envelope from a gateway: it is not proof
// the server refused the field, so it stays an error (LOCAL F1). A plain
// transport failure never falls back either.
func TestTeamEventsGatewayAndTransportFailuresNeverFallBack1894(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"503 with a validation envelope": {http.StatusServiceUnavailable, urnValidationRefusal},
		"502 without an envelope":        {http.StatusBadGateway, "bad gateway"},
		"dropped connection":             {0, ""},
	} {
		var ops []string
		var mu sync.Mutex
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				OperationName string `json:"operationName"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !strings.HasPrefix(body.OperationName, "AgentTeamEventsPage") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			mu.Lock()
			ops = append(ops, body.OperationName)
			mu.Unlock()
			if body.OperationName != urnOpEvents {
				_, _ = w.Write([]byte(plainEventsPage()))
				return
			}
			if tc.status == 0 {
				panic(http.ErrAbortHandler)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs([]string{"team", "events", "--app", "hrn:app:acme.com:x", "--server", srv.URL, "--json"})
		err := root.Execute()
		srv.Close()
		if err == nil {
			t.Errorf("%s: want an error, the command succeeded", name)
		}
		for _, op := range ops {
			if op != urnOpEvents {
				t.Errorf("%s: the fallback ran (%v)", name, ops)
			}
		}
		if len(ops) == 0 {
			t.Errorf("%s: the events read never reached the server: %v", name, err)
		}
	}
}

// The retry after a validation refusal must carry the same cursor and filters and keep the page end.
func TestTeamEventsFallbackKeepsArgumentsAndPageEnd1894(t *testing.T) {
	r := taskResponses()
	r[urnOpEvents] = urnValidationRefusal
	r[urnOpFallback] = strings.Replace(plainEventsPage(), `"hasMore":false,"nextCursor":null`, `"hasMore":true,"nextCursor":"evtNull"`, 1)
	calls, out, err := runTeamTask(t, r, "team", "events", "--json", "--after", "evt0", "--since", "2026-12-01T00:00:00Z", "--type", "task.created", "--limit", "2", "--code-prefix", "task.")
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]map[string]any{}
	for _, c := range *calls {
		vars[c.Op] = c.Vars
	}
	if len(vars[urnOpEvents]) < 5 || !reflect.DeepEqual(vars[urnOpEvents], vars[urnOpFallback]) {
		t.Fatalf("the retry changed the request:\n%v\n%v", vars[urnOpEvents], vars[urnOpFallback])
	}
	if !strings.Contains(out, `"hasMore": true`) || !strings.Contains(out, `"nextCursor": "evtNull"`) {
		t.Fatalf("page end lost in the fallback:\n%s", out)
	}
}

// The URN is server text: the table neutralizes terminal controls, --json keeps
// the value as sent.
func TestTeamEventsURNCellIsControlFree1894(t *testing.T) {
	r := taskResponses()
	r[urnOpEvents] = urnEventsPage(`hrn:appevent:\u001b[31mx`)
	_, text, err := runTeamTask(t, r, "team", "events")
	if err != nil || strings.Contains(text, "\x1b") || !strings.Contains(text, "hrn:appevent:") {
		t.Fatalf("err=%v text=%q", err, text)
	}
	_, out, err := runTeamTask(t, r, "team", "events", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got string
	if err := json.Unmarshal(urnEventRows(t, out)[0]["urn"], &got); err != nil || got != "hrn:appevent:\x1b[31mx" {
		t.Fatalf("--json must keep the server's value: %q %v", got, err)
	}
}

// An older server answers a validation refusal with HTTP 400: still a fallback.
func TestTeamEventsHTTP400ValidationRefusalFallsBack1894(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			OperationName string `json:"operationName"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		switch body.OperationName {
		case urnOpEvents:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(urnValidationRefusal))
		case urnOpFallback:
			_, _ = w.Write([]byte(plainEventsPage()))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "events", "--app", "hrn:app:acme.com:x", "--server", srv.URL, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if rows := urnEventRows(t, out.String()); len(rows) != 2 {
		t.Fatalf("rows: %s", out.String())
	}
}
