package cmd

import (
	"strings"
	"testing"
)

// A run of an App a person owns has no organization (hadron-server#5077): organizationId is null in --json and "-" in text,
// and a run with one keeps it (cli#3319, the 6def9f25 refresh made the field nullable).
func TestRunOrganizationIDIsNullForAPersonOwnedApp3319(t *testing.T) {
	personOwned := strings.Replace(appRunJSON, `"organizationId":"org1"`, `"organizationId":null`, 1)
	if got := string(runGetJSON(t, personOwned)["organizationId"]); got != "null" {
		t.Errorf("organizationId = %s, want null", got)
	}
	if h := runGetHuman(t, personOwned); !strings.Contains(h, "org -") {
		t.Errorf("text must show a dash for no organization:\n%s", h)
	}
	if got := string(runGetJSON(t, appRunJSON)["organizationId"]); got != `"org1"` {
		t.Errorf("organizationId = %s, want \"org1\"", got)
	}
	if h := runGetHuman(t, appRunJSON); !strings.Contains(h, "org org1") {
		t.Errorf("text must show the organization:\n%s", h)
	}
}
