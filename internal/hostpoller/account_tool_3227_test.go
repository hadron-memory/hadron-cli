package hostpoller

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/hostfacts"
)

func toolAccount3227(t *testing.T, body string) hostfacts.Entry {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "acct-3227-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "accounts.yaml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	accts, err := hostfacts.LoadAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	return accts.Entries["work"]
}
func TestToolSelectsLaunchAndDelivery3227(t *testing.T) {
	entry := toolAccount3227(t, "accounts:\n  work:\n    family: deepseek\n    tool: claude-code\n    program: /opt/bin/claude\n    configDir: /accounts/work\n")
	a := iris3237()
	a.Family = "deepseek"
	a.Model = ""
	fx := newPlatform3237(t, a)
	fx.tree("r1", "/orca/hadron-cli/iris")
	fx.account("work", entry)
	step(t, fx.p)
	if got := fx.p.config().Recipient(fx.p.state, "w-iris", "id-w-iris").TUI; got != "claude" {
		t.Errorf("delivery tool = %q; want claude", got)
	}
	r := fx.start("w-iris", "hadron-cli/iris", map[string]any{"family": "deepseek"})
	if r.outcome != Succeeded {
		t.Fatalf("start: %+v", r)
	}
	launch := fx.lastLaunch()
	if !contains(launch.Argv, "--dangerously-skip-permissions") || !contains(launch.Env, "CLAUDE_CONFIG_DIR=/accounts/work") {
		t.Fatalf("launch %+v", launch)
	}
}
func TestUnknownToolRefusesBeforeLaunch3227(t *testing.T) {
	a := iris3237()
	fx := newPlatform3237(t, a)
	fx.tree("r1", "/orca/hadron-cli/iris")
	fx.acctErr = &hostfacts.AccountsError{Entry: "work", Key: "tool", Msg: "entry work: unknown tool"}
	step(t, fx.p)
	r := fx.start("w-iris", "hadron-cli/iris", map[string]any{"family": "claude"})
	if r.outcome != Failed || fx.launched() != 0 || !strings.Contains(r.reason, "work") {
		t.Fatalf("start %+v, launches %d", r, fx.launched())
	}
}
