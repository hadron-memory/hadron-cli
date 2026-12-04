package api

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestQueryDocumentsUseTheQuestionSurfaceNames2465 pins cli#2465 (S1-S4): the
// server (hadron-server#4425/#4435) renamed the governed-decision operations
// and types to question*/Question* with no aliases, so a document that still
// names the old ones fails on a current server with "Unknown type
// DecisionState". question.graphql must address the new names only.
func TestQueryDocumentsUseTheQuestionSurfaceNames2465(t *testing.T) {
	raw, err := os.ReadFile("queries/question.graphql")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	for _, op := range []string{
		"questionLog(", "question(", "questions(", "verifyQuestion(", "createQuestionLog(",
		"setQuestionLogDeciders(", "askQuestion(", "amendQuestion(", "answerQuestion(", "retractQuestionAnswer(",
		"questionLogs(", "withdrawQuestion(", "purgeUnansweredQuestion(",
	} {
		if !strings.Contains(doc, op) {
			t.Errorf("question.graphql does not call %s", op)
		}
	}
	if m := retiredServerName.FindString(doc); m != "" {
		t.Errorf("question.graphql still names a retired server identifier: %q", m)
	}

	sdl, err := os.ReadFile("../../schema/schema.graphql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sdl), "type Question {") {
		t.Error("schema snapshot does not carry type Question (refresh it from a server at or after #4435)")
	}
	if m := leftoverDecisionType.FindString(string(sdl)); m != "" {
		t.Errorf("schema snapshot still carries a retired Decision type: %q", m)
	}
}

// retiredServerName matches a retired server identifier in a query document:
// a call to a renamed field, a type condition or variable type, or a quoted
// genqlient `for:` directive target (AskQuestionInput etc. are the live names).
var retiredServerName = regexp.MustCompile(
	`\b(decisionLog|decision|decisions|verifyDecision|createDecisionLog|setDecisionLogDeciders|askDecision|amendDecision|withdrawDecision|purgeUnansweredDecision)\(` +
		`|\bon Decision\w*\b` +
		`|:\s*\[?(Decision|(Ask|Amend|Set|Withdraw|Verify|PurgeUnanswered)Decision)\w*\b!?\]?` +
		`|for:\s*"(Ask|Amend|Set|Withdraw|Verify|PurgeUnanswered)?Decision\w*[."]`)

// leftoverDecisionType matches any retired `type Decision... {` in the schema
// snapshot, not just `type Decision {`.
var leftoverDecisionType = regexp.MustCompile(`type Decision\w* \{`)

// TestNoRetiredDecisionNamesInAnyQueryDocument2644 sweeps every document under
// queries/, not just question.graphql: a retired server identifier anywhere
// fails on a current server.
func TestNoRetiredDecisionNamesInAnyQueryDocument2644(t *testing.T) {
	files, err := filepath.Glob("queries/*.graphql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no query documents found: %v", err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		doc := string(raw)
		if m := retiredServerName.FindString(doc); m != "" {
			t.Errorf("%s still names a retired server identifier: %q", f, m)
		}
	}
}

// The sweep's type and `for:` arms recognise every retired operation stem, not
// only Ask/Amend (cli#2697): a variable typed, or a `for:` directive aimed, at a
// retired Set/Withdraw/Verify/Purge type must trip it too.
func TestRetiredNameSweepCoversEveryOperationStem2697(t *testing.T) {
	for _, doc := range []string{
		`query Q($i: SetDecisionLogDecidersInput!) { x }`,
		`query Q($i: WithdrawDecisionInput!) { x }`,
		`query Q($i: VerifyDecisionInput) { x }`,
		`query Q($i: PurgeUnansweredDecisionInput!) { x }`,
		`query Q($i: WithdrawDecision!) { x }`,
		`query Q($i: [WithdrawDecision!]!) { x }`,
		`query Q($i: Decision) { x }`,
		`# @genqlient(for: "SetDecisionLogDecidersInput.deciders")`,
		`# @genqlient(for: "WithdrawDecisionInput.reason")`,
		`# @genqlient(for: "VerifyDecisionInput.x")`,
		`# @genqlient(for: "PurgeUnansweredDecisionInput.x")`,
	} {
		if retiredServerName.FindString(doc) == "" {
			t.Errorf("the sweep misses a retired name in %q", doc)
		}
	}
	for _, doc := range []string{
		`query Q($i: AskQuestionInput!) { x }`,
		`# @genqlient(for: "AskQuestionInput.x")`,
	} {
		if m := retiredServerName.FindString(doc); m != "" {
			t.Errorf("the sweep flags a live name in %q: %q", doc, m)
		}
	}
}
