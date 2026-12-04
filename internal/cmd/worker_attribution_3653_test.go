package cmd

// hadron-cli#3653: `node get` shows the worker behind the create and the last
// edit, and `question ask` carries the bound worker session (so askedBy names the
// worker); answer and retract stay without it.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	workerJerry3653 = `{"name":"Jerry","urn":"hrn:worker:acme.com:team:jerry"}`
	workerAnna3653  = `{"name":"Anna","urn":"hrn:worker:acme.com:team:anna"}`
)

func nodeWithWorkers3653(created, updated string) string {
	return strings.Replace(node1513("null"), `"createdByUser":null,`,
		`"createdByUser":null,"createdByWorker":`+created+`,"updatedByWorker":`+updated+`,`, 1)
}

func batchNodeWithWorkers3653(created, updated string) string {
	return strings.Replace(batchNode1513("null"), `"createdByUser":null,`,
		`"createdByUser":null,"createdByWorker":`+created+`,"updatedByWorker":`+updated+`,`, 1)
}

func TestNodeGetShowsTheWritingWorkerJSON3653(t *testing.T) {
	for _, tc := range []struct{ name, created, updated, wantC, wantU string }{
		{"both", workerJerry3653, workerAnna3653, workerJerry3653, workerAnna3653},
		{"null", "null", "null", "null", "null"},
		{"created only", workerJerry3653, "null", workerJerry3653, "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := run1513(t, nodeGetStubs(nodeWithWorkers3653(tc.created, tc.updated)), "node", "get", testNodeURN, "--json")
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal([]byte(out), &m); err != nil {
				t.Fatal(err)
			}
			for k, want := range map[string]string{"createdByWorker": tc.wantC, "updatedByWorker": tc.wantU} {
				got, ok := m[k]
				if !ok {
					t.Fatalf("single: %s key must always be present", k)
				}
				if cmp(got) != want {
					t.Errorf("single %s = %s, want %s", k, got, want)
				}
			}
			// single and batch cannot disagree.
			bout, _, err := run1513(t, map[string]string{
				"NodeBatch": nodeBatchResult([]string{batchNodeWithWorkers3653(tc.created, tc.updated)}, ""),
			}, "node", "get", "alpha", "beta", "-m", "acme.com::kb", "--json")
			if err != nil {
				t.Fatal(err)
			}
			var env struct {
				Nodes []map[string]json.RawMessage `json:"nodes"`
			}
			if err := json.Unmarshal([]byte(bout), &env); err != nil || len(env.Nodes) == 0 {
				t.Fatalf("batch: %v\n%s", err, bout)
			}
			for _, k := range []string{"createdByWorker", "updatedByWorker"} {
				if cmp(env.Nodes[0][k]) != cmp(m[k]) {
					t.Errorf("single/batch parity %s: single %s, batch %s", k, m[k], env.Nodes[0][k])
				}
			}
		})
	}
}

func TestNodeGetShowsTheWritingWorkerText3653(t *testing.T) {
	out, _, err := run1513(t, nodeGetStubs(nodeWithWorkers3653(workerJerry3653, workerAnna3653)), "node", "get", testNodeURN)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"  created by worker: Jerry (hrn:worker:acme.com:team:jerry)\n",
		"  updated by worker: Anna (hrn:worker:acme.com:team:anna)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	out, _, err = run1513(t, nodeGetStubs(nodeWithWorkers3653("null", "null")), "node", "get", testNodeURN)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "by worker") {
		t.Errorf("no worker behind the write prints no line:\n%s", out)
	}
}

func TestNodeGetWorkerNameIsTerminalSafe3653(t *testing.T) {
	hostile := `{"name":"Je\u001b[31mrry\nforged: line","urn":null}`
	out, _, err := run1513(t, nodeGetStubs(nodeWithWorkers3653(hostile, "null")), "node", "get", testNodeURN)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "\x1b") || strings.Contains(out, "\nforged: line") {
		t.Errorf("worker name reached the terminal unsanitised: %q", out)
	}
}

// The ask carries the bound session; answer and retract do not (cor:dmo:140).
func TestQuestionWriteSessionCarriage3653(t *testing.T) {
	textFile := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(textFile, []byte("free text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	askFile := filepath.Join(t.TempDir(), "ask.json")
	if err := os.WriteFile(askFile, []byte(`{"title":"Pick a database"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		op   string
		args []string
		want string
	}{
		{"AskQuestion", []string{"question", "ask", "l1", "--input-file", askFile}, "s-new"},
		{"AnswerQuestion", []string{"question", "answer", "QA", "--expected-revision", "3", "--text-file", textFile}, ""},
		{"RetractQuestionAnswer", []string{"question", "retract", "QA", "--expected-revision", "3"}, ""},
	}
	for _, mode := range []string{"bound", "unbound"} {
		for _, tc := range cases {
			t.Run(mode+"/"+tc.op, func(t *testing.T) {
				if mode == "bound" {
					writeTeamBinding(t)
				} else {
					teamGitDir(t)
				}
				r := map[string]string{
					"AskQuestion":           `{"data":{"askQuestion":` + questionJSON + `}}`,
					"AnswerQuestion":        `{"data":{"answerQuestion":` + questionAnsweredJSON + `}}`,
					"RetractQuestionAnswer": `{"data":{"retractQuestionAnswer":` + questionJSON + `}}`,
					"TeamAppIdentity":       teamAppIdentityJSON,
				}
				srv, calls := attnServer(t, r)
				if mode == "bound" {
					setTeamBindingServer(t, srv.URL)
				}
				f, _ := testFactory(t)
				root := NewRootCmd(f)
				root.SetArgs(append(tc.args, "--server", srv.URL, "--json"))
				// Only the wire is asserted: the canned answer/retract replies do not
				// satisfy those commands' read-back, which is not what this pins.
				if err := root.Execute(); err != nil && tc.op == "AskQuestion" {
					t.Fatal(err)
				}
				want := tc.want
				if mode == "unbound" {
					want = ""
				}
				seen := false
				for _, c := range *calls {
					if c.Op == tc.op {
						seen = true
						if c.Session != want {
							t.Errorf("%s session=%q want=%q", tc.op, c.Session, want)
						}
					} else if c.Session != "" {
						t.Errorf("lookup attributed %+v", c)
					}
				}
				if !seen {
					t.Fatalf("no %s request", tc.op)
				}
			})
		}
	}
}
