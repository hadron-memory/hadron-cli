package cmd

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3326 (slice of #64): a read-only surface over the App conversation
// runtime. `hadron conversation list <agent>` wraps myChatsPage and
// `hadron conversation history <chat-id>` wraps chatHistory. Neither calls a
// mutation, neither acts as the bound worker.

const conv3326Agent = "01a1de5478427698b7f177702d1751c0"
const conv3326Chat = "01a1de5478427698b7f177702d1751c1"

const conv3326Item = `{"id":"` + conv3326Chat + `","loc":"chats:c1","title":"Plan the launch","conversationName":"intake","stageName":"ask","homeMemoryUrn":"hrn:mem:example.com:app-shared","homeMemoryClass":"APP_SHARED","createdBy":"u1","createdAt":"2026-11-01T00:00:00Z","lastMessageAt":"2026-11-02T00:00:00Z","messageCount":4}`

func TestConversationLsSendsOnePageReadAsThePerson3326(t *testing.T) {
	calls, out, err := runTeamTask(t, map[string]string{"MyConversationsPage": `{"data":{"myChatsPage":{"total":45,"hasMore":true,"items":[` + conv3326Item + `]}}}`}, "conversation", "list", conv3326Agent, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].Op != "MyConversationsPage" || (*calls)[0].Session != "" {
		t.Fatalf("want one person-audience read, got %+v", *calls)
	}
	v := (*calls)[0].Vars
	if v["agentRef"] != conv3326Agent || v["limit"] != float64(20) || v["offset"] != float64(0) {
		t.Fatalf("variables: %+v", v)
	}
	var dto struct {
		Items []struct {
			ID, Loc, Title, HomeMemoryURN, HomeMemoryClass string
			ConversationName, StageName, CreatedBy         *string
			MessageCount                                   int
			LastMessageAt                                  *string
		}
		Total      int
		HasMore    bool
		NextOffset *int
	}
	if err := json.Unmarshal([]byte(out), &dto); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if dto.Total != 45 || !dto.HasMore || dto.NextOffset == nil || *dto.NextOffset != 1 || len(dto.Items) != 1 ||
		dto.Items[0].ID != conv3326Chat || dto.Items[0].HomeMemoryClass != "APP_SHARED" || dto.Items[0].MessageCount != 4 {
		t.Fatalf("shape: %s", out)
	}
}

func TestConversationLsEmptyIsASuccessWithAnEmptyArray3326(t *testing.T) {
	_, out, err := runTeamTask(t, map[string]string{"MyConversationsPage": `{"data":{"myChatsPage":{"total":0,"hasMore":false,"items":[]}}}`}, "conversation", "list", conv3326Agent, "--json")
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyArray3326(t, out, "items")
}

func TestConversationLsPassesLimitAndOffset3326(t *testing.T) {
	calls, _, err := runTeamTask(t, map[string]string{"MyConversationsPage": `{"data":{"myChatsPage":{"total":0,"hasMore":false,"items":[]}}}`}, "conversation", "list", conv3326Agent, "--limit", "5", "--offset", "10", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if v := (*calls)[0].Vars; v["limit"] != float64(5) || v["offset"] != float64(10) {
		t.Fatalf("paging: %+v", v)
	}
}

// Acceptance 1: the server's one refusal (unreadable or unknown agent) is
// passed through verbatim; the CLI adds no "own only" check of its own.
func TestConversationLsPassesTheServerRefusalThrough3326(t *testing.T) {
	_, _, err := runTeamTask(t, map[string]string{"MyConversationsPage": `{"errors":[{"message":"Agent not found or not readable","extensions":{"code":"NOT_FOUND"}}],"data":null}`}, "conversation", "list", conv3326Agent)
	if err == nil || exitCodeFor(err) != exitcode.NotFound || !strings.Contains(err.Error(), "Agent not found or not readable") {
		t.Fatalf("want the server's refusal verbatim at exit 4, got %v", err)
	}
}

func TestConversationBadInputIsRefusedBeforeAnyRequest3326(t *testing.T) {
	for _, argv := range [][]string{
		{"conversation", "list"},
		{"conversation", "list", "not/a-ref"},
		{"conversation", "list", conv3326Agent, "--limit", "201"},
		{"conversation", "list", conv3326Agent, "--limit", "-1"},
		{"conversation", "list", conv3326Agent, "--offset", "-1"},
		{"conversation", "history"},
		{"conversation", "history", ""},
		{"conversation", "history", "  "},
		{"conversation", "list", ""},
		{"conversation", "history", conv3326Chat, "--limit", "0"},
		{"conversation", "history", conv3326Chat, "--limit", "201"},
		{"conversation", "history", conv3326Chat, "--before-seq", "0"},
		{"conversation", "history", conv3326Chat, "--before-seq", "-3"},
	} {
		calls, _, err := runTeamTask(t, map[string]string{}, argv...)
		if exitCodeFor(err) != exitcode.Usage || strings.Contains(err.Error(), "unknown command") {
			t.Fatalf("%v: err %v, want the command's own usage refusal", argv, err)
		}
		if len(*calls) != 0 {
			t.Fatalf("%v: sent %+v", argv, *calls)
		}
	}
}

const conv3326Messages = `[{"seq":3,"role":"user","content":"hello","createdAt":"2026-11-01T00:00:01Z"},{"seq":4,"role":"assistant","content":"hi there","createdAt":"2026-11-01T00:00:02Z"},{"seq":null,"role":"user","content":"legacy","createdAt":"2026-10-01T00:00:00Z"}]`

func TestConversationHistoryDefaultsAndOrder3326(t *testing.T) {
	calls, out, err := runTeamTask(t, map[string]string{"ConversationHistory": `{"data":{"chatHistory":` + conv3326Messages + `}}`}, "conversation", "history", conv3326Chat, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].Op != "ConversationHistory" || (*calls)[0].Session != "" {
		t.Fatalf("calls: %+v", *calls)
	}
	v := (*calls)[0].Vars
	if v["chatId"] != conv3326Chat || v["limit"] != float64(20) {
		t.Fatalf("variables: %+v", v)
	}
	if _, sent := v["beforeSeq"]; sent {
		t.Fatalf("beforeSeq must be omitted without the flag, not sent as null: %s", (*calls)[0].RawVars)
	}
	var dto struct {
		ChatID   string
		Messages []struct {
			Seq           *int
			Role, Content string
			CreatedAt     string
		}
	}
	if err := json.Unmarshal([]byte(out), &dto); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	// Printed in the order returned (oldest first): no reversing, no re-sorting.
	if dto.ChatID != conv3326Chat || len(dto.Messages) != 3 || *dto.Messages[0].Seq != 3 || *dto.Messages[1].Seq != 4 || dto.Messages[2].Seq != nil || dto.Messages[1].Content != "hi there" {
		t.Fatalf("messages: %s", out)
	}
}

func TestConversationHistoryMapsLimitAndBeforeSeq3326(t *testing.T) {
	calls, _, err := runTeamTask(t, map[string]string{"ConversationHistory": `{"data":{"chatHistory":[]}}`}, "conversation", "history", conv3326Chat, "--limit", "5", "--before-seq", "40", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if v := (*calls)[0].Vars; v["limit"] != float64(5) || v["beforeSeq"] != float64(40) {
		t.Fatalf("variables: %+v", v)
	}
}

func TestConversationHistoryEmptyPageIsASuccess3326(t *testing.T) {
	for _, jsonOut := range []bool{true, false} {
		argv := []string{"conversation", "history", conv3326Chat, "--before-seq", "2"}
		if jsonOut {
			argv = append(argv, "--json")
		}
		_, out, err := runTeamTask(t, map[string]string{"ConversationHistory": `{"data":{"chatHistory":[]}}`}, argv...)
		if err != nil {
			t.Fatalf("json=%v: %v", jsonOut, err)
		}
		if jsonOut {
			assertEmptyArray3326(t, out, "messages")
		}
	}
}

func TestConversationHistoryNextCursorOnlyOnAFullPage3326(t *testing.T) {
	full := `{"data":{"chatHistory":[{"seq":7,"role":"user","content":"a","createdAt":"t"},{"seq":8,"role":"assistant","content":"b","createdAt":"t"}]}}`
	_, out, err := runTeamTask(t, map[string]string{"ConversationHistory": full}, "conversation", "history", conv3326Chat, "--limit", "2", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct{ NextBeforeSeq *int }
	if err := json.Unmarshal([]byte(out), &d); err != nil || d.NextBeforeSeq == nil || *d.NextBeforeSeq != 7 {
		t.Fatalf("a full page names the oldest seq as the next cursor: %v %s", err, out)
	}
	_, out, err = runTeamTask(t, map[string]string{"ConversationHistory": full}, "conversation", "history", conv3326Chat, "--limit", "5", "--json")
	if err != nil {
		t.Fatal(err)
	}
	d = struct{ NextBeforeSeq *int }{}
	if err := json.Unmarshal([]byte(out), &d); err != nil || d.NextBeforeSeq != nil {
		t.Fatalf("a short page is the end under that cursor: %v %s", err, out)
	}
}

// Acceptance 3: nothing in this slice calls a mutation. The operation
// documents hold only queries, and the commands' requests carry none.
func TestConversationOperationsAreQueriesOnly3326(t *testing.T) {
	src, err := os.ReadFile("../api/queries/conversations.graphql")
	if err != nil {
		t.Fatal(err)
	}
	doc, perr := parser.ParseQuery(&ast.Source{Name: "conversations.graphql", Input: string(src)})
	if perr != nil {
		t.Fatal(perr)
	}
	if len(doc.Operations) != 2 {
		t.Fatalf("want exactly the list and the history operation, got %d", len(doc.Operations))
	}
	for _, op := range doc.Operations {
		if op.Operation != ast.Query {
			t.Fatalf("%s is a %s", op.Name, op.Operation)
		}
	}
	calls, _, err := runTeamTask(t, map[string]string{"ConversationHistory": `{"data":{"chatHistory":[]}}`}, "conversation", "history", conv3326Chat, "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range *calls {
		if strings.Contains(strings.ToLower(c.Query), "mutation") {
			t.Fatalf("mutation on the wire: %s", c.Query)
		}
	}
}

// Acceptance 4 + the spec FIT conditions: the help says which chat surface is
// which, calls --limit a window (not a page or an offset), and never calls the
// conversations private.
func TestConversationHelpSeparatesTheSurfacesAndStatesTheContract3326(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"conversation", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	group := out.String()
	for _, want := range []string{"hadron team chat", "hadron chat", "not the team chat"} {
		if !strings.Contains(group, want) {
			t.Fatalf("group help lacks %q:\n%s", want, group)
		}
	}
	history := helpOf3326(t, "conversation", "history")
	for _, want := range []string{"window", "newest", "--before-seq", "oldest first"} {
		if !strings.Contains(history, want) {
			t.Fatalf("history help lacks %q:\n%s", want, history)
		}
	}
	for _, h := range []string{group, history, helpOf3326(t, "conversation", "list")} {
		if strings.Contains(strings.ToLower(h), "private") {
			t.Fatalf("conversations are gated by the host memory, not private:\n%s", h)
		}
	}
	chat := helpOf3326(t, "chat")
	if !strings.Contains(chat, "hadron conversation") {
		t.Fatalf("hadron chat help must point App conversations to hadron conversation:\n%s", chat)
	}
}

func helpOf3326(t *testing.T, argv ...string) string {
	t.Helper()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append(argv, "--help"))
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func assertEmptyArray3326(t *testing.T, out, field string) {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if string(m[field]) != "[]" {
		t.Fatalf("%s must render as []: %s", field, out)
	}
}
