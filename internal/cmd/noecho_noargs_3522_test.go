package cmd

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// refused3522 runs argv the way Execute does: the unknown-subcommand probe first, then cobra. It returns
// the message the operator sees (stderr in text mode, the envelope's message under --json) and everything
// written to both streams.
func refused3522(t *testing.T, jsonMode bool, argv ...string) (message, seen string) {
	t.Helper()
	f, out := testFactory(t)
	var stderr strings.Builder
	f.IOStreams.ErrOut = &stderr
	args := append([]string{}, argv...)
	if jsonMode {
		args = append(args, "--json")
	}
	var code int
	if probedJSON, err := checkUnknownSubcommand(args); err != nil {
		f.JSON = probedJSON
		code = renderError(f, err)
	} else {
		root := NewRootCmd(f)
		root.SetArgs(args)
		err := root.Execute()
		if err == nil {
			t.Fatalf("%v: want a refusal", args)
		}
		code = renderFailure(f, args, err)
	}
	if code != exitcode.Usage {
		t.Errorf("%v: exit = %d, want %d", args, code, exitcode.Usage)
	}
	seen = out.String() + stderr.String()
	if !jsonMode {
		return strings.TrimSuffix(strings.TrimPrefix(stderr.String(), "hadron: "), "\n"), seen
	}
	var envelope struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out.String()), &envelope); err != nil {
		t.Fatalf("%v: stdout is not the error envelope: %v: %q", args, err, out.String())
	}
	if envelope.Error.Code != exitcode.Usage {
		t.Errorf("%v: envelope code = %d, want %d", args, envelope.Error.Code, exitcode.Usage)
	}
	return envelope.Error.Message, seen
}

func unexpectedArgument3522(path string) string {
	return `unexpected argument for "` + path + `" (the value given is not shown): this command takes no positional arguments; run "` + path + ` --help"`
}

// cli#3522: a stray positional on a command that takes none and has no subcommands is not an unknown
// command. Two groups, so the answer is shared and not one command's.
func TestStrayPositionalOnALeafSaysUnexpectedArgument3522(t *testing.T) {
	for _, tc := range []struct {
		path string
		argv []string
	}{
		{"hadron node create", []string{"node", "create", "foo", "--name", "x", "--content", "y"}},
		{"hadron auth status", []string{"auth", "status", "foo"}},
	} {
		for _, jsonMode := range []bool{false, true} {
			got, _ := refused3522(t, jsonMode, tc.argv...)
			if want := unexpectedArgument3522(tc.path); got != want {
				t.Errorf("%v json=%v:\n got %q\nwant %q", tc.argv, jsonMode, got, want)
			}
		}
	}
}

// The stray value can be a pasted secret: it appears in neither stream, in either mode.
func TestStrayPositionalOnALeafIsNeverEchoed3522(t *testing.T) {
	const secret = "hdr_user_SECRET123"
	for _, jsonMode := range []bool{false, true} {
		got, seen := refused3522(t, jsonMode, "node", "create", secret, "--name", "x")
		if want := unexpectedArgument3522("hadron node create"); got != want {
			t.Errorf("json=%v: got %q, want %q", jsonMode, got, want)
		}
		if strings.Contains(strings.ToLower(seen), "secret123") {
			t.Errorf("json=%v: shows the value: %q", jsonMode, seen)
		}
	}
}

// A mistyped command name keeps "unknown command": under a group, at the root, and under a runnable
// command that takes no positionals but has subcommands (cobra words that one like a leaf's refusal).
func TestMistypedCommandsStillSayUnknownCommand3522(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		want string
	}{
		{[]string{"node", "creat"}, `unknown command for "hadron node" (the name given is not shown); did you mean "create"?`},
		{[]string{"zzqx"}, `unknown command for "hadron" (the name given is not shown)`},
		{[]string{"team", "register", "lst"}, `unknown command for "hadron team register" (the name given is not shown)`},
		{[]string{"billing", "prices", "zzqx"}, `unknown command for "hadron billing prices" (the name given is not shown)`},
		{[]string{"team", "attention", "zzqx"}, `unknown command for "hadron team attention" (the name given is not shown)`},
		{[]string{"team", "host", "sweep", "zzqx"}, `unknown command for "hadron team host sweep" (the name given is not shown)`},
	} {
		for _, jsonMode := range []bool{false, true} {
			got, seen := refused3522(t, jsonMode, tc.argv...)
			if got != tc.want {
				t.Errorf("%v json=%v:\n got %q\nwant %q", tc.argv, jsonMode, got, tc.want)
			}
			if typed := tc.argv[len(tc.argv)-1]; typed != "creat" && strings.Contains(seen, typed) {
				t.Errorf("%v json=%v: shows the typed name: %q", tc.argv, jsonMode, seen)
			}
		}
	}
}

// A path the walk cannot resolve keeps the wording cobra's refusal already had.
func TestUnresolvedPathKeepsUnknownCommand3522(t *testing.T) {
	for _, path := range []string{"hadron node nosuch", "other node create", "hadron"} {
		got := withoutEchoedCommand(errors.New(`unknown command "zz" for "` + path + `"`)).Error()
		if want := `unknown command for "` + path + `" (the name given is not shown)`; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// Only cobra's "unknown command" wording is replaced: its other quoted refusal keeps its own on a leaf.
func TestInvalidArgumentOnALeafKeepsItsWording3522(t *testing.T) {
	got := withoutEchoedCommand(errors.New(`invalid argument "zz" for "hadron node create"`)).Error()
	if want := `invalid argument for "hadron node create" (the name given is not shown)`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
