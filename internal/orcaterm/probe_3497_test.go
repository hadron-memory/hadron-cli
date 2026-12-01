package orcaterm

import "testing"

// cli#3497: Codex draws transcript prompts and menu options with `›` too, so
// with the composer hidden the last `›` line can be a transcript line. The
// footer counts only under a recognized composer: every non-blank line below
// the `›` line is footer-shaped.

// A hidden composer: the last `›` line is the user's earlier prompt, and the
// reply below it quotes a footer.
func hiddenComposer(quoted string) *Screen {
	return probeScreen(
		"• Done.",
		"› what does the footer say?",
		"• It reads:",
		"  "+quoted,
	)
}

func TestCodexContextNeedsARecognizedComposer3497(t *testing.T) {
	if pct, m, ok := ContextLeft(hiddenComposer("62% context left · ? for shortcuts"), "codex"); ok {
		t.Fatalf("ContextLeft = %d, %q, true under a transcript › line; want not shown", pct, m)
	}
	// A one-line reply quoting the whole footer is footer-shaped once
	// squashed, but a transcript item starts at column 0 and a footer line is
	// indented.
	oneLine := probeScreen("› what does the footer say?", "• 62% context left · ? for shortcuts")
	if pct, m, ok := ContextLeft(oneLine, "codex"); ok {
		t.Fatalf("ContextLeft = %d, %q, true under a one-line reply; want not shown", pct, m)
	}
	if pct, m, ok := ContextLeft(scratchScreen(t, "x24-model-menu"), "codex"); ok {
		t.Fatalf("ContextLeft on the model menu = %d, %q, true; want not shown", pct, m)
	}
}

func TestCodexModelNeedsARecognizedComposer3497(t *testing.T) {
	if model, ok := ShownModel(hiddenComposer("GPT-6.1 Terra medium · ~/orca/workspaces/hadron-cli/x"), "codex"); ok {
		t.Fatalf("ShownModel = %q under a transcript › line; want not shown", model)
	}
	if model, ok := ShownModel(scratchScreen(t, "x24-model-menu"), "codex"); ok {
		t.Fatalf("ShownModel on the model menu = %q; want not shown", model)
	}
}

// A recognized composer keeps its reading: the live footer, a blanked
// multi-line draft (Orca blanks the draft's text in the tail), and the
// recorded captures.
func TestCodexComposerKeepsItsFooter3497(t *testing.T) {
	if model, ok := ShownModel(probeScreen(codexLive...), "codex"); !ok || model != "GPT-6.1 Terra" {
		t.Fatalf("ShownModel(codexLive) = %q, %v; want GPT-6.1 Terra", model, ok)
	}
	draft := probeScreen("›", "", "", "  GPT-6.1-Sol default · ~/orca/x", "  62% context left · ? for shortcuts")
	if pct, _, ok := ContextLeft(draft, "codex"); !ok || pct != 62 {
		t.Fatalf("ContextLeft under a blanked draft = %d, %v; want 62", pct, ok)
	}
	for _, name := range []string{"x01-start", "x02-draft", "x04-ml", "x20-working", "x21-done"} {
		if model, ok := ShownModel(scratchScreen(t, name), "codex"); !ok || model != "GPT-6.1-Sol" {
			t.Errorf("ShownModel(%s) = %q, %v; want GPT-6.1-Sol", name, model, ok)
		}
	}
}
