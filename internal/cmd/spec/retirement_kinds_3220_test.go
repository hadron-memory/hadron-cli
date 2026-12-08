package spec

import (
	"testing"
)

// Every kind the listing can read from an abstract survives the word round trip
// the register uses: one list of kinds feeds both directions (cli#3220 item 3).
func TestEveryRescindKindSurvivesTheWordRoundTrip3220(t *testing.T) {
	if len(rescindKinds) < 2 {
		t.Fatalf("rescindKinds = %v, want at least withdrawn and rescinded", rescindKinds)
	}
	for _, k := range rescindKinds {
		abstract := k.prefixWord + " (2026-11-20); because"
		if got := rescindKind(abstract); got != k.kind {
			t.Errorf("rescindKind(%q) = %q, want %q", abstract, got, k.kind)
		}
		if got := (replacement{Replaced: true, Kind: k.kind}).word(); got != k.kind {
			t.Errorf("word() of kind %q = %q", k.kind, got)
		}
		if got := kindOfWord(k.kind); got != k.kind {
			t.Errorf("kindOfWord(%q) = %q: a kind the abstract can carry is dropped on the way back", k.kind, got)
		}
	}
	if kindOfWord("replaced") != "" || kindOfWord("retired") != "" || kindOfWord("") != "" {
		t.Error("a word that is not a rescind kind must map to no kind")
	}
}
