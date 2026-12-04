package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// captureGraphQL is like fakeGraphQL but also records request bodies
// per operation so tests can assert on variables.
// capturedMu guards the captured-variables maps: a command may issue
// independent reads concurrently (cli#1677), and the fakes record each one.
var capturedMu sync.Mutex

func captureGraphQL(t *testing.T, responses map[string]string) (*httptest.Server, map[string]json.RawMessage) {
	t.Helper()
	captured := map[string]json.RawMessage{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GET /capabilities (cli#878 part 3's gate, hadron-server#1925) is
		// unauthenticated REST beside the GraphQL surface: answer it as a
		// server with every switch OFF, so command fakes behave like the
		// honest default (and older servers' 404 reads the same).
		if r.Method == http.MethodGet && r.URL.Path == "/capabilities" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"capabilities":[]}`))
			return
		}
		var body struct {
			OperationName string          `json:"operationName"`
			Variables     json.RawMessage `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		body.OperationName = legacyChatReadOperation(body.OperationName)
		var reshape func(string) string
		body.OperationName, reshape = grantReportAsLegacy(body.OperationName, func(op string) bool { _, ok := responses[op]; return ok })
		capturedMu.Lock()
		captured[body.OperationName] = body.Variables
		capturedMu.Unlock()
		resp, ok := responses[body.OperationName]
		if body.OperationName == "SkillPlan" || body.OperationName == "SkillLintPlan" {
			var v struct {
				Input struct {
					Host string `json:"host"`
				} `json:"input"`
			}
			_ = json.Unmarshal(body.Variables, &v)
			if hostResp, exists := responses[body.OperationName+":"+v.Input.Host]; exists {
				resp, ok = hostResp, true
			}
		}
		if !ok && body.OperationName == "NodeBatchContent" {
			resp, ok = responses["NodeBatch"]
		}
		if !ok {
			resp, ok = workerFromStaff(responses, body.OperationName, body.Variables)
		}
		if !ok {
			if body.OperationName == "TeamChatReadHead" || body.OperationName == "TeamChatReadMetadata" {
				resp, ok = teamReadHeadFixture(responses["TeamChatMessages"]), true
			} else {
				resp, ok = unstubbedDefault(body.OperationName)
			}
		}
		if !ok {
			t.Errorf("unexpected operation %q", body.OperationName)
			resp = `{"errors":[{"message":"unexpected operation"}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reshape(translateFindNodes(body.OperationName, pageBeyondFirst(body.OperationName, body.Variables, resp)))))
	}))
	t.Cleanup(server.Close)
	return server, captured
}

// captureGraphQLFunc is captureGraphQL with a per-call responder, for a flow
// whose SECOND call to an operation must answer differently from its first —
// a create-if-missing retry, say. The static map cannot express that, and a
// test that cannot express the retry silently asserts only the happy path.
func captureGraphQLFunc(t *testing.T, respond func(op string) string) (*httptest.Server, map[string]json.RawMessage) {
	t.Helper()
	captured := map[string]json.RawMessage{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GET /capabilities (cli#878 part 3's gate, hadron-server#1925) is
		// unauthenticated REST beside the GraphQL surface: answer it as a
		// server with every switch OFF, so command fakes behave like the
		// honest default (and older servers' 404 reads the same).
		if r.Method == http.MethodGet && r.URL.Path == "/capabilities" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"capabilities":[]}`))
			return
		}
		var body struct {
			OperationName string          `json:"operationName"`
			Variables     json.RawMessage `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		body.OperationName = legacyChatReadOperation(body.OperationName)
		var reshape func(string) string
		body.OperationName, reshape = grantReportAsLegacy(body.OperationName, nil)
		capturedMu.Lock()
		captured[body.OperationName] = body.Variables
		capturedMu.Unlock()
		resp := pageBeyondFirst(body.OperationName, body.Variables, respond(body.OperationName))
		if resp == "" {
			resp, _ = unstubbedDefault(body.OperationName)
		}
		if resp == "" {
			t.Errorf("unexpected operation %q", body.OperationName)
			resp = `{"errors":[{"message":"unexpected operation"}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reshape(resp)))
	}))
	t.Cleanup(server.Close)
	return server, captured
}

const nodeJSON = `{"id":"n1","memoryId":"mem1","loc":"findings:flaky-ci","name":"Flaky CI",
	"nodeType":"finding","tags":["ci"],"updatedAt":"2026-06-11T00:00:00Z"}`

// findNodesVars is the decoded request-variable shape of a FindNodes call — the
// unified field the CLI now sends in place of the old positional `nodes` args.
// The old memory/prefix/nodeType/isRunnable/tags/search knobs now live under
// `filter` (+ `query`/`mode` for a ranked search), so the fake-server variable
// assertions decode into this.
type findNodesVars struct {
	Query  *string `json:"query"`
	Mode   *string `json:"mode"`
	Sort   *string `json:"sort"`
	Limit  *int    `json:"limit"`
	Offset *int    `json:"offset"`
	Filter struct {
		MemoryIds  []string `json:"memoryRefs"`
		LocPrefix  string   `json:"locPrefix"`
		NodeType   string   `json:"nodeType"`
		Tags       []string `json:"tags"`
		Role       *string  `json:"role"`
		IsRunnable *bool    `json:"isRunnable"`
	} `json:"filter"`
}

const nodeDetailJSON = `{"id":"n1","memoryId":"mem1","loc":"findings:flaky-ci","name":"Flaky CI",
	"description":null,"abstract":null,"nodeType":"finding","tags":["ci"],
	"content":"The CI is flaky because...","seq":null,
	"createdAt":"2026-06-10T00:00:00Z","updatedAt":"2026-06-11T00:00:00Z",
	"outgoingEdges":[{"id":"e1","name":"routes-to","loc":"findings:flaky-ci:routes-to:start-here","isRunnable":false,"priority":0,
		"target":{"id":"n2","loc":"start-here","memoryId":"mem1"}}],
	"incomingEdges":[]}`

const resolveNodeJSON = `{"data":{"resolveUrn":{"id":"n1","kind":"node","memoryId":"mem1"}}}`

// resolveNullJSON is the "no such node" resolveUrn reply. Imports probe
// existence to gate an overwrite (#129); a write test that isn't exercising the
// gate mocks this so the probe classifies the target as new and the write runs.
const resolveNullJSON = `{"data":{"resolveUrn":null}}`

const nodeURN = "acme.com::kb::findings:flaky-ci"

func TestNodeLs(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"FindNodes": `{"data":{"nodes":[` + nodeJSON + `]}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "ls", "--memory", "acme.com::kb", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.String(), "findings:flaky-ci") {
		t.Errorf("unexpected output: %s", out.String())
	}
	var vars findNodesVars
	_ = json.Unmarshal(captured["FindNodes"], &vars)
	if len(vars.Filter.MemoryIds) != 1 || vars.Filter.MemoryIds[0] != "acme.com::kb" {
		t.Errorf("--memory should map to filter.memoryIds, got %v", vars.Filter.MemoryIds)
	}
}

func TestNodeGet(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", nodeURN, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.String(), "The CI is flaky") {
		t.Errorf("content missing from output: %s", out.String())
	}
	if !strings.Contains(out.String(), "routes-to") {
		t.Errorf("edges missing from output: %s", out.String())
	}
	var vars struct {
		Urn string `json:"urn"`
	}
	_ = json.Unmarshal(captured["ResolveUrn"], &vars)
	if vars.Urn != "hrn:node:"+nodeURN {
		t.Errorf("resolveUrn must receive the hrn:node:-prefixed URN, got %q", vars.Urn)
	}
}

// #781: a cross-memory edge whose endpoint memory is unreadable comes back with
// target/source == null. The edge readers must render a blank ref, never
// dereference nil.
const nodeNullEdgeDetailJSON = `{"id":"n1","memoryId":"mem1","loc":"findings:flaky-ci","name":"Flaky CI",
	"description":null,"abstract":null,"nodeType":"finding","tags":["ci"],
	"content":"body","data":null,"seq":null,"isRunnable":null,
	"createdAt":"2026-06-10T00:00:00Z","updatedAt":"2026-06-11T00:00:00Z",
	"outgoingEdges":[{"id":"e1","name":"routes-to","loc":"findings:flaky-ci:routes-to:hidden","isRunnable":false,"priority":0,"target":null}],
	"incomingEdges":[{"id":"e2","name":"from","loc":"other:from:findings:flaky-ci","isRunnable":false,"priority":0,"source":null}]}`

func TestNodeGetHandlesNullEdgeEndpoint(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeNullEdgeDetailJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", nodeURN, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("must not panic on a null edge endpoint: %v", err)
	}
	var dto struct {
		OutgoingEdges []struct {
			EdgeID string `json:"edgeId"`
			NodeID string `json:"nodeId"`
			Loc    string `json:"loc"`
		} `json:"outgoingEdges"`
		IncomingEdges []struct {
			EdgeID string `json:"edgeId"`
			NodeID string `json:"nodeId"`
		} `json:"incomingEdges"`
	}
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	// The edge is still surfaced, with a blank hidden endpoint.
	if len(dto.OutgoingEdges) != 1 || dto.OutgoingEdges[0].EdgeID != "e1" {
		t.Fatalf("outgoing edge should still list, got %+v", dto.OutgoingEdges)
	}
	if dto.OutgoingEdges[0].NodeID != "" || dto.OutgoingEdges[0].Loc != "" {
		t.Errorf("hidden target must render blank, got %+v", dto.OutgoingEdges[0])
	}
	if len(dto.IncomingEdges) != 1 || dto.IncomingEdges[0].EdgeID != "e2" || dto.IncomingEdges[0].NodeID != "" {
		t.Errorf("hidden source must render blank, got %+v", dto.IncomingEdges)
	}
}

func TestEdgeLsHandlesNullEndpoint(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"ResolveUrn":          resolveNodeJSON,
		"NodeEdgesAttributed": `{"data":{"node":` + nodeNullEdgeDetailJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"edge", "ls", nodeURN, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("must not panic on a null edge endpoint: %v", err)
	}
	var rows []struct {
		ID       string `json:"id"`
		OtherID  string `json:"otherNodeId"`
		OtherLoc string `json:"otherNodeLoc"`
	}
	if err := json.Unmarshal([]byte(out.String()), &rows); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	if len(rows) != 2 {
		t.Fatalf("both edges should list, got %+v", rows)
	}
	for _, r := range rows {
		if r.OtherID != "" || r.OtherLoc != "" {
			t.Errorf("hidden endpoint must render blank, got %+v", r)
		}
	}
}

// A node ref that already carries a scheme prefix passes through to
// resolveUrn verbatim — hrn: is canonical, but legacy urn: is accepted
// forever (issue #239). Only a bare ref gets the canonical hrn:node:
// prefix prepended (covered by TestNodeGet above).
func TestNodeGetPrefixPassthrough(t *testing.T) {
	for _, prefixed := range []string{
		"hrn:node:" + nodeURN,
		"urn:node:" + nodeURN,
	} {
		t.Run(prefixed, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"ResolveUrn": resolveNodeJSON,
				"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"node", "get", prefixed, "--server", gql.URL})
			if err := root.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}
			var vars struct {
				Urn string `json:"urn"`
			}
			_ = json.Unmarshal(captured["ResolveUrn"], &vars)
			if vars.Urn != prefixed {
				t.Errorf("a scheme-prefixed ref must reach resolveUrn verbatim, got %q want %q", vars.Urn, prefixed)
			}
		})
	}
}

// A single-colon `-m acme.com:kb` must normalize so the composed node URN is
// the valid double-colon `acme.com::kb::<loc>` (not the 3-colon form the strict
// grammar rejects) — #38/#138.
func TestNodeGetSingleColonMemoryNormalizes(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", "findings:flaky-ci", "-m", "acme.com:kb", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Urn string `json:"urn"`
	}
	_ = json.Unmarshal(captured["ResolveUrn"], &vars)
	if vars.Urn != "hrn:node:acme.com:kb:findings:flaky-ci" {
		t.Errorf("single-colon -m should compose the canonical URN, got %q", vars.Urn)
	}
}

func TestNodeGetRejectsBareLoc(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", "findings:flaky-ci", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "fully-qualified") {
		t.Fatalf("expected fully-qualified URN usage error, got %v", err)
	}
}

// A single-colon full ref whose loc itself carries colons has ≥4 colons but zero
// `::`, so it must still be rejected as the ambiguous form — not passed to the
// server's legacy parser (Codex #147 P2).
func TestNodeGetRejectsSingleColonMultiColonLoc(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", "acme.com:kb:services:secureid:user-reporting", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "fully-qualified") {
		t.Fatalf("single-colon multi-colon-loc ref must be rejected as ambiguous, got %v", err)
	}
}

func TestNodeGetWrongKindIsUsageError(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"ResolveUrn": `{"data":{"resolveUrn":{"id":"m1","kind":"memory","memoryId":null}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", "acme.com::kb::whatever", "--server", gql.URL})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "not a node") {
		t.Fatalf("expected wrong-kind usage error, got %v", err)
	}
}

func TestNodeGetNotFound(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"ResolveUrn": `{"data":{"resolveUrn":null}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", "acme.com::kb::nope", "--server", gql.URL})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not-found error, got %v", err)
	}
}

func TestNodeAddUsesCreateNode(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateNode": `{"data":{"createNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "add", "-m", "acme.com::kb", "--loc", "findings:flaky-ci",
		"--name", "Flaky CI", "--content", "body", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	_ = json.Unmarshal(captured["CreateNode"], &vars)
	if vars.Input["content"] != "body" {
		t.Errorf("content not sent: %v", vars.Input)
	}
	// Create-only is intrinsic to the mutation now — the retired NodeInput
	// createOnly flag must not linger on the wire.
	if _, present := vars.Input["createOnly"]; present {
		t.Errorf("createNode input must not carry createOnly, got %v", vars.Input)
	}
}

// An invalid --loc (space) is rejected client-side, before any network call —
// CreateNode must never be reached (issue #189).
func TestNodeAddRejectsInvalidLoc(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateNode": `{"data":{"createNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "add", "-m", "acme.com::kb", "--loc", "bad loc", "--name", "X", "--server", gql.URL})
	if err := root.Execute(); err == nil {
		t.Fatal("expected an error for a loc with a space")
	}
	if _, ok := captured["CreateTaskNode"]; ok {
		t.Error("CreateNode should not be called when --loc is invalid")
	}
}

func TestNodeUpdatePreservesUnsetFields(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"UpdateNode": `{"data":{"updateNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN,
		"--name", "Flaky CI (resolved)", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	_ = json.Unmarshal(captured["UpdateNode"], &vars)
	if vars.Input["name"] != "Flaky CI (resolved)" {
		t.Errorf("name not updated: %v", vars.Input)
	}
	if vars.Input["ref"] != "n1" {
		t.Errorf("update must target the resolved node id: %v", vars.Input)
	}
	// Unset optional fields must be OMITTED (server: omitted = preserve,
	// null/[] clears). `tags` is in this list deliberately: a
	// defaulted-empty --tag serialized as tags:[] clears the node's tags
	// server-side (#37). memoryId/loc are the alternate selector — XOR
	// with id — so they must stay off the wire too.
	for _, key := range []string{"content", "description", "abstract", "data", "nodeType", "tags", "memoryId", "loc"} {
		if _, present := vars.Input[key]; present {
			t.Errorf("unset field %q must be omitted from update input, got %v", key, vars.Input[key])
		}
	}
}

// hadron-cli#37 regression: a content-only update must NOT send `tags` on
// the wire. The server reads an omitted `tags` as "preserve" but an
// explicit `tags: []` as "clear" — so a defaulted-empty --tag would
// silently strip a node's tags, knocking spec nodes out of the corpus.
// The changed("tag") gate in `node update` keeps the field off the wire;
// this locks that gate (the server-side preserve contract now lives in
// hadron-server's updateNode resolver — omitted tags are preserved, #235).
func TestNodeUpdateContentOnlyOmitsTags(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNodeRaw": `{"data":{"node":` + nodeDetailJSON + `}}`,
		"UpdateNode": `{"data":{"updateNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN,
		"--content", "revised body", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	if err := json.Unmarshal(captured["UpdateNode"], &vars); err != nil {
		t.Fatalf("unmarshal UpdateNode variables: %v", err)
	}
	if vars.Input["content"] != "revised body" {
		t.Errorf("content not sent: %v", vars.Input)
	}
	if v, present := vars.Input["tags"]; present {
		t.Errorf("unset --tag must be omitted from update input, got tags=%v", v)
	}
}

func TestNodeUpdateClearsFieldWithEmptyString(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"UpdateNode": `{"data":{"updateNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN,
		"--description", "", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	_ = json.Unmarshal(captured["UpdateNode"], &vars)
	// An explicitly-passed empty string must be SENT (the server
	// normalizes it to null and clears the field), not omitted.
	if v, present := vars.Input["description"]; !present || v != "" {
		t.Errorf("explicit --description \"\" must send an empty string, got %v (present=%v)", v, present)
	}
}

// #38/#41: a paragraph abstract (backticks, newlines) is hostile to inline
// shell quoting, so --abstract-file reads it from a file.
func TestNodeUpdateAbstractFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "abstract.md")
	const abstract = "A new abstract mentioning `info` nodes.\n"
	if err := os.WriteFile(path, []byte(abstract), 0o600); err != nil {
		t.Fatal(err)
	}
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"UpdateNode": `{"data":{"updateNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN, "--abstract-file", path, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	_ = json.Unmarshal(captured["UpdateNode"], &vars)
	if vars.Input["abstract"] != abstract {
		t.Errorf("abstract should come from --abstract-file, got %v", vars.Input["abstract"])
	}
}

// Content and abstract can't both read stdin — the guard fires before any
// network round-trip.
func TestNodeUpdateRejectsDualStdin(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN, "--content", "-", "--abstract", "-", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "stdin") {
		t.Fatalf("expected a dual-stdin usage error, got %v", err)
	}
}

// #45 review: an explicit --abstract "" (clear) together with --abstract-file
// must error, not silently let the file win. The guard is on Changed(), so it
// catches the empty-value case the resolver's value check would miss — and
// fires before any network round-trip.
func TestNodeUpdateRejectsAbstractAndAbstractFile(t *testing.T) {
	for _, abstract := range []string{"", "inline text"} {
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs([]string{"node", "update", nodeURN, "--abstract", abstract, "--abstract-file", "/tmp/x.md", "--server", "http://127.0.0.1:1"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("--abstract %q + --abstract-file should be a mutual-exclusion error, got %v", abstract, err)
		}
	}
}

// #69 item 4: --data forwards a parsed JSON object on the create input.
func TestNodeAddSendsData(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateNode": `{"data":{"createNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "add", "-m", "acme.com::kb", "--loc", "palette:brand",
		"--name", "Brand palette", "--data", `{"primary":"#0a0"}`, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	_ = json.Unmarshal(captured["CreateNode"], &vars)
	data, ok := vars.Input["data"].(map[string]any)
	if !ok || data["primary"] != "#0a0" {
		t.Errorf("--data must forward a parsed JSON object, got %v", vars.Input["data"])
	}
}

// --data-file reads the JSON from a file (structured data dodges shell quoting).
func TestNodeUpdateDataFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.json")
	if err := os.WriteFile(path, []byte("{\n  \"swatches\": 3\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"UpdateNode": `{"data":{"updateNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN, "--data-file", path, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	_ = json.Unmarshal(captured["UpdateNode"], &vars)
	data, ok := vars.Input["data"].(map[string]any)
	if !ok || data["swatches"] != float64(3) {
		t.Errorf("--data-file must forward parsed JSON, got %v", vars.Input["data"])
	}
}

// Invalid JSON is rejected before any mutation (exit 2). `node add` reaches
// resolveData without a network round-trip, so no server is needed.
func TestNodeAddRejectsInvalidData(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "add", "-m", "acme.com::kb", "--loc", "x", "--name", "X",
		"--data", "{not json}", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "valid JSON") {
		t.Fatalf("expected invalid-JSON usage error, got %v", err)
	}
}

func TestNodeAddRejectsDataAndDataFile(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "add", "-m", "acme.com::kb", "--loc", "x", "--name", "X",
		"--data", "{}", "--data-file", "/tmp/x.json", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("expected mutual-exclusion error, got %v", err)
	}
}

// #92: --data-merge calls the updateNodeData mutation (a shallow merge),
// forwarding the resolved node id and the JSON patch — NOT an upsert.
func TestNodeUpdateDataMerge(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn":     resolveNodeJSON,
		"UpdateNodeData": `{"data":{"updateNodeData":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN,
		"--data-merge", `{"status":"closed"}`, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if _, updated := captured["UpdateNode"]; updated {
		t.Errorf("a merge-only update must not call UpdateNode")
	}
	// A merge-only update needs just the id, so it resolves the ref without
	// the extra GetNodeById round-trip (captureGraphQL flags unexpected ops).
	if _, fetched := captured["GetNode"]; fetched {
		t.Errorf("a merge-only update must not call GetNodeById")
	}
	var vars struct {
		NodeRef string         `json:"nodeRef"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(captured["UpdateNodeData"], &vars); err != nil {
		t.Fatalf("unmarshal UpdateNodeData variables: %v", err)
	}
	if vars.NodeRef != "n1" {
		t.Errorf("nodeRef must be the resolved id, got %q", vars.NodeRef)
	}
	if vars.Data["status"] != "closed" {
		t.Errorf("--data-merge must forward the parsed patch, got %v", vars.Data)
	}
}

// --data-merge-file reads the JSON patch from a file ("-" reads stdin).
func TestNodeUpdateDataMergeFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "patch.json")
	if err := os.WriteFile(path, []byte("{\n  \"swatches\": 3\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn":     resolveNodeJSON,
		"GetNode":        `{"data":{"node":` + nodeDetailJSON + `}}`,
		"UpdateNodeData": `{"data":{"updateNodeData":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN, "--data-merge-file", path, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(captured["UpdateNodeData"], &vars)
	if vars.Data["swatches"] != float64(3) {
		t.Errorf("--data-merge-file must forward parsed JSON, got %v", vars.Data)
	}
}

// #89: node get surfaces isRunnable in the text view and --json.
func TestNodeGetSurfacesRunnable(t *testing.T) {
	const detailRunnable = `{"id":"n1","memoryId":"mem1","loc":"tasks:brief","name":"Brief",
		"description":null,"abstract":null,"nodeType":"task","tags":[],
		"content":null,"data":null,"seq":null,"isRunnable":true,
		"createdAt":"2026-06-10T00:00:00Z","updatedAt":"2026-06-11T00:00:00Z",
		"outgoingEdges":[],"incomingEdges":[]}`
	for _, jsonMode := range []bool{false, true} {
		gql, _ := captureGraphQL(t, map[string]string{
			"ResolveUrn": resolveNodeJSON,
			"GetNode":    `{"data":{"node":` + detailRunnable + `}}`,
		})
		f, out := testFactory(t)
		root := NewRootCmd(f)
		args := []string{"node", "get", nodeURN, "--server", gql.URL}
		if jsonMode {
			args = append(args, "--json")
		}
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("execute (json=%v): %v", jsonMode, err)
		}
		if jsonMode {
			var got struct {
				IsRunnable bool `json:"isRunnable"`
			}
			if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
				t.Fatalf("unmarshal node get --json: %v", err)
			}
			if !got.IsRunnable {
				t.Errorf("--json must surface isRunnable:true, got %s", out.String())
			}
		} else if !strings.Contains(out.String(), "runnable: true") {
			t.Errorf("text view must surface runnable, got %s", out.String())
		}
	}
}

// #89: node list --json surfaces isRunnable per node.
func TestNodeLsSurfacesRunnable(t *testing.T) {
	const runnableJSON = `{"id":"n2","memoryId":"mem1","loc":"tasks:brief","name":"Brief",
		"nodeType":"task","tags":[],"seq":null,"isRunnable":true,"updatedAt":"2026-06-11T00:00:00Z"}`
	gql, _ := captureGraphQL(t, map[string]string{
		"FindNodes": `{"data":{"nodes":[` + runnableJSON + `]}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "ls", "--memory", "acme.com::kb", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var got []struct {
		IsRunnable bool `json:"isRunnable"`
	}
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatalf("unmarshal node ls --json: %v", err)
	}
	if len(got) != 1 || !got[0].IsRunnable {
		t.Errorf("node ls --json must surface isRunnable, got %s", out.String())
	}
}

// #265: node ls --where / --object-type / --sort-property (parity with the
// server #719 structured predicate + #725 objectType facet + #739 property-path
// sort). Asserts the predicate reaches filter.where verbatim, objectType lands
// on the filter, sortProperty is a top-level arg, and — the load-bearing part —
// unset leaf operators are OMITTED from the wire, never sent as null (the server
// counts any operator key that is not undefined, so a null would trip its
// "exactly one operator" check).
func TestNodeLsWherePredicate(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"FindNodes": `{"data":{"nodes":[` + nodeJSON + `]}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{
		"node", "ls", "-m", "acme.com::kb",
		"--object-type", "insight",
		"--where", `{"and":[{"path":["source"],"eq":"substack"},{"path":["capturedAt"],"as":"datetime","gte":"2026-07-01"}]}`,
		"--sort-property", `{"path":["rank"],"as":"number","direction":"desc"}`,
		"--server", gql.URL,
	})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	// The raw wire body must not carry any explicit null operator/branch key —
	// that's the omit-vs-null contract the server's leaf validation depends on.
	raw := string(captured["FindNodes"])
	for _, banned := range []string{`"ne":null`, `"lt":null`, `"gt":null`, `"exists":null`, `"not":null`, `"or":null`, `"contains":null`, `"field":null`} {
		if strings.Contains(raw, banned) {
			t.Fatalf("unset field leaked as null (%s) — omitempty broken:\n%s", banned, raw)
		}
	}

	var vars struct {
		Filter struct {
			ObjectType *string        `json:"objectType"`
			Where      map[string]any `json:"where"`
		} `json:"filter"`
		SortProperty map[string]any `json:"sortProperty"`
	}
	if err := json.Unmarshal(captured["FindNodes"], &vars); err != nil {
		t.Fatalf("unmarshal vars: %v", err)
	}
	if vars.Filter.ObjectType == nil || *vars.Filter.ObjectType != "insight" {
		t.Errorf("--object-type should map to filter.objectType, got %v", vars.Filter.ObjectType)
	}
	and, ok := vars.Filter.Where["and"].([]any)
	if !ok || len(and) != 2 {
		t.Fatalf("filter.where.and should carry 2 leaves, got %v", vars.Filter.Where)
	}
	leaf0, _ := and[0].(map[string]any)
	if leaf0["eq"] != "substack" {
		t.Errorf("first leaf eq should be substack, got %v", leaf0)
	}
	if _, present := leaf0["ne"]; present {
		t.Errorf("unset operators must be omitted from the leaf, got %v", leaf0)
	}
	leaf1, _ := and[1].(map[string]any)
	if leaf1["as"] != "datetime" || leaf1["gte"] != "2026-07-01" {
		t.Errorf("second leaf should carry as+gte, got %v", leaf1)
	}
	if vars.SortProperty["as"] != "number" || vars.SortProperty["direction"] != "desc" {
		t.Errorf("sortProperty should reach the wire, got %v", vars.SortProperty)
	}
	// path is [String!]! (required) so it is never omitempty.
	if p, _ := vars.SortProperty["path"].([]any); len(p) != 1 || p[0] != "rank" {
		t.Errorf("sortProperty.path should be [rank], got %v", vars.SortProperty["path"])
	}
}

// A malformed --where / --sort-property JSON is a client-side usage error
// (exit 2) — it never reaches the server.
func TestNodeLsWhereMalformedIsUsageError(t *testing.T) {
	for _, arg := range [][]string{
		{"--where", `{"path":["x"],`},
		{"--where", `{"path":["x"],"nope":1}`}, // unknown field
		{"--sort-property", `not json`},
	} {
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(append([]string{"node", "ls", "-m", "acme.com::kb"}, arg...))
		err := root.Execute()
		if err == nil || exitCodeFor(err) != exitcode.Usage {
			t.Errorf("%v should be a usage error, got %v", arg, err)
		}
	}
}

// #89 follow-up: `node ls --runnable[=false]` filters server-side via
// findNodes filter.isRunnable. Omitting the flag must NOT reach the wire
// (server reads absent as "any runnable status"), so a default-false bool
// doesn't silently hide most nodes.
func TestNodeLsRunnableFilter(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want any // nil = must be omitted from the wire
	}{
		{"omitted", nil, nil},
		{"true", []string{"--runnable"}, true},
		{"explicit-true", []string{"--runnable=true"}, true},
		{"false", []string{"--runnable=false"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"FindNodes": `{"data":{"nodes":[` + nodeJSON + `]}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append([]string{"node", "ls", "-m", "acme.com:kb", "--server", gql.URL}, tc.args...))
			if err := root.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}
			var vars struct {
				Filter map[string]any `json:"filter"`
			}
			_ = json.Unmarshal(captured["FindNodes"], &vars)
			got, present := vars.Filter["isRunnable"]
			if tc.want == nil {
				if present {
					t.Errorf("omitted --runnable must not send filter.isRunnable, got %v", got)
				}
				return
			}
			if !present || got != tc.want {
				t.Errorf("filter.isRunnable = %v (present=%v), want %v", got, present, tc.want)
			}
		})
	}
}

// #89: --runnable is a tri-state — set true, set false, or (omitted) preserve.
// When omitted, isRunnable must NOT reach the wire (server reads absent as
// "preserve"); when passed, the chosen value is sent.
func TestNodeUpdateRunnable(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want any // nil = field must be absent
	}{
		{"omitted preserves", []string{"--name", "X"}, nil},
		{"set true", []string{"--runnable"}, true},
		{"set false", []string{"--runnable=false"}, false},
	}
	// Which door each case takes, because the gate reads the RESULTING state
	// (#1201): only the case that ends up runnable needs the task door.
	doorFor := map[string]string{
		"omitted preserves": "UpdateNode",
		"set true":          "UpdateTaskNode",
		"set false":         "UpdateNode",
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"ResolveUrn":     resolveNodeJSON,
				"GetNode":        `{"data":{"node":` + nodeDetailJSON + `}}`,
				"UpdateNode":     `{"data":{"updateNode":` + nodeJSON + `}}`,
				"UpdateTaskNode": `{"data":{"updateTaskNode":` + nodeJSON + `}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append([]string{"node", "update", nodeURN, "--server", gql.URL}, tc.args...))
			if err := root.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}
			var vars struct {
				Input map[string]any `json:"input"`
			}
			door := doorFor[tc.name]
			if _, ok := captured[door]; !ok {
				t.Fatalf("expected the write to go through %s", door)
			}
			_ = json.Unmarshal(captured[door], &vars)
			got, present := vars.Input["isRunnable"]
			if tc.want == nil {
				if present {
					t.Errorf("omitted --runnable must not send isRunnable, got %v", got)
				}
				return
			}
			if got != tc.want {
				t.Errorf("isRunnable = %v (present=%v), want %v", got, present, tc.want)
			}
		})
	}
}

// #89: node create --runnable forwards isRunnable on the create input.
func TestNodeAddRunnable(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateTaskNode": `{"data":{"createTaskNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "add", "-m", "acme.com::kb", "--loc", "tasks:brief",
		"--name", "Brief", "--type", "task", "--runnable", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	_ = json.Unmarshal(captured["CreateTaskNode"], &vars)
	if vars.Input["isRunnable"] != true {
		t.Errorf("--runnable must forward isRunnable:true, got %v", vars.Input["isRunnable"])
	}
}

// #88: --reason rides on the update and is recorded in version history.
func TestNodeUpdateForwardsReason(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"UpdateNode": `{"data":{"updateNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN, "--type", "task",
		"--reason", "restore task type", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	_ = json.Unmarshal(captured["UpdateNode"], &vars)
	if vars.Input["reason"] != "restore task type" {
		t.Errorf("--reason must forward to update input.reason, got %v", vars.Input["reason"])
	}
}

// #88: --reason also rides on the data-merge mutation (updateNodeData).
func TestNodeUpdateDataMergeForwardsReason(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn":     resolveNodeJSON,
		"UpdateNodeData": `{"data":{"updateNodeData":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN,
		"--data-merge", `{"a":1}`, "--reason", "tweak", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(captured["UpdateNodeData"], &vars)
	if vars.Reason != "tweak" {
		t.Errorf("--reason must forward to updateNodeData reason, got %q", vars.Reason)
	}
}

// #88: an omitted — or blank/whitespace-only — --reason must not reach the
// wire, else it would override the server's caller-identity editedBy fallback
// with an empty rationale.
func TestNodeUpdateOmitsReasonWhenUnset(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"omitted", []string{"node", "update", nodeURN, "--type", "task"}},
		{"empty", []string{"node", "update", nodeURN, "--type", "task", "--reason", ""}},
		{"whitespace", []string{"node", "update", nodeURN, "--type", "task", "--reason", "   "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"ResolveUrn": resolveNodeJSON,
				"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
				"UpdateNode": `{"data":{"updateNode":` + nodeJSON + `}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(tc.args, "--server", gql.URL))
			if err := root.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}
			var vars struct {
				Input map[string]any `json:"input"`
			}
			_ = json.Unmarshal(captured["UpdateNode"], &vars)
			if v, present := vars.Input["reason"]; present {
				t.Errorf("a blank --reason must be left off the wire, got %v", v)
			}
		})
	}
}

// Replace and merge are different mutations; passing both is a usage error
// that fires before any network round-trip.
func TestNodeUpdateRejectsDataAndDataMerge(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN,
		"--data", "{}", "--data-merge", "{}", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("--data + --data-merge should be a mutual-exclusion error, got %v", err)
	}
}

// --data-merge and --data-merge-file are mutually exclusive. The guard is on
// Changed(), so an explicit --data-merge "" (which the value check would miss)
// still errors instead of letting the file silently win — and fires before any
// network round-trip.
func TestNodeUpdateRejectsDataMergeAndDataMergeFile(t *testing.T) {
	for _, patch := range []string{"", `{"a":1}`} {
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs([]string{"node", "update", nodeURN,
			"--data-merge", patch, "--data-merge-file", "/tmp/x.json", "--server", "http://127.0.0.1:1"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("--data-merge %q + --data-merge-file should be a mutual-exclusion error, got %v", patch, err)
		}
	}
}

// An invalid --data-merge patch is rejected before the mutation. resolveMergeData
// runs after the node fetch, so the resolve/fetch responses must be stubbed.
func TestNodeUpdateRejectsInvalidDataMerge(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN, "--data-merge", "{not json}", "--server", gql.URL})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "valid JSON") {
		t.Fatalf("expected invalid-JSON usage error, got %v", err)
	}
}

// #69 item 5: node get surfaces `data` in both the text view and --json.
func TestNodeGetSurfacesData(t *testing.T) {
	const detailWithData = `{"id":"n1","memoryId":"mem1","loc":"palette:brand","name":"Brand",
		"description":null,"abstract":null,"nodeType":"data","tags":[],
		"content":null,"data":{"primary":"#0a0"},"seq":null,
		"createdAt":"2026-06-10T00:00:00Z","updatedAt":"2026-06-11T00:00:00Z",
		"outgoingEdges":[],"incomingEdges":[]}`
	for _, jsonMode := range []bool{false, true} {
		gql, _ := captureGraphQL(t, map[string]string{
			"ResolveUrn": resolveNodeJSON,
			"GetNode":    `{"data":{"node":` + detailWithData + `}}`,
		})
		f, out := testFactory(t)
		root := NewRootCmd(f)
		args := []string{"node", "get", "acme.com::kb::palette:brand", "--server", gql.URL}
		if jsonMode {
			args = append(args, "--json")
		}
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("execute (json=%v): %v", jsonMode, err)
		}
		if !strings.Contains(out.String(), "#0a0") {
			t.Errorf("data not surfaced (json=%v): %s", jsonMode, out.String())
		}
		if !jsonMode && !strings.Contains(out.String(), "data:") {
			t.Errorf("text view missing the data line: %s", out.String())
		}
	}
}

func TestNodeRmRequiresYesNonInteractive(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "rm", nodeURN, "--server", gql.URL})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected --yes refusal, got %v", err)
	}
}

// ConfirmDeletion's prompt branch, reached for the first time (#525).
//
// ConfirmDeletion refuses a non-interactive caller before composing the prompt, so the prompt's
// sentence, "This cannot be undone." above all, is readable only through this seam.
//
// This is also the reach check for the seam: `worker release` is Confirm, this
// is ConfirmDeletion, and the same seam drives both — so the other 40-odd
// destructive call sites are now testable by construction rather than by
// someone repeating this work per command.
func TestNodeRmPromptSaysItCannotBeUndoneAndDeclineChangesNothing(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"DeleteNode": `{"data":{"deleteNode":true}}`,
	})
	f, _, errOut := testFactoryTTY(t, "n\n")
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "rm", nodeURN, "--recursive", "--hard", "--server", gql.URL})

	err := root.Execute()
	if code := exitCodeFor(err); code != exitcode.Cancelled {
		t.Errorf("declining must exit Cancelled, got %d (err: %v)", code, err)
	}
	if _, called := captured["DeleteNode"]; called {
		t.Error("the delete ran after the confirmation was declined")
	}
	prompt := errOut.String()
	if !strings.Contains(prompt, "This cannot be undone.") {
		t.Errorf("a deletion prompt must say it is irreversible: %q", prompt)
	}
	// The target and its blast radius are named here, and only here.
	if !strings.Contains(prompt, "subtree") || !strings.Contains(prompt, "HARD") {
		t.Errorf("the prompt must name the subtree and HARD blast radius: %q", prompt)
	}
	if !strings.Contains(prompt, "Aborted.") {
		t.Errorf("declining must say so rather than exiting silently: %q", prompt)
	}
}

// The non-interactive refusal names neither the target nor its blast radius (cli#3114, #2898
// policy): nothing was asked. The prompt that names both is pinned by the test above.
func TestNodeRmNonInteractiveRefusalDoesNotShowTheTarget3114(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "rm", nodeURN, "--recursive", "--hard", "--server", gql.URL})
	err := root.Execute()
	if exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("expected the non-interactive --yes refusal (exit 2), got %v", err)
	}
	if _, called := captured["DeleteNode"]; called {
		t.Error("the refusal must send no delete")
	}
	msg := err.Error()
	if !strings.Contains(msg, "--yes") || !strings.Contains(msg, "not shown") || strings.Contains(msg, nodeURN) {
		t.Errorf("say --yes and that the target is not shown, got %q", msg)
	}
}

func TestNodeRmWithYes(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"DeleteNode": `{"data":{"deleteNode":true}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "rm", nodeURN, "--yes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["DeleteNode"], &vars)
	// #542: deleteNode takes a single nodeRef — the resolved node's PK.
	if vars["nodeRef"] != "n1" {
		t.Errorf("delete arg must be the fetched node's id: %+v", vars)
	}
	// A default (soft) delete must not send hard at all — an explicit hard:null
	// or hard:false would be wrong wire shape for "soft".
	if v, present := vars["hard"]; present {
		t.Errorf("soft delete must omit hard, got %v", v)
	}
}

func TestNodeRmHard(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"DeleteNode": `{"data":{"deleteNode":true}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "rm", nodeURN, "--hard", "--yes", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["DeleteNode"], &vars)
	if vars["hard"] != true {
		t.Errorf("--hard must send hard:true, got %v", vars["hard"])
	}
	// The --json status distinguishes a hard delete from a soft one.
	if !strings.Contains(out.String(), "hard-deleted") {
		t.Errorf("--json status should be hard-deleted, got %s", out.String())
	}
}

// #239: --recursive sends recursive:true (deleting the whole subtree); an
// omitted --recursive must NOT reach the wire (server default = refuse on
// descendants), mirroring the hard tri-state.
func TestNodeRmRecursive(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"DeleteNode": `{"data":{"deleteNode":true}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "rm", nodeURN, "--recursive", "--yes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	if err := json.Unmarshal(captured["DeleteNode"], &vars); err != nil {
		t.Fatalf("unmarshal DeleteNode vars: %v", err)
	}
	if vars["recursive"] != true {
		t.Errorf("--recursive must send recursive:true, got %v", vars["recursive"])
	}
	if v, present := vars["hard"]; present {
		t.Errorf("a soft recursive delete must omit hard, got %v", v)
	}
	if !strings.Contains(out.String(), "and its subtree") {
		t.Errorf("output should note the subtree, got %s", out.String())
	}
}

// #271 review: --json must carry recursive as a real boolean (true), not the
// string "true".
func TestNodeRmRecursiveJSONIsBoolean(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"DeleteNode": `{"data":{"deleteNode":true}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "rm", nodeURN, "--recursive", "--yes", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var dto struct {
		Recursive any `json:"recursive"`
	}
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out.String())
	}
	if dto.Recursive != true {
		t.Errorf("--json recursive must be boolean true, got %T %v", dto.Recursive, dto.Recursive)
	}
}

func TestNodeRmOmitsRecursiveWhenUnset(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"DeleteNode": `{"data":{"deleteNode":true}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "rm", nodeURN, "--yes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	if err := json.Unmarshal(captured["DeleteNode"], &vars); err != nil {
		t.Fatalf("unmarshal DeleteNode vars: %v", err)
	}
	if v, present := vars["recursive"]; present {
		t.Errorf("omitted --recursive must not reach the wire, got %v", v)
	}
}

// #239: a non-recursive delete of a node with descendants refuses with
// NODE_HAS_DESCENDANTS; the CLI surfaces the count + loc + the --recursive flag
// (not the raw "pass recursive: true" GraphQL wording), as a usage error.
func TestNodeRmDescendantsRefusalIsActionable(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"DeleteNode": `{"errors":[{"message":"Node \"n1\" has 3 descendant(s). Pass recursive: true to delete the whole subtree.","extensions":{"code":"NODE_HAS_DESCENDANTS","count":3,"ref":"n1"}}]}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "rm", nodeURN, "--yes", "--server", gql.URL})
	err := root.Execute()
	if err == nil {
		t.Fatal("expected the descendants refusal")
	}
	if exitCodeFor(err) != exitcode.Usage {
		t.Errorf("NODE_HAS_DESCENDANTS should be a usage error, got exit %d", exitCodeFor(err))
	}
	msg := err.Error()
	if !strings.Contains(msg, "3 descendant") || !strings.Contains(msg, "--recursive") {
		t.Errorf("message should name the count and --recursive, got %q", msg)
	}
	// The loc equals the ref typed, so it is not shown (cli#3114).
	if strings.Contains(msg, "findings:flaky-ci") || !strings.Contains(msg, "not shown") {
		t.Errorf("message should not show the loc, got %q", msg)
	}
	// Must not leak the GraphQL-flavored "recursive: true" wording.
	if strings.Contains(msg, "recursive: true") {
		t.Errorf("message should not echo the raw 'recursive: true' wording, got %q", msg)
	}
}

// A --hard delete refused for descendants suggests preserving the hard intent.
func TestNodeRmDescendantsRefusalKeepsHard(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"DeleteNode": `{"errors":[{"message":"has descendants","extensions":{"code":"NODE_HAS_DESCENDANTS","count":2}}]}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "rm", nodeURN, "--hard", "--yes", "--server", gql.URL})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--recursive --hard") {
		t.Errorf("a --hard refusal should suggest --recursive --hard, got %v", err)
	}
}

// Default (render) mode: resolve the ref to a nodeRef, omit appRef, and print
// the compiled prompt the server returns.
func TestTaskRunRendersPrompt(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"RunTask":    `{"data":{"runTask":"compiled prompt"}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"task", "run", nodeURN, "--arg", "chat_slug=demo", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["RunTask"], &vars)
	if vars["nodeRef"] != "n1" {
		t.Errorf("URN must resolve to a node ref passed as nodeRef, got %v", vars["nodeRef"])
	}
	if v, present := vars["appRef"]; present {
		t.Errorf("render mode must omit appRef, got %v", v)
	}
	if a, _ := vars["args"].(map[string]any); a["chat_slug"] != "demo" {
		t.Errorf("--arg should build the args object, got %v", vars["args"])
	}
	if !strings.Contains(out.String(), "compiled prompt") {
		t.Errorf("rendered prompt should be printed, got %s", out.String())
	}
}

// --app switches to execute mode: send appRef and treat the returned string as
// a run id (printed, and surfaced as runId/mode in --json).
func TestTaskRunExecuteMode(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"RunTask":    `{"data":{"runTask":"run_abc"}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"task", "run", nodeURN, "--app", "acme.com:ops", "--as-self", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["RunTask"], &vars)
	if vars["appRef"] != "hrn:app:acme.com:ops" {
		t.Errorf("--app should map to appRef, got %v", vars["appRef"])
	}
	if vars["runAsSelf"] != true {
		t.Errorf("--as-self should send runAsSelf:true, got %v", vars["runAsSelf"])
	}
	var dto struct {
		Mode  string `json:"mode"`
		RunID string `json:"runId"`
	}
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatalf("--json not valid: %v\n%s", err, out.String())
	}
	if dto.Mode != "execute" || dto.RunID != "run_abc" {
		t.Errorf("execute mode should report runId, got %+v", dto)
	}
}

// --as-self is meaningless without --app and must be rejected, not silently
// dropped.
func TestTaskRunAsSelfRequiresApp(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"task", "run", nodeURN, "--as-self", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--as-self requires --app") {
		t.Fatalf("expected --as-self/--app usage error, got %v", err)
	}
}

func TestEdgeAddOmitsUnsetOptionals(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"CreateEdge": `{"data":{"createEdge":` + edgeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"edge", "add", "--from", nodeURN, "--to", nodeURN,
		"--name", "routes-to", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateEdge"], &vars)
	if vars["name"] != "routes-to" {
		t.Errorf("name not sent: %v", vars)
	}
	// Unset optionals must be OMITTED, not sent as explicit nulls — the
	// server rejects priority: null (hadron-server#263).
	for _, key := range []string{"priority", "condition", "data"} {
		if v, present := vars[key]; present {
			t.Errorf("unset %q must be omitted from createEdge variables, got %v", key, v)
		}
	}
}

// #69 item 3: `node get <loc> -m <memory>` resolves the same URN the
// fully-qualified form does (cf. TestNodeGet).
func TestNodeGetMemoryFlag(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", "findings:flaky-ci", "-m", "acme.com::kb", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Urn string `json:"urn"`
	}
	_ = json.Unmarshal(captured["ResolveUrn"], &vars)
	if vars.Urn != "hrn:node:acme.com:kb:findings:flaky-ci" {
		t.Errorf("-m <memory> + bare loc should resolve the full URN, got %q", vars.Urn)
	}
}

// A loc can itself contain colons; with -m the whole positional is the bare
// loc and the memory is prepended verbatim. (A heuristic that skipped the join
// for refs with ">=2 colons" would misparse this as a full URN and drop -m.)
func TestNodeGetMemoryFlagMultiColonLoc(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", "cor:acl:010:01", "-m", "hadronmemory.com::specs", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Urn string `json:"urn"`
	}
	_ = json.Unmarshal(captured["ResolveUrn"], &vars)
	if vars.Urn != "hrn:node:hadronmemory.com:specs:cor:acl:010:01" {
		t.Errorf("a multi-colon loc with -m must join verbatim, got %q", vars.Urn)
	}
}

// A COMPOUND app-mem memory (<org>::<agent>:app-mem:<slug>) can't be expressed
// as a fixed-arity grammar-v2 flat node URN, so -m + a bare loc must fall back
// to the legacy <memory>::<loc> join the server still resolves — not error out
// locally. (Regression guard: PR #266 review.)
func TestNodeGetCompoundMemoryFlag(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", "findings:x", "-m", "acme.com::coach:agent:app-mem:runbook", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Urn string `json:"urn"`
	}
	_ = json.Unmarshal(captured["ResolveUrn"], &vars)
	if vars.Urn != "hrn:node:acme.com::coach:agent:app-mem:runbook::findings:x" {
		t.Errorf("compound -m should join into the legacy v1 node URN, got %q", vars.Urn)
	}
}

// edge add -m resolves both endpoints as bare locs in that one memory.
func TestEdgeAddMemoryFlag(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"CreateEdge": `{"data":{"createEdge":` + edgeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"edge", "add", "-m", "acme.com::kb",
		"--from", "findings:flaky-ci", "--to", "start-here", "--name", "routes-to", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	// The capture keeps the last ResolveUrn — the --to endpoint, joined onto -m.
	var vars struct {
		Urn string `json:"urn"`
	}
	_ = json.Unmarshal(captured["ResolveUrn"], &vars)
	if vars.Urn != "hrn:node:acme.com:kb:start-here" {
		t.Errorf("edge add -m should resolve --to as a bare loc in the memory, got %q", vars.Urn)
	}
}

func TestEdgeUpdateLabelOnlyPreservesCondition(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"UpdateEdge": `{"data":{"updateEdge":` + edgeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"edge", "update", "e1", "--name", "complements", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["UpdateEdge"], &vars)
	if vars["edgeId"] != "e1" || vars["name"] != "complements" {
		t.Errorf("unexpected update vars: %v", vars)
	}
	// An explicit null clears condition/data server-side, so a
	// label-only update must omit them entirely.
	for _, key := range []string{"priority", "condition", "data"} {
		if v, present := vars[key]; present {
			t.Errorf("unset %q must be omitted from updateEdge variables, got %v", key, v)
		}
	}
}

func TestEdgeUpdateExplicitNullClearsCondition(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"UpdateEdge": `{"data":{"updateEdge":` + edgeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"edge", "update", "e1", "--condition", "null", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["UpdateEdge"], &vars)
	// --condition null is the explicit clear: it must be SENT as a
	// JSON null, not dropped by omitempty.
	if v, present := vars["condition"]; !present || v != nil {
		t.Errorf("explicit --condition null must send null, got %v (present=%v)", v, present)
	}
}

const memoryJSON = `{"id":"m1","urn":"acme.com::kb","name":"KB","shortDescription":null,
	"class":"knowledge","visibility":"ORGANIZATION","organizationId":"o1",
	"isEncrypted":false,"maxRevCount":10,"updatedAt":"2026-06-11T00:00:00Z"}`

func TestMemorySetCreate(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemory": `{"data":{"createMemory":` + memoryJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	// No --class: the server assigns the default, which the create output must
	// surface — the actual #108 friction scenario.
	root.SetArgs([]string{"memory", "set", "--org", "acme.com", "--name", "KB", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateMemory"], &vars)
	if vars["orgRef"] != "acme.com" || vars["name"] != "KB" {
		t.Errorf("unexpected create vars: %v", vars)
	}
	// The create output surfaces the server-assigned class + visibility (#108).
	if s := out.String(); !strings.Contains(s, "class: knowledge") || !strings.Contains(s, "visibility: ORGANIZATION") {
		t.Errorf("create output must echo effective class/visibility, got:\n%s", s)
	}
}

func TestMemorySetCreateInApp(t *testing.T) {
	appMemoryJSON := `{"id":"m2","urn":"acme.com::coach:agent:app-mem:runbook","name":"Runbook","shortDescription":"Shared ops",
		"class":"app","visibility":null,"organizationId":"o1",
		"isEncrypted":false,"maxRevCount":25,"updatedAt":"2026-07-14T00:00:00Z"}`
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemoryInApp": `{"data":{"createMemoryInApp":` + appMemoryJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--app", "acme.com::coach", "--agent", "acme.com::agent",
		"--class", "app", "--name", "Runbook", "--short", "Shared ops", "--tag", "ops",
		"--max-rev-count", "25", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	var vars map[string]any
	_ = json.Unmarshal(captured["CreateMemoryInApp"], &vars)
	for key, want := range map[string]any{
		"appRef": "hrn:app:acme.com:coach", "agentRef": "acme.com::agent",
		"memoryClass": "app", "name": "Runbook", "shortDescription": "Shared ops",
		"maxRevCount": float64(25),
	} {
		if vars[key] != want {
			t.Errorf("%s = %v, want %v (all vars: %v)", key, vars[key], want, vars)
		}
	}
	if _, present := vars["orgRef"]; present {
		t.Errorf("App-scoped create must not send orgRef: %v", vars)
	}
	if _, present := vars["visibility"]; present {
		t.Errorf("App-scoped create must not send visibility: %v", vars)
	}
	if _, present := vars["description"]; present {
		t.Errorf("unset optional description must be omitted, not sent as null: %v", vars)
	}
	tags, _ := vars["tags"].([]any)
	if len(tags) != 1 || tags[0] != "ops" {
		t.Errorf("unexpected tags: %v", vars["tags"])
	}

	var dto map[string]any
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out.String())
	}
	if dto["urn"] != "acme.com::coach:agent:app-mem:runbook" || dto["class"] != "app" {
		t.Errorf("unexpected stable memory DTO: %v", dto)
	}
}

func TestMemorySetCreateInAppValidatesFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"agent without app", []string{"--agent", "agent1", "--class", "app", "--name", "Runbook"}, "--app and --agent"},
		{"class required", []string{"--app", "capp100000000000000000000", "--agent", "agent1", "--name", "Runbook"}, "requires --class"},
		{"supported class", []string{"--app", "capp100000000000000000000", "--agent", "agent1", "--class", "knowledge", "--name", "KB"}, "requires --class app, personal, or private"},
		{"org rejected", []string{"--app", "capp100000000000000000000", "--agent", "agent1", "--class", "app", "--name", "Runbook", "--org", "acme.com"}, "--org cannot be used"},
		{"visibility rejected", []string{"--app", "capp100000000000000000000", "--agent", "agent1", "--class", "app", "--name", "Runbook", "--visibility", "ORGANIZATION"}, "--visibility cannot be used"},
		{"slug rejected", []string{"--app", "capp100000000000000000000", "--agent", "agent1", "--class", "app", "--name", "Runbook", "--slug", "runbook"}, "--slug cannot be used"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			args := append([]string{"memory", "set"}, tt.args...)
			args = append(args, "--server", "http://127.0.0.1:1")
			root.SetArgs(args)
			err := root.Execute()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %q error, got %v", tt.want, err)
			}
		})
	}
}

// cli#1176: --app without --agent creates a free-standing app memory through
// createAppMemory (hadron-server#2661, cor:acl:010:01).
func TestMemorySetCreateAppMemory(t *testing.T) {
	appMemoryJSON := `{"id":"m3","urn":"hrn:mem:acme.com:runbook","name":"Runbook","shortDescription":"Shared ops",
		"class":"app","visibility":null,"organizationId":"o1",
		"isEncrypted":false,"maxRevCount":25,"updatedAt":"2026-10-29T00:00:00Z"}`
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateAppMemory": `{"data":{"createAppMemory":` + appMemoryJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--app", "acme.com::coach", "--class", "app", "--name", "Runbook",
		"--short", "Shared ops", "--tag", "ops", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if _, called := captured["CreateMemoryInApp"]; called {
		t.Fatal("no --agent must not use createMemoryInApp")
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateAppMemory"], &vars)
	for key, want := range map[string]any{"appRef": "hrn:app:acme.com:coach", "name": "Runbook", "shortDescription": "Shared ops"} {
		if vars[key] != want {
			t.Errorf("%s = %v, want %v (all vars: %v)", key, vars[key], want, vars)
		}
	}
	for _, absent := range []string{"description", "agentRef", "memoryClass", "maxRevCount", "visibility", "orgId", "orgRef"} {
		if _, present := vars[absent]; present {
			t.Errorf("%s must be omitted on the createAppMemory route: %v", absent, vars)
		}
	}
	tags, _ := vars["tags"].([]any)
	if len(tags) != 1 || tags[0] != "ops" {
		t.Errorf("unexpected tags: %v", vars["tags"])
	}
	var dto map[string]any
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out.String())
	}
	if dto["urn"] != "hrn:mem:acme.com:runbook" || dto["class"] != "app" {
		t.Errorf("unexpected stable memory DTO: %v", dto)
	}
}

// Optional inputs: a supplied description is sent, and an omitted --tag is
// omitted from the request (preserve semantics), never sent as null or [].
func TestMemorySetCreateAppMemoryOptionalInputs(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateAppMemory": `{"data":{"createAppMemory":{"id":"m3","urn":"hrn:mem:acme.com:runbook","name":"Runbook","shortDescription":null,
			"class":"app","visibility":null,"organizationId":"o1","isEncrypted":false,"maxRevCount":25,"updatedAt":"2026-10-29T00:00:00Z"}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--app", "acme.com::coach", "--class", "app", "--name", "Runbook",
		"--description", "Long text", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateAppMemory"], &vars)
	if vars["description"] != "Long text" {
		t.Errorf("description not sent: %v", vars)
	}
	for _, absent := range []string{"tags", "shortDescription"} {
		if _, present := vars[absent]; present {
			t.Errorf("%s must be omitted when its flag is unset: %v", absent, vars)
		}
	}
}

func TestMemorySetCreateAppMemoryText(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"CreateAppMemory": `{"data":{"createAppMemory":{"id":"m3","urn":"hrn:mem:acme.com:runbook","name":"Runbook","shortDescription":null,
			"class":"app","visibility":null,"organizationId":"o1","isEncrypted":false,"maxRevCount":25,"updatedAt":"2026-10-29T00:00:00Z"}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--app", "acme.com::coach", "--class", "app", "--name", "Runbook", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if s := out.String(); !strings.Contains(s, "hrn:mem:acme.com:runbook") || !strings.Contains(s, "class: app") {
		t.Errorf("text output must echo the created memory, got:\n%s", s)
	}
}

// Every refused shape is a usage error (exit 2) before any request: a flag the
// server operation does not take must never be accepted and dropped.
func TestMemorySetCreateAppMemoryUsageMatrix(t *testing.T) {
	schemaFile := filepath.Join(t.TempDir(), "schema.json")
	if err := os.WriteFile(schemaFile, []byte(`{"collections":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []string{"--app", "acme.com::coach"}
	with := func(extra ...string) []string { return append(append([]string{}, base...), extra...) }
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"explicitly empty agent", with("--agent=", "--class", "app", "--name", "Runbook"), "--app and --agent"},
		{"explicitly empty app", []string{"--app=", "--class", "app", "--name", "Runbook"}, "--app was given but is empty"},
		{"explicitly empty app, ordinary shape", []string{"--app=", "--org", "acme.com", "--name", "Runbook"}, "--app was given but is empty"},
		{"class missing", with("--name", "Runbook"), "pass --class app (or add --agent for an App-scoped personal/private memory)"},
		{"class personal", with("--class", "personal", "--name", "Runbook"), "pass --class app (or add --agent for an App-scoped personal/private memory)"},
		{"class private", with("--class", "private", "--name", "Runbook"), "pass --class app (or add --agent for an App-scoped personal/private memory)"},
		{"name missing", with("--class", "app"), "--name"},
		{"max-rev-count", with("--class", "app", "--name", "R", "--max-rev-count", "5"), "--max-rev-count"},
		{"visibility", with("--class", "app", "--name", "R", "--visibility", "ORGANIZATION"), "--visibility"},
		{"slug", with("--class", "app", "--name", "R", "--slug", "runbook"), "--slug"},
		{"org", with("--class", "app", "--name", "R", "--org", "acme.com"), "--org"},
		{"owner-me", with("--class", "app", "--name", "R", "--owner-me"), "--owner-me"},
		{"schema", with("--class", "app", "--name", "R", "--schema", "{}"), "--schema"},
		// A real, valid file: a missing one would be refused by the file read
		// whether or not the app-memory guard exists.
		{"schema-file", with("--class", "app", "--name", "R", "--schema-file", schemaFile), "--schema-file"},
		{"listed-on-marketplace", with("--class", "app", "--name", "R", "--listed-on-marketplace"), "--listed-on-marketplace"},
		{"positional ref", []string{"acme.com:kb", "--app", "acme.com::coach", "--class", "app", "--name", "R"}, "--app applies only when creating"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(append([]string{"memory", "set"}, tt.args...), "--server", gql.URL))
			err := root.Execute()
			if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want usage error containing %q, got %v (code %d)", tt.want, err, exitCodeFor(err))
			}
			if len(captured) != 0 {
				t.Errorf("nothing may be sent on a usage error, got operations %v", captured)
			}
		})
	}
}

// The repo-wide rule (#566) renders the server's own sentence and carries the
// extensions.code as the documented exit code; the raw code string is not
// echoed. Each refusal must therefore arrive as its sentence with the exit code
// api.MapError assigns that code, never as a success or a bare generic error.
func TestMemorySetCreateAppMemoryServerRefusals(t *testing.T) {
	for code, wantExit := range map[string]int{
		"FORBIDDEN":                  exitcode.Forbidden,
		"BAD_USER_INPUT":             exitcode.Usage,
		"AGENT_NOT_INSTALLED":        exitcode.Usage,
		"USER_OWNED_APP_UNSUPPORTED": exitcode.Error,
	} {
		t.Run(code, func(t *testing.T) {
			gql, _ := captureGraphQL(t, map[string]string{
				"CreateAppMemory": `{"errors":[{"message":"the server said no","extensions":{"code":"` + code + `"}}]}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"memory", "set", "--app", "acme.com::coach", "--class", "app", "--name", "Runbook", "--server", gql.URL})
			err := root.Execute()
			if err == nil || !strings.Contains(err.Error(), "the server said no") {
				t.Fatalf("the server's refusal must reach the user, got %v", err)
			}
			if got := exitCodeFor(err); got != wantExit {
				t.Errorf("%s exit code = %d, want %d", code, got, wantExit)
			}
		})
	}
}

func TestMemorySetCreateRejectsAppAndSystemClassesWithoutApp(t *testing.T) {
	for _, class := range []string{"app", "system"} {
		t.Run(class, func(t *testing.T) {
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"memory", "set", "--org", "acme.com", "--name", "KB", "--class", class, "--server", "http://127.0.0.1:1"})
			err := root.Execute()
			if err == nil || !strings.Contains(err.Error(), "free-standing creation does not support --class "+class) {
				t.Fatalf("expected free-standing %s-class usage error, got %v", class, err)
			}
		})
	}
}

// ownerMemoryJSON is a user-owned (spec 047) memory: organizationId null, a
// server-derived handle-rooted URN, personal class.
const ownerMemoryJSON = `{"id":"m9","urn":"hrn:mem:holger:jens","name":"Jens","shortDescription":null,
	"class":"personal","visibility":null,"organizationId":null,
	"isEncrypted":false,"maxRevCount":10,"updatedAt":"2026-07-14T00:00:00Z"}`

func TestMemorySetCreateOwnerMe(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemory": `{"data":{"createMemory":` + ownerMemoryJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--owner-me", "--name", "Jens", "--class", "personal", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateMemory"], &vars)
	// spec 047: the org-less path must OMIT orgRef (nil pointer → omitted), not
	// send it as an explicit null — that is what routes the server to the
	// user-owned path.
	if _, present := vars["orgRef"]; present {
		t.Errorf("user-owned create must omit orgRef, got: %v", vars)
	}
	if vars["memoryClass"] != "personal" || vars["name"] != "Jens" {
		t.Errorf("unexpected create vars: %v", vars)
	}
	// The server derives the handle-rooted URN; the CLI echoes it verbatim
	// (never constructs/prefixes it — the #278 double-prefix footgun).
	if s := out.String(); !strings.Contains(s, "hrn:mem:holger:jens") || !strings.Contains(s, "class: personal") {
		t.Errorf("owner-me output must echo the server URN + class, got:\n%s", s)
	}
}

func TestMemorySetOwnerMeDefaultsToPersonalClass(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemory": `{"data":{"createMemory":` + ownerMemoryJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	// No --class: the org-less server default (knowledge) is invalid here, so the
	// CLI defaults to personal rather than provoking a server rejection.
	root.SetArgs([]string{"memory", "set", "--owner-me", "--name", "Jens", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateMemory"], &vars)
	if vars["memoryClass"] != "personal" {
		t.Errorf("owner-me without --class must default to personal, got: %v", vars["memoryClass"])
	}
	if _, present := vars["orgRef"]; present {
		t.Errorf("user-owned create must omit orgRef, got: %v", vars)
	}
}

func TestMemorySetOwnerMeValidatesFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"class must be owner-only", []string{"--owner-me", "--name", "Jens", "--class", "knowledge"}, "supports --class personal or private"},
		{"class app points to app mode", []string{"--owner-me", "--name", "Jens", "--class", "app"}, "created with --app/--agent"},
		{"class system explained", []string{"--owner-me", "--name", "Jens", "--class", "system"}, "auto-provisioned"},
		{"org rejected", []string{"--owner-me", "--name", "Jens", "--org", "acme.com"}, "drop --org"},
		{"app rejected", []string{"--owner-me", "--name", "Jens", "--app", "capp100000000000000000000", "--agent", "agent1", "--class", "app"}, "cannot be used with --app"},
		{"name required", []string{"--owner-me"}, "requires --name"},
		{"update rejected", []string{"acme.com::kb", "--owner-me", "--short", "x"}, "only apply when creating"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			args := append([]string{"memory", "set"}, tt.args...)
			args = append(args, "--server", "http://127.0.0.1:1")
			root.SetArgs(args)
			err := root.Execute()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %q error, got %v", tt.want, err)
			}
		})
	}
}

// cli#1240: a user-owned memory's URN slug is derived from --name and the
// server refuses to rename it, so --slug used to create the memory under the
// derived name and THEN fail the rename (exit 1), leaving a stray memory. It is
// now refused before any create — whether or not it equals the derived slug
// (one rule, no guessing the server's kebab-casing).
func TestMemorySetOwnerMeSlugRefusedBeforeCreate(t *testing.T) {
	for name, slug := range map[string]string{"differs": "jens-notes", "equals the derived slug": "jens"} {
		t.Run(name, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"CreateMemory": `{"data":{"createMemory":` + ownerMemoryJSON + `}}`,
				"UpdateMemory": `{"data":{"updateMemory":` + ownerMemoryJSON + `}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"memory", "set", "--owner-me", "--name", "Jens", "--slug", slug, "--server", gql.URL})
			err := root.Execute()
			if err == nil || exitCodeFor(err) != exitcode.Usage {
				t.Fatalf("want a usage error (exit 2), got %v", err)
			}
			if !strings.Contains(err.Error(), "--slug") || !strings.Contains(err.Error(), "derived from --name") {
				t.Errorf("message must say the slug is derived from --name, got %v", err)
			}
			for _, op := range []string{"CreateMemory", "UpdateMemory"} {
				if _, sent := captured[op]; sent {
					t.Errorf("%s was sent; the refusal must come before any mutation", op)
				}
			}
		})
	}
}

// cli#1240 acceptance b/c: the neighbours are unchanged. cli#3223: --org with a
// --slug sends the slug in the create call; no rename follows.
func TestMemorySetSlugStillWorksOutsideOwnerMe(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemoryWithSlug": `{"data":{"createMemory":` + ownerMemoryJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--org", "acme.com", "--name", "Jens", "--slug", "jens-notes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if _, ok := captured["UpdateMemory"]; ok {
		t.Fatal("--org with --slug must not rename afterwards (cli#3223)")
	}
}

func TestMemoryAttach(t *testing.T) {
	attachedJSON := `{"id":"m3","urn":"acme.com::my-notes","name":"My notes","shortDescription":null,
		"class":"personal","visibility":null,"organizationId":"o1",
		"isEncrypted":false,"maxRevCount":10,"updatedAt":"2026-07-14T00:00:00Z"}`
	gql, captured := captureGraphQL(t, map[string]string{
		"AttachMemoryToApp": `{"data":{"attachMemoryToApp":` + attachedJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "attach", "acme.com::my-notes", "--app", "capp100000000000000000000", "--agent", "agent1", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	var vars map[string]any
	_ = json.Unmarshal(captured["AttachMemoryToApp"], &vars)
	if vars["memoryRef"] != "hrn:mem:acme.com:my-notes" || vars["appRef"] != "capp100000000000000000000" || vars["agentRef"] != "agent1" {
		t.Errorf("unexpected attach refs: %v", vars)
	}
	var dto map[string]any
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out.String())
	}
	if dto["urn"] != "acme.com::my-notes" || dto["class"] != "personal" {
		t.Errorf("unexpected stable memory DTO: %v", dto)
	}
}

func TestMemoryAttachRequiresApp(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "attach", "m1", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "requires --app") || strings.Contains(err.Error(), "--agent") {
		t.Fatalf("expected required --app usage error, got %v", err)
	}
}

// A short memory ref (single- or double-colon org:slug) must normalize to the
// canonical hrn:memory URN the server's memory(ref:) accepts, instead of failing
// as "not found" (#108).
func TestMemoryGetShortFormNormalizes(t *testing.T) {
	for _, short := range []string{"acme.com:kb", "acme.com::kb"} {
		gql, captured := captureGraphQL(t, map[string]string{
			"GetMemoryDetail": `{"data":{"memory":` + memoryJSON + `}}`,
		})
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs([]string{"memory", "get", short, "--server", gql.URL})
		if err := root.Execute(); err != nil {
			t.Fatalf("execute %q: %v", short, err)
		}
		var vars struct {
			Ref string `json:"ref"`
		}
		_ = json.Unmarshal(captured["GetMemoryDetail"], &vars)
		if vars.Ref != "hrn:mem:acme.com:kb" {
			t.Errorf("memory get %q should send canonical ref, got %q", short, vars.Ref)
		}
	}
}

func TestMemorySetUpdate(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"GetMemory":    `{"data":{"memory":` + memoryJSON + `}}`,
		"UpdateMemory": `{"data":{"updateMemory":` + memoryJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "acme.com::kb", "--short", "Project knowledge", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["UpdateMemory"], &vars)
	// The URN is resolved to the PK via memory(ref:) before updateMemory.
	if vars["ref"] != "m1" || vars["shortDescription"] != "Project knowledge" {
		t.Errorf("unexpected update vars: %v", vars)
	}
	// Unset optionals must be OMITTED, not sent as explicit nulls —
	// the server treats omitted as "preserve".
	for _, key := range []string{"name", "description", "tags", "visibility", "urn", "maxRevCount"} {
		if v, present := vars[key]; present {
			t.Errorf("unset %q must be omitted from updateMemory variables, got %v", key, v)
		}
	}
}

// --max-rev-count threads maxRevCount into create and update, and rejects < 1
// client-side (mirrors the server guard) before any network call.
func TestMemorySetMaxRevCount(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemory": `{"data":{"createMemory":` + memoryJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--org", "acme.com", "--name", "KB", "--max-rev-count", "25", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("create execute: %v", err)
	}
	var cvars map[string]any
	_ = json.Unmarshal(captured["CreateMemory"], &cvars)
	if cvars["maxRevCount"] != float64(25) {
		t.Errorf("create should send maxRevCount=25, got %v", cvars["maxRevCount"])
	}

	gql2, captured2 := captureGraphQL(t, map[string]string{
		"GetMemory":    `{"data":{"memory":` + memoryJSON + `}}`,
		"UpdateMemory": `{"data":{"updateMemory":` + memoryJSON + `}}`,
	})
	f2, _ := testFactory(t)
	root2 := NewRootCmd(f2)
	root2.SetArgs([]string{"memory", "set", "acme.com::kb", "--max-rev-count", "5", "--server", gql2.URL})
	if err := root2.Execute(); err != nil {
		t.Fatalf("update execute: %v", err)
	}
	var uvars map[string]any
	_ = json.Unmarshal(captured2["UpdateMemory"], &uvars)
	if uvars["maxRevCount"] != float64(5) {
		t.Errorf("update should send maxRevCount=5, got %v", uvars["maxRevCount"])
	}
}

func TestMemorySetRejectsMaxRevCountBelowOne(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemory": `{"data":{"createMemory":` + memoryJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--org", "acme.com", "--name", "KB", "--max-rev-count", "0", "--server", gql.URL})
	if err := root.Execute(); err == nil {
		t.Fatal("expected a usage error for --max-rev-count 0")
	}
	if _, called := captured["CreateMemory"]; called {
		t.Error("an invalid --max-rev-count must not reach the server")
	}
}

// `memory get` displays maxRevCount.
func TestMemoryGetShowsMaxRevCount(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"GetMemoryDetail": `{"data":{"memory":` + memoryJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "get", "acme.com::kb", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.String(), "max revisions: 10") {
		t.Errorf("get output should show max revisions: %s", out.String())
	}
}

func TestMemorySetUpdateSendsTags(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"GetMemory":    `{"data":{"memory":` + memoryJSON + `}}`,
		"UpdateMemory": `{"data":{"updateMemory":` + memoryJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "acme.com::kb", "--tag", "go", "--tag", "cli", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Tags []string `json:"tags"`
	}
	_ = json.Unmarshal(captured["UpdateMemory"], &vars)
	if len(vars.Tags) != 2 || vars.Tags[0] != "go" || vars.Tags[1] != "cli" {
		t.Errorf("tags not sent: %s", captured["UpdateMemory"])
	}
}

// --slug on update renames the memory: the bare slug is sent as updateMemory's
// urn argument (#108).
func TestMemorySetUpdateSlug(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"GetMemory":    `{"data":{"memory":` + memoryJSON + `}}`,
		"UpdateMemory": `{"data":{"updateMemory":` + memoryJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "acme.com::kb", "--slug", "project-kb", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["UpdateMemory"], &vars)
	if vars["ref"] != "m1" || vars["urn"] != "project-kb" {
		t.Errorf("--slug should send the bare slug as updateMemory urn, got %v", vars)
	}
}

// --slug on create (cli#3223): the slug is sent as createMemory(slug:) in the one
// call, the server answers with the memory under that slug, and no updateMemory
// follows. The request without --slug keeps the slug-free document.
func TestMemorySetCreateWithSlug(t *testing.T) {
	created := `{"id":"m1","urn":"acme.com::hadrontool-pdf","name":"Hadron PDF Tool","shortDescription":null,
		"class":"knowledge","visibility":"ORGANIZATION","organizationId":"o1",
		"isEncrypted":false,"updatedAt":"2026-06-11T00:00:00Z"}`
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemoryWithSlug": `{"data":{"createMemory":` + created + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--org", "acme.com", "--name", "Hadron PDF Tool", "--slug", "hadrontool-pdf", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateMemoryWithSlug"], &vars)
	if vars["slug"] != "hadrontool-pdf" || vars["name"] != "Hadron PDF Tool" {
		t.Errorf("the slug must ride in the create call, got %v", vars)
	}
	if _, called := captured["UpdateMemory"]; called {
		t.Errorf("no follow-up rename may be sent")
	}
	if s := out.String(); !strings.Contains(s, "acme.com::hadrontool-pdf") {
		t.Errorf("output should show the URN, got:\n%s", s)
	}
}

// Without --slug the request is the slug-free document, so it still validates
// on a server that lacks the argument.
func TestMemorySetCreateWithoutSlugKeepsOldDocument(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemory": `{"data":{"createMemory":` + memoryJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--org", "acme.com", "--name", "KB", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if _, ok := captured["CreateMemory"]; !ok {
		t.Fatal("the ordinary CreateMemory document must be used")
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateMemory"], &vars)
	if _, has := vars["slug"]; has {
		t.Errorf("no slug variable may be sent without --slug: %v", vars)
	}
}

// A taken or reserved slug is the server's refusal: shown, exit non-zero, and
// nothing else is sent (no create under another slug, no rename).
func TestMemorySetCreateSlugRefusedWritesNothing(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemoryWithSlug": `{"errors":[{"message":"slug taken","extensions":{"code":"MEMORY_URN_TAKEN"}}]}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--org", "acme.com", "--name", "KB", "--slug", "kb", "--server", gql.URL})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "slug taken") {
		t.Fatalf("the server's refusal must be shown, got %v", err)
	}
	if len(captured) != 1 {
		t.Errorf("only the one create call may be sent, got %v", keysOf1137(captured))
	}
}

// A malformed --slug is a usage error caught client-side, before any call.
func TestMemorySetRejectsBadSlug(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--org", "acme.com", "--name", "KB", "--slug", "Bad Slug", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "is not valid") {
		t.Fatalf("expected slug validation error, got %v", err)
	}
}

// An explicit empty --slug is rejected (not silently treated as "no slug"), so
// the caller fails fast instead of creating a memory under the derived slug.
func TestMemorySetRejectsEmptySlug(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--org", "acme.com", "--name", "KB", "--slug", "", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "is not valid") {
		t.Fatalf("expected empty-slug rejection, got %v", err)
	}
}

func TestMemorySetCreateRequiresOrgAndName(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "set", "--name", "KB", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--org") {
		t.Fatalf("expected org/name usage error, got %v", err)
	}
}

func TestMemoryRm(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"DeleteMemory": `{"data":{"deleteMemory":true}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "rm", "acme.com:scratch", "--yes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["DeleteMemory"], &vars)
	if vars["ref"] != "acme.com:scratch" {
		t.Errorf("unexpected delete vars: %v", vars)
	}
}

func TestMemoryClone(t *testing.T) {
	// The fixture ECHOES the targetUrn the command sends. Minting verbatim is
	// the live-verified behaviour this change rests on (see the commit and
	// docs/plans/urn-v2-help-text.md), so a fixture answering with a different
	// spelling would quietly model the opposite of what we believe (PR #457
	// review). Note what this test does and does not prove: it pins the WIRE
	// value and the DTO passthrough — the minting itself was verified live,
	// not here, because a fake can only return what it is told to.
	cloneJSON := `{"id":"m2","urn":"hrn:mem:acme.com:kb-fork","name":"kb-fork","shortDescription":null,
		"class":"knowledge","visibility":"ORGANIZATION","organizationId":"org1",
		"isEncrypted":false,"updatedAt":"2026-06-12T00:00:00Z"}`
	gql, captured := captureGraphQL(t, map[string]string{
		"CloneMemory": `{"data":{"cloneMemory":` + cloneJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "clone", "acme.com::kb", "--target-urn", "acme.com::kb-fork", "--server", gql.URL, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CloneMemory"], &vars)
	// The SOURCE ref passes through as typed (the server resolves every
	// spelling); the TARGET is normalized to the canonical v2 URN
	// (#372 follow-up).
	if vars["ref"] != "acme.com::kb" || vars["targetUrn"] != "hrn:mem:acme.com:kb-fork" {
		t.Errorf("unexpected clone vars: %v", vars)
	}
	var dto map[string]any
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatalf("output not JSON: %v\n%s", err, out.String())
	}
	// The DTO carries the server's urn through unchanged — the round trip a
	// caller scripting `memory clone --json` actually observes.
	if dto["urn"] != "hrn:mem:acme.com:kb-fork" {
		t.Errorf("unexpected output dto: %v", dto)
	}
}

func TestMemoryCloneRequiresTargetURN(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "clone", "acme.com::kb"})
	if err := root.Execute(); err == nil {
		t.Fatal("expected an error when --target-urn is missing")
	}
}

func TestMemoryCloneRejectsRelativeTargetURN(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	// A bare slug (no "::") is caught client-side before any network call.
	root.SetArgs([]string{"memory", "clone", "acme.com::kb", "--target-urn", "just-a-slug"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "fully-qualified") {
		t.Fatalf("expected a fully-qualified URN error, got %v", err)
	}
}

func TestMemoryExtract(t *testing.T) {
	extractJSON := `{"id":"m3","urn":"acme.com:auth-kb","name":"auth-kb","shortDescription":null,
		"class":"knowledge","visibility":"ORGANIZATION","organizationId":"org1",
		"isEncrypted":false,"updatedAt":"2026-07-12T00:00:00Z"}`
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn":                resolveNodeJSON,
		"ExtractParentNodeToMemory": `{"data":{"extractParentNodeToMemory":` + extractJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "extract", nodeURN, "acme.com::auth-kb", "--server", gql.URL, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["ExtractParentNodeToMemory"], &vars)
	// The parent ref is resolved to a node id before the mutation.
	if vars["parentRef"] != "n1" {
		t.Errorf("parentRef = %v, want n1", vars["parentRef"])
	}
	// Normalized to the canonical v2 URN, as on `memory clone`.
	if vars["targetUrn"] != "hrn:mem:acme.com:auth-kb" {
		t.Errorf("targetUrn = %v", vars["targetUrn"])
	}
	// move is omitted (not sent as null/false) so the server keeps its default.
	if _, ok := vars["move"]; ok {
		t.Errorf("move should be omitted when the flag is unset, got %v", vars["move"])
	}
	var dto map[string]any
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatalf("output not JSON: %v\n%s", err, out.String())
	}
	if dto["urn"] != "acme.com:auth-kb" {
		t.Errorf("unexpected output dto: %v", dto)
	}
}

func TestMemoryExtractMoveWithMemoryFlag(t *testing.T) {
	extractJSON := `{"id":"m3","urn":"acme.com:auth-kb","name":"auth-kb","shortDescription":null,
		"class":"knowledge","visibility":"ORGANIZATION","organizationId":"org1",
		"isEncrypted":false,"updatedAt":"2026-07-12T00:00:00Z"}`
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn":                resolveNodeJSON,
		"ExtractParentNodeToMemory": `{"data":{"extractParentNodeToMemory":` + extractJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	// A bare loc resolves through -m; --move sends move=true.
	root.SetArgs([]string{"memory", "extract", "-m", "acme.com::kb", "findings:auth", "acme.com::auth-kb", "--move", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var resolveVars map[string]any
	_ = json.Unmarshal(captured["ResolveUrn"], &resolveVars)
	if resolveVars["urn"] != "hrn:node:acme.com:kb:findings:auth" {
		t.Errorf("ResolveUrn urn = %v", resolveVars["urn"])
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["ExtractParentNodeToMemory"], &vars)
	if vars["move"] != true {
		t.Errorf("move = %v, want true", vars["move"])
	}
	if got := out.String(); !strings.Contains(got, "moved") {
		t.Errorf("human output should note the move, got:\n%s", got)
	}
}

func TestMemoryExtractAcceptsRawNodeID(t *testing.T) {
	extractJSON := `{"id":"m3","urn":"acme.com:auth-kb","name":"auth-kb","shortDescription":null,
		"class":"knowledge","visibility":"ORGANIZATION","organizationId":"org1",
		"isEncrypted":false,"updatedAt":"2026-07-12T00:00:00Z"}`
	// No ResolveUrn mock: a colon-free raw node id is passed straight to the
	// mutation as a PK (the server's parentRef accepts it), not resolved.
	gql, captured := captureGraphQL(t, map[string]string{
		"ExtractParentNodeToMemory": `{"data":{"extractParentNodeToMemory":` + extractJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "extract", "n1", "acme.com::auth-kb", "--server", gql.URL, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["ExtractParentNodeToMemory"], &vars)
	if vars["parentRef"] != "n1" {
		t.Errorf("parentRef = %v, want the raw id n1 passed through", vars["parentRef"])
	}
}

// A colon-carrying bare token is a namespaced loc, not a PK — rejected client-side
// with the node-ref guidance rather than sent as a bogus id.
func TestMemoryExtractRejectsBareLocWithoutMemory(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "extract", "findings:auth", "acme.com::auth-kb"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "fully-qualified node URN") {
		t.Fatalf("expected a fully-qualified-URN usage error, got %v", err)
	}
}

func TestMemoryExtractRejectsRelativeTargetURN(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	// A bare slug (no "::") is caught client-side before any network call.
	root.SetArgs([]string{"memory", "extract", nodeURN, "just-a-slug"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "fully-qualified") {
		t.Fatalf("expected a fully-qualified URN error, got %v", err)
	}
}

const appJSON = `{"id":"capp100000000000000000000","urn":"urn:agent:acme.com::bot::acme.com:helper","name":"Bot",
	"appType":"CHATBOT","agentId":"agent1","memberCount":2,"createdAt":"2026-06-11T00:00:00Z"}`

func TestAppLs(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"Apps": `{"data":{"apps":{"total":1,"items":[` + appJSON + `]}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "ls", "--org", "acme.com", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.String(), "CHATBOT") {
		t.Errorf("unexpected output: %s", out.String())
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["Apps"], &vars)
	if vars["orgId"] != "acme.com" {
		t.Errorf("unexpected vars: %v", vars)
	}
}

func TestAppInstall(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateApp": `{"data":{"createApp":` + appJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "install", "--org", "acme.com", "--agent", "agent1",
		"--name", "Bot", "--type", "CHATBOT", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateApp"], &vars)
	// #789: orgRef / agentRef (PK or URN), not orgId / agentId.
	if vars["orgRef"] != "acme.com" || vars["agentRef"] != "agent1" || vars["appType"] != "CHATBOT" {
		t.Errorf("unexpected vars: %v", vars)
	}
	// Unset optionals must be OMITTED, not sent as explicit nulls.
	for _, key := range []string{"urn", "description"} {
		if v, present := vars[key]; present {
			t.Errorf("unset %q must be omitted from createApp variables, got %v", key, v)
		}
	}
}

// #260: --owner-me creates a user-owned (personal) App — orgRef is OMITTED (the
// spec-047 personal-create signal; an empty string would be rejected).
// #789 renamed the arg orgId -> orgRef; the assertion below tracks that.
func TestAppInstallOwnerMeOmitsOrg(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateApp": `{"data":{"createApp":` + appJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "install", "--owner-me", "--agent", "acme.com::helper", "--name", "My Bot", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateApp"], &vars)
	if _, present := vars["orgRef"]; present {
		t.Errorf("--owner-me must omit orgRef, got %v", vars["orgRef"])
	}
	// A fully-qualified URN now reaches the server as-is — #789 is what makes
	// the server able to resolve it rather than demanding a pre-resolved PK.
	if vars["agentRef"] != "acme.com::helper" {
		t.Errorf("agentRef: %v", vars["agentRef"])
	}
}

func TestAppInstallRejectsOwnerMeAndOrg(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "install", "--owner-me", "--org", "acme.com", "--agent", "a1", "--name", "X", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "drop --org") {
		t.Fatalf("expected a mutual-exclusion usage error, got %v", err)
	}
}

func TestAppInstallRequiresOrgOrOwnerMe(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "install", "--agent", "a1", "--name", "X", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--owner-me to create a personal App") {
		t.Fatalf("expected an org-or-owner-me usage error, got %v", err)
	}
}

// cli#1917: deleting is app delete now (app uninstall calls uninstallApp,
// pinned in app_lifecycle_1917_test.go).
func TestAppDelete(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"DeleteApp": `{"data":{"deleteApp":true}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "delete", "capp100000000000000000000", "--yes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["DeleteApp"], &vars)
	// #789: `ref`, not `id`.
	if vars["ref"] != "capp100000000000000000000" {
		t.Errorf("unexpected vars: %v", vars)
	}
}

// aiConfigsJSON is a masked two-config picker result: one App-owned config
// with a key preview, one Org-owned config without a key.
const aiConfigsJSON = `{"data":{"resolveAiServiceConfigs":[
	{"id":"cfg1","name":"default","ownerType":"APP","ownerId":"capp100000000000000000000",
	 "provider":"anthropic","model":"claude-opus-4-8","hasApiKey":true,
	 "apiKeyPreview":"…7f3a","params":{"maxTokens":4096},"enabled":true,
	 "createdAt":"2026-06-11T00:00:00Z","updatedAt":null},
	{"id":"cfg2","name":"fast","ownerType":"ORGANIZATION","ownerId":"org1",
	 "provider":"openai","model":"gpt-4o-mini","hasApiKey":false,
	 "apiKeyPreview":null,"params":null,"enabled":true,
	 "createdAt":"2026-06-11T00:00:00Z","updatedAt":null}
]}}`

func TestAiConfigLs(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveAiServiceConfigsWithUrn": aiConfigsJSON,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"ai-config", "ls", "--app", "acme.com:juno-app",
		"--agent", "acme.com:juno", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	got := out.String()
	// Table carries name, owner (ownerType), provider, model, and the key preview.
	for _, want := range []string{"default", "APP", "anthropic", "claude-opus-4-8", "7f3a",
		"fast", "ORGANIZATION", "openai", "—"} {
		if !strings.Contains(got, want) {
			t.Errorf("table output missing %q:\n%s", want, got)
		}
	}

	// --app and --agent map to the appRef/agentRef variables (ID or URN, verbatim).
	var vars map[string]any
	_ = json.Unmarshal(captured["ResolveAiServiceConfigsWithUrn"], &vars)
	if vars["appRef"] != "hrn:app:acme.com:juno-app" || vars["agentRef"] != "acme.com:juno" {
		t.Errorf("unexpected vars: %v", vars)
	}
}

func TestAiConfigLsJSONOmitsUnsetAgent(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveAiServiceConfigsWithUrn": aiConfigsJSON,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	// No --agent: it must be omitted from the variables, not sent as null.
	root.SetArgs([]string{"ai-config", "ls", "--app", "acme.com:juno-app", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	got := out.String()
	// Never any key material beyond the preview — no raw apiKey field.
	if strings.Contains(got, `"apiKey":`) {
		t.Errorf("--json output leaked a raw apiKey field:\n%s", got)
	}
	// Stable masked DTO shape.
	var dtos []map[string]any
	if err := json.Unmarshal([]byte(got), &dtos); err != nil {
		t.Fatalf("--json is not a valid array: %v\n%s", err, got)
	}
	if len(dtos) != 2 {
		t.Fatalf("expected 2 configs, got %d", len(dtos))
	}
	for _, key := range []string{"hasApiKey", "apiKeyPreview", "ownerType", "ownerId", "params"} {
		if _, ok := dtos[0][key]; !ok {
			t.Errorf("masked DTO missing %q field: %v", key, dtos[0])
		}
	}

	var vars map[string]any
	_ = json.Unmarshal(captured["ResolveAiServiceConfigsWithUrn"], &vars)
	if vars["appRef"] != "hrn:app:acme.com:juno-app" {
		t.Errorf("appRef should map from --app, got %v", vars["appRef"])
	}
	if v, present := vars["agentRef"]; present {
		t.Errorf("unset --agent must be omitted from variables, got %v", v)
	}
}

// nodeSeqJSON is a FindNodes hit node carrying a seq — for the --seq-gt /
// --sort-seq tests (#319).
func nodeSeqJSON(loc string, seq int) string {
	return fmt.Sprintf(`{"id":"id-%s","memoryId":"mem1","loc":%q,"name":%q,"nodeType":"message","tags":[],"seq":%d,"isRunnable":false,"updatedAt":"2026-07-29T00:00:00Z"}`,
		loc, loc, loc, seq)
}

// #319: --seq-gt pages to exhaustion (requesting a large page, not the server
// default) and filters client-side, so nodes past the first page aren't hidden.
func TestNodeLsSeqGt(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"FindNodes": `{"data":{"nodes":[` +
			nodeSeqJSON("m:48", 48) + `,` + nodeSeqJSON("m:51", 51) + `,` + nodeSeqJSON("m:52", 52) + `]}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "ls", "-m", "acme.com::kb", "--seq-gt", "50", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var got []struct {
		Loc string `json:"loc"`
		Seq *int   `json:"seq"`
	}
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatalf("output not JSON: %v\n%s", err, out.String())
	}
	if len(got) != 2 || got[0].Loc == "m:48" || got[1].Loc == "m:48" {
		t.Errorf("--seq-gt 50 should return only seq>50 (m:51,m:52), got %+v", got)
	}
	// It must request a large page (the paginator's page size), not rely on the
	// server's default first page — that was the bug.
	var vars struct {
		Limit *int `json:"limit"`
	}
	_ = json.Unmarshal(captured["FindNodes"], &vars)
	if vars.Limit == nil || *vars.Limit < 100 {
		t.Errorf("seq mode must page with a large limit, got %v", vars.Limit)
	}
}

// #319: --sort-seq desc orders by seq across the whole (paged) collection.
func TestNodeLsSortSeqDesc(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"FindNodes": `{"data":{"nodes":[` +
			nodeSeqJSON("m:48", 48) + `,` + nodeSeqJSON("m:52", 52) + `,` + nodeSeqJSON("m:51", 51) + `]}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "ls", "-m", "acme.com::kb", "--sort-seq", "desc", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var got []struct {
		Seq int `json:"seq"`
	}
	_ = json.Unmarshal([]byte(out.String()), &got)
	if len(got) != 3 || got[0].Seq != 52 || got[1].Seq != 51 || got[2].Seq != 48 {
		t.Errorf("--sort-seq desc order wrong: %+v", got)
	}
}

// --sort-seq desc --limit 2 returns the top 2 by seq (limit applied client-side
// AFTER the sort, not as an arbitrary server page).
func TestNodeLsSortSeqLimit(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"FindNodes": `{"data":{"nodes":[` +
			nodeSeqJSON("m:48", 48) + `,` + nodeSeqJSON("m:52", 52) + `,` + nodeSeqJSON("m:51", 51) + `]}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "ls", "-m", "acme.com::kb", "--sort-seq", "desc", "--limit", "2", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var got []struct {
		Seq int `json:"seq"`
	}
	_ = json.Unmarshal([]byte(out.String()), &got)
	if len(got) != 2 || got[0].Seq != 52 || got[1].Seq != 51 {
		t.Errorf("--sort-seq desc --limit 2 should be [52,51], got %+v", got)
	}
}

// #319 review: --search combined with a seq flag must ALSO page to exhaustion
// (search is the filter, seq the sort) — else later high-seq matches are hidden
// and --seq-gt can still wrong-empty. Assert it requests a large page and applies
// the seq sort.
func TestNodeLsSearchWithSortSeqPaginates(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"FindNodes": `{"data":{"nodes":[` +
			nodeSeqJSON("m:48", 48) + `,` + nodeSeqJSON("m:52", 52) + `,` + nodeSeqJSON("m:51", 51) + `]}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "ls", "-m", "acme.com::kb", "--search", "hello", "--sort-seq", "desc", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var got []struct {
		Seq int `json:"seq"`
	}
	_ = json.Unmarshal([]byte(out.String()), &got)
	if len(got) != 3 || got[0].Seq != 52 || got[2].Seq != 48 {
		t.Errorf("--search + --sort-seq desc should sort matches by seq, got %+v", got)
	}
	var vars struct {
		Query string `json:"query"`
		Limit *int   `json:"limit"`
	}
	_ = json.Unmarshal(captured["FindNodes"], &vars)
	if vars.Query != "hello" {
		t.Errorf("--search should still send the query, got %q", vars.Query)
	}
	if vars.Limit == nil || *vars.Limit < 100 {
		t.Errorf("search+seq must page with a large limit, got %v", vars.Limit)
	}
}

// #336 — an id the CLI printed must be feedable straight back. The single-ref
// path short-circuits resolveUrn (which returns null for a bare id), so
// ResolveUrn is deliberately NOT registered: calling it would fail the test.
func TestNodeGetAcceptsBareID(t *testing.T) {
	const id = "019e61808abb79a38c66c4cd5a46fb14"
	gql, captured := captureGraphQL(t, map[string]string{
		"GetNode": `{"data":{"node":` + nodeDetailJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", id, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("a bare node id should resolve: %v", err)
	}
	if !strings.Contains(out.String(), "The CI is flaky") {
		t.Errorf("node content missing: %s", out.String())
	}
	if _, resolved := captured["ResolveUrn"]; resolved {
		t.Error("a bare id must not round-trip through resolveUrn — it returns null for one")
	}
	var vars struct {
		Ref string `json:"ref"`
	}
	_ = json.Unmarshal(captured["GetNode"], &vars)
	if vars.Ref != id {
		t.Errorf("node(ref:) should receive the id verbatim, got %q", vars.Ref)
	}
}

// A bare loc without -m is also colon-free; it must keep the usage error that
// names -m rather than being misread as an id and failing as "not found".
func TestNodeGetBareLocStillRejected(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", "start-here", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if got := exitCodeFor(err); got != exitcode.Usage {
		t.Fatalf("a bare loc without -m should be a usage error, got %d", got)
	}
	if !strings.Contains(err.Error(), "-m") {
		t.Errorf("the error should still point at -m, got %q", err.Error())
	}
}

// #372: `--target-urn` used to gate on strings.Contains(ref, "::"), a v1-ONLY
// check that rejected the canonical hrn:mem:<root>:<slug> the server itself
// documents for targetUrn — so a caller held to fully-qualified refs
// (hadron-portal#728) could not clone at all. Every spelling must now reach the
// mutation, and the wire value stays the legacy "::" shape the server has
// always been handed here (deliberate; see docs/plans/urn-v2-help-text.md).
func TestMemoryCloneAcceptsEverySpellingOfTargetURN(t *testing.T) {
	cloneJSON := `{"id":"m2","urn":"acme.com:kb-fork","name":"kb-fork","shortDescription":null,
		"class":"knowledge","visibility":"ORGANIZATION","organizationId":"org1",
		"isEncrypted":false,"updatedAt":"2026-06-12T00:00:00Z"}`
	for _, target := range []string{
		"hrn:mem:acme.com:kb-fork", // canonical v2 — the form that used to be refused
		"acme.com:kb-fork",         // short single-colon
		"acme.com::kb-fork",        // legacy
	} {
		t.Run(target, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"CloneMemory": `{"data":{"cloneMemory":` + cloneJSON + `}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"memory", "clone", "acme.com::kb", "--target-urn", target,
				"--server", gql.URL, "--json"})
			if err := root.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}
			raw, sent := captured["CloneMemory"]
			if !sent {
				t.Fatal("the mutation was never reached — the client-side gate refused a valid target")
			}
			var vars map[string]any
			_ = json.Unmarshal(raw, &vars)
			if vars["targetUrn"] != "hrn:mem:acme.com:kb-fork" {
				t.Errorf("wire targetUrn = %v, want the canonical v2 URN", vars["targetUrn"])
			}
		})
	}
}

// The same widening on `memory extract`'s positional targetUrn.
func TestMemoryExtractAcceptsEverySpellingOfTargetURN(t *testing.T) {
	memJSON := `{"id":"m3","urn":"acme.com:auth-kb","name":"auth-kb","shortDescription":null,
		"class":"knowledge","visibility":"ORGANIZATION","organizationId":"org1",
		"isEncrypted":false,"updatedAt":"2026-06-12T00:00:00Z"}`
	for _, target := range []string{
		"hrn:mem:acme.com:auth-kb",
		"acme.com:auth-kb",
		"acme.com::auth-kb",
	} {
		t.Run(target, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"ResolveUrn":                `{"data":{"resolveUrn":{"id":"n1","kind":"node"}}}`,
				"ExtractParentNodeToMemory": `{"data":{"extractParentNodeToMemory":` + memJSON + `}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"memory", "extract", "hrn:node:acme.com:kb:findings:auth", target,
				"--server", gql.URL, "--json"})
			if err := root.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}
			raw, sent := captured["ExtractParentNodeToMemory"]
			if !sent {
				t.Fatal("the mutation was never reached — the client-side gate refused a valid target")
			}
			var vars map[string]any
			_ = json.Unmarshal(raw, &vars)
			if vars["targetUrn"] != "hrn:mem:acme.com:auth-kb" {
				t.Errorf("wire targetUrn = %v, want the canonical v2 URN", vars["targetUrn"])
			}
		})
	}
}

// ---- node add/update --role (#1201) ----
//
// The flag exists so a governed node can be minted or backfilled from the CLI
// at all: #614 shipped the dispatcher that READS `role` without a surface that
// WRITES it, so the only route was a raw `hadron api` mutation.

// Setting a governed role must route the create through that kind's DOOR —
// the generic createNode refuses it, so getting this wrong is not a style
// question, it is a command that cannot write.
func TestNodeAddRoleRoutesToItsDoor(t *testing.T) {
	for _, tc := range []struct{ role, door string }{
		{"spec", "CreateSpecNode"},
		{"spec.rule", "CreateSpecNode"},
		{"review", "CreateReviewNode"},
		{"review.security.audit", "CreateReviewNode"},
		{"special", "CreateNode"},
		{"reviewer", "CreateNode"},
		{"weather-widget", "CreateNode"}, // open string, ungoverned: generic surface
	} {
		t.Run(tc.role, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"CreateNode":       `{"data":{"createNode":` + nodeJSON + `}}`,
				"CreateSpecNode":   `{"data":{"createSpecNode":` + nodeJSON + `}}`,
				"CreateReviewNode": `{"data":{"createReviewNode":` + nodeJSON + `}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"node", "add", "-m", "acme.com::kb", "--loc", "x:y",
				"--name", "X", "--role", tc.role, "--server", gql.URL})
			if err := root.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}
			raw, ok := captured[tc.door]
			if !ok {
				t.Fatalf("role %q must route through %s", tc.role, tc.door)
			}
			var vars struct {
				Input map[string]any `json:"input"`
			}
			_ = json.Unmarshal(raw, &vars)
			if vars.Input["role"] != tc.role {
				t.Errorf("role not forwarded: %v", vars.Input["role"])
			}
		})
	}
}

// An update that SETS a governed role routes on the resulting state, even
// though the stored node is ungoverned — the input wins over what is there.
func TestNodeUpdateRoleRoutesOnTheResultingState(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn":     resolveNodeJSON,
		"GetNode":        `{"data":{"node":` + nodeDetailJSON + `}}`, // role: null
		"UpdateNode":     `{"data":{"updateNode":` + nodeJSON + `}}`,
		"UpdateSpecNode": `{"data":{"updateSpecNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN, "--role", "spec", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if _, ok := captured["UpdateSpecNode"]; !ok {
		t.Fatal("setting role=spec must route through the spec door — the generic surface refuses the resulting node")
	}
	if _, ok := captured["UpdateNode"]; ok {
		t.Error("must not also hit the generic surface")
	}
}

// Blank roles express no role; legacy servers receive null on update or no
// role on create, never an empty string that an older writer might preserve.
func TestNodeBlankRoleCompatibility(t *testing.T) {
	for _, role := range []string{"", " \t\n"} {
		for _, create := range []bool{false, true} {
			gql, captured := captureGraphQL(t, map[string]string{
				"ResolveUrn": resolveNodeJSON, "GetNode": `{"data":{"node":` + nodeDetailJSON + `}}`,
				"UpdateNodeClearingRole": `{"data":{"updateNode":` + nodeJSON + `}}`,
				"CreateNode":             `{"data":{"createNode":` + nodeJSON + `}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			args := []string{"node", "update", nodeURN, "--role", role, "--name", "New name"}
			if create {
				args = []string{"node", "add", "-m", "acme.com::kb", "--loc", "x:y", "--name", "X", "--role", role}
			}
			root.SetArgs(append(args, "--server", gql.URL))
			if err := root.Execute(); err != nil {
				t.Fatalf("create=%v blank=%q: %v", create, role, err)
			}
			if create {
				var vars struct {
					Input map[string]any `json:"input"`
				}
				_ = json.Unmarshal(captured["CreateNode"], &vars)
				if _, present := vars.Input["role"]; present {
					t.Fatalf("blank create sent role: %v", vars.Input)
				}
			} else {
				var vars map[string]any
				_ = json.Unmarshal(captured["UpdateNodeClearingRole"], &vars)
				if vars["name"] != "New name" {
					t.Fatalf("simultaneous edit lost: %v", vars)
				}
				for _, key := range []string{"role", "content", "description", "tags", "expectedRevision"} {
					if _, ok := vars[key]; ok {
						t.Errorf("unset/literal %s leaked into variables: %v", key, vars)
					}
				}
				if _, ok := captured["UpdateNode"]; ok {
					t.Fatal("clear also sent ordinary update")
				}
			}
		}
	}
}

// Omitting the flag must PRESERVE the stored role — the nil pointer is omitted
// from the wire, not sent as null, which would clear it.
func TestNodeUpdateOmittedRoleIsNotSent(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"UpdateNode": `{"data":{"updateNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "update", nodeURN, "--name", "X", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	_ = json.Unmarshal(captured["UpdateNode"], &vars)
	if _, present := vars.Input["role"]; present {
		t.Errorf("omitted --role must not reach the wire (null would CLEAR it): %v", vars.Input["role"])
	}
}

// A field you can SET and cannot READ BACK is #602 again (@Ada on #615), so the
// projection is pinned on both surfaces — and `role` is deliberately NOT
// omitempty: null means ungoverned, which is an answer, not an absence.
func TestNodeGetProjectsRole(t *testing.T) {
	governed := `{"id":"n1","memoryId":"mem1","loc":"findings:flaky-ci","name":"Flaky CI",
		"description":null,"abstract":null,"nodeType":"finding","tags":["ci"],"role":"spec",
		"content":"body","seq":null,
		"createdAt":"2026-06-10T00:00:00Z","updatedAt":"2026-06-11T00:00:00Z",
		"outgoingEdges":[],"incomingEdges":[]}`
	gql := fakeGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + governed + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", nodeURN, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var dto map[string]any
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatalf("json: %v", err)
	}
	if _, present := dto["role"]; !present {
		t.Fatal("node get --json must project role — it is settable via --role")
	}
	if dto["role"] != "spec" {
		t.Errorf("role = %v, want spec", dto["role"])
	}
}

// An UNGOVERNED node renders role as null rather than dropping the key: the
// reader must be able to tell "ungoverned" from "this surface did not ask".
func TestNodeGetRendersUngovernedRoleAsNull(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", nodeURN, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var dto map[string]any
	_ = json.Unmarshal([]byte(out.String()), &dto)
	v, present := dto["role"]
	if !present {
		t.Fatal("the key must be present even when ungoverned — omitempty would collapse it with 'not selected'")
	}
	if v != nil {
		t.Errorf("ungoverned role should be null, got %v", v)
	}
}

// @codex on #615: a node cannot be two governed kinds at once. No door can
// write it — each is exempt from its OWN kind only — and the server's refusal
// names one that would also refuse, which is worse than no advice.
func TestNodeTwoGovernedKindsIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"add: runnable + spec", []string{"node", "add", "-m", "acme.com::kb", "--loc", "x:y",
			"--name", "X", "--runnable", "--role", "spec"}},
		{"add: runnable + spec.rule", []string{"node", "add", "-m", "acme.com::kb", "--loc", "x:y",
			"--name", "X", "--runnable", "--role", "spec.rule"}},
		{"add: runnable + review", []string{"node", "add", "-m", "acme.com::kb", "--loc", "x:y",
			"--name", "X", "--runnable", "--role", "review"}},
		{"add: runnable + review.security", []string{"node", "add", "-m", "acme.com::kb", "--loc", "x:y",
			"--name", "X", "--runnable", "--role", "review.security"}},
		{"update: runnable + spec", []string{"node", "update", nodeURN, "--runnable", "--role", "spec"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"ResolveUrn":     resolveNodeJSON,
				"GetNode":        `{"data":{"node":` + nodeDetailJSON + `}}`,
				"CreateNode":     `{"data":{"createNode":` + nodeJSON + `}}`,
				"CreateTaskNode": `{"data":{"createTaskNode":` + nodeJSON + `}}`,
				"CreateSpecNode": `{"data":{"createSpecNode":` + nodeJSON + `}}`,
				"UpdateNode":     `{"data":{"updateNode":` + nodeJSON + `}}`,
				"UpdateTaskNode": `{"data":{"updateTaskNode":` + nodeJSON + `}}`,
				"UpdateSpecNode": `{"data":{"updateSpecNode":` + nodeJSON + `}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(tc.args, "--server", gql.URL))
			if got := exitCodeFor(root.Execute()); got != exitcode.Usage {
				t.Fatalf("two governed kinds should be Usage, got %d", got)
			}
			for _, op := range []string{"CreateNode", "CreateTaskNode", "CreateSpecNode",
				"UpdateNode", "UpdateTaskNode", "UpdateSpecNode"} {
				if _, wrote := captured[op]; wrote {
					t.Errorf("must refuse BEFORE writing; hit %s", op)
				}
			}
		})
	}
}

// But ONE governed kind beside an OPEN role is legitimate and must still work —
// measured against the live server before this guard was written. A blanket
// "--runnable excludes --role" would have been wrong.
func TestNodeRunnableWithUngovernedRoleIsAllowed(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateTaskNode": `{"data":{"createTaskNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "add", "-m", "acme.com::kb", "--loc", "x:y", "--name", "X",
		"--runnable", "--role", "weather-widget", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("one governed kind plus an open role is legitimate: %v", err)
	}
	if _, ok := captured["CreateTaskNode"]; !ok {
		t.Error("should route through the task door")
	}
}

// Clearing still touches the CURRENT governed kind; it must never fall back
// to the generic writer when that door refuses.
func TestNodeUpdateClearUsesCurrentKindsDoor(t *testing.T) {
	for _, tc := range []struct{ name, role, runnable, op string }{
		{"spec", `"spec.rule"`, "false", "UpdateSpecNodeClearingRole"},
		{"review", `"review.security"`, "false", "UpdateReviewNodeClearingRole"},
		{"task", "null", "true", "UpdateTaskNodeClearingRole"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detail := `{"id":"n1","memoryId":"mem1","loc":"findings:x","name":"X","nodeType":"info","tags":[],"role":` + tc.role + `,"isRunnable":` + tc.runnable + `,"content":"b","updatedAt":"2026-06-11T00:00:00Z"}`
			calls := 0
			gql, captured := captureGraphQLFunc(t, func(op string) string {
				switch op {
				case "ResolveUrn":
					return resolveNodeJSON
				case "GetNode":
					return `{"data":{"node":` + detail + `}}`
				}
				if op == tc.op {
					calls++
					return `{"errors":[{"message":"governed clear refused","extensions":{"code":"ROLE_GOVERNED"}}]}`
				}
				return ""
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"node", "update", nodeURN, "--role", "", "--server", gql.URL})
			err := root.Execute()
			if exitCodeFor(err) != exitcode.Usage || calls != 1 || !strings.Contains(err.Error(), "governed clear refused") {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
			for _, op := range []string{"UpdateNode", "UpdateNodeClearingRole"} {
				if _, ok := captured[op]; ok {
					t.Fatalf("fallback %s", op)
				}
			}
		})
	}
}

// @copilot on #615: `node add` without --role must not send `role: null` on the
// wire. The doors carried the omitempty directive and the GENERIC create did
// not, so a plain `node add` asserted a null the caller never expressed. Benign
// for a create today — but the whole point of this repo's omitempty annotations
// is that a nil pointer is never serialized as null, because the server reads
// omitted and null differently elsewhere.
func TestNodeAddOmittedRoleIsNotSent(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateNode": `{"data":{"createNode":` + nodeJSON + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "add", "-m", "acme.com::kb", "--loc", "x:y",
		"--name", "X", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars struct {
		Input map[string]any `json:"input"`
	}
	_ = json.Unmarshal(captured["CreateNode"], &vars)
	if _, present := vars.Input["role"]; present {
		t.Errorf("omitted --role must not reach the wire: %v", vars.Input["role"])
	}
}

// A historical EMPTY role matches no kind. Current writers normalize blanks
// to null, but the human view of a legacy stored value
// must SHOW it rather than hiding it alongside null (@copilot on #615): the one
// node a reader most needs to notice would otherwise look ordinary.
func TestNodeGetShowsAnEmptyRoleAsOdd(t *testing.T) {
	empty := `{"id":"n1","memoryId":"mem1","loc":"findings:x","name":"X","description":null,
		"abstract":null,"nodeType":"info","tags":[],"role":"","isRunnable":false,
		"content":"b","seq":null,"createdAt":"2026-06-10T00:00:00Z","updatedAt":"2026-06-11T00:00:00Z",
		"outgoingEdges":[],"incomingEdges":[]}`
	gql := fakeGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + empty + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", nodeURN, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.String(), "matches no kind") {
		t.Errorf("an empty role must be visible and flagged as odd:\n%s", out.String())
	}
}
