package orca

// `hadron orca terminal context reset` (cli#1390, ruling R7): the one command
// in the group that types into a terminal. It types the agent's own clear
// command, and only into a terminal that is idle at an empty prompt, checked
// twice: once to decide, and again, on a fresh list and screen of the same
// terminal and process, immediately before the send.

import (
	"context"
	"fmt"
	"io"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
	"github.com/hadron-memory/hadron-cli/internal/output"
	tp "github.com/hadron-memory/hadron-cli/internal/terminalprobe"
	ts "github.com/hadron-memory/hadron-cli/internal/terminalstatus"
	"github.com/spf13/cobra"
)

// clearCommand is each agent's own command that starts a fresh conversation.
var clearCommand = map[string]string{"claude": "/clear", "codex": "/new"}

func newCmdContextReset(f *cmdutil.Factory, env Env) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "reset <worker|terminal-id>",
		Short: "Clear a worker's agent context by typing its clear command at an idle prompt",
		Long: `Types the agent's own clear command into one worker's terminal: /clear for
Claude Code, /new for Codex, by the agent program whatever model it runs; a
screen of any other agent is refused (unrecognized). Its conversation is gone
afterwards: nothing is saved first, no checkpoint is written and the worker
session is not touched.
A worker resetting itself uses hadron team session reset-context instead,
which writes a checkpoint and relaunches.

It types only into a terminal that is idle at an EMPTY prompt: no turn
running, nothing typed, no menu, dialog or question on screen, and an agent
the screen itself shows. It checks that twice: once to decide, and again just
before it types, on a fresh read of the same terminal, which must still run
the same process (Orca's incarnation id). Any other state is refused, and a
refusal types nothing and changes nothing. One window stays open: a draft
typed by hand between that second read and the send would be submitted with
the command in front of it, since Orca's send has no idle-prompt check of
its own.

It asks for confirmation on a terminal; without one, pass --yes. The
<worker|terminal-id> argument works as for the read probes (below); a worker
named "reset" is reached by its terminal id. Orca must be running on this host
with its CLI on PATH; otherwise exit 10, before anything else is asked.

The terminal-context-reset@1 receipt, with --json:

  {"contract":"terminal-context-reset@1","worker":"Joshua","terminal":"term_50a6","result":"sent","command":"/clear","reason":null,"checkedAt":"2026-10-29T16:31:40Z"}

  result  sent         the command was typed and Orca accepted it: the keys
                       landed (what the agent did next is not checked)
          refused      nothing was typed; reason says why
          send_failed  every check passed but Orca did not confirm the send:
                       the keys may or may not have landed, so read the
                       terminal (terminal context, input) before trying again
  reason  null for sent; for refused one of: busy, draft, menu_or_question,
          rate_limited, no_agent, no_screen, bare_shell, multiple_terminals,
          unrecognized, terminal_changed (the terminal went away, now runs
          another process, or its process id was not shown, between the
          check and the send)

Exit 0 when sent, 5 when refused, 1 when the send failed; the receipt is
printed in all three cases, and checkedAt is the time of the last screen read.
Without --yes and no terminal to ask on, exit 2 before anything is typed; a
declined confirmation exits 6, and Orca not answering at the second check
exits 10, both with nothing typed and no receipt.
` + probeArgs,
		Example: `  hadron orca terminal context reset Joshua
  hadron orca terminal context reset term_50a6 --yes --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runContextReset(cmd.Context(), f, env, args[0], yes)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "type the clear command without asking (required when not on a terminal)")
	return cmd
}

func runContextReset(ctx context.Context, f *cmdutil.Factory, env Env, arg string, yes bool) error {
	// Delivery's guard: list, read, wait and send, nothing else.
	client := orcaterm.NewClient(orcaterm.Guard(env.Orca))
	p, err := resolveProbe(ctx, f, env, client, arg)
	if err != nil {
		return err
	}
	res := tp.ContextResetResult{Contract: tp.ContextResetContract, Worker: p.worker, Terminal: p.terminalKey(), Result: tp.ResetRefused, CheckedAt: p.checkedAt()}
	if p.scope != "" && !f.JSON {
		if _, err := fmt.Fprintln(f.IOStreams.ErrOut, "scope:", output.SafeCell(p.scope)); err != nil {
			return err
		}
	}
	if r := resetRefusal(p); r != nil {
		return writeReset(f, res, r)
	}
	command := clearCommand[p.family]
	res.Command = &command
	if err := cmdutil.Confirm(f.IOStreams, yes, fmt.Sprintf("Type %s into %s and clear its agent's conversation?", command, terminalLabel(p.worker, p.terminalKey()))); err != nil {
		return err
	}
	// The second check, on a fresh list and screen: the same handle, the
	// same worktree and the same process, still idle at an empty prompt.
	terms, err := client.List(ctx)
	if err != nil {
		return exitcode.Newf(exitcode.OrcaUnreachable, "Orca stopped answering before the clear command was typed: nothing was typed")
	}
	now := terminalByHandle(terms, p.t.Handle)
	if now == nil || p.t.IncarnationID == "" || now.IncarnationID != p.t.IncarnationID || now.WorktreePath != p.t.WorktreePath {
		return writeReset(f, res, reasonPtr(tp.TerminalChanged))
	}
	sc := client.ReadScreen(ctx, now.Handle)
	again := probed{worker: p.worker, now: env.Now()}
	again.read(*now, sc, orcaterm.Classify(*now, sc, again.now))
	res.CheckedAt = again.checkedAt()
	if r := resetRefusal(again); r != nil {
		return writeReset(f, res, r)
	}
	if again.family != p.family {
		return writeReset(f, res, reasonPtr(tp.TerminalChanged))
	}
	if rc := client.Send(ctx, now.Handle, command, orcaterm.SendOptions{}); !rc.Accepted {
		res.Result = tp.ResetSendFailed
		return writeReset(f, res, nil)
	}
	res.Result = tp.ResetSent
	return writeReset(f, res, nil)
}

// resetRefusal is why p may not be typed into, or nil: it must show an agent
// with a clear command, idle at an empty prompt.
func resetRefusal(p probed) *tp.Reason {
	if r := p.unreadable(true); r != nil {
		return r
	}
	if _, ok := clearCommand[p.family]; !ok {
		return reasonPtr(tp.Unrecognized)
	}
	switch {
	case p.obs.Status == ts.Busy:
		return reasonPtr(tp.Busy)
	case p.obs.Prompt == ts.PromptNotEmpty:
		return reasonPtr(tp.Draft)
	case p.obs.Status != ts.Idle || p.obs.Prompt != ts.PromptEmpty:
		return reasonPtr(tp.Unrecognized)
	}
	return nil
}

// writeReset prints the receipt and returns the exit its result carries.
func writeReset(f *cmdutil.Factory, res tp.ContextResetResult, r *tp.Reason) error {
	res.Reason = r
	if err := output.Write(f.IOStreams, f.JSON, res, func(w io.Writer) error {
		_, err := fmt.Fprintln(w, resetLine(res))
		return err
	}); err != nil {
		return err
	}
	switch res.Result {
	case tp.ResetSent:
		return nil
	case tp.ResetSendFailed:
		return exitcode.Newf(exitcode.Error, "Orca did not confirm the clear command: it may or may not have been typed; read the terminal before trying again")
	}
	why := "no reason"
	if res.Reason != nil {
		why = string(*res.Reason)
	}
	return exitcode.Newf(exitcode.Conflict, "context reset refused (%s): nothing was typed", why)
}

func resetLine(r tp.ContextResetResult) string {
	line := terminalLabel(r.Worker, r.Terminal) + " " + string(r.Result)
	if r.Command != nil {
		line += " " + *r.Command
	}
	return line + reasonNote(r.Reason)
}
