package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// --holder app is how the App holds a memory.read grant: the server wants the App's id as holderRef, so a root:slug is read once.
func TestTeamGrantCreateHolderApp3319(t *testing.T) {
	grant := strings.Replace(managerGrant1846, `"holderKind":"WORKER"`, `"holderKind":"APP"`, 1)
	resp := map[string]string{
		"TeamAppIdentity": `{"data":{"app":{"id":"capp1","urn":"hrn:app:acme.com:eng","name":"Eng"}}}`,
		"TeamCreateGrant": `{"data":{"createGrant":` + grant + `}}`,
	}
	args := []string{"team", "grant", "create", "--app", "acme.com:eng", "--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app"}
	calls, _, _, err := runManage1846(t, resp, args...)
	if err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 || (*calls)[0].Op != "TeamAppIdentity" || (*calls)[1].Op != "TeamCreateGrant" {
		t.Fatalf("calls %+v", *calls)
	}
	var vars struct {
		Input map[string]json.RawMessage `json:"input"`
	}
	_ = json.Unmarshal((*calls)[1].RawVars, &vars)
	if string(vars.Input["holderKind"]) != `"APP"` || string(vars.Input["holderRef"]) != `"capp1"` || string(vars.Input["appRef"]) != `"acme.com:eng"` {
		t.Errorf("input %v", vars.Input)
	}

	// An App id needs no lookup, and a given --holder-id is sent as is.
	calls, _, _, err = runManage1846(t, resp, "team", "grant", "create", "--app", "capp100000000000000000000", "--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app")
	if err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].Op != "TeamCreateGrant" {
		t.Errorf("an App id is not looked up: %+v", *calls)
	}
}

func TestTeamGrantCreateHolderAppUnknownApp3319(t *testing.T) {
	calls, _, _, err := runManage1846(t, map[string]string{"TeamAppIdentity": `{"data":{"app":null}}`},
		"team", "grant", "create", "--app", "acme.com:none", "--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app")
	if err == nil || exitCodeFor(err) != exitcode.NotFound {
		t.Fatalf("want exit 4, got %v", err)
	}
	for _, c := range *calls {
		if c.Op == "TeamCreateGrant" {
			t.Error("nothing is created for an App that is not found")
		}
	}
}

func TestTeamGrantCreateWorkerStillNeedsHolderID3319(t *testing.T) {
	calls, _, _, err := runManage1846(t, nil, "team", "grant", "create", "--app", "acme.com:eng", "--action", "node.read", "--values", `{"a":1}`, "--reason", "r", "--holder", "agent")
	if err == nil || exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 {
		t.Fatalf("want a usage refusal before any request: %v %+v", err, *calls)
	}
}

func TestTeamGrantCreateHolderAppRefusesAnEmptyHolderID3319(t *testing.T) {
	calls, _, _, err := runManage1846(t, nil, "team", "grant", "create", "--app", "acme.com:eng", "--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app", "--holder-id", "")
	if err == nil || exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 {
		t.Fatalf("want a usage refusal before any request: %v %+v", err, *calls)
	}
}
