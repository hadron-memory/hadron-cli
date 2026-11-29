package team

// cli#3164 follow-ups to the counts' named field: a refusal names the count and
// says nothing was printed, a named that does not pair with ids is refused,
// the null-entry refusal holds at every nesting level and in both output modes.

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// count3164 is one count with the given ids and named JSON.
func count3164(ids, named string) string {
	return fmt.Sprintf(`{"total":1,"ids":%s,"truncated":false,"named":%s}`, ids, named)
}

const emptyCount3164 = `{"total":0,"ids":[],"truncated":false,"named":[]}`

// nestedBody3164 serves one bad count at the named place, every other count
// being empty and well formed.
func nestedBody3164(place, ids, named string) string {
	bad := count3164(ids, named)
	pick := func(p string) string {
		if p == place {
			return bad
		}
		return emptyCount3164
	}
	return `{"data":{"teamMetrics":{
	"appId":"01a1app0000000000000000000aaaaa","asOf":"2026-11-25T01:00:00Z",
	"window":{"since":"2026-11-18T01:00:00Z","until":"2026-11-25T01:00:00Z"},
	"startedOwned":{"all":` + pick("startedOwned.all") + `,"ownersTruncated":false,"byOwner":[
		{"owner":{"id":"o1","kind":"WORKER","name":"Jimmy","urn":"u"},"projectsTruncated":false,
		 "tasks":` + pick("startedOwned.byOwner[0].tasks") + `,
		 "byProject":[{"project":{"handle":"p","noProject":false,"taskId":null,"title":null},
		   "tasks":` + pick("startedOwned.byOwner[0].byProject[0].tasks") + `}]}]},
	"projects":{"truncated":false,"items":[{"project":{"handle":"p","noProject":false,"taskId":null,"title":null},
		"children":[{"status":"STARTED","tasks":` + pick("projects.items[0].children[0].tasks") + `}]}]},
	"workers":{"active":` + pick("workers.active") + `,"idle":` + pick("workers.idle") + `,
		"overdue":` + pick("workers.overdue") + `,"inop":` + pick("workers.inop") + `},
	"flow":{"completed":` + pick("flow.completed") + `,"started":` + pick("flow.started") + `}
}}}`
}

// Every count reads through countFromGen with its own label, in both output
// modes: the refusal names the count and says nothing was printed.
func TestTeamMetricsRefusalNamesTheCount_3164(t *testing.T) {
	places := []string{
		"startedOwned.all", "startedOwned.byOwner[0].tasks", "startedOwned.byOwner[0].byProject[0].tasks",
		"projects.items[0].children[0].tasks", "workers.active", "workers.idle", "workers.overdue",
		"workers.inop", "flow.completed", "flow.started",
	}
	for _, place := range places {
		for _, mode := range [][]string{{"--json"}, {"--ids"}} {
			t.Run(place+" "+strings.Join(mode, ""), func(t *testing.T) {
				out, err := runMetrics3099With(t, nestedBody3164(place, `["a"]`, `[null]`), mode...)
				if err == nil {
					t.Fatalf("a null named entry must fail, got:\n%s", out)
				}
				var coded *exitcode.CodedError
				if !errors.As(err, &coded) || coded.Code != exitcode.Error {
					t.Fatalf("want exit 1, got %v", err)
				}
				if !strings.Contains(coded.Error(), "count "+place+":") {
					t.Errorf("the refusal must name the count %q: %v", place, coded)
				}
				if !strings.Contains(coded.Error(), "nothing was printed") || strings.Contains(coded.Error(), "nothing was read") {
					t.Errorf("the refusal must say nothing was printed: %v", coded)
				}
				if strings.TrimSpace(out) != "" {
					t.Errorf("nothing may be printed:\n%s", out)
				}
			})
		}
	}
}

// A named that does not pair with ids one to one, in order, is refused, never
// repaired by padding or dropping.
func TestTeamMetricsMisalignedNamedRefused_3164(t *testing.T) {
	cases := map[string]struct{ ids, named, want string }{
		"short":     {`["a","b"]`, `[{"id":"a","name":"A"}]`, "named has 1 entries for 2 ids"},
		"long":      {`["a"]`, `[{"id":"a","name":"A"},{"id":"b","name":"B"}]`, "named has 2 entries for 1 ids"},
		"reordered": {`["a","b"]`, `[{"id":"b","name":"B"},{"id":"a","name":"A"}]`, "named entry 0 is for id \"b\" but ids[0] is \"a\""},
		"other id":  {`["a"]`, `[{"id":"z","name":"Z"}]`, "named entry 0 is for id \"z\" but ids[0] is \"a\""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := runMetrics3099With(t, nestedBody3164("workers.active", c.ids, c.named), "--json")
			if err == nil {
				t.Fatalf("a misaligned named must be refused, got:\n%s", out)
			}
			if !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "workers.active") {
				t.Errorf("want %q naming the count, got %v", c.want, err)
			}
			if strings.TrimSpace(out) != "" {
				t.Errorf("nothing may be printed:\n%s", out)
			}
		})
	}
}

// A missing name is a non-nil entry with a null name: kept, aligned, never a
// refusal. Pins that the alignment check does not over-refuse.
func TestTeamMetricsNullNameStillAligned_3164(t *testing.T) {
	out, err := runMetrics3099With(t, nestedBody3164("workers.active", `["a","b"]`, `[{"id":"a","name":null},{"id":"b","name":"B"}]`), "--ids")
	if err != nil {
		t.Fatalf("a null name is not malformed: %v", err)
	}
	if !strings.Contains(out, "a b (B)") {
		t.Errorf("want the bare id then the named one:\n%s", out)
	}
}

// An empty count never renders "named": null, wherever the empty count came
// from (a count the server omitted reads as empty).
func TestTeamMetricsOmittedCountNamedIsEmptyList_3164(t *testing.T) {
	// workers:null drops all four worker counts, so each reads as the empty count.
	body := nestedBody3164("none", `[]`, `[]`)
	i := strings.Index(body, `"workers":{`)
	j := strings.Index(body, `"flow":`)
	body = body[:i] + `"workers":null,` + body[j:]
	out, err := runMetrics3099With(t, body, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, `"named": null`) || !strings.Contains(out, `"named": []`) {
		t.Errorf("named must be [] and never null:\n%s", out)
	}
}
