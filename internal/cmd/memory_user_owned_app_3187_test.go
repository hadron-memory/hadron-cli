package cmd

import (
	"strings"
	"testing"
)

// hadron-cli#3187 (C4) item 1: memory attach's help says what a user-owned App
// (one with no organization) accepts, as the server builds it today
// (resolvers.mutation.appMemory.ts attachMemoryToApp: no organization check, any
// memory you can read but a system one, App membership required). The words
// agree with C2's attach law (#3185); agentic-usage's attach entry says the same.
func TestMemoryAttachHelpStatesTheUserOwnedApp3187(t *testing.T) {
	for _, args := range [][]string{{"memory", "attach", "--help"}, {"agentic-usage"}} {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetOut(f.IOStreams.Out)
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if args[0] == "agentic-usage" {
			i := strings.Index(text, "`memory attach")
			if i < 0 {
				t.Fatal("agentic-usage has no memory attach entry")
			}
			text = text[i:]
			if j := strings.Index(text, "\n- "); j > 0 {
				text = text[:j]
			}
		}
		flat := strings.Join(strings.Fields(text), " ")
		for _, want := range []string{
			"user-owned App (one with no organization)",
			"no organization to match",
			"your own personal or private memory",
			"--owner-me",
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("%v missing %q:\n%s", args, want, flat)
			}
		}
	}
}
