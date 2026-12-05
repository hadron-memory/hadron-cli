package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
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

// cli#3668: the second call site renders the same scoped wording for an empty
// report, and the committed create+install is still reported as successful.
func TestAgentCreateInstallIntoEmptyGrantReportIsScoped(t *testing.T) {
	got := runAgentCreateInstallInto3377(t, installEmptyGrantReportResp3377, false)
	assertScopedEmptyInstallReport3668(t, got)
	if !strings.Contains(got, "acme.com") || strings.Contains(strings.ToLower(got), "fail") {
		t.Errorf("install must still be reported as successful:\n%s", got)
	}
}

func TestAgentCreateInstallIntoReportsGrantRequests(t *testing.T) {
	got := runAgentCreateInstallInto3377(t, installGrantReportResp3377, false)
	for _, want := range []string{
		"grant requests: 1 written, 1 already pending, 1 skipped",
		// The count line already contains "already pending", so the phrase,
		// not the bare word, pins the FIT wording (the review of c1d15b0b).
		"grnt1", "TERMS_INVALID", "written (pending",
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

// A refused report must not undo or obscure a finished create+install (the
// review of c1d15b0b, Jerry P2-3 and QA F1): the agent exists and is installed,
// so both lines print first and the error is about the report only — never a
// create-to-retry instruction (that would make a second agent).
func TestAgentCreateInstallIntoRefusedReportKeepsCreatedAndInstalled(t *testing.T) {
	missing := `{"data":{"installAgentIntoApp":{"appAgent":{` + appAgentRow3377 + `}}}}`
	unknown := `{"data":{"installAgentIntoApp":{"appAgent":{` + appAgentRow3377 + `},
		"grantRequests":{"written":[],"alreadyPending":[],"skipped":[{"reason":"SOMETHING_NEW","requestNodeId":"nodX"}]}}}}`
	for _, tc := range []struct {
		name string
		resp string
		want string
	}{
		{"absent report", missing, "grant-requests report"},
		{"unknown skip reason", unknown, "SOMETHING_NEW"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gql, _ := captureGraphQL(t, map[string]string{
				"CreateAgent":         `{"data":{"createAgent":` + agentJSON + `}}`,
				"InstallAgentIntoApp": tc.resp,
			})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"agent", "create", "--org", "acme.com", "--name", "Support Bot",
				"--install-into", "hrn:app:acme.com:eng-team", "--server", gql.URL})
			err := root.Execute()
			if err == nil {
				t.Fatal("a refused report must still fail the command")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error must name the report problem (%q): %v", tc.want, err)
			}
			if code := exitCodeFor(err); code != exitcode.Error {
				t.Errorf("exit code = %d, want Error", code)
			}
			got := out.String()
			for _, line := range []string{
				"✓ created agent ",
				"✓ installed into hrn:app:acme.com:eng-team",
			} {
				if !strings.Contains(got, line) {
					t.Errorf("missing %q (a refused report must not hide a finished create+install):\n%s", line, got)
				}
			}
			if strings.Contains(got, "grant requests:") {
				t.Errorf("a refused report must not render buckets: %s", got)
			}
			if strings.Contains(err.Error(), "agent create") {
				t.Errorf("the error must not invite a create-to-retry: %v", err)
			}
		})
	}
}
