package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/agentic"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3521: under --json, a failure that wrote nothing to stdout puts its
// `{"error":{…}}` envelope on STDOUT (renderError, #334). The agentic usage help
// said stderr for two such paths. These pins drive both paths through the real
// command AND renderError with the two streams captured apart, so the help is
// checked against what the binary does rather than against a reading of it.
//
// They are coverage pins, green on main: the behaviour was right, the help was
// wrong. The mutant they exist to kill is renderError writing the envelope to
// stderr, which fails the stdout AND the stderr assertion of each.

// jsonErrorEnvelope3521 parses stdout as exactly one error envelope.
func jsonErrorEnvelope3521(t *testing.T, stdout string) (code int, message string) {
	t.Helper()
	var env struct {
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil || env.Error == nil {
		t.Fatalf("stdout must be one {\"error\":{code,message}} envelope, got %q (%v)", stdout, err)
	}
	if dec.More() {
		t.Fatalf("stdout must hold one JSON document, got %q", stdout)
	}
	return env.Error.Code, env.Error.Message
}

func TestImportTreeRefusalJSONEnvelopeOnStdout3521(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "docs")
	writeTree(t, dir)
	srv := conflictAfterServer(t, 0) // the first create is refused: nothing lands

	f, out := testFactory(t)
	errOut := captureErrOut(f)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "import", "-r", dir, "-m", "acme.com::kb", "--json", "--server", srv.URL})
	err := root.Execute()
	if err == nil {
		t.Fatal("a refused recursive import must fail")
	}
	if got := renderError(f, err); got != exitcode.Conflict {
		t.Fatalf("want exit %d, got %d (%v)", exitcode.Conflict, got, err)
	}

	// Stderr first and non-fatal, so a misrouted envelope fails both assertions.
	if got := errOut(); got != "" {
		t.Errorf("stderr must be empty under --json, got %q", got)
	}
	code, msg := jsonErrorEnvelope3521(t, out.String())
	if code != exitcode.Conflict {
		t.Errorf("envelope code: want %d, got %d", exitcode.Conflict, code)
	}
	if msg == "" {
		t.Error("envelope message must carry the refusal")
	}
	if strings.Contains(out.String(), "nodesCreated") {
		t.Errorf("nothing landed, so no summary may precede the envelope: %q", out.String())
	}
}

func TestSessionEndHandoffRescueJSONEnvelopeOnStdout3521(t *testing.T) {
	const prose = "Shipped #3508. Do not re-run the register sweep."
	bindWorktree(t)
	gql, _ := captureGraphQL(t, map[string]string{
		"EndTeamSession": `{"errors":[{"message":"The handoff could not be written, so the session was NOT ended.",` +
			`"extensions":{"code":"HANDOFF_WRITE_FAILED","sessionId":"ses_1"}}]}`,
	})
	f, out := testFactory(t)
	f.IOStreams.In = strings.NewReader(prose)
	errOut := captureErrOut(f)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "end", "--handoff", "-", "--json", "--server", gql.URL})
	err := root.Execute()
	if err == nil {
		t.Fatal("a failed end must still fail")
	}
	exit := renderError(f, err)
	if exit == 0 {
		t.Fatalf("a failed end must exit non-zero (%v)", err)
	}

	// Stderr first and non-fatal, so a misrouted envelope fails both assertions.
	if got := errOut(); got != "" {
		t.Errorf("stderr must be empty under --json: the rescue rides in the envelope, got %q", got)
	}
	code, msg := jsonErrorEnvelope3521(t, out.String())
	if code != exit {
		t.Errorf("envelope code %d must equal the exit code %d", code, exit)
	}

	// The recovery path: the prose is at the path the envelope names.
	m := regexp.MustCompile(`saved to (\S+);`).FindStringSubmatch(msg)
	if m == nil {
		t.Fatalf("the envelope message must name the saved file: %s", msg)
	}
	path := m[1]
	t.Cleanup(func() { _ = os.Remove(path) })
	saved, rerr := os.ReadFile(path) // #nosec G304 — path came from our own output
	if rerr != nil || string(saved) != prose {
		t.Fatalf("the rescued handoff must be the prose at %s: %q (%v)", path, saved, rerr)
	}
	// The retry details, carried in the envelope.
	for _, want := range []string{
		"was NOT recorded",    // the server answered: a fact, not a guess
		"--handoff-file",      // the retry reads the rescued file
		path,                  // ... this one
		"--session s-new",     // the bound session it ends
		"--server " + gql.URL, // the server the failed call used
		"--json",              // an agent chose --json; the retry keeps it
		"cannot double-write", // why retrying is safe
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the envelope message must carry %q: %s", want, msg)
		}
	}
}

// The help regression: each corrected statement is present, the details it
// carried are kept, and no sentence in either section puts the --json error
// envelope on stderr again. Red on main's two wrong sentences.
func TestAgenticUsageJSONErrorStreams3521(t *testing.T) {
	doc := strings.Join(strings.Fields(agentic.Doc()), " ") // the help wraps lines

	section := func(t *testing.T, from, to string) string {
		t.Helper()
		i := strings.Index(doc, from)
		if i < 0 {
			t.Fatalf("anchor %q not found in agentic-usage.md", from)
		}
		j := strings.Index(doc[i:], to)
		if j < 0 {
			t.Fatalf("end anchor %q not found after %q", to, from)
		}
		return doc[i : i+j+len(to)]
	}
	// A clause (split at '.' or ';') that sends the error envelope to stderr. The
	// text-mode clauses ("text mode writes the error to stderr", "Without `--json`
	// the notice goes to stderr") name no envelope and stay legal.
	envelopeOnStderr := regexp.MustCompile(`(?i)[^.;]*envelope[^.;]*\bstderr\b[^.;]*`)

	cases := []struct {
		name, from, to string
		want           []string
	}{
		{
			name: "recursive import refusal",
			from: "Import is create-only",
			to:   "(#1231)",
			want: []string{
				"When that refusal leaves nothing created, text mode writes the error to stderr; " +
					"with `--json`, the error envelope is written to stdout (exit 5).",
				"A failure after some node landed still prints the summary of what landed, then the error (#1231)",
			},
		},
		{
			name: "session end handoff rescue",
			from: "IF THE END FAILS WHILE CARRYING A HANDOFF",
			to:   "as human text.",
			want: []string{
				"SAVES THE PROSE** to a temp file and reports the path with the retry that recovers it",
				"ready-to-run on POSIX; raw argument values on Windows",
				"**Under `--json` the saved-file path and retry details are folded into the error envelope's `message`** " +
					"and the envelope is written to stdout",
				"Without `--json` the notice goes to stderr as human text.",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sec := section(t, c.from, c.to)
			for _, w := range c.want {
				if !strings.Contains(sec, w) {
					t.Errorf("the section must say %q:\n%s", w, sec)
				}
			}
			for _, bad := range envelopeOnStderr.FindAllString(sec, -1) {
				t.Errorf("the --json error envelope goes to stdout (renderError, #334), not stderr: %q", strings.TrimSpace(bad))
			}
		})
	}
}
