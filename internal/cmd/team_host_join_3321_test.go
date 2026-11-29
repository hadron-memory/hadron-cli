package cmd

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3321 F10: join refuses plain http to a server that is not this machine BEFORE any request, so no key is
// minted and none travels in clear. testFactory's client fails the test on any request to a non-loopback host, which
// pins "no request" as well as the call counts.
func TestHostJoin3321RefusesPlainHTTPOffThisMachine(t *testing.T) {
	for _, server := range []string{"http://203.0.113.5:8080", "http://hadron.example.com", "ftp://hadron.example.com"} {
		t.Run(server, func(t *testing.T) {
			s := newSrv3239(t, nil)
			r := exec3239(t, s, nil, "--server", server, "team", "host", "join", "--app", "acme.com:eng")
			if r.code != exitcode.Usage {
				t.Fatalf("exit %d (%v), want %d", r.code, r.err, exitcode.Usage)
			}
			if !strings.Contains(r.err.Error(), "no join request was sent") {
				t.Errorf("the refusal says nothing was sent: %v", r.err)
			}
			if n := len(s.ops()); n != 0 {
				t.Errorf("nothing reaches the fake server: %v", s.ops())
			}
			if len(readStore3239(t)) != 0 {
				t.Errorf("nothing is stored")
			}
		})
	}
}

// Plain http to loopback is the one allowed plaintext join (the fake server every other test uses).
func TestHostJoin3321AllowsLoopbackHTTP(t *testing.T) {
	s := newSrv3239(t, nil)
	r := exec3239(t, s, nil, "team", "host", "join", "--app", "acme.com:eng", "--host-id", "box1")
	if r.err != nil || s.count("JoinAgentTeamHost") != 1 {
		t.Fatalf("a loopback join runs: %v, %v", r.err, s.ops())
	}
}
