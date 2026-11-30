package cmdutil

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestShellQuoteSurvivesTheShell(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX sh")
	}
	for _, s := range []string{"", "plain", "hrn:mem:a.com:b", "two words", `$HOME`, "`id`", `$(x)`,
		`isn't`, `"q"`, `back\slash`, "tab\there", "line\nbreak", "!event", "a*b?[c]", "~user", "x=1;y|z&"} {
		cmd := exec.Command(sh, "-c", `printf '%s' `+ShellQuote(s))
		cmd.Env = []string{"HOME=/expanded", "PATH=/nonexistent"}
		out, err := cmd.Output()
		if err != nil || string(out) != s {
			t.Errorf("ShellQuote(%q) = %s gave %q (err %v)", s, ShellQuote(s), out, err)
		}
	}
	if ShellQuote("msg:010:02") != "msg:010:02" {
		t.Error("a plain citation stays bare")
	}
}

// A direct pin of the quoting itself, no shell spawned (cli#3024): a metacharacter-bearing
// value must come out as ONE single-quoted word with every ' escaped the POSIX way, and a
// word no shell treats specially must stay bare. The survive-the-shell test above proves the
// contract end to end but skips where no POSIX sh exists; this pin stands alone, so the
// one-word guarantee holds wherever ShellQuote is relied on (e.g. the host-list continue hint).
func TestShellQuotePinsOneWordDirectly_3024(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"plain", "plain"},
		{"hrn:app:acme.com:ops", "hrn:app:acme.com:ops"},
		{"https://srv.example/?a=b&c=d", `'https://srv.example/?a=b&c=d'`},
		{"two words", `'two words'`},
		{"it's", `'it'\''s'`},
		{`$(x)`, `'$(x)'`},
		{"`id`", "'`id`'"},
		{`back\slash`, `'back\slash'`},
		{"line\nbreak", "'line\nbreak'"},
		{"a#comment", `'a#comment'`},
		{"ünïcode-örca", `'ünïcode-örca'`},
		// A leading dash is one bare POSIX word (cli#3024): the shell does not split or
		// expand it — whether the RECEIVING command reads it as an option is its concern,
		// not the quote's; a value slot (as the hint uses these) takes it as-is.
		{"-leading-dash", "-leading-dash"},
		{"", `''`},
	} {
		if got := ShellQuote(tc.in); got != tc.want {
			t.Errorf("ShellQuote(%q) = %q, want the one word %q", tc.in, got, tc.want)
		}
	}
}

// The platform posture for suggested commands is stated, not implied (cli#2822, branch (a)):
// every place that carries quoting-adjacent text says the same sentence, so a reader on
// Windows learns where to run what the CLI suggests. Pins the sentence in the README, the
// ShellQuote doc comment and the slack plan doc.
func TestSuggestedCommandsPosixAssumptionIsStated_2822(t *testing.T) {
	sentence := strings.ToLower("suggested commands are POSIX shell syntax; on Windows run them from WSL or Git Bash")
	for _, path := range []string{"../../README.md", "shellquote.go", "../../docs/plans/slack-connect-disconnect.md"} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// Collapse comment markers and line wraps so a wrapped sentence still matches.
		text := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(string(b), "\n//", "\n")), " "))
		if !strings.Contains(text, sentence) {
			t.Errorf("%s does not state %q", path, sentence)
		}
	}
}
