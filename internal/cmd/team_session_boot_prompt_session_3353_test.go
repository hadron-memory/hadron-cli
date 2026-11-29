package cmd

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3353: `team session boot-prompt` and `session recover`'s boot-prompt line read
// Query.sessionBootPrompt(sessionId) (hadron-server#5541), the read built for the recovery path, instead of
// Worker.bootPromptServe. It is judged on the caller's own open session, so an ended session (SESSION_ENDED) and a
// session with no worker (SESSION_NOT_WORKER_BOUND) get exits of their own, never "not visible". The text still
// comes from Worker.prompt in the same request.

// sessionRefusal3353 is the server's refusal of the session-scoped read. Its message is the server's own, written
// for the resume claim that shares the gate, so the CLI must not rely on it.
func sessionRefusal3353(code string) string {
	return `{"data":null,"errors":[{"message":"A resume claim recovers a worker, and this session is not bound to one.","path":["sessionBootPrompt"],"extensions":{"code":"` + code + `"}}]}`
}

func TestSessionBootPromptSendsTheBoundSessionID3353(t *testing.T) {
	bindWorktree(t)
	gql, captured := captureGraphQL(t, map[string]string{
		"SessionBootPrompt":    bootPromptServed3341(8),
		"SessionServedPrompts": sessionServed3341(8),
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "boot-prompt", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("boot-prompt: %v", err)
	}
	raw, sent := captured["SessionBootPrompt"]
	if !sent {
		t.Fatalf("boot-prompt must send SessionBootPrompt, sent %v", keys3353(captured))
	}
	var vars map[string]any
	if err := json.Unmarshal(raw, &vars); err != nil {
		t.Fatal(err)
	}
	if vars["sessionId"] != "s-new" || vars["workerId"] != "wkr1" {
		t.Errorf("the bound session and worker ids reach the wire: %v", vars)
	}
	if !strings.Contains(out.String(), "revision 8") || !strings.Contains(out.String(), bootPromptText3341) {
		t.Errorf("the session read's revision and the worker's text are printed:\n%s", out)
	}
}

func keys3353(m map[string]json.RawMessage) []string {
	k := []string{}
	for name := range m {
		k = append(k, name)
	}
	return k
}

func TestSessionBootPromptSessionRefusalsHaveExitsOfTheirOwn3353(t *testing.T) {
	for _, tc := range []struct {
		code string
		exit int
		says []string
	}{
		{"SESSION_ENDED", exitcode.SessionEnded, []string{"has ended", "SESSION_ENDED", "s-new", "team session start"}},
		{"SESSION_NOT_WORKER_BOUND", 16, []string{"no worker", "SESSION_NOT_WORKER_BOUND", "s-new", "team session whoami --check"}},
		// Unknown, another worker's and an unbound caller all answer as an absent session.
		{"BAD_USER_INPUT", exitcode.NotFound, []string{"s-new", "team session whoami --check"}},
		// Any other refusal keeps the CLI-wide mapping.
		{"FORBIDDEN", exitcode.Forbidden, nil},
	} {
		t.Run(tc.code, func(t *testing.T) {
			for _, args := range [][]string{nil, {"--json"}} {
				bindWorktree(t)
				out, errOut, err := runBootPrompt3341(t, map[string]string{
					"SessionBootPrompt":    sessionRefusal3353(tc.code),
					"SessionServedPrompts": sessionServed3341(6),
				}, args...)
				if got := exitCodeFor(err); got != tc.exit {
					t.Fatalf("%v: exit %d, want %d: %v", args, got, tc.exit, err)
				}
				if out != "" {
					t.Errorf("%v: no prompt and no success document on a session refusal: %q", args, out)
				}
				all := errOut + err.Error()
				for _, want := range tc.says {
					if !strings.Contains(all, want) {
						t.Errorf("%v: the message says %q: %s", args, want, all)
					}
				}
				if tc.says != nil && (strings.Contains(all, "resume claim") || strings.Contains(all, "not visible")) {
					t.Errorf("%v: neither the server's resume-claim wording nor \"not visible\": %s", args, all)
				}
			}
		})
	}
}

// The --json failure envelope keeps the server's code, so an agent branches on it as well as on the exit.
func TestSessionBootPromptSessionRefusalKeepsTheServerCode3353(t *testing.T) {
	for _, code := range []string{"SESSION_ENDED", "SESSION_NOT_WORKER_BOUND"} {
		bindWorktree(t)
		_, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": sessionRefusal3353(code)}, "--json")
		if got := serverCodeOf3353(err); got != code {
			t.Errorf("serverCode = %q, want %q (%v)", got, code, err)
		}
	}
}

func serverCodeOf3353(err error) string {
	var c interface{ ServerCode() string }
	if errors.As(err, &c) {
		return c.ServerCode()
	}
	return ""
}

// A served revision whose text the credential is not shown: sessionBootPrompt answers on the caller's own session,
// Worker.prompt on the worker read gate, so the two can differ. Not a retryable outage.
func TestSessionBootPromptHiddenTextIsNotVisible3353(t *testing.T) {
	bindWorktree(t)
	hidden := `{"data":{"sessionBootPrompt":{"served":{"pointerLevel":"WORKER","compiledNodeId":"cmp1","servedRevSeq":8},"refusal":null},"worker":{"id":"wkr1","name":"Iris","prompt":null}}}`
	out, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": hidden})
	if exitCodeFor(err) != exitcode.NotFound || out != "" || !strings.Contains(err.Error(), "revision 8") {
		t.Errorf("a revision with no text shown exits 4 and names it, got out=%q err=%v", out, err)
	}
	bindWorktree(t)
	gone := `{"data":{"sessionBootPrompt":{"served":{"pointerLevel":"WORKER","compiledNodeId":"cmp1","servedRevSeq":8},"refusal":null},"worker":null}}`
	out, _, err = runBootPrompt3341(t, map[string]string{"SessionBootPrompt": gone})
	if exitCodeFor(err) != exitcode.NotFound || out != "" {
		t.Errorf("a worker the credential is not shown exits 4, got out=%q err=%v", out, err)
	}
}

// `session recover` reads the same field, so the two commands cannot disagree.
func TestSessionRecoverReadsTheSessionBootPrompt3353(t *testing.T) {
	r := recoverResponses2062()
	r["SessionBootPromptOutcome"] = `{"data":{"sessionBootPrompt":{"served":{"pointerLevel":"WORKER","compiledNodeId":"cmp9","servedRevSeq":9},"refusal":null}}}`
	out, calls, err := runRecover2062(t, r)
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if first, _, _ := strings.Cut(out, "\n"); !strings.Contains(first, "revision 9") {
		t.Errorf("recover names the session read's revision first, got %q", first)
	}
	sent := false
	for _, c := range *calls {
		if c.Op == "GetWorkerBootPromptServe" {
			t.Errorf("recover no longer reads Worker.bootPromptServe")
		}
		if c.Op == "SessionBootPromptOutcome" {
			sent = true
			if !strings.Contains(c.Query, "sessionBootPrompt") || c.Session != "" {
				t.Errorf("the session read, header-free: header %q query %s", c.Session, c.Query)
			}
		}
	}
	if !sent {
		t.Error("recover must send SessionBootPromptOutcome")
	}

	for _, code := range []string{"SESSION_ENDED", "SESSION_NOT_WORKER_BOUND"} {
		r := recoverResponses2062()
		r["SessionBootPromptOutcome"] = sessionRefusal3353(code)
		js, _, err := runRecover2062(t, r, "--json")
		if exitCodeFor(err) != exitcode.Unavailable {
			t.Fatalf("%s: recover keeps its own exit 7 for an unread section, got %v", code, err)
		}
		var d struct {
			BootPrompt  *json.RawMessage `json:"bootPrompt"`
			Unavailable []struct{ Section, Reason string }
		}
		if e := json.Unmarshal([]byte(js), &d); e != nil {
			t.Fatalf("json: %v\n%s", e, js)
		}
		reason := ""
		for _, u := range d.Unavailable {
			if u.Section == "bootPrompt" {
				reason = u.Reason
			}
		}
		if d.BootPrompt != nil && string(*d.BootPrompt) != "null" {
			t.Errorf("%s: bootPrompt is null: %s", code, js)
		}
		if !strings.Contains(reason, code) || strings.Contains(reason, "resume claim") || strings.Contains(reason, "not visible") {
			t.Errorf("%s: the reason names the session refusal in the CLI's own words, got %q", code, reason)
		}
	}
}

// An answer with no decision at all is unusable, never a prompt and never a panic.
func TestSessionBootPromptMissingDecisionIsUnavailable3353(t *testing.T) {
	bindWorktree(t)
	out, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": `{"data":{"worker":{"id":"wkr1","name":"Iris","prompt":"text"}}}`})
	if exitCodeFor(err) != exitcode.Unavailable || out != "" || !strings.Contains(err.Error(), "without the boot prompt of session") {
		t.Errorf("no decision exits 7, got out=%q err=%v", out, err)
	}
	r := recoverResponses2062()
	r["SessionBootPromptOutcome"] = `{"data":{}}`
	js, _, err := runRecover2062(t, r, "--json")
	if exitCodeFor(err) != exitcode.Unavailable || !strings.Contains(js, "without the boot prompt of session") {
		t.Errorf("recover lists bootPrompt unavailable: %s (%v)", js, err)
	}
}
