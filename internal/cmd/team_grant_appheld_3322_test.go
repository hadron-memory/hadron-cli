package cmd

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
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
// query), or the id teamAppID resolves from a ref that is not an id — plus
// values and appRef as given. Red-first mutants, the evidence in the PR body:
// the holder-kind flip to WORKER, and the dropped or blanked holder ref.
func TestGrant3383CreateAppHolderSendsTheAppsIDAsGiven(t *testing.T) {
	appID := "caaaaaaaaaaaaaaaaaaaaaaa1" // a cuid: c + 24 lowercase alphanumerics, what IsAppID admits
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
	got := *calls
	// Session is the worker-session header on the request: a person's create
	// goes out unbound, so the empty value is itself part of the pin.
	if len(got) != 1 || got[0].Op != "TeamCreateGrant" || got[0].Session != "" {
		t.Fatalf("the id form must send exactly the unbound create: %+v", got)
	}
	in := createInputVars3383(t, got[0].RawVars)
	if string(in["holderKind"]) != `"APP"` || string(in["holderRef"]) != `"`+appID+`"` {
		t.Fatalf("holderKind must be APP with the App's own id as holderRef: %s", got[0].RawVars)
	}
	if string(in["appRef"]) != `"`+appID+`"` || string(in["action"]) != `"memory.read"` ||
		string(in["reason"]) != `"r"` {
		t.Fatalf("appRef, action and reason must be as given: %s", got[0].RawVars)
	}
	jsonEqual3383(t, in["values"], `{"memory":["m1"]}`)
	if !strings.Contains(out.String(), "holderKind: APP") {
		t.Fatalf("create output lacks the APP holder:\n%s", out.String())
	}
}

// TestGrant3383CreateAppHolderResolvesARefToTheAppsID: the resolve form, for
// every --app spelling that is NOT an id — a root:slug URN, and a c-shaped
// string too short to be a cuid (the id-detection boundary: only the two PK
// shapes pass through, everything else is read once). The id teamAppID returns
// fills holderRef and nothing else; appRef keeps the ref as given.
func TestGrant3383CreateAppHolderResolvesARefToTheAppsID(t *testing.T) {
	for _, tc := range []struct{ name, ref string }{
		{"root-slug URN", "acme.com:eng"},
		{"c-shaped non-id", "capp1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := attnServer(t, map[string]string{
				"TeamAppIdentity": `{"data":{"app":{"id":"capp1","urn":"hrn:app:acme.com:eng","name":"Eng"}}}`,
				"TeamCreateGrant": `{"data":{"createGrant":` + appHeldGrant3322() + `}}`,
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"--server", srv.URL, "team", "grant", "create", "--app", tc.ref,
				"--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app"})
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			got := *calls
			if len(got) != 2 || got[0].Op != "TeamAppIdentity" || got[1].Op != "TeamCreateGrant" {
				t.Fatalf("a non-id --app must resolve the App first, then create: %+v", got)
			}
			var idVars map[string]json.RawMessage
			if err := json.Unmarshal(got[0].RawVars, &idVars); err != nil || string(idVars["appRef"]) != `"`+tc.ref+`"` {
				t.Fatalf("identity vars %s (%v)", got[0].RawVars, err)
			}
			in := createInputVars3383(t, got[1].RawVars)
			if string(in["holderKind"]) != `"APP"` || string(in["holderRef"]) != `"capp1"` {
				t.Fatalf("holderRef must be the id teamAppID resolved, not the ref: %s", got[1].RawVars)
			}
			if string(in["appRef"]) != `"`+tc.ref+`"` {
				t.Fatalf("appRef must stay as given: %s", got[1].RawVars)
			}
			jsonEqual3383(t, in["values"], `{"memory":["m1"]}`)
		})
	}
}

// TestGrant3383CreateAppHolderSendsAnExplicitHolderIDAsGiven pins the current
// behaviour at the other edge of the refusal: a NON-empty --holder-id with
// --holder app is sent as given — no resolve, the ref is already set — for the
// server to judge, exactly as --values is. The local refusal covers only the
// empty value; widening it would be a production change outside this test-only
// issue (the gate scoped the optional leg to the empty case).
func TestGrant3383CreateAppHolderSendsAnExplicitHolderIDAsGiven(t *testing.T) {
	srv, calls := attnServer(t, map[string]string{
		"TeamCreateGrant": `{"data":{"createGrant":` + appHeldGrant3322() + `}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "team", "grant", "create", "--app", "acme.com:eng",
		"--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app", "--holder-id", "wkr9"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	got := *calls
	if len(got) != 1 || got[0].Op != "TeamCreateGrant" {
		t.Fatalf("an explicit holder id must be sent, not resolved: %+v", got)
	}
	in := createInputVars3383(t, got[0].RawVars)
	if string(in["holderKind"]) != `"APP"` || string(in["holderRef"]) != `"wkr9"` {
		t.Fatalf("the explicit holder id must reach the wire as given: %s", got[0].RawVars)
	}
	if string(in["appRef"]) != `"acme.com:eng"` {
		t.Fatalf("appRef must stay as given: %s", got[0].RawVars)
	}
}

// TestGrant3383CreateAppHolderRefusesAnEmptyHolderID: --holder app with an
// explicitly empty --holder-id is a Usage refusal before anything is sent, for
// both --app spellings (the flag is present but valueless; an absent flag is
// the ordinary app-held form above).
func TestGrant3383CreateAppHolderRefusesAnEmptyHolderID(t *testing.T) {
	for _, tc := range []struct{ name, app string }{
		{"root-slug URN", "acme.com:eng"},
		{"id form", "caaaaaaaaaaaaaaaaaaaaaaa1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := attnServer(t, nil)
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"--server", srv.URL, "team", "grant", "create", "--app", tc.app,
				"--action", "memory.read", "--values", `{"memory":["m1"]}`, "--reason", "r", "--holder", "app", "--holder-id", ""})
			err := root.Execute()
			if err == nil {
				t.Fatal("an explicitly empty --holder-id must be refused")
			}
			if exitCodeFor(err) != exitcode.Usage {
				t.Fatalf("exit %d err %v, want Usage", exitCodeFor(err), err)
			}
			if !strings.Contains(err.Error(), "--holder-id needs a value") {
				t.Fatalf("refusal text: %v", err)
			}
			if len(*calls) != 0 {
				t.Fatalf("the refusal must precede every request: %+v", *calls)
			}
		})
	}
}

// createInputVars3383 decodes a create request's variables.input; it fails the
// test itself on a request that is not what the pins describe.
func createInputVars3383(t *testing.T, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var vars map[string]json.RawMessage
	if err := json.Unmarshal(raw, &vars); err != nil {
		t.Fatalf("request variables are not JSON: %s (%v)", raw, err)
	}
	var in map[string]json.RawMessage
	if err := json.Unmarshal(vars["input"], &in); err != nil {
		t.Fatalf("request input is not JSON: %s (%v)", vars["input"], err)
	}
	return in
}

// jsonEqual3383 fails the test unless the sent JSON value equals want as
// parsed JSON — not raw bytes: serialization order and spacing are not the
// contract, and the fatal carries both sides when they differ.
func jsonEqual3383(t *testing.T, raw json.RawMessage, want string) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal(raw, &a); err != nil {
		t.Fatalf("sent value is not JSON: %s (%v)", raw, err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("wanted value is not JSON: %s (%v)", want, err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("values must be equal as parsed JSON:\n  sent:  %s\n  want:  %s", raw, want)
	}
}

// tableCells3383 splits one rendered text-table line into its cells:
// output.NewTable renders through tabwriter with padding 2, so cells are
// separated by runs of two or more spaces and never by one.
var tableCells3383 = regexp.MustCompile(` {2,}`)

// appListHolderCell3383 returns the HOLDER KIND cell of the app-list text
// table's row whose ID cell is id. Each line is split into cells by runs of
// two or more spaces and the value is taken at the HOLDER KIND header's field
// index — no byte-offset arithmetic, so multibyte content in an earlier cell
// cannot shift the read (tabwriter aligns columns by rune count, not bytes).
// A line counts as a row only when it splits into exactly the header's cell
// count; every other line is skipped. That filter alone can be fooled: a line
// with one dropped field (an empty cell renders zero-width, merging its two
// paddings) and one cell whose content carries its own run of two spaces
// cancels out in the count and is read at the wrong boundary — so a line
// that does split to the header's count is further held to the table's own
// shape: its HOLDER KIND cell must be APP or WORKER, and any other value is
// refused loudly with the offending line named (3398 F1: fail loudly rather
// than skip — a silent skip would hide a malformed fixture while the misread
// travels). When the row being looked for never matched, the fatal prints
// the whole output, skipped lines included (3398 F2: it never named just the
// one row). The ID match is exact — no substring: g1 must not catch g10.
func appListHolderCell3383(t testing.TB, out, id string) string {
	t.Helper()
	lines := strings.Split(out, "\n")
	if len(lines) < 2 {
		t.Fatalf("no table in output:\n%s", out)
	}
	heads := tableCells3383.Split(strings.TrimRight(lines[0], " "), -1)
	kindAt := -1
	for i, h := range heads {
		if h == "HOLDER KIND" {
			kindAt = i
			break
		}
	}
	if kindAt < 0 {
		t.Fatalf("header lacks a HOLDER KIND column:\n%s", lines[0])
	}
	found, kind := false, ""
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cells := tableCells3383.Split(strings.TrimRight(line, " "), -1)
		if len(cells) != len(heads) {
			continue
		}
		if k := cells[kindAt]; k != "APP" && k != "WORKER" {
			t.Fatalf("a row's HOLDER KIND cell is neither APP nor WORKER (got %q) — the row was read at the wrong boundary; offending line %q:\n%s",
				k, line, out)
		}
		if cells[0] != id {
			continue
		}
		if found {
			t.Fatalf("two rows carry the id %q:\n%s", id, out)
		}
		found, kind = true, cells[kindAt]
	}
	if !found {
		t.Fatalf("no row carries the id %q:\n%s", id, out)
	}
	return kind
}

// stopTest3398 is the panic failNowRecorder3398 raises where a real testing.T
// would exit the goroutine through FailNow, which a stub cannot do.
type stopTest3398 struct{ msg string }

// failNowRecorder3398 stands in for a *testing.T where a helper's loud
// refusal must be pinned without ending the test: the first Fatalf raises
// stopTest3398 carrying its message. Only Helper and Fatalf are safe to call
// on it.
type failNowRecorder3398 struct{ testing.TB }

func (r *failNowRecorder3398) Helper() {}
func (r *failNowRecorder3398) Fatalf(format string, args ...any) {
	panic(stopTest3398{msg: fmt.Sprintf(format, args...)})
}

// refused3398 runs fn against a fresh recorder and returns the message of the
// first Fatalf it raised; it fails the test when fn returned without
// refusing. Anything fn re-panics with that is not a stopTest3398 propagates.
func refused3398(t *testing.T, fn func(tb testing.TB)) (msg string) {
	t.Helper()
	defer func() {
		if rec := recover(); rec != nil {
			stop, ok := rec.(stopTest3398)
			if !ok {
				panic(rec)
			}
			msg = stop.msg
		}
	}()
	fn(&failNowRecorder3398{TB: t})
	t.Fatalf("the helper returned normally instead of refusing")
	return ""
}

// F1 (3398): a line that splits to the header's cell count but whose HOLDER
// KIND cell is neither APP nor WORKER was read at the wrong boundary. The
// malformed rows below hold the underlying fields ID=g1/g2, KIND empty,
// SCOPE "memory.read  grant scope" — the scope's own inner run of two spaces
// — so the renderer emits one merged four-space run where the empty KIND
// cell sits (its two paddings join around zero content width): the dropped
// field and the content's added split cancel in the count, and the scope
// text lands in the KIND slot. The helper must refuse such a row loudly,
// naming it, instead of returning the misread.
func TestAppListHolderCell3398RefusesARowWhoseKindCellIsNotAKind(t *testing.T) {
	const out = "ID  HOLDER KIND  SCOPE\n" +
		"g1    memory.read  grant scope\n"
	msg := refused3398(t, func(tb testing.TB) {
		appListHolderCell3383(tb, out, "g1")
	})
	if !strings.Contains(msg, "g1    memory.read  grant scope") {
		t.Fatalf("the refusal must name the offending row:\n%s", msg)
	}
	if !strings.Contains(msg, "memory.read") {
		t.Fatalf("the refusal must name the misread kind cell:\n%s", msg)
	}
	// The refusal covers every count-passing line, not only the row being
	// looked for: a malformed sibling row must refuse the read even when the
	// target row itself is well formed.
	const sib = "ID  HOLDER KIND  SCOPE\n" +
		"g1  APP  memory.read\n" +
		"g2    memory.read  grant scope\n"
	msg = refused3398(t, func(tb testing.TB) {
		appListHolderCell3383(tb, sib, "g1")
	})
	if !strings.Contains(msg, "g2    memory.read  grant scope") {
		t.Fatalf("the refusal must name the malformed sibling row:\n%s", msg)
	}
}

// Control for F1: well-formed rows keep resolving, so the refusal pins the
// malformed shape, not the table.
func TestAppListHolderCell3398StillReadsWellFormedRows(t *testing.T) {
	const out = "ID  HOLDER KIND  SCOPE\n" +
		"g1  APP  memory.read\n" +
		"g2  WORKER  grant:read\n"
	if got := appListHolderCell3383(t, out, "g1"); got != "APP" {
		t.Fatalf("the g1 row's HOLDER KIND cell is %q, want APP:\n%s", got, out)
	}
	if got := appListHolderCell3383(t, out, "g2"); got != "WORKER" {
		t.Fatalf("the g2 row's HOLDER KIND cell is %q, want WORKER:\n%s", got, out)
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
// The text leg (cli#3383 item 2) reads the HOLDER KIND CELL of g1's row, not a
// substring: the old Contains(out, "APP") passed with a WORKER holder, because
// the header's own APP column matched. appListHolderCell3383 takes the cell at
// the HOLDER KIND header's field index, and the WORKER control below re-runs
// the page with a WORKER-held grant (managerGrant1846 unchanged) to show the
// leg discriminates the cell, not the header.
func TestGrant3322AppListShowsAnAppHolderRow(t *testing.T) {
	page := `{"data":{"appGrants":{"total":1,"items":[` + appHeldGrant3322() + `]}}}`
	calls, out, _, err := runManage1846(t, map[string]string{"TeamAppGrants": page}, "team", "grant", "app-list", "acme.com:eng")
	if err != nil {
		t.Fatal(err)
	}
	if c := sent1846(t, calls); c.Vars["appRef"] != "acme.com:eng" {
		t.Fatalf("vars %v", c.Vars)
	}
	if got := appListHolderCell3383(t, out, "g1"); got != "APP" {
		t.Fatalf("the g1 row's HOLDER KIND cell is %q, want APP:\n%s", got, out)
	}
	workerPage := `{"data":{"appGrants":{"total":1,"items":[` + managerGrant1846 + `]}}}`
	_, wout, _, err := runManage1846(t, map[string]string{"TeamAppGrants": workerPage}, "team", "grant", "app-list", "acme.com:eng")
	if err != nil {
		t.Fatal(err)
	}
	if got := appListHolderCell3383(t, wout, "g1"); got != "WORKER" {
		t.Fatalf("the WORKER control row's HOLDER KIND cell is %q, want WORKER (the header's APP column must not satisfy the leg):\n%s", got, wout)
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
