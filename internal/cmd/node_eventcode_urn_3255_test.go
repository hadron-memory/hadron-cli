package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// #3255 (replaces the #1138 pins): the register entry's second address is
// hrn:eventcode:…; the retired hrn:action:… spelling names nothing and is never
// rewritten (ruling 0251, cor:urn:010:01).
const eventCodeNodeID3255 = "0123456789abcdef0123456789abcdef"

const eventCodeURN3255 = "hrn:eventcode:hadronmemory.com:team-agent:task.finish.open-children"

const retiredActionURN3255 = "hrn:action:hadronmemory.com:team-agent:task.finish.open-children"

func withEventCode3255(payload string) string {
	return strings.Replace(payload, `"memoryId":"mem1"`, `"eventCodeUrn":"`+eventCodeURN3255+`","memoryId":"mem1"`, 1)
}

func TestEventCodeURN3255SingleRead(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		t.Run(map[bool]string{false: "text", true: "json"}[jsonMode], func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"ResolveUrn": `{"data":{"resolveUrn":{"id":"n1","kind":"eventcode","memoryId":"mem1"}}}`,
				"GetNode":    withEventCode3255(nodeGetJSON("")),
			})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			args := []string{"node", "get", eventCodeURN3255, "--server", gql.URL}
			if jsonMode {
				args = append(args, "--json")
			}
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatalf("an event code must resolve to the register node: %v", err)
			}
			var sent struct {
				Urn string `json:"urn"`
			}
			if err := json.Unmarshal(captured["ResolveUrn"], &sent); err != nil {
				t.Fatal(err)
			}
			if sent.Urn != eventCodeURN3255 {
				t.Errorf("resolve input=%q, want the event code URN verbatim", sent.Urn)
			}
			if jsonMode {
				var dto map[string]any
				if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
					t.Fatal(err)
				}
				// Gate R1: both keys, the same (new) spelling, for one release.
				if dto["eventCodeUrn"] != eventCodeURN3255 || dto["actionUrn"] != eventCodeURN3255 {
					t.Errorf("eventCodeUrn=%v actionUrn=%v, want both %s", dto["eventCodeUrn"], dto["actionUrn"], eventCodeURN3255)
				}
				if dto["urn"] != testNodeURN {
					t.Errorf("node address must survive: %v", dto["urn"])
				}
			} else {
				if !strings.Contains(out.String(), "event code urn: "+eventCodeURN3255) {
					t.Errorf("missing event code line: %s", out.String())
				}
				if strings.Contains(out.String(), "action urn") {
					t.Errorf("text still says action urn: %s", out.String())
				}
			}
		})
	}
}

// Ask 2: the retired spelling is sent as typed, the server's null is the
// generic not-found, and nothing names or invents an hrn:eventcode spelling.
func TestEventCodeURN3255RetiredActionIsNotFound(t *testing.T) {
	for _, ref := range []string{
		retiredActionURN3255,
		"hrn:action:hadronmemory.com:team-agent:bad:leaf",
	} {
		t.Run(ref, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{"ResolveUrn": `{"data":{"resolveUrn":null}}`})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"node", "get", ref, "-m", "hrn:mem:acme.com:kb", "--json", "--server", gql.URL})
			err := root.Execute()
			if err == nil || exitCodeFor(err) != exitcode.NotFound {
				t.Fatalf("want exit 4, got %v", err)
			}
			var sent struct {
				Urn string `json:"urn"`
			}
			if err := json.Unmarshal(captured["ResolveUrn"], &sent); err != nil {
				t.Fatal(err)
			}
			if sent.Urn != ref {
				t.Errorf("sent %q, want the input verbatim (no rewrite, no -m compose)", sent.Urn)
			}
			if strings.Contains(err.Error(), "eventcode") || strings.Contains(err.Error(), "hrn:action") {
				t.Errorf("the hint must name only the node grammar: %v", err)
			}
			if out.Len() != 0 {
				t.Errorf("partial stdout: %q", out.String())
			}
		})
	}
}

// A server answering kind "action" (the grant-action word, cor:urn:010:01) is
// not a node to open.
func TestEventCodeURN3255ActionKindIsNotANode(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"ResolveUrn": `{"data":{"resolveUrn":{"id":"n1","kind":"action","memoryId":"mem1"}}}`,
		"GetNode":    nodeGetJSON(""),
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", eventCodeURN3255, "--server", gql.URL})
	err := root.Execute()
	if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "not a node") {
		t.Fatalf("kind action must be refused as not a node, got %v", err)
	}
}

// nodeBatch(refs:) refuses non-node kinds for the whole call, so an event code
// is resolved to its register node's id first; the batch never carries it.
func TestEventCodeURN3255BatchRead(t *testing.T) {
	payload := withEventCode3255(batchNodeJSON(eventCodeNodeID3255, "register:task.finish.open-children"))
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": `{"data":{"resolveUrn":{"id":"` + eventCodeNodeID3255 + `","kind":"eventcode","memoryId":"mem1"}}}`,
		"NodeBatch":  nodeBatchResult([]string{payload}, ""),
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", eventCodeURN3255, testNodeURN, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("mixed event code/node batch must work: %v", err)
	}
	var sent struct {
		Refs []string `json:"refs"`
	}
	if err := json.Unmarshal(captured["NodeBatch"], &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent.Refs) != 2 || sent.Refs[0] != eventCodeNodeID3255 || sent.Refs[1] != testNodeURN {
		t.Errorf("refs=%v, want the resolved id then the node URN", sent.Refs)
	}
	var dto struct {
		Nodes []map[string]any `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatal(err)
	}
	if len(dto.Nodes) != 1 || dto.Nodes[0]["eventCodeUrn"] != eventCodeURN3255 || dto.Nodes[0]["actionUrn"] != eventCodeURN3255 {
		t.Errorf("missing event code address: %s", out.String())
	}
}

func TestEventCodeURN3255BatchUnresolvedIsUnavailable(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{"ResolveUrn": `{"data":{"resolveUrn":null}}`})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", eventCodeURN3255, "hrn:eventcode:hadronmemory.com:team-agent:bad:leaf", "--json", "--server", gql.URL})
	err := root.Execute()
	if err == nil || exitCodeFor(err) != exitcode.NotFound {
		t.Fatalf("want exit 4, got %v", err)
	}
	if _, called := captured["NodeBatch"]; called {
		t.Error("nothing resolved, so there is nothing to batch")
	}
	var dto struct {
		Unavailable []string `json:"unavailable"`
	}
	if jerr := json.Unmarshal([]byte(out.String()), &dto); jerr != nil {
		t.Fatalf("%v: %s", jerr, out.String())
	}
	if len(dto.Unavailable) != 2 || dto.Unavailable[0] != eventCodeURN3255 {
		t.Errorf("unavailable=%v", dto.Unavailable)
	}
}

// Gate R3: an old hrn:action ref in a multi-ref read gets the local exit 2
// every non-node kind gets there, before any request.
func TestEventCodeURN3255RetiredActionInBatchIsUsage(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{"ResolveUrn": `{"data":{"resolveUrn":null}}`})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", retiredActionURN3255, testNodeURN, "--json", "--server", gql.URL})
	err := root.Execute()
	if err == nil || exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("want exit 2, got %v", err)
	}
	if len(captured) != 0 {
		t.Errorf("a request was sent: %v", captured)
	}
}

// cli#3716 BLIND F1: with an event code beside the retired ref, the local
// refusal still comes first: nothing is resolved, nothing is sent, and a
// server error on the resolve cannot take its place.
func TestEventCodeURN3255RetiredActionBesideEventCodeIsUsage(t *testing.T) {
	for _, args := range [][]string{
		{eventCodeURN3255, retiredActionURN3255},
		{retiredActionURN3255, eventCodeURN3255},
	} {
		gql, captured := captureGraphQL(t, map[string]string{"ResolveUrn": `{"errors":[{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`})
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(append(append([]string{"node", "get"}, args...), "--json", "--server", gql.URL))
		err := root.Execute()
		if err == nil || exitCodeFor(err) != exitcode.Usage {
			t.Fatalf("%v: want exit 2, got %v", args, err)
		}
		if len(captured) != 0 {
			t.Errorf("%v: a request was sent: %v", args, captured)
		}
		if out.Len() != 0 {
			t.Errorf("%v: partial stdout: %q", args, out.String())
		}
	}
}

// cli#3716 LOCAL delta F1: with -m naming a memory by ID, the memory read
// would be the first request; the retired ref is still refused before it.
func TestEventCodeURN3255RetiredActionBeforeMemoryLookup(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"GetMemory":  `{"errors":[{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`,
		"ResolveUrn": `{"errors":[{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", eventCodeURN3255, retiredActionURN3255, "findings:x", "-m", "01a1d9c2453a782189ceeafb18c37d61", "--json", "--server", gql.URL})
	err := root.Execute()
	if err == nil || exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("want exit 2, got %v", err)
	}
	if len(captured) != 0 {
		t.Errorf("a request was sent: %v", captured)
	}
	if out.Len() != 0 {
		t.Errorf("partial stdout: %q", out.String())
	}
}

// The wire selects eventCodeUrn only (gate R1); the deprecated alias is not
// selected anywhere.
func TestEventCodeURN3255SelectsEventCodeOnly(t *testing.T) {
	for name, query := range map[string]string{
		"GetNode": gen.GetNode_Operation, "GetNodeRaw": gen.GetNodeRaw_Operation, "NextNode": gen.NextNode_Operation,
		"NodeBatch": gen.NodeBatch_Operation, "NodeBatchContent": gen.NodeBatchContent_Operation,
		"TeamActionRegisterIndex": gen.TeamActionRegisterIndex_Operation,
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(query, "eventCodeUrn") {
				t.Error("must select eventCodeUrn")
			}
			if strings.Contains(query, "actionUrn") {
				t.Error("must not select the deprecated actionUrn")
			}
		})
	}
}

func TestEventCodeURN3255HelpExample(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "hadron node get "+eventCodeURN3255) {
		t.Error("missing event code URN example")
	}
	if strings.Contains(out.String(), "hrn:action") {
		t.Error("help still names the retired spelling")
	}
}

// -m composes a bare loc; an event code names its own agent and reaches
// resolveUrn untouched.
func TestEventCodeURN3255IgnoresMemoryFlag(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": `{"data":{"resolveUrn":{"id":"` + eventCodeNodeID3255 + `","kind":"eventcode","memoryId":"mem1"}}}`,
		"GetNode":    nodeGetJSON(""),
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", eventCodeURN3255, "-m", "hrn:mem:acme.com:kb", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var sent struct {
		Urn string `json:"urn"`
	}
	if err := json.Unmarshal(captured["ResolveUrn"], &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Urn != eventCodeURN3255 {
		t.Errorf("resolve input=%q, want the event code URN verbatim", sent.Urn)
	}
}

// team register reads eventCodeUrn and emits both keys (gate R1).
func TestTeamRegister3255EventCodeKeys(t *testing.T) {
	rows := `[{"code":"z.mapped","state":"MAPPED","eventCodeUrn":"hrn:eventcode:acme.com:team:z.mapped","entryUrn":"hrn:node:acme.com:team:register:z.mapped","definedBy":"hrn:agent:acme.com:team","taskLoc":"tasks:finish","taskUrn":"hrn:node:acme.com:coder:tasks:finish"}]`
	_, out, err := runTeamTask(t, registerResponses1577(rows, 1, false), "team", "register", "--app", "capp100000000000000000000", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal([]byte(out), &page); err != nil {
		t.Fatal(err)
	}
	want := "hrn:eventcode:acme.com:team:z.mapped"
	if len(page.Entries) != 1 || page.Entries[0]["eventCodeUrn"] != want || page.Entries[0]["actionUrn"] != want {
		t.Fatalf("entries %s", out)
	}
	_, text, err := runTeamTask(t, registerResponses1577(rows, 1, false), "team", "register", "--app", "capp100000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, want) || strings.Contains(text, "ACTION") {
		t.Fatalf("text %s", text)
	}
}

func TestTeamRegister3255HelpSaysEventCode(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "register", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "event code register") || strings.Contains(strings.ToLower(out.String()), "action register") {
		t.Errorf("help: %s", out.String())
	}
}

// cli#3716 LOCAL F1: node next carries both keys with the same value (R1).
func TestNodeNext3255EmitsBothEventCodeKeys(t *testing.T) {
	node := strings.Replace(nodeDetailJSON, `"id":"n1"`, `"id":"n1","eventCodeUrn":"`+eventCodeURN3255+`"`, 1)
	out, _, code, _ := runNext1009(t, `{"data":{"nextNode":`+node+`}}`, "hrn:node:acme.com:kb:p", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var dto map[string]any
	if err := json.Unmarshal([]byte(out), &dto); err != nil {
		t.Fatal(err)
	}
	if dto["eventCodeUrn"] != eventCodeURN3255 || dto["actionUrn"] != eventCodeURN3255 {
		t.Fatalf("eventCodeUrn=%v actionUrn=%v", dto["eventCodeUrn"], dto["actionUrn"])
	}
}

// Peter's audit on #3716: every command this PR changes that takes a node ref
// with -m, given a memory ID and the retired spelling. A batch and node next
// refuse it locally (exit 2, no request: gate R3); a single read and the
// authoring check send it as typed (Ask 2) and never read the -m memory, since
// a qualified ref ignores -m.
const memoryID3255 = "01a1d9c2453a782189ceeafb18c37d61"

func TestEventCodeURN3255RetiredActionWithMemoryID(t *testing.T) {
	boom := `{"errors":[{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`
	t.Run("node next", func(t *testing.T) {
		for _, args := range [][]string{
			{"node", "next", retiredActionURN3255, "-m", memoryID3255},
			{"node", "next", "hrn:node:acme.com:kb:guides", "--after", retiredActionURN3255, "-m", memoryID3255},
		} {
			gql, captured := captureGraphQL(t, map[string]string{"GetMemory": boom, "NextNode": boom})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(args, "--json", "--server", gql.URL))
			err := root.Execute()
			if err == nil || exitCodeFor(err) != exitcode.Usage || len(captured) != 0 || out.Len() != 0 {
				t.Fatalf("%v: want exit 2 and no request, got %v sent=%v out=%q", args, err, captured, out.String())
			}
		}
	})
	t.Run("single node get", func(t *testing.T) {
		gql, captured := captureGraphQL(t, map[string]string{"GetMemory": boom, "ResolveUrn": `{"data":{"resolveUrn":null}}`})
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs([]string{"node", "get", retiredActionURN3255, "-m", memoryID3255, "--json", "--server", gql.URL})
		err := root.Execute()
		if err == nil || exitCodeFor(err) != exitcode.NotFound {
			t.Fatalf("want the server's not-found (exit 4), got %v", err)
		}
		if _, read := captured["GetMemory"]; read || len(captured) != 1 {
			t.Fatalf("want exactly the resolve, no memory read: %v", captured)
		}
	})
	t.Run("authoring check", func(t *testing.T) {
		gql, captured := captureGraphQL(t, map[string]string{"GetMemory": boom, "NodeAuthoringCheck": `{"data":{"nodeAuthoringCheck":{"state":"PASS","code":null,"message":null,"role":null,"recovery":null}}}`})
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs([]string{"node", "authoring-check", retiredActionURN3255, "-m", memoryID3255, "--json", "--server", gql.URL})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if _, read := captured["GetMemory"]; read || len(captured) != 1 {
			t.Fatalf("want exactly the check, no memory read: %v", captured)
		}
		var vars struct {
			Input map[string]json.RawMessage `json:"input"`
		}
		_ = json.Unmarshal(captured["NodeAuthoringCheck"], &vars)
		if string(vars.Input["ref"]) != `"`+retiredActionURN3255+`"` || vars.Input["memoryRef"] != nil {
			t.Fatalf("input = %v, want the ref as typed and no memoryRef", vars.Input)
		}
	})
}
