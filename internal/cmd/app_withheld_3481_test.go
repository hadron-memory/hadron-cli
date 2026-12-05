package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3481 (hadron-server#5661, #5952; cor:dmo:050:02): a plain member's App
// projection answers null for every field outside it, meaning "withheld from
// this caller". Text output says "withheld", --json carries null, and neither
// ever invents a value (0, "", false, [], OFF). Both kinds of App are pinned:
// (a) a plain member of a user-owned App, (b) a plain member of an
// organization's App who is outside the organization (the 12 plus the AI
// fields, sharedMemory, members, memberCount and organization all null, with
// organizationId visible).

const withheldAppUserOwned3481 = `"id":"capp100000000000000000000","urn":"hrn:app:acme.com:eng-team",
	"availableMemberRoles":null,"agentTools":null,"createUserPermission":null,"identifyUserMethod":null,
	"sessionTimeoutSeconds":null,"sessionDormancyDays":null,"agentSessionsExpire":null,"anonymousTtlDays":null,
	"trainingMode":null,"surfaces":null,"sweepMode":null,"attachedMemories":null,"chatbotAiConfigId":null,
	"sharedMemory":null,"members":null`

const withheldAppOrgOutsider3481 = withheldAppUserOwned3481 + `,"memberCount":null,
	"aiProvider":null,"aiModel":null,"hasAiApiKey":null,"organization":null,"organizationId":"acme.com"`

var withheldKinds3481 = []struct{ name, fields string }{
	{"user-owned App, plain member", withheldAppUserOwned3481},
	{"organization App, outside member", withheldAppOrgOutsider3481},
}

func withheldApp3481(fields string) string { return `{"data":{"app":{` + fields + `}}}` }

func TestAppMemberRolesWithheld3481(t *testing.T) {
	for _, k := range withheldKinds3481 {
		t.Run(k.name, func(t *testing.T) {
			resp := map[string]string{"AppMemberRoles": withheldApp3481(k.fields)}
			out, err := mgRun(t, mustServer3481(t, resp), "app", "member", "roles", "--app", memberApp)
			if err != nil || strings.TrimSpace(out) != "withheld" {
				t.Fatalf("text = %q (%v), want withheld", out, err)
			}
			out, err = mgRun(t, mustServer3481(t, resp), "app", "member", "roles", "--app", memberApp, "--json")
			if err != nil || out != "null" {
				t.Fatalf("--json = %q (%v), want null (never [])", out, err)
			}
		})
	}
}

func TestAppMemberListWithheld3481(t *testing.T) {
	resp := map[string]string{"AppMembers": withheldApp3481(withheldAppOrgOutsider3481)}
	out, err := mgRun(t, mustServer3481(t, resp), "app", "member", "list", "--app", memberApp)
	if err != nil || !strings.Contains(out, "members: withheld") || strings.Contains(out, "no members visible") {
		t.Fatalf("text = %q (%v)", out, err)
	}
	out, err = mgRun(t, mustServer3481(t, resp), "app", "member", "list", "--app", memberApp, "--json")
	var dto map[string]json.RawMessage
	if err != nil || json.Unmarshal([]byte(out), &dto) != nil || string(dto["members"]) != "null" {
		t.Fatalf("--json members = %s (%v), want null", dto["members"], err)
	}
	// An empty list the server DID answer is still an empty list.
	empty := map[string]string{"AppMembers": `{"data":{"app":{"id":"a","urn":"hrn:app:acme.com:eng-team","members":[]}}}`}
	out, err = mgRun(t, mustServer3481(t, empty), "app", "member", "list", "--app", memberApp, "--json")
	if err != nil || json.Unmarshal([]byte(out), &dto) != nil || string(dto["members"]) != "[]" {
		t.Fatalf("empty --json members = %s (%v), want []", dto["members"], err)
	}
}

func TestTeamAppSweepModeWithheld3481(t *testing.T) {
	for _, k := range withheldKinds3481 {
		t.Run(k.name, func(t *testing.T) {
			resp := map[string]string{"GetAppSweepMode": withheldApp3481(k.fields), "TeamAppIdentity": teamAppIdentityJSON}
			_, out, err := runTeamTask(t, resp, "team", "app", "sweep-mode")
			if err != nil || !strings.Contains(out, "sweep mode: withheld\n") {
				t.Fatalf("text = %q (%v), want withheld, never an empty mode", out, err)
			}
			_, out, err = runTeamTask(t, resp, "team", "app", "sweep-mode", "--json")
			var dto map[string]json.RawMessage
			if err != nil || json.Unmarshal([]byte(out), &dto) != nil || string(dto["sweepMode"]) != "null" {
				t.Fatalf("--json = %q (%v), want sweepMode null", out, err)
			}
		})
	}
}

func TestHostUpApplyRefusedWhenSweepModeWithheld3481(t *testing.T) {
	fx := newHostUpFixture1389(t)
	fx.irisRunningJonasMissing()
	fx.sweepWithheld = true
	_, raw, err := fx.run("--apply")
	if exitCodeFor(err) != exitcode.Conflict {
		t.Fatalf("exit = %d (err %v), want %d\n%s", exitCodeFor(err), err, exitcode.Conflict, raw)
	}
	if !strings.Contains(err.Error(), "sweep mode is withheld") || !strings.Contains(err.Error(), "nothing issued") {
		t.Fatalf("refusal = %q", err)
	}
	if len(fx.issued) != 0 || len(fx.mutations()) != 0 {
		t.Fatalf("an operation was issued: %v %v", fx.issued, fx.mutations())
	}
}

// The pin: null is a manager's real "no pin" ("-") only when the caller sees
// the full projection (availableMemberRoles is then an array); for a member
// it is withheld.
func TestAppGetChatbotPinWithheld3481(t *testing.T) {
	for _, k := range withheldKinds3481 {
		t.Run(k.name, func(t *testing.T) {
			resp := map[string]string{"GetAppMetadata": cb1913Meta, "GetAppChatbotAiConfig": withheldApp3481(k.fields)}
			out, _, _, err := cb1913Run(t, resp, "app", "get", cb1913App)
			if err != nil || !strings.Contains(out, "chatbot AI config: withheld\n") {
				t.Fatalf("text = %q (%v)", out, err)
			}
			out, _, _, err = cb1913Run(t, resp, "app", "get", cb1913App, "--json")
			// RawMessage, not any: a missing key decodes to a nil any and
			// would pass a != nil check; each key must be PRESENT and null.
			var got map[string]json.RawMessage
			if err != nil {
				t.Fatalf("--json = %q (%v)", out, err)
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("--json is not an object: %q (%v)", out, err)
			}
			for _, key := range []string{"chatbotAiConfigId", "chatbotAiConfigName", "chatbotAiConfigListed"} {
				if v, ok := got[key]; !ok || string(v) != "null" {
					t.Fatalf("--json = %q: %s = %q (present %v), want present and null", out, key, v, ok)
				}
			}
			out, _, _, err = cb1913Run(t, resp, "app", "chatbot-ai-config", "get", cb1913App)
			if err != nil || !strings.Contains(out, "chatbot AI config: withheld\n") {
				t.Fatalf("get text = %q (%v)", out, err)
			}
		})
	}
	// An owner's real "no pin" keeps today's output.
	owner := map[string]string{"GetAppMetadata": cb1913Meta, "GetAppChatbotAiConfig": cb1913Pinned("")}
	out, _, _, err := cb1913Run(t, owner, "app", "get", cb1913App)
	if err != nil || !strings.Contains(out, "chatbot AI config: -\n") {
		t.Fatalf("owner text = %q (%v)", out, err)
	}
}

func TestTeamInitStopsWhenSharedMemoryWithheld3481(t *testing.T) {
	for _, k := range withheldKinds3481 {
		t.Run(k.name, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{
				"GetAppSharedMemory": withheldApp3481(k.fields), "TeamAppIdentity": teamAppIdentityJSON,
				"UpdateTeamCollections": `{"data":{"updateTeamCollections":{"memoryId":"m1","collections":["worklog"],"changed":true}}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"team", "init", "--app", "acme.com:eng-team", "--server", gql.URL})
			err := root.Execute()
			if exitCodeFor(err) != exitcode.Forbidden || !strings.Contains(err.Error(), "withheld") {
				t.Fatalf("err = %v, want Forbidden naming withheld", err)
			}
			if _, converged := captured["UpdateTeamCollections"]; converged {
				t.Error("team init converged although the team memory is withheld")
			}
		})
	}
}

// updateApp's result is read by managers, but a null sessionTimeoutSeconds
// must never render as 0 (the #3489 bridge did exactly that).
func TestAppUpdateSessionTimeoutNullIsNotZero3481(t *testing.T) {
	resp := map[string]string{"UpdateApp": `{"data":{"updateApp":{"id":"a1","urn":"hrn:app:acme.com:support","name":"Support","sessionTimeoutSeconds":null}}}`}
	out, err := mgRun(t, mustServer3481(t, resp), "app", "update", "hrn:app:acme.com:support", "--name", "Support", "--yes", "--json")
	var dto map[string]json.RawMessage
	if err != nil || json.Unmarshal([]byte(out), &dto) != nil || string(dto["sessionTimeoutSeconds"]) != "null" {
		t.Fatalf("--json = %q (%v), want sessionTimeoutSeconds null", out, err)
	}
}

func mustServer3481(t *testing.T, responses map[string]string) string {
	t.Helper()
	return fakeGraphQL(t, responses).URL
}

// Blind F1 (PR #3631): the projection probe rides the same query as
// chatbotAiConfigId, so a server that lacks both answers two validation
// errors; app get must still be served (capability absence only), while a
// mixed envelope with any other error is not swallowed.
func TestAppGetOldServerWithoutChatbotFieldAndProbe3481(t *testing.T) {
	both := `{"errors":[{"message":"Cannot query field \"chatbotAiConfigId\" on type \"App\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},
		{"message":"Cannot query field \"availableMemberRoles\" on type \"App\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	resp := map[string]string{"GetAppMetadata": cb1913Meta, "GetAppChatbotAiConfig": both}
	out, _, _, err := cb1913Run(t, resp, "app", "get", cb1913App, "--json")
	var got map[string]json.RawMessage
	if err != nil {
		t.Fatalf("an old server missing both fields must still serve app get: %q (%v)", out, err)
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("--json is not an object: %q (%v)", out, err)
	}
	// Present and null, not merely "not non-nil": a missing key must fail.
	if v, ok := got["chatbotAiConfigId"]; !ok || string(v) != "null" {
		t.Fatalf("chatbotAiConfigId = %q (present %v), want present and null: %s", v, ok, out)
	}
	mixed := `{"errors":[{"message":"Cannot query field \"availableMemberRoles\" on type \"App\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},
		{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`
	if _, _, _, err := cb1913Run(t, map[string]string{"GetAppMetadata": cb1913Meta, "GetAppChatbotAiConfig": mixed}, "app", "get", cb1913App); err == nil {
		t.Fatal("a validation error mixed with an unrelated error must not be swallowed")
	}
}
