package cmd

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3334: polish left from #3331 on the requester-limit advice. Each pin is red on main.

func requesterLimitSeen3334(t *testing.T, server string) (string, int) {
	t.Helper()
	reply := `{"errors":[{"message":"` + server + `","extensions":{"code":"SECRET_CHANGE_REQUESTER_LIMIT"}}],"data":null}`
	return renderedNoEcho3029(t, map[string]string{"CreateSecretProtected": reply},
		"secret", "create", "--name", "k", "--scope", "app", "--owner", "hrn:app:acme.com:ops", "--kind", "generic", "--value-file", valueFile3280(t), "--protected")
}

// Item 1: a server sentence already ending in ! or ? takes no extra period; one ending in none of . ! ? gets one.
func TestSecretChangeRequesterLimitPunctuation3334(t *testing.T) {
	for _, c := range []struct{ server, want string }{
		{"Slow down!", "Slow down! Withdraw"},
		{"Too many open?", "Too many open? Withdraw"},
		{"Too many open.", "Too many open. Withdraw"},
		{"Too many open", "Too many open. Withdraw"},
	} {
		seen, code := requesterLimitSeen3334(t, c.server)
		if code != exitcode.Conflict || !strings.Contains(seen, c.want) {
			t.Errorf("server %q: exit %d, want %q in:\n%s", c.server, code, c.want, seen)
		}
		if strings.Contains(seen, "!.") || strings.Contains(seen, "?.") {
			t.Errorf("server %q: a stray period after ! or ?:\n%s", c.server, seen)
		}
	}
}

// Item 4: the per-secret and App-limit sentences say where the request id comes from.
func TestSecretChangeLimitSentencesSayWhereTheIDComesFrom3334(t *testing.T) {
	for _, code := range []string{"SECRET_CHANGE_REQUEST_LIMIT", "SECRET_CHANGE_APP_LIMIT"} {
		reply := `{"errors":[{"message":"x","extensions":{"code":"` + code + `"}}],"data":null}`
		seen, _ := renderedNoEcho3029(t, map[string]string{"CreateSecretProtected": reply},
			"secret", "create", "--name", "k", "--scope", "app", "--owner", "hrn:app:acme.com:ops", "--kind", "generic", "--value-file", valueFile3280(t), "--protected")
		if !strings.Contains(seen, "withdraw <request-id> (the id printed when it was staged)") {
			t.Errorf("%s must say where the id comes from:\n%s", code, seen)
		}
	}
}
