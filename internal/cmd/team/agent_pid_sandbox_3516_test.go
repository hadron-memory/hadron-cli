package team

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/testagentpid"
)

// cli#3516, acceptance 2 and 3: this package holds reset-context and its one
// production read of HADRON_AGENT_PID, so its TestMain clears an inherited
// value as internal/cmd's does, for tests added later. A value a test sets itself is kept
// only when its stand-in blesses that exact pid (testagentpid.Blessed,
// StandInExport): an inherited mark alone keeps nothing (cli#3536).

// TestAgentPIDProbe3516 is not a test on its own: the pin below runs it in a
// fresh copy of this binary and reads what TestMain left in the variable.
func TestAgentPIDProbe3516(t *testing.T) {
	out := os.Getenv("HADRON_TEST_AGENT_PID_PROBE_3516")
	if out == "" {
		t.Skip("helper process only")
	}
	v, set := os.LookupEnv(AgentPIDEnv)
	if !set {
		v = "<unset>"
	}
	if err := os.WriteFile(out, []byte(v), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPackageClearsAnInheritedAgentPID3516(t *testing.T) {
	outside := []string{}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name != AgentPIDEnv && name != testagentpid.SandboxedEnv {
			outside = append(outside, kv)
		}
	}
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		{"inherited from outside the run is cleared", append(outside, AgentPIDEnv+"=424242"), "<unset>"},
		{"set by a test inside the run is kept", append(os.Environ(), AgentPIDEnv+"=424242", testagentpid.Blessed("424242")), "424242"},
		// cli#3536: a run that inherits this process's mark, given a new pid nobody blessed.
		{"an inherited mark with an unblessed pid is cleared", append(os.Environ(), AgentPIDEnv+"=424242"), "<unset>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "pid")
			cmd := exec.Command(bin, "-test.run=^TestAgentPIDProbe3516$")
			cmd.Env = append(tc.env, "HADRON_TEST_AGENT_PID_PROBE_3516="+out)
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("probe: %v\n%s", err, b)
			}
			b, err := os.ReadFile(out)
			if err != nil {
				t.Fatalf("the probe recorded nothing: %v", err)
			}
			if got := string(b); got != tc.want {
				t.Errorf("TestMain left %s=%q, want %q", AgentPIDEnv, got, tc.want)
			}
		})
	}
}
