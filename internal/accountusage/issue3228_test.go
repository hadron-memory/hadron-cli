package accountusage

import (
	"testing"
)

func TestUnknownUsageFamilyDoesNotBlockOtherAccounts3228(t *testing.T) {
	cfg, err := LoadConfig(writeCfg(t, "accounts:\n  - label: unknown\n    configDir: /tmp/unknown\n    family: deepseek\n  - label: known\n    configDir: /tmp/known\n    family: claude\n"))
	if err != nil {
		t.Fatalf("new family should be accepted: %v", err)
	}
	prepared, err := Prepare(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared) != 2 || prepared[0].Account.Label != "unknown" || prepared[1].Account.Label != "known" {
		t.Fatalf("unexpected accounts: %+v", prepared)
	}
}
