package cmd

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/agentic"
)

// hadron-cli#3030 (the help-text half, after hadron-server#4921 slice B): the help of the defect-link, withdraw
// and register-pick doors names no team role. Who may link a defect and who may withdraw a verdict is the App's
// role lists, with the defaults; the register pick's fallback is the server's. No request, flag or exit code moves.

var teamRoleNames3030 = []string{"qa-engineer", "coordinator", "cli-engineer"}

func helpSquashed3030(t *testing.T, argv ...string) string {
	t.Helper()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append(append([]string{}, argv...), "--help"))
	if err := root.Execute(); err != nil {
		t.Fatalf("%v: %v", argv, err)
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

func requireNoRole3030(t *testing.T, where, text string) {
	t.Helper()
	for _, role := range teamRoleNames3030 {
		if strings.Contains(strings.ToLower(text), role) {
			t.Errorf("%s names the team role %q", where, role)
		}
	}
}

func TestRoleFreeHelpOfTheThreeDoors3030(t *testing.T) {
	cases := []struct {
		argv []string
		want []string
	}{
		{[]string{"team", "task", "link-defect"}, []string{
			"the App's defect-link role list", "when the App lists none, a lead worker", "a person who manages the App"}},
		{[]string{"coding", "pr", "withdraw"}, []string{
			"the App's review-withdraw role list", "when the App lists none, only the reviewer who recorded the verdict or whoever manages the App"}},
		{[]string{"coding", "pr"}, []string{"its reviewer or whoever the App authorizes"}},
		{[]string{"team", "register", "pick"}, []string{"else a fallback holder the server chooses"}},
	}
	for _, c := range cases {
		help := helpSquashed3030(t, c.argv...)
		requireNoRole3030(t, strings.Join(c.argv, " ")+" --help", help)
		for _, want := range c.want {
			if !strings.Contains(help, want) {
				t.Errorf("%v --help must say %q:\n%s", c.argv, want, help)
			}
		}
	}
}

func TestRoleFreeAgenticUsageOfTheThreeDoors3030(t *testing.T) {
	doc := strings.Join(strings.Fields(agentic.Doc()), " ")
	for _, want := range []string{
		"Who may link is the server's, by the App's defect-link role list (a lead worker when it lists none)",
		"by its own reviewer, a worker the App's review-withdraw role list names, or whoever manages the App",
		"The defect-link and review-withdraw lists are read by the server from hadron-server#5934 on; register-pick is stored and not read yet",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("agentic-usage lacks %q", want)
		}
	}
	for _, old := range []string{"a bound `qa-engineer` or `coordinator` worker", "or a coordinator (role coordinator in the App", "no door reads it yet", "no door reads them yet"} {
		if strings.Contains(doc, old) {
			t.Errorf("agentic-usage still says %q", old)
		}
	}
}
