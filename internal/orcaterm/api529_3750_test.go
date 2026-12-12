package orcaterm

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	ts "github.com/hadron-memory/hadron-cli/internal/terminalstatus"
)

// cli#3750: after a failed turn (API 529 Overloaded) Claude Code draws its dim
// "Resend your message to try again" placeholder in an EMPTY composer, and Orca
// reports it as the draft. That hint is not text a person typed; the poller held
// the worker as `draft` for days. The screen is reconstructed from the issue's
// evidence (testdata/api-529-3750/README.md).

const resendHint3750 = "Resend your message to try again"

func capture3750(t *testing.T) *Screen {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "api-529-3750", "resend-hint.json"))
	if err != nil {
		t.Fatal(err)
	}
	sc := NewClient(func(context.Context, []string) Result { return Result{Stdout: string(b)} }).ReadScreen(context.Background(), "h")
	if sc == nil {
		t.Fatal("unreadable capture")
	}
	return sc
}

func with3750(sc *Screen, draft string, edit func(tail []string) []string) *Screen {
	tail := append([]string(nil), sc.Tail...)
	if edit != nil {
		tail = edit(tail)
	}
	return &Screen{Source: sc.Source, Tail: tail, Draft: draft}
}

func TestResendHintUnderAn529IsAnEmptyComposer3750(t *testing.T) {
	now := time.Date(2026, 12, 12, 7, 0, 0, 0, time.UTC)
	for _, draft := range []string{resendHint3750} {
		t.Run(draft, func(t *testing.T) {
			sc := with3750(capture3750(t), draft, nil)
			if st, left := ReadComposerAt(sc, "claude", now); st != ComposerEmpty || left != "" {
				t.Fatalf("ReadComposerAt = %s %q, want empty", st, left)
			}
			if got := Classify(agent("claude"), sc, now); got.Prompt != ts.PromptEmpty {
				t.Fatalf("prompt = %s (%s/%q), want empty", got.Prompt, got.Status, got.Reason)
			}
		})
	}
}

// A person's own text keeps the protection, in every shape the hint could be
// confused with.
func TestADraftAfterAn529StaysADraft3750(t *testing.T) {
	now := time.Date(2026, 12, 12, 7, 0, 0, 0, time.UTC)
	base := capture3750(t)
	typed := func(tail []string) []string {
		for i, l := range tail {
			if l == "❯" {
				tail[i] = "❯ please retry the build"
			}
		}
		return tail
	}
	noError := func(tail []string) []string {
		return append(tail[:2:2], tail[3:]...)
	}
	cases := map[string]*Screen{
		"typed text, Orca's draft":         with3750(base, "please retry the build", typed),
		"typed text on the line, no draft": with3750(base, "", typed),
		"hint text typed after the error":  with3750(base, resendHint3750, typed),
		"hint with no error above":         with3750(base, resendHint3750, noError),
		"other draft text under the error": with3750(base, "retry", nil),
	}
	for name, sc := range cases {
		t.Run(name, func(t *testing.T) {
			if st, _ := ReadComposerAt(sc, "claude", now); st != ComposerDraft {
				t.Fatalf("ReadComposerAt = %s, want draft", st)
			}
		})
	}
}

// The reading is Claude's: a Codex screen is untouched.
func TestResendHintIsNotLiftedForCodex3750(t *testing.T) {
	sc := with3750(capture3750(t), resendHint3750, nil)
	if st, _ := ReadComposerAt(sc, "codex", time.Now()); st == ComposerEmpty {
		t.Fatalf("codex read empty")
	}
}

// A reply that quotes the error line is indented: it is not the harness's.
func TestAQuotedErrorLineDoesNotLiftTheHint3750(t *testing.T) {
	sc := with3750(capture3750(t), resendHint3750, func(tail []string) []string {
		tail[2] = "  " + tail[2]
		return tail
	})
	if st, _ := ReadComposerAt(sc, "claude", time.Now()); st != ComposerDraft {
		t.Fatalf("ReadComposerAt = %s, want draft", st)
	}
}

// The guarded push reads the same draft: under the 529 the hint is no draft,
// text a person typed still is.
func TestPushLiftsTheHintUnderAn529Only3750(t *testing.T) {
	base := capture3750(t)
	now := time.Now()
	if !LiftedPlaceholderDraft(base.Tail, resendHint3750, "claude", now) {
		t.Fatal("the phrase not lifted under the 529")
	}
	if LiftedPlaceholderDraft(base.Tail, "retry", "claude", now) {
		t.Fatal("typed text lifted")
	}
	if LiftedPlaceholderDraft(base.Tail[:2], resendHint3750, "claude", now) {
		t.Fatal("hint lifted with no composer box proven")
	}
}

// A `⎿` tool-result row carrying the same words is ordinary tool output, not
// the harness's 529 (cli#3751 review): the hint under it stays a draft.
func TestAToolResultRowDoesNotLiftTheHint3750(t *testing.T) {
	sc := with3750(capture3750(t), resendHint3750, func(tail []string) []string {
		tail[2] = "  ⎿  API Error: 529 Overloaded. This is a server-side issue, usually temporary"
		return tail
	})
	if st, _ := ReadComposerAt(sc, "claude", time.Now()); st != ComposerDraft {
		t.Fatalf("ReadComposerAt = %s, want draft", st)
	}
}

// A person who types exactly the hint, or its letter, shows it on the prompt
// line: that is a draft, whatever Orca reports.
func TestTypingTheExactHintIsADraft3750(t *testing.T) {
	for _, typed := range []string{resendHint3750, "R"} {
		for _, draft := range []string{typed, ""} {
			sc := with3750(capture3750(t), draft, func(tail []string) []string {
				tail[4] = "❯ " + typed
				return tail
			})
			if st, _ := ReadComposerAt(sc, "claude", time.Now()); st != ComposerDraft {
				t.Fatalf("typed %q (draft %q): %s, want draft", typed, draft, st)
			}
		}
	}
}

// Liveness: the lift reads Unknown as Idle and never clears Busy.
func TestTheHintLiftKeepsBusyAndIdles3750(t *testing.T) {
	sc := with3750(capture3750(t), resendHint3750, nil)
	now := time.Now()
	if _, l := liftedPlaceholderReading(sc, "claude", now, ComposerDraft, Busy); l != Busy {
		t.Fatalf("busy became %v", l)
	}
	if st, l := liftedPlaceholderReading(sc, "claude", now, ComposerDraft, Unknown); st != ComposerEmpty || l != Idle {
		t.Fatalf("got %v/%v, want empty/idle", st, l)
	}
	if l, _ := IdleProofAt(sc, "claude", now); l != Idle {
		t.Fatalf("IdleProofAt = %v, want idle", l)
	}
}

// Orca blanks a person's composer text in the tail and reports it only as the
// draft (screen.go): under a 529 the single letter `R`, or any text but the whole
// phrase, is a draft however bare the box looks (cli#3751 LOCAL F1).
func TestABlankedBoxWithAnyOtherDraftIsADraft3750(t *testing.T) {
	for _, draft := range []string{"R", "r", "Resend", "please retry the build"} {
		sc := with3750(capture3750(t), draft, nil)
		if st, _ := ReadComposerAt(sc, "claude", time.Now()); st != ComposerDraft {
			t.Fatalf("draft %q under a blank box: %s, want draft", draft, st)
		}
		if LiftedPlaceholderDraft(sc.Tail, draft, "claude", time.Now()) {
			t.Fatalf("draft %q lifted by the push under a 529", draft)
		}
	}
}
