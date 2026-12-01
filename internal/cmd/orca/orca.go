// Package orca is the `hadron orca` group: integrations that read the Orca
// terminal app (cli#1187). Everything under it needs the Orca CLI/app on THIS
// host and says so; the output contracts it emits (terminal-status@1) carry
// nothing Orca-specific, so another terminal environment could ship its own
// command with the same contract.
package orca

import (
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/spf13/cobra"
)

// NewCmdOrca builds `hadron orca`.
func NewCmdOrca(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "orca",
		Short: "Orca integration: read this host's Orca terminals, and reset an agent's context",
		Long: `Orca integration commands. Orca is the terminal app this team runs its workers
in. These commands read its terminals, so they work only on the host that runs
Orca and need the Orca CLI (` + "`orca`" + `) on PATH; off that host they exit 10. One
command types into a terminal: ` + "`hadron orca terminal context reset`" + ` types the
agent's own clear command, and only at an idle, empty prompt. The others read.

To check that Orca is reachable from this host, run
  hadron orca terminal status no-such-worker
Exit 10 means Orca is not reachable; exit 4 means Orca answered. A usage
error (exit 2 or 3) says nothing about Orca.

To check every active worker's terminal at once, run
  hadron orca terminal status --all
It reads every active worker's terminal, so use the single-name check above
when you only need to know whether Orca answers.

Start with ` + "`hadron orca terminal status --help`" + ` for terminal observations.
For a read-only roster inspection, use ` + "`hadron orca host plan --help`" + `.
The planner reads no screens or wakes and never executes its proposed actions.`,
	}
	cmd.AddCommand(newCmdTerminal(f), newCmdHost(f))
	return cmd
}

func newCmdTerminal(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "terminal",
		Short: "Inspect Orca terminals (needs Orca on this host)",
		Long: `Orca is the terminal app this team runs its workers in. These commands inspect
its terminals on this host. Nothing here acknowledges a wake. Every command
reads the screen and types nothing, except context reset, which types the
agent's own clear command (/clear, /new) and only at an idle, empty prompt.

  status        classify a worker's terminal as busy, idle, locked or dark, and
                print the terminal-status@1 contract (--json for scripts)
  input         what sits in the prompt box (terminal-input@1)
  last-turn     whether a turn runs, and when the last one ended
                (terminal-last-turn@1)
  context       how much context the agent says is left (terminal-context@1)
  context reset type the agent's clear command at an idle, empty prompt,
                clearing its conversation (terminal-context-reset@1; asks
                first, --yes when not on a terminal)
  model-family  which agent and model family the screen shows
                (terminal-model-family@1)

Each reads one screen and reports only what it positively shows: a fact the
screen does not show is "unknown" with a reason, never a guess.

Orca must be running on this host with its CLI on PATH; otherwise exit 10.`,
	}
	env := defaultEnv(f)
	cmd.AddCommand(newCmdStatus(f, env), newCmdInput(f, env), newCmdLastTurn(f, env), newCmdContext(f, env), newCmdModelFamily(f, env))
	return cmd
}
