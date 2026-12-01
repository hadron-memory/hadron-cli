//go:build linux

package cmd

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
"$0" -test.v -test.run='^TestResetContextJSONCarriesTheHandover3366$' > "$1.log" 2>&1
echo "exit $?" > "$1.exit"`
	cmd := exec.Command("bash", "-c", script, bin, signalled)
	cmd.Env = outsideRunEnv3516()
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stand-in: %v\n%s", err, b)
	}
	// The target must have RUN and passed: a renamed or skipped test exits 0
	// with nothing run, and no signal would then prove nothing (Jorge F1).
	log, _ := os.ReadFile(signalled + ".log")
	if b, err := os.ReadFile(signalled + ".exit"); err != nil || string(b) != "exit 0\n" {
		t.Fatalf("the package's test did not pass under the stand-in: %q %v\n%s", b, err, log)
	}
	if !strings.Contains(string(log), "--- PASS: TestResetContextJSONCarriesTheHandover3366 ") {
		t.Fatalf("the stand-in did not run TestResetContextJSONCarriesTheHandover3366 to a pass:\n%s", log)
	}
	// Only "no such file" means no signal; any other error leaves it unknown (Jorge F2).
	switch _, err := os.Stat(signalled); {
	case err == nil:
		t.Fatal("running the package's tests sent SIGTERM to the agent named by HADRON_AGENT_PID")
	case !errors.Is(err, fs.ErrNotExist):
		t.Fatalf("cannot tell whether the stand-in was signalled: %v", err)
	}
}
