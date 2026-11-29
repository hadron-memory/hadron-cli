package team

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/delivery"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// hadron-cli#2161 (C12): `team session reset-context` is a context reset that
// relaunches at once (Holger, #109643; the name, #109658). It writes the
// checkpoint and the resume claim exactly as `shed` does, under checkpoints:,
// then leaves a relaunch stamp beside the binding and ends its own agent. The
// host's poller sees that agent exit and relaunches the worker through C5's
// Runner; the stamp only ever makes a relaunch C5 would make happen sooner.

// AgentPIDEnv is the agent's own pid, exported by the Orca launch.
const AgentPIDEnv = delivery.AgentPIDEnv

const (
	relaunchPending = "pending"
	relaunchFailed  = "failed"
	relaunchNone    = "none"

	// agentSignalPending: the agent's pid is proven and pinned, and SIGTERM is
	// sent after this receipt. The receipt cannot report the signal's own
	// result (the agent it goes to is the one that reads it); a signal that
	// still fails says so on stderr (Jibril's delta P2).
	agentSignalPending = "signal-pending"
	// agentEnded is endOwnAgent's word for a signal that was delivered.
	agentEnded   = "signalled"
	agentExitNow = "exit-now"
	agentNone    = "none"

	promptFileWritten = "written"
	promptFileFailed  = "failed"
	promptFileNone    = "none"
)

// resetContextDTO is the stable --json shape of `session reset-context`.
type resetContextDTO struct {
	Status   string  `json:"status"`
	Node     *string `json:"node"`
	Claim    string  `json:"claim"`
	Relaunch string  `json:"relaunch"`
	Exit     string  `json:"exit"`
	Reason   *string `json:"reason"`
	// Handover is the checkpoint hand-over, as `session shed` reports it (hadron-cli#3341 item 6).
	Handover string `json:"handover"`
	// PromptFile is the exit helper's recovery prompt file (hadron-cli#3346 D2): "written", "failed" (the helper
	// is given --checkpoint only) or "none" when no helper consumes one.
	PromptFile string `json:"promptFile"`
	// Prompt is set only by --print-prompt.
	Prompt *string `json:"prompt,omitempty"`
}

// recoveryPromptFile is the rendered recovery prompt, beside the binding, that the exit helper is given
// (hadron-cli#3341 item 7): a host stages the CLI's text and carries no copy of its own.
const recoveryPromptFile = "hadron-team-recovery-prompt.md"

func newCmdSessionResetContext(f *cmdutil.Factory) *cobra.Command {
	o := &shedOptions{resetContext: true}
	cmd := &cobra.Command{
		Use:   "reset-context [--note-file <path>] [--transcript <path>] [--print-prompt]",
		Short: "Reset your context: checkpoint, end this agent, and have the host relaunch it at once",
		Long: `Reset this worktree's worker context and come back at once, in the same
session. In order:

  1. the checkpoint node, ` + "`checkpoints:<YYYY-MM-DD-HHMMSS>`" + ` (UTC) in the worker's
     own memory, read back, exactly as ` + "`session shed`" + ` writes its node
     (the note and the transcript tail only, --note-file and --transcript).
     Write a note only when something is in flight that the platform does not
     show; without --note-file the node says so and the recovery prompt names
     no checkpoint;
  2. the resume claim, last of the server writes;
  3. a relaunch stamp beside the session binding, naming this worker,
     session and checkpoint;
  4. the end of this agent: SIGTERM to exactly the pid the host's Orca launch
     exported as ` + AgentPIDEnv + `, and only while that pid is an
     ancestor of this command. Never a pattern, never another process.

The host (team host run) sees the agent it launched exit, finds the fresh stamp for
the same session, and starts a new agent in the same worktree through the
same launcher, guards and hourly cap as its periodic relaunch. The new
agent follows the recovery prompt: its boot prompt first
(` + "`session boot-prompt`" + `), then ` + "`session recover`" + `, then the checkpoint, when one
is named, as a status note only.

--print-prompt  print the recovery prompt this reset would hand on, and nothing
          else: no node, no claim, no stamp, no signal, no helper. The note file
          is not read; given --note-file, the prompt names
          ` + "`session take-checkpoint`" + `, which a reset at this moment would register.
If anything does not line up (no stamp, another session, a refusal, the cap,
the host is not running), nothing is started early and the host's ordinary relaunch sweep
brings the worker back. A failed checkpoint writes no stamp and ends nothing.

--json prints {"status":"written|failed","node","claim":"written|failed|none",
"relaunch":"pending|failed|none","exit":"signal-pending|helper-pending|exit-now|none","reason",
"handover":"registered|cleared|failed|none","promptFile":"written|failed|none"}.
handover is the checkpoint hand-over:
registered (the node is registered for ` + "`session take-checkpoint`" + `), cleared (no
note or transcript, or a reset that failed: an explicit none is registered),
failed (the registration was refused or lost twice, or a failed reset could not
send its clear; the recovery prompt then
names the node inline when there is one, else says none, and has the next
context run ` + "`session take-checkpoint --discard`" + ` once), none (nothing was
registered). "promptFile":"written|failed|none" is the exit helper's prompt
file (below): "none" when no helper is run.
"signal-pending" is NOT success: it means the CLI signals next, and the
outcome is not in this receipt. The agent's pid is proven and pinned, and
SIGTERM goes to it right after this receipt is written. A receipt that
cannot be written signals nothing. A signal that still fails says so on
stderr ("exit it now").
"helper-pending" is NOT success either: this host names an exit helper (below),
it was validated, and it is run right after this receipt. Then end your turn now
and run nothing more: the helper ends this AGENT once it is idle, never the
session: the binding and the session stay, and the host relaunches the agent.
A receipt that cannot be written runs no helper (stderr says so), and a helper
that fails or times out after the receipt is said on stderr: exit your agent
yourself.
"exit-now": nothing will be signalled, because this agent was not launched
through Orca by the host or its pid could not be proven, and no exit helper
ran (none is configured, or "reason" says why the configured one was refused).
Exit your agent yourself within two minutes.

Exit helper (host configuration, only on the "exit-now" branch, after the
checkpoint and the relaunch stamp are written): the file ` + exitHelperFile + ` in the
Hadron config directory ($XDG_CONFIG_HOME/hadron, default ~/.config/hadron)
holds one absolute path. It is never read from a
repository, a binding or the server. The file and the helper must be regular
files you own that group and others cannot write; a symlink is refused. The
helper is run without a shell as "<helper> --checkpoint <node URN>
--prompt-file <path>" with a bounded timeout, its output discarded and never
echoed. The prompt file holds the rendered recovery prompt, the text
--print-prompt prints, mode 0600 beside the session binding: stage that text
for the relaunched agent rather than a copy of your own. The previous reset's
file is removed first, so a write that fails leaves no file at that path. A
prompt file that cannot be written is said on stderr and in
"promptFile":"failed", and the helper is run with --checkpoint only, never
given a path. When the binding's directory cannot be locked or the old file
cannot be removed, that old file can remain, unnamed. It must return
promptly (fork a watcher and return; never wait for this command to exit) and
end the agent only after this command has returned and the agent is idle.
Every directory above the helper, up to the root, must be owned by you or root
and not writable by group or others (a sticky directory is allowed), even above
a directory only you can enter. A symlink on the way is followed, must be
yours or root's, and the directory holding it is checked too. All of this is
checked again just before the helper runs. A refused helper is not run:
"exit-now" with the reason.
Exit 0 unless the command line is wrong.`,
		Example: `  # reset with your own narrative carried into the checkpoint
  hadron team session reset-context --note-file reset-notes.md --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.transcriptEmpty = cmd.Flags().Changed("transcript") && strings.TrimSpace(o.transcript) == ""
			if o.transcriptEmpty {
				return exitcode.Newf(exitcode.Usage, "--transcript names a file but was empty (an unset variable?); omit it for no transcript tail")
			}
			o.noteFileSet = cmd.Flags().Changed("note-file")
			o.now = time.Now
			if o.printPrompt {
				return printResetPrompt(cmd.Context(), f, *o)
			}
			if o.noteFileSet {
				text, refusal := shedNotesOf(o.noteFile)
				if refusal != "" {
					return exitcode.Newf(exitcode.Usage, "%s", refusal)
				}
				o.notes, o.notesRead = text, true
			}
			return runResetContext(cmd.Context(), f, *o)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.transcript, "transcript", "", "append the tail of this host transcript file to the node (opt-in; NOT scrubbed)")
	fl.StringVar(&o.noteFile, "note-file", "", "append this file's text (UTF-8, 64 KiB at most) to the node as ## Notes (NOT scrubbed)")
	fl.BoolVar(&o.printPrompt, "print-prompt", false, "print the recovery prompt only: no node, no claim, no stamp, nothing ended")
	return cmd
}

// printResetPrompt is reset-context --print-prompt: the prompt runShed would render, with nothing written.
func printResetPrompt(ctx context.Context, f *cmdutil.Factory, o shedOptions) error {
	p := runShed(ctx, f, o).dto
	d := resetContextDTO{Status: p.Status, Node: p.Node, Claim: p.Claim, Relaunch: relaunchNone, Exit: agentNone, Reason: p.Reason, Handover: p.Handover, PromptFile: promptFileNone, Prompt: p.Prompt}
	if d.Reason != nil && d.Status == shedFailed {
		_, _ = fmt.Fprintf(f.IOStreams.ErrOut, "hadron: team session reset-context: %s\n", *d.Reason)
	}
	return output.Write(f.IOStreams, f.JSON, d, func(w io.Writer) error {
		if d.Prompt == nil {
			return nil
		}
		_, e := fmt.Fprint(w, *d.Prompt)
		return e
	})
}

func runResetContext(ctx context.Context, f *cmdutil.Factory, o shedOptions) error {
	shed := runShed(ctx, f, o)
	out := shed.dto
	d := resetContextDTO{Status: out.Status, Node: out.Node, Claim: out.Claim, Relaunch: relaunchNone, Exit: agentNone, Reason: out.Reason, Handover: out.Handover, PromptFile: promptFileNone}
	if out.Status == shedWritten && out.Node != nil {
		if err := writeRelaunchStamp(ctx, *out.Node, o.now()); err != nil {
			// No stamp: nothing is ended, so the agent does not wait on a
			// relaunch that will not come early.
			d.Relaunch = relaunchFailed
			reason := "the relaunch stamp could not be written; nothing was ended"
			d.Reason = &reason
		} else {
			d.Relaunch = relaunchPending
		}
	}
	if line := stderrLine(d.Reason != nil && (d.Status == shedFailed || d.Claim == shedClaimFailed || d.Relaunch == relaunchFailed), d.Reason, d.Handover); line != "" {
		_, _ = fmt.Fprintf(f.IOStreams.ErrOut, "hadron: team session reset-context: %s\n", line)
	}
	var agent ownAgent
	if d.Relaunch == relaunchPending {
		d.Exit = agentExitNow
		if a, ok := pinOwnAgent(os.Getenv(AgentPIDEnv)); ok {
			agent, d.Exit = a, agentSignalPending
		} else if path, validated, refusal, configured := lookupExitHelper(); configured {
			// cli#3299: only on this branch, only after the checkpoint and the stamp are written. A refused
			// helper is not run and the receipt says exit-now with the reason; a validated one is run after
			// the receipt, as the signal is.
			if refusal != "" {
				reason := exitHelperRefusal(refusal)
				d.Reason = &reason
			} else {
				reason := helperPendingReason
				promptFile, perr := writeRecoveryPromptFile(ctx, shed.recovery)
				if perr != nil {
					d.PromptFile = promptFileFailed
					_, _ = fmt.Fprintf(f.IOStreams.ErrOut, "hadron: team session reset-context: the recovery prompt file could not be written (%v); the exit helper is given the checkpoint only\n", perr)
				} else {
					d.PromptFile = promptFileWritten
				}
				agent, d.Exit, d.Reason = exitHelper{path: path, checkpoint: *out.Node, promptFile: promptFile, validated: validated}, agentHelperPending, &reason
			}
		}
	}
	finishResetContext(f.IOStreams.ErrOut, agent, func() error {
		return output.Write(f.IOStreams, f.JSON, d, func(w io.Writer) error {
			if d.Status == shedFailed {
				return nil
			}
			node := ""
			if d.Node != nil {
				node = *d.Node
			}
			_, e := fmt.Fprintf(w, "✓ context reset %s: %s (claim: %s, relaunch: %s)\n", d.Status, node, d.Claim, d.Relaunch)
			if e == nil && d.Exit == agentExitNow {
				_, e = fmt.Fprintln(w, "This agent could not be ended by its own pid (not launched by the host through Orca, or its pid could not be proven): exit it now; the host relaunches the worker.")
				if e == nil && d.Reason != nil {
					_, e = fmt.Fprintln(w, *d.Reason)
				}
			}
			if e == nil && d.Exit == agentHelperPending {
				_, e = fmt.Fprintln(w, *d.Reason)
			}
			return e
		})
	})
	return nil
}

// ownAgent is this command's agent, pinned and proven, ready to signal.
type ownAgent interface {
	signal() error
	close()
}

// finishResetContext writes the receipt FIRST, while the agent still reads
// it, and only then signals the pinned agent (Jibril's delta P2s). Every
// refusal came before, in the pin. A receipt that could not be written
// signals nothing: the agent has not been told, so it is not ended. A signal
// that still fails (the process already gone) is said on stderr: exit now.
// The pinned handle is closed on every path.
func finishResetContext(errOut io.Writer, agent ownAgent, receipt func() error) {
	err := receipt()
	if agent == nil {
		return
	}
	defer agent.close()
	receiptFailed := "hadron: team session reset-context: the receipt could not be written, so nothing was signalled: exit your agent yourself; the host relaunches the worker."
	signalFailed := "hadron: team session reset-context: the signal to this agent failed after the receipt: exit it now; the host relaunches the worker."
	if n, ok := agent.(interface{ receiptFailed() string }); ok {
		receiptFailed = n.receiptFailed()
	}
	if n, ok := agent.(interface{ signalFailed() string }); ok {
		signalFailed = n.signalFailed()
	}
	if err != nil {
		_, _ = fmt.Fprintln(errOut, receiptFailed)
		return
	}
	if agent.signal() != nil {
		_, _ = fmt.Fprintln(errOut, signalFailed)
	}
}

// writeRecoveryPromptAtomic is the prompt file's write. A variable only so a test can make it fail
// (SetRecoveryPromptWriteFailForTest). TESTS ONLY and not goroutine-safe: the setter swaps a package-level
// variable, so a test that uses it must not run in parallel (hadron-cli#3366 E4).
var writeRecoveryPromptAtomic = func(h cacheHandle, data []byte) error {
	return h.writeAtomic(recoveryPromptFile, data)
}

// SetRecoveryPromptWriteFailForTest makes the prompt file's write fail, without writing, and returns a restore func.
func SetRecoveryPromptWriteFailForTest() func() {
	old := writeRecoveryPromptAtomic
	writeRecoveryPromptAtomic = func(cacheHandle, []byte) error { return fmt.Errorf("injected write failure") }
	return func() { writeRecoveryPromptAtomic = old }
}

// writeRecoveryPromptFile writes the rendered recovery prompt beside the binding, under the binding's lock,
// atomically and private (0600), and returns its path. "" with an error when it cannot be written.
//
// The name is fixed, so the previous reset's file is removed first (hadron-cli#3346 D1): a write that then fails
// leaves nothing at the path, because writeAtomic renames into place only once the whole text is written. When the
// binding cannot be located or locked, or the old file cannot be removed, that file can remain (#3358 blind F2);
// the error is returned, so the helper is given --checkpoint only and is never pointed at it.
func writeRecoveryPromptFile(ctx context.Context, prompt string) (string, error) {
	loc, err := locateBinding(ctx, false)
	if err != nil {
		return "", err
	}
	if err := withBindingLockAt(loc, func(h cacheHandle) error {
		if err := h.remove(recoveryPromptFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if prompt == "" {
			return fmt.Errorf("no prompt")
		}
		return writeRecoveryPromptAtomic(h, []byte(prompt))
	}); err != nil {
		return "", err
	}
	return filepath.Join(loc.dir, recoveryPromptFile), nil
}

// writeRelaunchStamp writes the stamp beside the binding, under the binding's
// lock, atomically (a private temp file renamed into place).
func writeRelaunchStamp(ctx context.Context, checkpoint string, now time.Time) error {
	b, _, err := readBindingFile(ctx)
	if err != nil || b == nil || b.WorkerID == "" || b.SessionID == "" {
		return fmt.Errorf("no bound session")
	}
	loc, err := locateBinding(ctx, false)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(delivery.RelaunchStamp{Version: 1, WorkerID: b.WorkerID, SessionID: b.SessionID, Checkpoint: checkpoint, RequestedAt: now.UTC()})
	if err != nil {
		return err
	}
	return withBindingLockAt(loc, func(h cacheHandle) error {
		return h.writeAtomic(delivery.RelaunchStampFile, raw)
	})
}
