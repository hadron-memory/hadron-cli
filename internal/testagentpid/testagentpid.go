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

// SandboxedEnv marks a test process whose HADRON_AGENT_PID is no longer the
// one inherited from outside the test run. A test binary that a test re-runs
// (a bash stand-in agent exporting its own $$, then "$0" -test.run=…) inherits
// the mark, so its TestMain keeps the stand-in's value instead of clearing it.
const SandboxedEnv = "HADRON_TEST_AGENT_PID_SANDBOXED"
