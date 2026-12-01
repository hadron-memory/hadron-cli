package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

const memUserJSON = `{"id":"usr1","name":"Alice","email":"alice@acme.com","handle":"alice"}`

func TestMemoryMemberAdd(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"AddMemoryMember": `{"data":{"addMemoryMember":{"memoryMember":{"role":"writer","user":` + memUserJSON + `}}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	// mixed-case role must normalize to the lower-case enum.
	root.SetArgs([]string{"memory", "member", "add", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--user", "usr1", "--role", "Writer", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["AddMemoryMember"], &vars)
	if vars["memoryRef"] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || vars["userRef"] != "usr1" || vars["role"] != "writer" {
		t.Errorf("add vars: %v", vars)
	}
}

// #304: `member add --user` passes the value straight through to userRef — the
// SERVER resolves the handle/email (no client-side user lookup). A test guard
// against re-introducing client-side resolution here (which would break the
// cross-org / not-locally-visible grantee case that server-side resolution
// deliberately supports).
func TestMemoryMemberAddSendsUserRefUnresolved(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"AddMemoryMember": `{"data":{"addMemoryMember":{"memoryMember":{"role":"reader","user":` + memUserJSON + `}}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "member", "add", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--user", "jane@acme.com", "--role", "reader", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["AddMemoryMember"], &vars)
	if vars["userRef"] != "jane@acme.com" {
		t.Errorf("userRef must reach the server verbatim for server-side resolution, got %v", vars["userRef"])
	}
}

func TestMemoryMemberAddRejectsBadRole(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "member", "add", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--user", "u", "--role", "manager", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "invalid --role") {
		t.Fatalf("expected invalid-role error, got %v", err)
	}
}

func TestMemoryMemberLs(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"MemoryMembers": `{"data":{"memory":{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","members":[
			{"role":"owner","createdAt":"2026-06-19T00:00:00Z","user":` + memUserJSON + `}
		]}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "member", "ls", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var members []struct {
		Role string `json:"role"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal([]byte(out.String()), &members); err != nil {
		t.Fatalf("not a JSON array: %v\n%s", err, out.String())
	}
	if len(members) != 1 || members[0].Role != "owner" || members[0].User.ID != "usr1" {
		t.Errorf("members: %+v", members)
	}
}

func TestMemoryMemberSetRole(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"UpdateMemoryMemberRole": `{"data":{"updateMemoryMemberRole":{"memoryMember":{"role":"reader","user":` + memUserJSON + `}}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "member", "set-role", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--user", "usr1", "--role", "reader", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["UpdateMemoryMemberRole"], &vars)
	if vars["role"] != "reader" || vars["userRef"] != "usr1" {
		t.Errorf("set-role vars: %v", vars)
	}
}

func TestMemoryMemberRmRequiresYes(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "member", "rm", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--user", "usr1", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected --yes refusal, got %v", err)
	}
}

func TestMemoryMemberRmWithYes(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"RemoveMemoryMember": `{"data":{"removeMemoryMember":{"memoryId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","userId":"usr1"}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "member", "rm", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--user", "usr1", "--yes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["RemoveMemoryMember"], &vars)
	if vars["memoryRef"] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || vars["userRef"] != "usr1" {
		t.Errorf("rm vars: %v", vars)
	}
}

func TestMemoryShareCreate(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		// A raw id resolves via the user(ref:) fast path before the share write.
		"GetUser":           `{"data":{"user":{"id":"usr1","name":"Alice","email":"alice@acme.com","handle":"alice","githubUsername":null,"roles":[]}}}`,
		"CreateMemoryShare": `{"data":{"createMemoryShare":{"memoryShare":{"role":"reader","grantee":` + memUserJSON + `}}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "share", "create", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--grantee", "usr1", "--role", "reader", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateMemoryShare"], &vars)
	if vars["memoryRef"] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || vars["granteeRef"] != "usr1" || vars["role"] != "reader" {
		t.Errorf("share vars: %v", vars)
	}
}

// #280: --grantee accepts a user ref (here a @handle), resolved to the PK the
// createMemoryShare now takes granteeRef (server-resolved).
func TestMemoryShareCreateResolvesGranteeRef(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"GetUser":           `{"data":{"user":{"id":"usr_jane","name":"Jane","email":"jane@acme.com","handle":"jane","githubUsername":null,"roles":[]}}}`,
		"CreateMemoryShare": `{"data":{"createMemoryShare":{"memoryShare":{"role":"writer","grantee":` + memUserJSON + `}}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "share", "create", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--grantee", "@jane", "--role", "writer", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	// The @handle sigil is stripped and resolved via user(ref: hrn:user:jane).
	var getUserVars map[string]any
	_ = json.Unmarshal(captured["GetUser"], &getUserVars)
	if getUserVars["ref"] != "hrn:user:jane" {
		t.Errorf("a @handle must resolve via hrn:user:<handle>, got %v", getUserVars["ref"])
	}
	// The mutation receives the resolved PK, not the raw ref.
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateMemoryShare"], &vars)
	if vars["granteeRef"] != "usr_jane" {
		t.Errorf("createMemoryShare must receive the resolved user id, got %v", vars["granteeRef"])
	}
}

// owner is a valid member role but NOT a share role — share must reject it.
func TestMemoryShareRejectsOwnerRole(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "share", "create", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--grantee", "u", "--role", "owner", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "invalid --role") {
		t.Fatalf("expected invalid-role error (owner isn't a share role), got %v", err)
	}
}

func TestMemoryShareLs(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"MemoryShares": `{"data":{"memory":{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","canSeeShares":true,"shares":[
			{"role":"reader","createdAt":"2026-06-19T00:00:00Z","grantee":` + memUserJSON + `}
		]}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "share", "ls", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var shares []struct {
		Role    string `json:"role"`
		Grantee struct {
			ID string `json:"id"`
		} `json:"grantee"`
	}
	if err := json.Unmarshal([]byte(out.String()), &shares); err != nil {
		t.Fatalf("not a JSON array: %v\n%s", err, out.String())
	}
	if len(shares) != 1 || shares[0].Role != "reader" || shares[0].Grantee.ID != "usr1" {
		t.Errorf("shares: %+v", shares)
	}
}

func TestMemoryShareRmWithYes(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"GetUser":           `{"data":{"user":{"id":"usr1","name":"Alice","email":"alice@acme.com","handle":"alice","githubUsername":null,"roles":[]}}}`,
		"DeleteMemoryShare": `{"data":{"deleteMemoryShare":{"memoryId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","granteeId":"usr1"}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "share", "rm", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--grantee", "usr1", "--yes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["DeleteMemoryShare"], &vars)
	if vars["memoryRef"] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || vars["granteeRef"] != "usr1" {
		t.Errorf("rm vars: %v", vars)
	}
}

// `revoke` stays as an alias so existing scripts keep working after the
// hadron-server#785 rename — including the JSON status they branch on.
func TestMemoryShareRevokeAlias(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"GetUser":           `{"data":{"user":{"id":"usr1","name":"Alice","email":"alice@acme.com","handle":"alice","githubUsername":null,"roles":[]}}}`,
		"DeleteMemoryShare": `{"data":{"deleteMemoryShare":{"memoryId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","granteeId":"usr1"}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "share", "revoke", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--grantee", "usr1", "--yes", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if _, ok := captured["DeleteMemoryShare"]; !ok {
		t.Error("the revoke alias must call deleteMemoryShare")
	}
	var dto struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	// The published status for `revoke` predates the rename; scripts branch on it.
	if dto.Status != "revoked" {
		t.Errorf("the revoke alias must keep status=revoked, got %q", dto.Status)
	}
}

// The canonical verb reports the value its sibling rm commands use.
func TestMemoryShareRmStatusRemoved(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"GetUser":           `{"data":{"user":{"id":"usr1","name":"Alice","email":"alice@acme.com","handle":"alice","githubUsername":null,"roles":[]}}}`,
		"DeleteMemoryShare": `{"data":{"deleteMemoryShare":{"memoryId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","granteeId":"usr1"}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "share", "rm", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--grantee", "usr1", "--yes", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.String(), `"status": "removed"`) {
		t.Errorf("share rm should report status=removed, got %s", out.String())
	}
}

// hadron-server#785: no --grantee means "my own share" — the grantee variable
// must be OMITTED, not sent as null (the server keys the delete on the caller
// only when the key is absent). No GetUser round-trip either: nothing to resolve.
func TestMemoryShareRmSelfOmitsGrantee(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"DeleteMemoryShare": `{"data":{"deleteMemoryShare":{"memoryId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","granteeId":"usr_me"}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "share", "rm", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--yes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["DeleteMemoryShare"], &vars)
	if vars["memoryRef"] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("rm vars: %v", vars)
	}
	// Key ABSENT, not present-and-null: a null would be a different request
	// than the one the server's self-removal contract describes.
	if _, present := vars["granteeRef"]; present {
		t.Errorf("self-removal must omit granteeId entirely, got %v", vars["granteeRef"])
	}
	if _, ok := captured["GetUser"]; ok {
		t.Error("self-removal must not resolve a user ref")
	}
	if !strings.Contains(out.String(), "your share") {
		t.Errorf("output should name the self path, got %q", out.String())
	}
}

// The memory is passed through as a REF (canonicalized, no memory(ref:) lookup):
// that lookup can't see a soft-deleted memory, and leaving one is supported.
func TestMemoryShareRmPassesMemoryRefWithoutLookup(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"DeleteMemoryShare": `{"data":{"deleteMemoryShare":{"memoryId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","granteeId":"usr_me"}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "share", "rm", "acme.com::kb", "--yes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if _, ok := captured["GetMemory"]; ok {
		t.Error("share rm must not pre-resolve the memory — a soft-deleted one wouldn't resolve")
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["DeleteMemoryShare"], &vars)
	if vars["memoryRef"] != "hrn:mem:acme.com:kb" {
		t.Errorf("the URN should reach the server canonicalized, got %v", vars["memoryRef"])
	}
}

const memOrgJSON = `{"id":"org1","name":"PartnerCo","urn":"partnerco.com"}`

func TestMemorySubscriptionCreate(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"CreateMemorySubscription": `{"data":{"createMemorySubscription":{"role":"READER","activated":true,"organization":` + memOrgJSON + `}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	// Mixed-case role must normalize to the UPPER-case general Role enum.
	root.SetArgs([]string{"memory", "subscription", "create", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--org", "org1", "--role", "Reader", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["CreateMemorySubscription"], &vars)
	if vars["memoryRef"] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || vars["orgRef"] != "org1" || vars["role"] != "READER" {
		t.Errorf("subscription vars: %v", vars)
	}
}

func TestMemorySubscriptionRejectsBadRole(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "subscription", "create", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--org", "org1", "--role", "manager", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "invalid --role") {
		t.Fatalf("expected invalid-role error, got %v", err)
	}
}

func TestMemorySubscriptionLs(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"MemorySubscriptions": `{"data":{"memory":{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","subscriptions":[
			{"role":"CONTRIBUTOR","activated":true,"organization":` + memOrgJSON + `}
		]}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "subscription", "ls", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var subs []struct {
		Role         string `json:"role"`
		Activated    bool   `json:"activated"`
		Organization struct {
			ID  string `json:"id"`
			URN string `json:"urn"`
		} `json:"organization"`
	}
	if err := json.Unmarshal([]byte(out.String()), &subs); err != nil {
		t.Fatalf("not a JSON array: %v\n%s", err, out.String())
	}
	if len(subs) != 1 || subs[0].Role != "CONTRIBUTOR" || !subs[0].Activated || subs[0].Organization.URN != "partnerco.com" {
		t.Errorf("subscriptions: %+v", subs)
	}
}

func TestMemorySubscriptionSetRole(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"UpdateMemorySubscription": `{"data":{"updateMemorySubscription":{"role":"ADMIN","activated":true,"organization":` + memOrgJSON + `}}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "subscription", "set-role", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--org", "org1", "--role", "admin", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["UpdateMemorySubscription"], &vars)
	if vars["role"] != "ADMIN" || vars["orgRef"] != "org1" {
		t.Errorf("set-role vars: %v", vars)
	}
}

// hiddenOrgSubscription is the shape the server returns when the caller may
// manage the subscription but not read the subscribing organization
// (MemorySubscription.organization is null by design): the owning org's admin
// changing a foreign org's role is the common case (#1246).
type hiddenOrgSubscription struct {
	Role               string `json:"role"`
	Activated          bool   `json:"activated"`
	OrganizationHidden bool   `json:"organizationHidden"`
	OrgRef             string `json:"orgRef"`
	Organization       struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		URN  string `json:"urn"`
	} `json:"organization"`
}

// assertHiddenOrgKeys checks the raw receipt, which a struct decode cannot:
// `organization` is present as an object with empty id/name/urn (not omitted,
// not null), and organizationHidden is true (#1248).
func assertHiddenOrgKeys(t *testing.T, raw map[string]json.RawMessage) {
	t.Helper()
	org, ok := raw["organization"]
	if !ok {
		t.Fatalf("organization key omitted for a hidden org: %v", raw)
	}
	var fields map[string]string
	if err := json.Unmarshal(org, &fields); err != nil || fields == nil {
		t.Fatalf("organization = %s, want an object with empty id/name/urn", org)
	}
	for _, k := range []string{"id", "name", "urn"} {
		if v, ok := fields[k]; !ok || v != "" {
			t.Errorf("organization.%s = %q (present %v), want present and empty", k, v, ok)
		}
	}
	if string(raw["organizationHidden"]) != "true" {
		t.Errorf("organizationHidden = %s, want true", raw["organizationHidden"])
	}
}

// A committed update must not report failure because the organization is
// hidden; the receipt falls back to the caller's own --org, never inventing
// the hidden org's id, name or URN (#1246).
func TestMemorySubscriptionMutationsSucceedWithHiddenOrg(t *testing.T) {
	for _, tc := range []struct{ verb, op, field, text string }{
		{"set-role", "UpdateMemorySubscription", "updateMemorySubscription", "✓ set partnerco.com as CONTRIBUTOR\n"},
		{"create", "CreateMemorySubscription", "createMemorySubscription", "✓ subscribed partnerco.com as CONTRIBUTOR\n"},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			resp := `{"data":{"` + tc.field + `":{"role":"CONTRIBUTOR","activated":true,"organization":null}}}`
			args := []string{"memory", "subscription", tc.verb, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--org", "partnerco.com", "--role", "contributor"}

			gql, _ := captureGraphQL(t, map[string]string{tc.op: resp})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(args, "--server", gql.URL))
			if err := root.Execute(); err != nil {
				t.Fatalf("a committed %s must succeed, got %v", tc.verb, err)
			}
			if out.String() != tc.text {
				t.Errorf("text = %q, want %q", out.String(), tc.text)
			}

			f, out = testFactory(t)
			root = NewRootCmd(f)
			root.SetArgs(append(args, "--json", "--server", gql.URL))
			if err := root.Execute(); err != nil {
				t.Fatalf("--json: %v", err)
			}
			var got hiddenOrgSubscription
			if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
				t.Fatalf("not JSON: %v\n%s", err, out.String())
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal([]byte(out.String()), &raw); err != nil {
				t.Fatalf("not a JSON object: %v\n%s", err, out.String())
			}
			assertHiddenOrgKeys(t, raw)
			if got.Role != "CONTRIBUTOR" || !got.Activated || !got.OrganizationHidden || got.OrgRef != "partnerco.com" {
				t.Errorf("receipt: %+v", got)
			}
			if got.Organization.ID != "" || got.Organization.Name != "" || got.Organization.URN != "" {
				t.Errorf("hidden organization must not be filled in: %+v", got.Organization)
			}
		})
	}
}

// A visible organization keeps the receipt it always had: no orgRef and no
// organizationHidden key (#1246 adds them only when the org is withheld).
func TestMemorySubscriptionVisibleOrgReceiptUnchanged(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"UpdateMemorySubscription": `{"data":{"updateMemorySubscription":{"role":"ADMIN","activated":true,"organization":` + memOrgJSON + `}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "subscription", "set-role", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--org", "org1", "--role", "admin", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(out.String()), &raw); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	if _, ok := raw["orgRef"]; ok {
		t.Errorf("orgRef present for a visible org: %s", out.String())
	}
	if _, ok := raw["organizationHidden"]; ok {
		t.Errorf("organizationHidden present for a visible org: %s", out.String())
	}
	if org, ok := raw["organization"].(map[string]any); !ok || org["urn"] != "partnerco.com" {
		t.Errorf("organization = %v, want the visible org", raw["organization"])
	}
}

// list must surface a subscription whose organization is hidden rather than
// drop it: the caller would otherwise believe there is none (#1246).
func TestMemorySubscriptionListSurfacesHiddenOrg(t *testing.T) {
	gql, _ := captureGraphQL(t, map[string]string{
		"MemorySubscriptions": `{"data":{"memory":{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","subscriptions":[
			{"role":"CONTRIBUTOR","activated":true,"organization":` + memOrgJSON + `},
			{"role":"READER","activated":false,"organization":null}
		]}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "subscription", "list", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var subs []hiddenOrgSubscription
	if err := json.Unmarshal([]byte(out.String()), &subs); err != nil {
		t.Fatalf("not a JSON array: %v\n%s", err, out.String())
	}
	var rawRows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out.String()), &rawRows); err != nil || len(rawRows) != 2 {
		t.Fatalf("raw rows: %v\n%s", err, out.String())
	}
	assertHiddenOrgKeys(t, rawRows[1])
	if _, ok := rawRows[0]["organizationHidden"]; ok {
		t.Errorf("organizationHidden present on the visible row: %s", out.String())
	}
	if len(subs) != 2 {
		t.Fatalf("want both rows, got %d: %s", len(subs), out.String())
	}
	if subs[0].OrganizationHidden || subs[0].Organization.URN != "partnerco.com" {
		t.Errorf("visible row: %+v", subs[0])
	}
	if !subs[1].OrganizationHidden || subs[1].Role != "READER" || subs[1].Organization.ID != "" || subs[1].OrgRef != "" {
		t.Errorf("hidden row: %+v", subs[1])
	}

	f, out = testFactory(t)
	root = NewRootCmd(f)
	root.SetArgs([]string{"memory", "subscription", "list", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.String(), "(hidden)") || !strings.Contains(out.String(), "READER") {
		t.Errorf("table should show the hidden row:\n%s", out.String())
	}
}

func TestMemorySubscriptionRmRequiresYes(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "subscription", "rm", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--org", "org1", "--server", "http://127.0.0.1:1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected --yes refusal, got %v", err)
	}
}

func TestMemorySubscriptionRmWithYes(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"DeleteMemorySubscription": `{"data":{"deleteMemorySubscription":true}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "subscription", "rm", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--org", "org1", "--yes", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["DeleteMemorySubscription"], &vars)
	if vars["memoryRef"] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || vars["orgRef"] != "org1" {
		t.Errorf("rm vars: %v", vars)
	}
}
