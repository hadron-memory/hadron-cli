package cmd

import (
	"strings"
	"testing"
)

func TestSpecGroupHelpNamesNodeApprove(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "hadron node approve") {
		t.Errorf("spec group help must say where approval happens (hadron node approve):\n%s", out.String())
	}
}
