package cmd

// hadron-cli#3664: `team task list --team` with a status selection reads the
// App's tasks with the server's status filter, then reads only the ancestors
// it has not already read (one agentTask(ref:) each), instead of paging the
// App's whole finished/cancelled history to build the descendant join. Rows,
// order and fields stay identical to the full read.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// openOnlyApp3664 serves the roster, no alarms, a status-honouring task list
// and the single-task ancestor read over a fixed task set.
type openOnlyApp3664 struct {
	tasks []task1044
	mu    sync.Mutex
	calls []attnCall
}

func (a *openOnlyApp3664) byID(id string) (task1044, bool) {
	for _, t := range a.tasks {
		if t.id == id {
			return t, true
		}
	}
	return task1044{}, false
}

func (a *openOnlyApp3664) count(op string, keep func(attnCall) bool) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, c := range a.calls {
		if c.Op == op && (keep == nil || keep(c)) {
			n++
		}
	}
	return n
}

func (a *openOnlyApp3664) run(t *testing.T, argv ...string) (string, error) {
	t.Helper()
	writeTeamBinding(t)
	base := rosterResponses993(roster1044()...)
	base["TeamReportingLines"] = base["TeamRoster"]
	base["AgentTeamEventsPage"] = `{"data":{"agentTeamEventsPage":{"events":[],"hasMore":false,"nextCursor":null}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		if body.OperationName == "GetBoundSessionEnd" {
			// The ended-binding notice's read: answered, not recorded (as attnServerHook).
			resp, _ := unstubbedDefault(body.OperationName)
			_, _ = w.Write([]byte(resp))
			return
		}
		a.mu.Lock()
		a.calls = append(a.calls, attnCall{Op: body.OperationName, Vars: body.Variables})
		a.mu.Unlock()
		switch body.OperationName {
		case "AgentTaskList", "AgentTaskListText":
			want := map[string]bool{}
			if list, ok := body.Variables["status"].([]any); ok {
				for _, s := range list {
					want[fmt.Sprint(s)] = true
				}
			}
			rows := []task1044{}
			for _, tk := range a.tasks {
				st := tk.status
				if st == "" {
					st = "STARTED"
				}
				if len(want) == 0 || want[st] {
					rows = append(rows, tk)
				}
			}
			_, _ = w.Write([]byte(taskPage1044(rows, false)))
		case "AgentTaskAncestor":
			tk, ok := a.byID(fmt.Sprint(body.Variables["ref"]))
			if !ok {
				_, _ = w.Write([]byte(`{"data":{"agentTask":null}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"agentTask":` + tk.json() + `}}`))
		default:
			resp, ok := base[body.OperationName]
			if !ok {
				t.Errorf("unexpected operation %q", body.OperationName)
				resp = `{"errors":[{"message":"unexpected operation"}]}`
			}
			_, _ = w.Write([]byte(resp))
		}
	}))
	t.Cleanup(srv.Close)
	setTeamBindingServer(t, srv.URL)
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append([]string{"--server", srv.URL}, argv...))
	err := root.Execute()
	return out.String(), err
}

func hasEmptyStatus3664(c attnCall) bool {
	s, ok := c.Vars["status"].([]any)
	return !ok || len(s) == 0
}

// History: finished tasks, some of them Marco's. Open rows hang under them.
func history3664() []task1044 {
	m, ada, cedar := worker1044("Marco"), worker1044("Ada"), worker1044("Cedar")
	tasks := []task1044{
		// Marco's finished parent, a finished child of it, and an open grandchild
		// owned by Ada's subtree: shown only as a descendant through two
		// finished ancestors.
		{id: "g", status: "FINISHED", owner: m},
		{id: "p", status: "FINISHED", owner: ada, parent: "g"},
		{id: "deep", status: "STARTED", owner: ada, parent: "p"},
		// Open, Ada's, under Ada's finished parent: never in Marco's view.
		{id: "ap", status: "FINISHED", owner: ada},
		{id: "other", status: "PENDING", owner: ada, parent: "ap"},
		// Open Marco-team task under no parent, and an open child of an open parent.
		{id: "mine", status: "STARTED", owner: cedar},
		{id: "kid", status: "PENDING", owner: ada, parent: "mine"},
		// Plain history with no bearing on the view.
		{id: "h1", status: "FINISHED", owner: ada},
		{id: "h2", status: "CANCELLED", owner: m},
	}
	return tasks
}

func TestTeamListStatusReadsOpenTasksAndOnlyUnseenAncestors3664(t *testing.T) {
	app := &openOnlyApp3664{tasks: history3664()}
	out, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "PENDING", "--status", "STARTED", "--json")
	if err != nil {
		t.Fatal(err)
	}
	// Rows: what the full read selects, restricted to the open statuses.
	if got := strings.Join(taskIDs1044(decode1044(t, out).Tasks), ","); got != "deep,mine,kid" {
		t.Errorf("rows %s, want deep,mine,kid (deep is a descendant of Marco's finished g through finished p)", got)
	}
	if n := app.count("AgentTaskList", hasEmptyStatus3664); n != 0 {
		t.Errorf("%d task page(s) read without a status filter: the history must not be paged", n)
	}
	// Unseen ancestors: p, g (for deep) and ap (for other); mine is already read.
	if n := app.count("AgentTaskAncestor", nil); n != 3 {
		t.Errorf("%d ancestor reads, want 3 (p, g, ap; never mine, which the open read had)", n)
	}
}

func TestTeamListStatusRowsEqualTheFullRead3664(t *testing.T) {
	filtered := &openOnlyApp3664{tasks: history3664()}
	full := &openOnlyApp3664{tasks: history3664()}
	a, err := filtered.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "PENDING", "--status", "STARTED", "--json")
	if err != nil {
		t.Fatal(err)
	}
	// No --status reads everything (finished rows are wanted); show the open
	// ones by taking the same rows out of the unfiltered answer.
	b, err := full.run(t, "team", "task", "list", "--team=worker:Marco", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if n := full.count("AgentTaskAncestor", nil); n != 0 {
		t.Errorf("an unfiltered view already has every task; %d ancestor reads", n)
	}
	open := map[string]json.RawMessage{}
	for _, row := range decode1044(t, b).Tasks {
		if row["status"] == "STARTED" || row["status"] == "PENDING" {
			raw, _ := json.Marshal(row)
			open[fmt.Sprint(row["id"])] = raw
		}
	}
	got := decode1044(t, a).Tasks
	if len(got) != len(open) {
		t.Fatalf("filtered shows %d rows, the full read's open rows are %d", len(got), len(open))
	}
	for _, row := range got {
		raw, _ := json.Marshal(row)
		if string(raw) != string(open[fmt.Sprint(row["id"])]) {
			t.Errorf("row %v differs:\n filtered %s\n full     %s", row["id"], raw, open[fmt.Sprint(row["id"])])
		}
	}
}

func TestTeamListStaleOverReadsOnlyOpen3664(t *testing.T) {
	app := &openOnlyApp3664{tasks: history3664()}
	if _, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--stale-over", "1s", "--json"); err != nil {
		t.Fatal(err)
	}
	if n := app.count("AgentTaskList", hasEmptyStatus3664); n != 0 {
		t.Errorf("--stale-over shows open tasks only; %d unfiltered page(s) read", n)
	}
}

func TestTeamListStatusTextReadIsFilteredToo3664(t *testing.T) {
	app := &openOnlyApp3664{tasks: history3664()}
	if _, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "STARTED", "--text", "title", "--json"); err != nil {
		t.Fatal(err)
	}
	if n := app.count("AgentTaskListText", hasEmptyStatus3664); n != 0 {
		t.Errorf("the text read pages history: %d unfiltered", n)
	}
}

func TestTeamListUnreadableAncestorRefuses3664(t *testing.T) {
	tasks := []task1044{{id: "orphan", status: "STARTED", owner: worker1044("Ada"), parent: "gone"}}
	app := &openOnlyApp3664{tasks: tasks}
	_, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "STARTED", "--json")
	if err == nil || !strings.Contains(err.Error(), "ancestor") {
		t.Fatalf("an ancestor the server will not serve must be a loud refusal, got %v", err)
	}
}
