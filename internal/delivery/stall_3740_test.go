package delivery

// hadron-cli#3740: verify-then-wake. The acceptance rows, at the
// deliverer: one check per alarm, typed only into an empty idle input past
// the window, every held outcome recorded once and never retried, nothing
// sent to the server, and no terminal text in a record.

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
)

const stallWindow = 10 * time.Minute

// quietFor stamps the terminal's last output d before now.
func (h *harness) quietFor(d time.Duration) {
	h.orca.terms[0].LastOutputAt = strconv.FormatInt(h.now.Add(-d).UnixMilli(), 10)
}

func (h *harness) verifyStall(alarm string, exempt bool) StallResult {
	h.t.Helper()
	res, err := h.d.VerifyStall(context.Background(), StallCheck{AlarmEventID: alarm, Window: stallWindow, Exempt: exempt}, h.r)
	if err != nil {
		h.t.Fatalf("VerifyStall: %v", err)
	}
	return res
}

func (h *harness) wantVerdict(res StallResult, want StallVerdict, repeat bool) {
	h.t.Helper()
	if res.Verdict != want || res.Repeat != repeat {
		h.t.Fatalf("result %+v, want %s (repeat %v)", res, want, repeat)
	}
}

func (h *harness) wantStallRecord(want StallVerdict) StallRecord {
	h.t.Helper()
	rec, ok, err := h.d.StallRecords.Get(workerID, "alarm-1")
	if err != nil || !ok || rec.Verdict != string(want) {
		h.t.Fatalf("record %+v (present %v, err %v), want %s", rec, ok, err, want)
	}
	return rec
}

// The verify path talks to no server: no ack, no hold report.
func (h *harness) wantNothingReported() {
	h.t.Helper()
	if len(h.server.acks) != 0 || len(h.server.holds) != 0 {
		h.t.Fatalf("server calls: acks %+v holds %+v", h.server.acks, h.server.holds)
	}
}

func TestStallRecentActivityIsNotStalled3740(t *testing.T) {
	h := newHarness(t)
	h.quietFor(2 * time.Minute)
	h.wantVerdict(h.verifyStall("alarm-1", false), StallNotStalled, false)
	h.wantNoSend()
	rec := h.wantStallRecord(StallNotStalled)
	if rec.IdleSeconds != 120 {
		t.Fatalf("idle seconds %d, want 120", rec.IdleSeconds)
	}
	h.wantNothingReported()
}

func TestStallIdlePastTheWindowIsWokenOnce3740(t *testing.T) {
	h := newHarness(t)
	h.quietFor(20 * time.Minute)
	h.wantVerdict(h.verifyStall("alarm-1", false), StallWoken, false)
	if len(h.orca.sends) != 1 || h.orca.sends[0].text != StallWakeText || h.orca.sends[0].opts != (orcaterm.SendOptions{}) {
		t.Fatalf("sends %+v, want exactly the stall line", h.orca.sends)
	}
	if rec := h.wantStallRecord(StallWoken); rec.IdleSeconds != 1200 {
		t.Fatalf("idle seconds %d, want 1200", rec.IdleSeconds)
	}
	// A second pass over the same alarm sends nothing.
	h.wantVerdict(h.verifyStall("alarm-1", false), StallWoken, true)
	if len(h.orca.sends) != 1 {
		t.Fatalf("retyped: %+v", h.orca.sends)
	}
	h.wantNothingReported()
}

func TestStallWakeTextIsOneFixedLine3740(t *testing.T) {
	if StallWakeText != "[hadron task] Your stall alarm was checked: you look idle. Continue your task or record progress." {
		t.Fatalf("wake text %q", StallWakeText)
	}
	if strings.ContainsAny(StallWakeText, "\n\r") || len(StallWakeText) > MaxWakeRunes {
		t.Fatal("the wake is one short line")
	}
}

func TestStallHeldOutcomesAreRecordedOnceNeverRetried3740(t *testing.T) {
	cases := []struct {
		name  string
		setup func(h *harness)
		want  StallVerdict
	}{
		{"busy", func(h *harness) { h.orca.screens["term_j"] = []*orcaterm.Screen{screen(claudeBusy)} }, StallHeldBusy},
		{"draft", func(h *harness) {
			h.orca.screens["term_j"] = []*orcaterm.Screen{screen([]string{"⏺ Done.", rule, "❯ half a reply", rule, claudeHint})}
		}, StallHeldDraft},
		{"own leftover", func(h *harness) {
			h.orca.screens["term_j"] = []*orcaterm.Screen{screen([]string{"⏺ Done.", rule, "❯ " + TaskPrefix + " assigned: x", rule, claudeHint})}
		}, StallHeldDraft},
		{"unreadable screen", func(h *harness) { h.orca.screens["term_j"] = nil }, StallHeldUnknown},
		{"no terminal", func(h *harness) { h.orca.terms = nil }, StallHeldUnknown},
		{"bound to another worker", func(h *harness) { h.bound[h.tree] = "w-other" }, StallHeldUnknown},
		{"no output stamp", func(h *harness) { h.orca.terms[0].LastOutputAt = "" }, StallHeldUnknown},
		{"send not accepted", func(h *harness) { h.orca.receipts = []orcaterm.Receipt{{Accepted: false}} }, StallHeldUnconfirmed},
		{"submission not proven", func(h *harness) {
			h.orca.receipts = []orcaterm.Receipt{{Accepted: true, TurnStarted: false}}
			h.orca.screens["term_j"] = []*orcaterm.Screen{screen(claudeIdle), screen([]string{rule, "❯ " + StallWakeText, rule, claudeHint})}
		}, StallHeldUnconfirmed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.quietFor(30 * time.Minute)
			c.setup(h)
			h.wantVerdict(h.verifyStall("alarm-1", false), c.want, false)
			sends := len(h.orca.sends)
			if c.want != StallHeldUnconfirmed && sends != 0 {
				t.Fatalf("typed on %s: %+v", c.want, h.orca.sends)
			}
			for _, s := range h.orca.sends {
				if s.text != StallWakeText || s.opts.NoEnter || s.opts.EnterOnly {
					t.Fatalf("a draft is never cleared or resent: %+v", s)
				}
			}
			h.wantStallRecord(c.want)
			// Whatever the screen shows next, the alarm is never retried.
			h.orca.screens["term_j"] = []*orcaterm.Screen{screen(claudeIdle)}
			h.orca.receipts = nil
			h.wantVerdict(h.verifyStall("alarm-1", false), c.want, true)
			if len(h.orca.sends) != sends {
				t.Fatalf("retried: %+v", h.orca.sends)
			}
			h.wantNothingReported()
		})
	}
}

func TestStallExemptWorkerIsSkippedUnread3740(t *testing.T) {
	h := newHarness(t)
	h.quietFor(30 * time.Minute)
	h.wantVerdict(h.verifyStall("alarm-1", true), StallSkippedExempt, false)
	h.wantNoSend()
	if n := h.orca.reads["term_j"]; n != 0 {
		t.Fatalf("an exempt worker's screen was read %d time(s)", n)
	}
	h.wantStallRecord(StallSkippedExempt)
	h.wantNothingReported()
}

// A crash between the send and its verdict leaves SENDING: the next pass
// reads it as unconfirmed and types nothing.
func TestStallInterruptedSendIsNeverRetyped3740(t *testing.T) {
	h := newHarness(t)
	h.quietFor(30 * time.Minute)
	if err := h.d.StallRecords.Put(StallRecord{WorkerID: workerID, AlarmEventID: "alarm-1", Verdict: stallSending, At: h.now}); err != nil {
		t.Fatal(err)
	}
	h.wantVerdict(h.verifyStall("alarm-1", false), StallHeldUnconfirmed, true)
	h.wantNoSend()
}

// Each alarm is its own check: a new alarm for the same worker is verified.
func TestStallANewAlarmIsCheckedAgain3740(t *testing.T) {
	h := newHarness(t)
	h.quietFor(30 * time.Minute)
	h.wantVerdict(h.verifyStall("alarm-1", false), StallWoken, false)
	h.wantVerdict(h.verifyStall("alarm-2", false), StallWoken, false)
	if len(h.orca.sends) != 2 {
		t.Fatalf("sends %+v", h.orca.sends)
	}
}

// A record holds codes and numbers only: no screen text, no wake text.
func TestStallRecordHoldsNoTerminalText3740(t *testing.T) {
	h := newHarness(t)
	h.quietFor(30 * time.Minute)
	h.orca.screens["term_j"] = []*orcaterm.Screen{screen([]string{"⏺ secret-output", rule, "❯ secret-draft", rule, claudeHint})}
	h.verifyStall("alarm-1", false)
	files, _ := filepath.Glob(filepath.Join(StallRecordsDir(h.state), workerID, "*.json"))
	if len(files) != 1 {
		t.Fatalf("records %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if s := string(data); strings.Contains(s, "secret") || strings.Contains(s, "stall alarm was checked") {
		t.Fatalf("record carries text: %s", s)
	}
	if fi, _ := os.Stat(files[0]); fi.Mode().Perm() != 0o600 {
		t.Fatalf("record mode %v", fi.Mode().Perm())
	}
}

func TestOutputStamp3740(t *testing.T) {
	at := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	for in, ok := range map[string]bool{strconv.FormatInt(at.UnixMilli(), 10): true, "1765177200000.5": true, "": false, "soon": false, "-5": false, "0": false} {
		if _, got := outputStamp(in); got != ok {
			t.Fatalf("outputStamp(%q) ok %v, want %v", in, got, ok)
		}
	}
}

// The SENDING record is on disk before the line goes out, so a process that
// dies mid-send leaves a record the next pass will not retype over.
func TestStallIsRecordedBeforeItIsSent3740(t *testing.T) {
	h := newHarness(t)
	h.quietFor(30 * time.Minute)
	var atSend string
	h.orca.onSend = func() {
		rec, ok, err := h.d.StallRecords.Get(workerID, "alarm-1")
		if err == nil && ok {
			atSend = rec.Verdict
		}
	}
	h.wantVerdict(h.verifyStall("alarm-1", false), StallWoken, false)
	if atSend != stallSending {
		t.Fatalf("record at send time %q, want %s", atSend, stallSending)
	}
}
