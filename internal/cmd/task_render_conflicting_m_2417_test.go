package cmd

import (
	"strings"
	"testing"
)

// cli#2417 F1: a qualified reference names its own memory, so a -m naming a
// DIFFERENT memory is ignored; task render says so on stderr and changes
// nothing else (stdout, --json, exit code and the request stay as without -m).
func runRender2417(t *testing.T, asJSON bool, args ...string) (stdout, stderr string, requests int) {
	t.Helper()
	server, captured := renderFixture1010(t, `{"data":{"renderRunNode":"body"}}`)
	f, out := testFactory(t)
	root := NewRootCmd(f)
	full := append([]string{"task", "render"}, args...)
	full = append(full, "--server", server.URL)
	if asJSON {
		full = append(full, "--json")
	}
	root.SetArgs(full)
	if err := root.Execute(); err != nil {
		t.Fatalf("render %v: %v", args, err)
	}
	return out.String(), f.IOStreams.ErrOut.(*strings.Builder).String(), len(captured.snapshot())
}

func TestTaskRenderConflictingMemoryWarns2417(t *testing.T) {
	ref := "hrn:node:acme.com:kb:tasks:brief"
	for _, asJSON := range []bool{false, true} {
		baseOut, baseErr, _ := runRender2417(t, asJSON, ref)
		if baseErr != "" {
			t.Fatalf("no -m must be silent: %q", baseErr)
		}
		out, errOut, n := runRender2417(t, asJSON, ref, "-m", "other.org:dev")
		want := "warning: -m other.org:dev ignored: " + ref + " names its own memory (hrn:mem:acme.com:kb)\n"
		if errOut != want {
			t.Fatalf("json=%t stderr=%q want %q", asJSON, errOut, want)
		}
		if out != baseOut || n != 1 {
			t.Fatalf("json=%t stdout changed or request count %d: %q vs %q", asJSON, n, out, baseOut)
		}
	}
}

func TestTaskRenderSilentWhenMemoryAgrees2417(t *testing.T) {
	ref := "hrn:node:acme.com:kb:tasks:brief"
	for _, tc := range []struct{ name, ref, m string }{
		{"same memory", ref, "acme.com:kb"},
		{"legacy double-colon spelling of the same memory", ref, "acme.com::kb"},
		{"memory URN spelling of the same memory", ref, "hrn:mem:acme.com:kb"},
		{"legacy qualified ref, same memory", "acme.com::kb::tasks:brief", "hrn:mem:acme.com:kb"},
		{"bare loc composes", "tasks:brief", "acme.com:kb"},
		{"node id", "01a24af8ec5c7fb593ec12cbfbb47e7f", "other.org:dev"},
		{"unparseable -m", ref, "not a memory"},
		{"memory id as -m", ref, "01a24af8ec5c7fb593ec12cbfbb47e7f"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, errOut, _ := runRender2417(t, false, tc.ref, "-m", tc.m)
			if errOut != "" {
				t.Fatalf("expected silence, got %q", errOut)
			}
		})
	}
}

func TestTaskRenderWarnsForLegacyQualifiedRef2417(t *testing.T) {
	_, errOut, _ := runRender2417(t, false, "acme.com::kb::tasks:brief", "-m", "other.org::dev")
	want := "warning: -m other.org::dev ignored: acme.com::kb::tasks:brief names its own memory (hrn:mem:acme.com:kb)\n"
	if errOut != want {
		t.Fatalf("stderr=%q want %q", errOut, want)
	}
}
