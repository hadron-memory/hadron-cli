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

// cli#3426: removal ends no grants, and the re-add writes none, while another
// installed Agent imports the removed one: it is still installed in the App
// (cor:acl:140:03). The sentence about remove and re-install must say so.
func TestAppAgentAddLongHelpExceptsAnImportedAgentFromRemoval3426(t *testing.T) {
	f, _ := testFactory(t)
	c, _, err := NewRootCmd(f).Find([]string{"app", "agent", "add"})
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	long := strings.Join(strings.Fields(c.Long), " ")
	want := "removing it ends its own grants in this App, unless another installed Agent imports it: then its grants stay and installing it again writes none."
	if !strings.Contains(long, want) {
		t.Errorf("long help must say %q:\n%s", want, long)
	}
}
