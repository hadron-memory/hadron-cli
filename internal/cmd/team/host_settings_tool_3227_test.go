package team

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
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
	cfg, err := settingsPlatformConfig(context.Background(), env, "host")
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
	if _, err := settingsPlatformConfig(context.Background(), env, "host"); err == nil {
		t.Fatal("a missing account must not be reported clean")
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
	if _, err := settingsPlatformConfig(context.Background(), env, "host"); err == nil {
		t.Fatal("invalid tool must never pass the settings check")
	}
}

func settingsTempRoot3227() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/tmp"
}
