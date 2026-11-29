package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3322 (the residue Ask over App-held memory.read grants, hadron-server
// #5321/#5411): the help pins are red on a main without the organization-form
// example, its never-a-key sentence and the grant:read scope sentence. The
// behaviour pins cover what main already does but never pinned: the person's
// unbound signing flow on a grant the App holds, a FORBIDDEN signer answer on
// both signing verbs, grant:read granted and revoked with no hostId, and an
// APP holder row in app-list. They are green on main by design: the issue's
// inventory calls these surfaces "partly built, no test".

// appHeldGrant3322 is managerGrant1846 as an App-held memory.read grant: the
// holder is the App (capp1), the values name one memory (form (b)).
func appHeldGrant3322() string {
	return strings.Replace(managerGrant1846, `"holderKind":"WORKER"`, `"holderKind":"APP"`, 1)
}

// createAppHeld3322 runs the person's create for a grant the App holds
// against srvURL: --holder app, no --holder-id, one memory named.
func createAppHeld3322(t *testing.T, srvURL string) {
	t.Helper()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srvURL, "team", "grant", "create", "--app", "acme.com:eng",
		"--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "holderKind: APP") {
		t.Fatalf("create output lacks the APP holder:\n%s", out.String())
	}
}

// Item 1: the create help carries the organization-form example beside the
// named-memories one, and says that form reaches the App's userless runs only,
// never a key.
func TestGrantCreate3322HelpNamesTheOrganizationFormAndItsReach(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "grant", "create", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	help := out.String()
	for _, want := range []string{
		`--values '{"memory":"<org-id>"}' --reason`,
		"never a key",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("create help lacks %q:\n%s", want, help)
		}
	}
}

// Item 3: the scope-grant help names grant:read, says it needs no --host-id,
// and says it only matters for the named-memories form.
func TestAppKeyScopeGrant3322HelpNamesGrantRead(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "key", "scope", "grant", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	help := out.String()
	for _, want := range []string{"grant:read", "no --host-id", "named memories"} {
		if !strings.Contains(help, want) {
			t.Errorf("scope grant help lacks %q:\n%s", want, help)
		}
	}
}

// Item 2: request-signature works on a grant the App holds. A person created
// it, so the person asks unbound (agentic-usage: a bound worker's session
// cannot see an App-held grant a person created): the create names the APP
// holder, then one signing call with no session header prints the ceremony
// URL as received.
func TestGrant3322RequestSignatureOnAnAppHeldGrant(t *testing.T) {
	srv, calls := attnServer(t, map[string]string{
		"TeamAppIdentity":           `{"data":{"app":{"id":"capp1","urn":"hrn:app:acme.com:eng","name":"Eng"}}}`,
		"TeamCreateGrant":           `{"data":{"createGrant":` + appHeldGrant3322() + `}}`,
		"TeamRequestGrantSignature": `{"data":{"requestGrantSignature":` + signingRequest1868(ceremony1868) + `}}`,
	})
	createAppHeld3322(t, srv.URL)
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "team", "grant", "request-signature", "g1"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var ask *attnCall
	for i := range *calls {
		if (*calls)[i].Op == "TeamRequestGrantSignature" {
			if ask != nil {
				t.Fatalf("two signing calls: %+v", *calls)
			}
			ask = &(*calls)[i]
		}
	}
	if ask == nil {
		t.Fatalf("no signing call: %+v", *calls)
	}
	if ask.Session != "" {
		t.Fatalf("the person's ask carries a worker session %q", ask.Session)
	}
	var vars struct {
		GrantRef string `json:"grantRef"`
	}
	if err := json.Unmarshal(ask.RawVars, &vars); err != nil || vars.GrantRef != "g1" {
		t.Fatalf("vars %s (%v)", ask.RawVars, err)
	}
	if !strings.Contains(out.String(), "ceremonyUrl: "+ceremony1868) {
		t.Fatalf("output lacks the ceremony URL:\n%s", out.String())
	}
}

// Item 2: request-selection-signature works on App-held grants the same way:
// the ids are sent as given, unbound, and the selection prints.
func TestGrant3322RequestSelectionSignatureOnAppHeldGrants(t *testing.T) {
	srv, calls := attnServer(t, map[string]string{
		"TeamRequestGrantSelectionSignature": `{"data":{"requestGrantSelectionSignature":` + selection3197(ceremonySel3197) + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "team", "grant", "request-selection-signature", "g1", "g2"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].Op != "TeamRequestGrantSelectionSignature" || (*calls)[0].Session != "" {
		t.Fatalf("calls %+v", *calls)
	}
	var vars struct {
		GrantRefs []string `json:"grantRefs"`
	}
	if err := json.Unmarshal((*calls)[0].RawVars, &vars); err != nil || len(vars.GrantRefs) != 2 || vars.GrantRefs[0] != "g1" || vars.GrantRefs[1] != "g2" {
		t.Fatalf("vars %s (%v)", (*calls)[0].RawVars, err)
	}
	if !strings.Contains(out.String(), "ceremonyUrl: "+ceremonySel3197) || !strings.Contains(out.String(), "items: 3") {
		t.Fatalf("output lacks the selection:\n%s", out.String())
	}
}

// Item 2: a FORBIDDEN answer (a signer outside the form's rule is refused at
// signing; an ineligible requester at the ask) keeps the usual Forbidden class
// and the server's text, on both signing verbs, unbound.
func TestGrant3322ForbiddenKeepsClassAndServerText(t *testing.T) {
	cases := []struct {
		op   string
		args []string
	}{
		{"TeamRequestGrantSignature", []string{"team", "grant", "request-signature", "g1"}},
		{"TeamRequestGrantSelectionSignature", []string{"team", "grant", "request-selection-signature", "g1"}},
	}
	for _, c := range cases {
		t.Run(c.op, func(t *testing.T) {
			srv, calls := attnServer(t, map[string]string{c.op: gqlErrorJSON("FORBIDDEN")})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append([]string{"--server", srv.URL}, c.args...))
			err := root.Execute()
			if exitCodeFor(err) != exitcode.Forbidden {
				t.Fatalf("exit %d err %v, want Forbidden", exitCodeFor(err), err)
			}
			if err == nil || !strings.Contains(err.Error(), "refused: FORBIDDEN") {
				t.Fatalf("server text not kept: %v", err)
			}
			if serverCode1669(err) != "FORBIDDEN" {
				t.Fatalf("serverCode %q", serverCode1669(err))
			}
			if len(*calls) != 1 {
				t.Fatalf("calls %+v", *calls)
			}
		})
	}
}

// Item 3: grant:read is granted with no hostId — the variable is omitted
// (omitempty), not sent null — and the answer's scope table carries the
// response's row. The ✓ receipt line prints the scope ARGUMENT, so the
// response-derived pin is the grantedAt value, which only the server row
// carries (a-positive-pin-must-discriminate-its-subject-from-the-fallback).
func TestAppKeyScope3322GrantReadSendsNoHostId(t *testing.T) {
	srv, calls := attnServer(t, map[string]string{
		"GrantAppKeyScope": `{"data":{"grantAppKeyScope":{"id":"key_1","appId":"capp1","label":"prod","revokedAt":null,` +
			`"scopes":[{"scope":"grant:read","hostId":null,"grantedAt":"gt3322","grantedBy":"u1"}]}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "app", "key", "scope", "grant", "key_1", "grant:read"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].Op != "GrantAppKeyScope" {
		t.Fatalf("calls %+v", *calls)
	}
	var vars map[string]json.RawMessage
	if err := json.Unmarshal((*calls)[0].RawVars, &vars); err != nil {
		t.Fatal(err)
	}
	if _, sent := vars["hostId"]; sent {
		t.Fatalf("hostId must be omitted for grant:read: %s", (*calls)[0].RawVars)
	}
	if string(vars["id"]) != `"key_1"` || string(vars["scope"]) != `"grant:read"` {
		t.Fatalf("vars %s", (*calls)[0].RawVars)
	}
	if !strings.Contains(out.String(), "holds grant:read") {
		t.Fatalf("output lacks the held scope:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "gt3322") {
		t.Fatalf("output lacks the response's scope row (grantedAt):\n%s", out.String())
	}
}

// Item 3: the revoke twin sends no hostId either (its mutation has none), and
// the still-held table comes from the response — a remaining scope the
// arguments cannot name is what proves the parse, not the ✓ receipt echo.
func TestAppKeyScope3322RevokeGrantReadSendsNoHostId(t *testing.T) {
	srv, calls := attnServer(t, map[string]string{
		"RevokeAppKeyScope": `{"data":{"revokeAppKeyScope":{"id":"key_1","appId":"capp1","label":"prod","revokedAt":null,` +
			`"scopes":[{"scope":"attention:deliver","hostId":null,"grantedAt":"rt3322","grantedBy":"u2"}]}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "app", "key", "scope", "revoke", "key_1", "grant:read"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].Op != "RevokeAppKeyScope" {
		t.Fatalf("calls %+v", *calls)
	}
	var vars map[string]json.RawMessage
	if err := json.Unmarshal((*calls)[0].RawVars, &vars); err != nil {
		t.Fatal(err)
	}
	if len(vars) != 2 || string(vars["id"]) != `"key_1"` || string(vars["scope"]) != `"grant:read"` {
		t.Fatalf("vars must be exactly id and scope: %s", (*calls)[0].RawVars)
	}
	if !strings.Contains(out.String(), "no longer holds grant:read") {
		t.Fatalf("output lacks the revocation:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "attention:deliver") || !strings.Contains(out.String(), "rt3322") {
		t.Fatalf("output lacks the response's still-held row:\n%s", out.String())
	}
}

// Item 4: app-list shows an APP-held grant's holder as APP, in text and --json.
func TestGrant3322AppListShowsAnAppHolderRow(t *testing.T) {
	page := `{"data":{"appGrants":{"total":1,"items":[` + appHeldGrant3322() + `]}}}`
	calls, out, _, err := runManage1846(t, map[string]string{"TeamAppGrants": page}, "team", "grant", "app-list", "acme.com:eng")
	if err != nil {
		t.Fatal(err)
	}
	if c := sent1846(t, calls); c.Vars["appRef"] != "acme.com:eng" {
		t.Fatalf("vars %v", c.Vars)
	}
	if !strings.Contains(out, "APP") {
		t.Fatalf("text lacks the APP holder kind:\n%s", out)
	}
	_, jout, _, err := runManage1846(t, map[string]string{"TeamAppGrants": page}, "team", "grant", "app-list", "acme.com:eng", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var dto struct {
		Items []struct {
			HolderKind string `json:"holderKind"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal([]byte(jout), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.Total != 1 || len(dto.Items) != 1 || dto.Items[0].HolderKind != "APP" {
		t.Fatalf("json %s", jout)
	}
}
