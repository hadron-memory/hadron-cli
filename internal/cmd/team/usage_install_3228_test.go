package team

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
)

func TestUsageInstallAcceptsNewFamily3228(t *testing.T) {
	_, _, _ = healthHarness(t, "systemctl")
	root := t.TempDir()
	cfg := filepath.Join(root, "usage.yaml")
	body := "memory: hrn:mem:example.com:team\naccounts:\n  - label: unknown\n    configDir: " + root + "\n    family: deepseek\n"
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := usageRun(&cmdutil.Factory{}, "install", "--config", cfg, "--interval", "15m", "--bin", "/usr/local/bin/hadron")
	if err != nil {
		t.Fatal(err)
	}
}
