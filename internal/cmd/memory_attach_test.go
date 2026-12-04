package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3185 (C2): attach takes any readable memory but `system`, leaves it
// unchanged, and works for several Apps (hadron-server#5185, cor:dmo:060:20 "An
// attached memory"; cor:dmo:060:22 for what it gives). Refusal codes are the A3
// table's.
const attachedKnowledge = `{"id":"m3","urn":"hrn:mem:acme.com:kb","name":"Knowledge","shortDescription":null,
	"class":"knowledge","visibility":null,"organizationId":"o1",
	"isEncrypted":false,"maxRevCount":10,"updatedAt":"2026-07-14T00:00:00Z"}`

func attachArgs(extra ...string) []string {
	return append([]string{"memory", "attach", "hrn:mem:acme.com:kb", "--app", "hrn:app:acme.com:coach"}, extra...)
}

// hadron-cli#3350: attaching puts a memory in the App's scope and gives access to
// nobody (cor:dmo:060:22, cor:acl:140:02). The help and agentic-usage say so, and
// carry none of the retired interim read model or the word "link"
// (D-2026-11-26-001).
func TestMemoryAttachHelpStatesTheCurrentLaw3350(t *testing.T) {
	for _, args := range [][]string{{"memory", "attach", "--help"}, {"memory", "set", "--help"}, {"agentic-usage"}} {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetOut(f.IOStreams.Out)
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		// judgesAll: the whole text is judged for the attach law; for memory set only
		// its pointer to attach is.
		judgesAll := args[0] != "memory" || args[1] != "set"
		switch {
		case args[0] == "agentic-usage":
			i := strings.Index(text, "`memory attach")
			if i < 0 {
				t.Fatal("agentic-usage has no memory attach entry")
			}
			text = text[i:]
			if j := strings.Index(text, "\n- "); j > 0 {
				text = text[:j]
			}
		case !judgesAll:
			text = attachPointer(t, text)
		}
		flat := strings.Join(strings.Fields(text), " ")
		banned := []string{"link", "read-only", "stops working", "stop working", "so the App's key and its runs can", "owner is the App's owner", "inert for the key", "can read the memory but", "never reads more than you", "free-standing", "not belong to an App yet", "App's organization", "as if you had created", "your memory in that App", "must be caller-owned", "already-scoped", "cross-org"}
		for _, w := range banned {
			if containsWord(flat, w) {
				t.Errorf("%v still carries the retired wording %q:\n%s", args, w, flat)
			}
		}
		if !judgesAll {
			continue
		}
		for _, want := range []string{"gives access to nobody", "read grant", "memory's manager", "scope", "unchanged", "more than one App", "system", "inactive", "succeeds silently", "memory detach"} {
			if !strings.Contains(flat, want) {
				t.Errorf("%v missing %q:\n%s", args, want, flat)
			}
		}
	}
}

// attachPointer is the paragraph of memory set's help that holds its pointer to
// attach, raw (line breaks kept, so widths can be checked). The phrase is looked
// for in each paragraph with its whitespace flattened, so re-wrapping the help
// cannot hide it, and the paragraph end is the next blank line, never the end of
// the help.
func attachPointer(t *testing.T, help string) string {
	t.Helper()
	for _, para := range strings.Split(help, "\n\n") {
		if strings.Contains(strings.Join(strings.Fields(para), " "), "use memory attach") {
			return para
		}
	}
	t.Fatal("memory set help no longer points at memory attach")
	return ""
}

func TestAttachPointerIsOneParagraphWhateverTheWrap3367(t *testing.T) {
	help := "Settings:\n  --tag  x\n\nApps:\n  creates an app memory. To make one visible, use memory\n  attach: it puts a memory in the App's scope.\n\n  --class personal\n  a later paragraph with a link and system words\n"
	got := attachPointer(t, help)
	if !strings.Contains(got, "use memory\n  attach") || !strings.HasSuffix(got, "App's scope.") {
		t.Errorf("want the whole wrapped paragraph, got %q", got)
	}
	if strings.Contains(got, "later paragraph") || strings.Contains(got, "Settings") {
		t.Errorf("the pointer must stop at the paragraph's own blank lines, got %q", got)
	}
}

// containsWord reports whether phrase occurs in text as whole words, ignoring case:
// "link" is banned, "linked" and "unlinks" are not (hadron-cli#3367).
func containsWord(text, phrase string) bool {
	re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(phrase) + `\b`)
	return re.MatchString(text)
}

func TestContainsWordMatchesWholeWordsOnly3367(t *testing.T) {
	for _, c := range []struct {
		text, phrase string
		want         bool
	}{
		{"an attachment is a link", "link", true},
		{"A Link to the memory", "link", true},
		{"a link, not a memory", "link", true},
		{"see the linked issue", "link", false},
		{"detach unlinks nothing", "link", false},
		{"a hyperlink", "link", false},
		{"it is read-only here", "read-only", true},
		{"a read-onlyish word", "read-only", false},
		{"it may stop working", "stop working", true},
		{"the App's organization", "App's organization", true},
		{"the App's organizations", "App's organization", false},
		{"it may stop workings", "stop working", false},
	} {
		if got := containsWord(c.text, c.phrase); got != c.want {
			t.Errorf("containsWord(%q, %q) = %v, want %v", c.text, c.phrase, got, c.want)
		}
	}
}

// The user-visible help stays well-formed (hadron-cli#3367 items 1-2): the first
// sentence of attach's Long ends with a period, and memory set's attach pointer
// keeps the surrounding column width and the spec's words (cor:dmo:060:22).
func TestMemoryAttachHelpIsWellFormed3367(t *testing.T) {
	help := func(args ...string) string {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetOut(f.IOStreams.Out)
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	attach := help("memory", "attach", "--help")
	if !strings.Contains(attach, "so it is in the App's scope.\n") {
		t.Errorf("attach's first sentence must end with a period:\n%s", attach)
	}
	set := help("memory", "set", "--help")
	ptr := attachPointer(t, set)
	for _, line := range strings.Split(ptr, "\n") {
		if n := utf8.RuneCountInString(line); n > 80 {
			t.Errorf("a line of memory set's attach pointer is %d columns wide, want <= 80:\n%q", n, line)
		}
	}
	if flat := strings.Join(strings.Fields(ptr), " "); !strings.Contains(flat, "gives access to nobody") {
		t.Errorf("the pointer must keep the spec's words:\n%s", flat)
	}
}

// A class other than personal/private is sent with no client-side refusal; the
// output shows the memory's own URN, unchanged; --agent is optional and omitted
// from the request when not given, sent as given when it is.
func TestMemoryAttachSendsAnyClassAndAgentIsOptional3185(t *testing.T) {
	for name, c := range map[string]struct {
		extra     []string
		wantAgent any
	}{
		"no agent":   {nil, nil},
		"with agent": {[]string{"--agent", "agent1"}, "agent1"},
	} {
		t.Run(name, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{"AttachMemoryToApp": `{"data":{"attachMemoryToApp":` + attachedKnowledge + `}}`})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(attachArgs(c.extra...), "--server", gql.URL))
			if err := root.Execute(); err != nil {
				t.Fatalf("a knowledge memory must be sent, not refused client-side: %v", err)
			}
			var vars map[string]any
			_ = json.Unmarshal(captured["AttachMemoryToApp"], &vars)
			if got, sent := vars["agentRef"]; (c.wantAgent == nil && sent) || (c.wantAgent != nil && got != c.wantAgent) {
				t.Errorf("agentRef = %v (sent=%v), want %v", got, sent, c.wantAgent)
			}
			text := out.String()
			if !strings.Contains(text, "hrn:mem:acme.com:kb") || strings.Contains(text, " via ") {
				t.Errorf("text must show the memory's own URN and no agent hop:\n%s", text)
			}
		})
	}
}

// The A3 refusal table: each code maps to its stable exit, the server's message
// reaches the output, and the --json error carries the server code.
func TestMemoryAttachRefusalCodes3185(t *testing.T) {
	for name, c := range map[string]struct {
		code, message string
		ext           string
		exit          int
	}{
		"no user":         {"UNAUTHENTICATED", "Authentication required", "", exitcode.AuthRequired},
		"key, run, etc":   {"FORBIDDEN", "Forbidden", "", exitcode.Forbidden},
		"not readable":    {"MEMORY_NOT_FOUND", "Memory not found", "", exitcode.NotFound},
		"system memory":   {"UNSUPPORTED_MEMORY_CLASS", "A system memory cannot be attached to an App.", `,"memoryClass":"system"`, exitcode.Usage},
		"App uninstalled": {"APP_UNINSTALLED", "The App is uninstalled.", "", exitcode.Conflict},
	} {
		t.Run(name, func(t *testing.T) {
			reply := `{"data":null,"errors":[{"message":"` + c.message + `","path":["attachMemoryToApp"],"extensions":{"code":"` + c.code + `"` + c.ext + `}}]}`
			gql, _ := captureGraphQL(t, map[string]string{"AttachMemoryToApp": reply})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(attachArgs("--json"), "--server", gql.URL))
			err := root.Execute()
			if err == nil {
				t.Fatal("a refusal must fail")
			}
			if got := renderError(f, err); got != c.exit {
				t.Errorf("exit %d, want %d", got, c.exit)
			}
			var env struct {
				Error struct {
					Message    string `json:"message"`
					ServerCode string `json:"serverCode"`
				} `json:"error"`
			}
			if e := json.Unmarshal([]byte(out.String()), &env); e != nil {
				t.Fatalf("%v\n%s", e, out.String())
			}
			if !strings.Contains(env.Error.Message, c.message) {
				t.Errorf("the server's message must reach the output: %s", out.String())
			}
			if env.Error.ServerCode != c.code {
				t.Errorf("serverCode = %q, want %s: %s", env.Error.ServerCode, c.code, out.String())
			}
		})
	}
}

// A server that predates the link (agentRef still required) answers a missing
// argument with a validation error: it reaches the schema-skew mapping, not a raw
// error. The narrow bind keeps working when --agent is given.
func TestMemoryAttachOlderServerSkew3185(t *testing.T) {
	reply := `{"data":null,"errors":[{"message":"Field \"attachMemoryToApp\" argument \"agentRef\" of type \"ID!\" is required, but it was not provided.","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	gql, _ := captureGraphQL(t, map[string]string{"AttachMemoryToApp": reply})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append(attachArgs(), "--server", gql.URL))
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "out of sync") || exitCodeFor(err) != exitcode.Usage {
		t.Fatalf("want the schema-skew line (exit 2), got %v", err)
	}
	if !strings.Contains(err.Error(), "pass --agent") {
		t.Errorf("without --agent the skew line must say to pass it: %v", err)
	}
	// With --agent given the plain skew line stands: the hint would be noise.
	f2, _ := testFactory(t)
	root2 := NewRootCmd(f2)
	root2.SetArgs(append(attachArgs("--agent", "agent1"), "--server", gql.URL))
	if err2 := root2.Execute(); err2 == nil || strings.Contains(err2.Error(), "pass --agent") {
		t.Errorf("no hint when --agent was given: %v", err2)
	}
}

// No client-side rule decides what may be attached: the memory ref is sent as
// canonicalised and nothing else is read first.
func TestMemoryAttachDecidesNothingLocally3185(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{"AttachMemoryToApp": `{"data":{"attachMemoryToApp":` + attachedKnowledge + `}}`})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append(attachArgs(), "--server", gql.URL))
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if len(captured) != 1 {
		t.Errorf("attach must make exactly one call, made %d: %v", len(captured), captured)
	}
}

// cli#3603: the "pass --agent" hint is for schema skew. The same
// validation-shaped answer at a 5xx is the server failing: exit 1, the server's
// own message, no hint about an older server.
func TestMemoryAttach5xxValidationEnvelopeGetsNoAgentHint3603(t *testing.T) {
	const reply = `{"errors":[{"message":"Cannot query field \"x\"","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	for _, tc := range []struct {
		status   int
		wantHint bool
		wantExit int
	}{{503, false, exitcode.Error}, {400, true, exitcode.Usage}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/capabilities" {
				_, _ = w.Write([]byte(`{"capabilities":[]}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(reply))
		}))
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(append(attachArgs(), "--server", srv.URL))
		err := root.Execute()
		srv.Close()
		if err == nil {
			t.Fatalf("%d: want an error", tc.status)
		}
		if hint := strings.Contains(err.Error(), "pass --agent"); hint != tc.wantHint {
			t.Errorf("%d: --agent hint = %v, want %v: %v", tc.status, hint, tc.wantHint, err)
		}
		if got := exitCodeFor(err); got != tc.wantExit {
			t.Errorf("%d: exit = %d, want %d: %v", tc.status, got, tc.wantExit, err)
		}
	}
}
