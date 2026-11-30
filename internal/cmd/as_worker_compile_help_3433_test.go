package cmd

import (
	"strings"
	"testing"
)

// hadron-cli#3433: since hadron-server#5453 a worker-session compile needs no
// signed grant. It writes a new unapproved revision of an existing compiled node
// where the session may write that node's memory, and never creates the node,
// moves a pointer or provisions a grant. The compile help must say so; the
// approval help is a different contract (a worker still needs the signed batch
// grant, cor:agt:040:18) and must keep saying that.
func flatHelp3433(t *testing.T, argv ...string) string {
	t.Helper()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetOut(f.IOStreams.Out)
	root.SetArgs(argv)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

func TestAsWorkerCompileHelpSaysNoGrant3433(t *testing.T) {
	for _, argv := range [][]string{
		{"agent", "compile", "--help"}, {"app", "agent", "compile", "--help"}, {"team", "worker", "compile", "--help"},
	} {
		h := flatHelp3433(t, argv...)
		for _, bad := range []string{"bootprompt.compile.approve", "grant a person signed", "that the grant names", "grant names (to"} {
			if strings.Contains(h, bad) {
				t.Errorf("%v: help still ties a worker-session compile to a signed grant (%q)", argv, bad)
			}
		}
		for _, want := range []string{
			"with no grant",
			"new unapproved revision of a compiled node that already exists",
			"never creates the node",
			"never provisions an organisation grant",
			"where that session may write the memory that holds the compiled node",
			"BOOT_PROMPT_COMPILE_NOT_PERMITTED",
		} {
			if !strings.Contains(h, want) {
				t.Errorf("%v: help lacks %q", argv, want)
			}
		}
	}
}

// The App-Agent pointer requirement belongs to app agent compile alone (an Agent
// or worker session compile just has its setPointer ignored), so the Agent and
// worker pages must not claim a pointer refusal.
func TestAsWorkerCompilePointerRefusalIsAppOnly3433(t *testing.T) {
	app := flatHelp3433(t, "app", "agent", "compile", "--help")
	if !strings.Contains(app, "only when the App-Agent pointer already names the compiled node") {
		t.Error("app agent compile help lost the App-Agent pointer requirement")
	}
	for _, argv := range [][]string{{"agent", "compile", "--help"}, {"team", "worker", "compile", "--help"}} {
		if h := flatHelp3433(t, argv...); strings.Contains(h, "create the node or change a pointer") {
			t.Errorf("%v: claims a pointer refusal that only app agent compile has", argv)
		}
	}
	u := flatHelp3433(t, "agentic-usage")
	if !strings.Contains(u, "`app agent compile` is also refused when the App-Agent pointer does not already name the node") ||
		strings.Contains(u, "create the node or change a pointer") {
		t.Error("agentic-usage must give the App-Agent pointer refusal to app agent compile alone")
	}
}

func TestAsWorkerApproveHelpStillNamesTheGrant3433(t *testing.T) {
	for _, argv := range [][]string{{"node", "approve", "--help"}, {"team", "worker", "approve", "--help"}} {
		h := flatHelp3433(t, argv...)
		if !strings.Contains(h, "bootprompt.compile.approve") {
			t.Errorf("%v: approval help must keep naming the signed batch grant", argv)
		}
	}
}

func TestAgenticUsageCompileSectionSaysNoGrant3433(t *testing.T) {
	u := flatHelp3433(t, "agentic-usage")
	if strings.Contains(u, "compiled node that a signed `bootprompt.compile.approve` grant names") {
		t.Error("agentic-usage still ties a worker-session compile to a signed grant")
	}
	for _, want := range []string{
		"A worker-session compile needs no grant",
		"never provisions an organisation grant",
		"BOOT_PROMPT_COMPILE_NOT_PERMITTED",
		// the approval side is unchanged
		"the server admits each only under a live `bootprompt.compile.approve` grant",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("agentic-usage lacks %q", want)
		}
	}
}
