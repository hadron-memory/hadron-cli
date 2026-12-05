package cmd

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// cli#3328: node list --all-types sends NodeFilter.allNodeTypes (hadron-server
// #5637), memory loc-segments --types sends memoryLocSegments(nodeTypes:)
// (hadron-server #5639). Omitted, neither flag puts anything on the wire.

func TestNodeListAllTypesWire3328(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		want    string // "" = key absent
		wantNil bool   // the whole filter object absent
	}{
		{"unset sends no filter object", nil, "", true},
		{"unset beside another filter", []string{"--children-of", "conversations"}, "", false},
		{"flag", []string{"--all-types"}, "true", false},
		{"with children-of", []string{"--children-of", "conversations", "--all-types"}, "true", false},
		{"explicit false", []string{"--all-types=false"}, "false", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vars, code := nodeLsChildrenRun(t, tc.args...)
			if code != 0 {
				t.Fatalf("exit %d", code)
			}
			filter, has := vars["filter"].(map[string]any)
			if _, present := vars["filter"]; tc.wantNil {
				if present {
					t.Fatalf("filter key must be absent for a bare list: %v", vars)
				}
				return
			}
			if !has {
				t.Fatalf("filter must be an object: %v", vars)
			}
			raw, ok := filter["allNodeTypes"]
			if tc.want == "" {
				if ok {
					t.Fatalf("allNodeTypes must be omitted, got %v", raw)
				}
				return
			}
			b, _ := json.Marshal(raw)
			if !ok || string(b) != tc.want {
				t.Fatalf("allNodeTypes = %s (present %v), want %s: %v", b, ok, tc.want, vars)
			}
		})
	}
}

// hadron-server#5637 refuses allNodeTypes with nodeType/nodeTypes
// (BAD_USER_INPUT, naming the fields). The CLI passes all three through and
// lets the server answer, as it does for --type with --types (cli#1528).
func TestNodeListAllTypesWithTypePassesThrough3328(t *testing.T) {
	for _, tc := range []struct {
		args      []string
		field     string
		wantField string
	}{
		{[]string{"--all-types", "--type", "task"}, "nodeType", `"task"`},
		{[]string{"--all-types", "--types", "data,task"}, "nodeTypes", `["data","task"]`},
		{[]string{"--all-types", "--types", ""}, "nodeTypes", `[]`},
	} {
		args := tc.args
		srv, calls := captureGraphQL(t, map[string]string{"FindNodes": `{"errors":[{"message":"allNodeTypes conflicts with nodeType","extensions":{"code":"BAD_USER_INPUT"}}]}`})
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(append([]string{"node", "list", "--json", "--server", srv.URL}, args...))
		err := root.Execute()
		if err == nil || renderError(f, err) != 2 {
			t.Fatalf("%v: want the server's usage refusal (exit 2), got %v", args, err)
		}
		raw, ok := calls["FindNodes"]
		if !ok {
			t.Fatalf("%v: must reach the server, not a local refusal", args)
		}
		var vars struct {
			Filter map[string]json.RawMessage `json:"filter"`
		}
		if err := json.Unmarshal(raw, &vars); err != nil {
			t.Fatal(err)
		}
		if string(vars.Filter["allNodeTypes"]) != "true" {
			t.Fatalf("%v: allNodeTypes not sent: %s", args, raw)
		}
		if got := string(vars.Filter[tc.field]); got != tc.wantField {
			t.Fatalf("%v: %s = %s, want %s (the CLI must not drop or rewrite the companion): %s", args, tc.field, got, tc.wantField, raw)
		}
	}
}

// The omitempty directive is per operation file: a NodeFilter caller that lacks
// it would send allNodeTypes: null when unset. Every operation that builds a
// NodeFilter from flags must stay silent on it.
func TestNodeListAllTypesOnSearchPath3328(t *testing.T) {
	vars, code := nodeLsChildrenRun(t, "--search", "term", "--types", "data")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	filter, ok := vars["filter"].(map[string]any)
	if !ok || filter["nodeTypes"] == nil {
		t.Fatalf("search path must send a filter carrying nodeTypes: %v", vars)
	}
	if _, ok := filter["allNodeTypes"]; ok {
		t.Fatalf("allNodeTypes must be omitted: %v", vars)
	}
	vars, code = nodeLsChildrenRun(t, "--search", "term", "--all-types")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	filter, ok = vars["filter"].(map[string]any)
	if !ok || filter["allNodeTypes"] != true {
		t.Fatalf("--search --all-types must forward allNodeTypes: %v", vars)
	}
}

func TestMemoryLocSegmentsTypesWire3328(t *testing.T) {
	empty := `{"data":{"memoryLocSegments":{"items":[],"hasMore":false,"endCursor":null}}}`
	for _, tc := range []struct {
		name string
		args []string
		want string // "" = key absent
	}{
		{"unset", nil, ""},
		{"one type", []string{"--types", "system"}, `["system"]`},
		{"comma and repeat", []string{"--types", "system,chat-message", "--types", "info"}, `["system","chat-message","info"]`},
		{"explicit empty is sent, the server refuses it", []string{"--types", ""}, `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runLoc1744(t, empty, append([]string{"--memory", "hrn:mem:acme.com:kb", "--json"}, tc.args...)...)
			if r.err != nil || len(r.vars) != 1 {
				t.Fatalf("err %v calls %d", r.err, len(r.vars))
			}
			got, ok := r.vars[0]["nodeTypes"]
			if tc.want == "" {
				if ok {
					t.Fatalf("nodeTypes must be omitted, got %s", got)
				}
				return
			}
			if !ok || string(got) != tc.want {
				t.Fatalf("nodeTypes = %s (present %v), want %s", got, ok, tc.want)
			}
		})
	}
}

// An argument written in a GraphQL document is validated even when its variable
// is omitted, so a server older than hadron-server#5639 rejects every document
// that names nodeTypes. The unfiltered call must therefore use a document that
// never mentions it; only --types switches to the one that does.
func TestMemoryLocSegmentsOperationChoice3328(t *testing.T) {
	empty := `{"data":{"memoryLocSegments":{"items":[],"hasMore":false,"endCursor":null}}}`
	r := runLoc1744(t, empty, "--memory", "m", "--json")
	if r.err != nil || len(r.ops) != 1 {
		t.Fatalf("err %v ops %v", r.err, r.ops)
	}
	if r.ops[0] != "MemoryLocSegments" || strings.Contains(r.queries[0], "nodeTypes") {
		t.Fatalf("unfiltered call must send the original document without nodeTypes: %s %q", r.ops[0], r.queries[0])
	}
	r = runLoc1744(t, empty, "--memory", "m", "--types", "system", "--json")
	if r.err != nil || len(r.ops) != 1 {
		t.Fatalf("err %v ops %v", r.err, r.ops)
	}
	if r.ops[0] != "MemoryLocSegmentsTypes" || !strings.Contains(r.queries[0], "nodeTypes") {
		t.Fatalf("--types must send the document that names nodeTypes: %s", r.ops[0])
	}
}

// --types "" is sent as [] and the server's refusal reaches the user as a usage
// error (exit 2), not a silent empty page.
func TestMemoryLocSegmentsTypesRefusal3328(t *testing.T) {
	r := runLoc1744(t, `{"errors":[{"message":"nodeTypes must not be empty","extensions":{"code":"BAD_USER_INPUT"}}]}`, "--memory", "m", "--types", "", "--json")
	if r.err == nil {
		t.Fatal("want the server's refusal")
	}
	f, _ := testFactory(t)
	if code := renderError(f, r.err); code != 2 {
		t.Fatalf("exit %d, want 2: %v", code, r.err)
	}
	if rendered := f.IOStreams.ErrOut.(*strings.Builder).String(); !strings.Contains(rendered, "nodeTypes must not be empty") {
		t.Fatalf("the rendered error must carry the server's message, got %q", rendered)
	}
	if len(r.vars) != 1 || string(r.vars[0]["nodeTypes"]) != `[]` {
		t.Fatalf("must reach the server with []: %v", r.vars)
	}
}

func TestMemoryLocSegmentsTypesJSONUnchanged3328(t *testing.T) {
	r := runLoc1744(t, locPage1744, "--memory", "m", "--types", "system", "--json")
	if r.err != nil {
		t.Fatal(r.err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal([]byte(r.out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("shape changed: %s", r.out)
	}
}

func TestAllTypesHelp3328(t *testing.T) {
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	nodeList, _, err := root.Find([]string{"node", "list"})
	if err != nil {
		t.Fatal(err)
	}
	long := flat(nodeList.Long)
	for _, want := range []string{
		"leaves out system and chat-message nodes",
		"--types names other types",
		"--all-types includes every type",
		"The server rejects --all-types combined with --type or --types",
	} {
		if !strings.Contains(long, want) {
			t.Errorf("node list help lacks %q", want)
		}
	}
	if f := nodeList.Flags().Lookup("all-types"); f == nil || f.Usage == "" {
		t.Error("node list has no documented --all-types flag")
	}
	loc, _, err := root.Find([]string{"memory", "loc-segments"})
	if err != nil {
		t.Fatal(err)
	}
	llong := flat(loc.Long)
	for _, want := range []string{
		"every node type by default",
		"unlike node list",
		"--types narrows",
	} {
		if !strings.Contains(llong, want) {
			t.Errorf("loc-segments help lacks %q", want)
		}
	}
	if f := loc.Flags().Lookup("types"); f == nil || f.Usage == "" {
		t.Error("loc-segments has no documented --types flag")
	}
	if strings.Contains(loc.Use, "--all-types") || loc.Flags().Lookup("all-types") != nil {
		t.Error("loc-segments takes no --all-types (D-2026-11-30-R4)")
	}
}

func TestAllTypesAgenticUsage3328(t *testing.T) {
	b, err := os.ReadFile("agentic/agentic-usage.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, want := range []string{
		"[--all-types]",
		"[--types <type,...>]",
		"cli#3328",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("agentic-usage.md lacks %q", want)
		}
	}
}

// cli#3665: the node-types paragraph of the agentic contract says an unfiltered
// `memory loc-segments` works against a server older than #5639, so its closing
// sentence must not claim both flags need both server changes.
func TestAgenticUsageNodeTypesNeedsPerFlag3665(t *testing.T) {
	doc := strings.Join(strings.Fields(string(readContract(t))), " ")
	for _, want := range []string{
		"`node list --all-types` needs hadron-server#5637; `memory loc-segments --types` needs hadron-server#5639; an older server refuses the unknown argument.",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("agentic-usage must end the node-types paragraph with %q", want)
		}
	}
	if strings.Contains(doc, "Needs a server with hadron-server#5637 and #5639") {
		t.Error("the sentence still says both flags need both server changes")
	}
}
