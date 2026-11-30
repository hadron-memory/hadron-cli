package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3346: the deferred P3 follow-ups D1-D12 of #3342's and #3349's review seats. The acceptance is Jonas's
// (issue comment 7255954900), CHECKED by Xabat. The reset-context prompt-file pins (D1, D2) need the exit helper and
// live in team_session_followups_helper_3346_test.go (not on Windows).

// bootPromptJSON3346 is the boot-prompt pins' --json shape.
type bootPromptJSON3346 struct {
	SessionBind *struct {
		Revision int `json:"revision"`
	} `json:"sessionBind"`
	SessionBindUnavailable       bool    `json:"sessionBindUnavailable"`
	SessionBindUnavailableReason *string `json:"sessionBindUnavailableReason"`
}

func bootPromptJSONOf3346(t *testing.T, out string) bootPromptJSON3346 {
	t.Helper()
	var d bootPromptJSON3346
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	return d
}

// D4 + D4-extended + D8: sessionBindUnavailable keeps its bool and names why; readSessionBind reads two items and
// refuses a page that holds more than one, whatever its total says, and a zero total with items.
func TestSessionBootPromptNamesWhySessionBindIsUnavailable3346(t *testing.T) {
	one := sessionServed3341(6)
	// Edited as JSON, never by string slicing: a drifted fixture fails with a message instead of a panic or a silent
	// no-op (hadron-cli#3366 E6, E10).
	twoItemsTotalOne := editServedPage3366(t, one, func(items []any) []any {
		second := map[string]any{}
		for k, v := range items[0].(map[string]any) {
			second[k] = v
		}
		second["id"] = "sp2"
		return append(items, second)
	})
	nullItem := editServedPage3366(t, one, func([]any) []any { return []any{nil} })
	cases := []struct {
		name, served, reason string
	}{
		{"read failed", `{"errors":[{"message":"boom"}]}`, "read-failed"},
		{"two records", strings.Replace(one, `"total":1`, `"total":2`, 1), "ambiguous"},
		{"two items, total one (D8)", twoItemsTotalOne, "ambiguous"},
		{"total zero with an item (D8)", strings.Replace(one, `"total":1`, `"total":0`, 1), "ambiguous"},
		{"not a bind", strings.Replace(one, `"kind":"BIND"`, `"kind":"CHAT"`, 1), "not-bind"},
		{"a null item in a page that adds up (#3366 E5)", nullItem, "ambiguous"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bindWorktree(t)
			out, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": bootPromptServed3341(7), "SessionServedPrompts": c.served}, "--json")
			if err != nil {
				t.Fatalf("boot-prompt: %v", err)
			}
			d := bootPromptJSONOf3346(t, out)
			if d.SessionBind != nil || !d.SessionBindUnavailable {
				t.Errorf("sessionBind is null and sessionBindUnavailable true: %s", out)
			}
			if d.SessionBindUnavailableReason == nil || *d.SessionBindUnavailableReason != c.reason {
				t.Errorf("sessionBindUnavailableReason is %v, want %q: %s", d.SessionBindUnavailableReason, c.reason, out)
			}
		})
	}
	t.Run("readable: the reason is null", func(t *testing.T) {
		bindWorktree(t)
		out, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": bootPromptServed3341(7), "SessionServedPrompts": one}, "--json")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, `"sessionBindUnavailableReason": null`) && !strings.Contains(out, `"sessionBindUnavailableReason":null`) {
			t.Errorf("the reason key is present and null when the bind record was read: %s", out)
		}
		if d := bootPromptJSONOf3346(t, out); d.SessionBind == nil || d.SessionBind.Revision != 6 || d.SessionBindUnavailable {
			t.Errorf("one BIND record is compared: %s", out)
		}
	})
}

// D8: the history read asks for two items, so a second record is seen rather than cut off by the page.
func TestSessionBootPromptReadsTwoBindRecords3346(t *testing.T) {
	bindWorktree(t)
	gql, calls := captureGraphQLFunc(t, func(op string) string {
		switch op {
		case "SessionBootPrompt":
			return bootPromptServed3341(7)
		case "SessionServedPrompts":
			return sessionServed3341(7)
		}
		return `{"data":{}}`
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "boot-prompt", "--server", gql.URL, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	raw, ok := calls["SessionServedPrompts"]
	if !ok {
		t.Fatal("no SessionServedPrompts call")
	}
	var v struct {
		HistoryLimit int `json:"historyLimit"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.HistoryLimit != 2 {
		t.Errorf("the bind history is read two items deep, got %s (%v)", raw, err)
	}
}

// D6: text mode ends with exactly one trailing newline, whether the served text has one or not.
func TestSessionBootPromptTextEndsWithOneNewline3346(t *testing.T) {
	for name, text := range map[string]string{"with a newline": "You are Iris.\nRead the chat.\n", "without one": "You are Iris.\nRead the chat.", "with two (#3358 blind F3)": "You are Iris.\nRead the chat.\n\n"} {
		t.Run(name, func(t *testing.T) {
			bindWorktree(t)
			served := strings.Replace(bootPromptServed3341(8), jsonStr1525(bootPromptText3341), jsonStr1525(text), 1)
			out, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": served, "SessionServedPrompts": sessionServed3341(8)})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(out, "Read the chat.\n") || strings.HasSuffix(out, "\n\n") {
				t.Errorf("the output ends with the text and exactly one newline: %q", out)
			}
		})
	}
}

// D7: the exit-4 and exit-7 branches of boot-prompt.
func TestSessionBootPromptExitBranches3346(t *testing.T) {
	cases := []struct {
		name, served string
		code         int
		says         string
	}{
		// The branches as hadron-cli#3368 (cli#3353) left them: the decision is Query.sessionBootPrompt.
		{"nil worker", `{"data":{"sessionBootPrompt":{"served":{"pointerLevel":"WORKER","compiledNodeId":"cmp1","servedRevSeq":8},"refusal":null},"worker":null}}`, exitcode.NotFound, "does not return worker"},
		{"session answered as absent", sessionRefusal3353("BAD_USER_INPUT"), exitcode.NotFound, "knows no session"},
		{"neither revision nor refusal", `{"data":{"sessionBootPrompt":{"served":null,"refusal":null},"worker":{"id":"wkr1","name":"Iris","prompt":null}}}`, exitcode.Unavailable, "neither the revision"},
		{"revision without text", strings.Replace(bootPromptServed3341(8), `"prompt":`+jsonStr1525(bootPromptText3341), `"prompt":null`, 1), exitcode.NotFound, "does not show its text"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bindWorktree(t)
			out, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": c.served, "SessionServedPrompts": sessionServed3341(8)})
			if exitCodeFor(err) != c.code || !strings.Contains(err.Error(), c.says) {
				t.Errorf("exit %d saying %q, got %v", c.code, c.says, err)
			}
			if out != "" {
				t.Errorf("nothing is printed on stdout: %q", out)
			}
		})
	}
}

// D7: the lines sessionBindLine writes for a failed read, a differing compiled node and a refusal.
func TestSessionBootPromptSessionBindLines3346(t *testing.T) {
	refusal := `{"data":{"sessionBootPrompt":{"served":null,"refusal":"BOOT_PROMPT_NOT_APPROVED"},"worker":{"id":"wkr1","name":"Iris","prompt":null}}}`
	cases := []struct {
		name, served, session, line string
	}{
		{"failed read", bootPromptServed3341(8), `{"errors":[{"message":"boom"}]}`, "the revision this session was bound on could not be read"},
		{"compiled node differs", bootPromptServed3341(8), strings.Replace(sessionServed3341(6), `"compiledNodeId":"cmp1"`, `"compiledNodeId":"cmp0"`, 1), "this session was bound on cmp0 revision 6; the next bind gets cmp1 revision 8"},
		{"refusal, a record only", refusal, sessionServed3341(6), "this session was bound on revision 6 (a record only, not what a bind gets now)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bindWorktree(t)
			out, _, _ := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": c.served, "SessionServedPrompts": c.session})
			lines := strings.Split(out, "\n")
			if len(lines) < 2 || lines[1] != c.line {
				t.Errorf("the second line is %q:\n%s", c.line, out)
			}
		})
	}
}

// D3: the boot prompt `boot-prompt` exits 4 for (after hadron-cli#3368, a session the server answers as absent,
// BAD_USER_INPUT) is a distinct, non-failing entry of recover's unavailable list; other entries say "error", an ended
// session among them.
func TestSessionRecoverMaskedBootPromptIsNotAFailure3346(t *testing.T) {
	r := recoverResponses2062()
	r["SessionBootPromptOutcome"] = sessionRefusal3353("BAD_USER_INPUT")
	type unavailable struct {
		Section string  `json:"section"`
		Reason  string  `json:"reason"`
		Kind    *string `json:"kind"`
	}
	var d struct {
		BootPrompt  *json.RawMessage `json:"bootPrompt"`
		Unavailable []unavailable    `json:"unavailable"`
	}
	js, _, err := runRecover2062(t, r, "--json")
	if err != nil {
		t.Errorf("a masked boot prompt alone does not make recover fail, got %v (exit %d)", err, exitCodeFor(err))
	}
	if e := json.Unmarshal([]byte(js), &d); e != nil {
		t.Fatalf("not JSON: %v\n%s", e, js)
	}
	if len(d.Unavailable) != 1 || d.Unavailable[0].Section != "bootPrompt" || d.Unavailable[0].Kind == nil || *d.Unavailable[0].Kind != "not-visible" {
		t.Errorf("one bootPrompt entry of kind not-visible: %s", js)
	}
	text, _, _ := runRecover2062(t, r)
	if first, _, _ := strings.Cut(text, "\n"); !strings.Contains(first, "not visible") {
		t.Errorf("the first line says the boot prompt is not visible, got %q", first)
	}

	// Any other unavailable entry is kind "error" and still exits 7, the masked boot prompt alongside it.
	r["RecoverWorker"] = `{"errors":[{"message":"boom"}]}`
	js, _, err = runRecover2062(t, r, "--json")
	if exitCodeFor(err) != exitcode.Unavailable {
		t.Errorf("an unreadable section still exits %d, got %v", exitcode.Unavailable, err)
	}
	d.Unavailable = nil
	if e := json.Unmarshal([]byte(js), &d); e != nil {
		t.Fatalf("not JSON: %v\n%s", e, js)
	}
	kinds := map[string]string{}
	for _, u := range d.Unavailable {
		if u.Kind == nil {
			t.Errorf("every unavailable entry carries kind: %s", js)
			continue
		}
		kinds[u.Section] = *u.Kind
	}
	if kinds["bootPrompt"] != "not-visible" || kinds["worker"] != "error" {
		t.Errorf("bootPrompt not-visible, worker error: %v\n%s", kinds, js)
	}

	// Only BAD_USER_INPUT is not visible. Any other refusal, an ended session or another not-found code that also maps
	// to exit 4 among them, stays an error and exits 7 (hadron-cli#3368; #3358 blind delta F1).
	for _, code := range []string{"SESSION_ENDED", "NOT_FOUND", "WORKER_NOT_FOUND"} {
		assertBootPromptReadIsAnError3346(t, code)
	}
}

func assertBootPromptReadIsAnError3346(t *testing.T, code string) {
	t.Helper()
	type unavailable struct {
		Section string  `json:"section"`
		Kind    *string `json:"kind"`
	}
	var d struct {
		Unavailable []unavailable `json:"unavailable"`
	}
	r := recoverResponses2062()
	r["SessionBootPromptOutcome"] = sessionRefusal3353(code)
	js, _, err := runRecover2062(t, r, "--json")
	if exitCodeFor(err) != exitcode.Unavailable {
		t.Errorf("%s: the boot prompt read exits %d, got %v", code, exitcode.Unavailable, err)
	}
	if e := json.Unmarshal([]byte(js), &d); e != nil {
		t.Fatalf("%s: not JSON: %v\n%s", code, e, js)
	}
	if len(d.Unavailable) != 1 || d.Unavailable[0].Section != "bootPrompt" || d.Unavailable[0].Kind == nil || *d.Unavailable[0].Kind != "error" {
		t.Errorf("%s is one bootPrompt entry of kind error: %s", code, js)
	}
}

var stepLine3346 = regexp.MustCompile(`(?m)^(\d+)\. `)

// D11: the recovery prompt's steps are numbered 1 to 7 in order, in every variant.
// (D9 and D12 are in TestRecoveryPromptChatStepMatchesTheAgreedWording3341.)
func TestRecoveryPromptStepsAreNumberedOneToSeven3346(t *testing.T) {
	bindWorktree(t)
	notes := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(notes, []byte("waiting on Peter's ruling\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{
		"reset, checkpoint named": recoveryPrompt3341(t, "reset-context", "--note-file", notes),
		"reset, no checkpoint":    recoveryPrompt3341(t, "reset-context"),
		"shed, checkpoint named":  recoveryPrompt3341(t, "shed", "--note-file", notes),
		"shed, offline":           recoveryPrompt3341(t, "shed", "--offline"),
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, m := range stepLine3346.FindAllStringSubmatch(p, -1) {
				got = append(got, m[1])
			}
			if want := []string{"1", "2", "3", "4", "5", "6", "7"}; fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("steps %v, want %v:\n%s", got, want, p)
			}
		})
	}
}
