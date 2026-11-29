package cmd

// hadron-cli#3321 F8: the F14 `team host set` / `hosts` tests of hadron-cli#3288, moved out of
// team_host_cred_3288_test.go, which is about the credential store. Same fake server as #3239.

import (
	"encoding/json"
	"strings"
	"testing"
)

// F14: --instruction is the only path that carries the worker session; without it, set is the person's alone.
func TestHostSet3288InstructionCarriesTheSessionOnThatPathOnly(t *testing.T) {
	s := newSrv3239(t, func(op string, _ map[string]any) string {
		if op == "UpdateAgentTeamHostInstructed" {
			return default3239("UpdateAgentTeamHost")
		}
		return ""
	})
	writeTeamBinding(t)
	setTeamBindingServer(t, s.url)
	f, _ := testFactory(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", s.url, "team", "host", "set", "box1", "--app", "acme.com:eng", "--label", "B2",
		"--instruction", "task:hrn:task:acme.com:eng:t1", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("set --instruction: %v (calls %v)", err, s.ops())
	}
	if s.count("UpdateAgentTeamHostInstructed") != 1 || s.count("UpdateAgentTeamHost") != 0 {
		t.Fatalf("the instructed document is sent, once: %v", s.ops())
	}
	s.mu.Lock()
	for _, c := range s.calls {
		if c.op == "UpdateAgentTeamHostInstructed" && c.session == "" {
			t.Errorf("the instructed update carries the worker session")
		}
		if c.op != "UpdateAgentTeamHostInstructed" && c.session != "" {
			t.Errorf("%s carries the worker session %q; only the instructed update may", c.op, c.session)
		}
	}
	s.mu.Unlock()

	s = newSrv3239(t, nil)
	setTeamBindingServer(t, s.url)
	f, _ = testFactory(t)
	root = NewRootCmd(f)
	root.SetArgs([]string{"--server", s.url, "team", "host", "set", "box1", "--app", "acme.com:eng", "--label", "B2", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("set without --instruction: %v", err)
	}
	s.assertPersonOnly(t)
}

// F14: `team host hosts` with rows, in both renderings, and set's human output.
func TestHostHostsAndSet3288Rows(t *testing.T) {
	two := `{"data":{"agentTeamHosts":[` + hostRow3239 + `,{"id":"ath2","hostId":"box2","label":"Box two","pollIntervalSeconds":60,"deliveryEnabled":false,"createdAt":"2026-11-27T00:00:00Z","updatedAt":"2026-11-27T01:00:00Z"}]}}`
	s := newSrv3239(t, func(op string, _ map[string]any) string {
		if op == "AgentTeamHosts" {
			return two
		}
		return ""
	})
	r := exec3239(t, s, nil, "team", "host", "hosts", "--app", "acme.com:eng", "--json")
	var rows []map[string]any
	if r.err != nil || json.Unmarshal([]byte(r.out), &rows) != nil || len(rows) != 2 {
		t.Fatalf("hosts --json: %v\n%s", r.err, r.out)
	}
	if rows[1]["hostId"] != "box2" || rows[1]["pollIntervalSeconds"] != float64(60) || rows[1]["deliveryEnabled"] != false {
		t.Errorf("the second row is the platform's: %v", rows[1])
	}
	if rows[0]["pollIntervalSeconds"] != nil || rows[0]["deliveryEnabled"] != nil {
		t.Errorf("a default stays null: %v", rows[0])
	}
	r = exec3239(t, s, nil, "team", "host", "hosts", "--app", "acme.com:eng")
	for _, want := range []string{"box1", "box2", "Box two"} {
		if r.err != nil || !strings.Contains(r.out, want) {
			t.Errorf("hosts (text) names %q: %v\n%s", want, r.err, r.out)
		}
	}

	s = newSrv3239(t, nil)
	r = exec3239(t, s, nil, "team", "host", "set", "box1", "--app", "acme.com:eng", "--label", "Box")
	if r.err != nil || !strings.Contains(r.out, "box1") || !strings.Contains(r.out, "Box") {
		t.Errorf("set (text) shows the host it changed: %v\n%s", r.err, r.out)
	}
}
