package api

import (
	"strings"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// TickerSubscribeMinServer names the first hadron-server the `ticker subscribe`
// and `ticker unsubscribe` commands work against: their documents select
// SubscribeResult.exclusion, which hadron-server#5899 introduced (server
// 2026-12-03). The commands' help states the same floor.
const TickerSubscribeMinServer = "server 2026-12-03 (hadron-server#5899)"

// tickerExclusionRefusal is the validator's message for a server without the
// field; it may append a suggestion after a space.
const tickerExclusionRefusal = `Cannot query field "exclusion" on type "SubscribeResult".`

// tickerExclusionTypeRefusal is the validator's second message on a server
// older than hadron-server#5899: the documents spread a fragment on
// WorkerTickerExclusion, a type introduced with the field, so a real older
// server answers with both errors (QA P1 on cli#3736).
const tickerExclusionTypeRefusal = `Unknown type "WorkerTickerExclusion".`

// isTickerExclusionRefusal reports whether every error in err is the validator
// refusing SubscribeResult.exclusion or the WorkerTickerExclusion type: code
// GRAPHQL_VALIDATION_FAILED, no path, those exact messages, and at least one is
// the field refusal. A 5xx is never diagnosed (cli#3603).
func isTickerExclusionRefusal(err error) bool {
	if FromNon200Envelope(err) {
		return false
	}
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false
	}
	sawField := false
	for _, e := range list {
		if e == nil || len(e.Path) != 0 || extensionCode(e) != "GRAPHQL_VALIDATION_FAILED" {
			return false
		}
		switch {
		case e.Message == tickerExclusionRefusal || strings.HasPrefix(e.Message, tickerExclusionRefusal+" "):
			sawField = true
		case e.Message == tickerExclusionTypeRefusal || strings.HasPrefix(e.Message, tickerExclusionTypeRefusal+" "):
		default:
			return false
		}
	}
	return sawField
}

// MapTickerSubscribeError is MapError for `ticker subscribe` and `ticker
// unsubscribe` (verb is "subscribe" or "unsubscribe"). When the whole envelope
// is the validator refusing SubscribeResult.exclusion, the server is older than
// the command needs (cli#3723; QDY A, D-2026-12-07-R1; cor:api:220:01): say so
// and name the minimum, exit 2 as the generic skew line, no fallback document.
// shape is the observer installed on the request's context with
// WithGraphQLErrorShape (nil means none): an envelope from which the client
// removed a null entry was not wholly that refusal, so it is never diagnosed.
// Anything else maps exactly as MapError does.
func MapTickerSubscribeError(err error, shape *GraphQLErrorShape, verb string) error {
	if err == nil {
		return nil
	}
	if (shape == nil || !shape.HadNullEntry()) && isTickerExclusionRefusal(err) {
		return exitcode.Newf(exitcode.Usage,
			"this server is too old for `hadron ticker %s`: it lacks the opt-out field the command reads "+
				"(SubscribeResult.exclusion). The command needs %s or later; upgrade the server, "+
				"or use an older hadron CLI against it", verb, TickerSubscribeMinServer)
	}
	return MapError(err)
}
