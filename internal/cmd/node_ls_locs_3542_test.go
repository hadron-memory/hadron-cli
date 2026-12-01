package cmd

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// locsOnWire returns filter.locs as sent, and whether the key was present.
func locsOnWire(vars map[string]any) (any, bool) {
	filter, _ := vars["filter"].(map[string]any)
	got, present := filter["locs"]
	return got, present
}

func manyLocs(n int) []string {
	locs := make([]string, n)
	for i := range locs {
		locs[i] = "a" + strconv.Itoa(i)
	}
	return locs
}

func anyList(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

// cli#3542: --locs reaches NodeFilter.locs verbatim. The list is the server's to
// judge, so the CLI neither trims, de-duplicates, caps nor checks it; an unset
// flag sends no key, and a set-but-empty one sends [] (null or absent would mean
// "no filter" and list everything).
func TestNodeListLocsWire(t *testing.T) {
	tooMany := manyLocs(201)
	for _, c := range []struct {
		name string
		args []string
		want []any // nil: no locs key
	}{
		{"unset sends nothing", nil, nil},
		{"unset beside another filter", []string{"-m", "hrn:mem:acme.com:kb"}, nil},
		{"repeat and comma", []string{"--locs", "a,b", "--locs", "c"}, []any{"a", "b", "c"}},
		{"empty string is an empty list", []string{"--locs", ""}, []any{}},
		{"values pass verbatim", []string{"--locs", "A:b, a:b,A:b,bad loc!"}, []any{"A:b", " a:b", "A:b", "bad loc!"}},
		{"no local cap", []string{"--locs", strings.Join(tooMany, ",")}, anyList(tooMany)},
		{"search path", []string{"--search", "term", "--locs", "a"}, []any{"a"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			vars, code := nodeLsChildrenRun(t, c.args...)
			if code != 0 {
				t.Fatalf("exit %d", code)
			}
			got, present := locsOnWire(vars)
			if present != (c.want != nil) {
				t.Fatalf("locs present = %v, want %v (%v)", present, c.want != nil, vars["filter"])
			}
			if present && !reflect.DeepEqual(got, any(c.want)) {
				t.Errorf("locs = %#v, want %#v", got, c.want)
			}
		})
	}
}

// cli#3542: the list ANDs with the other filters and is re-sent on every page of
// a drained or seq-mode run, and on a single --limit/--offset page.
func TestNodeListLocsEveryPage(t *testing.T) {
	want := []any{"a", "b"}
	for _, args := range [][]string{
		{"--locs", "a,b", "--prefix", "a"},
		{"--locs", "a,b", "--sort-seq", "asc"},
		{"--locs", "a,b", "--seq-gt", "3"},
	} {
		gql, rec := pagedGraphQL(t, map[string]*pagedSource{
			"FindNodes": {rows: lsNodeRows(), serve: 20, wrap: findNodesNullTotal},
		}, nil)
		if _, err := runNodeLs(t, gql.URL, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		calls := rec["FindNodes"].Calls
		if len(calls) < 3 {
			t.Fatalf("%v: want a multi-page drain, got %d request(s)", args, len(calls))
		}
		for i, vars := range calls {
			if got, _ := locsOnWire(vars); !reflect.DeepEqual(got, any(want)) {
				t.Errorf("%v: request %d locs = %#v, want %#v", args, i+1, got, want)
			}
		}
	}
	vars, code := nodeLsChildrenRun(t, "--locs", "a,b", "--limit", "5", "--offset", "10")
	if got, _ := locsOnWire(vars); code != 0 || !reflect.DeepEqual(got, any(want)) {
		t.Errorf("single page: exit %d, locs = %#v", code, got)
	}
}

// cli#3542: the comment-summary listing is a second operation sharing
// NodeFilter; it carries the list too.
func TestNodeListLocsCommentSummaryOperation(t *testing.T) {
	const op = "FindNodesWithCommentSummary"
	srv, calls := captureGraphQL(t, map[string]string{op: nodeLsChildrenEmpty})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "list", "--json", "--server", srv.URL, "--has-unresolved-comments", "--locs", "a"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	vars, ok := varsOf(t, calls, op)
	if !ok {
		t.Fatalf("%s was not sent", op)
	}
	if got, _ := locsOnWire(vars); !reflect.DeepEqual(got, any([]any{"a"})) {
		t.Errorf("locs = %#v", got)
	}
}

// cli#3542: each server refusal of the list surfaces with the usage exit code
// and the server's own message, in text and in --json. The request is sent (the
// refusal is the server's), and the CLI adds no supplied value to the message.
func TestNodeListLocsServerRefusal(t *testing.T) {
	const marker = "zzsupplied"
	for _, c := range []struct {
		name, value, message string
	}{
		{"empty", "", "findNodes: filter.locs must name at least one loc; omit it to apply no loc list."},
		{"over the cap", strings.Repeat(marker+",", 200) + marker, "findNodes: filter.locs accepts at most 200 entries."},
		{"malformed", marker + " !", "findNodes: filter.locs entries must be well-formed locs."},
	} {
		for _, asJSON := range []bool{false, true} {
			t.Run(c.name+"/json="+strconv.FormatBool(asJSON), func(t *testing.T) {
				body, err := json.Marshal(map[string]any{"errors": []any{map[string]any{
					"message": c.message, "extensions": map[string]any{"code": "BAD_USER_INPUT"},
				}}})
				if err != nil {
					t.Fatal(err)
				}
				srv, calls := captureGraphQL(t, map[string]string{"FindNodes": string(body)})
				f, out := testFactory(t)
				var errOut strings.Builder
				f.IOStreams.ErrOut = &errOut
				root := NewRootCmd(f)
				args := []string{"node", "list", "--locs", c.value, "--server", srv.URL}
				if asJSON {
					args = append(args, "--json")
				}
				root.SetArgs(args)
				err = root.Execute()
				if err == nil {
					t.Fatal("want the server's refusal")
				}
				if code := renderError(f, err); code != 2 {
					t.Fatalf("exit %d, want 2: %v", code, err)
				}
				if _, ok := calls["FindNodes"]; !ok {
					t.Fatal("the refusal must be the server's: no request was sent")
				}
				if strings.Contains(out.String()+errOut.String(), marker) {
					t.Errorf("a supplied value was echoed: out=%q err=%q", out.String(), errOut.String())
				}
				if !asJSON {
					if got, want := errOut.String(), "hadron: "+c.message+"\n"; got != want {
						t.Errorf("stderr = %q, want %q", got, want)
					}
					if out.String() != "" {
						t.Errorf("stdout = %q, want nothing", out.String())
					}
					return
				}
				var envelope struct {
					Error struct {
						Code    int    `json:"code"`
						Message string `json:"message"`
					} `json:"error"`
				}
				if err := json.Unmarshal([]byte(out.String()), &envelope); err != nil {
					t.Fatalf("not an error envelope: %v: %q", err, out.String())
				}
				if envelope.Error.Code != 2 || envelope.Error.Message != c.message {
					t.Errorf("envelope = %+v", envelope.Error)
				}
			})
		}
	}
}

// cli#3542: the help states the filter's semantics, whose the cap is, and that
// one call may not return every match.
func TestNodeListLocsHelp(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"node", "list", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{
		"--locs strings",
		"exactly one of the given locs",
		"never a prefix or a child",
		"any one of the list",
		"every other filter",
		"The server refuses an empty list, more than 200 entries",
		"--limit still applies",
		"one call may not return every match",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("help is missing %q", want)
		}
	}
}
