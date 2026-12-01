package orcaterm

import "testing"

// cli#3465 F6: the context figure is read from the footer under the composer
// (Claude Code's bottom rule, Codex's `›` prompt line), not from a fixed
// window of the last 4 non-blank lines, so a taller or shorter footer cannot
// move the boundary.
func TestContextLeftAnchoredToComposer3465(t *testing.T) {
	notices := []string{"  ✓ Update installed", "  ⚠ MCP server needs auth", "  ※ Tip: /statusline", "  ⧉ In probe.go"}
	claudeTall := append([]string{"⏺ Done.", probeRule, "❯ ", probeRule, "  ⏵⏵ bypass permissions on · Context left until auto-compact: 7%"}, notices...)
	codexTall := append([]string{"› Ask Codex to do anything", "  62% context left · ? for shortcuts"}, notices...)
	for name, c := range map[string]struct {
		lines   []string
		family  string
		pct     int
		measure ContextMeasure
		ok      bool
	}{
		// Red on the fixed window: the figure sits 5 non-blank lines up.
		"claude, a taller footer": {claudeTall, "claude", 7, UntilAutoCompact, true},
		"codex, a taller footer":  {codexTall, "codex", 62, ContextWindow, true},
		// Red on the fixed window: a short footer brings transcript text
		// within 4 lines of the bottom, but it is above the prompt box.
		"claude, a figure just above the box":   {[]string{"⏺ It said Context left until auto-compact: 7%", probeRule, "❯ ", probeRule}, "claude", 0, "", false},
		"codex, a figure just above the prompt": {[]string{"• It said 62% context left", "› Ask Codex to do anything", "  ? for shortcuts"}, "codex", 0, "", false},
		// No composer, no footer to read.
		"claude, no composer box": {[]string{"  Context left until auto-compact: 7%"}, "claude", 0, "", false},
		"codex, no prompt line":   {[]string{"  62% context left"}, "codex", 0, "", false},
		// One rule is no composer box: the box is the last two.
		"claude, one rule is no box": {[]string{probeRule, "  Context left until auto-compact: 7%"}, "claude", 0, "", false},
		// Blind F1 at fb7343b3: two rules in the transcript with no `❯`
		// prompt between them are no composer box, so a quoted figure under
		// them is not the footer.
		"claude, two transcript rules and no composer": {[]string{"⏺ Section one", probeRule, "  some reply text", probeRule, "  Context left until auto-compact: 7%"}, "claude", 0, "", false},
		"claude, two adjacent transcript rules":        {[]string{"⏺ Done.", probeRule, probeRule, "  Context left until auto-compact: 7%"}, "claude", 0, "", false},
		// Blind delta F1 at 418c32ee: a line that only starts with `❯` is
		// not the composer's prompt, which is `❯` then a space or nothing.
		"claude, a ❯-prefixed transcript line between rules": {[]string{probeRule, "❯quoted text", probeRule, "  Context left until auto-compact: 7%"}, "claude", 0, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			pct, m, ok := ContextLeft(probeScreen(c.lines...), c.family)
			if pct != c.pct || m != c.measure || ok != c.ok {
				t.Fatalf("ContextLeft = %d, %q, %v; want %d, %q, %v", pct, m, ok, c.pct, c.measure, c.ok)
			}
		})
	}
}

// cli#3465 item 4: a family word counts only as a whole word: at the start or
// after a non-letter, and followed by the end or a non-letter (digits may
// follow). A name holding one only inside a longer word is on no list.
func TestModelFamilyWholeWord3465(t *testing.T) {
	for model, want := range map[string]string{
		// Red on substring matching.
		"Akimi 2": "", "Opusculum 1": "", "Sonnetina 3": "", "Haikuish": "", "Fableworks 1": "", "Xglm 4": "",
		// Kept, green before and after.
		"glm-5.3": "glm", "glm5": "glm", "GLM 5.3": "glm", "Kimi K3": "kimi", "kimi-k3": "kimi",
		"Sonnet 5.5": "claude", "claude-opus-5-5": "claude", "Fable 5.2": "claude", "Opus 5.5": "claude",
		"claude-haiku-5-5": "claude", "Mystery 9": "",
		// Blind F2 at fb7343b3: a name beginning claude is claude, whatever
		// other family word it holds.
		"Claude Kimi": "claude", "claude-glm-5": "claude", "Claude GLM 5": "claude",
	} {
		if got := ModelFamily(model); got != want {
			t.Errorf("ModelFamily(%q) = %q, want %q", model, got, want)
		}
	}
}
