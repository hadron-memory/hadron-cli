package cmd

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/team"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3599: `agent ticker-subscriptions list|add|remove`.

const subList3599 = `{"data":{"agentTickerSubscriptions":[{"id":"s2","name":"zulu"},{"id":"s1","name":"check-in"}]}}`

func subResponses3599(changed, failed bool) map[string]string {
	b, _ := json.Marshal(map[string]bool{"changed": changed, "announcementFailed": failed})
	return map[string]string{
		"AgentTickerSubscriptions":      subList3599,
		"AddAgentTickerSubscription":    `{"data":{"addAgentTickerSubscription":` + string(b) + `}}`,
		"RemoveAgentTickerSubscription": `{"data":{"removeAgentTickerSubscription":` + string(b) + `}}`,
	}
}

type run3599 struct {
	calls          *[]attnCall
	stdout, stderr string
	err            error
}

// do3599 runs one command. bound writes a worktree binding for the fake server;
// otherwise the package's empty git dir makes the worktree unbound.
func do3599(t *testing.T, bound bool, responses map[string]string, args ...string) run3599 {
	t.Helper()
	if bound {
		writeTeamBinding(t)
	} else {
		teamGitDir(t)
	}
	srv, calls := attnServer(t, responses)
	if bound {
		setTeamBindingServer(t, srv.URL)
	}
	f, out := testFactory(t)
	var errOut strings.Builder
	f.IOStreams.ErrOut = &errOut
	root := NewRootCmd(f)
	root.SetArgs(append([]string{"--server", srv.URL, "agent", "ticker-subscriptions"}, args...))
	err := root.Execute()
	return run3599{calls, out.String(), errOut.String(), err}
}

func boundSession3599(t *testing.T) string {
	t.Helper()
	var b struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal([]byte(bindingFixture), &b); err != nil || b.SessionID == "" {
		t.Fatal("binding fixture has no sessionId", err)
	}
	return b.SessionID
}

func writes3599() map[string][]string {
	return map[string][]string{
		"AddAgentTickerSubscription":    {"add", "a1", "check-in"},
		"RemoveAgentTickerSubscription": {"remove", "a1", "check-in", "--yes"},
	}
}

func TestAgentTickerSubscriptionsList3599(t *testing.T) {
	r := do3599(t, false, subResponses3599(true, false), "list", " legacy-ref ", "--json")
	if r.err != nil {
		t.Fatal(r.err)
	}
	var compact []map[string]string
	if err := json.Unmarshal([]byte(r.stdout), &compact); err != nil {
		t.Fatal(err, r.stdout)
	}
	if len(compact) != 2 || len(compact[0]) != 2 || compact[0]["name"] != "zulu" || compact[1]["id"] != "s1" {
		t.Fatal(r.stdout)
	}
	if len(*r.calls) != 1 || (*r.calls)[0].Vars["agentRef"] != " legacy-ref " || len((*r.calls)[0].Vars) != 1 {
		t.Fatalf("%+v", *r.calls)
	}
	r = do3599(t, false, map[string]string{"AgentTickerSubscriptions": `{"data":{"agentTickerSubscriptions":[]}}`}, "ls", "a1", "--json")
	if r.err != nil || strings.TrimSpace(r.stdout) != "[]" {
		t.Fatal(r.err, r.stdout)
	}
	r = do3599(t, false, subResponses3599(true, false), "list", "a1")
	if r.err != nil || !strings.Contains(r.stdout, "ID") || !strings.Contains(r.stdout, "NAME") || !strings.Contains(r.stdout, "check-in") {
		t.Fatal(r.err, r.stdout)
	}
}

func TestAgentTickerSubscriptionsWrites3599(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		changed bool
		text    string
	}{
		{[]string{"add", "a1", "check-in"}, true, "Added ticker name check-in to a1."},
		{[]string{"add", "a1", "check-in"}, false, "check-in is already in a1's list; nothing changed."},
		{[]string{"remove", "a1", "check-in", "--yes"}, true, "Removed ticker name check-in from a1. Inherited names stay in effect."},
		{[]string{"rm", "a1", "check-in", "--yes"}, false, "check-in is not in a1's own list; nothing changed. An inherited name stays in effect."},
	} {
		r := do3599(t, false, subResponses3599(tc.changed, false), tc.args...)
		if r.err != nil || strings.TrimSpace(r.stdout) != tc.text || r.stderr != "" {
			t.Fatalf("%v: err=%v out=%q errOut=%q", tc.args, r.err, r.stdout, r.stderr)
		}
		want := "AddAgentTickerSubscription"
		if tc.args[0] != "add" {
			want = "RemoveAgentTickerSubscription"
		}
		if c := *r.calls; len(c) != 1 || c[0].Op != want || c[0].Vars["agentRef"] != "a1" || c[0].Vars["name"] != "check-in" || len(c[0].Vars) != 2 {
			t.Fatalf("%+v", c)
		}
		r = do3599(t, false, subResponses3599(tc.changed, false), append(tc.args, "--json")...)
		var got map[string]any
		if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
			t.Fatal(err, r.err)
		}
		if len(got) != 4 || got["agentRef"] != "a1" || got["name"] != "check-in" || got["changed"] != tc.changed || got["announcementFailed"] != false {
			t.Fatal(got)
		}
	}
}

func TestAgentTickerSubscriptionsAnnouncementFailed3599(t *testing.T) {
	const warning = "warning: the change was made, but announcing it failed in at least one App's team chat; running the command again will not announce it."
	for _, args := range writes3599() {
		for _, mode := range [][]string{nil, {"--json"}} {
			r := do3599(t, false, subResponses3599(true, true), append(append([]string{}, args...), mode...)...)
			if r.err != nil || strings.TrimSpace(r.stderr) != warning {
				t.Fatalf("%v %q", r.err, r.stderr)
			}
			if mode != nil {
				var got map[string]any
				if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || got["announcementFailed"] != true {
					t.Fatal(err, r.stdout)
				}
			}
		}
	}
}

func TestAgentTickerSubscriptionsLocalRefusals3599(t *testing.T) {
	for _, args := range [][]string{
		{"list"}, {"list", "a", "b"}, {"list", " "},
		{"add", "a1"}, {"add", " ", "n"}, {"add", "a1", "  "},
		{"remove", "a1", "n"}, {"remove", "a1", " ", "--yes"}, {"remove", "", "n", "--yes"},
	} {
		r := do3599(t, false, subResponses3599(true, false), args...)
		if r.err == nil || exitCodeFor(r.err) != exitcode.Usage || len(*r.calls) != 0 || r.stdout != "" {
			t.Fatalf("%q: err=%v calls=%v out=%q", args, r.err, *r.calls, r.stdout)
		}
	}
}

func TestAgentTickerSubscriptionsRemoveDeclined3599(t *testing.T) {
	teamGitDir(t)
	srv, calls := attnServer(t, subResponses3599(true, false))
	f, _, stderr := testFactoryTTY(t, "n\n")
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "agent", "ticker-subscriptions", "remove", "a1", "check-in"})
	if err := root.Execute(); err == nil || len(*calls) != 0 {
		t.Fatal(err, *calls)
	}
	if p := stderr.String(); !strings.Contains(p, "check-in") || !strings.Contains(p, "a1") || strings.Contains(p, "cannot be undone") {
		t.Fatal(p)
	}
}

func TestAgentTickerSubscriptionsServerRefusals3599(t *testing.T) {
	ops := map[string][]string{"AgentTickerSubscriptions": {"list", "a1"}}
	for op, args := range writes3599() {
		ops[op] = args
	}
	for code, want := range map[string]int{
		"BAD_USER_INPUT": exitcode.Usage, "URN_NOT_QUALIFIED": exitcode.Usage,
		"AGENT_NOT_FOUND": exitcode.NotFound, "FORBIDDEN": exitcode.Forbidden,
		"AGENT_MANAGEMENT_WORKER_SESSION_REFUSED": exitcode.Forbidden,
	} {
		for op, args := range ops {
			r := do3599(t, false, map[string]string{op: `{"errors":[{"message":"server says no","extensions":{"code":"` + code + `"}}]}`}, args...)
			if r.err == nil || exitCodeFor(r.err) != want || !strings.Contains(r.err.Error(), "server says no") || r.stdout != "" || len(*r.calls) != 1 {
				t.Fatalf("%s %s: err=%v exit=%d", op, code, r.err, exitCodeFor(r.err))
			}
		}
	}
	for op, args := range ops {
		field := strings.ToLower(op[:1]) + op[1:]
		r := do3599(t, false, map[string]string{op: `{"data":{"` + field + `":null}}`}, args...)
		if r.err == nil || exitCodeFor(r.err) != exitcode.Error || r.stdout != "" {
			t.Fatalf("%s null: %v %q", op, r.err, r.stdout)
		}
		r = do3599(t, false, map[string]string{op: missingFieldJSON(field)}, args...)
		if r.err == nil || exitCodeFor(r.err) != exitcode.Usage || !strings.Contains(r.err.Error(), "out of sync") || r.stdout != "" || len(*r.calls) != 1 {
			t.Fatalf("%s older server: %v", op, r.err)
		}
	}
	r := do3599(t, false, map[string]string{"AgentTickerSubscriptions": `{"data":{"agentTickerSubscriptions":[null]}}`}, "list", "a1")
	if r.err == nil || exitCodeFor(r.err) != exitcode.Error || r.stdout != "" {
		t.Fatal(r.err, r.stdout)
	}
	r = do3599(t, false, map[string]string{"AgentTickerSubscriptions": `{"data":{"agentTickerSubscriptions":[{"id":"","name":"n"}]}}`}, "list", "a1")
	if r.err == nil || exitCodeFor(r.err) != exitcode.Error || r.stdout != "" {
		t.Fatal(r.err, r.stdout)
	}
}

func TestAgentTickerSubscriptionsWorkerSession3599(t *testing.T) {
	for op, args := range writes3599() {
		r := do3599(t, true, subResponses3599(true, false), args...)
		if r.err != nil || len(*r.calls) != 1 || (*r.calls)[0].Session != boundSession3599(t) {
			t.Fatalf("%s bound: %v %+v", op, r.err, *r.calls)
		}
		// Absent and unreadable Agents get this same answer: it is shown as sent, with nothing added.
		const msg = "Run this as yourself, outside the worker session."
		r = do3599(t, true, map[string]string{op: `{"errors":[{"message":"` + msg + `","extensions":{"code":"AGENT_MANAGEMENT_WORKER_SESSION_REFUSED"}}]}`}, args...)
		if r.err == nil || exitCodeFor(r.err) != exitcode.Forbidden || r.err.Error() != msg || r.stdout != "" || len(*r.calls) != 1 || (*r.calls)[0].Session == "" {
			t.Fatalf("%s refusal: %v %+v", op, r.err, *r.calls)
		}
		r = do3599(t, false, subResponses3599(true, false), args...)
		if r.err != nil || len(*r.calls) != 1 || (*r.calls)[0].Session != "" || r.stderr != "" {
			t.Fatalf("%s unbound: %v %+v %q", op, r.err, *r.calls, r.stderr)
		}
	}
	r := do3599(t, true, subResponses3599(true, false), "list", "a1")
	if r.err != nil || len(*r.calls) != 1 || (*r.calls)[0].Session != "" {
		t.Fatalf("list: %v %+v", r.err, *r.calls)
	}
}

// Every unusable binding: exit 2, nothing sent, no advice naming a flag these
// commands do not have, and the way to act as yourself where the resolver gives one.
func TestAgentTickerSubscriptionsUnusableBinding3599(t *testing.T) {
	for name, content := range map[string]string{
		"another server": strings.Replace(bindingFixture, `"startedAt"`, `"server":"https://elsewhere.example","startedAt"`, 1),
		"incomplete":     bindingFixture,
		"unreadable":     "{not json",
	} {
		for op, args := range writes3599() {
			dir := teamGitDir(t)
			if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			srv, calls := attnServer(t, subResponses3599(true, false))
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append([]string{"--server", srv.URL, "agent", "ticker-subscriptions"}, args...))
			err := root.Execute()
			if err == nil || exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 || out.String() != "" {
				t.Fatalf("%s %s: %v %+v", name, op, err, *calls)
			}
			if s := err.Error(); strings.Contains(s, "--as-worker") || strings.Contains(s, "reveal") || !strings.Contains(s, "outside the bound worktree") && name != "unreadable" {
				t.Fatalf("%s: wrong command's wording: %s", name, s)
			}
		}
	}
}

type onRead3599 struct {
	before func()
	r      io.Reader
}

func (o *onRead3599) Read(p []byte) (int, error) {
	if o.before != nil {
		o.before()
		o.before = nil
	}
	return o.r.Read(p)
}

// The binding changes while the confirmation waits: removed, replaced, or
// appearing in a worktree that started unbound. Nothing is sent.
func TestAgentTickerSubscriptionsBindingChangedDuringPrompt3599(t *testing.T) {
	for _, change := range []string{"removed", "replaced", "appeared"} {
		if change == "appeared" {
			teamGitDir(t)
		} else {
			writeTeamBinding(t)
		}
		path := filepath.Join(os.Getenv(team.GitDirEnv), "hadron-team-session.json")
		srv, calls := attnServer(t, subResponses3599(true, false))
		if change != "appeared" {
			setTeamBindingServer(t, srv.URL)
		}
		f, out, _ := testFactoryTTY(t, "y\n")
		f.IOStreams.In = &onRead3599{r: f.IOStreams.In, before: func() {
			switch change {
			case "removed":
				if err := os.Remove(path); err != nil {
					t.Error(err)
				}
			case "replaced":
				b, err := os.ReadFile(path)
				if err != nil {
					t.Error(err)
				}
				next := strings.Replace(string(b), boundSession3599(t), "other-session", 1)
				if next == string(b) {
					t.Error("fixture session was not replaced")
				}
				if err := os.WriteFile(path, []byte(next), 0o600); err != nil {
					t.Error(err)
				}
			case "appeared":
				if err := os.WriteFile(path, []byte(strings.Replace(bindingFixture, `"startedAt"`, `"server":"`+srv.URL+`","startedAt"`, 1)), 0o600); err != nil {
					t.Error(err)
				}
			}
		}}
		root := NewRootCmd(f)
		root.SetArgs([]string{"--server", srv.URL, "agent", "ticker-subscriptions", "remove", "a1", "check-in"})
		err := root.Execute()
		if err == nil || exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 || out.String() != "" {
			t.Fatalf("%s: %v %+v", change, err, *calls)
		}
	}
}

// Off a TTY without --yes nothing at all is sent, not even the App lookup a
// bound --app would otherwise need.
func TestAgentTickerSubscriptionsRemoveNeedsYesBeforeAnyRead3599(t *testing.T) {
	r := do3599(t, true, subResponses3599(true, false), "remove", "a1", "check-in", "--app", "acme.com:other")
	if r.err == nil || exitCodeFor(r.err) != exitcode.Usage || len(*r.calls) != 0 || !strings.Contains(r.err.Error(), "--yes") {
		t.Fatalf("%v %+v", r.err, *r.calls)
	}
}

// An incomplete answer is an unknown outcome, never "nothing changed".
func TestAgentTickerSubscriptionsIncompleteAnswer3599(t *testing.T) {
	for op, args := range writes3599() {
		field := strings.ToLower(op[:1]) + op[1:]
		for _, body := range []string{`{}`, `{"changed":true}`, `{"announcementFailed":false}`, `{"changed":null,"announcementFailed":false}`, `{"changed":false,"announcementFailed":null}`} {
			r := do3599(t, false, map[string]string{op: `{"data":{"` + field + `":` + body + `}}`}, args...)
			if r.err == nil || exitCodeFor(r.err) != exitcode.Error || r.stdout != "" || !strings.Contains(r.err.Error(), "list the names") {
				t.Fatalf("%s %s: %v %q", op, body, r.err, r.stdout)
			}
		}
	}
	r := do3599(t, false, map[string]string{"AgentTickerSubscriptions": `{"data":{"agentTickerSubscriptions":[{"id":"s1"}]}}`}, "list", "a1")
	if r.err == nil || exitCodeFor(r.err) != exitcode.Error || r.stdout != "" {
		t.Fatal(r.err, r.stdout)
	}
}

// A bound session that is no longer live: nothing is retried without it.
func TestAgentTickerSubscriptionsSessionNotLive3599(t *testing.T) {
	for op, args := range writes3599() {
		r := do3599(t, true, map[string]string{op: `{"errors":[{"message":"the session is not live","extensions":{"code":"SESSION_NOT_LIVE"}}]}`}, args...)
		if r.err == nil || exitCodeFor(r.err) != exitcode.Conflict || r.stdout != "" || len(*r.calls) != 1 || (*r.calls)[0].Session == "" {
			t.Fatalf("%s: %v %+v", op, r.err, *r.calls)
		}
	}
}
