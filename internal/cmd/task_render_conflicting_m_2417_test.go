package cmd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// executeTaskRender runs `task render` against the render fixture and returns
// stdout, stderr and the requests the server saw.
//
// cli#2417 F1: a qualified reference names its own memory, so a -m naming a
// DIFFERENT memory is ignored; task render says so on stderr and changes
// nothing else (stdout, --json, exit code and the request stay as without -m).
func executeTaskRender(t *testing.T, asJSON bool, args ...string) (stdout, stderr string, requests []map[string]json.RawMessage) {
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
	return out.String(), f.IOStreams.ErrOut.(*strings.Builder).String(), captured.snapshot()
}

func TestTaskRenderConflictingMemoryWarns2417(t *testing.T) {
	ref := "hrn:node:acme.com:kb:tasks:brief"
	for _, asJSON := range []bool{false, true} {
		baseOut, baseErr, baseReqs := executeTaskRender(t, asJSON, ref)
		if baseErr != "" {
			t.Fatalf("no -m must be silent: %q", baseErr)
		}
		out, errOut, reqs := executeTaskRender(t, asJSON, ref, "-m", "other.org:dev")
		want := "warning: -m other.org:dev ignored: " + ref + " names its own memory (hrn:mem:acme.com:kb)\n"
		if errOut != want {
			t.Fatalf("json=%t stderr=%q want %q", asJSON, errOut, want)
		}
		if out != baseOut || len(reqs) != 1 || !reflect.DeepEqual(reqs, baseReqs) {
			t.Fatalf("json=%t stdout or request changed by -m: %q %v vs %q %v", asJSON, out, reqs, baseOut, baseReqs)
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
		{"node URN as -m", ref, "hrn:node:other.org:dev:task"},
		{"three-atom -m", ref, "hrn:memory:other.org:dev:extra"},
		{"four flat atoms without app-mem", ref, "acme.com:agent:other:slug"},
		{"trailing separator", ref, "other.org::dev::"},
		{"v1 memory URN with flat compound shape", ref, "hrn:memory:other.org:agent:app-mem:slug"},
		{"invalid atom in -m", ref, "other.org:bad!"},
		{"control character in -m", ref, "other.org:dev\x1b"},
		{"memory id as -m", ref, "01a24af8ec5c7fb593ec12cbfbb47e7f"},
		{"compound app memory, same", "hrn:node:acme.com::agent:app-mem:slug::task", "acme.com::agent:app-mem:slug"},
		{"nested legacy memory, same", "hrn:node:acme.com::alpha::beta::gamma::task", "acme.com::alpha::beta::gamma"},
		{"handle-owned memory, same", "hrn:node:@holger::notes::task", "@holger:notes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, errOut, _ := executeTaskRender(t, false, tc.ref, "-m", tc.m)
			if errOut != "" {
				t.Fatalf("expected silence, got %q", errOut)
			}
		})
	}
}

func TestTaskRenderWarnsForLegacyQualifiedRef2417(t *testing.T) {
	_, errOut, _ := executeTaskRender(t, false, "acme.com::kb::tasks:brief", "-m", "other.org::dev")
	want := "warning: -m other.org::dev ignored: acme.com::kb::tasks:brief names its own memory (hrn:mem:acme.com:kb)\n"
	if errOut != want {
		t.Fatalf("stderr=%q want %q", errOut, want)
	}
}

func TestTaskRenderWarnsForCompoundAndHandleMemories2417(t *testing.T) {
	for _, tc := range []struct{ ref, m, want string }{
		{"hrn:node:acme.com::agent:app-mem:slug::task", "other.org:dev", "acme.com::agent:app-mem:slug"},
		{"hrn:node:@holger::notes::task", "other.org:dev", "@holger::notes"},
		{"hrn:node:acme.com:kb:tasks:brief", "acme.com::alpha::beta::gamma", "hrn:mem:acme.com:kb"},
		{"hrn:node:acme.com::agent:app-mem:slug::task", "acme.com::agent:app-mem:other", "acme.com::agent:app-mem:slug"},
		{"hrn:node:acme.com:kb:tasks:brief", "acme.com::agent:app-mem:slug", "hrn:mem:acme.com:kb"},
		{"hrn:node:acme.com::alpha::beta::gamma::task", "other.org:dev", "acme.com::alpha:beta:gamma"},
	} {
		_, errOut, reqs := executeTaskRender(t, false, tc.ref, "-m", tc.m)
		want := "warning: -m " + tc.m + " ignored: " + tc.ref + " names its own memory (" + tc.want + ")\n"
		if errOut != want || len(reqs) != 1 {
			t.Fatalf("stderr=%q want %q (requests %d)", errOut, want, len(reqs))
		}
	}
}
