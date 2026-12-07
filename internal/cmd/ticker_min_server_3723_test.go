package cmd

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3723 (QDY A, D-2026-12-07-R1; cor:api:220:01): `ticker subscribe` and
// `ticker unsubscribe` select SubscribeResult.exclusion, which a server older
// than 2026-12-03 (hadron-server#5899) lacks. There is no fallback document;
// such a server gets a clear refusal that says it is too old and names the
// minimum, exit 2 as before. Any other validation error keeps the generic
// skew line, and the --json error envelope keeps its keys.

func exclusionRefusal3723(field, typ string) string {
	return `{"errors":[{"message":"Cannot query field \"` + field + `\" on type \"` + typ + `\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
}

// run3723 answers every operation with response and returns stdout, stderr,
// the rendered exit code and the operations sent.
func (c selfEnd3613) run3723(t *testing.T, response string, extra ...string) (string, string, int, []string) {
	t.Helper()
	var ops []string
	srv, _ := captureGraphQLFunc(t, func(op string) string {
		ops = append(ops, op)
		return response
	})
	f, out := testFactory(t)
	r := NewRootCmd(f)
	r.SetArgs(append(append(append([]string{}, c.prefix...), extra...), "--server", srv.URL))
	code := 0
	if err := r.Execute(); err != nil {
		code = renderError(f, err)
	}
	return out.String(), f.IOStreams.ErrOut.(*strings.Builder).String(), code, ops
}

func TestTickerSubscribeOlderServerNamesMinimum3723(t *testing.T) {
	for _, c := range selfEndCases3613() {
		t.Run(c.name, func(t *testing.T) {
			_, stderr, code, ops := c.run3723(t, exclusionRefusal3723("exclusion", "SubscribeResult"))
			if code != exitcode.Usage {
				t.Fatalf("exit = %d, want %d (usage, unchanged); stderr:\n%s", code, exitcode.Usage, stderr)
			}
			if len(ops) != 1 {
				t.Fatalf("operations sent = %v, want exactly one (no fallback document)", ops)
			}
			for _, want := range []string{"too old", "2026-12-03", "hadron-server#5899", "ticker " + c.verb} {
				if !strings.Contains(stderr, want) {
					t.Errorf("refusal lacks %q:\n%s", want, stderr)
				}
			}
			if strings.Contains(stderr, "out of sync") {
				t.Errorf("an older server must not get the direction-neutral skew line:\n%s", stderr)
			}
		})
	}
}

func TestTickerSubscribeOtherValidationKeepsSkewLine3723(t *testing.T) {
	others := map[string]string{
		"other field":      exclusionRefusal3723("announcement", "SubscribeResult"),
		"other type":       exclusionRefusal3723("exclusion", "OtherResult"),
		"exclusion + more": `{"errors":[{"message":"Cannot query field \"exclusion\" on type \"SubscribeResult\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},{"message":"Unknown argument \"instruction\" on field \"Mutation.subscribeWorker\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`,
	}
	for _, c := range selfEndCases3613() {
		for name, resp := range others {
			t.Run(c.name+"/"+name, func(t *testing.T) {
				_, stderr, code, _ := c.run3723(t, resp)
				if code != exitcode.Usage || !strings.Contains(stderr, "out of sync") {
					t.Fatalf("exit %d, want the generic skew line (exit 2):\n%s", code, stderr)
				}
				if strings.Contains(stderr, "hadron-server#5899") {
					t.Fatalf("an unrelated validation error must not blame the server's age:\n%s", stderr)
				}
			})
		}
	}
}

// The --json error envelope carries the same keys as the generic skew line's;
// only the message differs.
func TestTickerSubscribeOlderServerJSONEnvelope3723(t *testing.T) {
	keys := func(t *testing.T, stdout string) ([]string, map[string]any) {
		t.Helper()
		var env map[string]map[string]any
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("not a JSON envelope: %v\n%s", err, stdout)
		}
		var ks []string
		for k := range env["error"] {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		return ks, env["error"]
	}
	for _, c := range selfEndCases3613() {
		t.Run(c.name, func(t *testing.T) {
			oldOut, _, _, _ := c.run3723(t, exclusionRefusal3723("exclusion", "SubscribeResult"), "--json")
			skewOut, _, _, _ := c.run3723(t, exclusionRefusal3723("announcement", "SubscribeResult"), "--json")
			oldKeys, oldErr := keys(t, oldOut)
			skewKeys, _ := keys(t, skewOut)
			if strings.Join(oldKeys, ",") != strings.Join(skewKeys, ",") {
				t.Fatalf("envelope keys %v, want the generic line's %v", oldKeys, skewKeys)
			}
			if oldErr["code"] != float64(exitcode.Usage) {
				t.Fatalf("code = %v, want %d", oldErr["code"], exitcode.Usage)
			}
			if msg, _ := oldErr["message"].(string); !strings.Contains(msg, "2026-12-03") {
				t.Fatalf("message %q lacks the minimum server", msg)
			}
		})
	}
}
