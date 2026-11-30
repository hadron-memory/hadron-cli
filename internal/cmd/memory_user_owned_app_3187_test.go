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
// Membership: the App's user-owner has no exception at attach
// (requireAttachMembership), unlike at create (loadAppAndAuthorize), so both
// commands state the one rule, ownerMembershipRule3187.
const ownerMembershipRule3187 = "the owner of a user-owned App needs no membership row to create their own memory there, but does need one to attach a memory"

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
			// The entry's own bullet, not an earlier cross-reference.
			i := strings.Index(text, "\n- `memory attach <memory>")
			if i < 0 {
				t.Fatal("agentic-usage has no memory attach entry")
			}
			text = text[i+1:]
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
			ownerMembershipRule3187,
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("%v missing %q:\n%s", args, want, flat)
			}
		}
	}
}

// hadron-cli#3187 (C4) item 2: memory set --app --agent --class personal|private
// works in a user-owned App for its owner (no membership row) and each member
// (hadron-server#5186 at 84790c1d; cor:dmo:060:01, cor:dmo:060:20 S6). The
// memory is the caller's own, so the App's owner cannot read a member's memory
// unless it is shared. C1's words (one per class, the derived name) are not
// repeated: the pin only asks for the user-owned case.
func TestMemorySetHelpStatesUserOwnedAppUserMemories3187(t *testing.T) {
	for _, args := range [][]string{{"memory", "set", "--help"}, {"agentic-usage"}} {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetOut(f.IOStreams.Out)
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		// The paragraph that documents the App-scoped personal|private create.
		// In the help it is a blank-line paragraph; in agentic-usage, a "- " bullet.
		sep, marker := "\n\n", "--app <app> --agent <agent> --class personal|private"
		if args[0] == "agentic-usage" {
			sep, marker = "\n- ", "App-scoped `--class personal|private` create"
		}
		var para string
		for _, p := range strings.Split(out.String(), sep) {
			flat := strings.Join(strings.Fields(p), " ")
			if strings.Contains(flat, marker) {
				para = flat
				break
			}
		}
		if para == "" {
			t.Fatalf("%v has no paragraph for the App-scoped --class personal|private create", args)
		}
		for _, want := range []string{
			"user-owned App (one with no organization)",
			"its owner and each member",
			"the App's owner cannot read",
			// Only a personal memory can be shared; a private one never
			// (cor:dmo:060:20, memory share's class table).
			"a personal one only if you share it",
			"memory share",
			// An older server refuses the two callers differently: a member
			// with BAD_USER_INPUT, an owner with no membership row at the
			// membership gate (FORBIDDEN).
			// Whole phrases: the paragraph says "exit 2" elsewhere too.
			"a member gets BAD_USER_INPUT (exit 2)",
			"an owner without a membership row gets FORBIDDEN (exit 8)",
			ownerMembershipRule3187,
		} {
			if !strings.Contains(para, want) {
				t.Errorf("%v missing %q in:\n%s", args, want, para)
			}
		}
		if strings.Contains(para, "not yet supported") {
			t.Errorf("%v still says user-owned Apps are not yet supported:\n%s", args, para)
		}
	}
}
