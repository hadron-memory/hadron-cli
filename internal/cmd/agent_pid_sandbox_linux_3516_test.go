//go:build linux

package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// cli#3516, acceptance 1: an agent that exported its own pid runs this
// package's tests. The test that reached it on main
// (TestResetContextJSONCarriesTheHandover3366) must send it no signal. The
// agent is a bash stand-in that records a SIGTERM instead of dying of it;
// never reproduce this with a real agent's variable set.
func TestAStandInAgentRunningThePackageIsNotSignalled3516(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	signalled := filepath.Join(t.TempDir(), "signalled")
	script := `trap 'echo TERM > "$1"' TERM
export HADRON_AGENT_PID=$$
"$0" -test.run='^TestResetContextJSONCarriesTheHandover3366$' >/dev/null 2>&1
echo "exit $?" > "$1.exit"`
	cmd := exec.Command("bash", "-c", script, bin, signalled)
	cmd.Env = outsideRunEnv3516()
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stand-in: %v\n%s", err, b)
	}
	if b, err := os.ReadFile(signalled + ".exit"); err != nil || string(b) != "exit 0\n" {
		t.Fatalf("the package's test did not pass under the stand-in: %q %v", b, err)
	}
	if _, err := os.Stat(signalled); err == nil {
		t.Fatal("running the package's tests sent SIGTERM to the agent named by HADRON_AGENT_PID")
	}
}
