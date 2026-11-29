package cmd

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/team"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3360, the follow-ups from #3354's reviews. Item 1 is governed by cor:agt:050:27 part 3 (Decided, Holger
// 2026-11-29): a checkpoint is read once, and when the next reset writes none the previous one must never be used. A
// reset whose clear fails can leave an earlier registration armed on the server, so after a failed hand-over the CLI
// fails closed: the next take drains it and names nothing.

const olderCheckpoint3360 = "hrn:node:acme.com:iris:sheds:2026-11-29-1000"

func registerFails3360() map[string]string {
	return map[string]string{"RegisterSessionCheckpoint": `{"errors":[{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`}
}

// takeServer3360 answers every take with shed #1's node: the server still holds the registration a failed clear left.
func takeServer3360(t *testing.T) (string, *int) {
	t.Helper()
	takes := 0
	gql := captureGraphQLFuncCount(t, &takes, `{"data":{"takeSessionCheckpoint":"`+olderCheckpoint3360+`"}}`)
	return gql, &takes
}

// shedServerFunc is shedServer with a stateful answer for some ops.
func shedServerFunc(t *testing.T, answer func(op string) (string, bool)) (string, *shedRig) {
	t.Helper()
	url, rig := shedServer(t, nil)
	rig.dynamic = answer
	return url, rig
}

func captureGraphQLFuncCount(t *testing.T, n *int, answer string) string {
	t.Helper()
	gql, _ := captureGraphQLFunc(t, func(op string) string {
		if op == "TakeSessionCheckpoint" {
			*n++
			return answer
		}
		return `{"data":{}}`
	})
	return gql.URL
}

// The red-first pin of item 1 (the gate's sequence): shed #1 registers a node; shed #2 has no note and its clear fails
// twice; the next take must not hand shed #1's node to the worker, in text or --json, and shed #2's prompt and
// receipt say "Checkpoint: none" and name the draining take, never shed #1's node.
func TestFailedClearNeverHandsOverTheOlderCheckpoint3360(t *testing.T) {
	for _, mode := range [][]string{nil, {"--json"}} {
		t.Run(strings.Join(append([]string{"take"}, mode...), " "), func(t *testing.T) {
			bindWorktree(t)
			url1, _ := shedServer(t, registerOK3341())
			if out, _, err := runShed(t, url1, "--json", "--note-file", handoverNote3341(t)); err != nil || !strings.Contains(out, `"handover": "registered"`) {
				t.Fatalf("shed #1 registers its node: %v\n%s", err, out)
			}

			url2, rig2 := shedServer(t, registerFails3360())
			out, errOut, err := runShed(t, url2, "--json")
			if err != nil {
				t.Fatal(err)
			}
			if n := rig2.count("RegisterSessionCheckpoint"); n != 2 {
				t.Errorf("a failed clear is retried once: %d attempts; calls %v", n, rig2.calls)
			}
			var d struct {
				Status, Handover string
				Prompt           *string
			}
			if err := json.Unmarshal([]byte(out), &d); err != nil {
				t.Fatalf("--json: %v\n%s", err, out)
			}
			if d.Status != "written" || d.Handover != "failed" || d.Prompt == nil {
				t.Fatalf("shed #2 is written with a failed hand-over: %+v", d)
			}
			p := *d.Prompt
			if !strings.Contains(p, "Checkpoint: none.") || !strings.Contains(p, "`hadron team session take-checkpoint --discard` once") {
				t.Errorf("shed #2's prompt says none and names the draining take:\n%s", p)
			}
			if strings.Contains(p, "`hadron team session take-checkpoint`,") || strings.Contains(p, "sheds:2") || strings.Contains(p, "hadron node get") {
				t.Errorf("shed #2's prompt points the worker at no checkpoint:\n%s", p)
			}
			if !strings.Contains(errOut, "take-checkpoint --discard") {
				t.Errorf("the receipt says the hand-over failed and names the draining take on stderr:\n%s", errOut)
			}

			// The worker runs the plain take, as habit or an older prompt text would: it still names nothing.
			take, takes := takeServer3360(t)
			got, err := runTakeCheckpoint3341(t, take, mode...)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(got, olderCheckpoint3360) || strings.Contains(got, "sheds:") {
				t.Errorf("the take after a failed clear names shed #1's node:\n%s", got)
			}
			if mode == nil && !strings.HasPrefix(got, "none") {
				t.Errorf("a draining take says none:\n%s", got)
			}
			if mode != nil {
				var raw map[string]json.RawMessage
				if err := json.Unmarshal([]byte(got), &raw); err != nil || len(raw) != 1 || string(raw["checkpoint"]) != "null" {
					t.Errorf("a draining take's --json is {\"checkpoint\":null}:\n%s", got)
				}
			}
			if *takes != 1 {
				t.Errorf("the draining take spends the registration on the server: %d takes", *takes)
			}
		})
	}
}

// --discard drains on its own, with no marker: the recovery prompt's guard when the marker could not be written.
func TestTakeCheckpointDiscardNamesNothing3360(t *testing.T) {
	bindWorktree(t)
	take, takes := takeServer3360(t)
	out, err := runTakeCheckpoint3341(t, take, "--discard")
	if err != nil {
		t.Fatal(err)
	}
	if *takes != 1 || strings.Contains(out, olderCheckpoint3360) || !strings.HasPrefix(out, "none") {
		t.Errorf("--discard spends the take and names nothing (%d takes):\n%s", *takes, out)
	}
}

// A retry that succeeds is a clean hand-over: cleared, no drain, and the prompt names no draining take.
func TestRetriedClearThatSucceedsIsClean3360(t *testing.T) {
	bindWorktree(t)
	attempts := 0
	url, rig := shedServerFunc(t, func(op string) (string, bool) {
		if op != "RegisterSessionCheckpoint" {
			return "", false
		}
		attempts++
		if attempts == 1 {
			return registerFails3360()[op], true
		}
		return registerOK3341()[op], true
	})
	out, errOut, err := runShed(t, url, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if rig.count("RegisterSessionCheckpoint") != 2 || !strings.Contains(out, `"handover": "cleared"`) || strings.Contains(out, "--discard") || strings.Contains(errOut, "--discard") {
		t.Errorf("a retry that succeeds is cleared, with no draining take:\n%s\n%s", out, errOut)
	}
	take := fakeGraphQL(t, map[string]string{"TakeSessionCheckpoint": `{"data":{"takeSessionCheckpoint":"` + olderCheckpoint3360 + `"}}`})
	got, err := runTakeCheckpoint3341(t, take.URL)
	if err != nil || strings.TrimSpace(got) != olderCheckpoint3360 {
		t.Errorf("no drain after a clean hand-over: the take prints what the server returns (%v):\n%s", err, got)
	}
}

// A later reset that hands over cleanly ends the drain: its own checkpoint is taken normally.
func TestCleanHandOverEndsTheDrain3360(t *testing.T) {
	bindWorktree(t)
	url2, _ := shedServer(t, registerFails3360())
	if out, _, _ := runShed(t, url2, "--json"); !strings.Contains(out, `"handover": "failed"`) {
		t.Fatalf("setup: a failed hand-over:\n%s", out)
	}
	url3, _ := shedServer(t, registerOK3341())
	if out, _, _ := runShed(t, url3, "--json", "--note-file", handoverNote3341(t)); !strings.Contains(out, `"handover": "registered"`) {
		t.Fatalf("setup: a clean hand-over:\n%s", out)
	}
	newer := "hrn:node:acme.com:iris:sheds:2026-11-29-1100"
	take := fakeGraphQL(t, map[string]string{"TakeSessionCheckpoint": `{"data":{"takeSessionCheckpoint":"` + newer + `"}}`})
	got, err := runTakeCheckpoint3341(t, take.URL)
	if err != nil || strings.TrimSpace(got) != newer {
		t.Errorf("after a clean hand-over the take names the new checkpoint (%v):\n%s", err, got)
	}
}

// A failed registration of a shed WITH a note names the node inline, and the draining take beside it: the
// registration did not replace the earlier one, which may still be armed.
func TestFailedRegistrationWithANoteAlsoDrains3360(t *testing.T) {
	bindWorktree(t)
	url, _ := shedServer(t, registerFails3360())
	out, _, err := runShed(t, url, "--json", "--note-file", handoverNote3341(t))
	if err != nil {
		t.Fatal(err)
	}
	var d struct{ Prompt *string }
	_ = json.Unmarshal([]byte(out), &d)
	if d.Prompt == nil || !strings.Contains(*d.Prompt, "`hadron node get -m mw1 sheds:") || !strings.Contains(*d.Prompt, "take-checkpoint --discard") {
		t.Errorf("inline node plus the draining take:\n%v", d.Prompt)
	}
	take, _ := takeServer3360(t)
	if got, _ := runTakeCheckpoint3341(t, take); strings.Contains(got, olderCheckpoint3360) {
		t.Errorf("a plain take after a failed registration names the older node:\n%s", got)
	}
}

// A failed take keeps the drain: the retry still names nothing.
func TestFailedDrainingTakeKeepsTheDrain3360(t *testing.T) {
	bindWorktree(t)
	url, _ := shedServer(t, registerFails3360())
	_, _, _ = runShed(t, url, "--json")
	if _, err := runTakeCheckpoint3341(t, lostAnswerServer3360(t)); err == nil {
		t.Fatal("setup: a take whose answer is lost fails")
	}
	take, _ := takeServer3360(t)
	if got, _ := runTakeCheckpoint3341(t, take); strings.Contains(got, olderCheckpoint3360) {
		t.Errorf("the drain survives a failed take:\n%s", got)
	}
}

// A shed that fails before it can send a clear (here an --auto note refusal) drains the next take too.
func TestShedFailingBeforeTheClearDrains3360(t *testing.T) {
	bindWorktree(t)
	url, rig := shedServer(t, registerOK3341())
	blank := filepath.Join(t.TempDir(), "blank.md")
	if err := os.WriteFile(blank, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runShed(t, url, "--auto", "--json", "--note-file", blank)
	if err != nil || !strings.Contains(out, `"status": "failed"`) || rig.count("RegisterSessionCheckpoint") != 0 {
		t.Fatalf("setup: a refused note fails the shed before any clear (%v; %v):\n%s", err, rig.calls, out)
	}
	// #3376 blind P2: the receipt says the hand-over failed, and stderr names the draining take, since no prompt is
	// rendered here: the guard when the marker cannot be written.
	if !strings.Contains(out, `"handover": "failed"`) || !strings.Contains(errOut, "take-checkpoint --discard") {
		t.Errorf("a shed that sent no clear reports handover failed and the draining take on stderr:\n%s\n%s", out, errOut)
	}
	take, _ := takeServer3360(t)
	if got, _ := runTakeCheckpoint3341(t, take); strings.Contains(got, olderCheckpoint3360) || !strings.HasPrefix(got, "none") {
		t.Errorf("the take after a shed that sent no clear names the older node:\n%s", got)
	}
}

// A shed run against another server than the binding's sends no clear to the session's server, so it drains too
// (#3376 local P3).
func TestShedOnAnotherServerDrains3360(t *testing.T) {
	dir := teamGitDir(t)
	other := strings.Replace(bindingWithTeamFixture, `"sessionId":"s-new",`, `"sessionId":"s-new","server":"https://elsewhere.example",`, 1)
	if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	url, rig := shedServer(t, registerOK3341())
	out, errOut, _ := runShed(t, url, "--json")
	if rig.count("RegisterSessionCheckpoint") != 0 || !strings.Contains(out, `"status": "failed"`) || !strings.Contains(out, `"handover": "failed"`) || !strings.Contains(errOut, "take-checkpoint --discard") {
		t.Fatalf("a cross-server shed fails, sends no clear and reports the failed hand-over (%v):\n%s\n%s", rig.calls, out, errOut)
	}
	if _, err := os.Stat(drainMarkerPath3360(t)); err != nil {
		t.Errorf("the drain marker is written: %v", err)
	}
}

// --print-prompt mutates nothing, the drain marker included, even when it fails before the clear (#3376 blind P3).
func TestPrintPromptWritesNoDrainMarker3360(t *testing.T) {
	bindWorktree(t)
	over := registerOK3341()
	over["GetWorker"] = `{"errors":[{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`
	url, _ := shedServer(t, over)
	_, _, _ = runShed(t, url, "--print-prompt", "--note-file", handoverNote3341(t))
	newer := "hrn:node:acme.com:iris:sheds:2026-11-29-1100"
	take := fakeGraphQL(t, map[string]string{"TakeSessionCheckpoint": `{"data":{"takeSessionCheckpoint":"` + newer + `"}}`})
	if got, err := runTakeCheckpoint3341(t, take.URL); err != nil || strings.TrimSpace(got) != newer {
		t.Errorf("no drain after --print-prompt (%v):\n%s", err, got)
	}
}

// A marker naming another session does not drain this one's take; an unreadable or unparseable one does (#3376 blind
// P3: doubt fails closed).
func TestDrainMarkerBranches3360(t *testing.T) {
	newer := "hrn:node:acme.com:iris:sheds:2026-11-29-1100"
	for name, tc := range map[string]struct {
		write func(path string) error
		drain bool
	}{
		"another session": {func(p string) error { return os.WriteFile(p, []byte(`{"sessionId":"s-old"}`), 0o600) }, false},
		"unparseable":     {func(p string) error { return os.WriteFile(p, []byte("{"), 0o600) }, true},
		"unreadable":      {func(p string) error { return os.Mkdir(p, 0o700) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			bindWorktree(t)
			path := drainMarkerPath3360(t)
			if err := tc.write(path); err != nil {
				t.Fatal(err)
			}
			take := fakeGraphQL(t, map[string]string{"TakeSessionCheckpoint": `{"data":{"takeSessionCheckpoint":"` + newer + `"}}`})
			got, err := runTakeCheckpoint3341(t, take.URL)
			if err != nil {
				t.Fatal(err)
			}
			if drained := !strings.Contains(got, newer); drained != tc.drain {
				t.Errorf("drain = %v, want %v:\n%s", drained, tc.drain, got)
			}
		})
	}
}

// The prompt's draining take is a real command and flag (the prompt never cites one that does not exist).
func TestDrainingTakeIsInTheCommandTree3360(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	c, _, err := root.Find([]string{"team", "session", "take-checkpoint"})
	if err != nil || c.Name() != "take-checkpoint" || c.Flags().Lookup("discard") == nil {
		t.Fatalf("team session take-checkpoint --discard exists: %v", err)
	}
}

// Item 2: the none line also names the server's spent-and-null case (the registered node is gone, or no longer in the
// worker's own working memory).
func TestTakeCheckpointNoneNamesEveryCause3360(t *testing.T) {
	bindWorktree(t)
	gql := fakeGraphQL(t, map[string]string{"TakeSessionCheckpoint": `{"data":{"takeSessionCheckpoint":null}}`})
	out, err := runTakeCheckpoint3341(t, gql.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, cause := range []string{"the reset wrote none", "already taken", "is gone or no longer in your own working memory"} {
		if !strings.Contains(out, cause) {
			t.Errorf("the none line names %q:\n%s", cause, out)
		}
	}
}

// Item 5: the documented exit 2 and exit 7 mappings (exit 5 is TestTakeCheckpointOnAnEndedSession3341).
func TestTakeCheckpointExitCodes3360(t *testing.T) {
	for _, tc := range []struct {
		name, url string
		want      int
	}{
		{"unknown or not your session", fakeGraphQL(t, map[string]string{"TakeSessionCheckpoint": `{"errors":[{"message":"no such session","extensions":{"code":"BAD_USER_INPUT"}}]}`}).URL, exitcode.Usage},
		{"answer lost", lostAnswerServer3360(t), exitcode.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bindWorktree(t)
			out, err := runTakeCheckpoint3341(t, tc.url)
			var ec *exitcode.CodedError
			if !errors.As(err, &ec) || ec.Code != tc.want {
				t.Fatalf("exit %d, got %v", tc.want, err)
			}
			if strings.Contains(out, "none") {
				t.Errorf("a refusal is not none:\n%s", out)
			}
		})
	}
}

// Item 5: reset-context --json carries the hand-over, as shed does.
func TestResetContextJSONCarriesHandover3360(t *testing.T) {
	for name, tc := range map[string]struct {
		over map[string]string
		note bool
		want string
	}{
		"registered": {registerOK3341(), true, "registered"},
		"cleared":    {registerOK3341(), false, "cleared"},
		"failed":     {registerFails3360(), false, "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			bindWorktree(t)
			t.Setenv(team.AgentPIDEnv, "") // not launched by Orca: nothing is signalled
			url, _ := shedServer(t, tc.over)
			args := []string{"--json"}
			if tc.note {
				args = append(args, "--note-file", handoverNote3341(t))
			}
			out, err := runResetContext(t, url, args...)
			if err != nil {
				t.Fatal(err)
			}
			var d struct {
				Handover *string `json:"handover"`
			}
			if err := json.Unmarshal([]byte(out), &d); err != nil || d.Handover == nil || *d.Handover != tc.want {
				t.Errorf(`--json carries "handover":%q:\n%s`, tc.want, out)
			}
		})
	}
}

// drainMarkerPath3360 is the drain marker beside the binding bindWorktree wrote.
func drainMarkerPath3360(t *testing.T) string {
	t.Helper()
	return filepath.Join(os.Getenv(team.GitDirEnv), "hadron-team-checkpoint-drain.json")
}

// lostAnswerServer3360 accepts every request and drops the connection before answering: exit 7, "its answer was
// lost". A live listener, not a closed one, whose port the next test server can reuse (seen in CI on #3376).
func lostAnswerServer3360(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
