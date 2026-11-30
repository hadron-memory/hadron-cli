package orcaterm

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	ts "github.com/hadron-memory/hadron-cli/internal/terminalstatus"
)

// cli#3090: Claude Code's 429 usage-limit screen on a z.ai worker, pinned on
// captured screens (testdata/usage-limit-3090 and its README). Each test reads
// all three: they differ in where the banner wraps.

var usageLimit3090Captures = []string{"wrap-after-date", "wrap-before-date", "wrap-before-reset"}

// The captured reset, "2026-11-30 11:22:43" with no zone, is z.ai's UTC+8.
var reset3090 = time.Date(2026, 11, 30, 3, 22, 43, 0, time.UTC)

func capture3090(t *testing.T, name string) *Screen {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "usage-limit-3090", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	sc := NewClient(func(context.Context, []string) Result { return Result{Stdout: string(b)} }).ReadScreen(context.Background(), "h")
	if sc == nil {
		t.Fatalf("%s: unreadable capture", name)
	}
	return sc
}

// Item 2, on its own: the empty composer under the error banner reads empty,
// although Orca reports the placeholder's cursor cell as a draft.
func TestUsageLimitCaptureComposerIsEmpty3090(t *testing.T) {
	for _, name := range usageLimit3090Captures {
		t.Run(name, func(t *testing.T) {
			// A host clock far past the reset, so no answer rests on the
			// limit still holding.
			got := Classify(agent("claude"), capture3090(t, name), reset3090.Add(24*time.Hour))
			if got.Prompt != ts.PromptEmpty {
				t.Fatalf("prompt = %s (%s/%q), want empty", got.Prompt, got.Status, got.Reason)
			}
		})
	}
}

// Item 3: once the reset has passed the terminal is idle and pushable. The
// first second after the reset counts, which is eight hours before the same
// digits read as a UTC host's local time would.
func TestUsageLimitCapturePastResetIsIdle3090(t *testing.T) {
	for _, name := range usageLimit3090Captures {
		t.Run(name, func(t *testing.T) {
			for _, now := range []time.Time{reset3090, reset3090.Add(time.Second), reset3090.Add(12 * time.Hour)} {
				got := Classify(agent("claude"), capture3090(t, name), now.In(time.UTC))
				if got.Status != ts.Idle || got.Prompt != ts.PromptEmpty || got.Reason != "" || got.ResetAt != nil {
					t.Fatalf("at %s: %s/%s/%q reset %v, want idle/empty", now, got.Status, got.Prompt, got.Reason, got.ResetAt)
				}
			}
		})
	}
}

// Items 1 and 4: while the reset is ahead the screen is locked, rate_limited,
// with the reset in UTC, whatever the host's zone.
func TestUsageLimitCaptureFutureResetIsRateLimited3090(t *testing.T) {
	for _, name := range usageLimit3090Captures {
		for _, host := range []*time.Location{time.UTC, time.FixedZone("host", -5*3600)} {
			t.Run(name+"/"+host.String(), func(t *testing.T) {
				got := Classify(agent("claude"), capture3090(t, name), reset3090.Add(-time.Second).In(host))
				if got.Status != ts.Locked || got.Reason != ts.RateLimited {
					t.Fatalf("got %s/%q, want locked/rate_limited", got.Status, got.Reason)
				}
				if got.ResetAt == nil || !got.ResetAt.Equal(reset3090) || got.ResetAt.Location() != time.UTC {
					t.Fatalf("resetAt = %v, want %v in UTC", got.ResetAt, reset3090)
				}
				if got.ResetAssumedLocal {
					t.Fatal("the z.ai banner's zone is not the host's")
				}
			})
		}
	}
}

// The zone-less reading as the host's local time stays for every other banner,
// and an explicit offset beats the z.ai default.
func TestUsageLimitZaiZoneIsOnlyTheZaiDefault3090(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		line, reset string
		assumed     bool
	}{
		"another code, no offset":  {"● API Error: Request rejected (429) · [9999][Usage limit reached for 5 hour. Your limit will reset at 2026-11-30 11:22:43]", "2026-11-30T11:22:43Z", true},
		"z.ai code, offset stated": {"● API Error: Request rejected (429) · [1308][Usage limit reached for 5 hour. Your limit will reset at 2026-11-30 11:22:43 (UTC+1)]", "2026-11-30T10:22:43Z", false},
	} {
		t.Run(name, func(t *testing.T) {
			limited, at, assumed := usageLimit([]string{c.line}, now)
			if !limited || at == nil || at.Format(time.RFC3339) != c.reset || assumed != c.assumed {
				t.Fatalf("limited %v reset %v assumed %v, want %s assumed %v", limited, at, assumed, c.reset, c.assumed)
			}
		})
	}
}

// The draft exception is narrow. Past the reset, each of these changes to a
// captured screen is still not proof of an empty, finished prompt.
func TestUsageLimitCaptureHoldsWhatItCannotProve3090(t *testing.T) {
	now := reset3090.Add(time.Hour)
	// box returns the index of the composer's `❯` line.
	box := func(tail []string) int { return len(tail) - 3 }
	for name, change := range map[string]func(*Screen){
		"another draft":                func(sc *Screen) { sc.Draft = "Retry" },
		"a longer draft starting R":    func(sc *Screen) { sc.Draft = "R " },
		"a lower-case r":               func(sc *Screen) { sc.Draft = "r" },
		"text drawn in the composer":   func(sc *Screen) { sc.Tail[box(sc.Tail)] = "❯ R" },
		"newer output under the error": func(sc *Screen) { sc.Tail = slices.Insert(sc.Tail, box(sc.Tail)-1, "● Reading the file now") },
		"a later prompt under the error": func(sc *Screen) {
			sc.Tail = slices.Insert(sc.Tail, box(sc.Tail)-1, "❯ continue")
		},
		"another error under the limit": func(sc *Screen) {
			sc.Tail = slices.Insert(sc.Tail, box(sc.Tail)-1, "● API Error: 500 internal server error")
		},
		"output wrapped onto the error": func(sc *Screen) {
			sc.Tail = slices.Insert(sc.Tail, box(sc.Tail)-1, "  Thought for 3s, ran 1 shell command")
		},
		"no mode footer": func(sc *Screen) { sc.Tail = sc.Tail[:len(sc.Tail)-1] },
	} {
		t.Run(name, func(t *testing.T) {
			sc := capture3090(t, "wrap-after-date")
			change(sc)
			got := Classify(agent("claude"), sc, now)
			if got.Status == ts.Idle {
				t.Fatalf("idle on %q: %+v", name, got)
			}
		})
	}
}

// A turn that is running under the old banner is busy, not idle.
func TestUsageLimitCaptureRunningTurnIsBusy3090(t *testing.T) {
	sc := capture3090(t, "wrap-after-date")
	sc.Draft = ""
	sc.Tail = slices.Insert(sc.Tail, len(sc.Tail)-4, "✽ Bunning… (5m 55s · ↓ 15.6k tokens)")
	got := Classify(agent("claude"), sc, reset3090.Add(time.Hour))
	if got.Status != ts.Busy {
		t.Fatalf("got %s/%q, want busy", got.Status, got.Reason)
	}
}

// Delivery and team push call ReadComposer, which has no clock to tell a
// lifted limit from a standing one: it keeps holding on the draft.
func TestUsageLimitCaptureReadComposerStillHolds3090(t *testing.T) {
	for _, name := range usageLimit3090Captures {
		if got, _ := ReadComposer(capture3090(t, name), "claude"); got != ComposerDraft {
			t.Fatalf("%s: ReadComposer = %q, want draft", name, got)
		}
	}
}

// A banner counts while any of its wrapped lines is within the last eight
// non-blank lines, and one whose reset cannot be read still holds.
func TestUsageLimitWrappedBannerWindowAndNoTime3090(t *testing.T) {
	now := reset3090.Add(-time.Hour)
	banner := capture3090(t, "wrap-after-date").Tail
	two := banner[len(banner)-6 : len(banner)-4]
	under := func(n int) []string {
		out := slices.Clone(two)
		for range n {
			out = append(out, "⏺ line")
		}
		return out
	}
	if limited, at, _ := usageLimit(under(7), now); !limited || at == nil {
		t.Fatalf("the banner's second line is 8th from the end: limited %v reset %v", limited, at)
	}
	if limited, _, _ := usageLimit(under(8), now); limited {
		t.Fatal("a banner wholly past the last eight lines must not count")
	}
	for name, tail := range map[string][]string{
		"no time":    {"● API Error: Request rejected (429) · [1308][Usage limit reached for 5 hour.]"},
		"wrapped":    {"● API Error: Request rejected (429) · [1308][Usage limit", "  reached for 5 hour.]"},
		"unreadable": {"● API Error: Request rejected (429) · [1308][Usage limit reached. Your limit will reset at 2026-13-45 99:99:99]"},
	} {
		if limited, at, _ := usageLimit(tail, now); !limited || at != nil {
			t.Errorf("%s: limited %v reset %v, want limited with no reset", name, limited, at)
		}
	}
}

// Item 5: a transcript that merely mentions the phrase holds no agent, with or
// without a reset-looking date, and a banner that has scrolled out of the last
// lines above a live composer does not hold one either.
func TestUsageLimitMentionDoesNotHold3090(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	banner := capture3090(t, "wrap-after-date").Tail
	for name, tail := range map[string][]string{
		"mention only":              {"we saw usage limit reached earlier"},
		"mention with a reset date": {"the usage limit resets 2026-12-01 00:00 each month"},
		"429 without the phrase":    {"HTTP 429 from the proxy, retrying"},
		"a date indented under a mention": {
			"● It said usage limit reached, and the notes read:",
			"  reset 2026-12-01 00:00:00",
		},
		"quoted in a reply": {
			"● The screen said \"429 · [1308][Usage limit reached for 5 hour.\" and I filed it.",
			"  Nothing else to report.",
		},
		"banner scrolled out of view": append(slices.Clone(banner[:len(banner)-4]), "a", "b", "c", "d", "e", "f", "g", "h"),
	} {
		t.Run(name, func(t *testing.T) {
			if limited, _, _ := usageLimit(tail, now); limited {
				t.Fatalf("held an agent on %q", tail)
			}
		})
	}
	// And through Classify: a live composer under a mention is not rate_limited.
	got := Classify(agent("claude"), fix([]string{"⏺ usage limit reached, it said", rule, "❯ half a sentence", rule, claudeHint}), now)
	if got.Reason == ts.RateLimited || got.Prompt != ts.PromptNotEmpty {
		t.Fatalf("a mention above a live composer: %+v", got)
	}
}

// A running-turn line anywhere in the window still wins over the lifted
// banner: fail closed.
func TestUsageLimitCaptureBusyLineAboveBannerStaysBusy3090(t *testing.T) {
	sc := capture3090(t, "wrap-after-date")
	sc.Tail = slices.Insert(sc.Tail, 0, "  (ctrl+b to run in background)")
	got := Classify(agent("claude"), sc, reset3090.Add(time.Hour))
	if got.Status != ts.Busy || got.Prompt != ts.PromptEmpty {
		t.Fatalf("got %s/%s/%q, want busy/empty", got.Status, got.Prompt, got.Reason)
	}
}
