package cmd

import (
	"strings"
	"testing"
)

// Removal ends the person's App grants for good, but leaves their organization
// action grants to apply again on a re-add (cli#3510, cor:acl:140:03 and
// cor:acl:040:06). Each consequence is pinned on its own.
func TestOrgMemberRmHelpGrantConsequences3510(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"org", "member", "rm", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	// Rewrapping the help must not break the pins.
	help := strings.Join(strings.Fields(out.String()), " ")
	for name, want := range map[string]string{
		"app grants end for good":              "App grants they hold in the org's Apps are ended for good: re-adding them does not bring those back.",
		"organization action grants come back": "Their organization action grants (`hadron grant`) also stop applying, but apply again if they are re-added while the grant is unrevoked and unexpired.",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("%s: help lacks %q:\n%s", name, want, out.String())
		}
	}
}
