package accountusage

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestUnknownUsageFamilyDoesNotBlockOtherAccounts3228(t *testing.T) {
	root := t.TempDir()
	cfg, err := LoadConfig(writeCfg(t, "accounts:\n  - label: unknown\n    configDir: "+filepath.Join(root, "unknown")+"\n    family: deepseek\n  - label: known\n    configDir: "+filepath.Join(root, "known")+"\n    family: claude\n"))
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

func TestUsageFamilyAliases3228(t *testing.T) {
	for _, tc := range []struct{ in, want string }{{" ANTHROPIC ", "claude"}, {"OpenAI", "codex"}} {
		t.Run(tc.in, func(t *testing.T) {
			cfg, err := LoadConfig(writeCfg(t, "accounts:\n  - label: a\n    configDir: /tmp/account\n    family: "+tc.in+"\n"))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Accounts[0].Family != tc.want {
				t.Fatalf("family=%q want %q", cfg.Accounts[0].Family, tc.want)
			}
		})
	}
}

func TestUsageFamilyLengthBoundaries3228(t *testing.T) {
	for _, tc := range []struct {
		n     int
		valid bool
	}{{64, true}, {65, false}} {
		family := strings.Repeat("a", tc.n)
		_, err := LoadConfig(writeCfg(t, "accounts:\n  - label: a\n    configDir: /tmp/account\n    family: "+family+"\n"))
		if (err == nil) != tc.valid {
			t.Fatalf("length %d: %v", tc.n, err)
		}
	}
}
