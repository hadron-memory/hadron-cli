package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

func TestNodeApprovePinsTheRevisionAndKeepsTheServerReceipt(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ResolveUrn":  resolveNodeJSON,
		"ApproveNode": `{"data":{"approveNode":{"nodeId":"n1","urn":"hrn:node:acme.com:kb:findings:flaky-ci","loc":"findings:flaky-ci","approval":{"revision":4,"approvedAt":"2026-10-01T23:00:00Z","approvedBy":{"handle":"ada","urn":"hrn:user:ada"},"approvedByInfo":null,"hash":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "approve", nodeURN, "--revision", "4", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var vars struct {
		NodeRef  string `json:"nodeRef"`
		Revision *int   `json:"revision"`
	}
	if err := json.Unmarshal(captured["ApproveNode"], &vars); err != nil {
		t.Fatal(err)
	}
	if vars.NodeRef != "n1" || vars.Revision == nil || *vars.Revision != 4 {
		t.Errorf("approve variables = %+v", vars)
	}
	var dto struct {
		Approval struct {
			Revision   int    `json:"revision"`
			ApprovedAt string `json:"approvedAt"`
			Hash       string `json:"hash"`
			ApprovedBy struct {
				Handle string `json:"handle"`
			} `json:"approvedBy"`
		} `json:"approval"`
	}
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.Approval.Revision != 4 || dto.Approval.ApprovedBy.Handle != "ada" || len(dto.Approval.Hash) != 64 {
		t.Errorf("approval receipt = %+v", dto)
	}
}

func TestMemoryApproveAllSendsMemoryAndReturnsCompleteReceipt(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"ApproveMemoryNodes": `{"data":{"approveMemoryNodes":{"approvedCount":1,"alreadyApprovedCount":2,"skippedPlaceholders":["cor:next"],"approved":[{"nodeId":"n1","urn":"hrn:node:acme.com:kb:cor:one","loc":"cor:one","approval":{"revision":3,"approvedAt":"2026-10-01T23:00:00Z","approvedBy":null,"approvedByInfo":"app:abc","hash":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}]}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "approve-all", "-m", "acme.com::kb", "--yes", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var vars struct {
		MemoryRef string `json:"memoryRef"`
	}
	if err := json.Unmarshal(captured["ApproveMemoryNodes"], &vars); err != nil {
		t.Fatal(err)
	}
	if vars.MemoryRef != "hrn:mem:acme.com:kb" {
		t.Errorf("memoryRef = %q", vars.MemoryRef)
	}
	var dto struct {
		ApprovedCount        int `json:"approvedCount"`
		AlreadyApprovedCount int `json:"alreadyApprovedCount"`
		Approved             []struct {
			Approval struct {
				ApprovedByInfo *string `json:"approvedByInfo"`
			} `json:"approval"`
		} `json:"approved"`
		SkippedPlaceholders []string `json:"skippedPlaceholders"`
	}
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.ApprovedCount != 1 || dto.AlreadyApprovedCount != 2 || len(dto.Approved) != 1 || len(dto.SkippedPlaceholders) != 1 {
		t.Errorf("bulk approval receipt = %+v", dto)
	}
	if dto.Approved[0].Approval.ApprovedByInfo == nil || *dto.Approved[0].Approval.ApprovedByInfo != "app:abc" {
		t.Errorf("non-user approver lost: %+v", dto.Approved[0])
	}
}

func TestNodeVerifyKeepsSupersededSeparateFromTampered(t *testing.T) {
	for _, tc := range []struct {
		state string
		code  int
	}{
		{"INTACT", 0}, {"SUPERSEDED", exitcode.Conflict}, {"TAMPERED", exitcode.Conflict}, {"NOT_APPROVED", exitcode.Conflict},
	} {
		t.Run(tc.state, func(t *testing.T) {
			gql := fakeGraphQL(t, map[string]string{
				"ResolveUrn": resolveNodeJSON,
				"VerifyNode": `{"data":{"verifyNode":{"nodeId":"n1","urn":"hrn:node:acme.com:kb:findings:flaky-ci","loc":"findings:flaky-ci","state":"` + tc.state + `","revision":5,"approvedRevision":4,"expectedHash":"aaaa","actualHash":"bbbb"}}}`,
			})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"node", "verify", nodeURN, "--json", "--server", gql.URL})
			if got := exitCodeFor(root.Execute()); got != tc.code {
				t.Errorf("exit = %d, want %d", got, tc.code)
			}
			var dto struct {
				State string `json:"state"`
			}
			if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
				t.Fatal(err)
			}
			if dto.State != tc.state {
				t.Errorf("server state = %q, want %q", dto.State, tc.state)
			}
		})
	}
}

func TestNodeGetKeepsApprovalFromAfterProbe(t *testing.T) {
	probes := 0
	gql, _ := captureGraphQLFunc(t, func(op string) string {
		switch op {
		case "ResolveUrn":
			return resolveNodeJSON
		case "GetNode":
			return `{"data":{"node":` + nodeDetailJSON + `}}`
		case "NodeLiveRevisionsApproved":
			probes++
			state := `{"state":"NOT_APPROVED","approval":null}`
			if probes == 2 {
				state = `{"state":"APPROVED","approval":{"revision":4,"approvedAt":"2026-10-01T23:00:00Z","approvedBy":null,"approvedByInfo":"app:abc","hash":"aaaa"}}`
			}
			return `{"data":{"nodeBatch":{"truncated":false,"omitted":[],"unavailable":[],"nodes":[{"id":"n1","revision":4,"authorship":null,"contentValidation":null,"approvalStatus":` + state + `}]}}}`
		}
		return ""
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "get", nodeURN, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if probes != 2 {
		t.Fatalf("approval probes = %d, want 2", probes)
	}
	var dto struct {
		Revision       *int `json:"revision"`
		ApprovalStatus struct {
			State    string `json:"state"`
			Approval struct {
				Revision int `json:"revision"`
			} `json:"approval"`
		} `json:"approvalStatus"`
	}
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.Revision == nil || *dto.Revision != 4 || dto.ApprovalStatus.State != "APPROVED" || dto.ApprovalStatus.Approval.Revision != 4 {
		t.Errorf("after-probe approval not paired with node: %+v", dto)
	}
}

// hadron-cli#895: APPROVED covers the last content revision, so a metadata-only
// edit leaves a node APPROVED/INTACT at a revision newer than the approval's.
// The text must not present the approval's revision as the current one, and
// the wire fields stay exactly as the server sent them.
func TestNodeVerifyIntactWithOlderApprovalRevision(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"ResolveUrn": resolveNodeJSON,
		"VerifyNode": `{"data":{"verifyNode":{"nodeId":"n1","urn":"hrn:node:acme.com:kb:findings:flaky-ci","loc":"findings:flaky-ci","state":"INTACT","revision":5,"approvedRevision":2,"expectedHash":"aaaa","actualHash":"aaaa"}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "verify", nodeURN, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("INTACT must exit 0: %v", err)
	}
	got := out.String()
	for _, want := range []string{"INTACT (revision 5)", "approval recorded at revision: 2"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q missing %q", got, want)
		}
	}
	if strings.Contains(got, "approved revision:") {
		t.Errorf("old label survived: %q", got)
	}

	f, out = testFactory(t)
	root = NewRootCmd(f)
	root.SetArgs([]string{"node", "verify", nodeURN, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var dto struct {
		State            string `json:"state"`
		Revision         int    `json:"revision"`
		ApprovedRevision *int   `json:"approvedRevision"`
	}
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.State != "INTACT" || dto.Revision != 5 || dto.ApprovedRevision == nil || *dto.ApprovedRevision != 2 {
		t.Errorf("wire fields moved: %+v", dto)
	}
}

func TestApprovalHelpDescribesContentNotRevision(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"node", "verify", "--help"}, "metadata-only"},
		{[]string{"node", "approve", "--help"}, "metadata-only"},
		{[]string{"spec", "list", "--help"}, "title, abstract or content changed"},
	} {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(tc.args)
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("%v help lacks %q", tc.args, tc.want)
		}
	}
}
