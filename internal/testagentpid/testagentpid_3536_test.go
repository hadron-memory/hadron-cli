package testagentpid

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/delivery"
)

// cli#3536: an inherited sandbox mark alone must not prove that a
// HADRON_AGENT_PID is the test's own. Clear keeps the variable only when the
// harness associated that exact pid with its stand-in (the mark names it).
// Every pid here is synthetic, and nothing is signalled.

// TestClearProbe3536 is not a test on its own: the pin below runs it in a
// fresh copy of this binary, as a descendant test run, and reads what Clear
// left in the variable.
func TestClearProbe3536(t *testing.T) {
	out := os.Getenv("HADRON_TEST_CLEAR_PROBE_3536")
	if out == "" {
		t.Skip("helper process only")
	}
	if err := Clear(); err != nil {
		t.Fatal(err)
	}
	v, set := os.LookupEnv(delivery.AgentPIDEnv)
	if !set {
		v = "<unset>"
	}
	if err := os.WriteFile(out, []byte(v+"\n"+os.Getenv(SandboxedEnv)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestClearDoesNotTrustAnInheritedMark3536(t *testing.T) {
	const pid = "424242" // synthetic: never a real agent's pid
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		// (a) the issue's case: a descendant inherits the mark, and a new pid is supplied.
		{"an inherited mark with a newly supplied pid is cleared", []string{SandboxedEnv + "=1", delivery.AgentPIDEnv + "=" + pid}, "<unset>"},
		{"a mark that blessed another pid does not bless this one", []string{SandboxedEnv + "=pid:111", delivery.AgentPIDEnv + "=" + pid}, "<unset>"},
		{"no mark, a pid from outside the run is cleared", []string{delivery.AgentPIDEnv + "=" + pid}, "<unset>"},
		{"a blessing with no pid keeps nothing", []string{SandboxedEnv + "=pid:", delivery.AgentPIDEnv + "="}, "<unset>"},
		// (b) the stand-in the harness itself associated with this exact pid is kept.
		{"the pid the mark blessed is kept", []string{SandboxedEnv + "=pid:" + pid, delivery.AgentPIDEnv + "=" + pid}, pid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, mark := probeClear3536(t, tc.env)
			if got != tc.want {
				t.Errorf("Clear left %s=%q, want %q", delivery.AgentPIDEnv, got, tc.want)
			}
			// A cleared run is marked, so its own descendants start sandboxed.
			if tc.want == "<unset>" && mark != "1" {
				t.Errorf("Clear left %s=%q after clearing, want %q", SandboxedEnv, mark, "1")
			}
		})
	}
}

func probeClear3536(t *testing.T, extra []string) (pid, mark string) {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := []string{}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name != delivery.AgentPIDEnv && name != SandboxedEnv {
			env = append(env, kv)
		}
	}
	out := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(bin, "-test.run=^TestClearProbe3536$")
	cmd.Env = append(append(env, extra...), "HADRON_TEST_CLEAR_PROBE_3536="+out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("probe: %v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("the probe recorded nothing: %v", err)
	}
	pid, mark, _ = strings.Cut(string(b), "\n")
	return pid, mark
}
