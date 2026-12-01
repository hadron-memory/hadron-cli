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
// one inherited from outside the test run. A test binary that a test re-runs
// (a bash stand-in agent exporting its own $$, then "$0" -test.run=…) inherits
// the mark, so its TestMain keeps the stand-in's value instead of clearing it.
const SandboxedEnv = "HADRON_TEST_AGENT_PID_SANDBOXED"

// Clear removes a HADRON_AGENT_PID inherited from outside the test run and
// marks the process, once, from a package's TestMain. In a process that
// already carries the mark (a test binary re-run by a test), the variable is
// the test's own and is left as it is.
//
// The mark is inherited by every child, so a test that needs the variable
// sets it itself (t.Setenv, or a stand-in's export) and nothing else can
// reach the real agent. A run started with the mark already set from outside
// is not cleared: the mark is a test-harness name no launch exports.
func Clear() error {
	if os.Getenv(SandboxedEnv) == "1" {
		return nil
	}
	if err := os.Unsetenv(delivery.AgentPIDEnv); err != nil {
		return err
	}
	return os.Setenv(SandboxedEnv, "1")
}
