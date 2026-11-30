package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3073 (billing B3): `billing correct-costs` over correctUsageCosts, the
// correction beside cost on `billing spend`, `usage events` and `run`, and the
// CREDITS_EXHAUSTED refusal of a run launch. Synthetic transport only.

// dropConnection3073 makes the fake close the connection without answering: the
// outcome of that call is unknown to the client.
const dropConnection3073 = "drop"

// queue3073 serves the answers in order and records every request body. Each
// answer is CLAIMED under the lock before it is written (cli#976).
type queue3073 struct {
	mu       sync.Mutex
	answers  []string
	requests []map[string]any
}

func (q *queue3073) serve(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/capabilities" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		q.mu.Lock()
		n := len(q.requests)
		q.requests = append(q.requests, req)
		answer := ""
		if n < len(q.answers) {
			answer = q.answers[n]
		}
		q.mu.Unlock()
		switch answer {
		case "":
			// Past the queue: refuse in words so a runaway loop ends.
			_, _ = w.Write([]byte(`{"errors":[{"message":"fake queue exhausted","extensions":{"code":"BAD_USER_INPUT"}}]}`))
		case dropConnection3073:
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			_ = conn.Close()
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(answer))
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (q *queue3073) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.requests)
}

func corrected3073(corrected, remaining string) string {
	return `{"data":{"correctUsageCosts":{"corrected":` + corrected + `,"remaining":` + remaining + `}}}`
}

func run3073(t *testing.T, q *queue3073, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	url := q.serve(t)
	f, out := testFactory(t)
	errOut := &strings.Builder{}
	f.IOStreams.ErrOut = errOut
	root := NewRootCmd(f)
	root.SetArgs(append(args, "--server", url))
	if err := root.Execute(); err != nil {
		code = renderError(f, err)
	}
	return out.String(), errOut.String(), code
}

func correctArgs3073(extra ...string) []string {
	return append([]string{"billing", "correct-costs", "--wrong", "row-wrong", "--corrected", "row-right", "--reason", "mistyped rate"}, extra...)
}

func TestBillingCorrectCostsRepeatsUntilNothingRemains(t *testing.T) {
	q := &queue3073{answers: []string{corrected3073("1000", "5"), corrected3073("5", "0")}}
	out, stderr, code := run3073(t, q, correctArgs3073("--yes", "--json")...)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if q.count() != 2 {
		t.Fatalf("want exactly 2 requests, got %d", q.count())
	}
	want := map[string]any{"wrongPriceRowId": "row-wrong", "correctedPriceRowId": "row-right", "reason": "mistyped rate"}
	for i, req := range q.requests {
		in, _ := req["variables"].(map[string]any)["input"].(map[string]any)
		got, _ := json.Marshal(in)
		wanted, _ := json.Marshal(want)
		if string(got) != string(wanted) {
			t.Errorf("request %d input (limit omitted without --batch): want %s, got %s", i+1, wanted, got)
		}
	}
	golden := `{"wrongPriceRowId":"row-wrong","correctedPriceRowId":"row-right","corrected":1005,"remaining":0,"calls":2}`
	if got := compactJSON3071(t, out); got != golden {
		t.Errorf("--json\nwant %s\ngot  %s", golden, got)
	}
	for _, line := range []string{"call 1: 1000 corrected, 5 remaining", "call 2: 5 corrected, 0 remaining"} {
		if !strings.Contains(stderr, line) {
			t.Errorf("stderr lacks %q:\n%s", line, stderr)
		}
	}
	if strings.Contains(stderr, "no unit was corrected") {
		t.Errorf("the nothing-selected note belongs to a first answer of zero only:\n%s", stderr)
	}
}

func TestBillingCorrectCostsHumanResult(t *testing.T) {
	q := &queue3073{answers: []string{corrected3073("3", "0")}}
	out, stderr, code := run3073(t, q, correctArgs3073("--yes")...)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := "Corrected 3 usage units from price row row-wrong to row-right in 1 call(s); 0 remaining\n"
	if out != want {
		t.Errorf("stdout\nwant %q\ngot  %q", want, out)
	}
}

func TestBillingCorrectCostsBatchIsPassedThrough(t *testing.T) {
	for _, batch := range []string{"200", "0"} { // the server owns the 1..1000 range
		q := &queue3073{answers: []string{corrected3073("1", "0")}}
		_, stderr, code := run3073(t, q, correctArgs3073("--batch", batch, "--yes", "--json")...)
		if code != 0 || q.count() != 1 {
			t.Fatalf("--batch %s: exit %d, %d requests: %s", batch, code, q.count(), stderr)
		}
		in := q.requests[0]["variables"].(map[string]any)["input"].(map[string]any)
		got, _ := json.Marshal(in["limit"])
		if string(got) != batch {
			t.Errorf("--batch %s: limit = %s", batch, got)
		}
	}
}

func TestBillingCorrectCostsStopsWhenACallCorrectsNothing(t *testing.T) {
	q := &queue3073{answers: []string{corrected3073("0", "3"), corrected3073("0", "3")}}
	out, stderr, code := run3073(t, q, correctArgs3073("--yes", "--json")...)
	if code != exitcode.Error {
		t.Fatalf("want exit %d, got %d: %s", exitcode.Error, code, stderr)
	}
	if q.count() != 1 {
		t.Errorf("no further request after a call that corrects nothing, got %d", q.count())
	}
	// With --json the failure envelope carries the message.
	if !strings.Contains(out+stderr, "corrected nothing while 3 units remain") {
		t.Errorf("the failure must say why it stopped:\n%s%s", out, stderr)
	}
	if strings.Contains(out, `"calls"`) {
		t.Errorf("no result object on a failed run: %s", out)
	}
}

func TestBillingCorrectCostsFirstAnswerOfZeroNamesBothCases(t *testing.T) {
	q := &queue3073{answers: []string{corrected3073("0", "0")}}
	out, stderr, code := run3073(t, q, correctArgs3073("--yes", "--json")...)
	if code != 0 || q.count() != 1 {
		t.Fatalf("exit %d, %d requests: %s", code, q.count(), stderr)
	}
	note := "note: no unit was corrected: either no unit is priced from the wrong row now (none used it, or all are already corrected), " +
		"or the units that used it were recorded before price rows were recorded on units, which cannot be corrected\n"
	if !strings.Contains(stderr, note) {
		t.Errorf("stderr lacks the note:\n%s", stderr)
	}
	golden := `{"wrongPriceRowId":"row-wrong","correctedPriceRowId":"row-right","corrected":0,"remaining":0,"calls":1}`
	if got := compactJSON3071(t, out); got != golden {
		t.Errorf("--json\nwant %s\ngot  %s", golden, got)
	}
}

func TestBillingCorrectCostsRequiredFlagsAndConfirmation(t *testing.T) {
	full := []string{"--wrong", "a", "--corrected", "b", "--reason", "r"}
	type refusal struct {
		flags []string
		says  string
	}
	cases := map[string]refusal{"no --yes off a terminal": {full, "--yes"}}
	for i, name := range []string{"wrong", "corrected", "reason"} {
		says := "--" + name + " is required and must not be empty"
		absent := append(append([]string{}, full[:2*i]...), full[2*i+2:]...)
		cases["absent --"+name] = refusal{append(absent, "--yes"), says}
		empty := append([]string{}, full...)
		empty[2*i+1] = ""
		cases["empty --"+name] = refusal{append(empty, "--yes"), says}
	}
	for name, c := range cases {
		q := &queue3073{answers: []string{corrected3073("1", "0")}}
		_, stderr, code := run3073(t, q, append([]string{"billing", "correct-costs"}, c.flags...)...)
		if code != exitcode.Usage || q.count() != 0 {
			t.Errorf("%s: want exit %d and no request, got %d and %d: %s", name, exitcode.Usage, code, q.count(), stderr)
		}
		if !strings.Contains(stderr, c.says) {
			t.Errorf("%s: the refusal must say %q: %s", name, c.says, stderr)
		}
	}
}

func TestBillingCorrectCostsAsksOnceBeforeTheFirstCall(t *testing.T) {
	long := "row-" + strings.Repeat("x", 120) + "-end"
	args := []string{"billing", "correct-costs", "--wrong", long, "--corrected", "row-right", "--reason", "mistyped rate"}
	for answer, wantRequests := range map[string]int{"n\n": 0, "y\n": 2} {
		q := &queue3073{answers: []string{corrected3073("1000", "5"), corrected3073("5", "0")}}
		url := q.serve(t)
		f, _, errOut := testFactoryTTY(t, answer)
		root := NewRootCmd(f)
		root.SetArgs(append(append([]string{}, args...), "--server", url))
		err := root.Execute()
		if (err == nil) != (wantRequests > 0) || q.count() != wantRequests {
			t.Errorf("answer %q: err %v, %d requests, want %d", answer, err, q.count(), wantRequests)
		}
		prompt := errOut.String()
		if n := strings.Count(prompt, "(y/N)"); n != 1 {
			t.Errorf("answer %q: want one prompt, got %d:\n%s", answer, n, prompt)
		}
		for _, part := range []string{long, "row-right", "mistyped rate"} {
			if !strings.Contains(prompt, part) {
				t.Errorf("the prompt must show %q untruncated:\n%s", part, prompt)
			}
		}
	}
}

func TestBillingCorrectCostsLeavesEqualRowsToTheServer(t *testing.T) {
	q := &queue3073{answers: []string{`{"errors":[{"message":"The corrected price row must differ from the wrong one.","extensions":{"code":"BAD_USER_INPUT"}}]}`}}
	_, stderr, code := run3073(t, q, "billing", "correct-costs", "--wrong", "same", "--corrected", "same", "--reason", "r", "--yes")
	if code != exitcode.Usage || q.count() != 1 {
		t.Fatalf("want exit %d after one request, got %d after %d", exitcode.Usage, code, q.count())
	}
	if !strings.Contains(stderr, "must differ from the wrong one") {
		t.Errorf("the server's message passes through:\n%s", stderr)
	}
}

func TestBillingCorrectCostsForbidden(t *testing.T) {
	q := &queue3073{answers: []string{`{"errors":[{"message":"Forbidden","extensions":{"code":"FORBIDDEN"}}]}`}}
	_, stderr, code := run3073(t, q, correctArgs3073("--yes")...)
	if code != exitcode.Forbidden || q.count() != 1 {
		t.Fatalf("want exit %d after one request, got %d after %d: %s", exitcode.Forbidden, code, q.count(), stderr)
	}
}

func TestBillingCorrectCostsTransportFailureMidLoopIsNotRetried(t *testing.T) {
	q := &queue3073{answers: []string{corrected3073("1000", "5"), dropConnection3073, corrected3073("5", "0")}}
	out, stderr, code := run3073(t, q, correctArgs3073("--yes", "--json")...)
	if code != exitcode.Unavailable {
		t.Fatalf("want exit %d, got %d: %s", exitcode.Unavailable, code, stderr)
	}
	if q.count() != 2 {
		t.Errorf("a failed write is not retried: want 2 requests, got %d", q.count())
	}
	want := "stopped: 1000 units confirmed corrected in 1 answered call(s), 5 remaining at the last answer"
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr lacks the totals reached so far %q:\n%s", want, stderr)
	}
	if strings.Contains(out, `"calls"`) {
		t.Errorf("no result object on a failed run: %s", out)
	}
}

func TestBillingCorrectCostsFirstCallFailureReportsNoRemaining(t *testing.T) {
	q := &queue3073{answers: []string{dropConnection3073}}
	_, stderr, code := run3073(t, q, correctArgs3073("--yes")...)
	if code != exitcode.Unavailable || q.count() != 1 {
		t.Fatalf("want exit %d after one request, got %d after %d: %s", exitcode.Unavailable, code, q.count(), stderr)
	}
	if !strings.Contains(stderr, "stopped: 0 units confirmed corrected in 0 answered call(s)\n") {
		t.Errorf("with no answered call there is no remaining figure to report:\n%s", stderr)
	}
}

func TestBillingSpendShowsTheCorrection3073(t *testing.T) {
	rows := `{"key":"a","events":2,"tokensIn":"1","tokensOut":"2","costMicroCents":"500","correctionMicroCents":"-9007199254740993","unpricedEvents":0,"chargedMicroCents":"10"}`
	out, _, err := runBilling(t, spendResponse(rows, "false", "1"), spendArgs("--json")...)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if got := compactJSON3071(t, out); !strings.Contains(got, `"costMicroCents":"500","correctionMicroCents":"-9007199254740993",`) {
		t.Errorf("--json carries the server's signed string beside cost: %s", got)
	}
	table, _, err := runBilling(t, spendResponse(rows, "false", "1"), spendArgs()...)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(table), "\n")
	if len(lines) != 3 {
		t.Fatalf("table:\n%s", table)
	}
	if header := strings.Join(strings.Fields(lines[1]), " "); !strings.Contains(header, "COST CORRECTION UNPRICED") {
		t.Errorf("header: %s", header)
	}
	if row := strings.Join(strings.Fields(lines[2]), " "); !strings.Contains(row, "500 -9007199254740993 0 10") {
		t.Errorf("row: %s", row)
	}
}

func TestUsageEventsShowTheCorrectedCost3073(t *testing.T) {
	event := func(id, corrected string) string {
		return `{"id":"` + id + `","type":"app-run","createdAt":"2026-10-23T00:00:00Z","memoryId":null,"nodeLoc":null,"provider":"p","model":"m","keyOwnerType":null,"tokensIn":1,"tokensOut":2,"costMicroCents":"500","correctedCostMicroCents":` + corrected + `}`
	}
	response := `{"data":{"usageEventsPage":{"total":2,"hasMore":false,"items":[` + event("e1", `"300"`) + `,` + event("e2", `null`) + `]}}}`
	for _, extra := range [][]string{nil, {"--app-key", "k1"}} {
		out, stderr, code, _ := usage65Run(t, response, append([]string{"usage", "events", "--json"}, extra...)...)
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		got := compactJSON3071(t, out)
		for _, want := range []string{`"costMicroCents":"500","correctedCostMicroCents":"300"}`, `"costMicroCents":"500","correctedCostMicroCents":null}`} {
			if !strings.Contains(got, want) {
				t.Errorf("%v: --json lacks %s: %s", extra, want, got)
			}
		}
	}
	table, stderr, code, _ := usage65Run(t, response, "usage", "events")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	lines := strings.Split(strings.TrimSpace(table), "\n")
	if len(lines) != 3 || !strings.Contains(strings.Join(strings.Fields(lines[0]), " "), "COST (micro-cents) CORRECTED COST") {
		t.Fatalf("table:\n%s", table)
	}
	for i, want := range []string{"500 300", "500 —"} {
		if row := strings.Join(strings.Fields(lines[i+1]), " "); !strings.HasSuffix(row, want) {
			t.Errorf("row %d must end %q: %s", i+1, want, row)
		}
	}
}

func TestRunShowsTheCorrectedCost3073(t *testing.T) {
	corrected := runWith(`"costMicroCents":"1050000","correctedCostMicroCents":"700000"`)
	if m := runGetJSON(t, corrected); string(m["correctedCostMicroCents"]) != `"700000"` || string(m["costMicroCents"]) != `"1050000"` {
		t.Errorf("--json: cost %s corrected %s", m["costMicroCents"], m["correctedCostMicroCents"])
	}
	plain := runWith(`"costMicroCents":"1050000","correctedCostMicroCents":null`)
	if m := runGetJSON(t, plain); string(m["correctedCostMicroCents"]) != `null` {
		t.Errorf("never corrected is null, got %q", m["correctedCostMicroCents"])
	}
	want := "cost $0.0105 (1050000 micro-cents)  corrected cost $0.007 (700000 micro-cents)\n"
	if h := runGetHuman(t, corrected); !strings.Contains(h, want) {
		t.Errorf("detail shows the original first, the correction beside it:\n%s", h)
	}
	if h := runGetHuman(t, plain); strings.Contains(h, "corrected cost") {
		t.Errorf("an uncorrected run's detail names no correction:\n%s", h)
	}

	rows := strings.Replace(corrected, `"id":"run1"`, `"id":"runfix"`, 1) + `,` + strings.Replace(plain, `"id":"run1"`, `"id":"runsame"`, 1)
	out, _, err := runBilling(t, map[string]string{"AppRuns": `{"data":{"appRuns":{"total":2,"items":[` + rows + `]}}}`}, "run", "ls", "--app", "acme.com:app")
	if err != nil {
		t.Fatalf("run ls: %v", err)
	}
	var header, fixed, same string
	for _, l := range strings.Split(out, "\n") {
		l = strings.Join(strings.Fields(l), " ")
		switch {
		case strings.HasPrefix(l, "ID "):
			header = l
		case strings.HasPrefix(l, "runfix "):
			fixed = l
		case strings.HasPrefix(l, "runsame "):
			same = l
		}
	}
	if !strings.Contains(header, "COST CORRECTED COST REASON") {
		t.Errorf("header: %s", header)
	}
	if !strings.Contains(fixed, "$0.0105 $0.007 ") {
		t.Errorf("corrected row: %s", fixed)
	}
	if !strings.Contains(same, "$0.0105 — ") {
		t.Errorf("uncorrected row: %s", same)
	}
}

// Green on main through the _EXHAUSTED suffix rule: a guard pin.
func TestRunTriggerCreditsExhaustedIsAStateConflict3073(t *testing.T) {
	message := "This run cannot start: no AI credit is left."
	q := &queue3073{answers: []string{`{"errors":[{"message":"` + message + `","extensions":{"code":"CREDITS_EXHAUSTED"}}]}`}}
	_, stderr, code := run3073(t, q, "run", "trigger", "--app", "acme.com:app", "--entry", "hrn:node:acme.com:kb:tasks:t")
	if code != exitcode.Conflict || q.count() != 1 {
		t.Fatalf("want exit %d after one request, got %d after %d: %s", exitcode.Conflict, code, q.count(), stderr)
	}
	if !strings.Contains(stderr, message) {
		t.Errorf("the server's message prints unchanged:\n%s", stderr)
	}
}

// The usage events help must name the glyph the table really prints for a
// missing value: the em dash, in every column that has one.
func TestUsageEventsHelpNamesThePrintedDash3073(t *testing.T) {
	out, stderr, code, _ := usage65Run(t, `{}`, "usage", "events", "--help")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	help := strings.Join(strings.Fields(out), " ")
	if want := `a "—" under MEMORY ID, LOC, PROVIDER or MODEL means the event has none`; !strings.Contains(help, want) {
		t.Errorf("help lacks %q:\n%s", want, out)
	}
	if strings.Contains(help, `"-"`) {
		t.Errorf("help names an ASCII dash the table never prints:\n%s", out)
	}
}

func TestBillingCorrectCostsNullResultIsAnUnknownOutcome3073(t *testing.T) {
	q := &queue3073{answers: []string{corrected3073("1000", "5"), `{"data":{"correctUsageCosts":null}}`}}
	out, stderr, code := run3073(t, q, correctArgs3073("--yes", "--json")...)
	if code != exitcode.Error || q.count() != 2 {
		t.Fatalf("want exit %d after two requests, got %d after %d: %s", exitcode.Error, code, q.count(), stderr)
	}
	if !strings.Contains(out+stderr, "whether that call was applied is unknown") {
		t.Errorf("the failure must say the outcome is unknown:\n%s%s", out, stderr)
	}
	if want := "stopped: 1000 units confirmed corrected in 1 answered call(s), 5 remaining at the last answer"; !strings.Contains(stderr, want) {
		t.Errorf("stderr lacks the totals reached so far %q:\n%s", want, stderr)
	}
	if strings.Contains(out, `"calls"`) {
		t.Errorf("no result object on a failed run: %s", out)
	}
}
