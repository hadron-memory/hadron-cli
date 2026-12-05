package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3377 (hadron-server#5526, issue #4175, cor:acl:140:01): an install must
// say what it did with the Agent's grant requests. A request allows nothing
// until a person signs the grant, so an installer who skips this report
// silently loses the Agent's requested capabilities.

const appAgentRow3377 = `"createdAt":"2026-08-14T00:00:00Z",
		"agent":{"id":"agt1","urn":"hrn:agent:acme.com:iris","name":"Iris","personaRole":"backend-engineer"},
		"app":{"id":"capp100000000000000000000","urn":"hrn:app:acme.com:eng-team","name":"Eng Team"}`

const installGrantReportResp3377 = `{"data":{"installAgentIntoApp":{"appAgent":{` + appAgentRow3377 + `},
	"grantRequests":{
		"written":[{"grantId":"grnt1","requestNodeId":"nod1"}],
		"alreadyPending":[{"grantId":"grnt2","requestNodeId":"nod2"}],
		"skipped":[{"reason":"TERMS_INVALID","requestNodeId":"nod3"}]}}}}`

const installEmptyGrantReportResp3377 = `{"data":{"installAgentIntoApp":{"appAgent":{` + appAgentRow3377 + `},
	"grantRequests":{"written":[],"alreadyPending":[],"skipped":[]}}}}`

func runAppAgentAdd3377(t *testing.T, response string, jsonMode bool) string {
	t.Helper()
	gql, _ := captureGraphQL(t, map[string]string{"InstallAgentIntoApp": response})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	args := []string{"app", "agent", "add", "hrn:app:acme.com:eng-team", "hrn:agent:acme.com:iris", "--server", gql.URL}
	if jsonMode {
		args = append(args, "--json")
	}
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	return out.String()
}

// The three buckets are the report: written (PENDING grants — cor:acl:140:07,
// never granted capabilities), already pending, skipped with the server's own
// reason and the request node every entry is traceable by.
func TestAppAgentAddReportsGrantRequests(t *testing.T) {
	got := runAppAgentAdd3377(t, installGrantReportResp3377, false)
	for _, want := range []string{
		"grant requests: 1 written, 1 already pending, 1 skipped",
		"grnt1", "nod1", "grnt2", "nod2", "TERMS_INVALID", "nod3",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	// FIT (cor:acl:140:07): a written grant is a PENDING grant, never a
	// granted capability — the output must say so next to the bucket. The
	// count line already contains "already pending", so the phrase, not the
	// bare word, is what pins it (the review of c1d15b0b, Jerry P3).
	if !strings.Contains(got, "written (pending") {
		t.Errorf("written grants must render as pending, never as granted capabilities:\n%s", got)
	}
	// FIT: a skipped request is not consumed — it stays readable where it
	// was; the output must not read as if the request vanished.
	if !strings.Contains(got, "stays as it was") {
		t.Errorf("skipped requests must say they stay as they were:\n%s", got)
	}
}

// The --json contract is additive: a grantRequests object whose three buckets
// are arrays, empty ones included.
func TestAppAgentAddGrantRequestsJSON(t *testing.T) {
	out := runAppAgentAdd3377(t, installGrantReportResp3377, true)
	var dto struct {
		GrantRequests struct {
			Written []struct {
				GrantID       string `json:"grantId"`
				RequestNodeID string `json:"requestNodeId"`
			} `json:"written"`
			AlreadyPending []struct {
				GrantID       string `json:"grantId"`
				RequestNodeID string `json:"requestNodeId"`
			} `json:"alreadyPending"`
			Skipped []struct {
				Reason        string `json:"reason"`
				RequestNodeID string `json:"requestNodeId"`
			} `json:"skipped"`
		} `json:"grantRequests"`
	}
	if err := json.Unmarshal([]byte(out), &dto); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, out)
	}
	r := dto.GrantRequests
	if len(r.Written) != 1 || r.Written[0].GrantID != "grnt1" || r.Written[0].RequestNodeID != "nod1" {
		t.Errorf("written: %+v", r.Written)
	}
	if len(r.AlreadyPending) != 1 || r.AlreadyPending[0].GrantID != "grnt2" || r.AlreadyPending[0].RequestNodeID != "nod2" {
		t.Errorf("alreadyPending: %+v", r.AlreadyPending)
	}
	if len(r.Skipped) != 1 || r.Skipped[0].Reason != "TERMS_INVALID" || r.Skipped[0].RequestNodeID != "nod3" {
		t.Errorf("skipped: %+v", r.Skipped)
	}
}

// cli#3668 (cor:acl:140:05, :01): an empty installAgentIntoApp report is
// scoped to the Apps the caller manages, so it must never claim the agent had
// no requests — a non-manager gets an empty report even when the install wrote
// pending grants (hadron-server#6050).
func assertScopedEmptyInstallReport3668(t *testing.T, got string) {
	t.Helper()
	low := strings.ToLower(got)
	for _, bad := range []string{"no grant requests", "had no", "none —"} {
		if strings.Contains(low, bad) {
			t.Errorf("empty report must not claim there were no requests (%q):\n%s", bad, got)
		}
	}
	for _, want := range []string{"grant requests: none reported", "only the apps you manage", "does not mean nothing was written"} {
		if !strings.Contains(low, want) {
			t.Errorf("empty report missing scoped wording %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "written (") {
		t.Errorf("no bucket lines for an empty report:\n%s", got)
	}
}

// An agent with no requests gets a stated nothing — exit 0, no error — and
// the empty buckets render as [] in --json, never null.
func TestAppAgentAddEmptyGrantReportIsStatedNothing(t *testing.T) {
	got := runAppAgentAdd3377(t, installEmptyGrantReportResp3377, false)
	assertScopedEmptyInstallReport3668(t, got)
	if strings.Contains(got, "written") {
		t.Errorf("no bucket lines for an empty report:\n%s", got)
	}
	out := runAppAgentAdd3377(t, installEmptyGrantReportResp3377, true)
	var dto struct {
		GrantRequests struct {
			Written        []json.RawMessage `json:"written"`
			AlreadyPending []json.RawMessage `json:"alreadyPending"`
			Skipped        []json.RawMessage `json:"skipped"`
		} `json:"grantRequests"`
	}
	if err := json.Unmarshal([]byte(out), &dto); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, out)
	}
	if dto.GrantRequests.Written == nil || dto.GrantRequests.AlreadyPending == nil || dto.GrantRequests.Skipped == nil {
		t.Errorf("empty buckets must be [], not null: %s", out)
	}
}

// Every InstallGrantSkipReason has a stable, distinguishable rendering: the
// server's own value passes through unchanged, one distinct line per reason.
func TestAppAgentAddAllSixSkipReasonsRenderDistinguishably(t *testing.T) {
	entries := make([]string, 0, len(gen.AllInstallGrantSkipReason))
	for _, r := range gen.AllInstallGrantSkipReason {
		entries = append(entries, `{"reason":"`+string(r)+`","requestNodeId":"nod-`+string(r)+`"}`)
	}
	resp := `{"data":{"installAgentIntoApp":{"appAgent":{` + appAgentRow3377 + `},
		"grantRequests":{"written":[],"alreadyPending":[],"skipped":[` + strings.Join(entries, ",") + `]}}}}`
	got := runAppAgentAdd3377(t, resp, false)
	if !strings.Contains(got, "6 skipped") {
		t.Errorf("count line must name all six:\n%s", got)
	}
	lines := map[string]bool{}
	for _, r := range gen.AllInstallGrantSkipReason {
		if !strings.Contains(got, string(r)) {
			t.Errorf("reason %s must pass through unchanged:\n%s", r, got)
		}
		for _, line := range strings.Split(got, "\n") {
			if strings.Contains(line, string(r)) {
				lines[line] = true
			}
		}
	}
	if len(lines) != len(gen.AllInstallGrantSkipReason) {
		t.Errorf("the six reasons must render as six distinguishable lines, got %d:\n%s", len(lines), got)
	}
}

// grantRequests is InstallGrantRequestsReport! on the server: an absent or
// null report is a contract break and must surface as an error — never as a
// quiet "no requests" (which would read as the Agent having asked for
// nothing, the exact loss the report exists to prevent).
func TestAppAgentAddMissingGrantReportIsAContractBreak(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"InstallAgentIntoApp": `{"data":{"installAgentIntoApp":{"appAgent":{` + appAgentRow3377 + `}}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "agent", "add", "hrn:app:acme.com:eng-team", "hrn:agent:acme.com:iris", "--server", gql.URL})
	err := root.Execute()
	if err == nil {
		t.Fatal("an absent report must be refused, not rendered as no requests")
	}
	if strings.Contains(err.Error(), "no grant requests") {
		t.Errorf("a contract break must not read as an empty report: %v", err)
	}
	if !strings.Contains(err.Error(), "grant") {
		t.Errorf("the refusal must name the grant-requests report: %v", err)
	}
	if code := exitCodeFor(err); code != exitcode.Error {
		t.Errorf("exit code = %d, want Error", code)
	}
	// The install has already committed, so a refused report must not hide it
	// behind a bare exit 1 (the review of c1d15b0b, Jerry P2 / Juniper F1):
	// the installed row is emitted first, then the error names the report.
	if !strings.Contains(out.String(), "✓ installed Iris (hrn:agent:acme.com:iris) into hrn:app:acme.com:eng-team") {
		t.Errorf("a refused report must still print the installed row, got:\n%s", out.String())
	}
	if strings.Contains(out.String(), "grant requests:") {
		t.Errorf("a refused report must not render buckets: %s", out.String())
	}
}

// The same refusal in --json: the DTO keeps status installed (the install is
// not undone) and grantRequests is null — the additive key stays present.
func TestAppAgentAddMissingGrantReportJSONKeepsInstalled(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"InstallAgentIntoApp": `{"data":{"installAgentIntoApp":{"appAgent":{` + appAgentRow3377 + `}}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "agent", "add", "hrn:app:acme.com:eng-team", "hrn:agent:acme.com:iris", "--server", gql.URL, "--json"})
	err := root.Execute()
	if err == nil {
		t.Fatal("an absent report must be refused even in --json")
	}
	var dto struct {
		Status        string `json:"status"`
		GrantRequests any    `json:"grantRequests"`
	}
	if jerr := json.Unmarshal([]byte(out.String()), &dto); jerr != nil {
		t.Fatalf("--json output must stay a single object: %v\n%s", jerr, out.String())
	}
	if dto.Status != "installed" {
		t.Errorf("status = %q, want installed (a refused report does not undo the install)", dto.Status)
	}
	if dto.GrantRequests != nil {
		t.Errorf("grantRequests = %v, want null on a refused report", dto.GrantRequests)
	}
}

// An unmapped skip reason fails loudly with the visible value — a blank or
// silently-dropped skip row would read as an accounted-for request.
func TestAppAgentAddUnknownSkipReasonFailsLoudly(t *testing.T) {
	resp := `{"data":{"installAgentIntoApp":{"appAgent":{` + appAgentRow3377 + `},
		"grantRequests":{"written":[],"alreadyPending":[],"skipped":[{"reason":"SOMETHING_NEW","requestNodeId":"nodX"}]}}}}`
	gql, _ := captureGraphQL(t, map[string]string{"InstallAgentIntoApp": resp})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "agent", "add", "hrn:app:acme.com:eng-team", "hrn:agent:acme.com:iris", "--server", gql.URL})
	err := root.Execute()
	if err == nil {
		t.Fatal("an unknown skip reason must fail, not render a blank row")
	}
	if !strings.Contains(err.Error(), "SOMETHING_NEW") {
		t.Errorf("the refusal must show the unmapped value: %v", err)
	}
	// The install committed before the report was read: its row prints first.
	if !strings.Contains(out.String(), "✓ installed Iris (hrn:agent:acme.com:iris) into hrn:app:acme.com:eng-team") {
		t.Errorf("a refused report must still print the installed row, got:\n%s", out.String())
	}
	if strings.Contains(out.String(), "grant requests:") {
		t.Errorf("a refused report must not render buckets: %s", out.String())
	}
}
