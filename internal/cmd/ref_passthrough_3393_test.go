package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3393 item 3 (cor:api:140:00, cor:api:140:01; hadron-server#5280): a reference argument
// accepts a primary key or a fully-qualified URN, and the CLI makes no check of its own on the
// shape of an id. #3391 renamed the arguments but no command test passed a URN through them, so a
// client-side id-shape check would have gone unnoticed. One case per renamed argument sends a URN
// (or hrn:user:<handle>) and asserts it reaches the wire verbatim.

const (
	ref3393User   = "hrn:user:ann"
	ref3393Worker = "hrn:worker:acme.com:ops:joshua"
	ref3393App    = "hrn:app:acme.com:ops"
	ref3393Edge   = "hrn:edge:acme.com:kb:01a1cae02ac9797eadf8f0a55273da70"
	ref3393Config = "hrn:aiconf:acme.com:app:support-bot"
)

// refRun3393 runs args against a fake server answering each operation with responses[op] and
// returns the variables of every captured operation, stdout, stderr and the exit code.
func refRun3393(t *testing.T, responses map[string]string, args ...string) (map[string]map[string]any, string, string, int) {
	t.Helper()
	gql, captured := captureGraphQL(t, responses)
	f, out := testFactory(t)
	var errOut strings.Builder
	f.IOStreams.ErrOut = &errOut
	root := NewRootCmd(f)
	root.SetArgs(append(args, "--server", gql.URL))
	code := 0
	if err := root.Execute(); err != nil {
		code = renderError(f, err)
	}
	vars := map[string]map[string]any{}
	for op, raw := range captured {
		v := map[string]any{}
		_ = json.Unmarshal(raw, &v)
		vars[op] = v
	}
	return vars, out.String(), errOut.String(), code
}

// A URN reaches each renamed argument unchanged, and the command succeeds on the server's answer.
func TestRenamedRefArgumentsPassAURNThrough3393(t *testing.T) {
	const questions = `{"data":{"questions":{"total":0,"items":[]}}}`
	for _, tc := range []struct {
		name      string
		responses map[string]string
		args      []string
		op        string
		variable  string
		want      string
	}{
		{"question list --assignee", map[string]string{"Questions": questions},
			[]string{"question", "list", "--log", "l1", "--assignee", ref3393User}, "Questions", "assigneeRef", ref3393User},
		{"question list --asked-by-worker", map[string]string{"Questions": questions},
			[]string{"question", "list", "--log", "l1", "--asked-by-worker", ref3393Worker}, "Questions", "askedByWorkerRef", ref3393Worker},
		{"question list --asked-by-app", map[string]string{"Questions": questions},
			[]string{"question", "list", "--log", "l1", "--asked-by-app", ref3393App}, "Questions", "askedByAppRef", ref3393App},
		// The ai-config documents keep the variable $id; the ARGUMENT it feeds is `ref`.
		{"ai-config update", map[string]string{"UpdateAiServiceConfig": `{"data":{"updateAiServiceConfig":` + aiCfgJSON + `}}`},
			[]string{"ai-config", "update", ref3393Config, "--model", "claude-opus-4-8"}, "UpdateAiServiceConfig", "id", ref3393Config},
		{"ai-config rm", map[string]string{"DeleteAiServiceConfig": `{"data":{"deleteAiServiceConfig":true}}`},
			[]string{"ai-config", "rm", ref3393Config, "--yes"}, "DeleteAiServiceConfig", "id", ref3393Config},
		{"ai-config test", map[string]string{"TestAiServiceConfig": `{"data":{"testAiServiceConfig":` + aiTest1347 + `}}`},
			[]string{"ai-config", "test", ref3393Config}, "TestAiServiceConfig", "id", ref3393Config},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vars, _, stderr, code := refRun3393(t, tc.responses, tc.args...)
			if code != 0 {
				t.Fatalf("exit %d, want 0; stderr: %s", code, stderr)
			}
			if len(vars) != 1 {
				t.Fatalf("want exactly the %s request, got %v", tc.op, vars)
			}
			if got := vars[tc.op][tc.variable]; got != tc.want {
				t.Fatalf("%s = %#v, want the URN %q verbatim (all variables: %v)", tc.variable, got, tc.want, vars[tc.op])
			}
		})
	}
}

// `node recovery graph --edge` takes ids and URNs alike, mixed, in the order given.
func TestRecoveryGraphEdgeFlagPassesURNsThrough3393(t *testing.T) {
	srv, calls := recoveryServer(t, func(c recCall) string { return c1238Empty })
	if _, stderr, code, err := recRun(t, srv, "node", "recovery", "graph", "-m", recMemory, "--json",
		"--edge", ref3393Edge, "--edge", "01a1cae02ac9797eadf8f0a55273da70"); err != nil {
		t.Fatalf("exit %d: %v\n%s", code, err, stderr)
	}
	got := recOnly(t, calls(), "RecoveryEdges")[0].vars["edgeRefs"]
	want := []any{ref3393Edge, "01a1cae02ac9797eadf8f0a55273da70"}
	if g, _ := json.Marshal(got); string(g) != mustJSON3393(t, want) {
		t.Fatalf("edgeRefs = %v, want %v", got, want)
	}
}

func mustJSON3393(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// `app chatbot-ai-config set` resolves the value among the App's own choices first. That match is
// the one place a URN could be refused locally: a URN naming an own choice (which the list carries
// by id) must be sent as given, not rejected for failing to equal an id.
func TestChatbotConfigSetPassesAURNThroughTheOwnChoicesMatch3393(t *testing.T) {
	resp := map[string]string{
		"ChatAiConfigChoices":   cb1913Choices(cb1913Choice, cb1913Other, cb1913Dflt),
		"SetAppChatbotAiConfig": cb1913Set(cb1913Pin),
	}
	_, captured, count, err := cb1913Run(t, resp, "app", "chatbot-ai-config", "set", cb1913App, ref3393Config)
	if err != nil {
		t.Fatalf("a URN naming an own choice must be accepted: %v", err)
	}
	if got := string(mgVars(t, captured["SetAppChatbotAiConfig"])["configRef"]); got != `"`+ref3393Config+`"` {
		t.Fatalf("configRef = %s, want the URN verbatim", got)
	}
	if count("SetAppChatbotAiConfig") != 1 {
		t.Fatalf("exactly one mutation, got %d", count("SetAppChatbotAiConfig"))
	}
}

// A refused reference is the server's refusal, passed through as it came: the typed
// URN_NOT_QUALIFIED is a usage error (exit 2), and neither the CLI's own error text nor its --json
// envelope carries the value back (cor:api:140:01 "Typed errors": a pasted token must not return
// into a terminal or a CI log). The value is distinctive so an echo cannot hide in other text.
func TestRefusedRefArgumentIsNotEchoedByTheCLI3393(t *testing.T) {
	const secret = "hrn:user:tok-s3cr3t-not-a-ref"
	refused := func(op string) map[string]string {
		return map[string]string{op: `{"errors":[{"message":"refused","extensions":{"code":"URN_NOT_QUALIFIED"}}]}`}
	}
	for _, tc := range []struct {
		name      string
		responses map[string]string
		args      []string
	}{
		{"question list --assignee", refused("Questions"), []string{"question", "list", "--log", "l1", "--assignee", secret}},
		{"question list --asked-by-worker", refused("Questions"), []string{"question", "list", "--log", "l1", "--asked-by-worker", secret}},
		{"question list --asked-by-app", refused("Questions"), []string{"question", "list", "--log", "l1", "--asked-by-app", secret}},
		{"ai-config update", refused("UpdateAiServiceConfig"), []string{"ai-config", "update", secret, "--model", "m"}},
		{"ai-config rm", refused("DeleteAiServiceConfig"), []string{"ai-config", "rm", secret, "--yes"}},
		{"ai-config test", refused("TestAiServiceConfig"), []string{"ai-config", "test", secret}},
		{"chatbot-ai-config set", map[string]string{
			"ChatAiConfigChoices":   cb1913Choices(cb1913Choice, cb1913Dflt),
			"SetAppChatbotAiConfig": `{"errors":[{"message":"refused","extensions":{"code":"URN_NOT_QUALIFIED"}}]}`,
		}, []string{"app", "chatbot-ai-config", "set", cb1913App, secret}},
	} {
		for _, asJSON := range []bool{false, true} {
			name := tc.name
			args := append([]string{}, tc.args...)
			if asJSON {
				name += " --json"
				args = append(args, "--json")
			}
			t.Run(name, func(t *testing.T) {
				_, stdout, stderr, code := refRun3393(t, tc.responses, args...)
				if code != exitcode.Usage {
					t.Fatalf("exit %d, want %d (the typed URN_NOT_QUALIFIED); stdout %q stderr %q", code, exitcode.Usage, stdout, stderr)
				}
				if strings.Contains(stdout, secret) || strings.Contains(stderr, secret) {
					t.Fatalf("the refused value was echoed back:\nstdout: %s\nstderr: %s", stdout, stderr)
				}
				if !strings.Contains(stdout+stderr, "refused") {
					t.Fatalf("the server's refusal must be passed through as it came:\nstdout: %s\nstderr: %s", stdout, stderr)
				}
			})
		}
	}
}

// cli#3393 item 2: --edge takes refs (an id or a URN), and its refusals say so.
func TestRecoveryGraphEdgeRefusalsNameRefs3393(t *testing.T) {
	srv, calls := recoveryServer(t, func(c recCall) string { return c1238Empty })
	base := []string{"node", "recovery", "graph", "-m", recMemory, "--json"}
	var many []string
	for i := 0; i < 201; i++ {
		many = append(many, "--edge", "e"+strings.Repeat("x", i%3))
	}
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"too many": {append(append([]string{}, base...), many...), "--edge takes at most 200 edge refs, got 201"},
		"blank":    {append(append([]string{}, base...), "--edge", " "), "--edge needs an edge ref (an id or a URN)"},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code, _ := recRun(t, srv, tc.args...)
			// With --json the refusal is the envelope on stdout.
			if code != exitcode.Usage || !strings.Contains(stdout+stderr, tc.want) {
				t.Fatalf("exit %d, stdout %q stderr %q, want usage saying %q", code, stdout, stderr, tc.want)
			}
		})
	}
	if n := len(calls()); n != 0 {
		t.Fatalf("a refused call sent %d requests", n)
	}
}
