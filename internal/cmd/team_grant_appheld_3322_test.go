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

// cli#3383 item 1 (as rewritten by the gate): pin the --holder app CREATE WIRE,
// not only the rendered output. The server accepts an App holder only when the
// holder's id is the grant's own App, and CreateGrantInput.holderRef is String!,
// so the request must carry holderKind APP with holderRef equal to the App's id
// — the id passed straight through when --app already is one (no resolve
// query), or the id teamAppID resolves from a URN — plus values and appRef as
// given. Red-first mutants: the holder-kind flip to WORKER, and the dropped or
// blanked holder ref (see the PR body).

// TestGrant3383CreateAppHolderSendsTheAppsIDAsGiven: the id form. --app is
// already an App id (a cuid the server could mint), so it must reach the wire
// as both appRef and holderRef with no TeamAppIdentity call — attnServer fails
// the test on any operation with no canned answer, so a resolve query the id
// form should not send is itself the failure.
func TestGrant3383CreateAppHolderSendsTheAppsIDAsGiven(t *testing.T) {
	appID := "caaaaaaaaaaaaaaaaaaaaaaa1"
	srv, calls := attnServer(t, map[string]string{
		"TeamCreateGrant": `{"data":{"createGrant":` + appHeldGrant3322() + `}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "team", "grant", "create", "--app", appID,
		"--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].Op != "TeamCreateGrant" || (*calls)[0].Session != "" {
		t.Fatalf("the id form must send exactly the unbound create: %+v", *calls)
	}
	var in map[string]json.RawMessage
	if err := inputVars3383(t, (*calls)[0].RawVars, &in); err != nil {
		t.Fatal(err)
	}
	if string(in["holderKind"]) != `"APP"` || string(in["holderRef"]) != `"`+appID+`"` {
		t.Fatalf("holderKind must be APP with the App's own id as holderRef: %s", (*calls)[0].RawVars)
	}
	if string(in["appRef"]) != `"`+appID+`"` || string(in["action"]) != `"memory.read"` ||
		string(in["values"]) != `{"memory":["m1"]}` || string(in["reason"]) != `"r"` {
		t.Fatalf("appRef, action, values and reason must be as given: %s", (*calls)[0].RawVars)
	}
	if !strings.Contains(out.String(), "holderKind: APP") {
		t.Fatalf("create output lacks the APP holder:\n%s", out.String())
	}
}

// TestGrant3383CreateAppHolderResolvesAURNToTheAppsID: the URN form. --app is a
// root:slug, so the id is read once through TeamAppIdentity and only that id
// fills holderRef — appRef keeps the ref as given, never the resolved id.
func TestGrant3383CreateAppHolderResolvesAURNToTheAppsID(t *testing.T) {
	srv, calls := attnServer(t, map[string]string{
		"TeamAppIdentity": `{"data":{"app":{"id":"capp1","urn":"hrn:app:acme.com:eng","name":"Eng"}}}`,
		"TeamCreateGrant": `{"data":{"createGrant":` + appHeldGrant3322() + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "team", "grant", "create", "--app", "acme.com:eng",
		"--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 || (*calls)[0].Op != "TeamAppIdentity" || (*calls)[1].Op != "TeamCreateGrant" {
		t.Fatalf("the URN form must resolve the App first, then create: %+v", *calls)
	}
	var idVars map[string]json.RawMessage
	if err := json.Unmarshal((*calls)[0].RawVars, &idVars); err != nil || string(idVars["appRef"]) != `"acme.com:eng"` {
		t.Fatalf("identity vars %s (%v)", (*calls)[0].RawVars, err)
	}
	var in map[string]json.RawMessage
	if err := inputVars3383(t, (*calls)[1].RawVars, &in); err != nil {
		t.Fatal(err)
	}
	if string(in["holderKind"]) != `"APP"` || string(in["holderRef"]) != `"capp1"` {
		t.Fatalf("holderRef must be the id teamAppID resolved, not the ref: %s", (*calls)[1].RawVars)
	}
	if string(in["appRef"]) != `"acme.com:eng"` || string(in["values"]) != `{"memory":["m1"]}` {
		t.Fatalf("appRef and values must stay as given: %s", (*calls)[1].RawVars)
	}
}

// TestGrant3383CreateAppHolderRefusesAnEmptyHolderID: --holder app with an
// explicitly empty --holder-id is a Usage refusal before anything is sent.
func TestGrant3383CreateAppHolderRefusesAnEmptyHolderID(t *testing.T) {
	srv, calls := attnServer(t, nil)
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "team", "grant", "create", "--app", "acme.com:eng",
		"--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app", "--holder-id", ""})
	err := root.Execute()
	if exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("exit %d err %v, want Usage", exitCodeFor(err), err)
	}
	if err == nil || !strings.Contains(err.Error(), "--holder-id needs a value") {
		t.Fatalf("refusal text: %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("the refusal must precede every request: %+v", *calls)
	}
}

// inputVars3383 decodes a request's variables.input for the create-wire pins.
func inputVars3383(t *testing.T, raw json.RawMessage, in *map[string]json.RawMessage) error {
	t.Helper()
	var vars map[string]json.RawMessage
	if err := json.Unmarshal(raw, &vars); err != nil {
		return err
	}
	return json.Unmarshal(vars["input"], in)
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
// The text leg (cli#3383 item 2) matches the HOLDER KIND cell of g1's row, not
// the header's APP column: Contains(out, "APP") passed with a WORKER holder.
func TestGrant3322AppListShowsAnAppHolderRow(t *testing.T) {
	page := `{"data":{"appGrants":{"total":1,"items":[` + appHeldGrant3322() + `]}}}`
	calls, out, _, err := runManage1846(t, map[string]string{"TeamAppGrants": page}, "team", "grant", "app-list", "acme.com:eng")
	if err != nil {
		t.Fatal(err)
	}
	if c := sent1846(t, calls); c.Vars["appRef"] != "acme.com:eng" {
		t.Fatalf("vars %v", c.Vars)
	}
	row := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "g1") {
			if row != "" {
				t.Fatalf("two lines name g1:\n%s", out)
			}
			row = line
		}
	}
	if row == "" || !strings.Contains(row, "APP") {
		t.Fatalf("the g1 row must carry the APP holder kind (the header column alone is not the pin):\n%s", out)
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
