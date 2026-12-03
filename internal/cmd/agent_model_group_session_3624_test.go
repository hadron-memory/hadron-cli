package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3624 (cor:agt:080:35, V19; cor:agt:060:12): `agent model-group set|delete` manage an Agent,
// so from a bound worktree each opts in to the worker session for its one mutation and the server
// refuses a worker managing an Agent. The CLI makes no check of its own and never falls back to the
// person. Every probe sends a valid name, valid patterns and a fully qualified Agent ref: the
// server validates input and the ref grammar before the refusal, so an invalid one would test that.

const (
	mg3624Agent = "hrn:agent:acme.com:iris"
	mg3624Group = `{"name":"g1","patterns":["opus*"],"updatedAt":"2026-11-01T00:00:00Z"}`
)

type mg3624Write struct {
	name, op, field string
	args            []string
	ok              string
}

func mg3624Writes() []mg3624Write {
	return []mg3624Write{
		{"set", "SetAgentModelGroup", "setAgentModelGroup",
			[]string{"agent", "model-group", "set", mg3624Agent, "g1", "--pattern", "opus*"},
			`{"data":{"setAgentModelGroup":` + mg3624Group + `}}`},
		{"delete", "DeleteAgentModelGroup", "deleteAgentModelGroup",
			[]string{"agent", "model-group", "delete", mg3624Agent, "g1", "--yes"},
			`{"data":{"deleteAgentModelGroup":true}}`},
	}
}

func mg3624Err(code string) string {
	return `{"errors":[{"message":"refused","extensions":{"code":"` + code + `"}}]}`
}

// mg3624Run runs args against a recording fake. bind: "" leaves the worktree unbound, "ok" binds
// it to the fake's server, "other" binds it to another server, "corrupt" writes an unreadable
// binding file, "incomplete" drops the worker id.
func mg3624Run(t *testing.T, bind string, responses map[string]string, args ...string) ([]attnCall, string, int, error) {
	t.Helper()
	srv, calls := attnServer(t, responses)
	dir := teamGitDir(t)
	write := func(content string) {
		if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	switch bind {
	case "":
	case "corrupt":
		write("{not json")
	default:
		write(bindingWithTeamFixture)
		if bind == "other" {
			setTeamBindingServer(t, "https://other.example.invalid")
		} else {
			setTeamBindingServer(t, srv.URL)
		}
		if bind == "incomplete" {
			b, err := os.ReadFile(filepath.Join(dir, "hadron-team-session.json"))
			if err != nil || !strings.Contains(string(b), `"workerId":"wkr1"`) {
				t.Fatalf("fixture: cannot blank the worker id: %v", err)
			}
			write(strings.Replace(string(b), `"workerId":"wkr1"`, `"workerId":""`, 1))
		}
	}
	f, _ := testFactory(t)
	errOut := &strings.Builder{}
	f.IOStreams.ErrOut = errOut
	root := NewRootCmd(f)
	root.SetArgs(append(append([]string{}, args...), "--server", srv.URL))
	code := 0
	err := root.Execute()
	if err != nil {
		renderError(f, err)
		code = exitCodeFor(err)
	}
	return *calls, errOut.String(), code, err
}

func mg3624Only(t *testing.T, calls []attnCall, op string) attnCall {
	t.Helper()
	var got []attnCall
	for _, c := range calls {
		if c.Op == op {
			got = append(got, c)
		}
	}
	if len(got) != 1 {
		t.Fatalf("want exactly one %s, got %d (all calls: %v)", op, len(got), calls)
	}
	return got[0]
}

// 1. Bound: the mutation carries the bound session.
func TestModelGroupWritesSendTheBoundWorkerSession3624(t *testing.T) {
	for _, w := range mg3624Writes() {
		t.Run(w.name, func(t *testing.T) {
			calls, stderr, code, _ := mg3624Run(t, "ok", map[string]string{w.op: w.ok}, w.args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if got := mg3624Only(t, calls, w.op).Session; got != "s-new" {
				t.Fatalf("%s sent session %q, want the bound session s-new", w.op, got)
			}
		})
	}
}

// 2. Unbound manager: still works, with no session header.
func TestModelGroupWritesStillWorkUnbound3624(t *testing.T) {
	for _, w := range mg3624Writes() {
		t.Run(w.name, func(t *testing.T) {
			calls, stderr, code, _ := mg3624Run(t, "", map[string]string{w.op: w.ok}, w.args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if got := mg3624Only(t, calls, w.op).Session; got != "" {
				t.Fatalf("an unbound write sent session %q, want none", got)
			}
		})
	}
}

// 3. The refusal is the server's: exit 8, its code shown, one call, no retry as the person.
func TestModelGroupWriteRefusalExits8WithoutFallback3624(t *testing.T) {
	for _, w := range mg3624Writes() {
		t.Run(w.name, func(t *testing.T) {
			calls, stderr, code, err := mg3624Run(t, "ok", map[string]string{w.op: mg3624Err("AGENT_MANAGEMENT_WORKER_SESSION_REFUSED")}, w.args...)
			if code != exitcode.Forbidden {
				t.Fatalf("exit %d, want %d (Forbidden); stderr: %s", code, exitcode.Forbidden, stderr)
			}
			var coded interface{ ServerCode() string }
			if !errors.As(err, &coded) || coded.ServerCode() != "AGENT_MANAGEMENT_WORKER_SESSION_REFUSED" {
				t.Fatalf("the refusal code must survive for the --json envelope: %v", err)
			}
			if len(calls) != 1 {
				t.Fatalf("want exactly one request (no retry as the person), got %v", calls)
			}
		})
	}
}

// 4. A binding that cannot be trusted fails closed: nothing is sent, never as the person.
func TestModelGroupWritesFailClosedOnAnUnusableBinding3624(t *testing.T) {
	for _, w := range mg3624Writes() {
		for _, bind := range []string{"corrupt", "other", "incomplete"} {
			t.Run(w.name+"/"+bind, func(t *testing.T) {
				// ownBoundSession (the read helper) would return "" here and proceed unbound; a
				// write must not, so a fake that answers the mutation must see no call at all.
				calls, stderr, code, _ := mg3624Run(t, bind, map[string]string{w.op: w.ok}, w.args...)
				if len(calls) != 0 {
					t.Fatalf("%s binding: %d request(s) sent, want none: %v", bind, len(calls), calls)
				}
				if code == 0 {
					t.Fatalf("%s binding: want a refusal, got success", bind)
				}
				if !strings.Contains(stderr, "nothing was sent") {
					t.Fatalf("%s binding: the refusal must say nothing was sent: %s", bind, stderr)
				}
			})
		}
		t.Run(w.name+"/not-live", func(t *testing.T) {
			// The server's refusal of a session it will not accept keeps the conflict mapping the
			// other session-bearing commands give it (exit 5), after exactly one request and with
			// no retry as the person.
			calls, _, code, _ := mg3624Run(t, "ok", map[string]string{w.op: mg3624Err("SESSION_NOT_LIVE")}, w.args...)
			if code != exitcode.Conflict {
				t.Fatalf("exit %d, want %d (SESSION_NOT_LIVE keeps its conflict mapping)", code, exitcode.Conflict)
			}
			if len(calls) != 1 {
				t.Fatalf("want one request and no fallback, got %v", calls)
			}
		})
	}
}

// 5. delete confirms before ANY request; a lookup first would be a pre-check.
func TestModelGroupDeleteConfirmsBeforeAnyRequest3624(t *testing.T) {
	del := mg3624Writes()[1]
	noYes := []string{"agent", "model-group", "delete", mg3624Agent, "g1"}
	calls, _, code, _ := mg3624Run(t, "ok", map[string]string{del.op: del.ok}, noYes...)
	if code == 0 || len(calls) != 0 {
		t.Fatalf("no --yes off a terminal: exit %d with %d request(s), want a refusal and none", code, len(calls))
	}
}

// 6. Concealment: the server answers a missing Agent, an unreadable one and (delete) a group the
// Agent lacks with one refusal; the CLI passes each through alike, adds no lookup, and does not
// convert the codes the server answers before the refusal.
func TestModelGroupWriteRefusalCodesStayDistinct3624(t *testing.T) {
	for _, w := range mg3624Writes() {
		// A CLI passthrough only: one refusal answered for a missing Agent, an unreadable one or
		// (delete) an absent group is one exit-8 request with no lookup to tell them apart. That
		// the SERVER answers the three alike is its own tests' to show, not a fake server's.
		t.Run(w.name+"/refusal-passthrough", func(t *testing.T) {
			calls, _, code, _ := mg3624Run(t, "ok", map[string]string{w.op: mg3624Err("AGENT_MANAGEMENT_WORKER_SESSION_REFUSED")}, w.args...)
			if code != exitcode.Forbidden || len(calls) != 1 {
				t.Fatalf("exit %d with %d mutation(s), want exit 8 and one", code, len(calls))
			}
		})
		for _, tc := range []struct {
			code string
			want int
		}{
			{"BAD_USER_INPUT", exitcode.Usage},
			{"URN_NOT_QUALIFIED", exitcode.Usage},
			{"FORBIDDEN", exitcode.Forbidden},
			{"AGENT_NOT_FOUND", exitcode.NotFound},
		} {
			t.Run(w.name+"/"+tc.code, func(t *testing.T) {
				_, stderr, code, _ := mg3624Run(t, "ok", map[string]string{w.op: mg3624Err(tc.code)}, w.args...)
				if code != tc.want {
					t.Fatalf("%s exits %d, want %d (not folded into the worker refusal); stderr: %s", tc.code, code, tc.want, stderr)
				}
			})
		}
	}
}

// 7. Reads and App groups are not Agent management: no session, even from a bound worktree.
func TestModelGroupReadsAndAppGroupsSendNoSession3624(t *testing.T) {
	const appGroup = `{"data":{"setAppModelGroup":` + mg3624Group + `}}`
	for _, tc := range []struct {
		name, op string
		resp     string
		args     []string
	}{
		{"agent list", "AgentModelGroups", `{"data":{"agentModelGroups":[]}}`, []string{"agent", "model-group", "list", mg3624Agent}},
		{"app set", "SetAppModelGroup", appGroup, []string{"app", "model-group", "set", "hrn:app:acme.com:eng", "g1", "--pattern", "opus*"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, stderr, code, _ := mg3624Run(t, "ok", map[string]string{tc.op: tc.resp}, tc.args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if got := mg3624Only(t, calls, tc.op).Session; got != "" {
				t.Fatalf("%s sent session %q, want none", tc.op, got)
			}
		})
	}
}

// swapOnRead rewrites the binding file the moment the confirmation prompt is read, as a rebind
// during the prompt would, and then answers y.
type swapOnRead3624 struct {
	swap func()
	done bool
}

func (r *swapOnRead3624) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		r.swap()
	}
	return copy(p, "y\n"), nil
}

// 5b. A declined prompt sends nothing; a binding rewritten DURING the prompt is caught by the
// re-verification right before the mutation (the confirmation is the one long gap).
func TestModelGroupDeleteConfirmationGapIsGuarded3624(t *testing.T) {
	del := mg3624Writes()[1]
	args := []string{"agent", "model-group", "delete", mg3624Agent, "g1"}
	run := func(t *testing.T, bound bool, answers string, swap func(dir, server string)) ([]attnCall, int, string) {
		t.Helper()
		srv, calls := attnServer(t, map[string]string{del.op: del.ok})
		dir := teamGitDir(t)
		if bound {
			if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(bindingWithTeamFixture), 0o600); err != nil {
				t.Fatal(err)
			}
			setTeamBindingServer(t, srv.URL)
		}
		f, _, errOut := testFactoryTTY(t, answers)
		if swap != nil {
			f.IOStreams.In = &swapOnRead3624{swap: func() { swap(dir, srv.URL) }}
		}
		root := NewRootCmd(f)
		root.SetArgs(append(append([]string{}, args...), "--server", srv.URL))
		code := 0
		if err := root.Execute(); err != nil {
			renderError(f, err)
			code = exitCodeFor(err)
		}
		return *calls, code, errOut.String()
	}
	// The control: a stable binding and a yes answer send the delete, with the session.
	t.Run("approved with a stable binding", func(t *testing.T) {
		calls, code, _ := run(t, true, "y\n", nil)
		if code != 0 || len(calls) != 1 || calls[0].Op != del.op || calls[0].Session != "s-new" {
			t.Fatalf("an approved delete: exit %d, calls %v, want one %s carrying s-new", code, calls, del.op)
		}
	})
	t.Run("declined", func(t *testing.T) {
		if calls, code, _ := run(t, true, "n\n", nil); code == 0 || len(calls) != 0 {
			t.Fatalf("a declined prompt: exit %d with %d request(s), want a stop and none", code, len(calls))
		}
	})
	t.Run("rebound during the prompt", func(t *testing.T) {
		calls, code, _ := run(t, true, "", func(dir, _ string) {
			b, err := os.ReadFile(filepath.Join(dir, "hadron-team-session.json"))
			if err != nil || !strings.Contains(string(b), `"s-new"`) {
				t.Fatalf("fixture: cannot swap the session id: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(strings.Replace(string(b), `"s-new"`, `"s-other"`, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		if code == 0 || len(calls) != 0 {
			t.Fatalf("a binding swapped during the prompt: exit %d with %d request(s), want a refusal and none", code, len(calls))
		}
	})
	// Unbound when the command began, a worker's worktree by the time the prompt is answered: the
	// person's delete must not go out of it.
	t.Run("bound during the prompt", func(t *testing.T) {
		calls, code, stderr := run(t, false, "", func(dir, server string) {
			if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(bindingWithTeamFixture), 0o600); err != nil {
				t.Fatal(err)
			}
			setTeamBindingServer(t, server)
		})
		if code == 0 || len(calls) != 0 {
			t.Fatalf("a worktree bound during the prompt: exit %d with %d request(s), want a refusal and none", code, len(calls))
		}
		// A worker is refused this write, so the advice is to leave the bound worktree, never to
		// rerun as the worker (the template writes' advice).
		if !strings.Contains(stderr, "outside a bound worktree") || strings.Contains(stderr, "send it as the worker") {
			t.Fatalf("the recovery advice must point outside the bound worktree: %s", stderr)
		}
	})
}
