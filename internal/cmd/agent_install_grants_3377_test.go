package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// cli#3377: `agent create --install-into` runs the same installAgentIntoApp
// mutation, so it reports the same grant-requests result — the FIT constraint
// is that ONLY installAgentIntoApp reports (the other install paths write
// pending grants silently, hadron-server#5525), which is why this command and
// `app agent add` are the two surfaces that carry it.

func runAgentCreateInstallInto3377(t *testing.T, installResp string, jsonMode bool) string {
	t.Helper()
	gql, _ := captureGraphQL(t, map[string]string{
		"CreateAgent":         `{"data":{"createAgent":` + agentJSON + `}}`,
		"InstallAgentIntoApp": installResp,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	args := []string{"agent", "create", "--org", "acme.com", "--name", "Support Bot",
		"--install-into", "hrn:app:acme.com:eng-team", "--server", gql.URL}
	if jsonMode {
		args = append(args, "--json")
	}
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	return out.String()
}

func TestAgentCreateInstallIntoReportsGrantRequests(t *testing.T) {
	got := runAgentCreateInstallInto3377(t, installGrantReportResp3377, false)
	for _, want := range []string{
		"grant requests: 1 written, 1 already pending, 1 skipped",
		"grnt1", "TERMS_INVALID", "pending",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
}

// The report rides inside the additive `install` object: present when the
// install ran, with the same bucket arrays (empty ones included) as
// `app agent add`.
func TestAgentCreateInstallIntoGrantRequestsJSON(t *testing.T) {
	out := runAgentCreateInstallInto3377(t, installEmptyGrantReportResp3377, true)
	var dto struct {
		Install *struct {
			Status        string `json:"status"`
			GrantRequests struct {
				Written        []json.RawMessage `json:"written"`
				AlreadyPending []json.RawMessage `json:"alreadyPending"`
				Skipped        []json.RawMessage `json:"skipped"`
			} `json:"grantRequests"`
		} `json:"install"`
	}
	if err := json.Unmarshal([]byte(out), &dto); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, out)
	}
	if dto.Install == nil || dto.Install.Status != "installed" {
		t.Fatalf("install object: %s", out)
	}
	r := dto.Install.GrantRequests
	if r.Written == nil || r.AlreadyPending == nil || r.Skipped == nil {
		t.Errorf("empty buckets must be [], not null: %s", out)
	}
}
