package cmd

import (
	"strings"
	"testing"
)

// cli#3397: when the grant-requests report is refused (absent, or an unknown
// skip reason) the install has already committed, so `app agent add` prints
// the installed row and then exits 1 naming the report. The long help must say
// so in the FIT's terms (cor:acl:140:01): the Agent IS installed, the exit is
// about the report only, and repeating the command is not the remedy (a repeat is refused as a duplicate and writes nothing).
func TestAppAgentAddLongHelpSaysRefusedReportKeepsInstall(t *testing.T) {
	f, _ := testFactory(t)
	c, _, err := NewRootCmd(f).Find([]string{"app", "agent", "add"})
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	long := strings.Join(strings.Fields(c.Long), " ")
	for _, want := range []string{
		"already committed: the Agent is installed",
		"exit code 1 is about the report only",
		"do not repeat the command",
		"is refused because the Agent is already installed and writes nothing",
	} {
		if !strings.Contains(long, want) {
			t.Errorf("long help must say %q:\n%s", want, long)
		}
	}
}
