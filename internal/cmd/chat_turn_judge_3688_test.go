package cmd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const ct3688Hint = "run the same command with the same --client-key to read the stored outcome (if the server stored none, that run makes the call); a new key is a new spend\n"

// ct3688Run returns stdout and what the command itself wrote to stderr.
func ct3688Run(t *testing.T, url string, args ...string) (string, string, error) {
	t.Helper()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append(args, "--server", url))
	err := root.Execute()
	return out.String(), f.IOStreams.ErrOut.(*strings.Builder).String(), err
}

func ct3688Turn(state, response string) string {
	return `{"data":{"runChatTurn":{"turnId":"turn1","state":"` + state + `","replayed":false,"assistantMessageId":null,"errorCode":null,"response":` + response + `}}}`
}

func ct3688Judge(state string) string {
	return `{"data":{"judgeChatReply":{"judgeId":"judge1","state":"` + state + `","replayed":false,"evaluated":false,"score":null,"rationale":null,"errorCode":null}}}`
}

// Item 1: an unfinished result (exit 5) says how to read the stored outcome,
// once, on stderr, with and without --json. Finished states say nothing.
func TestChatNextStepOnUnfinished3688(t *testing.T) {
	for state, want := range map[string]string{"PENDING": ct3688Hint, "RUNNING": ct3688Hint, "APPLIED": "", "FAILED": "", "UNKNOWN": ""} {
		url, _, _ := mgCountingGraphQL(t, map[string]string{"RunChatTurn": ct3688Turn(state, "null"), "JudgeChatReply": ct3688Judge(state)})
		for _, args := range [][]string{ct3671TurnArgs(), ct3671TurnArgs("--json"), ct3671JudgeArgs(), ct3671JudgeArgs("--json")} {
			_, stderr, err := ct3688Run(t, url, args...)
			code := map[string]int{"PENDING": 5, "RUNNING": 5, "FAILED": 1, "UNKNOWN": 1}[state]
			if stderr != want || exitCodeFor(err) != code {
				t.Errorf("%s %q: stderr = %q exit %d, want %q exit %d", state, args, stderr, exitCodeFor(err), want, code)
			}
		}
	}
}

// Item 1: a lost answer (exit 7) says the same; a refusal does not.
func TestChatNextStepOnLostAnswer3688(t *testing.T) {
	lost := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer lost.Close()
	empty, _, _ := mgCountingGraphQL(t, map[string]string{"RunChatTurn": `{"data":{"runChatTurn":null}}`, "JudgeChatReply": `{"data":{"judgeChatReply":null}}`})
	refused, _, _ := mgCountingGraphQL(t, map[string]string{"RunChatTurn": ct3671Refusal("CHAT_TURN_BUSY", ""), "JudgeChatReply": ct3671Refusal("QUOTA_EXCEEDED", "")})
	for _, args := range [][]string{ct3671TurnArgs(), ct3671JudgeArgs(), ct3671TurnArgs("--json"), ct3671JudgeArgs("--json")} {
		refusedExit := map[string]int{"turn": 5, "judge": 1}[args[1]]
		for _, tc := range []struct {
			url, want string
			exit      int
		}{{lost.URL, ct3688Hint, 7}, {empty, ct3688Hint, 7}, {refused, "", refusedExit}} {
			if _, stderr, err := ct3688Run(t, tc.url, args...); exitCodeFor(err) != tc.exit || stderr != tc.want {
				t.Errorf("%q: stderr = %q exit %d (%v), want %q exit %d", args, stderr, exitCodeFor(err), err, tc.want, tc.exit)
			}
		}
	}
}

// Item 2: only an APPLIED judge has a score line.
func TestChatJudgeScoreOnlyWhenApplied3688(t *testing.T) {
	for _, state := range []string{"FAILED", "PENDING", "RUNNING", "UNKNOWN", "APPLIED"} {
		url, _, _ := mgCountingGraphQL(t, map[string]string{"JudgeChatReply": ct3688Judge(state)})
		out, _, _ := ct3688Run(t, url, ct3671JudgeArgs()...)
		want := "judge: judge1\nstate: " + state + "\nreplayed: no\n"
		if state == "APPLIED" {
			want += "score: not evaluated\n"
		}
		if out != want {
			t.Errorf("%s: text = %q, want %q", state, out, want)
		}
	}
}

// Item 3: text output shows the routing facts that are set, and none otherwise.
func TestChatTurnRoutingFactsInText3688(t *testing.T) {
	const head = "turn: turn1\nstate: APPLIED\nreplayed: no\n"
	for name, tc := range map[string]struct{ response, facts string }{
		"none": {`{"onTrack":true,"displayMessage":"Hi"}`, ""},
		"all": {`{"chatEnded":true,"stageTransitioned":true,"newStageName":"wrap\u001b[31m","conversationCompleted":"intro","conversationHandoff":"billing","detourReturned":true,"onTrack":false,"offTrackReason":"asked about\nweather","rejectedNextStage":"nowhere","routingSkipped":true,"displayMessage":"Hi"}`,
			"chat ended: yes\nstage changed: wrap [31m\nconversation completed: intro\nhandoff: billing\nreturned from detour: yes\noff track: asked about weather\nstage rejected: nowhere\nrouting skipped: yes\n"},
		"bare":      {`{"stageTransitioned":true,"onTrack":false,"displayMessage":"Hi"}`, "stage changed: yes\noff track: yes\n"},
		"name only": {`{"onTrack":true,"newStageName":"intro","displayMessage":"Hi"}`, "new stage: intro\n"},
	} {
		url, _, _ := mgCountingGraphQL(t, map[string]string{"RunChatTurn": ct3688Turn("APPLIED", tc.response)})
		out, _, err := ct3688Run(t, url, ct3671TurnArgs()...)
		if err != nil {
			t.Fatal(err)
		}
		if want := head + tc.facts + "\nHi\n"; out != want {
			t.Errorf("%s: text = %q, want %q", name, out, want)
		}
	}
}

// Items 3 and 4: help says what text shows, and what a reused key does today.
func TestChatHelpKeyReuse3688(t *testing.T) {
	for cmd, wants := range map[string][]string{
		"turn":  {"if the server stored none, that run makes the call", "a different --message is ignored", "current server behaviour, not a rule", "Text output also names the routing facts"},
		"judge": {"if the server stored none, that run makes the call", "a different --message-id or --criterion is ignored", "current server behaviour, not a rule"},
	} {
		f, _ := testFactory(t)
		c, _, err := NewRootCmd(f).Find([]string{"chat", cmd})
		if err != nil {
			t.Fatal(err)
		}
		long := strings.Join(strings.Fields(c.Long), " ")
		for _, want := range wants {
			if !strings.Contains(long, want) {
				t.Errorf("chat %s help lacks %q", cmd, want)
			}
		}
	}
}
