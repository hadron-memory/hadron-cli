package cmd

import (
	"os"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3352: hadron-server's formatGraphQLError (#2087/#2091) rewrites every
// execution-time variable-coercion failure to a fixed message, with BAD_USER_INPUT
// and no path, and names no field. A compat path that looks for an input field's
// NAME in the error never fires against it. These fixtures answer with that real
// concealed envelope, not graphql-js's raw text.
const concealedCoercion3352 = `{"errors":[{"message":"Invalid GraphQL variable input.","extensions":{"code":"BAD_USER_INPUT"}}],"data":null}`

// A resume whose ResumeSessionInput carries expectedWorkerRef, against a server that
// cannot take it (older than 0.48.0, or one that renamed it), must end in a
// version-skew refusal that names no field it cannot see.
func TestResumeConcealedCoercionIsAVersionSkewRefusal3352(t *testing.T) {
	dir := teamGitDir(t)
	t.Setenv("HADRON_LAUNCH_GRANT", "")
	path := writeBinding(t, dir)
	stubs := map[string]string{
		"GetBoundSessionLiveness": `{"data":{"session":{"id":"s-new","startedAt":"2026-08-11T10:00:00Z","endedAt":null,"isLive":false}}}`,
		"ResumeTeamSession":       concealedCoercion3352,
	}
	resumes := 0
	gql, captured := captureGraphQLFunc(t, func(op string) string {
		if op == "ResumeTeamSession" {
			resumes++
		}
		return stubs[op]
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "start", "--server", gql.URL})
	err := root.Execute()
	if err == nil || exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("err = %v (exit %d), want a usage-class version-skew refusal", err, exitCodeFor(err))
	}
	for _, w := range []string{"hadron ", "older or newer", "upgrade", "--as", "No claim was consumed", "not retried"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the refusal must say %q: %v", w, err)
		}
	}
	if strings.Contains(err.Error(), "expectedWorkerRef") {
		t.Errorf("the refusal must not name a field the server never named: %v", err)
	}
	if resumes != 1 {
		t.Errorf("ResumeTeamSession was sent %d times, want once (never retried without the check)", resumes)
	}
	if _, called := captured["StartTeamSession"]; called {
		t.Error("a refused resume must not start anything")
	}
	if data, _ := os.ReadFile(path); string(data) != bindingFixture {
		t.Errorf("binding must stay unchanged: %s", data)
	}
}

// With no expected worker on the wire (a worktree with no earlier binding) the
// concealed answer says nothing about version skew: it stays the plain error.
func TestResumeConcealedCoercionWithoutAnExpectedWorkerIsNotSkew3352(t *testing.T) {
	teamGitDir(t)
	t.Setenv("HADRON_LAUNCH_GRANT", "")
	gql, _ := captureGraphQL(t, map[string]string{"ResumeTeamSession": concealedCoercion3352})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "start", "--server", gql.URL})
	err := root.Execute()
	if err != nil && strings.Contains(err.Error(), "older or newer") {
		t.Errorf("a resume with no expected worker must not be called version skew: %v", err)
	}
}

// host assign --effort / --account-profile against a server that cannot take them:
// the real answer is the concealed one, so the S1b refusal must fire on it, and
// the write is never made without the profile.
func TestHostAssignConcealedCoercionWithAProfileFlagRefuses3352(t *testing.T) {
	for _, extra := range [][]string{{"--effort", "high"}, {"--account-profile", "team-a"}, {"--effort", "high", "--instruction", "task:hrn:task:acme.com:eng:7"}} {
		r := oldServerResponses2157()
		r["TeamHostAssignWithProfile"] = concealedCoercion3352
		r["TeamHostAssignWithProfileInstructed"] = concealedCoercion3352
		calls, _, err := runTeamTask(t, r, assignProfileArgs2157(extra...)...)
		if err == nil || exitCodeFor(err) != exitcode.Usage {
			t.Fatalf("%v: err = %v, want a usage refusal", extra, err)
		}
		for _, w := range []string{"S1b", "hadron-server#4230", "Nothing was written", "older or newer"} {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%v: the refusal must say %q: %v", extra, w, err)
			}
		}
		noCall2080(t, calls, "TeamHostAssign", "TeamHostAssignInstructed")
	}
}

// Without a profile flag the S1a document is used and the profile cannot be the
// cause: a concealed answer there is the plain error, never the S1b refusal.
func TestHostAssignConcealedCoercionWithoutAProfileFlagIsNotSkew3352(t *testing.T) {
	r := oldServerResponses2157()
	r["TeamHostAssign"] = concealedCoercion3352
	_, _, err := runTeamTask(t, r, assignProfileArgs2157("--model", "gpt-5")...)
	if err == nil {
		t.Fatal("want the server's refusal")
	}
	if strings.Contains(err.Error(), "S1b") {
		t.Errorf("no profile flag was given, so the profile is not the cause: %v", err)
	}
}
