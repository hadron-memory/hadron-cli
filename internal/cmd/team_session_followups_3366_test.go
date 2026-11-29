package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3366 (E1-E13) and #3372 (G1-G6): the deferred P3 follow-ups of #3358's and #3368's review seats, built
// as one change. The pins that need the exit helper live in team_session_followups_helper_3366_test.go.

// editServedPage3366 returns a SessionServedPrompts answer whose items were rewritten by edit, or fails the test with
// a readable message when the fixture's shape drifted.
func editServedPage3366(t *testing.T, served string, edit func(items []any) []any) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(served), &doc); err != nil {
		t.Fatalf("the served-prompts fixture is not JSON: %v", err)
	}
	data, _ := doc["data"].(map[string]any)
	session, _ := data["session"].(map[string]any)
	page, _ := session["servedPrompts"].(map[string]any)
	items, ok := page["items"].([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("the served-prompts fixture drifted: want data.session.servedPrompts.items, got %s", served)
	}
	page["items"] = edit(items)
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// An error entry of the GraphQL envelope, at a path (nil: no path).
func gqlError3366(code string, path ...string) string {
	p := ""
	if len(path) > 0 {
		quoted := make([]string, len(path))
		for i, s := range path {
			quoted[i] = `"` + s + `"`
		}
		p = `"path":[` + strings.Join(quoted, ",") + `],`
	}
	return `{"message":"m-` + code + `",` + p + `"extensions":{"code":"` + code + `"}}`
}

func gqlErrors3366(errs ...string) string {
	return `{"data":null,"errors":[` + strings.Join(errs, ",") + `]}`
}

// E12 + G3: the decision's refusal wins over a worker the credential is not shown. The server judged the visibility
// of the pointer and chose to answer, so exit 5 with the refusal code, never exit 4; the worker's name comes from the
// binding, which holds it. Pinned in both output modes.
func TestSessionBootPromptRefusalWinsOverANullWorker3372(t *testing.T) {
	refusedNoWorker := `{"data":{"sessionBootPrompt":{"served":null,"refusal":"BOOT_PROMPT_NOT_APPROVED"},"worker":null}}`
	for _, args := range [][]string{nil, {"--json"}} {
		bindWorktree(t)
		out, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": refusedNoWorker, "SessionServedPrompts": sessionServed3341(6)}, args...)
		if got := exitCodeFor(err); got != exitcode.Conflict {
			t.Fatalf("%v: a refusal with worker null exits %d (the refusal), got %d: %v", args, exitcode.Conflict, got, err)
		}
		if !strings.Contains(err.Error(), "BOOT_PROMPT_NOT_APPROVED") || !strings.Contains(err.Error(), "Iris") {
			t.Errorf("%v: the refusal code and the bound worker's name are in the message: %v", args, err)
		}
		if args != nil {
			var d struct {
				Worker   *struct{ ID, Name string } `json:"worker"`
				NextBind struct{ Refusal *string }  `json:"nextBind"`
			}
			if e := json.Unmarshal([]byte(out), &d); e != nil {
				t.Fatalf("--json: %v\n%s", e, out)
			}
			if d.NextBind.Refusal == nil || *d.NextBind.Refusal != "BOOT_PROMPT_NOT_APPROVED" {
				t.Errorf("--json carries the refusal: %s", out)
			}
			if d.Worker == nil || d.Worker.ID != "wkr1" || d.Worker.Name != "Iris" {
				t.Errorf("the worker object is the binding's (wkr1, Iris), never null: %s", out)
			}
		}
	}
	// No refusal and no worker is still exit 4 (the existing branch).
	bindWorktree(t)
	_, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": `{"data":{"sessionBootPrompt":{"served":{"pointerLevel":"WORKER","compiledNodeId":"cmp1","servedRevSeq":8},"refusal":null},"worker":null}}`})
	if exitCodeFor(err) != exitcode.NotFound {
		t.Errorf("a revision with no worker shown exits %d, got %v", exitcode.NotFound, err)
	}
}

// G2 + E13: BAD_USER_INPUT is "no such session" only as the ONLY error and at sessionBootPrompt's own path.
func TestSessionBootPromptBadUserInputIsAttributedByPath3372(t *testing.T) {
	cases := []struct {
		name, body string
		exit       int
		unknown    bool
	}{
		{"at sessionBootPrompt", gqlErrors3366(gqlError3366("BAD_USER_INPUT", "sessionBootPrompt")), exitcode.NotFound, true},
		{"at worker, the other field of the request", gqlErrors3366(gqlError3366("BAD_USER_INPUT", "worker")), exitcode.Usage, false},
		{"no path", gqlErrors3366(gqlError3366("BAD_USER_INPUT")), exitcode.Usage, false},
		{"beside a real failure", gqlErrors3366(gqlError3366("BAD_USER_INPUT", "sessionBootPrompt"), gqlError3366("INTERNAL_SERVER_ERROR", "worker")), exitcode.Error, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bindWorktree(t)
			_, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": c.body})
			if err == nil {
				t.Fatal("an error answer is an error")
			}
			if got := strings.Contains(err.Error(), "knows no session"); got != c.unknown {
				t.Errorf("\"knows no session\" = %v, want %v: %v", got, c.unknown, err)
			}
			if got := exitCodeFor(err); got != c.exit {
				t.Errorf("exit %d, want %d: %v", got, c.exit, err)
			}
		})
	}
}

// E13 + G2 + G6 (recover): not-visible requires the masking code alone at sessionBootPrompt; anything else is an
// unread section (kind error, exit 7). A server without the field (schema skew) is not "not visible" either.
func TestSessionRecoverNotVisibleIsStrict3366(t *testing.T) {
	skew := gqlErrors3366(`{"message":"Cannot query field \"sessionBootPrompt\" on type \"Query\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`)
	cases := []struct {
		name, body, kind string
		exit             int
	}{
		{"masked alone", gqlErrors3366(gqlError3366("BAD_USER_INPUT", "sessionBootPrompt")), "not-visible", 0},
		{"beside a real failure", gqlErrors3366(gqlError3366("BAD_USER_INPUT", "sessionBootPrompt"), gqlError3366("INTERNAL_SERVER_ERROR", "sessionBootPrompt")), "error", exitcode.Unavailable},
		{"at another path", gqlErrors3366(gqlError3366("BAD_USER_INPUT", "worker")), "error", exitcode.Unavailable},
		{"schema skew", skew, "error", exitcode.Unavailable},
		{"a null outcome on a 200 answer", `{"data":{"sessionBootPrompt":null}}`, "error", exitcode.Unavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := recoverResponses2062()
			r["SessionBootPromptOutcome"] = c.body
			js, _, err := runRecover2062(t, r, "--json")
			if got := exitCodeFor(err); got != c.exit {
				t.Errorf("exit %d, want %d: %v", got, c.exit, err)
			}
			var d struct {
				Unavailable []struct {
					Section string  `json:"section"`
					Kind    *string `json:"kind"`
				} `json:"unavailable"`
			}
			if e := json.Unmarshal([]byte(js), &d); e != nil {
				t.Fatalf("not JSON: %v\n%s", e, js)
			}
			if len(d.Unavailable) != 1 || d.Unavailable[0].Section != "bootPrompt" || d.Unavailable[0].Kind == nil || *d.Unavailable[0].Kind != c.kind {
				t.Errorf("one bootPrompt entry of kind %q: %s", c.kind, js)
			}
		})
	}
}

// G6: recover sends the bound SESSION id, never the worker id; a masked answer keeps the server's code.
func TestSessionRecoverSendsTheSessionID3372(t *testing.T) {
	_, calls, err := runRecover2062(t, recoverResponses2062(), "--json")
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, c := range *calls {
		if c.Op == "SessionBootPromptOutcome" {
			seen = true
			if c.Vars["sessionId"] != "s-new" {
				t.Errorf("recover sends the bound session id (s-new), not the worker id: %v", c.Vars)
			}
		}
	}
	if !seen {
		t.Error("recover must send SessionBootPromptOutcome")
	}
}

func TestSessionBootPromptMaskedKeepsTheServerCode3372(t *testing.T) {
	bindWorktree(t)
	_, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": sessionRefusal3353("BAD_USER_INPUT")}, "--json")
	if got := serverCodeOf3353(err); got != "BAD_USER_INPUT" {
		t.Errorf("serverCode = %q, want BAD_USER_INPUT (%v)", got, err)
	}
}

// G6: the schema-skew answer of a server without sessionBootPrompt is not "no such session" (exit 4) either.
func TestSessionBootPromptSchemaSkewIsNotAnUnknownSession3372(t *testing.T) {
	bindWorktree(t)
	skew := gqlErrors3366(`{"message":"Cannot query field \"sessionBootPrompt\" on type \"Query\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`)
	_, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": skew})
	if err == nil || strings.Contains(err.Error(), "knows no session") {
		t.Errorf("schema skew is never read as an unknown session: %v", err)
	}
}

// G6: the literal 16 of the doc and the help is exitcode.SessionNotWorkerBound; the ended session is 14.
func TestSessionBootPromptExitNumbersMatchTheContract3372(t *testing.T) {
	if exitcode.SessionNotWorkerBound != 16 || exitcode.SessionEnded != 14 {
		t.Errorf("the documented exits 16 and 14 are SessionNotWorkerBound (%d) and SessionEnded (%d)", exitcode.SessionNotWorkerBound, exitcode.SessionEnded)
	}
}

// G5: the SESSION_ENDED hint names the bound worker, as whoami does.
func TestSessionBootPromptEndedHintNamesTheBoundWorker3372(t *testing.T) {
	bindWorktree(t)
	_, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": sessionRefusal3353("SESSION_ENDED")})
	if err == nil || !strings.Contains(err.Error(), "session start --as Iris") || strings.Contains(err.Error(), "<name>") {
		t.Errorf("the hint names the bound worker (Iris), got %v", err)
	}
}

// G4: recover escapes the session id in its unavailable reason, as every neighbouring print does.
func TestSessionRecoverEscapesTheSessionIDInItsReason3372(t *testing.T) {
	r := recoverResponses2062()
	r["SessionBootPromptOutcome"] = `{"data":{}}`
	writeTeamBinding(t)
	rewriteBinding1592(t, func(b map[string]any) { b["sessionId"] = "s-\x1b[31mnew" })
	srv, _ := attnServer(t, r)
	setTeamBindingServer(t, srv.URL)
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "recover", "--json", "--server", srv.URL})
	_ = root.Execute()
	var d struct {
		Unavailable []struct{ Section, Reason string } `json:"unavailable"`
	}
	if e := json.Unmarshal([]byte(out.String()), &d); e != nil {
		t.Fatalf("not JSON: %v\n%s", e, out)
	}
	if len(d.Unavailable) != 1 || !strings.Contains(d.Unavailable[0].Reason, "without the boot prompt of session") {
		t.Fatalf("the unavailable reason is printed: %s", out)
	}
	if strings.Contains(d.Unavailable[0].Reason, "\x1b") {
		t.Errorf("the session id reaches the reason escaped, got %q", d.Unavailable[0].Reason)
	}
}

// E10: recover with no worker answer. The worker read is its own section: it stays kind "error" (exit 7) while the
// boot prompt line, read from its own field, is unaffected.
func TestSessionRecoverNilWorkerStaysAnError3366(t *testing.T) {
	r := recoverResponses2062()
	r["RecoverWorker"] = `{"data":{"worker":null}}`
	js, _, err := runRecover2062(t, r, "--json")
	if exitCodeFor(err) != exitcode.Unavailable {
		t.Errorf("a null worker is an unread section and exits %d, got %v", exitcode.Unavailable, err)
	}
	var d struct {
		BootPrompt  *struct{ Revision int } `json:"bootPrompt"`
		Unavailable []struct {
			Section string  `json:"section"`
			Kind    *string `json:"kind"`
		} `json:"unavailable"`
	}
	if e := json.Unmarshal([]byte(js), &d); e != nil {
		t.Fatalf("not JSON: %v\n%s", e, js)
	}
	if d.BootPrompt == nil || d.BootPrompt.Revision != 7 {
		t.Errorf("the boot prompt line is unaffected by the worker read: %s", js)
	}
	if len(d.Unavailable) != 1 || d.Unavailable[0].Section != "worker" || d.Unavailable[0].Kind == nil || *d.Unavailable[0].Kind != "error" {
		t.Errorf("one worker entry of kind error: %s", js)
	}
}

// E8: reset-context --json carries the hand-over of the shed it ran, registered and cleared (the shed's own pins
// cover shed only; dropping Handover from resetContextDTO kept the suite green).
func TestResetContextJSONCarriesTheHandover3366(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"registered", []string{"--json", "--note-file", handoverNote3341(t)}, "registered"},
		{"cleared", []string{"--json"}, "cleared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bindWorktree(t)
			url, _ := shedServer(t, registerOK3341())
			out, err := runResetContext(t, url, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			var raw map[string]json.RawMessage
			if e := json.Unmarshal([]byte(out), &raw); e != nil {
				t.Fatalf("--json: %v\n%s", e, out)
			}
			if got := string(raw["handover"]); got != `"`+tc.want+`"` {
				t.Errorf(`"handover" is %s, want %q: %s`, got, tc.want, out)
			}
		})
	}
}
