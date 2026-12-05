package cmd

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

const (
	ct3671Turn  = `{"data":{"runChatTurn":{"turnId":"turn1","state":"APPLIED","replayed":false,"assistantMessageId":"msg1","errorCode":null,"response":{"chatEnded":false,"conversationCompleted":null,"conversationHandoff":null,"detourReturned":false,"displayMessage":"Hello there","newStageName":"intro","offTrackReason":null,"onTrack":true,"rejectedNextStage":null,"routingSkipped":false,"stageTransitioned":true}}}}`
	ct3671Judge = `{"data":{"judgeChatReply":{"judgeId":"judge1","state":"APPLIED","replayed":true,"evaluated":true,"score":0,"rationale":"too curt","errorCode":null}}}`
)

func ct3671TurnArgs(extra ...string) []string {
	return append([]string{"chat", "turn", "chat1", "--message", "hi", "--client-key", "key-1"}, extra...)
}

func ct3671JudgeArgs(extra ...string) []string {
	return append([]string{"chat", "judge", "chat1", "--message-id", "msg1", "--criterion", "is polite", "--client-key", "key-2"}, extra...)
}

func ct3671Vars(t *testing.T, raw json.RawMessage, want map[string]string) {
	t.Helper()
	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("variables %s: %v", raw, err)
	}
	if len(got) != len(want) {
		t.Fatalf("variables = %s, want %v", raw, want)
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Fatalf("variables = %s, want %s=%q", raw, k, v)
		}
	}
}

func TestChatTurnRequestAndOutput3671(t *testing.T) {
	url, captured, count := mgCountingGraphQL(t, map[string]string{"RunChatTurn": ct3671Turn})
	out, err := mgRun(t, url, ct3671TurnArgs("--json")...)
	if err != nil {
		t.Fatal(err)
	}
	ct3671Vars(t, captured["RunChatTurn"], map[string]string{"chatId": "chat1", "userMessage": "hi", "clientKey": "key-1"})
	want := `{"turnId":"turn1","state":"APPLIED","replayed":false,"assistantMessageId":"msg1","response":{"chatEnded":false,"conversationCompleted":null,"conversationHandoff":null,"detourReturned":false,"displayMessage":"Hello there","newStageName":"intro","offTrackReason":null,"onTrack":true,"rejectedNextStage":null,"routingSkipped":false,"stageTransitioned":true},"errorCode":null}`
	if out != want {
		t.Fatalf("--json =\n%s\nwant\n%s", out, want)
	}
	if count("RunChatTurn") != 1 {
		t.Fatalf("sent %d times", count("RunChatTurn"))
	}
	text, err := mgRun(t, url, ct3671TurnArgs()...)
	if err != nil {
		t.Fatal(err)
	}
	if want := "turn: turn1\nstate: APPLIED\nreplayed: no\nassistant message: msg1\n\nHello there\n"; text != want {
		t.Fatalf("text = %q, want %q", text, want)
	}
}

func TestChatJudgeRequestAndOutput3671(t *testing.T) {
	url, captured, count := mgCountingGraphQL(t, map[string]string{"JudgeChatReply": ct3671Judge})
	out, err := mgRun(t, url, ct3671JudgeArgs("--json")...)
	if err != nil {
		t.Fatal(err)
	}
	ct3671Vars(t, captured["JudgeChatReply"], map[string]string{"chatId": "chat1", "messageId": "msg1", "criterion": "is polite", "clientKey": "key-2"})
	if want := `{"judgeId":"judge1","state":"APPLIED","replayed":true,"evaluated":true,"score":0,"rationale":"too curt","errorCode":null}`; out != want {
		t.Fatalf("--json = %s, want %s", out, want)
	}
	if count("JudgeChatReply") != 1 {
		t.Fatalf("sent %d times", count("JudgeChatReply"))
	}
	text, err := mgRun(t, url, ct3671JudgeArgs()...)
	if err != nil {
		t.Fatal(err)
	}
	if want := "judge: judge1\nstate: APPLIED\nreplayed: yes\nscore: 0\nrationale:\ntoo curt\n"; text != want {
		t.Fatalf("text = %q, want %q", text, want)
	}
}

// evaluated:false is unevaluated, never a failed score.
func TestChatJudgeUnevaluated3671(t *testing.T) {
	url, _, _ := mgCountingGraphQL(t, map[string]string{"JudgeChatReply": `{"data":{"judgeChatReply":{"judgeId":"judge1","state":"APPLIED","replayed":false,"evaluated":false,"score":null,"rationale":null,"errorCode":null}}}`})
	out, err := mgRun(t, url, ct3671JudgeArgs("--json")...)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"judgeId":"judge1","state":"APPLIED","replayed":false,"evaluated":false,"score":null,"rationale":null,"errorCode":null}`; out != want {
		t.Fatalf("--json = %s, want %s", out, want)
	}
	text, err := mgRun(t, url, ct3671JudgeArgs()...)
	if err != nil {
		t.Fatal(err)
	}
	if want := "judge: judge1\nstate: APPLIED\nreplayed: no\nscore: not evaluated\n"; text != want {
		t.Fatalf("text = %q, want %q", text, want)
	}
}

// The server's evaluated flag decides: a stray score on an unevaluated judge is
// not shown as a score, and --json keeps both as sent.
func TestChatJudgeEvaluatedFlagDecides3671(t *testing.T) {
	url, _, _ := mgCountingGraphQL(t, map[string]string{"JudgeChatReply": `{"data":{"judgeChatReply":{"judgeId":"judge1","state":"APPLIED","replayed":false,"evaluated":false,"score":0,"rationale":null,"errorCode":null}}}`})
	text, err := mgRun(t, url, ct3671JudgeArgs()...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "score: not evaluated\n") {
		t.Fatalf("text = %q", text)
	}
}

// A returned state is an answer: the result is printed whatever the exit code.
func TestChatTurnAndJudgeStates3671(t *testing.T) {
	for state, code := range map[string]int{"FAILED": 1, "UNKNOWN": 1, "PENDING": 5, "RUNNING": 5, "SOMETHING_NEW": 1} {
		turn := `{"data":{"runChatTurn":{"turnId":"turn1","state":"` + state + `","replayed":false,"assistantMessageId":null,"errorCode":"LLM_CALL_FAILED","response":null}}}`
		judge := `{"data":{"judgeChatReply":{"judgeId":"judge1","state":"` + state + `","replayed":false,"evaluated":false,"score":null,"rationale":null,"errorCode":"LLM_CALL_FAILED"}}}`
		url, _, count := mgCountingGraphQL(t, map[string]string{"RunChatTurn": turn, "JudgeChatReply": judge})
		cases := []struct {
			args []string
			json string
			text string
		}{
			{ct3671TurnArgs(), `{"turnId":"turn1","state":"` + state + `","replayed":false,"assistantMessageId":null,"response":null,"errorCode":"LLM_CALL_FAILED"}`,
				"turn: turn1\nstate: " + state + "\nreplayed: no\nerror code: LLM_CALL_FAILED\n"},
			{ct3671JudgeArgs(), `{"judgeId":"judge1","state":"` + state + `","replayed":false,"evaluated":false,"score":null,"rationale":null,"errorCode":"LLM_CALL_FAILED"}`,
				"judge: judge1\nstate: " + state + "\nreplayed: no\nscore: not evaluated\nerror code: LLM_CALL_FAILED\n"},
		}
		for _, tc := range cases {
			out, err := mgRun(t, url, append(tc.args, "--json")...)
			if got := exitCodeFor(err); got != code || !errors.Is(err, exitcode.ErrSilent) {
				t.Errorf("%s %s: exit %d (%v), want %d with no second document", tc.args[1], state, got, err, code)
			}
			if out != tc.json {
				t.Errorf("%s %s --json = %s", tc.args[1], state, out)
			}
			text, err := mgRun(t, url, tc.args...)
			if got := exitCodeFor(err); got != code || text != tc.text {
				t.Errorf("%s %s text = %q exit %d, want %q exit %d", tc.args[1], state, text, got, tc.text, code)
			}
		}
		if count("RunChatTurn") != 2 || count("JudgeChatReply") != 2 {
			t.Errorf("%s: sends = %d/%d, want one per run", state, count("RunChatTurn"), count("JudgeChatReply"))
		}
	}
}

// APPLIED with a null response: a replay after the chat's memory was encrypted.
func TestChatTurnAppliedWithoutResponse3671(t *testing.T) {
	url, _, _ := mgCountingGraphQL(t, map[string]string{"RunChatTurn": `{"data":{"runChatTurn":{"turnId":"turn1","state":"APPLIED","replayed":true,"assistantMessageId":null,"errorCode":null,"response":null}}}`})
	text, err := mgRun(t, url, ct3671TurnArgs()...)
	if err != nil {
		t.Fatal(err)
	}
	if want := "turn: turn1\nstate: APPLIED\nreplayed: yes\nreply: not returned\n"; text != want {
		t.Fatalf("text = %q, want %q", text, want)
	}
}

func ct3671Refusal(code, ext string) string {
	return `{"errors":[{"message":"server says forbidden-ish ` + code + `","extensions":{"code":"` + code + `"` + ext + `}}]}`
}

func TestChatTurnAndJudgeRefusals3671(t *testing.T) {
	cases := []struct {
		name, response string
		exit           int
		serverCode     string
		extensions     string
	}{
		{"busy", ct3671Refusal("CHAT_TURN_BUSY", `,"retryable":true`), 5, "CHAT_TURN_BUSY", `{"retryable":true}`},
		{"quota", ct3671Refusal("QUOTA_EXCEEDED", ""), 1, "QUOTA_EXCEEDED", ""},
		{"rate", ct3671Refusal("RATE_LIMITED", `,"retryAfterSeconds":42`), 1, "RATE_LIMITED", `{"retryAfterSeconds":42}`},
		{"not found", ct3671Refusal("CHAT_NOT_FOUND", ""), 4, "CHAT_NOT_FOUND", ""},
		{"bad input", ct3671Refusal("BAD_USER_INPUT", ""), 2, "BAD_USER_INPUT", ""},
	}
	for _, op := range []struct {
		name string
		args []string
	}{{"RunChatTurn", ct3671TurnArgs("--json")}, {"JudgeChatReply", ct3671JudgeArgs("--json")}} {
		for _, tc := range cases {
			// The judge has no chat-busy rule.
			if tc.name == "busy" && op.name == "JudgeChatReply" {
				continue
			}
			url, _, count := mgCountingGraphQL(t, map[string]string{op.name: tc.response})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(op.args, "--server", url))
			code := renderError(f, root.Execute())
			var env struct {
				Error struct {
					Code       int             `json:"code"`
					Message    string          `json:"message"`
					ServerCode string          `json:"serverCode"`
					Extensions json.RawMessage `json:"extensions"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(out.String()), &env); err != nil {
				t.Fatalf("%s %s: stdout %q: %v", op.name, tc.name, out.String(), err)
			}
			var compact strings.Builder
			if env.Error.Extensions != nil {
				var v any
				_ = json.Unmarshal(env.Error.Extensions, &v)
				b, _ := json.Marshal(v)
				compact.Write(b)
			}
			if code != tc.exit || env.Error.ServerCode != tc.serverCode || compact.String() != tc.extensions {
				t.Errorf("%s %s: exit %d serverCode %q extensions %s, want %d %q %s", op.name, tc.name, code, env.Error.ServerCode, compact.String(), tc.exit, tc.serverCode, tc.extensions)
			}
			if tc.name == "not found" && env.Error.Message != "chat not found" {
				t.Errorf("%s: message %q, want only \"chat not found\"", op.name, env.Error.Message)
			}
			if count(op.name) != 1 {
				t.Errorf("%s %s: sent %d times, want 1", op.name, tc.name, count(op.name))
			}
		}
	}
}

// A lost answer is exit 7, and the CLI does not send the mutation again.
func TestChatTurnAndJudgeTransportLossSendsOnce3671(t *testing.T) {
	for _, args := range [][]string{ct3671TurnArgs(), ct3671JudgeArgs()} {
		var sends atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			sends.Add(1)
			panic(http.ErrAbortHandler)
		}))
		_, err := mgRun(t, srv.URL, args...)
		srv.Close()
		if got := exitCodeFor(err); got != exitcode.Unavailable {
			t.Errorf("%s: exit %d (%v), want 7", args[1], got, err)
		}
		if n := sends.Load(); n != 1 {
			t.Errorf("%s: sent %d times, want 1", args[1], n)
		}
	}
}

// An explicit replay sends the caller's key exactly, never a generated one; an
// explicitly empty or odd value is the server's to judge.
func TestChatTurnSendsValuesUnchanged3671(t *testing.T) {
	url, captured, count := mgCountingGraphQL(t, map[string]string{"RunChatTurn": ct3671Turn})
	for i := 0; i < 2; i++ {
		if _, err := mgRun(t, url, "chat", "turn", " c ", "--message", "", "--client-key", "  Key a,b "); err != nil {
			t.Fatal(err)
		}
		ct3671Vars(t, captured["RunChatTurn"], map[string]string{"chatId": " c ", "userMessage": "", "clientKey": "  Key a,b "})
	}
	if count("RunChatTurn") != 2 {
		t.Fatalf("sent %d times", count("RunChatTurn"))
	}
	if _, err := mgRun(t, url, "chat", "turn", "c", "--message", "-", "--client-key", "-"); err != nil {
		t.Fatal(err)
	}
	ct3671Vars(t, captured["RunChatTurn"], map[string]string{"chatId": "c", "userMessage": "-", "clientKey": "-"})
}

func TestChatTurnAndJudgeUsage3671(t *testing.T) {
	url, _, count := mgCountingGraphQL(t, map[string]string{"RunChatTurn": ct3671Turn, "JudgeChatReply": ct3671Judge})
	for _, args := range [][]string{
		{"chat", "turn", "c", "--client-key", "k"},
		{"chat", "turn", "c", "--message", "m"},
		{"chat", "turn", "--message", "m", "--client-key", "k"},
		{"chat", "turn", "c", "--message", "m", "--client-key", "\xff"},
		{"chat", "judge", "c", "--criterion", "x", "--client-key", "k"},
		{"chat", "judge", "c", "--message-id", "m", "--client-key", "k"},
		{"chat", "judge", "c", "--message-id", "m", "--criterion", "x"},
		{"chat", "judge", "c", "--message-id", "m", "--criterion", "\xff", "--client-key", "k"},
	} {
		_, err := mgRun(t, url, args...)
		if got := exitCodeFor(err); err == nil || got != exitcode.Usage {
			t.Errorf("%q: exit %d (%v), want 2", args, got, err)
		}
	}
	if count("RunChatTurn")+count("JudgeChatReply") != 0 {
		t.Fatal("a refused invocation sent a request")
	}
}
