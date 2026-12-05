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
