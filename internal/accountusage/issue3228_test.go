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
	if len(prepared) != 2 || prepared[0].Account.Label != "unknown" || !prepared[0].NoReader || prepared[1].Account.Label != "known" || prepared[1].NoReader {
		t.Fatalf("unexpected accounts: %+v", prepared)
	}
}

func TestUsageFamilyTokenValidation3228(t *testing.T) {
	for _, family := range []string{"bad/family", "-invalid", "Bad Name"} {
		t.Run(family, func(t *testing.T) {
			_, err := LoadConfig(writeCfg(t, "accounts:\n  - label: a\n    configDir: /tmp/account\n    family: "+family+"\n"))
			if err == nil {
				t.Fatalf("invalid family %q accepted", family)
			}
		})
	}
}
