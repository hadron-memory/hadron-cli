package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3615 (cor:urn:010:02, hadron-server#5993): the server refuses a complete
// URN ending in @<instance> (a ref to another Hadron server) with the typed
// FEDERATION_NOT_SUPPORTED. Fake server only: these pins prove how the CLI
// classifies and shows the refusal, not the server's parser.

const federated3615 = "hrn:node:acme.com:mem:a:b@other.example"

func federationRefusal3615() string {
	return `{"errors":[{"message":"server wording","extensions":{"code":"FEDERATION_NOT_SUPPORTED"}}]}`
}

// A node command forwards the ref unchecked (App refs are pre-checked client
// side; node refs are not), so the server's refusal is what the caller meets:
// exit 2 with the CLI's own text, and with --json the code passes through.
func TestFederatedNodeRefIsAUsageError3615(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		args := []string{"node", "get", federated3615}
		if asJSON {
			args = append(args, "--json")
		}
		t.Run(strings.Join(args[2:], " "), func(t *testing.T) {
			_, stdout, stderr, code := refRun3393(t, map[string]string{"ResolveUrn": federationRefusal3615()}, args...)
			if code != exitcode.Usage {
				t.Fatalf("exit %d, want %d; stdout %q stderr %q", code, exitcode.Usage, stdout, stderr)
			}
			if !strings.Contains(stdout+stderr, api.FederatedRefsNotSupported) {
				t.Fatalf("the CLI's own text is missing:\nstdout: %s\nstderr: %s", stdout, stderr)
			}
			if !asJSON {
				return
			}
			var doc struct {
				Error struct {
					Code       int    `json:"code"`
					ServerCode string `json:"serverCode"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
				t.Fatalf("--json stdout is not a document: %v\n%s", err, stdout)
			}
			if doc.Error.Code != exitcode.Usage || doc.Error.ServerCode != "FEDERATION_NOT_SUPPORTED" {
				t.Fatalf("--json must carry exit 2 and the code unchanged: %s", stdout)
			}
		})
	}
}

// The server refuses a federated ref before any write, so the revoke keeps the
// typed exit 2 instead of the unknown-outcome "revoke not confirmed" (exit 7).
func TestSubscriptionRevokeFederatedRefKeepsExit2_3615(t *testing.T) {
	srv, calls := attnServer(t, map[string]string{"RevokeAgentSubscription": federationRefusal3615()})
	_, err := runSubRevoke2789(t, srv.URL, "ag-1", "--user", "u-7", "--yes")
	if exitCodeFor(err) != exitcode.Usage || subRevokes2789(calls) != 1 {
		t.Fatalf("exit=%d want=%d sends=%d err=%v", exitCodeFor(err), exitcode.Usage, subRevokes2789(calls), err)
	}
	if strings.Contains(err.Error(), "revoke not confirmed") {
		t.Fatalf("a refusal before the write is not an unknown outcome: %v", err)
	}
}
