package cmd

import (
	"slices"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/agentic"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3489 (hadron-server#5446): the server removed the retired unsigned-grant doors, so the commands that called them are
// gone. Each old spelling answers as an unknown command (exit 2) and sends nothing.
func TestRemovedGrantCommandsAreUnknown3489(t *testing.T) {
	for _, argv := range [][]string{
		{"automation", "grant"},
		{"automation", "grant", "set", "acme.com:team", "--memory", "acme.com:notes", "--trigger-kind", "SCHEDULE", "--trigger-id", "t1", "--yes"},
		{"automation", "grant", "list", "acme.com:team"},
		{"automation", "grant", "ls", "--memory", "acme.com:notes"},
		{"automation", "grant", "revoke", "g1", "--yes"},
		{"app", "memory-grant"},
		{"app", "memory-grant", "add", "acme.com:team", "--memory", "acme.com:notes", "--prefix", "reports", "--yes"},
		{"app", "memory-grant", "list", "acme.com:team"},
		{"app", "memory-grant", "rm", "g1", "--yes"},
	} {
		t.Run(strings.Join(argv[:min(len(argv), 3)], " "), func(t *testing.T) {
			calls, out, err := runTeamTask(t, map[string]string{}, argv...)
			if err == nil {
				t.Fatalf("the command still runs: %q", out)
			}
			if code := exitCodeFor(err); code != exitcode.Usage {
				t.Errorf("exit %d, want %d (unknown command or flag): %v", code, exitcode.Usage, err)
			}
			// The group name is what cobra cannot find; a flag the parent does not have is reported first.
			if msg := err.Error(); !strings.HasPrefix(msg, "unknown command") && !strings.HasPrefix(msg, "unknown flag") {
				t.Errorf("want an unknown-command or unknown-flag refusal, got %q", msg)
			}
			if len(*calls) != 0 {
				t.Errorf("a removed command sent %d request(s): %+v", len(*calls), *calls)
			}
		})
	}
}

// Neither parent lists or points at a removed command, and the agent contract no longer documents one. The generic signed
// path (`team grant`) and the team-snapshot grant stay.
func TestRemovedGrantCommandsLeaveNoHelpOrContractText3489(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	for path, gone := range map[string]string{"automation": "grant", "app": "memory-grant"} {
		parent, _, err := root.Find([]string{path})
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, c := range parent.Commands() {
			names = append(names, c.Name())
		}
		if slices.Contains(names, gone) {
			t.Errorf("hadron %s still has the %q subcommand", path, gone)
		}
	}
	for _, path := range [][]string{{"team", "grant", "create"}, {"team", "grant", "revoke"}, {"automation", "team-snapshot-grant", "set"}} {
		if c, rest, err := root.Find(path); err != nil || len(rest) != 0 || c.Name() != path[len(path)-1] {
			t.Errorf("hadron %s must stay: %v %v", strings.Join(path, " "), rest, err)
		}
	}
	doc := strings.Join(strings.Fields(agentic.Doc()), " ")
	for _, gone := range []string{"hadron automation grant", "`automation grant", "app memory-grant", "memory-grant add", "AUTOMATION READ GRANTS", "DOOR_RETIRED"} {
		if strings.Contains(doc, gone) {
			t.Errorf("agentic-usage still says %q", gone)
		}
	}
}
