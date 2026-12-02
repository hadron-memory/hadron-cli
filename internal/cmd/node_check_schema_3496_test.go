package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// cli#3496 — `node check-schema` reaches Query.checkNodeSchema (hadron-server#5736,
// cor:api:280:01): one node's conformance to its memory's declared schema. The
// status is the verdict; NOT_APPLICABLE is a check that did not run and is never
// worded as conforming.

const checkSchemaNodeID3496 = "0123456789abcdef0123456789abcdef"

func checkSchemaResponse3496(status, violation, reason string) string {
	q := func(s string) string {
		if s == "" {
			return "null"
		}
		return `"` + s + `"`
	}
	return `{"data":{"checkNodeSchema":{"nodeId":"` + checkSchemaNodeID3496 + `","nodeLoc":"specs:x","nodeUrn":"hrn:node:acme.com:kb:specs:x","status":"` + status + `","violation":` + q(violation) + `,"notApplicableReason":` + q(reason) + `}}}`
}

var checkSchemaAnswers3496 = map[string]string{
	"CONFORMS":                        checkSchemaResponse3496("CONFORMS", "", ""),
	"VIOLATES":                        checkSchemaResponse3496("VIOLATES", "field title is required", ""),
	"NOT_APPLICABLE/NO_MEMORY_SCHEMA": checkSchemaResponse3496("NOT_APPLICABLE", "", "NO_MEMORY_SCHEMA"),
	"NOT_APPLICABLE/NO_OBJECT_TYPE":   checkSchemaResponse3496("NOT_APPLICABLE", "", "NO_OBJECT_TYPE"),
}

func runCheckSchema3496(t *testing.T, stubs map[string]string, args ...string) (map[string]json.RawMessage, string, error) {
	t.Helper()
	srv, captured := captureGraphQL(t, stubs)
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append(append([]string{"node", "check-schema"}, args...), "--server", srv.URL))
	err := root.Execute()
	return captured, out.String(), err
}

// Acceptance 1: each status renders in text and --json; the request carries the
// node id; NOT_APPLICABLE never says the node conforms.
func TestNodeCheckSchemaRendersEveryStatus3496(t *testing.T) {
	for key, resp := range checkSchemaAnswers3496 {
		status, reason, _ := strings.Cut(key, "/")
		captured, text, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": resp}, checkSchemaNodeID3496)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		var vars struct {
			NodeRef string `json:"nodeRef"`
		}
		_ = json.Unmarshal(captured["NodeCheckSchema"], &vars)
		if vars.NodeRef != checkSchemaNodeID3496 {
			t.Errorf("%s: nodeRef = %q", key, vars.NodeRef)
		}
		if !strings.Contains(text, status) {
			t.Errorf("%s: status not shown: %q", key, text)
		}
		switch status {
		case "VIOLATES":
			if !strings.Contains(text, "field title is required") {
				t.Errorf("violation sentence missing: %q", text)
			}
		case "NOT_APPLICABLE":
			low := strings.ToLower(text)
			if strings.Contains(text, "CONFORMS") || strings.Contains(low, " conforms") || !strings.Contains(low, "not a pass") || !strings.Contains(text, reason) {
				t.Errorf("%s: must say the check did not run and never that the node conforms: %q", key, text)
			}
		}

		_, js, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": resp}, checkSchemaNodeID3496, "--json")
		if err != nil {
			t.Fatal(err)
		}
		var dto map[string]any
		if err := json.Unmarshal([]byte(js), &dto); err != nil {
			t.Fatalf("%s: not JSON: %v\n%s", key, err, js)
		}
		if dto["status"] != status || dto["nodeLoc"] != "specs:x" || dto["nodeId"] != checkSchemaNodeID3496 {
			t.Errorf("%s: dto = %s", key, js)
		}
		for _, k := range []string{"violation", "notApplicableReason", "nodeUrn"} {
			if _, ok := dto[k]; !ok {
				t.Errorf("%s: %s missing from --json (null expected, not absent)", key, k)
			}
		}
		wantReason := any(nil)
		if reason != "" {
			wantReason = reason
		}
		if dto["notApplicableReason"] != wantReason {
			t.Errorf("%s: notApplicableReason = %v", key, dto["notApplicableReason"])
		}
	}
}

// Acceptance 2: --fail-on-violation exits 5 for VIOLATES and 0 for the others.
func TestNodeCheckSchemaFailOnViolation3496(t *testing.T) {
	for key, resp := range checkSchemaAnswers3496 {
		_, _, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": resp}, checkSchemaNodeID3496, "--fail-on-violation")
		want := 0
		if key == "VIOLATES" {
			want = 5
		}
		if got := exitCodeFor(err); got != want {
			t.Errorf("%s with --fail-on-violation: exit %d, want %d (err=%v)", key, got, want, err)
		}
		// Without the flag every answer is exit 0.
		if _, _, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": resp}, checkSchemaNodeID3496); err != nil {
			t.Errorf("%s without the flag: %v", key, err)
		}
	}
}

// Acceptance 3: NODE_NOT_FOUND exits 4 with the server's sentence.
func TestNodeCheckSchemaNotFound3496(t *testing.T) {
	_, _, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": `{"errors":[{"message":"Node not found","extensions":{"code":"NODE_NOT_FOUND"}}]}`}, checkSchemaNodeID3496)
	if err == nil || exitCodeFor(err) != 4 || !strings.Contains(err.Error(), "Node not found") {
		t.Fatalf("err=%v exit=%d, want exit 4 carrying the server's sentence", err, exitCodeFor(err))
	}
}

// Acceptance 4: an older server (no such query) is reported as schema skew and
// validateMemory is never called, so there is no whole-memory fallback.
func TestNodeCheckSchemaOlderServerIsSkewNoFallback3496(t *testing.T) {
	skew := `{"errors":[{"message":"Cannot query field \"checkNodeSchema\" on type \"Query\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	captured, _, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": skew, "ValidateMemory": `{"data":{"validateMemory":null}}`}, checkSchemaNodeID3496)
	if err == nil || exitCodeFor(err) != 2 || !strings.Contains(err.Error(), "out of sync") {
		t.Fatalf("err=%v exit=%d, want schema skew (exit 2)", err, exitCodeFor(err))
	}
	if _, called := captured["ValidateMemory"]; called {
		t.Fatal("validateMemory was called: there must be no whole-memory fallback")
	}
}

// A status this CLI does not know is shown as sent and never as conforming.
func TestNodeCheckSchemaUnknownStatusIsNotConforming3496(t *testing.T) {
	_, text, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": checkSchemaResponse3496("SOMETHING_NEW", "", "")}, checkSchemaNodeID3496)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "SOMETHING_NEW") || strings.Contains(text, "CONFORMS:") || strings.Contains(strings.ToLower(text), "conforms to") {
		t.Fatalf("unknown status must not read as conforming: %q", text)
	}
}

// A bare loc needs -m (refused before any request).
func TestNodeCheckSchemaBareLocNeedsMemory3496(t *testing.T) {
	captured, _, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": checkSchemaAnswers3496["CONFORMS"]}, "specs:x")
	if err == nil || exitCodeFor(err) != 2 {
		t.Fatalf("bare loc without -m: err=%v exit=%d, want usage (2)", err, exitCodeFor(err))
	}
	if _, sent := captured["NodeCheckSchema"]; sent {
		t.Fatal("a request was sent for a refused ref")
	}
}

// A node URN (and a bare loc with -m) resolves to the node id the query is sent with.
func TestNodeCheckSchemaResolvesURNAndMemoryLoc3496(t *testing.T) {
	stubs := map[string]string{"ResolveUrn": resolveNodeJSON, "NodeCheckSchema": checkSchemaAnswers3496["CONFORMS"], "ResolveMemory": `{"data":{"memoryByRef":{"id":"mem1"}}}`}
	for _, args := range [][]string{{"hrn:node:acme.com:kb:specs:x"}, {"specs:x", "-m", "hrn:mem:acme.com:kb"}} {
		captured, _, err := runCheckSchema3496(t, stubs, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var vars struct {
			NodeRef string `json:"nodeRef"`
		}
		_ = json.Unmarshal(captured["NodeCheckSchema"], &vars)
		if vars.NodeRef != "n1" {
			t.Errorf("%v: nodeRef = %q, want the resolved id n1", args, vars.NodeRef)
		}
	}
}

// A null verdict with no error is a broken answer: a loud exit 1, never a panic,
// a pass or a not-found.
func TestNodeCheckSchemaNullPayloadIsLoud3496(t *testing.T) {
	_, text, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": `{"data":{"checkNodeSchema":null}}`}, checkSchemaNodeID3496)
	if err == nil || exitCodeFor(err) != 1 || strings.Contains(text, "CONFORMS") {
		t.Fatalf("err=%v exit=%d out=%q, want exit 1 and no verdict", err, exitCodeFor(err), text)
	}
}

// Under --fail-on-violation an unknown status fails closed (exit 1, never 0 or 5);
// without the flag it is still an answer that exits 0, and with --json the
// status is passed through verbatim.
func TestNodeCheckSchemaUnknownStatusFailsClosed3496(t *testing.T) {
	resp := checkSchemaResponse3496("SOMETHING_NEW", "", "")
	_, _, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": resp}, checkSchemaNodeID3496, "--fail-on-violation")
	if err == nil || exitCodeFor(err) != 1 {
		t.Fatalf("err=%v exit=%d, want exit 1", err, exitCodeFor(err))
	}
	_, js, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": resp}, checkSchemaNodeID3496, "--json", "--fail-on-violation")
	if err == nil || !strings.Contains(js, `"SOMETHING_NEW"`) {
		t.Fatalf("--json: err=%v out=%q", err, js)
	}
	if _, _, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": resp}, checkSchemaNodeID3496); err != nil {
		t.Fatalf("without the flag an unknown status is still an answer: %v", err)
	}
}

// --json with --fail-on-violation still prints the DTO, then exits 5 on VIOLATES;
// terminal escapes in the server's sentence are neutralised in the text form.
func TestNodeCheckSchemaJSONWithFlagAndControlChars3496(t *testing.T) {
	_, js, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": checkSchemaAnswers3496["VIOLATES"]}, checkSchemaNodeID3496, "--json", "--fail-on-violation")
	if exitCodeFor(err) != 5 || !strings.Contains(js, `"status": "VIOLATES"`) && !strings.Contains(js, `"status":"VIOLATES"`) {
		t.Fatalf("err=%v exit=%d out=%q", err, exitCodeFor(err), js)
	}
	esc := checkSchemaResponse3496("VIOLATES", `bad\u001b[31mred`, "")
	_, text, err := runCheckSchema3496(t, map[string]string{"NodeCheckSchema": esc}, checkSchemaNodeID3496)
	if err != nil || strings.ContainsRune(text, 0x1b) {
		t.Fatalf("err=%v: an escape reached the terminal: %q", err, text)
	}
}
