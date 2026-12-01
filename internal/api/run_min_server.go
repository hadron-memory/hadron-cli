package api

import (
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

// MapRunReadError is MapError for a command that selects AppRunFields. When the
// whole envelope is the validator rejecting those fields, the server is older
// than the minimum the CLI supports (cli#1428 C1, Holger's P3 ruling): say so
// and say what to do, with no fallback query. Anything else maps exactly as
// MapError does. The original error stays reachable through Unwrap.
func MapRunReadError(err error) error {
	if err == nil {
		return nil
	}
	if IsFrameworkValidationOnlyFor(err, runReadFields...) {
		return exitcode.New(exitcode.Error, &serverError{
			msg: "this server is older than the hadron CLI supports for runs: it lacks the run failure-reason and cost fields (" +
				RunReadMinServer + "); upgrade the server, or use an older hadron CLI against it",
			err: err,
		})
	}
	return MapError(err)
}
