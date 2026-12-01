package cmd

import (
	"strings"
	"testing"
)

// cli#3571 item 1 (cor:api:140:00, cor:api:140:01): these four flags feed arguments the server
// resolves from an id or a fully qualified URN, so their help says "id or URN", not "id" alone.
// The pin covers exactly these flags. `question ask|amend --assignee` stays "by user ID": the
// server takes a bare user id there and does not resolve a URN.
func TestRefFlagsHelpSaysIDOrURN3571(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	for _, tc := range []struct {
		cmd  []string
		flag string
	}{
		{[]string{"node", "recovery", "graph"}, "edge"},
		{[]string{"question", "list"}, "assignee"},
		{[]string{"question", "list"}, "asked-by-worker"},
		{[]string{"question", "list"}, "asked-by-app"},
	} {
		name := strings.Join(tc.cmd, " ") + " --" + tc.flag
		t.Run(name, func(t *testing.T) {
			c, _, err := root.Find(tc.cmd)
			if err != nil || c == nil {
				t.Fatalf("no command %v: %v", tc.cmd, err)
			}
			fl := c.Flags().Lookup(tc.flag)
			if fl == nil {
				t.Fatalf("%s has no --%s", strings.Join(tc.cmd, " "), tc.flag)
			}
			if !strings.Contains(fl.Usage, "id or URN") {
				t.Errorf("%s usage %q does not say \"id or URN\"", name, fl.Usage)
			}
		})
	}
}

// `question list --help` names the two --asked-by-* flags in its filter list; that line says the
// same.
func TestQuestionListHelpAskedByFlagsSayIDOrURN3571(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"question", "list", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	help := strings.Join(strings.Fields(out.String()), " ")
	if !strings.Contains(help, "--asked-by-worker, --asked-by-app asked by that worker or App (by id or URN)") {
		t.Errorf("the filter list does not say the --asked-by-* flags take an id or URN:\n%s", out.String())
	}
}
