package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/team"
	"github.com/hadron-memory/hadron-cli/internal/testagentpid"
)

// cli#3516, acceptance 2: TestMain clears a HADRON_AGENT_PID inherited from
// outside the test run, once for the whole package, so a test added later
// cannot reach the real agent. A value a test sets itself is kept
// only when its stand-in blesses that exact pid (testagentpid.Blessed,
// StandInExport): an inherited mark alone keeps nothing (cli#3536).

// TestAgentPIDProbe3516 is not a test on its own: the pin below runs it in a
// fresh copy of this binary and reads what TestMain left in the variable.
func TestAgentPIDProbe3516(t *testing.T) {
	out := os.Getenv("HADRON_TEST_AGENT_PID_PROBE_3516")
	if out == "" {
		t.Skip("helper process only")
	}
	v, set := os.LookupEnv(team.AgentPIDEnv)
	if !set {
		v = "<unset>"
	}
	if err := os.WriteFile(out, []byte(v), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPackageClearsAnInheritedAgentPID3516(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		// What `go test` run by an Orca-launched agent sees: the agent's pid, no mark.
		{"inherited from outside the run is cleared", outsideRunEnv3516(team.AgentPIDEnv + "=424242"), "<unset>"},
		// A stand-in inside the run: the harness blesses its own pid (cli#3536); the inherited mark alone keeps nothing.
		{"set by a test inside the run is kept", append(os.Environ(), team.AgentPIDEnv+"=424242", testagentpid.Blessed("424242")), "424242"},
		// cli#3536: a run that inherits this process's mark, given a new pid nobody blessed.
		{"an inherited mark with an unblessed pid is cleared", append(os.Environ(), team.AgentPIDEnv+"=424242"), "<unset>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := probeAgentPID3516(t, tc.env); got != tc.want {
				t.Errorf("TestMain left %s=%q, want %q", team.AgentPIDEnv, got, tc.want)
			}
		})
	}
}

func probeAgentPID3516(t *testing.T, env []string) string {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(bin, "-test.run=^TestAgentPIDProbe3516$")
	cmd.Env = append(env, "HADRON_TEST_AGENT_PID_PROBE_3516="+out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("probe: %v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("the probe recorded nothing: %v", err)
	}
	return string(b)
}

// outsideRunEnv3516 is this process's environment as a run started from
// outside would see it: without the agent pid and the sandbox mark, plus extra.
func outsideRunEnv3516(extra ...string) []string {
	env := []string{}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name != team.AgentPIDEnv && name != testagentpid.SandboxedEnv {
			env = append(env, kv)
		}
	}
	return append(env, extra...)
}
