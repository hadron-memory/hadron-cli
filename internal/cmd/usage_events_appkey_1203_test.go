package cmd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
)

// cli#1203: `usage events --app-key <id>` is ONE pass-through flag over the
// server's `appKey: ID` argument (hadron-server#2944, merged at main
// 0c46aa6a). The CLI filters, resolves and attributes nothing itself.

// Invariant 1: with the flag absent the request is byte-identical to the one
// sent before the flag existed, for a representative set of the existing flags.
func TestUsageEventsAppKeyAbsentRequestIsUnchanged(t *testing.T) {
	_, _, code, calls := usage65Run(t, usage1205Empty, "usage", "events", "--json",
		"--memory", "acme.com:kb", "--type", "read", "--limit", "5", "--offset", "10",
		"--since", "2026-10-22T00:00:00Z", "--until", "2026-10-23T00:00:00Z")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	want := `{"memoryId":"hrn:mem:acme.com:kb","eventType":"read","limit":5,"offset":10,"since":"2026-10-22T00:00:00Z","until":"2026-10-23T00:00:00Z"}`
	if got := string(calls["UsageEventsPage"]); got != want {
		t.Errorf("request changed with the flag absent:\n got %s\nwant %s", got, want)
	}
	if len(calls) != 1 || calls["UsageEventsPageByAppKey"] != nil {
		t.Errorf("the plain read must not touch the by-key operation: %v", appKey1203Ops(calls))
	}
}

// Old-server compatibility (review: old-server-graphql-document-compatibility).
// GraphQL validates the static document, so an unset variable does not hide a
// new argument: the plain operation's DOCUMENT must not mention appKey at all,
// or every `usage events` fails on a server that predates the argument. Both
// documents are pinned WHOLE (golden): any drift in either (a selection field,
// an argument rename, a regeneration reformat) fails here, not on an old server.
// The appKey rule above still holds: the plain document never mentions appKey.
// Since cli#3081, though, neither document runs on a server older than
// hadron-server#4822: the arguments are renamed (memoryId->memoryRef,
// nodeId->nodeRef; S6 of #4142) with no alias, an ordered hard break by
// ruling 0274 (cor:api:140:01). The variables keep their names.
const usageEventsPageGolden1203 = `
query UsageEventsPage ($memoryId: ID, $loc: String, $nodeId: ID, $eventType: String, $limit: Int!, $offset: Int, $since: DateTime, $until: DateTime) {
	usageEventsPage(memoryRef: $memoryId, loc: $loc, nodeRef: $nodeId, type: $eventType, limit: $limit, offset: $offset, since: $since, until: $until) {
		total
		hasMore
		items {
			id
			type
			createdAt
			memoryId
			nodeLoc
			provider
			model
			keyOwnerType
			tokensIn
			tokensOut
			costMicroCents
			correctedCostMicroCents
		}
	}
}
`

const usageEventsPageByAppKeyGolden1203 = `
query UsageEventsPageByAppKey ($appKey: ID!, $memoryId: ID, $loc: String, $nodeId: ID, $eventType: String, $limit: Int!, $offset: Int, $since: DateTime, $until: DateTime) {
	usageEventsPage(appKey: $appKey, memoryRef: $memoryId, loc: $loc, nodeRef: $nodeId, type: $eventType, limit: $limit, offset: $offset, since: $since, until: $until) {
		total
		hasMore
		items {
			id
			type
			createdAt
			memoryId
			nodeLoc
			provider
			model
			keyOwnerType
			tokensIn
			tokensOut
			costMicroCents
			correctedCostMicroCents
		}
	}
}
`

func TestUsageEventsDocumentsArePinnedWhole(t *testing.T) {
	if gen.UsageEventsPage_Operation != usageEventsPageGolden1203 {
		t.Errorf("UsageEventsPage must keep its exact document (no appKey, #2944; S6 argument names, #3081):\n got %s\nwant %s",
			gen.UsageEventsPage_Operation, usageEventsPageGolden1203)
	}
	if strings.Contains(gen.UsageEventsPage_Operation, "appKey") {
		t.Errorf("UsageEventsPage must not mention appKey:\n%s", gen.UsageEventsPage_Operation)
	}
	if gen.UsageEventsPageByAppKey_Operation != usageEventsPageByAppKeyGolden1203 {
		t.Errorf("the by-key document drifted:\n got %s\nwant %s",
			gen.UsageEventsPageByAppKey_Operation, usageEventsPageByAppKeyGolden1203)
	}
}

// The id goes to the server verbatim and composes with every other filter.
func TestUsageEventsAppKeySentVerbatimAndComposes(t *testing.T) {
	_, stderr, code, calls := usage65Run(t, usage1205Empty, "usage", "events", "--json",
		"--app-key", "01abcDEF-key", "--memory", "acme.com:kb", "--type", "read", "--limit", "5",
		"--since", "2026-10-22T00:00:00Z", "--until", "2026-10-23T00:00:00Z")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	if calls["UsageEventsPage"] != nil {
		t.Error("a key-filtered read must use the by-key operation only")
	}
	var vars map[string]any
	if err := json.Unmarshal(calls["UsageEventsPageByAppKey"], &vars); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{
		"appKey": "01abcDEF-key", "memoryId": "hrn:mem:acme.com:kb", "eventType": "read",
		"limit": float64(5), "since": "2026-10-22T00:00:00Z", "until": "2026-10-23T00:00:00Z",
	} {
		if vars[k] != want {
			t.Errorf("%s = %v, want %v", k, vars[k], want)
		}
	}
	// Alone, with no resource named: only the key and the default limit.
	_, _, code, calls = usage65Run(t, usage1205Empty, "usage", "events", "--json", "--app-key", "k1")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	vars = nil
	if err := json.Unmarshal(calls["UsageEventsPageByAppKey"], &vars); err != nil {
		t.Fatal(err)
	}
	if vars["appKey"] != "k1" {
		t.Errorf("appKey = %v", vars["appKey"])
	}
	for _, k := range []string{"memoryId", "loc", "nodeId", "eventType", "offset", "since", "until"} {
		if _, ok := vars[k]; ok {
			t.Errorf("%s must stay omitted, got %v", k, vars[k])
		}
	}
}

// An empty or blank id is a usage error before any request, like the other
// filters; there is no "no filter" spelling except omitting the flag.
func TestUsageEventsAppKeyEmptyRefusedBeforeAnyCall(t *testing.T) {
	for _, v := range []string{"", "  "} {
		out, stderr, code, calls := usage65Run(t, usage1205Empty, "usage", "events", "--app-key", v)
		if code != 2 || len(calls) != 0 || out != "" {
			t.Errorf("--app-key %q: code=%d calls=%d out=%q stderr=%q", v, code, len(calls), out, stderr)
		}
		if !strings.Contains(stderr, "--app-key must not be empty") {
			t.Errorf("the message must say the flag must not be empty: %q", stderr)
		}
	}
}

// Invariant 3: a key the caller may not filter by answers exactly as an
// unknown key. The CLI forwards the id, makes NO other call (no appKeys lookup
// that would reveal which keys exist), and exits as any not-found does, with
// the same message either way.
func TestUsageEventsAppKeyUnknownAndUnfilterableAreIdentical(t *testing.T) {
	const refusal = `{"errors":[{"message":"App key not found","extensions":{"code":"APP_KEY_NOT_FOUND"}}]}`
	var outs, errs []string
	var codes []int
	for _, key := range []string{"key-that-does-not-exist", "key-of-another-tenant"} {
		out, stderr, code, calls := usage65Run(t, refusal, "usage", "events", "--app-key", key)
		if len(calls) != 1 || calls["UsageEventsPageByAppKey"] == nil {
			t.Errorf("only UsageEventsPageByAppKey may be called, got %v", appKey1203Ops(calls))
		}
		var vars map[string]any
		if err := json.Unmarshal(calls["UsageEventsPageByAppKey"], &vars); err != nil {
			t.Fatal(err)
		}
		if vars["appKey"] != key {
			t.Errorf("the ref must go straight to the server: %v", vars)
		}
		outs, errs, codes = append(outs, out), append(errs, strings.ReplaceAll(stderr, key, "<KEY>")), append(codes, code)
	}
	if codes[0] == 0 || codes[0] != codes[1] || outs[0] != outs[1] || errs[0] != errs[1] {
		t.Errorf("unknown and unfilterable keys must answer identically: %v %q %q", codes, outs, errs)
	}
	if codes[0] != 4 {
		t.Errorf("APP_KEY_NOT_FOUND exits as a not-found (4), got %d", codes[0])
	}
	if outs[0] != "" {
		t.Errorf("a refusal prints no rows, got %q", outs[0])
	}
}

// Invariant 4: a server refusal (e.g. the role gate for a key reading itself
// before the server allows it) goes through api.MapError. It is never rendered
// as an empty result.
func TestUsageEventsAppKeyServerRefusalIsNeverEmpty(t *testing.T) {
	for _, code := range []string{"FORBIDDEN", "UNAUTHENTICATED", "BAD_USER_INPUT"} {
		resp := `{"errors":[{"message":"declined","extensions":{"code":"` + code + `"}}]}`
		out, stderr, exit, _ := usage65Run(t, resp, "usage", "events", "--app-key", "k1")
		if exit == 0 {
			t.Errorf("%s: exit 0 would read as an empty result", code)
		}
		if out != "" {
			t.Errorf("%s: stdout must carry nothing, got %q", code, out)
		}
		if !strings.Contains(stderr, "declined") {
			t.Errorf("%s: the server message must reach stderr: %q", code, stderr)
		}
	}
}

// Invariant 2 and the ruling-0244 label: the row carries no key field, so the
// CLI shows none and invents no "unattributed" cell; a filtered result is the
// server's rows, untouched.
func TestUsageEventsAppKeyAddsNoKeyColumnOrField(t *testing.T) {
	resp := `{"data":{"usageEventsPage":{"total":1,"hasMore":false,"items":[` + usage65Event + `]}}}`
	out, _, code, _ := usage65Run(t, resp, "usage", "events", "--json", "--app-key", "k-secret-id")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("%v %s", err, out)
	}
	for k := range rows[0] {
		if strings.Contains(strings.ToLower(k), "appkey") || strings.Contains(strings.ToLower(k), "key") && k != "keyOwnerType" {
			t.Errorf("unexpected key-bearing field %q", k)
		}
	}
	text, _, _, _ := usage65Run(t, resp, "usage", "events", "--app-key", "k-secret-id")
	if strings.Contains(text, "k-secret-id") || strings.Contains(strings.ToLower(text), "unattributed") {
		t.Errorf("the id is not echoed and no unattributed label exists without a server field:\n%s", text)
	}
}

// Help (gate 6707007215 + addendum 6707982936, ruling 0254, cor:acl:090:01
// rev 12): no resource means your own activity; naming a memory needs READ and
// shows every caller's events as volumes; the key flag shows that key's events
// in memories readable now plus its no-memory events, and works only for the
// key's App manager or the key itself.
func TestUsageEventsHelpStatesScopesAndAppKey(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"usage", "events", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	help := out.String()
	for _, want := range []string{
		"--app-key",
		"own activity",
		"every caller",
		"READ",
		"manages",
		"no memory",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("help must mention %q", want)
		}
	}
	if strings.Contains(help, "You only see events in memories you can read") {
		t.Error("help still states the pre-#2817 rule: a read naming no memory is now your own activity")
	}
}

func appKey1203Ops(m map[string]json.RawMessage) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	return out
}

// cli#1819 item 1: the capture map keeps only the last body per operation, so a duplicated request would pass every
// other pin here. Count by operation: one by-key request, and never the plain one.
func TestUsageEventsAppKeyIssuesExactlyOneRequest(t *testing.T) {
	_, stderr, code, _, counts := usage65RunCounting(t, usage1205Empty, "usage", "events", "--json", "--app-key", "k1")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	if counts["UsageEventsPageByAppKey"] != 1 || counts["UsageEventsPage"] != 0 || len(counts) != 1 {
		t.Errorf("want exactly one UsageEventsPageByAppKey and nothing else, got %v", counts)
	}
}

// cli#1819 item 7 (pass-through, as-is): the CLI trims and resolves nothing. Only a blank id is refused.
func TestUsageEventsAppKeyUntrimmedSentVerbatim(t *testing.T) {
	_, stderr, code, calls := usage65Run(t, usage1205Empty, "usage", "events", "--json", "--app-key", " k ")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	var vars map[string]any
	if err := json.Unmarshal(calls["UsageEventsPageByAppKey"], &vars); err != nil {
		t.Fatal(err)
	}
	if vars["appKey"] != " k " {
		t.Errorf(`appKey = %q, want " k " verbatim`, vars["appKey"])
	}
}

// cli#1819 item 9: --loc composes with --app-key like --memory and --type do.
func TestUsageEventsAppKeyComposesWithLoc(t *testing.T) {
	_, stderr, code, calls := usage65Run(t, usage1205Empty, "usage", "events", "--json",
		"--app-key", "k1", "--loc", "a:b:c", "--memory", "acme.com:kb")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	var vars map[string]any
	if err := json.Unmarshal(calls["UsageEventsPageByAppKey"], &vars); err != nil {
		t.Fatal(err)
	}
	if vars["loc"] != "a:b:c" || vars["memoryId"] != "hrn:mem:acme.com:kb" || vars["appKey"] != "k1" {
		t.Errorf("by-key variables = %v", vars)
	}
}

// cli#1819 item 4 / review F1: the shared row mapper is pinned by WHOLE output, every field populated and then null,
// on both operations. A swapped or dropped getter (or a changed JSON name) turns this red.
const usage1819Full = `{"id":"e2","type":"read","createdAt":"2026-10-23T01:02:03Z","memoryId":"m2","nodeLoc":"a:b","provider":"prov","model":"mod","keyOwnerType":"APP","tokensIn":11,"tokensOut":22,"costMicroCents":"333","correctedCostMicroCents":"222"}`
const usage1819Null = `{"id":"e3","type":"write","createdAt":"2026-10-23T04:05:06Z","memoryId":null,"nodeLoc":null,"provider":null,"model":null,"keyOwnerType":null,"tokensIn":null,"tokensOut":null,"costMicroCents":null,"correctedCostMicroCents":null}`

func TestUsageEventsJSONWholeOutputPinnedOnBothOperations(t *testing.T) {
	resp := `{"data":{"usageEventsPage":{"total":2,"hasMore":false,"items":[` + usage1819Full + `,` + usage1819Null + `]}}}`
	var want []map[string]any
	if err := json.Unmarshal([]byte(`[`+usage1819Full+`,`+usage1819Null+`]`), &want); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"usage", "events", "--json"},
		{"usage", "events", "--json", "--app-key", "k1"},
	} {
		out, stderr, code, _ := usage65Run(t, resp, args...)
		if code != 0 {
			t.Fatalf("%v: exit %d %s", args, code, stderr)
		}
		var got []map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%v: rows differ\n got %v\nwant %v", args, got, want)
		}
		if len(got) != 2 || len(got[1]) != 12 {
			t.Errorf("%v: every field must be present, null included: %v", args, got)
		}
	}
	// An empty page is the bare empty array on both operations.
	for _, args := range [][]string{{"usage", "events", "--json"}, {"usage", "events", "--json", "--app-key", "k1"}} {
		out, _, code, _ := usage65Run(t, usage1205Empty, args...)
		if code != 0 || strings.TrimSpace(out) != "[]" {
			t.Errorf("%v: empty page = %q (exit %d), want []", args, out, code)
		}
	}
}
