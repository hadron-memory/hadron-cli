package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api"
)

// cli#3509: boundary pins for the optional host diagnostics #3501 added to
// `team host up` (the terminal-repair read) and `team host status` (the
// leave-alone marker read). Each test names the guard it holds; the PR reports
// one removed-guard mutant per line.

const hostUpRepairRecorded3509 = `{"data":{"worker":{"id":"{ID}","terminal":{"repair":"RELAUNCH_REFUSED","repairReason":"NO_LAUNCHER_PROFILE","repairAttempt":2}}}}`

func (fx *hostUpFixture1389) repairCalls() []attnCall {
	var out []attnCall
	for _, c := range fx.calls {
		if c.Op == "HostUpWorkerRepair" {
			out = append(out, c)
		}
	}
	return out
}

// normalizeQuery3509 collapses whitespace so a selection compares exactly.
func normalizeQuery3509(q string) string { return strings.Join(strings.Fields(q), " ") }

// A bounded run of the command: it must come back within limit, whatever a
// removed deadline would do (the server hold is longer than limit, never
// unbounded, so a failing test cannot hang the suite).
func runBounded3509(t *testing.T, limit time.Duration, run func()) time.Duration {
	t.Helper()
	done := make(chan struct{})
	start := time.Now()
	go func() { defer close(done); run() }()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("the command was still running after %s: a diagnostic read is not bounded", limit)
	}
	return time.Since(start)
}

// Guard 1: one 5 s budget for ALL the repair reads of a run, not one per worker.
// Six skipped relaunch workers each hold their read for 1.5 s: a shared budget
// stops the loop near 5 s (the reads in flight at the deadline are cut), where
// per-worker or no budget would wait 9 s. The rows whose read did not complete
// stay unknown (repair null), and the run still succeeds.
func TestHostUpRepairReadsShareOneBudget3509(t *testing.T) {
	fx := newHostUpFixture1389(t)
	fx.registry = nil
	fx.repairHold = 1500 * time.Millisecond
	fx.repairRaw = hostUpRepairRecorded3509
	var workers []hostUpWorker1389
	for _, n := range []string{"A", "B", "C", "D", "E", "F"} {
		fx.present(n, 0)
		fx.registry = append(fx.registry, "wkr-"+n)
		workers = append(workers, hostUpWorker1389{ID: "wkr-" + n, Name: n, Desired: "RUNNING", Reason: "LONG_LIVED", Session: "open"})
	}
	fx.writeDesired("APPLY", workers...)
	var dto hostUpOut1389
	var runErr error
	elapsed := runBounded3509(t, 30*time.Second, func() { dto, _, runErr = fx.run() })
	if runErr != nil {
		t.Fatal(runErr)
	}
	if elapsed < 4*time.Second || elapsed > 7*time.Second {
		t.Fatalf("six held repair reads took %s; one shared 5 s budget means about 5 s (9 s would be one budget per worker)", elapsed)
	}
	if n := len(fx.repairCalls()); n < 3 || n > 5 {
		t.Fatalf("%d repair reads were made; the budget ends the loop after about 4 (of 6)", n)
	}
	if len(dto.Skipped) != 6 {
		t.Fatalf("skipped = %d, want 6", len(dto.Skipped))
	}
	if dto.Skipped[0].Repair == nil || dto.Skipped[0].Repair.Attempt != 2 {
		t.Fatalf("the first read finished inside the budget and must be shown: %+v", dto.Skipped[0].Repair)
	}
	for _, it := range dto.Skipped[len(dto.Skipped)-2:] {
		if it.Repair != nil {
			t.Fatalf("%s: a read after the budget ended must stay unknown, got %+v", it.Worker, it.Repair)
		}
	}
}

// repairFixture3509: one skipped relaunch worker (Kai: open session, no agent)
// whose terminal report is recorded, so a repair read has something to show.
func repairFixture3509(t *testing.T) *hostUpFixture1389 {
	t.Helper()
	fx := newHostUpFixture1389(t)
	fx.registry = append(fx.registry, "wkr-kai", "wkr-lyra")
	fx.repairRaw = hostUpRepairRecorded3509
	return fx
}

func repairRefs3509(fx *hostUpFixture1389) []string {
	refs := []string{}
	for _, c := range fx.repairCalls() {
		ref, _ := c.Vars["ref"].(string)
		refs = append(refs, ref)
	}
	return refs
}

// Guard 3: the repair read is a host-maintenance read and never carries a
// worker session, even when the command runs under one. #3501's run-wide
// api.WithoutSession is what strips it, and the assertion is on the repair
// request itself: the older "no call carries a session" pins ran with no session
// to carry, so they could not fail.
func TestHostUpRepairReadCarriesNoWorkerSession3509(t *testing.T) {
	fx := repairFixture3509(t)
	fx.runCtx = api.WithSession(context.Background(), "s-worker-available")
	fx.present("Kai", 0)
	fx.writeDesired("APPLY", hostUpWorker1389{ID: "wkr-kai", Name: "Kai", Desired: "RUNNING", Reason: "LONG_LIVED", Session: "open"})
	dto, raw, err := fx.run()
	if err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	calls := fx.repairCalls()
	if len(calls) != 1 {
		t.Fatalf("repair reads = %d, want 1\n%s", len(calls), raw)
	}
	if calls[0].Session != "" {
		t.Fatalf("the repair read carried X-Hadron-Session %q while a worker session was available", calls[0].Session)
	}
	if dto.Skipped[0].Repair == nil {
		t.Fatalf("the recorded repair was not shown: %s", raw)
	}
}

// Guards 7 and 8: the repair read names the skipped worker's id and the
// selected App reference, and asks for exactly the fields the output shows.
// Guard 9: the selection on the wire, host and both timestamps included, no
// extra field.
func TestHostUpRepairRequestVariablesAndSelection3509(t *testing.T) {
	fx := repairFixture3509(t)
	fx.present("Kai", 0)
	fx.writeDesired("APPLY", hostUpWorker1389{ID: "wkr-kai", Name: "Kai", Desired: "RUNNING", Reason: "LONG_LIVED", Session: "open"})
	dto, raw, err := fx.run()
	if err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	calls := fx.repairCalls()
	if len(calls) != 1 {
		t.Fatalf("repair reads = %d, want 1", len(calls))
	}
	if got := calls[0].Vars["ref"]; got != "wkr-kai" {
		t.Errorf("ref = %v, want the skipped worker's id wkr-kai", got)
	}
	if dto.AppRef == "" {
		t.Fatalf("no appRef in the output: %s", raw)
	}
	if got := calls[0].Vars["appRef"]; got != dto.AppRef {
		t.Errorf("appRef = %v, want the selected App %q", got, dto.AppRef)
	}
	if len(calls[0].Vars) != 2 {
		t.Errorf("variables = %v, want exactly ref and appRef", calls[0].Vars)
	}
	const want = `query HostUpWorkerRepair ($ref: ID!, $appRef: ID!) { worker(ref: $ref, appRef: $appRef) { id terminal { host { id } checkedAt reportedAt repair repairReason repairAttempt } } }`
	if got := normalizeQuery3509(calls[0].Query); got != want {
		t.Errorf("repair selection on the wire:\n got %s\nwant %s", got, want)
	}
}

// Guard 5: only a skipped relaunch item earns a repair read. An in-sync skip,
// a planned step, an applied step and a failed step never do.
func TestHostUpRepairReadsOnlyForSkippedRelaunch3509(t *testing.T) {
	desired := func(fx *hostUpFixture1389) {
		fx.present("Iris", 1) // IN_SYNC: skipped, no action
		fx.present("Kai", 0)  // open session, no agent: skipped worker.relaunch
		fx.writeDesired("APPLY",
			hostUpWorker1389{ID: "wkr-iris", Name: "Iris", Desired: "RUNNING", Reason: "LONG_LIVED", Session: "s-iris"},
			hostUpWorker1389{ID: "wkr-kai", Name: "Kai", Desired: "RUNNING", Reason: "LONG_LIVED", Session: "open"},
			hostUpWorker1389{ID: "wkr-jonas", Name: "Jonas", Desired: "RUNNING", Reason: "HOLDS_TASK"})
	}
	t.Run("planned", func(t *testing.T) {
		fx := repairFixture3509(t)
		desired(fx)
		dto, raw, err := fx.run()
		if err != nil {
			t.Fatalf("%v\n%s", err, raw)
		}
		wantItems1389(t, "planned", dto.Planned, "Jonas worktree.create WORKTREE_MISSING", "Jonas worker.start NO_SESSION")
		wantItems1389(t, "skipped", dto.Skipped, "Iris - IN_SYNC", "Kai worker.relaunch RELAUNCH_UNPROVEN")
		if got := repairRefs3509(fx); len(got) != 1 || got[0] != "wkr-kai" {
			t.Fatalf("repair reads for %v, want only wkr-kai", got)
		}
	})
	t.Run("applied", func(t *testing.T) {
		fx := repairFixture3509(t)
		desired(fx)
		dto, raw, err := fx.run("--apply")
		if err != nil {
			t.Fatalf("%v\n%s", err, raw)
		}
		wantItems1389(t, "applied", dto.Applied, "Jonas worktree.create WORKTREE_MISSING", "Jonas worker.start NO_SESSION")
		if got := repairRefs3509(fx); len(got) != 1 || got[0] != "wkr-kai" {
			t.Fatalf("repair reads for %v, want only wkr-kai", got)
		}
	})
	t.Run("failed", func(t *testing.T) {
		fx := repairFixture3509(t)
		fx.async = true
		fx.stall = map[string]bool{"hop1": true}
		fx.present("Jonas", 0)
		desired(fx)
		dto, raw, err := fx.run("--apply", "--timeout", "1s")
		if exitCodeFor(err) == 0 {
			t.Fatalf("a stalled step must fail the run\n%s", raw)
		}
		wantItems1389(t, "failed", dto.Failed, "Jonas worker.start ACTION_FAILED")
		if got := repairRefs3509(fx); len(got) != 1 || got[0] != "wkr-kai" {
			t.Fatalf("repair reads for %v, want only wkr-kai", got)
		}
	})
}

// ---- team host status: the leave-alone marker read ----

type statusCall3509 struct {
	op, session, query, auth string
	vars                     map[string]any
}

// statusServer3509 answers HostRegistrations with an empty list and each marker
// read through answer(ref) (a raw body, or "" to hold the read until the client
// gives up, for at most hold). It records every request.
func statusServer3509(t *testing.T, hold time.Duration, answer func(ref string) string) (*httptest.Server, func() []statusCall3509) {
	t.Helper()
	var mu sync.Mutex
	var calls []statusCall3509
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op    string         `json:"operationName"`
			Query string         `json:"query"`
			Vars  map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		calls = append(calls, statusCall3509{req.Op, r.Header.Get("X-Hadron-Session"), req.Query, r.Header.Get("Authorization"), req.Vars})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if req.Op == "HostRegistrations" {
			_, _ = w.Write([]byte(`{"data":{"hostRegistrations":[]}}`))
			return
		}
		ref, _ := req.Vars["ref"].(string)
		body := answer(ref)
		if body == "" {
			select {
			case <-time.After(hold):
			case <-r.Context().Done():
				return
			}
			body = `{"data":{"worker":{"id":"late","leaveAlone":true}}}`
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []statusCall3509 {
		mu.Lock()
		defer mu.Unlock()
		return append([]statusCall3509{}, calls...)
	}
}

type statusDoc3509 struct {
	Workers []struct {
		Worker     string `json:"worker"`
		LeaveAlone *bool  `json:"leaveAlone"`
	} `json:"workers"`
	ReadError *string `json:"readError"`
}

func runStatus3509(t *testing.T, ctx context.Context, cfg, server string, args ...string) (statusDoc3509, string, error) {
	t.Helper()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append([]string{"team", "host", "status", "--config", cfg, "--server", server}, args...))
	err := root.ExecuteContext(ctx)
	var d statusDoc3509
	if len(args) > 0 && args[len(args)-1] == "--json" {
		if jerr := json.Unmarshal([]byte(out.String()), &d); jerr != nil {
			t.Fatalf("not the status document: %v\n%s", jerr, out.String())
		}
	}
	return d, out.String(), err
}

func markers3509(d statusDoc3509) map[string]string {
	m := map[string]string{}
	for _, w := range d.Workers {
		switch {
		case w.LeaveAlone == nil:
			m[w.Worker] = "null"
		case *w.LeaveAlone:
			m[w.Worker] = "true"
		default:
			m[w.Worker] = "false"
		}
	}
	return m
}

const statusWorkers3509 = "    worktrees: [repo/iris]\n  dara:\n    family: codex\n    launch: [x]\n    worktrees: [repo/dara]\n" +
	"  eli:\n    family: codex\n    launch: [x]\n    worktrees: [repo/eli]\n" +
	"  fay:\n    family: codex\n    launch: [x]\n    worktrees: [repo/fay]\n" +
	"  gus:\n    family: codex\n    launch: [x]\n    worktrees: [repo/gus]\n"

// The marker is a three-valued fact and a read that did not answer is unknown,
// never false: true, false, null and a GraphQL error are four different rows.
// Guards 4 and 10 ride on the same requests: the host key, no worker session
// (the command runs under one), and exactly the one field the table shows.
func TestHostStatusMarkerRowsAndRequest3509(t *testing.T) {
	cfg := writeHostConfig(t, statusWorkers3509)
	srv, calls := statusServer3509(t, time.Second, func(ref string) string {
		switch ref {
		case "iris":
			return `{"data":{"worker":{"id":"w1","leaveAlone":true}}}`
		case "dara":
			return `{"data":{"worker":{"id":"w2","leaveAlone":false}}}`
		case "eli":
			return `{"data":{"worker":{"id":"w3","leaveAlone":null}}}`
		case "fay":
			return `{"data":null,"errors":[{"message":"forbidden"}]}`
		default: // gus: the worker is not visible to this key
			return `{"data":{"worker":null}}`
		}
	})
	ctx := api.WithSession(context.Background(), "s-worker-available")
	d, raw, err := runStatus3509(t, ctx, cfg, srv.URL, "--json")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"iris": "true", "dara": "false", "eli": "null", "fay": "null", "gus": "null"}
	if got := markers3509(d); !reflect.DeepEqual(got, want) {
		t.Fatalf("markers = %v, want %v\n%s", got, want, raw)
	}
	if !strings.Contains(raw, `"leaveAlone": false`) {
		t.Fatalf("a false marker must be present as false, not omitted or null: %s", raw)
	}
	n := 0
	for _, c := range calls() {
		if c.op != "HostStatusLeaveAlone" {
			continue
		}
		n++
		if c.auth != "Bearer hk_host_key" {
			t.Errorf("marker read for %v did not use the host key: %q", c.vars["ref"], c.auth)
		}
		if c.session != "" {
			t.Errorf("marker read for %v carried X-Hadron-Session %q while a worker session was available", c.vars["ref"], c.session)
		}
		if c.vars["appRef"] != "hrn:app:acme.com:eng-team" || len(c.vars) != 2 {
			t.Errorf("variables = %v, want ref and the configured appRef only", c.vars)
		}
		const sel = `query HostStatusLeaveAlone ($ref: ID!, $appRef: ID!) { worker(ref: $ref, appRef: $appRef) { id leaveAlone } }`
		if got := normalizeQuery3509(c.query); got != sel {
			t.Errorf("marker selection on the wire:\n got %s\nwant %s", got, sel)
		}
	}
	if n != 5 {
		t.Fatalf("marker reads = %d, want one per worker (5)", n)
	}
	_, human, err := runStatus3509(t, ctx, cfg, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"true", "false", "unknown"} {
		if !strings.Contains(human, want) {
			t.Errorf("human status lacks %q: %s", want, human)
		}
	}
}

// Guard 2: one 5 s budget for the whole marker pass. Every read but the first
// is held longer than any test would wait: with the budget the command returns
// at about 5 s with the held rows unknown (null) and the answered row kept;
// without it the command is still waiting at the outer limit.
func TestHostStatusMarkerReadsShareOneBudget3509(t *testing.T) {
	cfg := writeHostConfig(t, statusWorkers3509)
	srv, _ := statusServer3509(t, 20*time.Second, func(ref string) string {
		if ref == "iris" {
			return `{"data":{"worker":{"id":"w1","leaveAlone":true}}}`
		}
		return ""
	})
	var d statusDoc3509
	var runErr error
	elapsed := runBounded3509(t, 12*time.Second, func() {
		d, _, runErr = runStatus3509(t, context.Background(), cfg, srv.URL, "--json")
	})
	if runErr != nil {
		t.Fatal(runErr)
	}
	if elapsed < 4*time.Second || elapsed > 8*time.Second {
		t.Fatalf("held marker reads took %s; one shared 5 s budget means about 5 s", elapsed)
	}
	want := map[string]string{"iris": "true", "dara": "null", "eli": "null", "fay": "null", "gus": "null"}
	if got := markers3509(d); !reflect.DeepEqual(got, want) {
		t.Fatalf("markers = %v, want %v (rows that did not complete are unknown)", got, want)
	}
}

// Guard 2, cancellation: a caller who gives up ends the pass at once and the
// uncompleted rows are unknown, not false.
func TestHostStatusMarkerReadsStopOnCancellation3509(t *testing.T) {
	cfg := writeHostConfig(t, statusWorkers3509)
	srv, _ := statusServer3509(t, 20*time.Second, func(ref string) string { return "" })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	var d statusDoc3509
	elapsed := runBounded3509(t, 12*time.Second, func() {
		d, _, _ = runStatus3509(t, ctx, cfg, srv.URL, "--json")
	})
	if elapsed > 3*time.Second {
		t.Fatalf("a cancelled status took %s", elapsed)
	}
	for w, m := range markers3509(d) {
		if m != "null" {
			t.Errorf("%s: a read that never completed must be unknown, got %s", w, m)
		}
	}
}

// ---- launcher-profile fixtures ----

// Status refuses a config whose launch profile cannot be built. Each refusal
// case below first proves its fixture really has the property it claims (the
// old pin edited with strings.Replace, which does nothing when the text is not
// there, so a no-op edit would have left a passing test about nothing), and a
// control shows the same config minus that defect is accepted, so the refusal is
// about the defect and not about the fixture.
func TestHostStatusLaunchProfileFixturesAreRelevant3509(t *testing.T) {
	statusErr := func(cfg string) error {
		_, err := runHostStatus(t, cfg, "--json")
		return err
	}
	t.Run("control: a complete profile is accepted", func(t *testing.T) {
		if err := statusErr(orcaWorkerConfig(t, orcaProfile, orcaTop)); err != nil {
			t.Fatalf("the control config was refused: %v", err)
		}
	})
	t.Run("no profile", func(t *testing.T) {
		cfg := orcaWorkerConfig(t, "", orcaTop)
		raw, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "launcher_profile") {
			t.Fatalf("the fixture still names a launcher_profile:\n%s", raw)
		}
		err = statusErr(cfg)
		if err == nil || !strings.Contains(err.Error(), "iris") || !strings.Contains(err.Error(), "launcher_profile") {
			t.Fatalf("got %v; want the worker and launcher_profile named", err)
		}
	})
	t.Run("a family with no launch template", func(t *testing.T) {
		// The profile and the worker both name private.a, a family no launch
		// template exists for; leaving the worker on claude would be refused for
		// a different reason (the profile's family is not the worker's).
		cfg := orcaWorkerConfig(t, "    launcher_profile: {family: private.a, mode: long, account: holger}\n", orcaTop)
		raw, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		before := string(raw)
		if n := strings.Count(before, "\n    family: claude\n"); n != 1 {
			t.Fatalf("the worker's own family line occurs %d times, want exactly 1 to edit:\n%s", n, before)
		}
		after := strings.Replace(before, "\n    family: claude\n", "\n    family: private.a\n", 1)
		if after == before || strings.Count(after, "private.a") != 2 {
			t.Fatalf("the edit did not change exactly the worker's family")
		}
		if err := os.WriteFile(cfg, []byte(after), 0o600); err != nil {
			t.Fatal(err)
		}
		err = statusErr(cfg)
		if err == nil || !strings.Contains(err.Error(), "iris") || !strings.Contains(err.Error(), "no launch template") {
			t.Fatalf("got %v; want the worker and \"no launch template\" named", err)
		}
	})
	t.Run("a profile for another family than the worker's", func(t *testing.T) {
		cfg := orcaWorkerConfig(t, "    launcher_profile: {family: codex, mode: long, account: holger}\n", orcaTop)
		raw, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "\n    family: claude\n") || !strings.Contains(string(raw), "family: codex,") {
			t.Fatalf("the fixture must have a claude worker with a codex profile:\n%s", raw)
		}
		err = statusErr(cfg)
		if err == nil || !strings.Contains(err.Error(), "iris") || !strings.Contains(err.Error(), "is not the worker's family") {
			t.Fatalf("got %v; want the worker and the family mismatch named", err)
		}
	})
}
