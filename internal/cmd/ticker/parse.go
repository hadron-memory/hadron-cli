package ticker

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/api/gqltypes"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// ParseQuietHours validates the JSON-object boundary; the server validates its
// timezone and windows. Shared by ticker and Agent ticker-template commands.
func ParseQuietHours(value string) (*json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(value), &obj); err != nil || obj == nil {
		return nil, exitcode.Newf(exitcode.Usage, "--quiet-hours takes a JSON object")
	}
	raw := json.RawMessage(value)
	return &raw, nil
}

// ParseRelevance is the common ticker/template flag vocabulary.
func ParseRelevance(value string) (gen.TickerRelevance, error) {
	r := gen.TickerRelevance(strings.ToUpper(value))
	if r != gen.TickerRelevanceAll && r != gen.TickerRelevanceMentions {
		return "", exitcode.Newf(exitcode.Usage, "--relevance takes all or mentions")
	}
	return r, nil
}

// ParseReasons preserves the ticker command's canonical order and aliases.
func ParseReasons(value string) ([]gen.TickerReason, error) {
	seen := map[string]bool{}
	for _, r := range strings.Split(value, ",") {
		r = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(r)), "_", "-")
		if r == "" {
			return nil, exitcode.Newf(exitcode.Usage, "reasons must name at least one reason: a ticker with none would never fire.")
		}
		if r != "read-team-channel" && r != "every-tick" && r != "live-check" {
			return nil, exitcode.Newf(exitcode.Usage, "reasons are from: read-team-channel, every-tick, live-check.")
		}
		seen[r] = true
	}
	out := []gen.TickerReason{}
	for _, r := range []string{"read-team-channel", "every-tick", "live-check"} {
		if seen[r] {
			out = append(out, gen.TickerReason(strings.ReplaceAll(strings.ToUpper(r), "-", "_")))
		}
	}
	return out, nil
}

// alarmReasonShape is the Proposed grammar alarm:<event-type> (cor:agt:080:01,
// hadron-server#5794): lowercase dotted/dashed event-type words. It drives a HINT
// only; the server is the authority on which event types exist and refuses the rest
// (team.dark included), so nothing here narrows what is sent.
var alarmReasonShape = regexp.MustCompile(`^alarm:[a-z0-9]+([.-][a-z0-9]+)*$`)

// AlarmReasonsFlag turns --alarm-reasons / --clear-alarm-reasons into the request's
// tri-state alarmReasons (hadron-cli#3582): neither flag given is nil (the variable
// is omitted: preserved on update, none on create); a value is the list to set; the
// clear flag is the EMPTY list, which is the only way to remove them. An empty or
// blank value, or a blank element, is a usage error, and the two flags exclude
// each other. A value not shaped alarm:<event-type> prints one warning line to
// warn and is still sent verbatim.
func AlarmReasonsFlag(listChanged bool, list string, clearChanged, clear bool, warn io.Writer) (*gqltypes.AlarmReasons, error) {
	if clearChanged {
		if !clear {
			return nil, exitcode.Newf(exitcode.Usage, "--clear-alarm-reasons takes no value; leave it out to keep the alarm reasons")
		}
		if listChanged {
			return nil, exitcode.Newf(exitcode.Usage, "--alarm-reasons and --clear-alarm-reasons exclude each other")
		}
		none := gqltypes.AlarmReasons{}
		return &none, nil
	}
	if !listChanged {
		return nil, nil
	}
	out := gqltypes.AlarmReasons{}
	for _, part := range strings.Split(list, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, exitcode.Newf(exitcode.Usage, "--alarm-reasons takes alarm:<event-type> values, comma-separated, none empty; use --clear-alarm-reasons to remove them")
		}
		if !alarmReasonShape.MatchString(part) {
			fmt.Fprintf(warn, "warning: alarm reason %q is not shaped alarm:<event-type>; sending it anyway, the server decides\n", part)
		}
		out = append(out, part)
	}
	return &out, nil
}

// AlarmReasonsRead is the read projection: a server null reads as [].
func AlarmReasonsRead(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// AlarmReasonsCell renders alarm reasons for text output; an empty list is "none".
func AlarmReasonsCell(v []string, sep string) string {
	if len(v) == 0 {
		return "none"
	}
	return strings.Join(v, sep)
}
