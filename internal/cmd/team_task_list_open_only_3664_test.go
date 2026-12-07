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
	// answerWith, when set, is served for every ancestor read in place of the
	// task asked for (a misbehaving server); ancestorError serves a GraphQL error.
	answerWith    *task1044
	ancestorError bool
	textError     bool   // the text read answers a validation error
	answerAppID   string // the ancestor read answers the right id from another App
	mu            sync.Mutex
	calls         []attnCall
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
			if a.textError && body.OperationName == "AgentTaskListText" {
				_, _ = w.Write([]byte(gqlErrorJSON("BAD_USER_INPUT")))
				return
			}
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
		case "AgentTaskByRefBatch":
			// One aliased agentTask(ref:) field per variable r0..rN-1 (cli#3730).
			if a.ancestorError {
				_, _ = w.Write([]byte(gqlErrorJSON("INTERNAL_SERVER_ERROR")))
				return
			}
			// The live server's admission limit, as QA measured it on #3731: 9
			// aliases of the task selection pass, 10 are refused (the fixture
			// must enforce it, or a batch size the server refuses passes here).
			if len(body.Variables) > 9 {
				_, _ = w.Write([]byte(`{"errors":[{"message":"Operation \"AgentTaskByRefBatch\" recursively requests too many selections.","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`))
				return
			}
			fields := []string{}
			for i := 0; i < len(body.Variables); i++ {
				row := `null`
				tk, ok := a.byID(fmt.Sprint(body.Variables[fmt.Sprintf("r%d", i)]))
				if a.answerWith != nil {
					tk, ok = *a.answerWith, true
				}
				if ok {
					row = tk.json()
					if a.answerAppID != "" {
						row = strings.Replace(row, "capp100000000000000000000", a.answerAppID, 1)
					}
				}
				fields = append(fields, fmt.Sprintf(`"t%d":%s`, i, row))
			}
			_, _ = w.Write([]byte(`{"data":{` + strings.Join(fields, ",") + `}}`))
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

// ancestorReads is the number of ancestor REQUESTS the view made, and
// ancestorRefs the parents they asked for in all (one variable each).
func (a *openOnlyApp3664) ancestorReads() int { return a.count("AgentTaskByRefBatch", nil) }

func (a *openOnlyApp3664) ancestorRefs() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, c := range a.calls {
		if c.Op == "AgentTaskByRefBatch" {
			n += len(c.Vars)
		}
	}
	return n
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
	if n := app.ancestorRefs(); n != 3 {
		t.Errorf("%d ancestors read, want 3 (p, g, ap; never mine, which the open read had)", n)
	}
	// Level 1 reads p and ap together; level 2 reads g: two requests, not three.
	if n := app.ancestorReads(); n != 2 {
		t.Errorf("%d ancestor requests, want 2 (one per chain level)", n)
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
	if n := full.ancestorReads(); n != 0 {
		t.Errorf("an unfiltered view already has every task; %d ancestor reads", n)
	}
	// Ordered: the filtered rows are the full read's open rows, in the same order.
	want := []string{}
	for _, row := range decode1044(t, b).Tasks {
		if row["status"] == "STARTED" || row["status"] == "PENDING" {
			raw, _ := json.Marshal(row)
			want = append(want, string(raw))
		}
	}
	got := []string{}
	for _, row := range decode1044(t, a).Tasks {
		raw, _ := json.Marshal(row)
		got = append(got, string(raw))
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("filtered rows differ from the full read's open rows:\n filtered %s\n full     %s", strings.Join(got, "\n          "), strings.Join(want, "\n          "))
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

func TestTeamListDisjointStatusAndStaleReadsNothing3664(t *testing.T) {
	app := &openOnlyApp3664{tasks: history3664()}
	out, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "FINISHED", "--stale-over", "1s", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if rows := decode1044(t, out).Tasks; len(rows) != 0 {
		t.Errorf("no task is both finished and stale-open: %v", taskIDs1044(rows))
	}
	if n := app.count("AgentTaskList", nil) + app.count("AgentTaskListText", nil); n != 0 {
		t.Errorf("an empty selection is not 'no filter': %d task read(s) paged the history", n)
	}
	// With --text the server still validates the text: exactly one one-row,
	// status-filtered (the --status given) text read, no ordinary list, no ancestor read.
	app = &openOnlyApp3664{tasks: history3664()}
	if _, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "FINISHED", "--stale-over", "1s", "--text", "x", "--json"); err != nil {
		t.Fatal(err)
	}
	if n := app.count("AgentTaskListText", func(c attnCall) bool {
		st, _ := c.Vars["status"].([]any)
		return fmt.Sprint(c.Vars["limit"]) == "1" && len(st) == 1 && st[0] == "FINISHED" && c.Vars["text"] == "x"
	}); n != 1 {
		t.Errorf("want exactly one one-row, status-filtered text read, got %d", n)
	}
	if n := app.count("AgentTaskListText", nil); n != 1 {
		t.Errorf("%d text reads, want 1", n)
	}
	if n := app.count("AgentTaskList", nil) + app.ancestorReads(); n != 0 {
		t.Errorf("%d list/ancestor reads for an empty selection", n)
	}
	// The server's validation error still fails the command.
	app = &openOnlyApp3664{tasks: history3664(), textError: true}
	_, err = app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "FINISHED", "--stale-over", "1s", "--text", "x", "--json")
	// The injected error itself, from the one text read: an error raised
	// before that read (or any other) must not pass (cli#3730).
	if err == nil || !strings.Contains(err.Error(), "BAD_USER_INPUT") {
		t.Errorf("the command's error must carry the injected BAD_USER_INPUT, got %v", err)
	}
	if n := app.count("AgentTaskListText", nil); n != 1 {
		t.Errorf("%d text reads reached the server, want exactly 1", n)
	}
}

func TestTeamListAncestorAnsweredWithAnotherTaskRefuses3664(t *testing.T) {
	tasks := []task1044{{id: "kid", status: "STARTED", owner: worker1044("Ada"), parent: "p"}, {id: "p", status: "FINISHED", owner: worker1044("Marco")}}
	foreign := task1044{id: "stranger", status: "FINISHED", owner: worker1044("Marco")}
	app := &openOnlyApp3664{tasks: tasks, answerWith: &foreign}
	_, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "STARTED", "--json")
	if err == nil || !strings.Contains(err.Error(), "different task") {
		t.Fatalf("an ancestor read answered with another task must refuse, got %v", err)
	}
}

func TestTeamListAncestorServerErrorShowsNoRows3664(t *testing.T) {
	app := &openOnlyApp3664{tasks: history3664(), ancestorError: true}
	out, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "STARTED", "--status", "PENDING", "--json")
	if err == nil {
		t.Fatalf("a failed ancestor read is a failed command, got rows: %s", out)
	}
	if strings.Contains(out, `"tasks"`) {
		t.Errorf("no partial rows on failure: %s", out)
	}
}

func TestTeamListAncestorFromAnotherAppRefuses3664(t *testing.T) {
	tasks := []task1044{{id: "kid", status: "STARTED", owner: worker1044("Ada"), parent: "p"}, {id: "p", status: "FINISHED", owner: worker1044("Marco")}}
	app := &openOnlyApp3664{tasks: tasks, answerAppID: "capp999999999999999999999"}
	_, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "STARTED", "--json")
	if err == nil || !strings.Contains(err.Error(), "different task or App") {
		t.Fatalf("an ancestor from another App must refuse, got %v", err)
	}
}

// manyParents3664 is n open tasks, each under its own finished parent of
// Marco's: the seed-B shape (cli#3730).
func manyParents3664(n int) []task1044 {
	var tasks []task1044
	for i := 0; i < n; i++ {
		pid := fmt.Sprintf("par%03d", i)
		tasks = append(tasks,
			task1044{id: fmt.Sprintf("kid%03d", i), status: "STARTED", owner: worker1044("Ada"), parent: pid},
			task1044{id: pid, status: "FINISHED", owner: worker1044("Marco")})
	}
	return tasks
}

func TestTeamListAncestorReadsAreBatched3730(t *testing.T) {
	const n = 300
	app := &openOnlyApp3664{tasks: manyParents3664(n)}
	out, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "STARTED", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if rows := decode1044(t, out).Tasks; len(rows) != n {
		t.Fatalf("%d rows, want %d (every kid descends from Marco's parent)", len(rows), n)
	}
	if got := app.ancestorRefs(); got != n {
		t.Errorf("%d distinct parents read, want %d (each once)", got, n)
	}
	// ceil(300/8) = 38 requests for the one chain level; one per parent was 300.
	if got := app.ancestorReads(); got > (n+7)/8 {
		t.Errorf("%d ancestor requests, want at most %d", got, (n+7)/8)
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	for _, c := range app.calls {
		if c.Op == "AgentTaskByRefBatch" && len(c.Vars) > 8 {
			t.Errorf("a batch carried %d refs, more than N = 8", len(c.Vars))
		}
	}
}

func TestTeamListAncestorNullEntryInABatchRefuses3730(t *testing.T) {
	tasks := manyParents3664(5)
	tasks = append(tasks, task1044{id: "orphan", status: "STARTED", owner: worker1044("Ada"), parent: "gone"})
	app := &openOnlyApp3664{tasks: tasks}
	out, err := app.run(t, "team", "task", "list", "--team=worker:Marco", "--status", "STARTED", "--json")
	if err == nil || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("one unreadable ancestor in a batch must refuse the whole list, got %v", err)
	}
	if strings.Contains(out, `"tasks"`) {
		t.Errorf("no partial rows on failure: %s", out)
	}
}
