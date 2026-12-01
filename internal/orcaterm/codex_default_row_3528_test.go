package orcaterm

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	ts "github.com/hadron-memory/hadron-cli/internal/terminalstatus"
)

// cli#3528: Codex 0.171.0 draws a standalone `[default]` row between its
// status row and its footer. The composer read took it for something other
// than footer, so an idle Codex screen read screen-unknown and a due wake
// was held for hours. The captures are testdata/codex-default-row-3528 (the
// transcript above the prompt replaced by one neutral row).

var codexDefaultRow3528Captures = []string{"codex-held-chip", "codex-held-atilla", "codex-held-julius"}

// A clock two hours after the captures' stamps, so no reading rests on time.
var now3528 = time.Date(2026, 12, 1, 16, 30, 0, 0, time.UTC)

func capture3528(t *testing.T, name string) *Screen {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "codex-default-row-3528", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	sc := NewClient(func(context.Context, []string) Result { return Result{Stdout: string(b)} }).ReadScreen(context.Background(), "h")
	if sc == nil {
		t.Fatalf("%s: unreadable capture", name)
	}
	return sc
}

// codexDefaultRowTail is the captured shape with a chosen composer line and
// a chosen line above it.
func codexDefaultRowTail(above, composer string) []string {
	return []string{
		"• Done.",
		above,
		composer,
		"  GPT-6.1 Terra medium · ~/orca/workspaces/hadron-cli/julius · Recover session and mine tasks · Main",
		"  [default]",
		"  ← for agents · ? for shortcuts                                                  ⚠ 1 warning · f2 to view",
	}
}

// Pins 1-3: each held capture's composer reads empty, and the terminal idle.
func TestCodexDefaultRowCaptureComposerIsEmpty3528(t *testing.T) {
	for _, name := range codexDefaultRow3528Captures {
		t.Run(name, func(t *testing.T) {
			sc := capture3528(t, name)
			if got := ScreenAgentFamily(sc); got != "codex" {
				t.Fatalf("family = %q, want codex", got)
			}
			if state, _ := ReadComposerAt(sc, "codex", now3528); state != ComposerEmpty {
				t.Fatalf("composer = %s, want empty", state)
			}
			got := Classify(agent("codex"), sc, now3528)
			if got.Status != ts.Idle || got.Prompt != ts.PromptEmpty {
				t.Fatalf("classified %s/%s (%q), want idle/empty", got.Status, got.Prompt, got.Reason)
			}
		})
	}
}

// Control: a running turn over the same rows is never idle. (On main it
// classifies locked, its composer unrecognized; with the row read as footer
// it is busy.)
func TestCodexDefaultRowRunningTurnIsNeverIdle3528(t *testing.T) {
	tail := codexDefaultRowTail("  • Working (6s • esc to interrupt)", "› Ask Codex to do anything")
	if live, _ := IdleProof(tail, "codex"); live != Busy {
		t.Fatalf("idle proof = %s, want busy", live)
	}
	got := Classify(agent("codex"), &Screen{Source: SourceScreen, Tail: tail}, now3528)
	if got.Status == ts.Idle {
		t.Fatalf("classified %s/%s (%q), want never idle", got.Status, got.Prompt, got.Reason)
	}
}

// Pin 4: typed text over the `[default]` row is a draft, never empty. (On
// main it reads screen-unknown: held either way, now under its own reason.)
func TestCodexDefaultRowTypedTextIsADraft3528(t *testing.T) {
	tail := codexDefaultRowTail("  Worked for 39s • 2:00 PM", "› please also check the gate")
	if PromptLineIsEmpty(tail, "codex") {
		t.Fatal("typed text read as an empty prompt")
	}
	if state, _ := ReadComposerAt(&Screen{Source: SourceScreen, Tail: tail}, "codex", now3528); state != ComposerDraft {
		t.Fatalf("composer = %s, want draft", state)
	}
}

// Control: the rule names `[default]` only. Another bracketed row, or any
// other unrecognized row under the status row, stays unrecognized
// (cli#3528's gate: no widening past `[default]` without Codex's own list).
func TestCodexOtherRowUnderStatusStaysUnknown3528(t *testing.T) {
	for _, row := range []string{"  [plan]", "  [explorer]", "  [default] extra", "  Main", "  please also check the gate"} {
		t.Run(row, func(t *testing.T) {
			tail := codexDefaultRowTail("  Worked for 39s • 2:00 PM", "› Ask Codex to do anything")
			tail[4] = row
			if state, _ := ReadComposerAt(&Screen{Source: SourceScreen, Tail: tail}, "codex", now3528); state != ComposerUnknown {
				t.Fatalf("composer = %s, want screen-unknown", state)
			}
		})
	}
}

// Control: an agent that died to a shell stays unrecognized, whatever the
// rows above the shell prompt show.
func TestCodexDeadAgentAtAShellStaysUnknown3528(t *testing.T) {
	tail := append(codexDefaultRowTail("  Worked for 39s • 2:00 PM", "› Ask Codex to do anything"),
		"Terminated", "orca@orca1:~/orca/workspaces/hadron-cli/julius$ ")
	if state, _ := ReadComposerAt(&Screen{Source: SourceScreen, Tail: tail}, "codex", now3528); state != ComposerUnknown {
		t.Fatalf("composer = %s, want screen-unknown", state)
	}
}
