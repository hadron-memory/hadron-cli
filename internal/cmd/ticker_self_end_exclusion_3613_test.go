package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3613 (cor:agt:080:20, hadron-server#5899/#5987): a worker ending its OWN
// subscription to a ticker it gets only through its role Agent's list is
// answered with `subscription: null` and the live opt-out in `exclusion`.
// That is a success (the opt-out was recorded): exit 0, the opt-out printed in
// text and in --json. A null subscription with no exclusion stays the error.

const exclusionFixture3613 = `{"id":"x1","ticker":{"id":"t1"},"worker":{"id":"w1","name":"Worker","urn":null},"createdAt":"2026-12-03T10:00:00Z","endedAt":null,"endedReason":null}`

type selfEnd3613 struct {
	name   string
	verb   string
	plain  string
	instr  string
	field  string
	prefix []string
}

func selfEndCases3613() []selfEnd3613 {
	var out []selfEnd3613
	for _, instructed := range []bool{false, true} {
		for _, verb := range []string{"subscribe", "unsubscribe"} {
			op, field := "SubscribeTicker", "subscribeWorker"
			if verb == "unsubscribe" {
				op, field = "UnsubscribeTicker", "unsubscribeWorker"
			}
			c := selfEnd3613{verb: verb, plain: op, instr: op + "Instructed", field: field, prefix: []string{"ticker", verb, tickerRef, "--worker", workerRef}}
			c.name = verb
			if instructed {
				c.name += "-instructed"
				c.prefix = append(c.prefix, "--instruction", tk2773Claim)
			}
			out = append(out, c)
		}
	}
	return out
}

func (c selfEnd3613) run(t *testing.T, answer string, extra ...string) (string, error) {
	t.Helper()
	body := `{"data":{"` + c.field + `":` + answer + `}}`
	// Only the operation this case must send is answered: a routing regression
	// (ignoring or inventing --instruction) gets no data and fails the case.
	want := c.plain
	if len(c.prefix) > 5 {
		want = c.instr
	}
	gql := fakeGraphQL(t, map[string]string{want: body})
	f, out := testFactory(t)
	r := NewRootCmd(f)
	r.SetArgs(append(append(append([]string{}, c.prefix...), extra...), "--server", gql.URL))
	err := r.Execute()
	return out.String(), err
}

// unsubscribeCases3613 are the cases a worker's self-end can answer with an
// exclusion; subscribe always answers exclusion null (the server's contract).
func unsubscribeCases3613() []selfEnd3613 {
	var out []selfEnd3613
	for _, c := range selfEndCases3613() {
		if c.verb == "unsubscribe" {
			out = append(out, c)
		}
	}
	return out
}

// A null subscription with an exclusion exits 0 and shows the opt-out.
func TestTickerNullSubscriptionWithExclusionIsSuccess3613(t *testing.T) {
	for _, c := range unsubscribeCases3613() {
		t.Run(c.name, func(t *testing.T) {
			answer := `{"subscription":null,"exclusion":` + exclusionFixture3613 + `,"announcement":null}`
			text, err := c.run(t, answer)
			if err != nil {
				t.Fatalf("a role-list-only self-end must exit 0: %v", err)
			}
			for _, want := range []string{"opted out", tickerRef, "2026-12-03T10:00:00Z", "Worker (w1)"} {
				if !strings.Contains(text, want) {
					t.Fatalf("text lacks %q:\n%s", want, text)
				}
			}
			if strings.Contains(text, "subscription s") {
				t.Fatalf("text invents a subscription:\n%s", text)
			}
			js, err := c.run(t, answer, "--json")
			if err != nil {
				t.Fatal(err)
			}
			var d map[string]json.RawMessage
			if err := json.Unmarshal([]byte(js), &d); err != nil {
				t.Fatal(err)
			}
			if string(d["subscription"]) != "null" {
				t.Fatalf("subscription must be null: %s", js)
			}
			var x map[string]any
			if err := json.Unmarshal(d["exclusion"], &x); err != nil || x["id"] != "x1" || x["tickerId"] != "t1" || x["createdAt"] != "2026-12-03T10:00:00Z" {
				t.Fatalf("exclusion object: %s (%v)", d["exclusion"], err)
			}
			for _, k := range []string{"endedAt", "endedReason"} {
				if v, ok := x[k]; !ok || v != nil {
					t.Fatalf("%s must be present and null: %s", k, d["exclusion"])
				}
			}
			if w, _ := x["worker"].(map[string]any); w["id"] != "w1" || w["name"] != "Worker" {
				t.Fatalf("worker identity: %s", d["exclusion"])
			}
			if _, ok := d["announcement"]; !ok {
				t.Fatalf("announcement dropped: %s", js)
			}
		})
	}
}

// A subscription AND an exclusion (the worker's own row and its list entry
// both ended) prints both.
func TestTickerSubscriptionWithExclusionPrintsBoth3613(t *testing.T) {
	for _, c := range unsubscribeCases3613() {
		t.Run(c.name, func(t *testing.T) {
			answer := `{"subscription":` + subscriptionFixture + `,"exclusion":` + exclusionFixture3613 + `,"announcement":null}`
			text, err := c.run(t, answer)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(text, "subscription s1") || !strings.Contains(text, "opted out") {
				t.Fatalf("both must print:\n%s", text)
			}
			js, _ := c.run(t, answer, "--json")
			var d struct {
				Subscription map[string]any `json:"subscription"`
				Exclusion    map[string]any `json:"exclusion"`
			}
			if err := json.Unmarshal([]byte(js), &d); err != nil || d.Subscription["id"] != "s1" || d.Exclusion["id"] != "x1" {
				t.Fatalf("%s (%v)", js, err)
			}
		})
	}
}

// Null on both is still the error: nothing was recorded.
func TestTickerNullSubscriptionNullExclusionStaysTheError3613(t *testing.T) {
	for _, c := range selfEndCases3613() {
		for name, answer := range map[string]string{
			"null exclusion":   `{"subscription":null,"exclusion":null,"announcement":null}`,
			"absent exclusion": `{"subscription":null,"announcement":null}`,
		} {
			t.Run(c.name+"/"+name, func(t *testing.T) {
				text, err := c.run(t, answer, "--json")
				if err == nil || exitCodeFor(err) != exitcode.Error || !strings.Contains(err.Error(), "server returned no subscription") {
					t.Fatalf("want exit 1 'no subscription', got %v", err)
				}
				if text != "" {
					t.Fatalf("nothing is printed: %s", text)
				}
			})
		}
	}
}

// A normal subscribe prints nothing new in text and carries `exclusion: null`
// (never absent, never []) in --json.
func TestTickerNormalAnswerHasNullExclusion3613(t *testing.T) {
	for _, c := range selfEndCases3613() {
		t.Run(c.name, func(t *testing.T) {
			answer := `{"subscription":` + subscriptionFixture + `,"exclusion":null,"announcement":null}`
			text, err := c.run(t, answer)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(text, "opted out") || strings.Count(text, "\n") != 1 {
				t.Fatalf("a normal answer prints its one line only:\n%s", text)
			}
			js, err := c.run(t, answer, "--json")
			if err != nil {
				t.Fatal(err)
			}
			var d map[string]json.RawMessage
			if err := json.Unmarshal([]byte(js), &d); err != nil {
				t.Fatal(err)
			}
			if v, ok := d["exclusion"]; !ok || string(v) != "null" {
				t.Fatalf("exclusion must be present and null: %s", js)
			}
		})
	}
}

// The four operations select the exclusion, so the server's answer reaches the
// command (a fake server answers whatever it is given; the document is what the
// real server sees).
func TestTickerSubscribeDocumentsSelectExclusion3613(t *testing.T) {
	docs := map[string]string{
		"SubscribeTicker":             gen.SubscribeTicker_Operation,
		"UnsubscribeTicker":           gen.UnsubscribeTicker_Operation,
		"SubscribeTickerInstructed":   gen.SubscribeTickerInstructed_Operation,
		"UnsubscribeTickerInstructed": gen.UnsubscribeTickerInstructed_Operation,
	}
	for op, doc := range docs {
		t.Run(op, func(t *testing.T) {
			flat := strings.Join(strings.Fields(doc), " ")
			if !strings.Contains(flat, "exclusion {") || !strings.Contains(flat, "endedReason") {
				t.Fatalf("%s does not select exclusion:\n%s", op, doc)
			}
		})
	}
}

// The help says a worker may end its own role-list subscription, that this
// opts it out, and that subscribing again clears it.
func TestTickerHelpStatesTheOptOut3613(t *testing.T) {
	for _, verb := range []string{"subscribe", "unsubscribe"} {
		t.Run(verb, func(t *testing.T) {
			f, out := testFactory(t)
			r := NewRootCmd(f)
			r.SetArgs([]string{"ticker", verb, "--help"})
			if err := r.Execute(); err != nil {
				t.Fatal(err)
			}
			help := strings.ToLower(strings.Join(strings.Fields(out.String()), " "))
			clears := map[string]string{"subscribe": "subscribing again clears", "unsubscribe": "until it subscribes again"}[verb]
			for _, want := range []string{"role", "opt", clears} {
				if !strings.Contains(help, want) {
					t.Fatalf("help lacks %q: %s", want, help)
				}
			}
			if verb == "subscribe" && !strings.Contains(help, "2026-12-03") {
				t.Fatalf("subscribe help must name the minimum server date: %s", help)
			}
			if verb == "unsubscribe" && (!strings.Contains(help, "no opt-out") || strings.Contains(help, "for good")) {
				t.Fatalf("unsubscribe help must say another caller makes no opt-out, and not 'for good': %s", help)
			}
			if strings.Contains(help, "cadence limit") && verb == "subscribe" {
				t.Fatalf("subscribe help still talks of a self-subscription cadence limit: %s", help)
			}
		})
	}
}

// An exclusion that lacks its ticker or worker is an incomplete answer: exit 1,
// never a nil dereference.
func TestTickerIncompleteExclusionIsRefused3613(t *testing.T) {
	for name, x := range map[string]string{
		"no ticker": `{"id":"x1","ticker":null,"worker":{"id":"w1","name":"Worker","urn":null},"createdAt":"2026-12-03T10:00:00Z","endedAt":null,"endedReason":null}`,
		"no worker": `{"id":"x1","ticker":{"id":"t1"},"worker":null,"createdAt":"2026-12-03T10:00:00Z","endedAt":null,"endedReason":null}`,
	} {
		for _, c := range unsubscribeCases3613() {
			t.Run(c.name+"/"+name, func(t *testing.T) {
				text, err := c.run(t, `{"subscription":null,"exclusion":`+x+`,"announcement":null}`, "--json")
				if err == nil || exitCodeFor(err) != exitcode.Error || !strings.Contains(err.Error(), "incomplete opt-out") || text != "" {
					t.Fatalf("want exit 1 'incomplete opt-out' and no output, got %v / %q", err, text)
				}
			})
		}
	}
}
