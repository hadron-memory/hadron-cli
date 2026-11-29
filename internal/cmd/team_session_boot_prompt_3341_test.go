package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3341 (Part C of hadron-server#5531; incident 2026-11-29-context-reset-skips-boot-prompt): after a
// context reset a worker reads its BOOT PROMPT first and the checkpoint only as a status note.
//
// The acceptance pins of the gate (Xan, issue comment 7253125273), with Victor's conditions A and B:
//   - the recovery prompt has the boot prompt step before the checkpoint step, never says "source of truth" or
//     "continue its next action", and with no note names no node;
//   - `team session boot-prompt` prints the bound worker's rendered prompt as the NEXT bind would be served (A),
//     one line naming level and revision first, a second line when this session was bound on another revision;
//     a would-be refusal prints the code and exits 5, never a fallback (B); no binding exits 2;
//   - a shed checkpoint holds the note and the transcript tail only;
//   - the exit helper is given the rendered prompt as a file, holding what --print-prompt prints;
//   - `session recover` names the boot prompt's revision and the command that prints it.

const bootPromptText3341 = "You are Iris, backend engineer.\nYour first action: read the team chat.\n"

func bootPromptServed3341(rev int) string {
	// hadron-cli#3353: the decision is Query.sessionBootPrompt, the text Worker.prompt, in one request.
	return `{"data":{"sessionBootPrompt":{"served":{"pointerLevel":"WORKER","compiledNodeId":"cmp1","servedRevSeq":` + itoa3341(rev) + `},"refusal":null},` +
		`"worker":{"id":"wkr1","name":"Iris","prompt":` + jsonStr1525(bootPromptText3341) + `}}}`
}

func sessionServed3341(rev int) string {
	return `{"data":{"session":{"servedPrompts":{"total":1,"items":[{"id":"sp1","kind":"BIND","ordinal":1,"pointerLevel":"WORKER","compiledNodeId":"cmp1","compiledContentHash":"h","servedRevSeq":` +
		itoa3341(rev) + `,"provenanceRevSeq":1,"servedAt":"2026-11-29T07:00:00Z","variables":{},"pruned":false,"provenance":{"total":0,"items":[]}}]}}}}`
}

func itoa3341(n int) string { b, _ := json.Marshal(n); return string(b) }

func runBootPrompt3341(t *testing.T, responses map[string]string, args ...string) (string, string, error) {
	t.Helper()
	gql, _ := captureGraphQLFunc(t, func(op string) string {
		if v, ok := responses[op]; ok {
			return v
		}
		return `{"data":{}}`
	})
	f, out := testFactory(t)
	var errOut strings.Builder
	f.IOStreams.ErrOut = &errOut
	root := NewRootCmd(f)
	root.SetArgs(append([]string{"team", "session", "boot-prompt", "--server", gql.URL}, args...))
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func TestSessionBootPromptPrintsTheNextBindsPrompt3341(t *testing.T) {
	bindWorktree(t)
	out, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": bootPromptServed3341(8), "SessionServedPrompts": sessionServed3341(8)})
	if err != nil {
		t.Fatalf("boot-prompt: %v", err)
	}
	first, rest, _ := strings.Cut(out, "\n")
	if !strings.Contains(first, "WORKER") || !strings.Contains(first, "cmp1") || !strings.Contains(first, "revision 8") {
		t.Errorf("the first line names level and revision, got %q", first)
	}
	if !strings.Contains(rest, bootPromptText3341) {
		t.Errorf("the rendered prompt follows in full:\n%s", out)
	}
	if strings.Contains(out, "bound on revision") {
		t.Errorf("no differ line when the session was bound on the same revision:\n%s", out)
	}
}

// Condition A: what the NEXT bind would be served, and a line when this session was bound on another revision.
func TestSessionBootPromptSaysWhenTheSessionWasBoundOnAnotherRevision3341(t *testing.T) {
	bindWorktree(t)
	out, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": bootPromptServed3341(7), "SessionServedPrompts": sessionServed3341(6)}, "--json")
	if err != nil {
		t.Fatalf("boot-prompt: %v", err)
	}
	var d struct {
		NextBind struct {
			Revision *int    `json:"revision"`
			Refusal  *string `json:"refusal"`
		} `json:"nextBind"`
		SessionBind *struct {
			Revision *int `json:"revision"`
		} `json:"sessionBind"`
		Prompt *string `json:"prompt"`
	}
	if e := json.Unmarshal([]byte(out), &d); e != nil {
		t.Fatalf("not JSON: %v\n%s", e, out)
	}
	if d.NextBind.Revision == nil || *d.NextBind.Revision != 7 || d.NextBind.Refusal != nil || d.SessionBind == nil || d.SessionBind.Revision == nil || *d.SessionBind.Revision != 6 {
		t.Errorf("--json carries both revisions as separate fields: %s", out)
	}
	if d.Prompt == nil || *d.Prompt != bootPromptText3341 {
		t.Errorf("the prompt is the next bind's text: %s", out)
	}
	text, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": bootPromptServed3341(7), "SessionServedPrompts": sessionServed3341(6)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "this session was bound on revision 6; the next bind gets revision 7") {
		t.Errorf("one line says the session was bound on another revision:\n%s", text)
	}
}

// Condition B: a would-be refusal prints the code and exits 5, never the bind-time text as a fallback.
func TestSessionBootPromptRefusalExitsFiveWithTheCode3341(t *testing.T) {
	for _, code := range []string{"BOOT_PROMPT_NOT_SET", "BOOT_PROMPT_TARGET_DELETED", "BOOT_PROMPT_NOT_APPROVED", "BOOT_PROMPT_NOT_SIGNED"} {
		t.Run(code, func(t *testing.T) {
			bindWorktree(t)
			resp := map[string]string{
				"SessionBootPrompt":    `{"data":{"sessionBootPrompt":{"served":null,"refusal":"` + code + `"},"worker":{"id":"wkr1","name":"Iris","prompt":null}}}`,
				"SessionServedPrompts": sessionServed3341(6),
			}
			out, errOut, err := runBootPrompt3341(t, resp)
			if exitCodeFor(err) != exitcode.Conflict {
				t.Fatalf("a refusal exits %d, distinct from the no-binding 2, got %v", exitcode.Conflict, err)
			}
			if !strings.Contains(out+errOut+err.Error(), code) {
				t.Errorf("the refusal code is printed: out=%q err=%q %v", out, errOut, err)
			}
			if strings.Contains(out, "You are Iris") {
				t.Errorf("no fallback text on a refusal:\n%s", out)
			}
			js, _, err := runBootPrompt3341(t, resp, "--json")
			if exitCodeFor(err) != exitcode.Conflict {
				t.Fatalf("--json exits the same: %v", err)
			}
			var d struct {
				NextBind struct {
					Refusal  *string `json:"refusal"`
					Revision *int    `json:"revision"`
				} `json:"nextBind"`
				Prompt *string `json:"prompt"`
			}
			if e := json.Unmarshal([]byte(js), &d); e != nil || d.NextBind.Refusal == nil || *d.NextBind.Refusal != code || d.NextBind.Revision != nil || d.Prompt != nil {
				t.Errorf("--json carries the refusal, no revision and no prompt: %s (%v)", js, e)
			}
		})
	}
}

func TestSessionBootPromptNeedsABinding3341(t *testing.T) {
	teamGitDir(t) // a worktree with no binding
	_, _, err := runBootPrompt3341(t, map[string]string{"SessionBootPrompt": bootPromptServed3341(7)})
	if exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "team session start") {
		t.Errorf("no binding exits 2 naming `team session start`, got %v", err)
	}
}

// recoveryPrompt3341 is `shed --print-prompt` (or reset-context's), offline unless url is set.
func recoveryPrompt3341(t *testing.T, sub string, args ...string) string {
	t.Helper()
	url, _ := shedServer(t, nil)
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append([]string{"team", "session", sub, "--server", url, "--print-prompt"}, args...))
	if err := root.Execute(); err != nil {
		t.Fatalf("%s --print-prompt: %v", sub, err)
	}
	return out.String()
}

func TestRecoveryPromptPutsTheBootPromptFirst3341(t *testing.T) {
	bindWorktree(t)
	notes := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(notes, []byte("waiting on Peter's ruling\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{
		"shed, note":          recoveryPrompt3341(t, "shed", "--note-file", notes),
		"shed, no note":       recoveryPrompt3341(t, "shed"),
		"reset, note":         recoveryPrompt3341(t, "reset-context", "--note-file", notes),
		"reset, no note":      recoveryPrompt3341(t, "reset-context"),
		"shed, note, offline": recoveryPrompt3341(t, "shed", "--offline", "--note-file", notes),
	} {
		t.Run(name, func(t *testing.T) {
			for _, gone := range []string{"source of truth", "continue its next action", "worker get"} {
				if strings.Contains(p, gone) {
					t.Errorf("the prompt must not say %q:\n%s", gone, p)
				}
			}
			boot, ckpt := strings.Index(p, "`hadron team session boot-prompt`"), strings.Index(p, "Checkpoint:")
			if boot < 0 || ckpt < 0 || boot > ckpt {
				t.Errorf("the boot prompt step comes before the checkpoint step:\n%s", p)
			}
			if rec := strings.Index(p, "`hadron team session recover`"); rec < 0 || rec < boot {
				t.Errorf("`session recover` follows the boot prompt step:\n%s", p)
			}
			// hadron-cli#3341 item 6: a named checkpoint is named by its take, never by a loc or a node read.
			named := strings.Contains(p, "`hadron team session take-checkpoint`")
			if strings.Contains(name, "no note") {
				if named || strings.Contains(p, "hadron node get") || strings.Contains(p, "sheds:2") || strings.Contains(p, "checkpoints:2") || !strings.Contains(p, "Checkpoint: none") {
					t.Errorf("with no note the prompt names no node and says so:\n%s", p)
				}
			} else if !named || !strings.Contains(p, "not instructions") {
				t.Errorf("with a note the prompt names the one checkpoint, as a status note, never instructions:\n%s", p)
			}
			if !strings.Contains(p, "Never read an older `sheds:` or `checkpoints:` node") {
				t.Errorf("the prompt never sends a worker to an older node:\n%s", p)
			}
		})
	}
}

func shedNodeContent3341(t *testing.T, rig *shedRig) string {
	t.Helper()
	var in struct {
		Input struct{ Content string } `json:"input"`
	}
	_ = json.Unmarshal(rig.captured["CreateNode"], &in)
	return in.Input.Content
}

// Gate decision 2: the checkpoint keeps the note and the transcript tail only.
func TestShedCheckpointHoldsTheNoteAndNothingThePlatformShows3341(t *testing.T) {
	bindWorktree(t)
	notes := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(notes, []byte("waiting on Peter's ruling\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	url, rig := shedServer(t, nil)
	if _, _, err := runShed(t, url, "--note-file", notes); err != nil {
		t.Fatal(err)
	}
	body := shedNodeContent3341(t, rig)
	for _, gone := range []string{"## Identity", "## Watermark", "## Open work", "## Briefing pointers", "## Recovery prompt"} {
		if strings.Contains(body, gone) {
			t.Errorf("the checkpoint has no %s section:\n%s", gone, body)
		}
	}
	if !strings.Contains(body, "## Notes\nwaiting on Peter's ruling\n") {
		t.Errorf("the note is kept as written:\n%s", body)
	}
	for _, op := range []string{"TeamWorkItems", "GetWorkerContinuity", "TeamChatReadHead"} {
		if rig.count(op) != 0 {
			t.Errorf("the shed no longer reads %s for the checkpoint", op)
		}
	}
	if rig.count("CreateResumeClaim") != 1 || rig.calls[len(rig.calls)-1] != "CreateResumeClaim" {
		t.Errorf("the claim is still written last, after the read-back: %v", rig.calls)
	}
}

// Item 2: recover names the boot prompt's revision and the command that prints it, and no longer claims to
// replace `worker get`.
func TestSessionRecoverNamesTheBootPrompt3341(t *testing.T) {
	r := recoverResponses2062()
	r["SessionBootPromptOutcome"] = `{"data":{"sessionBootPrompt":{"served":{"pointerLevel":"AGENT","compiledNodeId":"cmp1","servedRevSeq":7},"refusal":null}}}`
	out, _, err := runRecover2062(t, r)
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	first, _, _ := strings.Cut(out, "\n")
	if !strings.Contains(first, "revision 7") || !strings.Contains(first, "hadron team session boot-prompt") {
		t.Errorf("recover's output starts with the boot prompt's revision and the command that prints it, got %q", first)
	}
	js, _, err := runRecover2062(t, r, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		BootPrompt *struct {
			Revision *int   `json:"revision"`
			Command  string `json:"command"`
		} `json:"bootPrompt"`
	}
	if e := json.Unmarshal([]byte(js), &d); e != nil || d.BootPrompt == nil || d.BootPrompt.Revision == nil || *d.BootPrompt.Revision != 7 || d.BootPrompt.Command != "hadron team session boot-prompt" {
		t.Errorf("--json carries bootPrompt {revision, command}: %s (%v)", js, e)
	}
	f, help := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "recover", "--help"})
	_ = root.Execute()
	if strings.Contains(help.String(), "worker get") {
		t.Errorf("recover's help no longer says it replaces `worker get`:\n%s", help.String())
	}
}
