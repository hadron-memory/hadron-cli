package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api"
)

// cli#3505: `team host status` counts the configured workers whose
// leave-alone marker is unknown (masked by the server, a failed read, or a
// read the shared deadline cut or never started). The human output always
// carries exactly "Leave-alone markers unreadable: N"; --json carries the
// always-present integer leaveAloneUnreadableCount. A false marker is known
// and never counted. Each pin checks the human line, the JSON count and the
// worker values.

// unreadableCount3505 reads the top-level count from a --json document and
// fails when the field is absent: it must always be present, 0 included.
func unreadableCount3505(t *testing.T, raw string) int {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("not the status document: %v\n%s", err, raw)
	}
	v, ok := doc["leaveAloneUnreadableCount"]
	if !ok {
		t.Fatalf("leaveAloneUnreadableCount must always be present:\n%s", raw)
	}
	// A *int: json.Unmarshal leaves a plain int untouched on null, so a null
	// count would read as 0 and pass the count-0 pins (cli#3560 F1).
	var n *int
	if err := json.Unmarshal(v, &n); err != nil {
		t.Fatalf("leaveAloneUnreadableCount must be an integer, got %s", v)
	}
	if n == nil {
		t.Fatalf("leaveAloneUnreadableCount must be an integer, got null:\n%s", raw)
	}
	return *n
}

// summaryLines3505 returns every human line about unreadable markers, so a
// pin can require exactly one, exactly worded.
func summaryLines3505(human string) []string {
	var got []string
	for _, line := range strings.Split(human, "\n") {
		if strings.HasPrefix(line, "Leave-alone markers unreadable") {
			got = append(got, line)
		}
	}
	return got
}

func checkSummary3505(t *testing.T, human string, want int) {
	t.Helper()
	wantLine := fmt.Sprintf("Leave-alone markers unreadable: %d", want)
	if got := summaryLines3505(human); len(got) != 1 || got[0] != wantLine {
		t.Errorf("human summary = %q, want exactly one line %q\n%s", got, wantLine, human)
	}
}

// Case 1: a GraphQL error for one worker leaves its marker unknown (null) and
// counts it; the error text is never shown.
func TestHostStatusCountsAFailedMarkerRead3505(t *testing.T) {
	cfg := writeHostConfig(t, "    worktrees: [repo/iris]\n  dara:\n    family: codex\n    launch: [x]\n    worktrees: [repo/dara]\n")
	srv, _ := statusServer3509(t, time.Second, func(ref string) string {
		if ref == "dara" {
			return `{"data":null,"errors":[{"message":"forbidden-secret-detail"}]}`
		}
		return `{"data":{"worker":{"id":"w1","leaveAlone":true}}}`
	})
	d, raw, err := runStatus3509(t, context.Background(), cfg, srv.URL, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if m := markers3509(d); m["dara"] != "null" || m["iris"] != "true" {
		t.Fatalf("markers = %v, want dara null and iris true", m)
	}
	if n := unreadableCount3505(t, raw); n != 1 {
		t.Errorf("leaveAloneUnreadableCount = %d, want 1\n%s", n, raw)
	}
	_, human, err := runStatus3509(t, context.Background(), cfg, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	checkSummary3505(t, human, 1)
	if strings.Contains(human+raw, "forbidden-secret-detail") {
		t.Errorf("server error text must not be shown:\n%s\n%s", human, raw)
	}
}

// Case 2: a false marker is known: it stays false and is not counted.
func TestHostStatusDoesNotCountAFalseMarker3505(t *testing.T) {
	cfg := writeHostConfig(t, "    worktrees: [repo/iris]\n  dara:\n    family: codex\n    launch: [x]\n    worktrees: [repo/dara]\n")
	srv, _ := statusServer3509(t, time.Second, func(ref string) string {
		if ref == "dara" {
			return `{"data":{"worker":{"id":"w2","leaveAlone":false}}}`
		}
		return `{"data":{"worker":{"id":"w1","leaveAlone":true}}}`
	})
	d, raw, err := runStatus3509(t, context.Background(), cfg, srv.URL, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if m := markers3509(d); m["dara"] != "false" || m["iris"] != "true" {
		t.Fatalf("markers = %v, want dara false and iris true", m)
	}
	if n := unreadableCount3505(t, raw); n != 0 {
		t.Errorf("leaveAloneUnreadableCount = %d, want 0 (false is known)\n%s", n, raw)
	}
	_, human, err := runStatus3509(t, context.Background(), cfg, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	checkSummary3505(t, human, 0)
}

// Case 3: delayed reads exhaust the one shared deadline. 40 held workers are
// more than two rounds of the 16-read pool, so a separate deadline per worker
// would take three rounds (about 15 s); the shared one ends near 5 s. Every
// read that did not complete, in flight or never started, is unknown and
// counted; the answered worker is known.
func TestHostStatusCountsMarkersTheDeadlineCut3505(t *testing.T) {
	var extra strings.Builder
	extra.WriteString("    worktrees: [repo/iris]\n")
	const held = 40
	for i := 0; i < held; i++ {
		fmt.Fprintf(&extra, "  slow%02d:\n    family: codex\n    launch: [x]\n    worktrees: [repo/slow%02d]\n", i, i)
	}
	cfg := writeHostConfig(t, extra.String())
	// One server per run (cli#3560 F2): the two runs go concurrently, so a
	// shared request log would mix their reads and either run's could satisfy
	// or break the bounds below. Same 20 s hold, same answers.
	answer := func(ref string) string {
		if ref == "iris" {
			return `{"data":{"worker":{"id":"w1","leaveAlone":true}}}`
		}
		return ""
	}
	humanSrv, _ := statusServer3509(t, 20*time.Second, answer)
	jsonSrv, jsonCalls := statusServer3509(t, 20*time.Second, answer)
	var (
		d      statusDoc3509
		raw    string
		human  string
		jErr   error
		hErr   error
		hDone  = make(chan struct{})
		hStart = time.Now()
	)
	// The human run goes alongside the JSON one, so the pin costs one
	// deadline, not two.
	go func() {
		defer close(hDone)
		_, human, hErr = runStatus3509(t, context.Background(), cfg, humanSrv.URL)
	}()
	elapsed := runBounded3509(t, 12*time.Second, func() {
		d, raw, jErr = runStatus3509(t, context.Background(), cfg, jsonSrv.URL, "--json")
	})
	select {
	case <-hDone:
	case <-time.After(12*time.Second - time.Since(hStart)):
		t.Fatal("the human status run was not bounded by the shared deadline")
	}
	if jErr != nil || hErr != nil {
		t.Fatalf("json err %v, human err %v", jErr, hErr)
	}
	if elapsed > 9*time.Second {
		t.Fatalf("held marker reads took %s; one shared 5 s deadline means about 5 s", elapsed)
	}
	m := markers3509(d)
	if m["iris"] != "true" {
		t.Errorf("the answered worker must stay known, got %v", m["iris"])
	}
	unknown := 0
	for w, v := range m {
		if w != "iris" && v != "null" {
			t.Errorf("%s: a read that did not complete must be unknown, got %s", w, v)
		}
		if v == "null" {
			unknown++
		}
	}
	if unknown != held {
		t.Fatalf("unknown markers = %d, want %d", unknown, held)
	}
	if n := unreadableCount3505(t, raw); n != held {
		t.Errorf("leaveAloneUnreadableCount = %d, want %d (the number unknown)", n, held)
	}
	checkSummary3505(t, human, held)

	// Coverage of both cut kinds, on the --json run's own log. Marker reads
	// are the calls that are not HostRegistrations. At least 16: a full pool
	// round was dispatched, so reads were cut in flight (a pool lowered to one
	// slot sends about 2). Fewer than 40: held workers were never started (a
	// pool raised to every worker sends all 41). One run alone gives about 17.
	reads := 0
	for _, c := range jsonCalls() {
		if c.op != "HostRegistrations" {
			reads++
		}
	}
	if reads < 16 {
		t.Errorf("marker reads = %d, want at least 16: a full pool round must be cut in flight", reads)
	}
	if reads >= held {
		t.Errorf("marker reads = %d, want fewer than %d: held workers must go unstarted", reads, held)
	}
}

// Case 4: with a worker session available, every marker read goes out with the
// configured host key and no X-Hadron-Session; a known marker is not counted.
func TestHostStatusCountWithHostKeyOnly3505(t *testing.T) {
	cfg := writeHostConfig(t, "    worktrees: [repo/iris]\n  dara:\n    family: codex\n    launch: [x]\n    worktrees: [repo/dara]\n")
	srv, calls := statusServer3509(t, time.Second, func(ref string) string {
		if ref == "dara" {
			return `{"data":{"worker":{"id":"w2","leaveAlone":null}}}`
		}
		return `{"data":{"worker":{"id":"w1","leaveAlone":true}}}`
	})
	ctx := api.WithSession(context.Background(), "s-worker-available")
	d, raw, err := runStatus3509(t, ctx, cfg, srv.URL, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if m := markers3509(d); m["iris"] != "true" || m["dara"] != "null" {
		t.Fatalf("markers = %v, want iris true and dara null (masked)", m)
	}
	if n := unreadableCount3505(t, raw); n != 1 {
		t.Errorf("leaveAloneUnreadableCount = %d, want 1 (only the masked marker)\n%s", n, raw)
	}
	_, human, err := runStatus3509(t, ctx, cfg, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	checkSummary3505(t, human, 1)
	reads := 0
	for _, c := range calls() {
		if c.op != "HostStatusLeaveAlone" {
			continue
		}
		reads++
		if c.auth != "Bearer hk_host_key" {
			t.Errorf("marker read for %v did not use the host key: %q", c.vars["ref"], c.auth)
		}
		if c.session != "" {
			t.Errorf("marker read for %v carried X-Hadron-Session %q", c.vars["ref"], c.session)
		}
	}
	if reads != 4 {
		t.Errorf("marker reads = %d, want 4 (two workers, two runs)", reads)
	}
}
