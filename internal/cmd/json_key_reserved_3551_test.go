package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3551: hadron-server#5760 refuses a __proto__ key at any depth in JSON a memory, node, edge or task
// write sends, as JSON_KEY_RESERVED. It is caller input, like its sibling PROPERTIES_KEY_RESERVED, so it exits 2
// (usage), not the default 1. The server's message already starts with the key's path; the CLI prints it unchanged
// (the error text contract, cli#2739) and does not render extensions.path a second time.

const jsonKeyReservedPath3551 = "data.list[1].__proto__"

const jsonKeyReservedRefusal3551 = `{"errors":[{"message":"` + jsonKeyReservedPath3551 +
	`: the key __proto__ cannot be stored. Nothing was changed.","extensions":{"code":"JSON_KEY_RESERVED","path":"` +
	jsonKeyReservedPath3551 + `"}}],"data":null}`

// run3551 runs `node update --data` (a writer that sends caller JSON) against a fake whose UpdateNode is refused
// with JSON_KEY_RESERVED, and returns the exit code, stdout and stderr.
func run3551(t *testing.T, extra ...string) (int, string, string) {
	t.Helper()
	gql := fakeGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"GetNode":    `{"data":{"node":` + nodeDetailJSON + `}}`,
		"UpdateNode": jsonKeyReservedRefusal3551,
	})
	f, out := testFactory(t)
	var stderr strings.Builder
	f.IOStreams.ErrOut = &stderr
	root := NewRootCmd(f)
	args := append([]string{"node", "update", nodeURN, "--data", `{"list":[0,{"__proto__":{"x":1}}]}`, "--server", gql.URL}, extra...)
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		t.Fatal("the JSON_KEY_RESERVED refusal must fail the command")
	}
	code := renderFailure(f, args, err)
	return code, out.String(), stderr.String()
}

// Pin A: the refusal exits 2 (usage). It fails when the mapping is removed (the default is exit 1).
// Pin B: stderr carries the key's path, from the server's message. It fails when the renderer drops or rewrites it.
func TestJSONKeyReservedIsUsage3551(t *testing.T) {
	code, _, stderr := run3551(t)
	if code != exitcode.Usage {
		t.Errorf("exit %d, want %d (usage)\n%s", code, exitcode.Usage, stderr)
	}
	if !strings.Contains(stderr, jsonKeyReservedPath3551) {
		t.Errorf("stderr must name the key's path %q\n%s", jsonKeyReservedPath3551, stderr)
	}
}

// Under --json the one failure envelope (on stdout: nothing else was written, cli#3521) carries exit 2 as its code
// and the server's message, path first, unchanged. No path key is added: the envelope keeps its shape.
func TestJSONKeyReservedJSONEnvelope3551(t *testing.T) {
	code, stdout, stderr := run3551(t, "--json")
	if code != exitcode.Usage {
		t.Errorf("exit %d, want %d (usage)\n%s%s", code, exitcode.Usage, stdout, stderr)
	}
	var env struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &env); err != nil || env.Error == nil {
		t.Fatalf("not one JSON error envelope on stdout: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	if env.Error["code"] != float64(exitcode.Usage) {
		t.Errorf("envelope code %v, want %d", env.Error["code"], exitcode.Usage)
	}
	want := jsonKeyReservedPath3551 + ": the key __proto__ cannot be stored. Nothing was changed."
	if env.Error["message"] != want {
		t.Errorf("envelope message %q, want the server's %q", env.Error["message"], want)
	}
	if _, ok := env.Error["path"]; ok {
		t.Errorf("the envelope must not gain a path key: %v", env.Error)
	}
}
