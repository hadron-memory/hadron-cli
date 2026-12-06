package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3685: the seat P3s deferred from #3683 (`hadron team dark`, cli#3093).

// Item 1: the renderer prints any non-null age whatever the role (the nil-role fixture shows 720s), so the help must
// not say the age is "-" for no role.
func TestTeamDarkHelpDoesNotPromiseDashForNoRole3685(t *testing.T) {
	_, help, err := runTeamTask(t, darkResponses3093(darkHealth3093(false, "", darkWorkers3093)), "team", "dark", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if flat := strings.Join(strings.Fields(help), " "); strings.Contains(flat, "no role") {
		t.Errorf("help claims a dash for no role, which the renderer does not do:\n%s", help)
	}
}

// Item 2: on a refusal the CLI adds nothing to stderr (no membership hint): it is empty or the server's text alone.
func TestTeamDarkRefusalAddsNothingToStderr3685(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		r := darkResponses3093(appRefusal1847("APP_NOT_FOUND", appNotFoundMessage1847))
		argv := []string{"team", "dark", "--app", "acme.com:eng-team"}
		if asJSON {
			argv = append(argv, "--json")
		}
		_, out, errOut, err := runTeamTaskAll1524(t, r, argv...)
		if exitCodeFor(err) != exitcode.NotFound || out != "" {
			t.Fatalf("json=%v: exit %d (%v), stdout %q", asJSON, exitCodeFor(err), err, out)
		}
		if errOut != "" && strings.TrimSpace(errOut) != appNotFoundMessage1847 {
			t.Errorf("json=%v: stderr must carry only the server's error, got %q", asJSON, errOut)
		}
	}
}

const darkEsc3685 = "\u001b[31m\u001b]0;pwn\u0007\u202e"

func darkJSONEsc3685(s string) string {
	return strings.NewReplacer("\u001b", `\u001b`, "\u0007", `\u0007`, "\u202e", `\u202e`).Replace(s)
}

// Item 3: a worker name, role or episode start that carries escape or bidi sequences is neutralised in the text
// form, each field on its own so dropping SafeCell on any one of them fails here. --json keeps the original value.
func TestTeamDarkNeutralisesServerText3685(t *testing.T) {
	for _, field := range []string{"name", "role", "episodeStart"} {
		t.Run(field, func(t *testing.T) {
			name, role, start := "Bo", "qa", "2026-12-06T10:00:00Z"
			switch field {
			case "name":
				name += darkEsc3685
			case "role":
				role += darkEsc3685
			case "episodeStart":
				start += darkEsc3685
			}
			workers := `[{"workerId":"wkr-bo","role":"` + darkJSONEsc3685(role) + `","oldestWakeAgeSeconds":5}]`
			r := darkResponses3093(darkHealth3093(true, darkJSONEsc3685(start), workers))
			r[darkNames3093] = `{"data":{"teamRoster":{"workers":[{"worker":{"id":"wkr-bo","kind":"WORKER","name":"` +
				darkJSONEsc3685(name) + `","urn":"hrn:worker:acme.com:eng:bo"}}]}}}`
			_, out, err := runTeamTask(t, r, "team", "dark")
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{"\u001b", "\u0007", "\u202e"} {
				if strings.Contains(out, bad) {
					t.Fatalf("%s: output carries %q:\n%q", field, bad, out)
				}
			}
			if !strings.Contains(out, "Bo") || !strings.Contains(out, "qa") {
				t.Fatalf("%s: the safe text must still show:\n%s", field, out)
			}
			_, js, err := runTeamTask(t, r, "team", "dark", "--json")
			if err != nil {
				t.Fatal(err)
			}
			var got darkDTO3093
			if err := json.Unmarshal([]byte(js), &got); err != nil || len(got.Workers) != 1 {
				t.Fatalf("%s: not the dark JSON (%v):\n%s", field, err, js)
			}
			switch field {
			case "name":
				if got.Workers[0].Name == nil || *got.Workers[0].Name != name {
					t.Fatalf("name: --json must keep %q, got %v", name, got.Workers[0].Name)
				}
			case "role":
				if got.Workers[0].Role == nil || *got.Workers[0].Role != role {
					t.Fatalf("role: --json must keep %q, got %v", role, got.Workers[0].Role)
				}
			default:
				if got.EpisodeStart == nil || *got.EpisodeStart != start {
					t.Fatalf("episodeStart: --json must keep %q, got %v", start, got.EpisodeStart)
				}
			}
		})
	}
}

// Item 4: the `app:` line is built from the App's URN and display name, both server text.
func TestTeamDarkAppLineNeutralisesIdentity3685(t *testing.T) {
	for _, field := range []string{"urn", "name"} {
		t.Run(field, func(t *testing.T) {
			urn, name := "hrn:app:acme.com:eng", "Eng"
			if field == "urn" {
				urn += darkEsc3685
			} else {
				name += darkEsc3685
			}
			r := darkResponses3093(darkHealth3093(false, "", darkWorkers3093))
			r["TeamAppIdentity"] = `{"data":{"app":{"id":"` + darkApp3093 + `","urn":"` + darkJSONEsc3685(urn) + `","name":"` + darkJSONEsc3685(name) + `"}}}`
			_, out, err := runTeamTask(t, r, "team", "dark")
			if err != nil {
				t.Fatal(err)
			}
			line := strings.SplitN(out, "\n", 2)[0]
			if !strings.HasPrefix(line, "app: hrn:app:acme.com:eng") {
				t.Fatalf("the app line must still name the App: %q", line)
			}
			for _, bad := range []string{"\u001b", "\u0007", "\u202e"} {
				if strings.Contains(line, bad) {
					t.Fatalf("app line carries %q: %q", bad, line)
				}
			}
		})
	}
}
