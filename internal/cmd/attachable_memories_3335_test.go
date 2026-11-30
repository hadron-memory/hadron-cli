package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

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
	if !strings.Contains(out, `"items": []`) && !strings.Contains(out, `"items":[]`) || !strings.Contains(out, `"total": 7`) && !strings.Contains(out, `"total":7`) {
		t.Fatalf("count only, items [] not null:\n%s", out)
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
	if !strings.Contains(errOut, "showing 20 of 30; next page: --offset 20 --limit 20") {
		t.Fatalf("continuation hint: %q", errOut)
	}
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

// cor:api:140:03: an App the caller cannot read is indistinguishable from a
// missing one, so the same server answer must give the same exit and text.
func TestAttachableMemories3335UnreadableAndMissingAppAreByteIdentical(t *testing.T) {
	const resp = `{"errors":[{"message":"App not found","extensions":{"code":"APP_NOT_FOUND"}}],"data":null}`
	run := func(ref string) (int, string) {
		srv := fakeGraphQL(t, map[string]string{"AttachableMemories": resp})
		defer srv.Close()
		_, _, err := runAttachable(t, srv.URL, "app", "attachable-memories", ref)
		if err == nil {
			t.Fatal("want an error")
		}
		return exitCodeFor(err), err.Error()
	}
	c1, m1 := run("hrn:app:acme.com:private-one")
	c2, m2 := run("hrn:app:acme.com:missing-one")
	if c1 != c2 || m1 != m2 || c1 != exitcode.NotFound {
		t.Fatalf("outcomes differ: %d %q vs %d %q", c1, m1, c2, m2)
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
