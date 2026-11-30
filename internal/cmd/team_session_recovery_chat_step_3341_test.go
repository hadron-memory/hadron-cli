package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hadron-cli#3341 item 8 (issue comment 7254600000): the recovery prompt's chat step says what the agreed wording
// says (base-agent-system:prompts:recover-after-context-reset r4, step 5). A watermark can be tens of thousands of
// messages back, so the prompt never sends a worker to an unfiltered `chat read --all` from it, never tells it to
// mark the channel read through the head, and tells it to check the named wait first and mark read only what it read.
func TestRecoveryPromptChatStepMatchesTheAgreedWording3341(t *testing.T) {
	bindWorktree(t)
	notes := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(notes, []byte("waiting on Peter's ruling\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{
		"reset, online":  recoveryPrompt3341(t, "reset-context", "--note-file", notes),
		"reset, no note": recoveryPrompt3341(t, "reset-context"),
		"shed, online":   recoveryPrompt3341(t, "shed", "--note-file", notes),
		"shed, offline":  recoveryPrompt3341(t, "shed", "--offline"),
	} {
		t.Run(name, func(t *testing.T) {
			for _, gone := range []string{"--all", "mark-read", "--through", "<watermark>", "--since", "<head>", "to the head"} {
				if strings.Contains(p, gone) {
					t.Errorf("the chat step must not say %q:\n%s", gone, p)
				}
			}
			// hadron-cli#3346 D12: "6. " and the node's step-5 text as ONE contiguous string, so nothing can be put
			// between its sentences.
			const agreed = "Before you act on anything the checkpoint says is waiting, check that it still waits: read the chat message, thread or task it names. Then read your team chat the way your boot prompt says. Never cut the output (no `tail`, no limit of 1), and mark read only what you actually read."
			if !strings.Contains(p, "\n6. "+agreed+"\n") {
				t.Errorf("step 6 is the agreed wording, one contiguous line:\n%s", p)
			}
			// hadron-cli#3346 D9: each anchor must be found (Index is -1 otherwise) and the chat step is step 6.
			ckpt, chat, git := strings.Index(p, "\n5. Checkpoint:"), strings.Index(p, "\n6. Before you act"), strings.Index(p, "\n7. `git status`")
			if ckpt < 0 || chat < 0 || git < 0 || ckpt >= chat || chat >= git {
				t.Errorf("the chat step is step 6, between the checkpoint (5) and git status (7) (%d, %d, %d):\n%s", ckpt, chat, git, p)
			}
		})
	}
}
