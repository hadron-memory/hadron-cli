package cmd

import (
	"encoding/json"
	"strings"
	"testing"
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
			worker := strings.Replace(profileWorkerJSON, `"agentId":"agt1"`, `"agentId":"agt1","agent":`+tc.agent, 1)
			out, _, err := runWorkerGet(t, worker, profileNames, profileHexID)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, tc.line) {
				t.Errorf("agent line missing %q in %s", tc.line, out)
			}
			out, _, err = runWorkerGet(t, worker, profileNames, profileHexID, "--json")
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
