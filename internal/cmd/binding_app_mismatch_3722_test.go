package cmd

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3722: a refusal raised before any request still says that nothing was sent. One raised
// after the TeamAppIdentity query says only that no mutation was sent. The worker-write wording
// of the second is pinned by TestAsWorkerAppRefusalParity1896; these cover the person-only
// wording, which is a separate message, and the pre-request side of both.
func TestBindingRefusalSaysWhatWasSent3722(t *testing.T) {
	personOnly := templateArgv3623(templateWrites3623()[0])
	workerWrite := []string{"agent", "compile", supportBotAgentRef2239, "--as-worker"}
	for _, command := range []struct {
		name string
		argv []string
	}{{"worker write", workerWrite}, {"person only", personOnly}} {
		t.Run(command.name+"/other App", func(t *testing.T) {
			responses := c1Responses()
			responses["TeamAppIdentity"] = lookupMissing2239
			r := runAsWorker1896(t, responses, nil, append(append([]string{}, command.argv...), "--app", otherApp2239)...)
			all := r.stdout + r.stderr
			if r.exit != exitcode.Usage || !strings.Contains(all, "cannot send through it; no mutation was sent.") || strings.Contains(all, "nothing was sent") {
				t.Fatalf("want exit 2 saying no mutation was sent: %+v", r)
			}
			if len(r.calls) != 1 || r.calls[0].Op != "TeamAppIdentity" {
				t.Fatalf("want the identity query alone: %+v", r.calls)
			}
		})
		t.Run(command.name+"/incomplete binding", func(t *testing.T) {
			writeTeamBinding(t) // no server recorded, so the binding is incomplete
			srv, calls := attnServerHook(t, c1Responses(), nil)
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append([]string{"--server", srv.URL}, command.argv...))
			err := root.Execute()
			if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "the binding is incomplete") || !strings.Contains(err.Error(), "cannot send through it; nothing was sent.") {
				t.Fatalf("want exit 2 saying nothing was sent: %v", err)
			}
			if len(*calls) != 0 {
				t.Fatalf("want no request at all: %+v", *calls)
			}
		})
	}
}
