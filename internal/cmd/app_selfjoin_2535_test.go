package cmd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestAppSelfJoin2535(t *testing.T) {
	for _, tc := range []struct{ state, role, text string }{
		{"OPEN", `"member"`, "open (role: member)"},
		{"CLOSED", "null", "closed"},
		{"MEMBER", "null", "member"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			resp := map[string]string{"GetAppMetadata": cb1913Meta, "GetAppChatbotAiConfig": cb1913Pinned(""), "GetAppSelfJoin": fmt.Sprintf(`{"data":{"app":{"selfJoin":{"state":%q,"role":%s}}}}`, tc.state, tc.role)}
			for _, args := range [][]string{{"app", "get", cb1913App}, {"app", "join", cb1913App, "--check"}} {
				out, _, count, err := cb1913Run(t, resp, args...)
				if err != nil || !strings.Contains(strings.ToLower(out), tc.text) {
					t.Fatalf("%v: out=%q err=%v", args, out, err)
				}
				if count("JoinApp") != 0 {
					t.Fatal("--check/get must not send a join")
				}
				jout, _, _, err := cb1913Run(t, resp, append(args, "--json")...)
				if err != nil {
					t.Fatal(err)
				}
				var result map[string]any
				if err := json.Unmarshal([]byte(jout), &result); err != nil {
					t.Fatal(err)
				}
				got, ok := result["selfJoin"].(map[string]any)
				if !ok || got["state"] != tc.state {
					t.Fatalf("selfJoin=%v", result["selfJoin"])
				}
				if tc.state == "OPEN" && got["role"] != "member" {
					t.Fatalf("role=%v", got["role"])
				}
				if _, present := got["role"]; tc.state != "OPEN" && present {
					t.Fatalf("role must be omitted: %v", got)
				}
			}
		})
	}
}

func TestAppSelfJoinUnknownAndInvisible2535(t *testing.T) {
	for _, answer := range []string{`{"data":{"app":{"selfJoin":null}}}`, `{"errors":[{"message":"Cannot query field \"selfJoin\" on type \"App\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`} {
		resp := map[string]string{"GetAppMetadata": cb1913Meta, "GetAppChatbotAiConfig": cb1913Pinned(""), "GetAppSelfJoin": answer}
		for _, args := range [][]string{{"app", "get", cb1913App}, {"app", "join", cb1913App, "--check"}} {
			out, _, _, err := cb1913Run(t, resp, args...)
			if err != nil || !strings.Contains(out, "self-join: unknown") {
				t.Fatalf("%v: out=%q err=%v", args, out, err)
			}
		}
		for _, args := range [][]string{{"app", "get", cb1913App, "--json"}, {"app", "join", cb1913App, "--check", "--json"}} {
			out, _, count, err := cb1913Run(t, resp, args...)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			if v, ok := got["selfJoin"]; !ok || v != nil {
				t.Fatalf("unknown = %v", got)
			}
			if count("JoinApp") != 0 {
				t.Fatal("sent mutation")
			}
		}
	}
	resp := map[string]string{"GetAppMetadata": `{"data":{"app":null}}`, "GetAppSelfJoin": `{"data":{"app":null}}`}
	for _, args := range [][]string{{"app", "get", cb1913App}, {"app", "join", cb1913App, "--check"}} {
		_, _, count, err := cb1913Run(t, resp, args...)
		if err == nil || exitCodeFor(err) != 4 || count("JoinApp") != 0 {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestAppSelfJoinErrorAndOldInvisible2535(t *testing.T) {
	old := `{"errors":[{"message":"Cannot query field \"selfJoin\" on type \"App\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	resp := map[string]string{"GetAppMetadata": `{"data":{"app":null}}`, "GetAppSelfJoin": old}
	_, _, count, err := cb1913Run(t, resp, "app", "join", cb1913App, "--check")
	if err == nil || exitCodeFor(err) != 4 || count("JoinApp") != 0 {
		t.Fatalf("old server invisible app: %v", err)
	}
	resp["GetAppSelfJoin"] = `{"errors":[{"message":"backend failed","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`
	resp["GetAppMetadata"] = cb1913Meta
	for _, args := range [][]string{{"app", "get", cb1913App}, {"app", "join", cb1913App, "--check"}} {
		_, _, count, err := cb1913Run(t, resp, args...)
		if err == nil || count("JoinApp") != 0 {
			t.Fatalf("must surface server error: %v", err)
		}
	}
}

// #3684 (Jill F3): an empty ref is refused locally, like `app get ""`, with no
// request sent.
func TestAppJoinCheckRefusesEmptyRef3684(t *testing.T) {
	resp := map[string]string{"GetAppSelfJoin": `{"data":{"app":{"selfJoin":{"state":"OPEN","role":"member"}}}}`}
	for _, args := range [][]string{{"app", "join", "", "--check"}, {"app", "join", "--check", ""}} {
		_, captured, count, err := cb1913Run(t, resp, args...)
		if err == nil || exitCodeFor(err) != 2 {
			t.Fatalf("%v: want usage exit 2, got %v", args, err)
		}
		if count("GetAppSelfJoin") != 0 || count("JoinApp") != 0 || len(captured) != 0 {
			t.Fatalf("%v: a request was sent: %v", args, captured)
		}
	}
}

// #3684 (Bronwyn F3): --check sends the canonical App ref, and the state
// lines are exact.
func TestAppJoinCheckSendsAppRefAndExactLines3684(t *testing.T) {
	for _, tc := range []struct{ state, role, want string }{
		{"OPEN", `"member"`, "self-join: open (role: member)\n"},
		{"CLOSED", "null", "self-join: closed\n"},
		{"MEMBER", "null", "self-join: member\n"},
	} {
		resp := map[string]string{"GetAppSelfJoin": fmt.Sprintf(`{"data":{"app":{"selfJoin":{"state":%q,"role":%s}}}}`, tc.state, tc.role)}
		out, captured, _, err := cb1913Run(t, resp, "app", "join", "acme.com:support", "--check")
		if err != nil {
			t.Fatal(err)
		}
		if out != tc.want {
			t.Fatalf("out = %q, want %q", out, tc.want)
		}
		var vars map[string]string
		if err := json.Unmarshal(captured["GetAppSelfJoin"], &vars); err != nil {
			t.Fatal(err)
		}
		if got := vars["ref"]; got != cb1913App {
			t.Fatalf("ref sent = %q (vars %s), want %q", got, captured["GetAppSelfJoin"], cb1913App)
		}
	}
}

// #3684 (Bronwyn F4): a plain join never reads the self-join status.
func TestAppJoinWithoutCheckNeverReadsSelfJoin3684(t *testing.T) {
	resp := map[string]string{
		"JoinApp":        `{"data":{"joinApp":{"appMember":{"appId":"app1","role":"member","createdAt":"2026-12-05T00:00:00Z","isOrgExternal":false,"user":{"id":"u1","handle":"me","urn":"hrn:user:acme.com:me"},"app":{"urn":"hrn:app:acme.com:support","name":"Support"}}}}}`,
		"GetAppSelfJoin": `{"data":{"app":{"selfJoin":{"state":"OPEN","role":"member"}}}}`,
	}
	_, _, count, err := cb1913Run(t, resp, "app", "join", cb1913App)
	if err != nil {
		t.Fatal(err)
	}
	if count("JoinApp") != 1 || count("GetAppSelfJoin") != 0 {
		t.Fatalf("JoinApp=%d GetAppSelfJoin=%d", count("JoinApp"), count("GetAppSelfJoin"))
	}
}

// #3691: the empty-ref refusal names every accepted spelling, a plain join of
// an empty ref is refused locally (usage, exit 2, no request), and the Long
// help wraps like its neighbours.
func TestAppJoinEmptyRefMessageNamesOrgSlug3691(t *testing.T) {
	_, _, _, err := cb1913Run(t, map[string]string{}, "app", "join", "", "--check")
	if err == nil || !strings.Contains(err.Error(), "org:slug") {
		t.Fatalf("message must name org:slug, got %v", err)
	}
}

func TestAppJoinPlainRefusesEmptyRef3691(t *testing.T) {
	resp := map[string]string{"JoinApp": `{"data":{"joinApp":{"appMember":{"appId":"app1","role":"member","createdAt":"2026-12-05T00:00:00Z","isOrgExternal":false,"user":{"id":"u1","handle":"me","urn":"hrn:user:acme.com:me"}}}}}`}
	_, captured, count, err := cb1913Run(t, resp, "app", "join", "")
	if err == nil || exitCodeFor(err) != 2 {
		t.Fatalf("want usage exit 2, got %v", err)
	}
	if count("JoinApp") != 0 || len(captured) != 0 {
		t.Fatalf("a request was sent: %v", captured)
	}
}

func TestAppJoinHelpWrapsUninstalledLine3691(t *testing.T) {
	out, err := mgRun(t, "http://127.0.0.1:1", "app", "join", "--help")
	if err != nil {
		t.Fatal(err)
	}
	long, _, _ := strings.Cut(out, "\nUsage:")
	for _, line := range strings.Split(long, "\n") {
		if len(line) > 90 {
			t.Errorf("help line is %d wide, want it wrapped like its neighbours: %q", len(line), line)
		}
	}
}
