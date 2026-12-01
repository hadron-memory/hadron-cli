package hostfacts

import (
	"errors"
	"strings"
	"testing"
)

func TestAccountsTool3227(t *testing.T) {
	for _, tc := range []struct {
		name, body, family, tool string
		wantErr                  bool
	}{
		{"explicit Claude Code", "accounts:\n  custom:\n    family: deepseek\n    tool: claude-code\n", "deepseek", "claude", false},
		{"explicit Codex", "accounts:\n  custom:\n    family: deepseek\n    tool: codex\n", "deepseek", "codex", false},
		{"unknown family needs tool", "accounts:\n  custom:\n    family: deepseek\n", "", "", true},
		{"unknown tool rejected", "accounts:\n  custom:\n    family: claude\n    tool: mystery\n", "", "", true},
		{"legacy Claude", "accounts:\n  custom:\n    family: claude\n", "claude", "claude", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := LoadAccounts(writeAccounts(t, tc.body, 0600))
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "custom") || !strings.Contains(err.Error(), "tool") {
					t.Fatalf("want entry and tool in refusal: %v", err)
				}
				var ae *AccountsError
				if errors.As(err, &ae) && ae.NeedsNewer {
					t.Fatalf("tool is recognized, not reserved: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			e := a.Entries["custom"]
			if e.Family != tc.family || e.Tool() != tc.tool {
				t.Fatalf("entry: %+v tool %s", e, e.Tool())
			}
		})
	}
}
