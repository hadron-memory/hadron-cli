package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
)

func TestWorkerGetAgentURN3479(t *testing.T) {
	for _, tc := range []struct {
		name, agent string
		want        any
		line        string
	}{
		{"served", `{"urn":"hrn:agent:acme.com:engineer"}`, "hrn:agent:acme.com:engineer", "agent: agt1 (hrn:agent:acme.com:engineer)"},
		{"withheld", `null`, nil, "agent: agt1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			names := strings.Replace(profileNames, `"appName":`, `"agent":`+tc.agent+`,"appName":`, 1)
			worker := profileWorkerJSON
			out, _, err := runWorkerGet(t, worker, names, profileHexID)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, tc.line) {
				t.Errorf("agent line missing %q in %s", tc.line, out)
			}
			out, _, err = runWorkerGet(t, worker, names, profileHexID, "--json")
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			if v, ok := got["agentUrn"]; !ok || v != tc.want {
				t.Errorf("agentUrn = %v (present %v), want %v", v, ok, tc.want)
			}
			if got["agentId"] != "agt1" {
				t.Errorf("agentId = %v", got["agentId"])
			}
		})
	}
}

// Both the ordinary profile read and its old-server fallback must request the
// gated server field, not compose an agent reference from worker data.
func TestWorkerGetAgentURNSelections3479(t *testing.T) {
	for _, query := range []string{gen.GetWorkerProfile_Operation, gen.GetWorkerAgentURN_Operation} {
		if !strings.Contains(query, "agent {\n\t\t\turn\n") {
			t.Errorf("agent.urn missing from operation: %s", query)
		}
	}
}

func TestWorkerGetAgentURNOldProfileServer3479(t *testing.T) {
	teamGitDir(t)
	gql, _ := captureGraphQLFunc(t, func(op string) string {
		switch op {
		case "GetWorker":
			return `{"data":{"worker":` + profileWorkerJSON + `}}`
		case "GetWorkerProfile":
			return oldServerNames
		case "GetWorkerAgentURN":
			return `{"data":{"worker":{"agent":{"urn":"hrn:agent:acme.com:engineer"}}}}`
		}
		return ""
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "worker", "get", profileHexID, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "agent: agt1 (hrn:agent:acme.com:engineer)") {
		t.Fatalf("missing agent URN: %s", out.String())
	}
}
