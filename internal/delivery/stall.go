package delivery

// Verify-then-wake (hadron-cli#3740): a stall or dark-worker alarm for a
// worker this host holds is checked against that worker's own terminal
// before anything is typed into it. Holger, 2026-12-08, on
// hadron-server#6057: "Most stall warnings are false positives, so the CLI
// first needs to investigate and verify that the worker is actually
// stalled. Then do the wake."
//
// The alarm still reaches the owner chain unchanged (cor:agt:050:19); this
// wake goes to the stalled worker itself, in addition. It is typed only
// into an empty, idle input (cor:agt:100:05): a draft is a hold, never
// cleared and resent. Every outcome is recorded once, on this host only,
// and nothing is ever typed twice for one alarm: a held or unconfirmed
// verdict is final for that alarm. A verdict holds codes and numbers only,
// never terminal text. Nothing here posts anywhere, and a NOT_STALLED
// verdict writes nothing to the worker's state on the server (it never
// clears an UNAVAILABLE mark, cor:agt:060:07, :11; cor:agt:070:04).

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
)

// StallVerdict is one closed verdict of a verify-then-wake check.
type StallVerdict string

const (
	// StallNotStalled: idle at an empty prompt, but the terminal showed
	// output within the window. Nothing is typed.
	StallNotStalled StallVerdict = "NOT_STALLED"
	// StallWoken: idle at an empty prompt past the window; the wake line
	// was typed and its submission confirmed.
	StallWoken StallVerdict = "WOKEN"
	// StallHeldBusy: a turn is in progress (team push exit 10).
	StallHeldBusy StallVerdict = "HELD_BUSY"
	// StallHeldUnknown: the terminal or its state could not be identified
	// (team push exit 11).
	StallHeldUnknown StallVerdict = "HELD_UNKNOWN"
	// StallHeldDraft: the input holds text. It is never cleared and resent
	// (team push's exit 9 path is never used).
	StallHeldDraft StallVerdict = "HELD_DRAFT"
	// StallHeldUnconfirmed: the line may have been typed, but its
	// submission was not proven (team push exit 12). Never retyped.
	StallHeldUnconfirmed StallVerdict = "HELD_UNCONFIRMED"
	// StallSkippedExempt: the worker is in the skip set (cor:agt:080:11's
	// never-due set, a PAUSED, HALTED or LEAVE_ALONE desired state, or the
	// App's pause). Nothing is read or typed.
	StallSkippedExempt StallVerdict = "SKIPPED_EXEMPT"
)

// stallSending is the record written just before the line is sent. A
// later pass that finds it reads it as HELD_UNCONFIRMED: the send may have
// happened, and nothing is ever typed twice.
const stallSending = "SENDING"

// StallWakeText is the one fixed line a verified stall wake types. It
// carries no message content. Proposed wording (hadron-cli#3740 item 3),
// for Holger to confirm.
const StallWakeText = TaskPrefix + " Your stall alarm was checked: you look idle. Continue your task or record progress."

// StallCheck is one alarm to verify against one worker this host holds.
type StallCheck struct {
	// AlarmEventID is the alarm's event id: the record's key, so one
	// alarm is verified once however many wakes carry it.
	AlarmEventID string
	// Window is the App's hostAlarmWindowSeconds: a worker is stalled only
	// when its terminal has shown no output for longer.
	Window time.Duration
	// Exempt: the worker is in the skip set. Read by the caller.
	Exempt bool
}

// StallRecord is the host-side record of one verdict: codes and numbers
// only.
type StallRecord struct {
	WorkerID     string `json:"workerId"`
	AlarmEventID string `json:"alarmEventId"`
	Verdict      string `json:"verdict"`
	// IdleSeconds is how long the terminal had shown no output, when known.
	IdleSeconds int64     `json:"idleSeconds,omitempty"`
	At          time.Time `json:"at"`
}

// StallResult is what one check did. Repeat is set when the alarm had a
// record already: nothing was read or typed this time.
type StallResult struct {
	Verdict StallVerdict
	Repeat  bool
	// Terminal is the handle checked, "" when none was found.
	Terminal string
}

// StallRecords is the verdict store: one 0600 file per alarm under a 0700
// directory per worker, written by atomic rename, never sent anywhere.
type StallRecords struct {
	Dir string
}

// StallRecordsDir is where a host keeps its verdicts.
func StallRecordsDir(stateDir string) string {
	return filepath.Join(stateDir, "delivery", "stalls")
}

// Get is the record for an alarm, if any.
func (s *StallRecords) Get(workerID, alarmEventID string) (StallRecord, bool, error) {
	var rec StallRecord
	if err := checkWorkerID(workerID); err != nil {
		return rec, false, err
	}
	data, err := os.ReadFile(filepath.Join(s.Dir, workerID, wakeRecordName(alarmEventID)))
	if errors.Is(err, fs.ErrNotExist) {
		return rec, false, nil
	}
	if err != nil {
		return rec, false, err
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, false, err
	}
	return rec, true, nil
}

// Put writes a record, replacing one for the same alarm.
func (s *StallRecords) Put(rec StallRecord) error {
	if err := checkWorkerID(rec.WorkerID); err != nil {
		return err
	}
	if rec.AlarmEventID == "" {
		return errors.New("a stall record needs its alarm event id")
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.Dir, rec.WorkerID), wakeRecordName(rec.AlarmEventID), data)
}

func writeAtomic(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".stall-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}

// VerifyStall checks r's terminal for the alarm in c and, only when the
// worker is idle at an empty prompt past the window, types StallWakeText
// once. Under the worker's delivery lock, so it never interleaves with a
// batch or wake typed into the same terminal.
func (d *Deliverer) VerifyStall(ctx context.Context, c StallCheck, r Recipient) (StallResult, error) {
	if d.StallRecords == nil {
		return StallResult{}, errors.New("no stall record store")
	}
	if c.AlarmEventID == "" {
		return StallResult{}, errors.New("a stall check needs its alarm event id")
	}
	var res StallResult
	var verr error
	err := WithWorkerLock(d.LockDir, r.WorkerID, func(stillOwner func() bool) error {
		res, verr = d.verifyStallLocked(ctx, c, r, stillOwner)
		return nil
	})
	if err != nil {
		// Locked by another delivery, or no lock: nothing read, nothing
		// recorded. The next pass checks it again.
		return StallResult{}, err
	}
	if verr == nil && d.Emit != nil {
		d.Emit(Event{Time: d.Now().UTC(), Worker: r.Name, WorkerID: r.WorkerID, Span: "stall:" + c.AlarmEventID,
			Kind: stallEventKind(res), Reason: strings.ToLower(string(res.Verdict)), Terminal: res.Terminal, ResolvedBy: r.resolvedBy, Wake: true})
	}
	return res, verr
}

func stallEventKind(res StallResult) Kind {
	switch {
	case res.Repeat:
		return Skipped
	case res.Verdict == StallWoken:
		return Delivered
	case res.Verdict == StallNotStalled || res.Verdict == StallSkippedExempt:
		return Skipped
	}
	return Held
}

func (d *Deliverer) verifyStallLocked(ctx context.Context, c StallCheck, r Recipient, stillOwner func() bool) (StallResult, error) {
	prev, ok, err := d.StallRecords.Get(r.WorkerID, c.AlarmEventID)
	if err != nil {
		// Nothing can be proven untyped, so nothing is typed.
		return StallResult{}, err
	}
	if ok {
		v := StallVerdict(prev.Verdict)
		if prev.Verdict == stallSending {
			v = StallHeldUnconfirmed
		}
		return StallResult{Verdict: v, Repeat: true}, nil
	}
	record := func(v StallVerdict, idle time.Duration, terminal string) (StallResult, error) {
		rec := StallRecord{WorkerID: r.WorkerID, AlarmEventID: c.AlarmEventID, Verdict: string(v), At: d.Now().UTC()}
		if idle > 0 {
			rec.IdleSeconds = int64(idle / time.Second)
		}
		return StallResult{Verdict: v, Terminal: terminal}, d.StallRecords.Put(rec)
	}
	if c.Exempt {
		return record(StallSkippedExempt, 0, "")
	}
	if c.Window <= 0 {
		return StallResult{}, errors.New("a stall check needs the App's alarm window")
	}
	if ctx.Err() != nil {
		return StallResult{}, ctx.Err()
	}

	// Fresh evidence only: a remembered screen never decides a wake.
	var outcome Outcome
	l := line{
		text: StallWakeText,
		emit: func(o Outcome) Outcome { outcome = o; return o },
		hold: func(reason, terminal string) Outcome {
			outcome = Outcome{Kind: Held, Reason: reason, Terminal: terminal}
			return outcome
		},
	}
	term, sc, family, _, found := d.recipientTerminal(ctx, l, r, &evidence{})
	if !found {
		return record(StallHeldUnknown, 0, outcome.Terminal)
	}
	state, _ := orcaterm.ReadComposerAt(sc, family, d.Now(), OwnPrefixes...)
	switch state {
	case orcaterm.ComposerEmpty:
	case orcaterm.ComposerDraft, orcaterm.ComposerOwn:
		// Text in the input, a person's or an older line of ours: never
		// typed over, never cleared (cor:agt:100:05).
		return record(StallHeldDraft, 0, term.Handle)
	default:
		return record(StallHeldUnknown, 0, term.Handle)
	}
	switch live, _ := orcaterm.IdleProofAt(sc, family, d.Now()); live {
	case orcaterm.Idle:
	case orcaterm.Busy:
		return record(StallHeldBusy, 0, term.Handle)
	default:
		return record(StallHeldUnknown, 0, term.Handle)
	}
	last, ok := outputStamp(term.LastOutputAt)
	if !ok {
		// No proof of how long it has been quiet.
		return record(StallHeldUnknown, 0, term.Handle)
	}
	idle := d.Now().Sub(last)
	if idle <= c.Window {
		return record(StallNotStalled, max(idle, 0), term.Handle)
	}
	if !stillOwner() || ctx.Err() != nil {
		return StallResult{}, errors.New("the delivery lock was lost before the wake was sent")
	}
	// Recorded before the send: if the process dies mid-send, the next
	// pass reads HELD_UNCONFIRMED and types nothing.
	if _, err := record(stallSending, idle, term.Handle); err != nil {
		return StallResult{}, err
	}
	fin := context.WithoutCancel(ctx)
	rc := d.Orca.Send(fin, term.Handle, StallWakeText, orcaterm.SendOptions{})
	d.forgetScreen(term.Handle)
	if !rc.Accepted {
		return record(StallHeldUnconfirmed, idle, term.Handle)
	}
	if !rc.TurnStarted {
		after := d.Orca.ReadScreen(fin, term.Handle)
		if st, _ := orcaterm.ReadComposer(after, family, OwnPrefixes...); st != orcaterm.ComposerEmpty {
			return record(StallHeldUnconfirmed, idle, term.Handle)
		}
	}
	return record(StallWoken, idle, term.Handle)
}

// outputStamp reads Orca's lastOutputAt (milliseconds since the epoch, as
// its text). "" or anything else is no proof.
func outputStamp(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	ms, err := strconv.ParseFloat(s, 64)
	if err != nil || ms <= 0 || ms > 1e15 {
		return time.Time{}, false
	}
	return time.UnixMilli(int64(ms)), true
}
