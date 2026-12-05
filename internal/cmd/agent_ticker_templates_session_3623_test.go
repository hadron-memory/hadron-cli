package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/team"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3623 (cor:agt:080:35, Holger's V19): an Agent ticker-template write made
// from a bound worktree is the worker's, so it carries the bound worker session
// per call, and the server judges the worker. A person runs it outside a bound
// worktree and sends no session. Fake server only: these pins prove what the
// CLI sends and how it handles the answer, not the server's guard.

type templateWrite3623 struct {
	name string
	op   string
	args []string // after "agent ticker-templates"; valid input, so the server's validation is not what is tested
}

func templateWrites3623() []templateWrite3623 {
	return []templateWrite3623{
		{"create", "CreateAgentTickerTemplate", []string{"create", "a1", "--name", "Heartbeat", "--cadence-seconds", "60"}},
		{"update", "UpdateAgentTickerTemplate", []string{"update", "tpl1", "--expected-revision", "3", "--name", "New"}},
		{"delete", "DeleteAgentTickerTemplate", []string{"delete", "tpl1", "--expected-revision", "3", "--yes"}},
	}
}

func templateArgv3623(w templateWrite3623, extra ...string) []string {
	return append(append([]string{"agent", "ticker-templates"}, w.args...), extra...)
}

func refusal3623(code, message string) string {
	return `{"errors":[{"message":"` + message + `","extensions":{"code":"` + code + `"}}]}`
}

// runUnbound3623 runs in a git dir with no binding: a person at their own terminal.
func runUnbound3623(t *testing.T, responses map[string]string, argv ...string) (*[]attnCall, error) {
	t.Helper()
	teamGitDir(t)
	srv, calls := attnServer(t, responses)
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append([]string{"--server", srv.URL}, argv...))
	return calls, root.Execute()
}

func TestTemplateWritesSendTheBoundWorkerSession3623(t *testing.T) {
	for _, w := range templateWrites3623() {
		t.Run(w.name, func(t *testing.T) {
			calls, _, err := runTeamTask(t, templateResponses913(), templateArgv3623(w, "--json")...)
			if err != nil {
				t.Fatal(err)
			}
			got := stopCalls(calls, w.op)
			if len(got) != 1 || got[0].Session != "s-new" {
				t.Fatalf("%s from a bound worktree must carry the binding's session s-new: %+v", w.op, got)
			}
			if len(*calls) != 1 {
				t.Fatalf("only the mutation is counted here (attnServer answers #914's status read uncounted; TestTemplateWritesSessionStatusReadIsNotATargetLookup3623 pins it): %v", opsOf2631(calls))
			}
		})
	}
}

func TestTemplateWritesWorkerRefusalExits8WithNoPersonFallback3623(t *testing.T) {
	for _, w := range templateWrites3623() {
		t.Run(w.name, func(t *testing.T) {
			r := templateResponses913()
			r[w.op] = refusal3623("AGENT_MANAGEMENT_WORKER_SESSION_REFUSED", "A worker session may not manage an Agent.")
			calls, _, err := runTeamTask(t, r, templateArgv3623(w)...)
			if exitCodeFor(err) != exitcode.Forbidden {
				t.Fatalf("exit %d, want %d (Forbidden): %v", exitCodeFor(err), exitcode.Forbidden, err)
			}
			if err == nil || !strings.Contains(err.Error(), "A worker session may not manage an Agent.") {
				t.Fatalf("the server's refusal must be printed as given: %v", err)
			}
			if len(*calls) != 1 || (*calls)[0].Op != w.op || (*calls)[0].Session != "s-new" {
				t.Fatalf("exactly one mutation, under the session, and no retry without it: %+v", *calls)
			}
		})
	}
}

func TestTemplateWritesUnboundPersonSendsNoSession3623(t *testing.T) {
	for _, w := range templateWrites3623() {
		t.Run(w.name, func(t *testing.T) {
			calls, err := runUnbound3623(t, templateResponses913(), templateArgv3623(w, "--json")...)
			if err != nil {
				t.Fatalf("an unbound manager's write must succeed: %v", err)
			}
			got := stopCalls(calls, w.op)
			if len(got) != 1 || got[0].Session != "" || len(*calls) != 1 {
				t.Fatalf("unbound: one mutation and no session header: %+v", *calls)
			}
		})
	}
}

// Gate decision (Xylon, CHECKED): an unreadable, corrupt, foreign-server or
// incomplete binding refuses a write before the mutation; it never falls back
// to the person.
func TestTemplateWritesRefuseABadBindingBeforeTheWrite3623(t *testing.T) {
	for _, w := range templateWrites3623() {
		for _, tc := range []struct {
			name   string
			mutate func(t *testing.T)
		}{
			{"corrupt binding refuses", func(t *testing.T) {
				p := filepath.Join(os.Getenv(team.GitDirEnv), "hadron-team-session.json")
				if err := os.WriteFile(p, []byte("{not json"), 0o600); err != nil {
					t.Fatal(err)
				}
			}},
			{"incomplete binding refuses", func(t *testing.T) {
				rewriteBinding1592(t, func(b map[string]any) { b["sessionId"] = "" })
			}},
			{"foreign-server binding refuses", func(t *testing.T) {
				rewriteBinding1592(t, func(b map[string]any) { b["server"] = "https://other.invalid" })
			}},
		} {
			t.Run(w.name+"/"+tc.name, func(t *testing.T) {
				writeTeamBinding(t)
				srv, calls := attnServer(t, templateResponses913())
				setTeamBindingServer(t, srv.URL)
				tc.mutate(t)
				f, _ := testFactory(t)
				root := NewRootCmd(f)
				root.SetArgs(append([]string{"--server", srv.URL}, templateArgv3623(w)...))
				err := root.Execute()
				if exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 {
					t.Fatalf("exit %d calls %v: %v", exitCodeFor(err), opsOf2631(calls), err)
				}
			})
		}
	}
}

func TestTemplateWritesSessionNotLiveKeepsConflictWithNoFallback3623(t *testing.T) {
	for _, w := range templateWrites3623() {
		t.Run(w.name, func(t *testing.T) {
			r := templateResponses913()
			r[w.op] = refusal3623("SESSION_NOT_LIVE", "This session has ended.")
			calls, _, err := runTeamTask(t, r, templateArgv3623(w)...)
			if exitCodeFor(err) != exitcode.Conflict {
				t.Fatalf("exit %d, want %d: %v", exitCodeFor(err), exitcode.Conflict, err)
			}
			if len(*calls) != 1 || (*calls)[0].Session != "s-new" {
				t.Fatalf("one mutation under the session, and no person retry: %+v", *calls)
			}
		})
	}
}

// The CLI makes no existence or permission check of its own: whatever the
// server answers for a missing target and an unreadable one, the CLI's answer
// is the same for both, bound and unbound (the #2898 no-echo policy holds).
func TestTemplateWritesConcealmentIsTheServers3623(t *testing.T) {
	answers := map[bool]string{
		true:  refusal3623("AGENT_MANAGEMENT_WORKER_SESSION_REFUSED", "A worker session may not manage an Agent."),
		false: refusal3623("TICKER_TEMPLATE_NOT_FOUND", "Ticker template not found."),
	}
	for _, bound := range []bool{true, false} {
		for _, w := range templateWrites3623() {
			t.Run(w.name, func(t *testing.T) {
				r := templateResponses913()
				r[w.op] = answers[bound]
				if w.name == "create" && !bound {
					r[w.op] = refusal3623("AGENT_NOT_FOUND", "Agent not found.")
				}
				type result struct {
					code int
					text string
				}
				var seen []result
				for _, target := range []string{"missing-target-3623", "unreadable-target-3623"} {
					args := append([]string{}, w.args...)
					args[1] = target
					argv := append([]string{"agent", "ticker-templates"}, args...)
					var calls *[]attnCall
					var err error
					if bound {
						calls, _, err = runTeamTask(t, r, argv...)
					} else {
						calls, err = runUnbound3623(t, r, argv...)
					}
					if err == nil || len(*calls) != 1 || (*calls)[0].Op != w.op {
						t.Fatalf("bound=%v %s: one mutation and a refusal: %v %+v", bound, target, err, *calls)
					}
					if strings.Contains(err.Error(), target) {
						t.Fatalf("the refusal echoes the target: %v", err)
					}
					seen = append(seen, result{exitCodeFor(err), err.Error()})
				}
				if seen[0] != seen[1] {
					t.Fatalf("bound=%v: missing and unreadable answer differently: %+v", bound, seen)
				}
			})
		}
	}
}

func TestTemplateListSendsNoSessionWhenBound3623(t *testing.T) {
	calls, _, err := runTeamTask(t, templateResponses913(), "agent", "ticker-templates", "list", "a1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	got := stopCalls(calls, "AgentTickerTemplates")
	if len(got) != 1 || got[0].Session != "" {
		t.Fatalf("list is a read and sends no session: %+v", got)
	}
}

func TestTemplateHelpStatesTheWorkerSessionRule3623(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"agent", "ticker-templates", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	help := strings.Join(strings.Fields(out.String()), " ")
	if strings.Contains(help, "is not sent for these writes") {
		t.Fatal("help still says the worker session is not sent")
	}
	for _, want := range []string{"AGENT_MANAGEMENT_WORKER_SESSION_REFUSED", "outside a bound worktree"} {
		if !strings.Contains(help, want) {
			t.Fatalf("help lacks %q: %s", want, help)
		}
	}
}

// rebindOnRead swaps the binding the moment the prompt reads its answer: a
// rebind while the person is being asked.
type rebindOnRead3623 struct {
	t    *testing.T
	done bool
}

func (r *rebindOnRead3623) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		rewriteBinding1592(r.t, func(b map[string]any) { b["sessionId"] = "s-replacement" })
	}
	return copy(p, "y\n"), nil
}

// Gate decision: the binding is re-verified just before the write, after any
// confirmation. A delete whose binding changed during its prompt sends nothing.
func TestTemplateDeleteReverifiesTheBindingAfterThePrompt3623(t *testing.T) {
	writeTeamBinding(t)
	srv, calls := attnServer(t, templateResponses913())
	setTeamBindingServer(t, srv.URL)
	f, _, _ := testFactoryTTY(t, "")
	f.IOStreams.In = &rebindOnRead3623{t: t}
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "agent", "ticker-templates", "delete", "tpl1", "--expected-revision", "3"})
	err := root.Execute()
	if exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 {
		t.Fatalf("exit %d calls %v: %v", exitCodeFor(err), opsOf2631(calls), err)
	}
	if strings.Contains(err.Error(), "s-replacement") {
		t.Fatalf("the refusal names the replacement session: %v", err)
	}
}

// bindOnRead binds the worktree the moment the prompt reads its answer: a
// binding that appears while the person is being asked (Joost, LOCAL P2 at
// 9e9522c8).
type bindOnRead3623 struct {
	t      *testing.T
	dir    string
	server string
	done   bool
}

func (r *bindOnRead3623) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		writeTeamBindingIn(r.t, r.dir, r.server)
	}
	return copy(p, "y\n"), nil
}

// The re-verification covers absence too: a delete that began unbound (the
// person's) and whose worktree became bound during its prompt sends nothing,
// rather than sending the person's delete from what is now a worker's worktree.
func TestTemplateDeleteRefusesABindingThatAppearedDuringThePrompt3623(t *testing.T) {
	dir := teamGitDir(t)
	srv, calls := attnServer(t, templateResponses913())
	f, _, _ := testFactoryTTY(t, "")
	f.IOStreams.In = &bindOnRead3623{t: t, dir: dir, server: srv.URL}
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "agent", "ticker-templates", "delete", "tpl1", "--expected-revision", "3"})
	err := root.Execute()
	if exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 {
		t.Fatalf("exit %d calls %v: %v", exitCodeFor(err), opsOf2631(calls), err)
	}
	if !strings.Contains(err.Error(), "no write was sent") {
		t.Fatalf("the refusal must say no write was sent: %v", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "run it outside a bound worktree to act as yourself") || strings.Contains(err.Error(), "send it as the worker") {
		t.Fatalf("the refusal must give only the usable person remedy: %v", err)
	}
}

// Xylon's gate clarification on QA F1 (9e9522c8): a bound write may send the
// existing #914 session-end read before its mutation, but that read names only
// the bound session, decides nothing about the target, and a failed read never
// drops the binding or turns into a person retry. These pins record EVERY
// request (attnServer hides the #914 read), so they tell the status read
// apart from the one mutation.
func TestTemplateWritesSessionStatusReadIsNotATargetLookup3623(t *testing.T) {
	answers := map[string]string{
		"open":   `{"data":{"session":{"id":"s-new","endedAt":null,"endReason":null}}}`,
		"failed": `{"errors":[{"message":"unavailable","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`,
	}
	for _, status := range []string{"open", "failed"} {
		answer := answers[status]
		for _, w := range templateWrites3623() {
			t.Run(status+"/"+w.name, func(t *testing.T) {
				dir := teamGitDir(t)
				responses := templateResponses913()
				srv, calls := snapshotServer1614(t, func(c snapshotCall1614) string {
					if c.OperationName == "GetBoundSessionEnd" {
						return answer
					}
					return responses[c.OperationName]
				})
				writeTeamBindingIn(t, dir, srv.URL)
				f, _ := testFactory(t)
				root := NewRootCmd(f)
				root.SetArgs(append([]string{"--server", srv.URL}, templateArgv3623(w, "--json")...))
				if err := root.Execute(); err != nil {
					t.Fatalf("the write's own result must stand whatever the status read says: %v", err)
				}
				mutations, statusReads := 0, 0
				for _, c := range *calls {
					switch c.OperationName {
					case w.op:
						mutations++
						if c.Session != "s-new" {
							t.Fatalf("the mutation must carry the bound session: %+v", c)
						}
					case "GetBoundSessionEnd":
						statusReads++
						if len(c.Variables) != 1 || c.Variables["id"] != "s-new" {
							t.Fatalf("the status read names only the bound session: %+v", c.Variables)
						}
					default:
						t.Fatalf("no other request (no Agent/template lookup): %+v", c)
					}
				}
				if mutations != 1 || statusReads != 1 || len(*calls) != 2 {
					t.Fatalf("one #914 status read, then one mutation: %+v", *calls)
				}
				if (*calls)[1].OperationName != w.op {
					t.Fatalf("the status read precedes the mutation: %+v", *calls)
				}
			})
		}
	}
}

// Unbound, nothing is read about a session at all: the one request is the
// mutation, without a session.
func TestTemplateWritesUnboundSendOnlyTheMutation3623(t *testing.T) {
	for _, w := range templateWrites3623() {
		t.Run(w.name, func(t *testing.T) {
			teamGitDir(t)
			responses := templateResponses913()
			srv, calls := snapshotServer1614(t, func(c snapshotCall1614) string { return responses[c.OperationName] })
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append([]string{"--server", srv.URL}, templateArgv3623(w, "--json")...))
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			if len(*calls) != 1 || (*calls)[0].OperationName != w.op || (*calls)[0].Session != "" {
				t.Fatalf("unbound: exactly the mutation, no session: %+v", *calls)
			}
		})
	}
}

// Xylon's clarification at 25ceb07f: in the unbound-to-bound race the only
// request allowed is #914's read of the NEW binding's own session; no Agent or
// template lookup and no mutation, exit 2, and output that claims only what is
// true (no write was sent). Every request is recorded here.
func TestTemplateDeleteBindingAppearedRecordsOnlyTheStatusRead3623(t *testing.T) {
	dir := teamGitDir(t)
	srv, calls := snapshotServer1614(t, func(c snapshotCall1614) string {
		if c.OperationName == "GetBoundSessionEnd" {
			return `{"data":{"session":{"id":"s-new","endedAt":null,"endReason":null}}}`
		}
		return templateResponses913()[c.OperationName]
	})
	f, _, _ := testFactoryTTY(t, "")
	f.IOStreams.In = &bindOnRead3623{t: t, dir: dir, server: srv.URL}
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "agent", "ticker-templates", "delete", "tpl1", "--expected-revision", "3"})
	err := root.Execute()
	if exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("exit %d: %v", exitCodeFor(err), err)
	}
	for _, c := range *calls {
		if c.OperationName != "GetBoundSessionEnd" || len(c.Variables) != 1 || c.Variables["id"] != "s-new" {
			t.Fatalf("only the new session's status read may be sent: %+v", *calls)
		}
	}
	if len(*calls) > 1 {
		t.Fatalf("at most one status read: %+v", *calls)
	}
	if msg := err.Error(); strings.Contains(msg, "nothing was sent") || !strings.Contains(msg, "no write was sent") {
		t.Fatalf("the refusal must claim only that no write was sent: %v", err)
	}
}

// corruptOnRead corrupts the binding file the moment the prompt reads its
// answer.
type corruptOnRead3623 struct {
	t    *testing.T
	dir  string
	done bool
}

func (r *corruptOnRead3623) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		if err := os.WriteFile(filepath.Join(r.dir, "hadron-team-session.json"), []byte(`{broken`), 0o600); err != nil {
			r.t.Error(err)
		}
	}
	return copy(p, "y\n"), nil
}

// Riana's SEC10 delta P3 at 25ceb07f: a delete that began unbound and whose
// binding file turned up corrupt during the prompt fails closed: exit 2, and
// no request at all (an unreadable binding is refused before the resolver
// asks anything).
func TestTemplateDeleteCorruptBindingDuringThePromptFailsClosed3623(t *testing.T) {
	dir := teamGitDir(t)
	srv, calls := snapshotServer1614(t, func(c snapshotCall1614) string { return templateResponses913()[c.OperationName] })
	f, _, _ := testFactoryTTY(t, "")
	f.IOStreams.In = &corruptOnRead3623{t: t, dir: dir}
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "agent", "ticker-templates", "delete", "tpl1", "--expected-revision", "3"})
	err := root.Execute()
	if exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 {
		t.Fatalf("exit %d calls %+v: %v", exitCodeFor(err), *calls, err)
	}
}

// Exercise the recheck shared by create, update and delete with a binding
// appearing between the initial resolution and the final write guard.
func TestTemplateWritesBindingAppearsBeforeWrite3679(t *testing.T) {
	for _, w := range templateWrites3623() {
		t.Run(w.name, func(t *testing.T) {
			srv, calls := attnServer(t, templateResponses913())
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			reads := 0
			f.WorkerSessionIfBound = func(ctx context.Context, apps ...string) (cmdutil.WorkerWriteContext, error) {
				reads++
				if reads == 1 {
					return nil, nil
				}
				return func(ctx context.Context, apps ...string) (context.Context, error) { return ctx, nil }, nil
			}
			root.SetArgs(append([]string{"--server", srv.URL}, templateArgv3623(w)...))
			err := root.Execute()
			if exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 {
				t.Fatalf("exit %d calls %v: %v", exitCodeFor(err), opsOf2631(calls), err)
			}
			if !strings.Contains(strings.ToLower(err.Error()), "run it outside a bound worktree to act as yourself") || strings.Contains(err.Error(), "send it as the worker") {
				t.Fatalf("incorrect remedy: %v", err)
			}
		})
	}
}
