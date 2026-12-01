package api

import (
	"strings"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// RunReadMinServer names the first hadron-server change the `run` commands
// need: the AppRunFields fragment selects the plain failure reason and per-run
// cost fields it introduced (hadron-server#2439, merged as #2492).
const RunReadMinServer = "hadron-server#2439"

// runReadFields are the AppRun fields the CLI selects that a server older than
// RunReadMinServer does not have.
var runReadFields = []string{
	"failureReason",
	"costMicroCents",
	"correctedCostMicroCents",
	"budgetActionsInitial",
	"budgetTokensInitial",
}

// isAppRunFieldsRefusal reports whether every error in err is the validator
// refusing one of runReadFields ON THE AppRun TYPE: code
// GRAPHQL_VALIDATION_FAILED, no path, message `Cannot query field "<f>" on type
// "AppRun".` (the validator may append a suggestion).
func isAppRunFieldsRefusal(err error) bool {
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false
	}
	for _, e := range list {
		if e == nil || len(e.Path) != 0 || extensionCode(e) != "GRAPHQL_VALIDATION_FAILED" {
			return false
		}
		matched := false
		for _, f := range runReadFields {
			prefix := `Cannot query field "` + f + `" on type "AppRun".`
			if e.Message == prefix || strings.HasPrefix(e.Message, prefix+" ") {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// MapAppRunFieldsError is MapError for a command that selects AppRunFields.
// When the whole envelope is the validator rejecting those fields on AppRun,
// the server is older than the minimum the CLI supports (cli#1428 C1, Holger's
// P3 ruling): say so and say what to do, with no fallback query. Anything else
// maps exactly as MapError does. shape is the observer installed on the
// request's context with WithGraphQLErrorShape (nil means none): an envelope
// from which the client removed a null entry was not wholly validation
// refusals, so it is never diagnosed as an old server. The original error
// stays reachable through Unwrap.
func MapAppRunFieldsError(err error, shape *GraphQLErrorShape) error {
	if err == nil {
		return nil
	}
	if (shape == nil || !shape.HadNullEntry()) && isAppRunFieldsRefusal(err) {
		return exitcode.New(exitcode.Error, &serverError{
			msg: "this server is older than the hadron CLI supports for runs: it lacks the run failure-reason and cost fields (" +
				RunReadMinServer + "); upgrade the server, or use an older hadron CLI against it",
			err: err,
		})
	}
	return MapError(err)
}
