package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hadron-cli#3342 blind review (Gloria, 97b19c8c) P2 findings, pinned before the fix.

// F1: a checkpoint that carries a transcript tail but no note is still a checkpoint: the prompt names it.
func TestRecoveryPromptNamesATranscriptOnlyCheckpoint3341(t *testing.T) {
	bindWorktree(t)
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(transcript, []byte("line one\nline two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{
		"shed":          recoveryPrompt3341(t, "shed", "--transcript", transcript),
		"reset-context": recoveryPrompt3341(t, "reset-context", "--transcript", transcript),
	} {
		t.Run(name, func(t *testing.T) {
			// hadron-cli#3341 item 6: named by its take.
			if !strings.Contains(p, "`hadron team session take-checkpoint`") || strings.Contains(p, "Checkpoint: none") {
				t.Errorf("a transcript-only checkpoint is named, never denied:\n%s", p)
			}
		})
	}
}

// F4: the no-note wording does not claim nonexistence of a node, and does not say "reset" on a plain shed.
func TestShedNoNoteWordingIsNeutral3341(t *testing.T) {
	bindWorktree(t)
	p := recoveryPrompt3341(t, "shed")
	if strings.Contains(p, "This reset") {
		t.Errorf("a plain shed's prompt does not call it a reset:\n%s", p)
	}
	url, rig := shedServer(t, nil)
	if _, _, err := runShed(t, url); err != nil {
		t.Fatal(err)
	}
	if body := shedNodeContent3341(t, rig); strings.Contains(body, "this reset") {
		t.Errorf("a plain shed's checkpoint does not call it a reset:\n%s", body)
	}
}

// F2: the checkpoint no longer embeds the recovery prompt, so a written shed hands it over itself: printed after the
// receipt line, and in --json as "prompt".
func TestWrittenShedPrintsTheRecoveryPrompt3341(t *testing.T) {
	bindWorktree(t)
	url, _ := shedServer(t, nil)
	out, _, err := runShed(t, url)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "✓ shed written") || !strings.Contains(out, "`hadron team session boot-prompt`") {
		t.Errorf("a written shed prints its receipt line and then the recovery prompt:\n%s", out)
	}
	url, _ = shedServer(t, nil)
	out, _, err = runShed(t, url, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Status string  `json:"status"`
		Prompt *string `json:"prompt"`
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if d.Status != "written" || d.Prompt == nil || !strings.Contains(*d.Prompt, "session boot-prompt") {
		t.Errorf("--json of a written shed carries the prompt: %s", out)
	}
}

// F3: the bind-time revision is compared only when the session's served-prompt history is exactly one BIND record;
// anything else is reported as unreadable, never compared against the wrong record.
func TestSessionBootPromptComparesOnlyTheSingleBindRecord3341(t *testing.T) {
	two := strings.Replace(sessionServed3341(6), `"total":1`, `"total":2`, 1)
	chat := strings.Replace(sessionServed3341(6), `"kind":"BIND"`, `"kind":"CHAT"`, 1)
	for name, served := range map[string]string{"two records": two, "not a bind": chat} {
		t.Run(name, func(t *testing.T) {
			bindWorktree(t)
			out, _, err := runBootPrompt3341(t, map[string]string{"BoundWorkerBootPrompt": bootPromptServed3341(7), "SessionServedPrompts": served}, "--json")
			if err != nil {
				t.Fatal(err)
			}
			var d struct {
				SessionBind            *json.RawMessage `json:"sessionBind"`
				SessionBindUnavailable bool             `json:"sessionBindUnavailable"`
			}
			if err := json.Unmarshal([]byte(out), &d); err != nil {
				t.Fatalf("json: %v\n%s", err, out)
			}
			if d.SessionBind != nil && string(*d.SessionBind) != "null" || !d.SessionBindUnavailable {
				t.Errorf("an ambiguous history is unreadable, never compared: %s", out)
			}
		})
	}
}
