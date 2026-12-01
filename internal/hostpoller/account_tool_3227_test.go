package hostpoller

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/hostfacts"
)

func toolAccount3227(t *testing.T, body string) hostfacts.Entry {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses Unix program and account paths")
	}
	dir, err := os.MkdirTemp(toolTempRoot3227(), "acct-3227-")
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

func TestExplicitCodexOverridesClaudeFamily3227(t *testing.T) {
	entry := toolAccount3227(t, "accounts:\n  work:\n    family: claude\n    tool: codex\n    configDir: /accounts/codex\n")
	fx := newPlatform3237(t, iris3237())
	fx.tree("r1", "/orca/hadron-cli/iris")
	fx.account("work", entry)
	step(t, fx.p)
	if w, ok := fx.p.config().Worker("w-iris"); !ok || w.RunsClaudeCode() {
		t.Fatal("Codex tool must be excluded from Claude settings-check")
	}
	if got := fx.p.config().Recipient(fx.p.state, "w-iris", "id-w-iris").TUI; got != "codex" {
		t.Errorf("delivery tool = %q; want codex", got)
	}
	r := fx.start("w-iris", "hadron-cli/iris", map[string]any{"family": "claude"})
	if r.outcome != Succeeded {
		t.Fatalf("start: %+v", r)
	}
	launch := fx.lastLaunch()
	if !contains(launch.Argv, "--no-daemon") || launch.Argv[0] != "/usr/bin/codex" || !contains(launch.Env, "CODEX_HOME=/accounts/codex") || !strings.Contains(launch.Prompt, "--tool codex") {
		t.Fatalf("launch %+v", launch)
	}
}

func TestDeliveryKeepsToolOfTheLaunchedAccount3227(t *testing.T) {
	claude := toolAccount3227(t, "accounts:\n  work:\n    family: claude\n    tool: claude-code\n")
	codex := toolAccount3227(t, "accounts:\n  work:\n    family: claude\n    tool: codex\n")
	fx := newPlatform3237(t, iris3237())
	fx.tree("r1", "/orca/hadron-cli/iris")
	fx.account("work", claude)
	fx.account("other", codex)
	step(t, fx.p)
	r := fx.start("w-iris", "hadron-cli/iris", map[string]any{"family": "claude", "accountProfile": "other"})
	if r.outcome != Succeeded {
		t.Fatalf("start: %+v", r)
	}
	rec, ok := fx.p.recipient("id-w-iris")
	if !ok || rec.TUI != "codex" {
		t.Fatalf("recipient after override: %+v, %v", rec, ok)
	}
}

func TestUnimpliedAndUnknownToolRefuseStart3227(t *testing.T) {
	for _, body := range []string{"family: deepseek", "family: deepseek\n    tool: mystery"} {
		t.Run(strings.ReplaceAll(body, "\n", "_"), func(t *testing.T) {
			dir, err := os.MkdirTemp(toolTempRoot3227(), "acct-refuse-")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(dir) }()
			path := filepath.Join(dir, "accounts.yaml")
			if err := os.WriteFile(path, []byte("accounts:\n  work:\n    "+body+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			_, err = hostfacts.LoadAccounts(path)
			if err == nil {
				t.Fatal("expected loader refusal")
			}
			a := iris3237()
			a.Family = "deepseek"
			fx := newPlatform3237(t, a)
			fx.tree("r1", "/orca/hadron-cli/iris")
			fx.acctErr = err
			step(t, fx.p)
			r := fx.start("w-iris", "hadron-cli/iris", map[string]any{"family": "deepseek"})
			if r.outcome != Failed || fx.launched() != 0 || !strings.Contains(r.reason, "work") || !strings.Contains(r.reason, "tool") {
				t.Fatalf("start %+v, launches %d", r, fx.launched())
			}
		})
	}
}

// Unix uses sticky /tmp so the loader's ancestor trust check accepts the fixture.
func toolTempRoot3227() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/tmp"
}
