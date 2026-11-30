package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gqltypes"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3335: `app attachable-memories` reads Query.attachableMemories and
// `agent update --default-chat-home` writes updateAgent(defaultChatHome).

type attachableCall struct{ Vars map[string]json.RawMessage }

// attachableServer serves n memories (m000..) in name order with the server's
// own paging: limit default 20, cap 200, limit 0 = total only.
func attachableServer(t *testing.T, n int) (*httptest.Server, *[]attachableCall) {
	t.Helper()
	var mu sync.Mutex
	calls := &[]attachableCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			OperationName string                     `json:"operationName"`
			Variables     map[string]json.RawMessage `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.OperationName != "AttachableMemories" {
			_, _ = w.Write([]byte(`{"data":null}`))
			return
		}
		mu.Lock()
		*calls = append(*calls, attachableCall{Vars: body.Variables})
		mu.Unlock()
		limit, offset := 20, 0
		if v, ok := body.Variables["limit"]; ok {
			_ = json.Unmarshal(v, &limit)
		}
		if v, ok := body.Variables["offset"]; ok {
			_ = json.Unmarshal(v, &offset)
		}
		if limit > 200 {
			limit = 200
		}
		items := []string{}
		for i := offset; i < n && len(items) < limit; i++ {
			items = append(items, fmt.Sprintf(`{"id":"id%03d","urn":"hrn:mem:acme.com:m%03d","name":"m%03d","class":"standard"}`, i, i, i))
		}
		_, _ = fmt.Fprintf(w, `{"data":{"attachableMemories":{"total":%d,"items":[%s]}}}`, n, strings.Join(items, ","))
	}))
	t.Cleanup(srv.Close)
	return srv, calls
}

func runAttachable(t *testing.T, srvURL string, argv ...string) (string, string, error) {
	t.Helper()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append([]string{"--server", srvURL}, argv...))
	err := root.Execute()
	return out.String(), f.IOStreams.ErrOut.(*strings.Builder).String(), err
}

func TestAttachableMemories3335AllWalksToTheEndWithoutDropOrDuplicate(t *testing.T) {
	srv, calls := attachableServer(t, 450)
	out, _, err := runAttachable(t, srv.URL, "app", "attachable-memories", "hrn:app:acme.com:eng-team", "--all", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Items []struct{ ID string } `json:"items"`
		Total int                   `json:"total"`
	}
	if err := json.Unmarshal([]byte(out), &page); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, it := range page.Items {
		if seen[it.ID] {
			t.Fatalf("duplicate row %s", it.ID)
		}
		seen[it.ID] = true
	}
	if len(page.Items) != 450 || page.Total != 450 {
		t.Fatalf("want all 450 rows, got %d (total %d)", len(page.Items), page.Total)
	}
	// The server's own cap is passed through: 200, 200, 50.
	if len(*calls) != 3 || string((*calls)[0].Vars["limit"]) != "200" {
		t.Fatalf("calls: %+v", *calls)
	}
}

func TestAttachableMemories3335LimitZeroIsCountOnlyAndIsSent(t *testing.T) {
	srv, calls := attachableServer(t, 7)
	out, _, err := runAttachable(t, srv.URL, "app", "attachable-memories", "hrn:app:acme.com:eng-team", "--limit", "0", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if string((*calls)[0].Vars["limit"]) != "0" {
		t.Fatalf("limit 0 must reach the wire: %v", (*calls)[0].Vars)
	}
	var page struct {
		Items []json.RawMessage `json:"items"`
		Total int               `json:"total"`
	}
	if err := json.Unmarshal([]byte(out), &page); err != nil || page.Items == nil || len(page.Items) != 0 || page.Total != 7 {
		t.Fatalf("count only, items [] not null: %+v %v\n%s", page, err, out)
	}
}

func TestAttachableMemories3335DefaultPageQueryAndContinuationHint(t *testing.T) {
	srv, calls := attachableServer(t, 30)
	out, errOut, err := runAttachable(t, srv.URL, "app", "attachable-memories", "hrn:app:acme.com:eng-team", "--query", "notes")
	if err != nil {
		t.Fatal(err)
	}
	v := (*calls)[0].Vars
	if string(v["limit"]) != "20" || string(v["query"]) != `"notes"` {
		t.Fatalf("vars: %v", v)
	}
	if _, sent := v["offset"]; sent {
		t.Fatalf("offset 0 is omitted: %v", v)
	}
	if !strings.Contains(errOut, "showing 20 of 30; next page: repeat this command with --offset 20 --limit 20") {
		t.Fatalf("continuation hint: %q", errOut)
	}
	// The help and output say "attachable": an attachment gives the App no read (cor:dmo:060:22).
	if !strings.Contains(out, "hrn:mem:acme.com:m000") || strings.Contains(strings.ToLower(out), "accessible") {
		t.Fatalf("table:\n%s", out)
	}
}

func TestAttachableMemories3335RefusesBadPagingBeforeAnyRequest(t *testing.T) {
	srv, calls := attachableServer(t, 3)
	for _, argv := range [][]string{
		{"--limit", "201"}, {"--limit", "-1"}, {"--offset", "-1"}, {"--all", "--offset", "5"}, {"--all", "--limit", "5"},
	} {
		_, _, err := runAttachable(t, srv.URL, append([]string{"app", "attachable-memories", "hrn:app:acme.com:eng-team"}, argv...)...)
		if exitCodeFor(err) != exitcode.Usage {
			t.Fatalf("%v: want usage exit, got %v", argv, err)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("no request may be sent: %v", *calls)
	}
}

// cor:api:140:03: the server refuses an unknown App, a deleted one and one the
// caller is not a member of with the same FORBIDDEN, so the CLI must give the same
// exit and text for them, from the server's real code, and APP_UNINSTALLED stays
// its own answer. Each ref is a distinct request; the server's answer is keyed
// by the code, not canned per test.
func TestAttachableMemories3335UnknownAndUnreadableAppAreRefusedAlike(t *testing.T) {
	run := func(resp, ref string) (int, string) {
		srv, calls := captureGraphQL(t, map[string]string{"AttachableMemories": resp})
		defer srv.Close()
		_, _, err := runAttachable(t, srv.URL, "app", "attachable-memories", ref)
		if err == nil {
			t.Fatal("want an error")
		}
		if !strings.Contains(string(calls["AttachableMemories"]), ref) {
			t.Fatalf("the ref %s must reach the wire: %s", ref, calls["AttachableMemories"])
		}
		return exitCodeFor(err), err.Error()
	}
	const forbidden = `{"errors":[{"message":"You do not have access to this App","extensions":{"code":"FORBIDDEN"}}],"data":null}`
	c1, m1 := run(forbidden, "hrn:app:acme.com:not-a-member")
	c2, m2 := run(forbidden, "hrn:app:acme.com:never-existed")
	if c1 != c2 || m1 != m2 || c1 != exitcode.Forbidden {
		t.Fatalf("outcomes differ or are not FORBIDDEN: %d %q vs %d %q", c1, m1, c2, m2)
	}
	const uninstalled = `{"errors":[{"message":"App is uninstalled","extensions":{"code":"APP_UNINSTALLED"}}],"data":null}`
	c3, m3 := run(uninstalled, "hrn:app:acme.com:gone")
	if m3 == m1 || c3 != exitcode.Conflict {
		t.Fatalf("APP_UNINSTALLED must stay its own answer, exit %d: %d %q", exitcode.Conflict, c3, m3)
	}
}

func TestAttachableMemories3335NextPageHintKeepsTheCommandAndOffsetPastEndSaysSo(t *testing.T) {
	srv, _ := attachableServer(t, 30)
	_, errOut, err := runAttachable(t, srv.URL, "app", "attachable-memories", "hrn:app:acme.com:eng-team", "--query", "m")
	if err != nil || !strings.Contains(errOut, "repeat this command with --offset 20 --limit 20") {
		t.Fatalf("hint: %q %v", errOut, err)
	}
	out, _, err := runAttachable(t, srv.URL, "app", "attachable-memories", "hrn:app:acme.com:eng-team", "--offset", "100")
	if err != nil || !strings.Contains(out, "no rows at this offset (30 attachable memories in total)") {
		t.Fatalf("past the end: %q %v", out, err)
	}
}

// --- agent update --default-chat-home ---

func agentWithHome3335(home string) string {
	return strings.Replace(agentJSON, `"usesTasks":true,`, `"usesTasks":true,"defaultChatHome":`+home+`,`, 1)
}

func TestAgentUpdate3335TriStateDefaultChatHome(t *testing.T) {
	// omitted: the old document, nothing about the home on the wire or in the receipt
	calls, out, err := runTeamTask(t, map[string]string{"UpdateAgent": `{"data":{"updateAgent":` + agentJSON + `}}`},
		"agent", "update", "agt1", "--name", "Renamed")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(findCall(t, calls, "UpdateAgent").RawVars), "efaultChatHome") || strings.Contains(out, "chat home") {
		t.Fatalf("omitted must stay omitted:\n%s", out)
	}
	// set
	calls, out, err = runTeamTask(t, map[string]string{"SetAgentDefaultChatHome": `{"data":{"updateAgent":` + agentWithHome3335(`"PERSONAL"`) + `}}`},
		"agent", "update", "agt1", "--default-chat-home", "PERSONAL")
	if err != nil {
		t.Fatal(err)
	}
	if findCall(t, calls, "SetAgentDefaultChatHome").Vars["defaultChatHome"] != "PERSONAL" || !strings.Contains(out, "  default chat home: PERSONAL\n") {
		t.Fatalf("set:\n%s", out)
	}
	// clear: an explicit null, never an empty string
	calls, out, err = runTeamTask(t, map[string]string{"SetAgentDefaultChatHome": `{"data":{"updateAgent":` + agentWithHome3335(`null`) + `}}`},
		"agent", "update", "agt1", "--clear-default-chat-home")
	if err != nil {
		t.Fatal(err)
	}
	var vars map[string]json.RawMessage
	if err := json.Unmarshal(findCall(t, calls, "SetAgentDefaultChatHome").RawVars, &vars); err != nil {
		t.Fatal(err)
	}
	if v, ok := vars["defaultChatHome"]; !ok || string(v) != "null" || !strings.Contains(out, "  default chat home: none\n") {
		t.Fatalf("clear must send an explicit null: %v\n%s", vars, out)
	}
}

func TestAgentUpdate3335RefusesGroupEmptyAndCombinedBeforeAnyRequest(t *testing.T) {
	for _, argv := range [][]string{
		{"--default-chat-home", "GROUP"},
		{"--default-chat-home", "app_shared"},
		{"--default-chat-home", ""},
		{"--default-chat-home", "PRIVATE", "--clear-default-chat-home"},
		{"--clear-default-chat-home=false"},
	} {
		calls, _, err := runTeamTask(t, map[string]string{}, append([]string{"agent", "update", "agt1"}, argv...)...)
		if exitCodeFor(err) != exitcode.Usage {
			t.Fatalf("%v: want usage exit, got %v", argv, err)
		}
		for _, c := range *calls {
			if c.Op == "SetAgentDefaultChatHome" || c.Op == "UpdateAgent" {
				t.Fatalf("%v: a write was sent", argv)
			}
		}
	}
}

func TestChatHomeInput3335MarshalsThreeStatesAndRefusesTheZeroValue(t *testing.T) {
	for in, want := range map[gqltypes.ChatHomeInput]string{
		{Value: "PERSONAL"}: `"PERSONAL"`, {Value: "APP_SHARED"}: `"APP_SHARED"`, {Value: "PRIVATE"}: `"PRIVATE"`, {Clear: true}: `null`,
	} {
		b, err := json.Marshal(in)
		if err != nil || string(b) != want {
			t.Fatalf("%+v: %s %v, want %s", in, b, err, want)
		}
	}
	for _, bad := range []gqltypes.ChatHomeInput{{}, {Value: "GROUP"}, {Value: "personal"}} {
		if _, err := json.Marshal(bad); err == nil {
			t.Fatalf("%+v must not marshal", bad)
		}
	}
}

// The home is its own request, sent before the others; the receipt and JSON merge.
func TestAgentUpdate3335HomeWithOtherFlagsIsTwoRequestsInOrder(t *testing.T) {
	calls, out, err := runTeamTask(t, map[string]string{
		"SetAgentDefaultChatHome": `{"data":{"updateAgent":` + agentWithHome3335(`"PRIVATE"`) + `}}`,
		"UpdateAgent":             `{"data":{"updateAgent":` + agentJSON + `}}`,
	}, "agent", "update", "agt1", "--default-chat-home", "PRIVATE", "--name", "Renamed", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, c := range *calls {
		if c.Op == "SetAgentDefaultChatHome" || c.Op == "UpdateAgent" {
			order = append(order, c.Op)
		}
	}
	if strings.Join(order, ",") != "SetAgentDefaultChatHome,UpdateAgent" {
		t.Fatalf("order: %v", order)
	}
	if strings.Contains(string(findCall(t, calls, "UpdateAgent").RawVars), "efaultChatHome") {
		t.Fatal("the second request must not carry the home")
	}
	if !strings.Contains(out, `"defaultChatHome": "PRIVATE"`) {
		t.Fatalf("--json must carry the home the server returned:\n%s", out)
	}
}

func TestAgentUpdate3335JSONCarriesNullAfterAClear(t *testing.T) {
	_, out, err := runTeamTask(t, map[string]string{"SetAgentDefaultChatHome": `{"data":{"updateAgent":` + agentWithHome3335(`null`) + `}}`},
		"agent", "update", "agt1", "--clear-default-chat-home", "--json")
	if err != nil || !strings.Contains(out, `"defaultChatHome": null`) {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestAgentUpdate3335FailuresOfEitherRequest(t *testing.T) {
	const fail = `{"errors":[{"message":"boom","extensions":{"code":"FORBIDDEN"}}],"data":null}`
	// First request refused (older server, no permission): nothing else is sent.
	calls, _, err := runTeamTask(t, map[string]string{"SetAgentDefaultChatHome": fail},
		"agent", "update", "agt1", "--default-chat-home", "PERSONAL", "--name", "Renamed")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, c := range *calls {
		if c.Op == "UpdateAgent" {
			t.Fatal("a refused home must send nothing else")
		}
	}
	// Schema mismatch on an older server is a usage-class refusal and also sends nothing else.
	const mismatch = `{"errors":[{"message":"Cannot query field \"defaultChatHome\" on type \"Agent\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}],"data":null}`
	calls, _, err = runTeamTask(t, map[string]string{"SetAgentDefaultChatHome": mismatch},
		"agent", "update", "agt1", "--default-chat-home", "PERSONAL", "--name", "Renamed")
	if err == nil || exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("older server: want exit 2, got %v", err)
	}
	for _, c := range *calls {
		if c.Op == "UpdateAgent" {
			t.Fatal("a schema mismatch must send nothing else")
		}
	}
	// Second request refused after the home was set: the home was sent and the
	// failure says so on stderr.
	calls, _, stderr, err := runTeamTaskAll1524(t, map[string]string{
		"SetAgentDefaultChatHome": `{"data":{"updateAgent":` + agentWithHome3335(`"PERSONAL"`) + `}}`,
		"UpdateAgent":             fail,
	}, "agent", "update", "agt1", "--default-chat-home", "PERSONAL", "--name", "Renamed")
	if err == nil {
		t.Fatal("want an error")
	}
	if findCall(t, calls, "SetAgentDefaultChatHome").Vars["defaultChatHome"] != "PERSONAL" || !strings.Contains(stderr, "default chat home was already set") {
		t.Fatalf("partial failure must be named:\n%s", stderr)
	}
}

// Each of these guards a behaviour a mutant could silently remove.
func TestAttachableMemories3335OffsetQueryAndWalkGuards(t *testing.T) {
	srv, calls := attachableServer(t, 30)
	if _, _, err := runAttachable(t, srv.URL, "app", "attachable-memories", "hrn:app:acme.com:eng-team", "--offset", "5", "--limit", "3"); err != nil {
		t.Fatal(err)
	}
	if string((*calls)[0].Vars["offset"]) != "5" {
		t.Fatalf("--offset must reach the wire: %v", (*calls)[0].Vars)
	}
	*calls = nil
	if _, _, err := runAttachable(t, srv.URL, "app", "attachable-memories", "hrn:app:acme.com:eng-team", "--all", "--query", "m"); err != nil {
		t.Fatal(err)
	}
	for _, c := range *calls {
		if string(c.Vars["query"]) != `"m"` {
			t.Fatalf("--query must be sent on every page of --all: %v", c.Vars)
		}
	}
}

func TestAttachableMemories3335AllEndsWhenTheTotalOverstatesAndNullItemsAreRefused(t *testing.T) {
	// total says 10 but the server serves only 4 rows: the walk must end, not loop.
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits > 5 {
			http.Error(w, "looping", http.StatusInternalServerError)
			return
		}
		if hits == 1 {
			_, _ = w.Write([]byte(`{"data":{"attachableMemories":{"total":10,"items":[{"id":"a","urn":"hrn:mem:acme.com:a","name":"a","class":"standard"},{"id":"b","urn":"hrn:mem:acme.com:b","name":"b","class":"standard"},{"id":"c","urn":"hrn:mem:acme.com:c","name":"c","class":"standard"},{"id":"d","urn":"hrn:mem:acme.com:d","name":"d","class":"standard"}]}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"attachableMemories":{"total":10,"items":[]}}}`))
	}))
	defer srv.Close()
	out, _, err := runAttachable(t, srv.URL, "app", "attachable-memories", "hrn:app:acme.com:eng-team", "--all", "--json")
	if err != nil || hits != 2 || strings.Count(out, `"id"`) != 4 {
		t.Fatalf("hits=%d err=%v\n%s", hits, err, out)
	}
	nul := fakeGraphQL(t, map[string]string{"AttachableMemories": `{"data":{"attachableMemories":{"total":1,"items":null}}}`})
	defer nul.Close()
	if _, _, err := runAttachable(t, nul.URL, "app", "attachable-memories", "hrn:app:acme.com:eng-team"); exitCodeFor(err) != exitcode.Error {
		t.Fatalf("null items must be refused: %v", err)
	}
}
