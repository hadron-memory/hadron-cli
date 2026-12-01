// Package testagentpid keeps a test run from signalling the real agent that
// started it (cli#3516).
//
// An agent launched through Orca exports HADRON_AGENT_PID, and `team session
// reset-context` sends SIGTERM to that pid when it is an ancestor of the
// command. The agent is an ancestor of `go test`, so a test that runs
// reset-context in process with the variable inherited ends the agent, and
// still passes.
//
// Only test mains import this package.
package testagentpid

import (
	"os"

	"github.com/hadron-memory/hadron-cli/internal/delivery"
)

// SandboxedEnv marks a test process whose HADRON_AGENT_PID is no longer the
// one inherited from outside the test run. Clear sets it to "1". A test that
// re-runs the test binary under a stand-in agent sets it to "pid:<the
// stand-in's pid>" (see StandInExport and Blessed), and only that exact pid
// survives the re-run's Clear.
const SandboxedEnv = "HADRON_TEST_AGENT_PID_SANDBOXED"

const blessPrefix = "pid:"

// StandInExport is the bash line a stand-in agent runs before re-running the
// test binary ("$0" -test.run=…): it exports its own $$ as the agent pid and
// blesses that exact pid, so the re-run's TestMain keeps it (cli#3536).
const StandInExport = "export " + delivery.AgentPIDEnv + "=$$ " + SandboxedEnv + "=" + blessPrefix + "$$"

// Blessed is the environment entry that makes a re-run of the test binary
// keep HADRON_AGENT_PID=pid: the harness's own association of that exact
// pid with its stand-in.
func Blessed(pid string) string {
	return SandboxedEnv + "=" + blessPrefix + pid
}

// Clear removes a HADRON_AGENT_PID inherited from outside the test run and
// marks the process, once, from a package's TestMain. The variable is kept
// only when the mark blesses that exact, non-empty pid (Blessed,
// StandInExport): a test re-run under its own stand-in agent.
//
// The mark is inherited by every descendant, so a bare mark proves nothing
// about a pid supplied later (cli#3536): a descendant run that inherits
// "1", or a blessing of another pid, still has its HADRON_AGENT_PID cleared.
// A test that needs the variable sets it itself (t.Setenv in process, or a
// blessed stand-in for a re-run), and nothing else can reach the real agent.
func Clear() error {
	if pid, set := os.LookupEnv(delivery.AgentPIDEnv); set && pid != "" && os.Getenv(SandboxedEnv) == blessPrefix+pid {
		return nil
	}
	if err := os.Unsetenv(delivery.AgentPIDEnv); err != nil {
		return err
	}
	return os.Setenv(SandboxedEnv, "1")
}
