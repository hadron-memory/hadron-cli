package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// cli#3377 (hadron-server#5526, issue #4175): Grant.requestedByAgentId is the
// agent whose grant request an install copied into the grant — its OWN
// requester kind, never merged with requestedByUserId/WorkerId/SessionId, and
// null on every person, worker, session or run request. Pinned both ways on
// the worker listing and the manager listing.

const workerGrantAgentRequested3377 = `{"id":"g9","action":"node.read","values":null,"holderKind":"WORKER",
	"holderId":"wkr1","startsAt":null,"expiresAt":null,"maxUses":null,"useCount":0,"reason":"install copy",
	"createdAt":"created","activatedAt":null,"revokedAt":null,"allows":false,"state":"PENDING",
	"requestedByAgentId":"agt9"}`

const workerGrantPersonRequested3377 = `{"id":"g10","action":"node.read","values":null,"holderKind":"WORKER",
	"holderId":"wkr1","startsAt":null,"expiresAt":null,"maxUses":null,"useCount":0,"reason":"asked directly",
	"createdAt":"created","activatedAt":null,"revokedAt":null,"allows":false,"state":"PENDING",
	"requestedByAgentId":null}`

func TestTeamGrantListShowsAgentProvenance(t *testing.T) {
	page := `{"data":{"grants":{"items":[` + workerGrantAgentRequested3377 + `,` + workerGrantPersonRequested3377 + `],"total":2}}}`
	// Text: the agent id shows in its own column, a dash when the request
	// came from a person, worker, session or run.
	_, out, err := runTeamTask(t, map[string]string{"TeamGrants": page}, "team", "grant", "list", "--limit", "20")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "REQUESTED BY AGENT") {
		t.Errorf("the provenance needs its own column:\n%s", out)
	}
	if !strings.Contains(out, "agt9") {
		t.Errorf("agent-requested provenance must show when set:\n%s", out)
	}
	// JSON: the additive key carries the value set, null when not.
	_, jout, err := runTeamTask(t, map[string]string{"TeamGrants": page}, "team", "grant", "list", "--limit", "20", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var page2 struct {
		Items []struct {
			ID                 string  `json:"id"`
			RequestedByAgentID *string `json:"requestedByAgentId"`
		} `json:"items"`
	}
	if e := json.Unmarshal([]byte(jout), &page2); e != nil {
		t.Fatal(e)
	}
	if len(page2.Items) != 2 {
		t.Fatal(jout)
	}
	if page2.Items[0].RequestedByAgentID == nil || *page2.Items[0].RequestedByAgentID != "agt9" {
		t.Errorf("requestedByAgentId must carry the agent id when set: %s", jout)
	}
	if page2.Items[1].RequestedByAgentID != nil {
		t.Errorf("requestedByAgentId must be null on a person/worker/session/run request: %s", jout)
	}
}

func TestTeamGrantGetShowsAgentProvenance(t *testing.T) {
	for _, tc := range []struct {
		name, fixture, wantLine string
	}{
		{"agent", workerGrantAgentRequested3377, "requestedByAgentId: agt9"},
		{"not-agent", workerGrantPersonRequested3377, "requestedByAgentId: —"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, out, err := runTeamTask(t, map[string]string{"TeamGrant": `{"data":{"grant":` + tc.fixture + `}}`}, "team", "grant", "get", "g9")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, tc.wantLine) {
				t.Fatalf("want %q:\n%s", tc.wantLine, out)
			}
		})
	}
}

// The manager reads an App's grants through GrantManagerFields, which already
// carries requestedByUserId/WorkerId/SessionId — the agent is the fourth
// requester kind there, its own column, never folded into requestedBy.userId.
func TestTeamGrantAppListShowsAgentProvenance(t *testing.T) {
	item := `{"id":"g9","appId":"capp1","action":"node.read","values":null,"holderKind":"WORKER","holderId":"wkr1",
		"issuerUserId":null,"requestedByUserId":null,"requestedByWorkerId":null,"requestedBySessionId":null,
		"requestedByAgentId":"agt9","startsAt":null,"expiresAt":null,"maxUses":null,"useCount":0,"reason":"install copy",
		"createdAt":"created","activatedAt":null,"revokedAt":null,"revokedByUserId":null,"holderDepartedAt":null,
		"allows":false,"state":"PENDING"}`
	page := `{"data":{"appGrants":{"items":[` + item + `],"total":1}}}`
	_, out, err := runTeamTask(t, map[string]string{"TeamAppGrants": page}, "team", "grant", "app-list", "acme.com:eng")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "agt9") || !strings.Contains(out, "REQUESTED BY AGENT") {
		t.Errorf("the manager listing must show agent provenance in its own column:\n%s", out)
	}
	_, jout, err := runTeamTask(t, map[string]string{"TeamAppGrants": page}, "team", "grant", "app-list", "acme.com:eng", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var dto struct {
		Items []struct {
			RequestedByAgentID *string `json:"requestedByAgentId"`
		} `json:"items"`
	}
	if e := json.Unmarshal([]byte(jout), &dto); e != nil {
		t.Fatal(e)
	}
	if len(dto.Items) != 1 || dto.Items[0].RequestedByAgentID == nil || *dto.Items[0].RequestedByAgentID != "agt9" {
		t.Errorf("additive requestedByAgentId key on the manager DTO: %s", jout)
	}
}
