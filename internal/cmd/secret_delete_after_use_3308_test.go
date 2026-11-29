package cmd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3308 (companion to hadron-server#5335): `secret update --delete-after-use`,
// `secret get`'s deleteAfterUse, and the hint on a refused auto-delete mark. Fake HTTP only.

// secret3308 is an App secret row; extra is appended inside the object (",\"k\":v").
func secret3308(protected bool, extra string) string {
	p := "false"
	if protected {
		p = "true"
	}
	return `{"id":"s1","ownerType":"app","ownerId":"app1","name":"deploy-token","kind":"generic","metadata":null,` +
		`"currentVersion":2,"protected":` + p + `,"createdAt":"2026-11-27T00:00:00Z","createdBy":"u1","updatedAt":"2026-11-27T00:00:00Z","updatedBy":"u1"` + extra + `}`
}

func updated3308(row string) map[string]string {
	return map[string]string{"UpdateSecretDeleteAfterUse": `{"data":{"updateSecret":` + row + `}}`}
}

// The flag pair on the wire: each spelling sends its value alone, once, on the flag's own document.
func TestSecretUpdateDeleteAfterUseWire3308(t *testing.T) {
	for _, tc := range []struct {
		flag string
		want bool
	}{
		{"--delete-after-use", true},
		{"--delete-after-use=false", false},
		{"--no-delete-after-use", false},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			row := secret3308(false, `,"deleteAfterUse":`+map[bool]string{true: "true", false: "false"}[tc.want])
			srv, calls := attnServer(t, updated3308(row))
			out, err := runSecretArgs3308(t, srv.URL, "update", "s1", tc.flag)
			if err != nil {
				t.Fatal(err)
			}
			if got := opsOf2631(calls); len(got) != 1 || got[0] != "UpdateSecretDeleteAfterUse" {
				t.Fatalf("one mutation, got %v", got)
			}
			want := `{"ref":"s1","deleteAfterUse":` + map[bool]string{true: "true", false: "false"}[tc.want] + `}`
			if got := string((*calls)[0].RawVars); got != want {
				t.Errorf("variables:\n got %s\nwant %s", got, want)
			}
			if !strings.Contains(out, "✓ updated secret deploy-token") || !strings.Contains(out, "delete after use: "+map[bool]string{true: "true", false: "false"}[tc.want]) {
				t.Errorf("receipt: %q", out)
			}
		})
	}
}

// --json on the flagged update carries the server's deleteAfterUse beside the secret fields.
func TestSecretUpdateDeleteAfterUseJSON3308(t *testing.T) {
	srv, _ := attnServer(t, updated3308(secret3308(false, `,"deleteAfterUse":true`)))
	out, err := runSecretArgs3308(t, srv.URL, "update", "s1", "--delete-after-use", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if e := json.Unmarshal([]byte(out), &got); e != nil {
		t.Fatal(e)
	}
	if got["deleteAfterUse"] != true || got["name"] != "deploy-token" || got["id"] != "s1" {
		t.Errorf("json: %s", out)
	}
}

// An unset flag sends no deleteAfterUse argument: the pre-existing documents are used.
func TestSecretUpdateWithoutTheFlagSendsNoDeleteAfterUse3308(t *testing.T) {
	for _, tc := range []struct {
		op   string
		args []string
	}{
		{"UpdateSecret", []string{"--meta", "env=prod"}},
		{"UpdateSecretProtected", []string{"--protected=false"}},
	} {
		t.Run(tc.op, func(t *testing.T) {
			srv, calls := attnServer(t, map[string]string{tc.op: `{"data":{"updateSecret":` + secret3308(false, "") + `}}`})
			out, err := runSecretArgs3308(t, srv.URL, append([]string{"update", "s1", "--json"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if raw := string((*calls)[0].RawVars); strings.Contains(raw, "deleteAfterUse") {
				t.Errorf("unset flag was sent: %s", raw)
			}
			if strings.Contains(out, "deleteAfterUse") {
				t.Errorf("the unflagged --json shape changed: %s", out)
			}
		})
	}
}

// The option rides with the other changes as given; the server judges the combination.
func TestSecretUpdateDeleteAfterUseWithOtherChanges3308(t *testing.T) {
	srv, calls := attnServer(t, updated3308(secret3308(false, `,"deleteAfterUse":true`)))
	if _, err := runSecretArgs3308(t, srv.URL, "update", "s1", "--delete-after-use", "--meta", "env=prod", "--protected=false"); err != nil {
		t.Fatal(err)
	}
	const want = `{"ref":"s1","metadata":{"env":"prod"},"protected":false,"deleteAfterUse":true}`
	if got := string((*calls)[0].RawVars); got != want {
		t.Errorf("variables:\n got %s\nwant %s", got, want)
	}

	refused := map[string]string{"UpdateSecretDeleteAfterUse": serverRefusal2720("BAD_USER_INPUT", "On a protected secret, change deleteAfterUse on its own.")}
	srv, calls = attnServer(t, refused)
	_, err := runSecretArgs3308(t, srv.URL, "update", "s1", "--delete-after-use", "--meta", "env=prod")
	if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "change deleteAfterUse on its own") || len(*calls) != 1 {
		t.Errorf("the server's refusal passes through: exit=%d calls=%d %v", exitCodeFor(err), len(*calls), err)
	}
}

// On a protected secret the change is staged: the request id and URL byte for byte, one
// mutation, exit 5, and nothing else is called (the ceremony is a person's).
func TestSecretUpdateDeleteAfterUseStaged3308(t *testing.T) {
	const url = "https://portal.example/secret-change/req-3308?a=1&b=%2F"
	for _, flag := range []string{"--delete-after-use", "--no-delete-after-use"} {
		t.Run(flag, func(t *testing.T) {
			srv, calls := attnServer(t, map[string]string{"UpdateSecretDeleteAfterUse": `{"errors":[{"message":"needs passkey","path":["updateSecret"],"extensions":{"code":"SECRET_PROTECTED_NEEDS_PASSKEY","requestId":"req-3308","ceremonyUrl":` + mustJSON2631(url) + `}}]}`})
			out, err := runSecretArgs3308(t, srv.URL, "update", "s1", flag)
			if err == nil || exitCodeFor(err) != exitcode.Conflict {
				t.Fatalf("exit=%d want %d: %v", exitCodeFor(err), exitcode.Conflict, err)
			}
			for _, want := range []string{"staged, not applied: the delete-after-use change of the secret", "request id: req-3308", "ceremony URL: " + url + "\n"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("missing %q in %q", want, err.Error())
				}
			}
			if out != "" || len(*calls) != 1 {
				t.Errorf("one mutation and no success output: calls=%v out=%q", opsOf2631(calls), out)
			}
		})
	}
}

// A returned secret that does not report the asked value is not a success.
func TestSecretUpdateDeleteAfterUseUnconfirmed3308(t *testing.T) {
	for name, row := range map[string]string{
		"other value": secret3308(true, `,"deleteAfterUse":false`),
		"no value":    secret3308(true, ""),
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := attnServer(t, updated3308(row))
			out, err := runSecretArgs3308(t, srv.URL, "update", "s1", "--delete-after-use")
			if err == nil || exitCodeFor(err) != exitcode.Unavailable || !strings.Contains(err.Error(), "not confirmed") || out != "" {
				t.Errorf("exit=%d out=%q err=%v", exitCodeFor(err), out, err)
			}
		})
	}
}

func TestSecretUpdateDeleteAfterUseContradictionSendsNothing3308(t *testing.T) {
	for _, args := range [][]string{
		{"--delete-after-use", "--no-delete-after-use"},
		{"--no-delete-after-use=false"},
		{"--delete-after-use", "false"},
		{"--no-delete-after-use", "false"}, // cli#3315 item 1: the --no- spelling is refused too
	} {
		srv, calls := attnServer(t, map[string]string{})
		_, err := runSecretArgs3308(t, srv.URL, append([]string{"update", "s1"}, args...)...)
		if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "delete-after-use") || len(*calls) != 0 {
			t.Errorf("%v: exit=%d calls=%d err=%v", args, exitCodeFor(err), len(*calls), err)
		}
	}
}

// cli#3315 item 1: a detached value after either spelling names the flag, not the argument count.
func TestSecretUpdateDetachedValueNamesTheFlag3315(t *testing.T) {
	for _, flag := range []string{"--delete-after-use", "--no-delete-after-use"} {
		srv, calls := attnServer(t, map[string]string{})
		_, err := runSecretArgs3308(t, srv.URL, "update", "s1", flag, "false")
		if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "takes no separate value: drop the separate value and write --delete-after-use or --no-delete-after-use") || len(*calls) != 0 {
			t.Errorf("%s false: exit=%d calls=%d err=%v", flag, exitCodeFor(err), len(*calls), err)
		}
	}
}

func TestSecretGetShowsDeleteAfterUse3308(t *testing.T) {
	srv, _ := attnServer(t, map[string]string{"Secret": `{"data":{"secret":` + secret3308(true, `,"deleteAfterUse":true`) + `}}`})
	out, err := runSecretArgs3308(t, srv.URL, "get", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "delete after use: true") {
		t.Errorf("text: %q", out)
	}
	out, err = runSecretArgs3308(t, srv.URL, "get", "s1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if e := json.Unmarshal([]byte(out), &got); e != nil || got["deleteAfterUse"] != true {
		t.Errorf("json: %v %s", e, out)
	}
}

// A server without the field keeps `secret get` working: one retry on the older document,
// deleteAfterUse null (unknown is never printed as false). Any other failure is not retried.
func TestSecretGetOnAServerWithoutTheField3308(t *testing.T) {
	unknown := `{"errors":[{"message":"Cannot query field \"deleteAfterUse\" on type \"Secret\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	srv, calls := attnServer(t, map[string]string{"Secret": unknown, "SecretWithoutDeleteAfterUse": `{"data":{"secret":` + secret3308(false, "") + `}}`})
	out, err := runSecretArgs3308(t, srv.URL, "get", "s1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"deleteAfterUse": null`) {
		t.Errorf("json: %s", out)
	}
	if got := opsOf2631(calls); len(got) != 2 {
		t.Errorf("calls: %v", got)
	}
	out, err = runSecretArgs3308(t, srv.URL, "get", "s1")
	if err != nil || !strings.Contains(out, "delete after use: -") {
		t.Errorf("text: %v %q", err, out)
	}

	srv, calls = attnServer(t, map[string]string{"Secret": serverRefusal2720("FORBIDDEN", "no")})
	if _, err := runSecretArgs3308(t, srv.URL, "get", "s1"); err == nil || exitCodeFor(err) != exitcode.Forbidden || len(*calls) != 1 {
		t.Errorf("exit=%d calls=%d %v", exitCodeFor(err), len(*calls), err)
	}
}

// SECRET_AUTO_DELETE_NOT_ALLOWED covers two causes the server answers identically, so the CLI
// keeps the permission exit and the server's message and names both causes and the way out.
func TestSecretClientIssueAutoDeleteRefusalNamesBothCauses3308(t *testing.T) {
	const message = "You may not set an auto-delete mark for this secret."
	srv, calls := attnServer(t, map[string]string{"IssueSecretReadClient": serverRefusal2720("SECRET_AUTO_DELETE_NOT_ALLOWED", message)})
	_, _, err := runSecretClient2631(t, srv.URL, "issue", "s1", "--reason", "r", "--auto-delete", "--max-reads", "1")
	if err == nil || exitCodeFor(err) != exitcode.Forbidden || len(*calls) != 1 {
		t.Fatalf("exit=%d calls=%d %v", exitCodeFor(err), len(*calls), err)
	}
	for _, want := range []string{message, "neither manage the App nor wrote the secret's current version", "protected and its delete-after-use option is off", "hadron secret update <id|urn> --delete-after-use", "passkey"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %q", want, err.Error())
		}
	}
}

func runSecretArgs3308(t *testing.T, srvURL string, args ...string) (stdout string, err error) {
	t.Helper()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append(append([]string{"secret"}, args...), "--server", srvURL))
	err = root.Execute()
	return out.String(), err
}

// cli#3345 item 2: with no id, a detached value after either spelling is refused with zero calls (the
// refusal names the flag, not "accepts 1 arg").
func TestSecretUpdateDetachedValueWithNoIDSendsNothing3345(t *testing.T) {
	for _, flag := range []string{"--delete-after-use", "--no-delete-after-use"} {
		srv, calls := attnServer(t, map[string]string{})
		_, err := runSecretArgs3308(t, srv.URL, "update", flag, "false")
		if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), flag+" takes no separate value") || len(*calls) != 0 {
			t.Errorf("update %s false: exit=%d calls=%d err=%v", flag, exitCodeFor(err), len(*calls), err)
		}
	}
}

// cli#3345 item 8 (the pin branch): the two ATTACHED false spellings are not symmetric, on purpose.
// --delete-after-use=false is the ordinary bool form and sends false (clears the mark, as #3308 pins);
// --no-delete-after-use=false would mean "do not not delete", asks for nothing, and is refused.
func TestSecretUpdateAttachedFalseSpellings3345(t *testing.T) {
	srv, calls := attnServer(t, updated3308(secret3308(false, `,"deleteAfterUse":false`)))
	if _, err := runSecretArgs3308(t, srv.URL, "update", "s1", "--delete-after-use=false"); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 {
		t.Fatalf("one call: %v", opsOf2631(calls))
	}
	var vars map[string]any
	if err := json.Unmarshal((*calls)[0].RawVars, &vars); err != nil {
		t.Fatal(err)
	}
	if v, ok := vars["deleteAfterUse"]; !ok || v != false {
		t.Errorf("--delete-after-use=false sends deleteAfterUse:false: %v", vars)
	}
	srv, calls = attnServer(t, map[string]string{})
	_, err := runSecretArgs3308(t, srv.URL, "update", "s1", "--no-delete-after-use=false")
	if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "asks for nothing") || len(*calls) != 0 {
		t.Errorf("--no-delete-after-use=false is refused as asking for nothing: exit=%d calls=%d err=%v", exitCodeFor(err), len(*calls), err)
	}
}

// ---- cli#3315 pins ----

// renderJSON3315 renders err the way the root does under --json and returns the error envelope.
func renderJSON3315(t *testing.T, err error) map[string]any {
	t.Helper()
	f, out := testFactory(t)
	f.JSON = true
	renderError(f, err)
	var env struct {
		Error map[string]any `json:"error"`
	}
	if e := json.Unmarshal([]byte(out.String()), &env); e != nil {
		t.Fatal(e, out.String())
	}
	return env.Error
}

// A flagged update against a server that predates the field is refused as the server answers it:
// one call on the flagged document, no retry on an older one (a retry would drop the flag silently).
func TestSecretUpdateDeleteAfterUseOnAServerWithoutTheField3315(t *testing.T) {
	unknown := `{"errors":[{"message":"Unknown argument \"deleteAfterUse\" on field \"Mutation.updateSecret\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	// cli#3345 item 5: the "UpdateSecret" key holds a SUCCESS response on purpose, a retry tripwire: a client that
	// fell back to the older document (dropping the flag) would succeed silently and the call list below would
	// show it. A refusal with no retry is the contract.
	srv, calls := attnServer(t, map[string]string{"UpdateSecretDeleteAfterUse": unknown, "UpdateSecret": updated3308(secret3308(false, ""))["UpdateSecretDeleteAfterUse"]})
	out, err := runSecretArgs3308(t, srv.URL, "update", "s1", "--delete-after-use")
	if err == nil || out != "" {
		t.Fatalf("a refusal is expected: exit=%d out=%q err=%v", exitCodeFor(err), out, err)
	}
	// cli#3345 item 1: the exit class this answer maps to, pinned as the sibling tests do.
	if got := exitCodeFor(err); got != exitcode.Usage {
		t.Errorf("GRAPHQL_VALIDATION_FAILED maps to exit %d, want %d", got, exitcode.Usage)
	}
	if got := opsOf2631(calls); len(got) != 1 || got[0] != "UpdateSecretDeleteAfterUse" {
		t.Errorf("one call on the flagged document and no retry without the flag: %v", got)
	}
}

// The auto-delete hint as rendered: the server's message, then both causes and the way out on stderr's
// error line, and under --json the envelope keeps the server's code beside the exit class.
func TestSecretClientIssueAutoDeleteHintRendered3315(t *testing.T) {
	const message = "You may not set an auto-delete mark for this secret."
	srv, _ := attnServer(t, map[string]string{"IssueSecretReadClient": serverRefusal2720("SECRET_AUTO_DELETE_NOT_ALLOWED", message)})
	_, _, err := runSecretClient2631(t, srv.URL, "issue", "s1", "--reason", "r", "--auto-delete", "--max-reads", "1")
	if err == nil {
		t.Fatal("expected a refusal")
	}
	// Human path: the error line goes to stderr as "hadron: <msg>", nothing to stdout.
	f, out := testFactory(t)
	var errOut strings.Builder
	f.IOStreams.ErrOut = &errOut
	renderError(f, err)
	if out.String() != "" {
		t.Errorf("the human path writes nothing to stdout: %q", out.String())
	}
	const hintStart = message + "\nThe server refuses the mark with this one answer for either cause"
	if !strings.HasPrefix(errOut.String(), "hadron: "+hintStart) {
		t.Errorf("stderr is the server's message then the hint: %q", errOut.String())
	}
	if !strings.Contains(errOut.String(), "hadron secret update <id|urn> --delete-after-use") {
		t.Errorf("the way out is named: %q", errOut.String())
	}
	// --json: with nothing written yet the envelope goes to stdout. `code` is the exit number,
	// `serverCode` the server's own.
	env := renderJSON3315(t, err)
	if got := env["code"]; got != float64(exitcode.Forbidden) {
		t.Errorf("code is the exit number %d: %v", exitcode.Forbidden, env)
	}
	if got := env["serverCode"]; got != "SECRET_AUTO_DELETE_NOT_ALLOWED" {
		t.Errorf("serverCode is the server's: %v", env)
	}
	if msg, _ := env["message"].(string); !strings.HasPrefix(msg, hintStart) {
		t.Errorf("the envelope message is the server's message then the hint: %v", env)
	}
}

// The staged flagged update under --json (cor:sec:070:02): the request id and ceremonyUrl are handed
// over and no ceremony call is made, only the one mutation.
func TestSecretUpdateDeleteAfterUseStagedJSON3315(t *testing.T) {
	const url = "https://portal.example/secret-change/req-3315"
	srv, calls := attnServer(t, map[string]string{"UpdateSecretDeleteAfterUse": `{"errors":[{"message":"needs passkey","path":["updateSecret"],"extensions":{"code":"SECRET_PROTECTED_NEEDS_PASSKEY","requestId":"req-3315","ceremonyUrl":"` + url + `"}}]}`})
	out, err := runSecretArgs3308(t, srv.URL, "update", "s1", "--delete-after-use", "--json")
	if err == nil || exitCodeFor(err) != exitcode.Conflict || out != "" {
		t.Fatalf("exit=%d out=%q err=%v", exitCodeFor(err), out, err)
	}
	env := renderJSON3315(t, err)
	raw, _ := json.Marshal(env)
	for _, want := range []string{"req-3315", url} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the envelope hands over %q: %s", want, raw)
		}
	}
	if got := opsOf2631(calls); len(got) != 1 || got[0] != "UpdateSecretDeleteAfterUse" {
		t.Errorf("the CLI never completes the request: calls=%v", got)
	}
}

// An org or user secret with the flag: the CLI sends it and the server's refusal passes through unchanged.
func TestSecretUpdateDeleteAfterUseOnANonAppSecretPassesTheRefusal3315(t *testing.T) {
	const message = "delete-after-use is only for App secrets."
	srv, calls := attnServer(t, map[string]string{"UpdateSecretDeleteAfterUse": serverRefusal2720("BAD_USER_INPUT", message)})
	for _, flag := range []string{"--delete-after-use", "--no-delete-after-use"} {
		_, err := runSecretArgs3308(t, srv.URL, "update", "hrn:secret:acme.com:poll-auth", flag)
		if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), message) {
			t.Errorf("%s: exit=%d err=%v", flag, exitCodeFor(err), err)
		}
	}
	if len(*calls) != 2 {
		t.Errorf("each ask reaches the server: %v", opsOf2631(calls))
	}
}

// --protected with the flag rides in one call; the server judges the pair.
func TestSecretUpdateProtectedWithDeleteAfterUse3315(t *testing.T) {
	srv, calls := attnServer(t, updated3308(secret3308(false, `,"deleteAfterUse":true`)))
	if _, err := runSecretArgs3308(t, srv.URL, "update", "s1", "--protected=false", "--delete-after-use"); err != nil {
		t.Fatal(err)
	}
	if got := opsOf2631(calls); len(got) != 1 || got[0] != "UpdateSecretDeleteAfterUse" {
		t.Fatalf("one flagged call: %v", got)
	}
	var vars map[string]any
	if err := json.Unmarshal((*calls)[0].RawVars, &vars); err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"ref": "s1", "protected": false, "deleteAfterUse": true}; !reflect.DeepEqual(vars, want) {
		t.Errorf("variables:\n got %v\nwant %v", vars, want)
	}
	refused := serverRefusal2720("BAD_USER_INPUT", "Turning protection off clears delete-after-use.")
	srv, calls = attnServer(t, map[string]string{"UpdateSecretDeleteAfterUse": refused})
	_, err := runSecretArgs3308(t, srv.URL, "update", "s1", "--protected=false", "--delete-after-use")
	if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "clears delete-after-use") || len(*calls) != 1 {
		t.Errorf("the server's refusal passes through: exit=%d calls=%d %v", exitCodeFor(err), len(*calls), err)
	}
}
