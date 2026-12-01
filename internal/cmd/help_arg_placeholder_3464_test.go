package cmd

import (
	"strings"
	"testing"
)

// cli#3464: a --arg value reaches the model only as {{name}} template data in the flow node's text, and on a
// model step a placeholder that gets no value renders empty. The help of schedule create, schedule preview and
// run trigger states both (the other --arg surfaces are out of this issue's scope).
func TestHelpArgPlaceholders3464(t *testing.T) {
	const want = "reach the model only through {{name}} placeholders in the flow node's text (the entry node is the common case); on a model step, a placeholder that gets no value renders empty, with no error"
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
