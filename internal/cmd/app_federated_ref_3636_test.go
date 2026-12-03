package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3636 (cor:urn:010:02): `hadron app get` pre-checks its App ref
// (cmdutil.CanonicalAppRef), so a federated App ref is refused before any
// request: exit 2 with cli#3615's text, and the fake server sees nothing.
func TestAppGetFederatedRefSendsNothing3636(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		args := []string{"app", "get", "hrn:app:zeta.org:blue-app@far.example"}
		if asJSON {
			args = append(args, "--json")
		}
		t.Run(strings.Join(args[2:], " "), func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				http.Error(w, "no request was expected", http.StatusTeapot)
			}))
			t.Cleanup(srv.Close)
			f, out := testFactory(t)
			var errOut strings.Builder
			f.IOStreams.ErrOut = &errOut
			root := NewRootCmd(f)
			root.SetArgs(append(args, "--server", srv.URL))
			code := 0
			if err := root.Execute(); err != nil {
				code = renderError(f, err)
			}
			stdout, stderr := out.String(), errOut.String()
			if n := requests.Load(); n != 0 {
				t.Fatalf("the fake server recorded %d request(s), want 0", n)
			}
			if code != exitcode.Usage {
				t.Fatalf("exit %d, want %d; stdout %q stderr %q", code, exitcode.Usage, stdout, stderr)
			}
			if !strings.Contains(stdout+stderr, api.FederatedRefsNotSupported) {
				t.Fatalf("cli#3615's text is missing:\nstdout: %s\nstderr: %s", stdout, stderr)
			}
			if strings.Contains(stdout+stderr, "far.example") {
				t.Fatalf("the ref is echoed (cli#2876):\nstdout: %s\nstderr: %s", stdout, stderr)
			}
			if !asJSON {
				return
			}
			var doc struct {
				Error struct {
					Code int `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stdout), &doc); err != nil || doc.Error.Code != exitcode.Usage {
				t.Fatalf("--json must be an error document with exit 2 (err %v): %s", err, stdout)
			}
		})
	}
}
