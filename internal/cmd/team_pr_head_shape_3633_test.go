package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3633: every head-taking `coding pr` verb accepts the head both as --head and as a trailing
// positional, so a caller who reaches for a sibling's shape is not refused.

const conflictingPRHead = "fedcba9876543210fedcba9876543210fedcba98"

type prHeadTestCase struct {
	verb, op, field string
	extra           []string // flags the verb needs besides the head
}

var prHeadTestCases = []prHeadTestCase{
	{"freeze", "PRFreeze", "freezePullRequestHead", nil},
	{"seat", "PRSeat", "assignReviewSeat", []string{"--slot", "local"}},
	{"verdict", "PRVerdict", "recordReviewVerdict", []string{"--verdict", "APPROVE"}},
	{"withdraw", "PRWithdraw", "withdrawReviewVerdict", nil},
	{"readiness", "PRReadiness", "pullRequestReadiness", nil},
	{"ready", "PRReady", "recordReadyCall", nil},
}

func (v prHeadTestCase) reply() string {
	if v.verb == "readiness" {
		return `{"data":{"pullRequestReadiness":{"ready":false,"head":"` + prHead1664 + `","slots":[]}}}`
	}
	return `{"data":{"` + v.field + `":{"task":{"id":"t1","handle":"AT0.7","status":"STARTED"},"action":{"code":"pr.ready","state":"WITHHELD","taskLoc":null,"taskUrn":null}}}}`
}

func (v prHeadTestCase) args(tail ...string) []string {
	return append(append([]string{v.verb, "AT0.7"}, v.extra...), tail...)
}

func TestPRHeadShape3633BothFormsReachTheSamePoint(t *testing.T) {
	for _, v := range prHeadTestCases {
		for name, tail := range map[string][]string{
			"flag":       {"--head", prHead1664},
			"positional": {prHead1664},
			"both-same":  {prHead1664, "--head", prHead1664},
		} {
			t.Run(v.verb+"/"+name, func(t *testing.T) {
				out, n, raw, err := runPR1664(t, v.op, v.reply(), v.args(append(tail, "--json")...)...)
				if err != nil || n != 1 {
					t.Fatalf("calls=%d err=%v out=%s", n, err, out)
				}
				var vars map[string]any
				if json.Unmarshal(raw, &vars) != nil || vars["head"] != prHead1664 {
					t.Fatalf("head not passed: %s", raw)
				}
			})
		}
	}
}

func TestPRHeadShape3633MissingHeadNamesTheFlag(t *testing.T) {
	for _, v := range prHeadTestCases {
		t.Run(v.verb, func(t *testing.T) {
			_, n, _, err := runPR1664(t, v.op, `{}`, v.args()...)
			if err == nil || exitCodeFor(err) != exitcode.Usage || n != 0 {
				t.Fatalf("calls=%d err=%v", n, err)
			}
			if !strings.Contains(err.Error(), "--head") || strings.Contains(err.Error(), "40-hex") {
				t.Fatalf("a missing head must name --head, not the 40-hex refusal: %q", err)
			}
		})
	}
}

func TestPRHeadShape3633BadHeadKeepsTheExistingRefusal(t *testing.T) {
	for _, v := range prHeadTestCases {
		for name, tail := range map[string][]string{"flag": {"--head", "abc"}, "positional": {"abc"}} {
			t.Run(v.verb+"/"+name, func(t *testing.T) {
				_, n, _, err := runPR1664(t, v.op, `{}`, v.args(tail...)...)
				if err == nil || exitCodeFor(err) != exitcode.Usage || n != 0 || err.Error() != "head must be a full 40-hex SHA" {
					t.Fatalf("calls=%d err=%v", n, err)
				}
			})
		}
	}
}

func TestPRHeadShape3633DifferingHeadsAreRefused(t *testing.T) {
	for _, v := range prHeadTestCases {
		t.Run(v.verb, func(t *testing.T) {
			_, n, _, err := runPR1664(t, v.op, `{}`, v.args(prHead1664, "--head", conflictingPRHead)...)
			if err == nil || exitCodeFor(err) != exitcode.Usage || n != 0 {
				t.Fatalf("calls=%d err=%v", n, err)
			}
			// Names both forms; never echoes a typed value (#2898 policy, cli#3029).
			msg := err.Error()
			if !strings.Contains(msg, "--head") || !strings.Contains(msg, "argument") || strings.Contains(msg, prHead1664) || strings.Contains(msg, conflictingPRHead) {
				t.Fatalf("the refusal must name both forms and echo neither value: %q", err)
			}
		})
	}
}

func TestPRHeadShape3633ScheduleUnchanged(t *testing.T) {
	_, n, _, err := runPR1664(t, "PRSchedule", `{}`, "schedule", "AT0.7", "--slot", "local", prHead1664)
	if err == nil || exitCodeFor(err) != exitcode.Usage || n != 0 {
		t.Fatalf("schedule takes no head: calls=%d err=%v", n, err)
	}
}

func TestPRHeadShape3633EmptyAndMixedCase(t *testing.T) {
	upper := strings.ToUpper(prHead1664)
	for _, v := range prHeadTestCases {
		t.Run(v.verb, func(t *testing.T) {
			// An explicit empty --head is a present, malformed head, not an omitted one.
			_, n, _, err := runPR1664(t, v.op, `{}`, v.args("--head=")...)
			if err == nil || exitCodeFor(err) != exitcode.Usage || n != 0 || err.Error() != "head must be a full 40-hex SHA" {
				t.Fatalf("--head= alone: calls=%d err=%v", n, err)
			}
			_, n, _, err = runPR1664(t, v.op, `{}`, v.args(prHead1664, "--head=")...)
			if err == nil || exitCodeFor(err) != exitcode.Usage || n != 0 || !strings.Contains(err.Error(), "differ") {
				t.Fatalf("--head= with a valid positional: calls=%d err=%v", n, err)
			}
			// Exact spelling: two hex cases of one SHA are not "the same value" (loud, not guessed).
			_, n, _, err = runPR1664(t, v.op, `{}`, v.args(upper, "--head", prHead1664)...)
			if err == nil || exitCodeFor(err) != exitcode.Usage || n != 0 || !strings.Contains(err.Error(), "differ") {
				t.Fatalf("mixed case: calls=%d err=%v", n, err)
			}
			// Uppercase alone is a valid head and goes out as given, in either form.
			for _, tail := range [][]string{{"--head", upper}, {upper}} {
				_, n, raw, err := runPR1664(t, v.op, v.reply(), v.args(append(tail, "--json")...)...)
				var vars map[string]any
				if err != nil || n != 1 || json.Unmarshal(raw, &vars) != nil || vars["head"] != upper {
					t.Fatalf("uppercase %v: calls=%d err=%v %s", tail, n, err, raw)
				}
			}
		})
	}
}
