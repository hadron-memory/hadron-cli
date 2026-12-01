package cmd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// cli#3540: `team roster`, `team events`, `team availability get` and `team availability set` take no
// positional, so a stray one is refused with #3522's leaf wording (exit 2, before any request) instead of
// being ignored and reading as the unfiltered answer.
var teamNoArgsLeaves3540 = []struct {
	path string
	argv []string
}{
	{"hadron team roster", []string{"team", "roster"}},
	{"hadron team events", []string{"team", "events"}},
	{"hadron team availability get", []string{"team", "availability", "get"}},
	{"hadron team availability set", []string{"team", "availability", "set", "--worker", "w1", "--state", "available"}},
}

func countingServer3540(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		http.Error(w, "unexpected request", http.StatusTeapot)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func TestTeamLeavesRefuseAStrayPositional3540(t *testing.T) {
	for _, tc := range teamNoArgsLeaves3540 {
		for _, jsonMode := range []bool{false, true} {
			srv, requests := countingServer3540(t)
			argv := append(append([]string{}, tc.argv...), "zzqx", "--app", "hrn:app:x.com:y", "--server", srv.URL)
			got, _ := refused3522(t, jsonMode, argv...)
			if want := unexpectedArgument3522(tc.path); got != want {
				t.Errorf("%s json=%v:\n got %q\nwant %q", tc.path, jsonMode, got, want)
			}
			if n := requests.Load(); n != 0 {
				t.Errorf("%s json=%v: sent %d request(s) before refusing", tc.path, jsonMode, n)
			}
		}
	}
}

// The stray value can be a pasted secret: it appears in neither stream, in either mode.
func TestTeamLeavesNeverEchoAStrayPositional3540(t *testing.T) {
	const secret = "hdr_user_SECRET123"
	for _, tc := range teamNoArgsLeaves3540 {
		for _, jsonMode := range []bool{false, true} {
			argv := append(append([]string{}, tc.argv...), secret, "--app", "hrn:app:x.com:y")
			_, seen := refused3522(t, jsonMode, argv...)
			if strings.Contains(strings.ToLower(seen), "secret123") {
				t.Errorf("%s json=%v: shows the value: %q", tc.path, jsonMode, seen)
			}
		}
	}
}
