package team

import (
	"fmt"
	"testing"
)

// #3358 blind F1: recover's exit-7 filter fails closed. Only a not-visible entry is let through; an error entry, an
// entry of an unknown kind and an entry with no kind all make recover exit 7.
func TestRecoverFailedSectionsFailClosed3346(t *testing.T) {
	got := failedSections([]recoverUnavailableDTO{
		{Section: "bootPrompt", Kind: recoverUnavailableNotVisible},
		{Section: "worker", Kind: recoverUnavailableError},
		{Section: "tasks"},
		{Section: "mentions", Kind: "something-new"},
	})
	if want := "[worker tasks mentions]"; fmt.Sprint(got) != want {
		t.Errorf("failed sections %v, want %s: every entry but a not-visible one fails the command", got, want)
	}
	if got := failedSections([]recoverUnavailableDTO{{Section: "bootPrompt", Kind: recoverUnavailableNotVisible}}); len(got) != 0 {
		t.Errorf("a not-visible boot prompt alone fails nothing, got %v", got)
	}
}
