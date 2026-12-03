package cmd

import (
	"strings"
	"testing"
)

// cli#3635 item 2: the old-server fallback in readChatbotPin may swallow only
// a validation error whose REJECTED field is one of the two, never one that
// merely quotes the name in the validator's `Did you mean` suggestion.
func TestAppGetFallbackIgnoresDidYouMeanSuggestion3635(t *testing.T) {
	suggestion := `{"errors":[{"message":"Cannot query field \"somethingElse\" on type \"App\". Did you mean \"availableMemberRoles\"?","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	resp := map[string]string{"GetAppMetadata": cb1913Meta, "GetAppChatbotAiConfig": suggestion}
	if _, _, _, err := cb1913Run(t, resp, "app", "get", cb1913App, "--json"); err == nil {
		t.Fatal("an unrelated rejection that only quotes the field in a suggestion must not be swallowed")
	}
}

// cli#3635 item 1: the help states empty (no visible members) and null
// (withheld) as two cases, not "returns [] when not readable".
func TestAppMemberListHelpSeparatesEmptyFromWithheld3635(t *testing.T) {
	out, _, _, err := cb1913Run(t, nil, "app", "member", "list", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "not readable by you") {
		t.Fatalf("help still folds the withheld case into the empty one:\n%s", out)
	}
	for _, want := range []string{"withheld", "no members visible"} {
		if !strings.Contains(out, want) {
			t.Fatalf("help lacks %q:\n%s", want, out)
		}
	}
}
