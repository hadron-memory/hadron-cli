package orcaterm

import (
	"testing"
	"time"
)

var probeNow = time.Date(2026, 10, 29, 23, 30, 0, 0, time.UTC)

// cli#1390: the screen readers behind the `hadron orca terminal` probes. Each
// answers only what the screen draws; everything else is "not shown".

const probeRule = "────────────────────────────────────────────────────────────"

func probeScreen(lines ...string) *Screen { return &Screen{Source: SourceScreen, Tail: lines} }

// The Codex footer as a live worker drew it on 2026-11-30 (orca1, hadron-cli
// worktree), with the worktree path shortened.
var codexLive = []string{
	"• Task AT0.1 is started.",
	"  Worked for 1m 14s • 7:16 PM",
	"› Ask Codex to do anything",
	"  GPT-6.1 Terra medium · ~/orca/workspaces/hadron-cli/jibril · Investigate #5553 BLIND",
	"  ← for agents · ? for shortcuts",
}

// Claude Code's start screen (testdata/scratch-2026-10-18/c01-start.json).
var claudeStart = []string{
	" ▐▛███▛█   Claude Code v2.1.303",
	"▝▜██████▀  Sonnet 5.5 · Claude Max",
	" ▝▝   ▝▝   ~/orca/workspaces/hadron-cli/joshua-907-scratch",
	probeRule, "❯ ", probeRule,
	"  ⏵⏵ bypass permissions on (shift+tab to cycle)",
}

func TestShownModel1390(t *testing.T) {
	for name, c := range map[string]struct {
		lines  []string
		family string
		want   string
		ok     bool
	}{
		"codex footer, effort dropped":    {codexLive, "codex", "GPT-6.1 Terra", true},
		"codex footer, default effort":    {[]string{"› Ask Codex to do anything", "  GPT-6.1-Sol default · ~/w", "  ? for shortcuts"}, "codex", "GPT-6.1-Sol", true},
		"codex model menu draws no model": {[]string{"  Select Model and Effort", "› 1. GPT-6.1-Sol (current)  Latest workhorse model", "  enter select · esc back"}, "codex", "", false},
		"claude start banner":             {claudeStart, "claude", "Sonnet 5.5", true},
		"claude banner scrolled away":     {[]string{"⏺ Done.", probeRule, "❯ ", probeRule}, "claude", "", false},
		"a restart: the newest banner":    {append(append([]string{}, claudeStart[:3]...), " ▐▛███▛█   Claude Code v2.1.303", "▝▜██████▀  glm-5.3 · API Usage Billing", probeRule, "❯ ", probeRule), "claude", "glm-5.3", true},
		"claude reply quoting a banner":   {[]string{"⏺ the banner said Opus 5.5 · Claude Max", probeRule, "❯ ", probeRule}, "claude", "", false},
		"unknown family":                  {claudeStart, "", "", false},
		"a logo-like line with no title":  {[]string{"▝▜ Opus 5.5 · Claude Max", "▝▜ Opus 5.5 · Claude Max", probeRule, "❯ ", probeRule}, "claude", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := ShownModel(probeScreen(c.lines...), c.family)
			if got != c.want || ok != c.ok {
				t.Fatalf("ShownModel = %q, %v; want %q, %v", got, ok, c.want, c.ok)
			}
		})
	}
	if _, ok := ShownModel(nil, "codex"); ok {
		t.Fatal("a nil screen shows no model")
	}
}

func TestModelFamily1390(t *testing.T) {
	for model, want := range map[string]string{
		"Sonnet 5.5": "claude", "Opus 5.5": "claude", "claude-haiku-5-5": "claude", "Fable 5.2": "claude",
		"glm-5.3": "glm", "GLM 5.3": "glm", "kimi-k3": "kimi",
		"GPT-6.1 Terra": "", "": "", "Mystery 9": "",
	} {
		if got := ModelFamily(model); got != want {
			t.Errorf("ModelFamily(%q) = %q, want %q", model, got, want)
		}
	}
}

func TestContextLeft1390(t *testing.T) {
	for name, c := range map[string]struct {
		lines   []string
		family  string
		pct     int
		measure ContextMeasure
		ok      bool
	}{
		"claude footer":               {[]string{"⏺ Done.", probeRule, "❯ ", probeRule, "  ⏵⏵ bypass permissions on · Context left until auto-compact: 7%"}, "claude", 7, UntilAutoCompact, true},
		"codex footer":                {[]string{"› Ask Codex to do anything", "  GPT-6.1 Terra medium · ~/w", "  62% context left · ? for shortcuts"}, "codex", 62, ContextWindow, true},
		"codex hint row":              {[]string{"› Ask Codex to do anything", "  ⏎ send   ⌃C quit   45.2K tokens used   78% context left"}, "codex", 78, ContextWindow, true},
		"claude draws none":           {[]string{"⏺ Done.", probeRule, "❯ ", probeRule, "  ⏵⏵ bypass permissions on"}, "claude", 0, "", false},
		"codex draws none":            {codexLive, "codex", 0, "", false},
		"a figure above the footer":   {[]string{"⏺ The footer said: Context left until auto-compact: 7%", "⏺ Done.", "✻ Worked for 3s · done 3:54 PM", probeRule, "❯ ", probeRule, "  ⏵⏵ bypass permissions on"}, "claude", 0, "", false},
		"the other family's figure":   {[]string{"› Ask Codex to do anything", "  Context left until auto-compact: 7%"}, "codex", 0, "", false},
		"over a hundred is no figure": {[]string{"› x", "  140% context left"}, "codex", 0, "", false},
		"unknown family":              {[]string{"  62% context left"}, "", 0, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			pct, m, ok := ContextLeft(probeScreen(c.lines...), c.family)
			if pct != c.pct || m != c.measure || ok != c.ok {
				t.Fatalf("ContextLeft = %d, %q, %v; want %d, %q, %v", pct, m, ok, c.pct, c.measure, c.ok)
			}
		})
	}
}

func TestLastTurnDuration1390(t *testing.T) {
	for name, c := range map[string]struct {
		lines  []string
		family string
		want   int
		ok     bool
	}{
		"claude minutes and seconds": {[]string{"✻ Worked for 1m 10s · done 3:54 PM"}, "claude", 70, true},
		"claude hours":               {[]string{"✻ Worked for 2h 3m 4s · done 3:54 PM"}, "claude", 7384, true},
		"codex":                      {codexLive, "codex", 74, true},
		"codex seconds only":         {[]string{"  Worked for 1s • 11:18 PM"}, "codex", 1, true},
		"the newest stamp wins":      {[]string{"  Worked for 9s • 11:18 PM", "› x", "  Worked for 3s • 11:19 PM"}, "codex", 3, true},
		"no stamp":                   {[]string{"⏺ Done.", probeRule, "❯ ", probeRule}, "claude", 0, false},
		// The lower stamp draws no valid time, so LastTurnAt reads the upper
		// one: the duration must come from that same line (Gino's P2).
		"the line LastTurnAt reads": {[]string{"✻ Worked for 9s · done 3:50 PM", "✻ Worked for 3s · done 13:99 PM"}, "claude", 9, true},
		"the other family's stamp":  {[]string{"✻ Worked for 1m 10s · done 3:54 PM"}, "codex", 0, false},
		"unknown family":            {[]string{"✻ Worked for 1m 10s · done 3:54 PM"}, "", 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := LastTurnDuration(probeScreen(c.lines...), c.family, probeNow)
			if got != c.want || ok != c.ok {
				t.Fatalf("LastTurnDuration = %d, %v; want %d, %v", got, ok, c.want, c.ok)
			}
		})
	}
}

func TestComposerText1390(t *testing.T) {
	claudeDraft := probeScreen("⏺ Done.", probeRule, "❯ fix the flaky test", probeRule, "  ⏵⏵ bypass permissions on")
	if got, ok := ComposerText(claudeDraft, "claude"); !ok || got != "fix the flaky test" {
		t.Fatalf("claude draft: %q %v", got, ok)
	}
	codexDraft := probeScreen("› run the tests", "  GPT-6.1 Terra medium · ~/w", "  ? for shortcuts")
	if got, ok := ComposerText(codexDraft, "codex"); !ok || got != "run the tests" {
		t.Fatalf("codex draft: %q %v", got, ok)
	}
	orcaDraft := &Screen{Source: SourceScreen, Tail: []string{"anything"}, Draft: "typed by hand"}
	if got, ok := ComposerText(orcaDraft, "claude"); !ok || got != "typed by hand" {
		t.Fatalf("Orca's draft wins: %q %v", got, ok)
	}
	if _, ok := ComposerText(probeScreen("› Ask Codex to do anything", "  ? for shortcuts"), "codex"); ok {
		t.Fatal("the Codex placeholder is no text")
	}
	if _, ok := ComposerText(nil, "claude"); ok {
		t.Fatal("a nil screen has no text")
	}
}
