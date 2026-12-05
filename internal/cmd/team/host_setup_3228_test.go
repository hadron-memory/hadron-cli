package team

import (
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"strings"
	"testing"
)

func TestHostAssignHelpAnyFamily3228(t *testing.T) {
	s := newCmdTeamHostAssign(&cmdutil.Factory{}).Long
	if strings.Contains(s, "server decides which families have a launcher") || strings.Contains(s, "a family with no launcher") || !strings.Contains(s, "any model-family token") || !strings.Contains(s, "host decides") {
		t.Fatalf("help does not state current family contract: %s", s)
	}
}
