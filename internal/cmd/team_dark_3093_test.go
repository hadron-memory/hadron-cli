package cmd

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3093 (server hadron-server#5038, Refs #4531; cor:agt:050:34, Proposed): `hadron team dark` reads whether the
// current App's team is dark through Query.teamHealth and prints dark, the open episode's start and how long it has
// lasted, the window, and one line per worker (name, role, oldest unacknowledged wake age, or - when none). Names come
// from the roster, as `team roster` shows them. A caller who may not read the App gets the server's answer for an App
// that does not exist, unchanged: the CLI sends nothing more and adds no hint (cor:agt:050:21, :23).

const (
	darkApp3093   = "capp100000000000000000000"
	darkOp3093    = "TeamDark"
	darkNames3093 = "TeamDarkWorkerNames"
)

func darkHealth3093(dark bool, episodeStart string, workers string) string {
	start := "null"
	if episodeStart != "" {
		start = `"` + episodeStart + `"`
	}
	return `{"data":{"teamHealth":{"appId":"` + darkApp3093 + `","dark":` + map[bool]string{true: "true", false: "false"}[dark] +
		`,"episodeStart":` + start + `,"windowSeconds":1800,"workers":` + workers + `}}}`
}

const darkWorkers3093 = `[{"workerId":"wkr-ada","role":"cli-engineer","oldestWakeAgeSeconds":null},` +
	`{"workerId":"wkr-bo","role":null,"oldestWakeAgeSeconds":720}]`

const darkRoster3093 = `{"data":{"teamRoster":{"workers":[` +
	`{"worker":{"id":"wkr-bo","kind":"WORKER","name":"Bo","urn":"hrn:worker:acme.com:eng:bo"}},` +
	`{"worker":{"id":"wkr-ada","kind":"WORKER","name":"Ada","urn":"hrn:worker:acme.com:eng:ada"}}]}}}`

func darkResponses3093(health string) map[string]string {
	r := taskResponses()
	r[darkOp3093] = health
	r[darkNames3093] = darkRoster3093
	return r
}

type darkDTO3093 struct {
	Version          int     `json:"version"`
	AppID            string  `json:"appId"`
	Dark             bool    `json:"dark"`
	EpisodeStart     *string `json:"episodeStart"`
	WindowSeconds    int     `json:"windowSeconds"`
	WorkerNamesError *string `json:"workerNamesError"`
	Workers          []struct {
		WorkerID             string  `json:"workerId"`
		Name                 *string `json:"name"`
		Role                 *string `json:"role"`
		OldestWakeAgeSeconds *int    `json:"oldestWakeAgeSeconds"`
	} `json:"workers"`
}

func darkOps3093(calls *[]attnCall) []string {
	var ops []string
	for _, c := range *calls {
		ops = append(ops, c.Op)
	}
	return ops
}

// A team that is not dark: "dark: no", the window, and one line per worker in the server's order, named from the
// roster, with "-" for a null role or a null age. One teamHealth read for the bound App.
func TestTeamDarkNotDark3093(t *testing.T) {
	calls, out, err := runTeamTask(t, darkResponses3093(darkHealth3093(false, "", darkWorkers3093)), "team", "dark")
	if err != nil {
		t.Fatal(err)
	}
	if got := oneCall2422(t, calls, darkOp3093).Vars["appRef"]; got != darkApp3093 {
		t.Fatalf("appRef %v", got)
	}
	for _, want := range []string{"dark: no", "window: 1800s"} {
		if !strings.Contains(out, want) {
			t.Errorf("output must show %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "since") {
		t.Errorf("a team that is not dark has no episode to show:\n%s", out)
	}
	ada, bo := strings.Index(out, "Ada"), strings.Index(out, "Bo ")
	if ada < 0 || bo < 0 || ada > bo {
		t.Fatalf("one line per worker in the server's order (Ada, then Bo), named from the roster:\n%s", out)
	}
	adaLine := strings.Fields(out[ada : ada+strings.Index(out[ada:], "\n")])
	if !reflect.DeepEqual(adaLine, []string{"Ada", "cli-engineer", "-"}) {
		t.Errorf("Ada's line: %q (a null age reads -)", adaLine)
	}
	boLine := strings.Fields(out[bo : bo+strings.Index(out[bo:], "\n")])
	if !reflect.DeepEqual(boLine, []string{"Bo", "-", "720s"}) {
		t.Errorf("Bo's line: %q (a null role reads -, the age is the server's seconds)", boLine)
	}
}

// --json passes the fields through under version 1: null episodeStart, the workers in order with their names, null
// for a null role or age, and workerNamesError null when the names were read.
func TestTeamDarkJSONContract3093(t *testing.T) {
	_, js, err := runTeamTask(t, darkResponses3093(darkHealth3093(false, "", darkWorkers3093)), "team", "dark", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(js), &keys); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, js)
	}
	var got []string
	for k := range keys {
		got = append(got, k)
	}
	want := []string{"appId", "dark", "episodeStart", "version", "windowSeconds", "workerNamesError", "workers"}
	if !sameSet3093(got, want) {
		t.Fatalf("top-level keys %v, want %v", got, want)
	}
	var row []map[string]json.RawMessage
	if err := json.Unmarshal(keys["workers"], &row); err != nil || len(row) != 2 {
		t.Fatalf("workers: %v %s", err, keys["workers"])
	}
	var rowKeys []string
	for k := range row[0] {
		rowKeys = append(rowKeys, k)
	}
	if !sameSet3093(rowKeys, []string{"workerId", "name", "role", "oldestWakeAgeSeconds"}) {
		t.Fatalf("worker keys %v", rowKeys)
	}
	var d darkDTO3093
	if err := json.Unmarshal([]byte(js), &d); err != nil {
		t.Fatal(err)
	}
	if d.Version != 1 || d.AppID != darkApp3093 || d.Dark || d.EpisodeStart != nil || d.WindowSeconds != 1800 || d.WorkerNamesError != nil {
		t.Fatalf("dto %+v", d)
	}
	a, b := d.Workers[0], d.Workers[1]
	if a.WorkerID != "wkr-ada" || a.Name == nil || *a.Name != "Ada" || a.Role == nil || *a.Role != "cli-engineer" || a.OldestWakeAgeSeconds != nil {
		t.Fatalf("worker 0 %+v", a)
	}
	if b.WorkerID != "wkr-bo" || b.Name == nil || *b.Name != "Bo" || b.Role != nil || b.OldestWakeAgeSeconds == nil || *b.OldestWakeAgeSeconds != 720 {
		t.Fatalf("worker 1 %+v", b)
	}
}

func sameSet3093(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]bool{}
	for _, x := range a {
		m[x] = true
	}
	for _, x := range b {
		if !m[x] {
			return false
		}
	}
	return true
}

// An open episode: "dark: yes", its start as the server sent it, and how long it has lasted.
func TestTeamDarkOpenEpisode3093(t *testing.T) {
	start := time.Now().UTC().Add(-(2*time.Hour + 31*time.Minute)).Format(time.RFC3339)
	r := darkResponses3093(darkHealth3093(true, start, darkWorkers3093))
	_, out, err := runTeamTask(t, r, "team", "dark")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"dark: yes", "since " + start, "lasted 2h31m"} {
		if !strings.Contains(out, want) {
			t.Errorf("output must show %q:\n%s", want, out)
		}
	}
	_, js, err := runTeamTask(t, r, "team", "dark", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var d darkDTO3093
	if err := json.Unmarshal([]byte(js), &d); err != nil {
		t.Fatal(err)
	}
	if !d.Dark || d.EpisodeStart == nil || *d.EpisodeStart != start {
		t.Fatalf("dto %+v (episodeStart passes through as sent)", d)
	}
}

// No workers: --json workers is [] (never null), and the text says so.
func TestTeamDarkNoWorkers3093(t *testing.T) {
	r := darkResponses3093(darkHealth3093(false, "", "[]"))
	_, out, err := runTeamTask(t, r, "team", "dark")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "workers: none") {
		t.Errorf("output:\n%s", out)
	}
	_, js, err := runTeamTask(t, r, "team", "dark", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(js, `"workers": []`) && !strings.Contains(js, `"workers":[]`) {
		t.Fatalf("workers must be [] not null:\n%s", js)
	}
}

// The refusal is the server's answer for an App that does not exist, unchanged: exit 4, the server's text and
// nothing else, nothing on stdout, and no other request (no roster read for names, no App lookup for a label).
func TestTeamDarkRefusalIsTheNotFoundAnswerUnchanged3093(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		r := darkResponses3093(appRefusal1847("APP_NOT_FOUND", appNotFoundMessage1847))
		argv := []string{"team", "dark", "--app", "acme.com:eng-team"}
		if asJSON {
			argv = append(argv, "--json")
		}
		calls, out, err := runTeamTask(t, r, argv...)
		if exitCodeFor(err) != exitcode.NotFound {
			t.Fatalf("json=%v: exit %d (%v), want 4", asJSON, exitCodeFor(err), err)
		}
		if out != "" {
			t.Fatalf("json=%v: stdout must be empty on a refusal: %q", asJSON, out)
		}
		if ops := darkOps3093(calls); !reflect.DeepEqual(ops, []string{darkOp3093}) {
			t.Fatalf("json=%v: requests %v, want only %s", asJSON, ops, darkOp3093)
		}
		if err.Error() != appNotFoundMessage1847 {
			t.Fatalf("json=%v: the refusal must be the server's text unchanged, got %q", asJSON, err.Error())
		}
	}
}

// --app names the App the read is for (sent in the canonical form the team commands share).
func TestTeamDarkAppFlag3093(t *testing.T) {
	calls, _, err := runTeamTask(t, darkResponses3093(darkHealth3093(false, "", darkWorkers3093)), "team", "dark", "--app", "acme.com:eng-team")
	if err != nil {
		t.Fatal(err)
	}
	if got := oneCall2422(t, calls, darkOp3093).Vars["appRef"]; got != "hrn:app:acme.com:eng-team" {
		t.Fatalf("appRef %v", got)
	}
}

// The names are display only: a refused roster read (the App's own key reads teamHealth but not the roster) leaves
// the ids, says so on stderr, and --json carries name null and the server's code in workerNamesError.
func TestTeamDarkNamesUnavailable3093(t *testing.T) {
	r := darkResponses3093(darkHealth3093(false, "", darkWorkers3093))
	r[darkNames3093] = appRefusal1847("APP_NOT_FOUND", appNotFoundMessage1847)
	_, out, stderr, err := runTeamTaskAll1524(t, r, "team", "dark")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "wkr-ada") || !strings.Contains(out, "wkr-bo") {
		t.Errorf("without names the lines show the ids:\n%s", out)
	}
	if !strings.Contains(stderr, "worker names unavailable (APP_NOT_FOUND)") {
		t.Errorf("stderr must say the names are unavailable: %q", stderr)
	}
	_, js, stderr, err := runTeamTaskAll1524(t, r, "team", "dark", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var d darkDTO3093
	if err := json.Unmarshal([]byte(js), &d); err != nil {
		t.Fatalf("stdout must stay JSON: %v\n%s", err, js)
	}
	if d.WorkerNamesError == nil || *d.WorkerNamesError != "APP_NOT_FOUND" || d.Workers[0].Name != nil || d.Workers[1].Name != nil {
		t.Fatalf("dto %+v", d)
	}
	if !strings.Contains(stderr, "worker names unavailable") {
		t.Errorf("stderr %q", stderr)
	}
}

// A damaged answer fails loudly instead of printing part of it: a null teamHealth or a null worker row.
func TestTeamDarkDamagedAnswer3093(t *testing.T) {
	for name, health := range map[string]string{
		"null health": `{"data":{"teamHealth":null}}`,
		"null row":    darkHealth3093(false, "", `[null]`),
	} {
		_, out, err := runTeamTask(t, darkResponses3093(health), "team", "dark")
		if err == nil || exitCodeFor(err) != exitcode.Error {
			t.Fatalf("%s: want exit 1, got %d (%v)", name, exitCodeFor(err), err)
		}
		if strings.Contains(out, "dark:") {
			t.Fatalf("%s: printed a partial answer:\n%s", name, out)
		}
	}
}

// A busy read (TEAM_READ_BUSY, safe to retry) exits 7 like every team read since cli#3681, and the help and
// agentic-usage line say so (QA carry P3 at af75f253: both still said 1 after the main merge).
func TestTeamDarkBusyExitsUnavailable3093(t *testing.T) {
	r := darkResponses3093(appRefusal1847("TEAM_READ_BUSY", "team read budget is busy; retry later"))
	_, out, err := runTeamTask(t, r, "team", "dark")
	if exitCodeFor(err) != exitcode.Unavailable {
		t.Fatalf("exit %d (%v), want 7", exitCodeFor(err), err)
	}
	if out != "" {
		t.Fatalf("stdout must be empty on a busy read: %q", out)
	}
	_, help, err := runTeamTask(t, r, "team", "dark", "--help")
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(help), " ")
	if !strings.Contains(flat, "(TEAM_READ_BUSY, safe to retry) exits 7") {
		t.Errorf("help must give exit 7 for TEAM_READ_BUSY:\n%s", help)
	}
	usage, err := os.ReadFile("agentic/agentic-usage.md")
	if err != nil {
		t.Fatal(err)
	}
	found := false // cli#3685: a pin that checks every matching line passes when no line matches
	for _, line := range strings.Split(string(usage), "\n") {
		if strings.HasPrefix(line, "hadron team dark ") {
			found = true
			if !strings.Contains(line, "the App key's arm) exits 7") {
				t.Errorf("agentic-usage team dark line must give exit 7 for TEAM_READ_BUSY:\n%s", line)
			}
		}
	}
	if !found {
		t.Error("agentic-usage has no `hadron team dark ` line: the exit-7 claim is unpinned")
	}
}
