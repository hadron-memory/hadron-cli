package cmd

import (
	"strings"
	"testing"
)

// cli#3464: a --arg value reaches the model only as {{name}} template data in the flow node's text, and a
// placeholder with no value renders empty on a model hop. The help of every --arg surface states both.
func TestHelpArgPlaceholders3464(t *testing.T) {
	const want = "reach the model only through {{name}} placeholders in the flow node's text (the entry node is the common case); a placeholder with no matching --arg renders empty, with no error"
	for _, args := range [][]string{
		{"schedule", "create", "--help"},
		{"schedule", "preview", "--help"},
		{"run", "trigger", "--help"},
	} {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if help := strings.Join(strings.Fields(out.String()), " "); !strings.Contains(help, want) {
			t.Errorf("%v must say %q:\n%s", args, want, out.String())
		}
	}
}
