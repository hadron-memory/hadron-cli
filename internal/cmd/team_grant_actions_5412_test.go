package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// server#5412 (hrn:node:hadronmemory.com:specs:cor:acl:140:09), carried by the
// schema refresh #3324: GrantActionParameter.optional — true when a grant may
// leave the parameter's key out of its values. It must pass through to --json
// unchanged and render as "(optional)" beside name:kind in the table, before
// "(no wildcard)" when a parameter carries both markers; a parameter with
// neither marker renders bare.
func TestTeamGrantActions5412OptionalParameter(t *testing.T) {
	four := `{"name":"schedule.create","parameters":[{"name":"agent","type":"agent-ref","refusesWildcard":true},{"name":"memory","type":"memory-ref","optional":true},{"name":"reason","type":"text","optional":true,"refusesWildcard":true},{"name":"prefix","type":"node-ref"}],"tool":null,"enforcement":"AUDITED","issuerRule":"app-manager","source":"PLATFORM"}`
	page := map[string]string{"GrantActions": `{"data":{"grantActions":{"items":[` + four + `],"total":1}}}`}
	_, out, _, err := runActions1996(t, false, page, "team", "grant", "actions", "--app", "a1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "agent:agent-ref (no wildcard)") {
		t.Errorf("a required, wildcard-refused param keeps its marker: %s", out)
	}
	if strings.Contains(out, "prefix:node-ref (") {
		t.Errorf("a param with neither marker must render bare: %s", out)
	}
	if !strings.Contains(out, "memory:memory-ref (optional)") {
		t.Errorf("an optional param must be marked: %s", out)
	}
	if !strings.Contains(out, "reason:text (optional) (no wildcard)") {
		t.Errorf("a param with both markers renders optional first: %s", out)
	}
	_, jout, _, err := runActions1996(t, false, page, "team", "grant", "actions", "--app", "a1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var dto struct {
		Items []struct {
			Parameters []struct {
				Name     string `json:"name"`
				Optional bool   `json:"optional"`
			} `json:"parameters"`
		} `json:"items"`
	}
	if e := json.Unmarshal([]byte(jout), &dto); e != nil {
		t.Fatal(e)
	}
	if len(dto.Items) != 1 || len(dto.Items[0].Parameters) != 4 {
		t.Fatalf("json = %s", jout)
	}
	byName := map[string]bool{}
	for _, p := range dto.Items[0].Parameters {
		byName[p.Name] = p.Optional
	}
	if byName["agent"] || byName["prefix"] {
		t.Errorf("optional must default false when unset: %s", jout)
	}
	if !byName["memory"] || !byName["reason"] {
		t.Errorf("optional=true must pass through: %s", jout)
	}
}
