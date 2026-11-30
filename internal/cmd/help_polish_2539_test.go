package cmd

import (
	"strings"
	"testing"
)

// hadron-cli#2539 (Refs #1056): wording pins for the utility-page help polish.
// Each phrase is a claim a reader acts on, so a revert must fail here.
func TestHelpPolish2539(t *testing.T) {
	cases := []struct {
		argv    []string
		want    []string
		notWant []string
	}{
		{[]string{"server-info", "--help"}, []string{"(queried anonymously — server-info is public)"}, []string{"(queried anonymously ...)"}},
		{[]string{"--help"}, []string{"check that you are signed in", "the saved org and search scope", "never ran that command", "check that you are signed in (needs the network)"}, []string{"ask whether this request's credential"}},
		{[]string{"config", "get", "--help"}, []string{`{"server": "https://srv.hadronmemory.com"}`}, nil},
		{[]string{"config", "set", "--help"}, []string{"✓ <key> = <value>", "Removing prints '✓ <key> = ' with nothing after the equals sign"}, nil},
		{[]string{"config", "list", "--help"}, []string{"Every value is a\nstring"}, nil},
		{[]string{"version", "--help"}, []string{"release archive", "/releases", "The numbers are those of your build", "hadron dev (none, unknown)"}, nil},
		// The schema link is main's file, which can be ahead of or behind the
		// server; and "a test server" alone says nothing a reader can act on.
		{[]string{"api", "--help"}, []string{"newer or older than that file", "data you can afford to lose", "hadron memory set", "hadron auth login --server <url>"}, []string{"a server newer than that file can have fields", "try a mutation on a test server first"}},
		// /etc/bash_completion.d/ is root's: a plain redirect there fails.
		{[]string{"completion", "bash", "--help"}, []string{"~/.local/share/bash-completion/completions/hadron", "sudo tee /etc/bash_completion.d/hadron", "source <(hadron completion bash)", "$(brew --prefix)/etc/bash_completion.d/hadron", "--no-descriptions"}, []string{"hadron completion bash > /etc/bash_completion.d/hadron"}},
		// The per-user path is searched from bash-completion 2.11; "2 or
		// later" overclaimed. Older versions keep the source line.
		{[]string{"completion", "bash", "--help"}, []string{"bash-completion 2.11 or later", "older version"}, []string{"bash-completion 2 or later"}},
		// zsh's Linux line writes into a system directory that usually needs
		// root; say so and give a user-level alternative.
		{[]string{"completion", "zsh", "--help"}, []string{"usually needs root", "sudo tee", "~/.zfunc", "source <(hadron completion zsh)", "--no-descriptions"}, nil},
	}
	for _, c := range cases {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(c.argv)
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", c.argv, err)
		}
		got := out.String()
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%v help lacks %q", c.argv, w)
			}
		}
		for _, w := range c.notWant {
			if strings.Contains(got, w) {
				t.Errorf("%v help still has %q", c.argv, w)
			}
		}
	}
}
