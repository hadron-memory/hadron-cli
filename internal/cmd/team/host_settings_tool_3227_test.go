package team

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

func TestSettingsPlatformUsesAccountTool3227(t *testing.T) {
	env := doctorEnv3236(true, "ext4")
	dir, err := os.MkdirTemp(settingsTempRoot3227(), "settings-3227-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "accounts.yaml")
	if err := os.WriteFile(path, []byte("accounts:\n  work:\n    family: claude\n    tool: codex\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env.AccountsPath = func() (string, error) { return path, nil }
	name := "work"
	env.Setup = func(string) (hostSetupDTO, error) {
		return hostSetupDTO{Source: "SERVER", Profile: hostProfileAvailable, Assignments: []hostAssignmentDTO{{WorkerID: "w", Workdir: "r/w", Family: "claude", AccountProfile: &name}}}, nil
	}
	cfg, _, err := settingsPlatformConfig(context.Background(), env, "host")
	if err != nil {
		t.Fatal(err)
	}
	w, ok := cfg.Worker("w")
	if !ok || w.RunsClaudeCode() {
		t.Fatalf("Codex tool should be NOT_APPLICABLE to Claude settings: %+v", w)
	}
}

func TestSettingsPlatformRefusesMissingAccount3227(t *testing.T) {
	env := doctorEnv3236(true, "ext4")
	env.AccountsPath = func() (string, error) { return filepath.Join(t.TempDir(), "accounts.yaml"), nil }
	name := "missing"
	env.Setup = func(string) (hostSetupDTO, error) {
		return hostSetupDTO{Source: "SERVER", Profile: hostProfileAvailable, Assignments: []hostAssignmentDTO{{WorkerID: "w", Workdir: "r/w", Family: "claude", AccountProfile: &name}}}, nil
	}
	// cli#3534: no longer a refusal before any report; the worker is unresolved, so it is reported as drift.
	if _, unresolved, err := settingsPlatformConfig(context.Background(), env, "host"); err != nil || !unresolved["w"] {
		t.Fatalf("a missing account must not be reported clean: unresolved %v, err %v", unresolved, err)
	}
}

func TestSettingsPlatformRejectsUnreadableTool3227(t *testing.T) {
	env := doctorEnv3236(true, "ext4")
	dir, err := os.MkdirTemp(settingsTempRoot3227(), "settings-invalid-3227-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "accounts.yaml")
	if err := os.WriteFile(path, []byte("accounts:\n  work:\n    family: claude\n    tool: unknown\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env.AccountsPath = func() (string, error) { return path, nil }
	name := "work"
	env.Setup = func(string) (hostSetupDTO, error) {
		return hostSetupDTO{Source: "SERVER", Profile: hostProfileAvailable, Assignments: []hostAssignmentDTO{{WorkerID: "w", Family: "claude", AccountProfile: &name}}}, nil
	}
	if _, _, err := settingsPlatformConfig(context.Background(), env, "host"); err == nil {
		t.Fatal("invalid tool must never pass the settings check")
	}
}

func settingsTempRoot3227() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/tmp"
}

func TestSettingsPlatformChecksExplicitClaudeCode3227(t *testing.T) {
	env := doctorEnv3236(true, "ext4")
	dir, err := os.MkdirTemp(settingsTempRoot3227(), "settings-claude-3227-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "accounts.yaml")
	accountDir := filepath.Join(dir, "account")
	if err := os.WriteFile(path, []byte("accounts:\n  work:\n    family: deepseek\n    tool: claude-code\n    configDir: "+accountDir+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env.AccountsPath = func() (string, error) { return path, nil }
	name := "work"
	env.Setup = func(string) (hostSetupDTO, error) {
		return hostSetupDTO{Source: "SERVER", Profile: hostProfileAvailable, Assignments: []hostAssignmentDTO{{WorkerID: "w", Workdir: "r/w", Family: "deepseek", AccountProfile: &name}}}, nil
	}
	cfg, _, err := settingsPlatformConfig(context.Background(), env, "host")
	if err != nil {
		t.Fatal(err)
	}
	w, ok := cfg.Worker("w")
	if !ok || !w.RunsClaudeCode() || w.ClaudeConfigDir != accountDir {
		t.Fatalf("Claude Code account must be checked using its own directory: %+v", w)
	}
	if err := os.MkdirAll(accountDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(accountDir, "settings.json"), []byte(`{"idleCompaction":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	row := settingsWorktreeDTO{Worktree: "r/w", Path: dir}
	checkWorktreeSettings(&row, w, filepath.Join(dir, "managed"), dir, "", []string{accountDir})
	if row.Status != "DRIFT" {
		t.Fatalf("enabled idle compaction must be drift: %+v", row)
	}
}

func TestSettingsPlatformRefusals3227(t *testing.T) {
	for _, tc := range []struct {
		name    string
		source  string
		family  string
		account *string
	}{
		{name: "host sourced", source: "HOST", family: "claude"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := doctorEnv3236(true, "ext4")
			env.AccountsPath = func() (string, error) { return filepath.Join(t.TempDir(), "accounts.yaml"), nil }
			env.Setup = func(string) (hostSetupDTO, error) {
				return hostSetupDTO{Source: tc.source, Profile: hostProfileAvailable, Assignments: []hostAssignmentDTO{{WorkerID: "w", Family: tc.family, AccountProfile: tc.account}}}, nil
			}
			if _, _, err := settingsPlatformConfig(context.Background(), env, "host"); err == nil {
				t.Fatal("expected refusal")
			}
		})
	}
}

func TestSettingsPlatformOrcaUnavailable3227(t *testing.T) {
	env := doctorEnv3236(false, "ext4")
	env.Setup = func(string) (hostSetupDTO, error) {
		return hostSetupDTO{Source: "SERVER", Profile: hostProfileAvailable}, nil
	}
	_, _, err := settingsPlatformConfig(context.Background(), env, "host")
	if exitcode.FromError(err) != exitcode.OrcaUnreachable {
		t.Fatalf("want Orca unavailable, got %v", err)
	}
}

func TestSettingsPlatformRefusesAccountFamilyMismatch3227(t *testing.T) {
	env := doctorEnv3236(true, "ext4")
	dir, err := os.MkdirTemp(settingsTempRoot3227(), "settings-mismatch-3227-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "accounts.yaml")
	if err := os.WriteFile(path, []byte("accounts:\n  work:\n    family: codex\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env.AccountsPath = func() (string, error) { return path, nil }
	name := "work"
	env.Setup = func(string) (hostSetupDTO, error) {
		return hostSetupDTO{Source: "SERVER", Profile: hostProfileAvailable, Assignments: []hostAssignmentDTO{{WorkerID: "w", Family: "claude", AccountProfile: &name}}}, nil
	}
	// cli#3534: a mismatch is an unresolved worker in the report (DRIFT, exit 5 from the command), not a refusal.
	if _, unresolved, err := settingsPlatformConfig(context.Background(), env, "host"); err != nil || !unresolved["w"] {
		t.Fatalf("want the family mismatch unresolved, got %v, %v", unresolved, err)
	}
}
