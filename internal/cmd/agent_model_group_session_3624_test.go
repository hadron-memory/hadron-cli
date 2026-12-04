package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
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

// 3. The refusal is the server's: exit 8, its code kept, no retry as the person. The recorder
// counts EVERY request, so the whole sequence is pinned: the resolver's one read of the bound
// session's end, then the single mutation carrying the session.
func TestModelGroupWriteRefusalExits8WithoutFallback3624(t *testing.T) {
	for _, w := range mg3624Writes() {
		t.Run(w.name, func(t *testing.T) {
			url, calls := mgHeaderServer1503(t, map[string]string{w.op: mg3624Err("AGENT_MANAGEMENT_WORKER_SESSION_REFUSED")})
			writeTeamBinding(t)
			setTeamBindingServer(t, url)
			_, err := mgRun(t, url, w.args...)
			if code := exitCodeFor(err); code != exitcode.Forbidden {
				t.Fatalf("exit %d, want %d (Forbidden): %v", code, exitcode.Forbidden, err)
			}
			var coded interface{ ServerCode() string }
			if !errors.As(err, &coded) || coded.ServerCode() != "AGENT_MANAGEMENT_WORKER_SESSION_REFUSED" {
				t.Fatalf("the refusal code must survive for the --json envelope: %v", err)
			}
			got := calls()
			if len(got) != 2 || got[0].op != "GetBoundSessionEnd" || got[1].op != w.op || got[1].session != "s-new" {
				t.Fatalf("request sequence = %+v, want the session-end read then one %s carrying s-new, no retry", got, w.op)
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

// 5. delete confirms before ANY request. The recorder here counts EVERY request, including the
// resolver's read of the bound session's end (#914), which the attention fake hides: a bound
// delete that resolved the binding before the prompt would already have contacted the server.
func TestModelGroupDeleteConfirmsBeforeAnyRequest3624(t *testing.T) {
	del := mg3624Writes()[1]
	ops := func(calls []mgCall1503) []string {
		var out []string
		for _, c := range calls {
			out = append(out, c.op)
		}
		return out
	}
	t.Run("no --yes off a terminal", func(t *testing.T) {
		url, calls := mgHeaderServer1503(t, map[string]string{del.op: del.ok})
		writeTeamBinding(t)
		setTeamBindingServer(t, url)
		if _, err := mgRun(t, url, "agent", "model-group", "delete", mg3624Agent, "g1"); err == nil {
			t.Fatal("want the confirmation refusal")
		}
		if got := ops(calls()); len(got) != 0 {
			t.Fatalf("requests before the confirmation: %v", got)
		}
	})
	t.Run("declined on a terminal", func(t *testing.T) {
		url, calls := mgHeaderServer1503(t, map[string]string{del.op: del.ok})
		writeTeamBinding(t)
		setTeamBindingServer(t, url)
		f, _, _ := testFactoryTTY(t, "n\n")
		root := NewRootCmd(f)
		root.SetArgs([]string{"agent", "model-group", "delete", mg3624Agent, "g1", "--server", url})
		if err := root.Execute(); err == nil {
			t.Fatal("a declined prompt must stop")
		}
		if got := ops(calls()); len(got) != 0 {
			t.Fatalf("requests after a declined prompt: %v", got)
		}
	})
	t.Run("approved", func(t *testing.T) {
		url, calls := mgHeaderServer1503(t, map[string]string{del.op: del.ok})
		writeTeamBinding(t)
		setTeamBindingServer(t, url)
		f, _, _ := testFactoryTTY(t, "y\n")
		root := NewRootCmd(f)
		root.SetArgs([]string{"agent", "model-group", "delete", mg3624Agent, "g1", "--server", url})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		got := calls()
		if want := "GetBoundSessionEnd," + del.op; strings.Join(ops(got), ",") != want {
			t.Fatalf("request sequence = %v, want %s: the confirmation first, then the resolver's read, then the mutation", ops(got), want)
		}
		if got[1].session != "s-new" {
			t.Fatalf("the mutation carried %q, want s-new", got[1].session)
		}
	})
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

// swapOnRead3624 runs swap the moment the confirmation prompt is read, as a rebind during the
// prompt would, and then answers y.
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

// 5b. The binding is resolved AFTER the prompt (nothing is requested before the answer), so a
// request-free snapshot taken before the prompt is compared after it: a binding removed, created
// or replaced while the prompt waited refuses the delete and sends NOTHING, in either direction,
// so the actor never changes between worker and person.
func TestModelGroupDeleteRefusesABindingThatChangedDuringThePrompt3624(t *testing.T) {
	del := mg3624Writes()[1]
	file := func(dir string) string { return filepath.Join(dir, "hadron-team-session.json") }
	run := func(t *testing.T, bound bool, swap func(dir, server string)) ([]mgCall1503, error) {
		t.Helper()
		url, calls := mgHeaderServer1503(t, map[string]string{del.op: del.ok})
		dir := teamGitDir(t)
		if bound {
			if err := os.WriteFile(file(dir), []byte(bindingWithTeamFixture), 0o600); err != nil {
				t.Fatal(err)
			}
			setTeamBindingServer(t, url)
		}
		f, _, _ := testFactoryTTY(t, "")
		triggered := false
		f.IOStreams.In = &swapOnRead3624{swap: func() { triggered = true; swap(dir, url) }}
		root := NewRootCmd(f)
		root.SetArgs([]string{"agent", "model-group", "delete", mg3624Agent, "g1", "--server", url})
		t.Cleanup(func() {
			if !triggered {
				t.Error("the binding change never ran: the prompt was not reached, so the case proves nothing")
			}
		})
		// Execute first: the recorder must be read AFTER the command ran.
		err := root.Execute()
		return calls(), err
	}
	refused := func(t *testing.T, calls []mgCall1503, err error) {
		t.Helper()
		if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "nothing was sent") {
			t.Fatalf("want a usage refusal saying nothing was sent, got %v", err)
		}
		if len(calls) != 0 {
			t.Fatalf("requests sent after a changed binding: %+v", calls)
		}
	}
	t.Run("removed during the prompt", func(t *testing.T) {
		calls, err := run(t, true, func(dir, _ string) {
			if rmErr := os.Remove(file(dir)); rmErr != nil {
				t.Fatalf("fixture: %v", rmErr)
			}
		})
		refused(t, calls, err)
	})
	t.Run("replaced during the prompt", func(t *testing.T) {
		calls, err := run(t, true, func(dir, _ string) {
			b, rdErr := os.ReadFile(file(dir))
			if rdErr != nil || !strings.Contains(string(b), `"s-new"`) {
				t.Fatalf("fixture: cannot swap the session id: %v", rdErr)
			}
			if wrErr := os.WriteFile(file(dir), []byte(strings.Replace(string(b), `"s-new"`, `"s-other"`, 1)), 0o600); wrErr != nil {
				t.Fatal(wrErr)
			}
		})
		refused(t, calls, err)
	})
	t.Run("created during the prompt", func(t *testing.T) {
		calls, err := run(t, false, func(dir, server string) {
			if wrErr := os.WriteFile(file(dir), []byte(bindingWithTeamFixture), 0o600); wrErr != nil {
				t.Fatal(wrErr)
			}
			setTeamBindingServer(t, server)
		})
		refused(t, calls, err)
	})
	t.Run("App changed during the prompt", func(t *testing.T) {
		calls, err := run(t, true, func(dir, _ string) {
			b, rdErr := os.ReadFile(file(dir))
			if rdErr != nil || !strings.Contains(string(b), `"appId":"capp100000000000000000000"`) {
				t.Fatalf("fixture: cannot change the App id: %v", rdErr)
			}
			if wrErr := os.WriteFile(file(dir), []byte(strings.Replace(string(b), "capp100000000000000000000", "capp200000000000000000000", 1)), 0o600); wrErr != nil {
				t.Fatal(wrErr)
			}
		})
		refused(t, calls, err)
	})
	t.Run("unbound throughout", func(t *testing.T) {
		calls, err := run(t, false, func(string, string) {})
		if err != nil || len(calls) != 1 || calls[0].op != del.op || calls[0].session != "" {
			t.Fatalf("calls = %+v, err = %v, want one %s with no session", calls, err, del.op)
		}
	})
}

// 5c. The resolver's own read of the bound session's end is a network round trip AFTER the second
// snapshot; a binding removed during it must still stop the delete (BLIND delta P2). The resolver's
// send-time guard is what stops it here (the third snapshot in the command is redundant for this
// case: a mutant dropping it survives). That third compare exists for the other transition, a
// binding removed between the second snapshot and the resolver's first read, which the resolver
// then takes for an unbound worktree; it is a microseconds-wide window no test can drive
// deterministically, so it is defense in depth and is not claimed as pinned.
func TestModelGroupDeleteRefusesABindingRemovedWhileResolving3624(t *testing.T) {
	del := mg3624Writes()[1]
	var dir string
	var mutations int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/capabilities" {
			_, _ = w.Write([]byte(`{"capabilities":[]}`))
			return
		}
		var body struct {
			OperationName string `json:"operationName"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		switch body.OperationName {
		case "GetBoundSessionEnd":
			_ = os.Remove(filepath.Join(dir, "hadron-team-session.json"))
			resp, _ := unstubbedDefault("GetBoundSessionEnd")
			_, _ = w.Write([]byte(resp))
		case del.op:
			atomic.AddInt32(&mutations, 1)
			_, _ = w.Write([]byte(del.ok))
		default:
			t.Errorf("unexpected operation %q", body.OperationName)
		}
	}))
	t.Cleanup(srv.Close)
	dir = teamGitDir(t)
	if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(bindingWithTeamFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	setTeamBindingServer(t, srv.URL)
	_, err := mgRun(t, srv.URL, "agent", "model-group", "delete", mg3624Agent, "g1", "--yes")
	if err == nil || exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("want a usage refusal, got %v", err)
	}
	if n := atomic.LoadInt32(&mutations); n != 0 {
		t.Fatalf("%d mutation(s) sent after the binding was removed during resolution, want none", n)
	}
}

// 5d. The resolver's own read selects the actor, so its answer is checked against the snapshot the
// delete approved (BLIND delta P2s, SEC10 F1). The snapshots are forced to agree (Factory.
// BindingSnapshot is the seam) while the real worktree differs, in each direction: bound in the
// snapshot but unbound for real (remove-and-restore), bound to a DIFFERENT session for real, and
// unbound in the snapshot but bound for real. Each must send nothing.
func TestModelGroupDeleteRefusesWhenTheResolverDisagreesWithTheSnapshot3624(t *testing.T) {
	del := mg3624Writes()[1]
	for _, tc := range []struct {
		name     string
		snapshot func(server string) string // what every snapshot reports
		real     func(t *testing.T, dir, server string)
		wantOps  string // the COMPLETE request log: either nothing, or only the resolver's read of the bound session's end; never the delete
		wantErr  string // a fragment the refusal must carry, when the case names one
	}{
		{"bound in the snapshot, unbound for real",
			func(server string) string { return cmdutil.BindingSnapshotOf("s-new", "wkr1", "capp", server) },
			func(*testing.T, string, string) {}, "", ""},
		// cli#3641 (SEC10 F2): an incomplete binding (no session id) in the approved snapshot, removed
		// while the resolver read, would take the empty session for an unbound send.
		{"blank session in the snapshot, unbound for real",
			func(server string) string { return cmdutil.BindingSnapshotOf("", "wkr1", "capp", server) },
			func(*testing.T, string, string) {}, "", "incomplete"},
		// The same incomplete snapshot with a complete binding for real: the resolver would read the
		// bound session and choose "s-new", which is not the snapshot's blank session. The blank check
		// refuses it before that read, so the log is empty.
		{"blank session in the snapshot, complete binding for real",
			func(server string) string { return cmdutil.BindingSnapshotOf("", "wkr1", "capp", server) },
			func(t *testing.T, dir, server string) {
				if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(bindingWithTeamFixture), 0o600); err != nil {
					t.Fatal(err)
				}
				setTeamBindingServer(t, server)
			}, "", "incomplete"},
		{"bound in the snapshot, another session for real",
			func(server string) string { return cmdutil.BindingSnapshotOf("s-new", "wkr1", "capp", server) },
			func(t *testing.T, dir, server string) {
				b := strings.Replace(bindingWithTeamFixture, `"s-new"`, `"s-other"`, 1)
				if b == bindingWithTeamFixture {
					t.Fatal("fixture: cannot change the session id")
				}
				if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(b), 0o600); err != nil {
					t.Fatal(err)
				}
				setTeamBindingServer(t, server)
			}, "GetBoundSessionEnd", ""},
		{"unbound in the snapshot, bound for real",
			func(string) string { return "" },
			func(t *testing.T, dir, server string) {
				if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(bindingWithTeamFixture), 0o600); err != nil {
					t.Fatal(err)
				}
				setTeamBindingServer(t, server)
			}, "GetBoundSessionEnd", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, calls := mgHeaderServer1503(t, map[string]string{del.op: del.ok})
			dir := teamGitDir(t)
			tc.real(t, dir, url)
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			f.BindingSnapshot = func(context.Context) (string, error) { return tc.snapshot(url), nil } // after NewRootCmd, which installs the real one
			root.SetArgs([]string{"agent", "model-group", "delete", mg3624Agent, "g1", "--yes", "--server", url})
			err := root.Execute()
			if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "no mutation was sent") {
				t.Fatalf("want a usage refusal saying no mutation was sent, got %v", err)
			}
			var ops []string
			for _, c := range calls() {
				ops = append(ops, c.op)
			}
			if tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("refusal = %v, want it to mention %q", err, tc.wantErr)
			}
			if got := strings.Join(ops, ","); got != tc.wantOps {
				t.Fatalf("request log = %q, want %q (nothing but the resolver's read; never the delete)", got, tc.wantOps)
			}
		})
	}
}
