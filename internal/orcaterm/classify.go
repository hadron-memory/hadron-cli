package orcaterm

// The terminal half of `hadron orca terminal status` (cli#1187): one screen
// and one Orca terminal row in, a status out. This is the ONE classifier;
// the screen rules it stands on (ReadComposer, IdleProof, ScreenAgentFamily)
// are the ones delivery and guardedpush already run, so there is no second
// copy of them. Fail closed throughout: anything the rules do not positively
// recognize is locked/unrecognized, never idle, so a caller that sends only on
// idle can never type into a menu.
//
// Like the rest of the package it never returns screen text: an Observation
// carries codes only.

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	ts "github.com/hadron-memory/hadron-cli/internal/terminalstatus"
)

// Observation is what one terminal's screen proves. The dark rule's
// due-wake evidence is the caller's: only the terminal-level dark reasons
// (a shell, no live agent) are decided here.
type Observation struct {
	Status     ts.Status
	Prompt     ts.Prompt
	Reason     ts.Reason // "" when none
	Family     string
	LastTurnAt *time.Time
	// ResetAt is the reset time of a rate_limited screen in UTC (cli#2676), nil
	// when the screen shows none. ResetAssumedLocal: it carried no UTC offset
	// and no banner with a known zone, so it was read as now's (the host's)
	// local time.
	ResetAt           *time.Time
	ResetAssumedLocal bool
	// Detail is LOCAL only: for locked/unrecognized it names the screen line
	// that could not be matched (cli#1856). Screen text, so it must never
	// reach a report or a log; terminalstatus.Result.Detail is never marshalled.
	Detail string
}

func held(family string) Observation {
	return Observation{Status: ts.Locked, Prompt: ts.PromptUnknown, Reason: ts.Unrecognized, Family: family}
}

// Classify judges terminal t showing sc. now resolves the clock time a
// harness prints for its last finished turn.
func Classify(t Terminal, sc *Screen, now time.Time) Observation {
	if !t.Connected {
		return Observation{Status: ts.Dark, Prompt: ts.PromptUnknown, Reason: ts.NoAgent}
	}
	// Orca has no rendered screen for this terminal: the screen is missing, not
	// unmatched (cli#2677). Anything else unusable stays unrecognized below.
	if sc != nil && sc.Source == SourceScreenUnavailable {
		return Observation{Status: ts.Locked, Prompt: ts.PromptUnknown, Reason: ts.NoScreen}
	}
	// A terminal that cannot be typed into is never sendable.
	if !t.Writable || !sc.usable() {
		return held("")
	}
	// A usage-limit screen is its own state, and it outranks the composer
	// reads below: the harness may draw an empty composer under the limit line.
	if limited, resetAt, assumed := usageLimit(sc.Tail, now); limited {
		return Observation{Status: ts.Locked, Prompt: ts.PromptUnknown, Reason: ts.RateLimited,
			Family: ScreenAgentFamily(sc), ResetAt: resetAt, ResetAssumedLocal: assumed}
	}
	// Both families' chrome at once is ambiguity: Orca's identity must not
	// break the tie.
	if c, x := screenFamilies(sc); c && x {
		return held("")
	}
	shown, id := ScreenAgentFamily(sc), t.Identity()
	if shown == "" && id == "" {
		// A shell needs POSITIVE evidence, a shell prompt on the last line:
		// output nothing recognizes is not proof of a shell.
		if endsInShellPrompt(sc.Tail) {
			return Observation{Status: ts.Dark, Prompt: ts.PromptUnknown, Reason: ts.BareShell}
		}
		return held("")
	}
	// A dialog can hide the agent's chrome, so Orca's identity stands in;
	// two disagreeing signals hold.
	family := shown
	if family == "" {
		family = id
	}
	if id != "" && shown != "" && id != shown {
		return held(family)
	}
	obs := held(family)
	state, _ := ReadComposer(sc, family)
	live, _ := IdleProof(sc.Tail, family)
	// A usage limit that has lifted, with nothing under its banner (cli#3090):
	// the failed turn is over, and the "draft" Orca reports over the bare
	// composer is the cursor cell of Claude Code's placeholder. Judged here and
	// not in ReadComposer or IdleProof: it needs the clock, and delivery, which
	// has none there, must not type into a limit that still stands.
	state, live = liftedPlaceholderReading(sc, family, now, state, live)
	switch state {
	case ComposerQuestion:
		obs.Prompt, obs.Reason, obs.Status = ts.PromptMenu, ts.MenuOrQuestion, ts.Locked
		return obs
	case ComposerEmpty:
		obs.Prompt = ts.PromptEmpty
		switch live {
		case Busy:
			obs.Status, obs.Reason = ts.Busy, ""
		case Idle:
			obs.Status, obs.Reason = ts.Idle, ""
		}
	case ComposerOwn, ComposerDraft:
		obs.Prompt = ts.PromptNotEmpty
		if live == Busy {
			obs.Status, obs.Reason = ts.Busy, ""
		}
	}
	obs.LastTurnAt = LastTurnAt(sc, family, now)
	if obs.Reason == ts.Unrecognized {
		if line := UnmatchedLine(sc.Tail, family); line != "" {
			obs.Detail = "could not match: " + line
		}
	}
	return obs
}

// shellPrompt: "user@host:~/dir$", "root@host:/# ", "host% ".
var shellPrompt = regexp.MustCompile(`^(?:[\w.-]+@[\w.-]+:\S*[$#]|[\w.-]+[%$#])$`)

func endsInShellPrompt(tail []string) bool {
	for i := len(tail) - 1; i >= 0; i-- {
		if s := squash(tail[i]); s != "" {
			return shellPrompt.MatchString(s)
		}
	}
	return false
}

// The clock time each harness draws for a finished turn: Claude Code's
// "✻ Worked for 1m 10s · done 3:54 PM", Codex's "Worked for 33s • 16:32" (or
// "• 3:49 AM"). Time of day only: LastTurnAt supplies the date.
var (
	claudeTurnStamp = regexp.MustCompile(`· done (\d{1,2}):(\d{2})(?: ?([AaPp][Mm]))?\s*$`)
	codexTurnStamp  = regexp.MustCompile(`Worked for [^•]*• (\d{1,2}):(\d{2})(?: ?([AaPp][Mm]))?\s*$`)
)

// LastTurnAt is when the harness shows its last turn finished, or nil when
// the screen does not show one: never guessed. The per-harness adapter is the
// regexp for the family; the newest stamp on screen (the lowest) wins. The
// stamp carries no date, so it is the most recent such time of day that is not
// in the future of now, in now's zone.
func LastTurnAt(sc *Screen, family string, now time.Time) *time.Time {
	_, at := lastTurnStamp(sc, family, now)
	return at
}

// lastTurnStamp is LastTurnAt with the index of the tail line it read, -1
// when none: LastTurnDuration reads that same line (cli#1390).
func lastTurnStamp(sc *Screen, family string, now time.Time) (int, *time.Time) {
	var re *regexp.Regexp
	switch family {
	case "claude":
		re = claudeTurnStamp
	case "codex":
		re = codexTurnStamp
	default:
		return -1, nil
	}
	if !sc.usable() {
		return -1, nil
	}
	for i := len(sc.Tail) - 1; i >= 0; i-- {
		m := re.FindStringSubmatch(squash(sc.Tail[i]))
		if m == nil {
			continue
		}
		h, _ := strconv.Atoi(m[1])
		min, _ := strconv.Atoi(m[2])
		if m[3] != "" {
			if h < 1 || h > 12 {
				continue
			}
			h %= 12
			if strings.EqualFold(m[3], "pm") {
				h += 12
			}
		}
		if h > 23 || min > 59 {
			continue
		}
		at := time.Date(now.Year(), now.Month(), now.Day(), h, min, 0, 0, now.Location())
		if at.After(now) {
			at = at.AddDate(0, 0, -1)
		}
		return i, &at
	}
	return -1, nil
}

// A usage-limit line, as a harness draws it: "429 Usage limit reached for 5
// hour ... reset 2026-11-20 16:45:32 (UTC+8)", or Claude Code's API error block
// for z.ai (cli#3090), which wraps over indented lines at the terminal's width:
// "● API Error: Request rejected (429) · [1308][Usage limit reached for 5 hour.
// Your limit will reset at 2026-11-30 11:22:43][<request id>]". Only a banner
// reaching into the LAST usageLimitWindow non-blank lines counts, so one that
// has scrolled away above a live composer does not hold an agent that has
// resumed.
const usageLimitWindow = 8

// resendCursorCell is what Orca reports as the draft of an empty composer that
// shows Claude Code's "Resend your message to try again" placeholder (2.1.332):
// it drops the dim text and keeps the first letter, which the cursor draws
// undimmed. A person who typed exactly this letter reads the same, which is why
// it counts only under a lifted limit's banner (cli#3090).
const resendCursorCell = "R"

var (
	// The phrase alone is not the banner: a transcript that merely says "usage
	// limit reached" must not hold an idle agent. A line counts when the phrase
	// carries the banner's "429" prefix or its reset clause (the line captured
	// in the cli#2676 report has both), so a variant without one still reads,
	// or when it is the harness's own API error block.
	usageLimitPhrase = regexp.MustCompile(`(?i)usage limit reached`)
	usageLimitLine   = regexp.MustCompile(`(?i)\b429 usage limit reached`)
	// The block starts in column 0; a reply that quotes it does not.
	apiError429Head = regexp.MustCompile(`^● API Error: Request rejected \(429\)`)
	// The whole captured block, to its closing request id: anything else joined
	// onto it fails the match.
	apiErrorLimitBlock = regexp.MustCompile(`^● API Error: Request rejected \(429\) · \[\d+\]\[Usage limit reached [^\]]*\]\[[0-9A-Za-z ]+\]$`)
	// The reset time: "reset [at] YYYY-MM-DD HH:MM:SS", then an optional
	// "(UTC+8)", "(UTC-5)" or "(UTC+5:30)".
	usageLimitReset = regexp.MustCompile(`(?i)\breset (?:at )?(\d{4})-(\d{2})-(\d{2}) (\d{2}):(\d{2}):(\d{2})(?: \(UTC(?:([+-])(\d{1,2})(?::?(\d{2}))?)?\))?`)
	// z.ai's code 1308 banner prints its own clock, UTC+8, and names no zone.
	zaiLimit = regexp.MustCompile(`\[1308\]\[Usage limit reached`)
	zaiZone  = time.FixedZone("UTC+8", 8*3600)
)

// screenLine is one logical line of a tail: an API error block joined with its
// wrapped lines, or any other line as it stands. [first, last] are its indexes
// in the tail.
type screenLine struct {
	text        string
	first, last int
	apiError429 bool
}

// logicalLines joins each 429 API error block with the indented, non-blank
// lines directly under it and squashes every line, dropping blank ones.
func logicalLines(tail []string) []screenLine {
	var out []screenLine
	for i := 0; i < len(tail); i++ {
		l := screenLine{text: squash(tail[i]), first: i, last: i, apiError429: apiError429Head.MatchString(tail[i])}
		if l.text == "" {
			continue
		}
		for l.apiError429 && i+1 < len(tail) && strings.HasPrefix(tail[i+1], "  ") && squash(tail[i+1]) != "" {
			i++
			l.text, l.last = l.text+" "+squash(tail[i]), i
		}
		out = append(out, l)
	}
	return out
}

// usageLimit reports whether the screen shows a usage-limit line and, when it
// also shows a parsable reset time, that time in UTC. A time with no offset is
// read as UTC+8 on a z.ai banner and otherwise in now's location (the host's
// local time), which assumedLocal says; one that does not parse (an impossible
// date, an offset beyond +-14h) gives nil: never guessed.
func usageLimit(tail []string, now time.Time) (limited bool, resetAt *time.Time, assumedLocal bool) {
	// windowStart is the index of the usageLimitWindow-th non-blank line from
	// the bottom.
	windowStart, seen := len(tail), 0
	for windowStart > 0 && seen < usageLimitWindow {
		windowStart--
		if squash(tail[windowStart]) != "" {
			seen++
		}
	}
	lines := logicalLines(tail)
	for i := len(lines) - 1; i >= 0 && lines[i].last >= windowStart; i-- {
		s := lines[i].text
		m := usageLimitReset.FindStringSubmatch(s)
		if !usageLimitPhrase.MatchString(s) || (!usageLimitLine.MatchString(s) && !lines[i].apiError429 && m == nil) {
			continue
		}
		if m == nil {
			return true, nil, false
		}
		u, assumed, ok := resetTime(s, m, now)
		if !ok {
			return true, nil, false
		}
		// A reset already past means the limit is lifted: a banner left in the
		// scrollback must not hold the agent's new turn.
		if !u.After(now) {
			return false, nil, false
		}
		return true, &u, assumed
	}
	return false, nil, false
}

// resetTime is usageLimitReset's match m in line s as a UTC time; ok is false
// for an impossible date or an offset beyond +-14h.
func resetTime(s string, m []string, now time.Time) (at time.Time, assumedLocal, ok bool) {
	n := make([]int, 7)
	for j := 1; j <= 6; j++ {
		n[j], _ = strconv.Atoi(m[j])
	}
	loc, assumed := now.Location(), true
	if m[7] != "" {
		oh, _ := strconv.Atoi(m[8])
		om, _ := strconv.Atoi(m[9])
		if oh > 14 || om > 59 {
			return time.Time{}, false, false
		}
		secs := oh*3600 + om*60
		if m[7] == "-" {
			secs = -secs
		}
		loc, assumed = time.FixedZone("", secs), false
	} else if strings.Contains(strings.ToUpper(m[0]), "(UTC") {
		loc, assumed = time.UTC, false
	} else if zaiLimit.MatchString(s) {
		loc, assumed = zaiZone, false
	}
	t := time.Date(n[1], time.Month(n[2]), n[3], n[4], n[5], n[6], 0, loc)
	// time.Date normalises an impossible field (month 13, hour 99): reject it.
	if t.Year() != n[1] || int(t.Month()) != n[2] || t.Day() != n[3] || t.Hour() != n[4] || t.Minute() != n[5] || t.Second() != n[6] {
		return time.Time{}, false, false
	}
	return t.UTC(), assumed, true
}

// endsInLiftedLimit is true when a Claude screen proves an empty composer box
// and the newest thing above it is the whole usage-limit error block, with a
// reset time that is not in the future.
func endsInLiftedLimit(tail []string, now time.Time) bool {
	if !PromptLineIsEmpty(tail, "claude") {
		return false
	}
	// PromptLineIsEmpty proved two rules: the box opens at the second to last.
	rules := ruleIndexes(tail)
	above := logicalLines(tail[:rules[len(rules)-2]])
	if len(above) == 0 {
		return false
	}
	s := above[len(above)-1].text
	if !apiErrorLimitBlock.MatchString(s) {
		return false
	}
	m := usageLimitReset.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	at, _, ok := resetTime(s, m, now)
	return ok && !at.After(now)
}

// resendHintPhrase reports whether draft is the whole of Claude Code's dim
// "Resend your message to try again" placeholder. A person who typed that exact
// sentence reads the same: a known limit (cli#3751).
func resendHintPhrase(draft string) bool {
	return squash(draft) == "Resend your message to try again"
}

// apiError529Head is the harness's own error line for an overloaded API: the
// column-0 `● ` block the 429 captures show (a reply that quotes it is
// indented). A `⎿` tool-result row is deliberately NOT accepted: ordinary tool
// output can print the same words, and no capture shows how a harness 529
// drawn as a tool result differs from one (cli#3751 review). No 529 screen has
// been captured byte for byte (testdata/api-529-3750/README.md).
var apiError529Head = regexp.MustCompile(`^● API Error: 529\b`)

// endsIn529ResendHint is true when a Claude screen proves an empty composer box
// (PromptLineIsEmpty), the only draft Orca reports is the whole resend
// placeholder phrase, and the newest thing above the box is the harness's API
// 529 error line (cli#3750). Orca blanks a person's composer text in the tail and
// reports it only as Screen.Draft, so an empty box proves nothing about the draft:
// the draft text itself must be the phrase. The single cell `R` is NOT accepted
// here (a person's letter reads the same; no 529 evidence shows it); only the
// lifted usage limit takes it (cli#3090). A person who typed the exact phrase
// reads the same: a known limit.
func endsIn529ResendHint(sc *Screen, family string) bool {
	if family != "claude" || !resendHintPhrase(sc.Draft) || !PromptLineIsEmpty(sc.Tail, "claude") {
		return false
	}
	// PromptLineIsEmpty (claude) returned true, so there are at least two rules.
	rules := ruleIndexes(sc.Tail)
	above := logicalLines(sc.Tail[:rules[len(rules)-2]])
	// The raw line: column 0, as the harness draws it, not a quoting reply.
	return len(above) > 0 && apiError529Head.MatchString(sc.Tail[above[len(above)-1].first])
}

// liftedPlaceholderReading applies the cli#3090 and cli#3750 readings to a
// composer state and an idle proof already taken. Under a lifted usage limit the
// placeholder's cursor cell `R` is no draft; under a harness API 529 the whole
// phrase "Resend your message to try again" is no draft (`R` is not lifted
// there). In both the failed turn is over, so a proof that is not Busy reads Idle.
func liftedPlaceholderReading(sc *Screen, family string, now time.Time, state Composer, live Liveness) (Composer, Liveness) {
	if endsIn529ResendHint(sc, family) {
		// cli#3750: the failed turn is over and the composer is empty; the
		// "draft" is the harness's own hint. A caller that asks only for
		// liveness (state not a draft) still gets the idle reading.
		if state == ComposerDraft {
			state = ComposerEmpty
		}
		if live != Busy {
			live = Idle
		}
	}
	if family != "claude" || !endsInLiftedLimit(sc.Tail, now) {
		return state, live
	}
	if state == ComposerDraft && sc.Draft == resendCursorCell {
		state = ComposerEmpty
	}
	if live != Busy {
		live = Idle
	}
	return state, live
}

// ReadComposerAt is ReadComposer with the clock (cli#3406): the reading
// Classify gives a lifted usage limit, for the callers that type into the
// terminal. Before the reset, or under any other draft, it is ReadComposer.
func ReadComposerAt(sc *Screen, family string, now time.Time, ownPrefixes ...string) (Composer, string) {
	state, leftover := ReadComposer(sc, family, ownPrefixes...)
	if sc.usable() {
		state, _ = liftedPlaceholderReading(sc, family, now, state, Unknown)
	}
	if state == ComposerEmpty {
		leftover = ""
	}
	return state, leftover
}

// IdleProofAt is IdleProof with the clock (cli#3406): under a lifted limit a
// proof that is not Busy reads Idle, as Classify reads it.
func IdleProofAt(sc *Screen, family string, now time.Time) (Liveness, string) {
	live, reason := IdleProof(sc.Tail, family)
	if sc.usable() {
		if _, l := liftedPlaceholderReading(sc, family, now, ComposerUnknown, live); l != live {
			return l, ""
		}
	}
	return live, reason
}

// LiftedPlaceholderDraft reports whether draft is treated as Claude Code's
// placeholder rather than text a person typed: the cursor cell `R` under a
// lifted usage limit (cli#3406), or the whole resend phrase under a harness
// API 529 (cli#3750). Any other draft is not lifted. This is a reading, not a
// proof: Orca blanks typed text in the tail, so a person who typed exactly the
// resend phrase reads the same, a limit recorded in cli#3751 and #3754.
func LiftedPlaceholderDraft(tail []string, draft, family string, now time.Time) bool {
	sc := &Screen{Source: SourceScreen, Tail: tail, Draft: draft}
	if !sc.usable() || (draft != resendCursorCell && !resendHintPhrase(draft)) {
		return false
	}
	state, _ := liftedPlaceholderReading(sc, family, now, ComposerDraft, Unknown)
	return state == ComposerEmpty
}
