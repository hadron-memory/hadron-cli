package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#1766: hadron-server#5711 (R1 = A, Holger 2026-12-01) removes the
// unbounded specBacklinks / specUnresolvedReferences fields, so the CLI no
// longer carries the full-list fallback. A server without the paged field is
// schema skew: exit 2, one request, no output, never the legacy read.
func TestReferenceOldProviderIsLoudSkew1766(t *testing.T) {
	for _, verb := range []string{"backlinks", "unresolved", "lint"} {
		for _, jsonMode := range []bool{false, true} {
			field := "specUnresolvedReferencesPage"
			if verb == "backlinks" {
				field = "specBacklinksPage"
			}
			for _, tt := range []struct{ name, body string }{
				{"coded", absentReferenceField1554(field)},
				// The #1768 shape: the same rejection without an extensions code.
				{"uncoded", fmt.Sprintf(`{"errors":[{"message":%q}]}`, `Cannot query field "`+field+`" on type "Query".`)},
			} {
				t.Run(fmt.Sprintf("%s/json=%v/%s", verb, jsonMode, tt.name), func(t *testing.T) {
					calls := 0
					out, ops, err := runReferenceWire1554(t, verb, jsonMode, func(op string, _ map[string]any) (string, int) {
						calls++
						if !strings.HasSuffix(op, "Page") {
							t.Errorf("legacy full read sent: %s", op)
							return `{"data":{}}`, 200
						}
						return tt.body, 400
					})
					if got := exitCodeFor(err); got != exitcode.Usage {
						t.Fatalf("exit = %d, want %d (schema skew); err=%v out=%q ops=%v", got, exitcode.Usage, err, out, ops)
					}
					if out != "" || calls != 1 {
						t.Fatalf("out=%q calls=%d ops=%v", out, calls, ops)
					}
					if !strings.Contains(err.Error(), "out of sync") || !strings.Contains(err.Error(), field) {
						t.Fatalf("want the schema-skew sentence naming %s, got %v", field, err)
					}
				})
			}
		}
	}
}

// The modern path is unchanged: 20-row requests, offsets by rows served
// (short pages included), provider order and duplicates kept, everything
// drained before anything is written.
func TestReferenceModernFullDrain1766(t *testing.T) {
	const total = 45
	row := func(i int) string {
		// Rows 19 and 20 are identical, straddling the first page boundary.
		if i == 20 {
			i = 19
		}
		return strings.Replace(referenceRow1554, `"msg:020:02"`, fmt.Sprintf(`"msg:020:%02d"`, i), 1)
	}
	for _, verb := range []string{"backlinks", "unresolved", "lint"} {
		t.Run(verb, func(t *testing.T) {
			field := "specUnresolvedReferencesPage"
			if verb == "backlinks" {
				field = "specBacklinksPage"
			}
			offsets := []int{}
			out, ops, err := runReferenceWire1554(t, verb, true, func(op string, v map[string]any) (string, int) {
				if op != strings.ToUpper(field[:1])+field[1:] {
					t.Errorf("unexpected reference operation %s", op)
				}
				off := int(v["offset"].(float64))
				offsets = append(offsets, off)
				n := 20
				if off == 20 {
					n = 13 // a short page (a provider clamp) is not the end
				}
				items := []string{}
				for i := off; i < off+n && i < total; i++ {
					items = append(items, row(i))
				}
				more := off+len(items) < total
				return fmt.Sprintf(`{"data":{%q:{"items":[%s],"total":%d,"hasMore":%v}}}`, field, strings.Join(items, ","), total, more), 200
			})
			if err != nil {
				t.Fatalf("err=%v ops=%v", err, ops)
			}
			if fmt.Sprint(offsets) != "[0 20 33]" {
				t.Fatalf("offsets = %v, want [0 20 33]", offsets)
			}
			targets := []string{}
			if verb == "lint" {
				var findings []map[string]any
				if e := json.Unmarshal([]byte(out), &findings); e != nil {
					t.Fatalf("%v: %s", e, out)
				}
				for _, f := range findings {
					if f["rule"] == "unresolved-reference" {
						targets = append(targets, f["message"].(string))
					}
				}
				if len(targets) != total {
					t.Fatalf("lint findings = %d, want %d", len(targets), total)
				}
				return
			}
			var dto struct {
				References []map[string]any `json:"references"`
			}
			if e := json.Unmarshal([]byte(out), &dto); e != nil {
				t.Fatalf("%v: %s", e, out)
			}
			for _, r := range dto.References {
				targets = append(targets, r["targetLoc"].(string))
			}
			if len(targets) != total || targets[0] != "msg:020:00" || targets[19] != "msg:020:19" || targets[20] != "msg:020:19" || targets[total-1] != "msg:020:44" {
				t.Fatalf("references out of order or deduplicated: %v", targets)
			}
		})
	}
}

// The operation documents for the unbounded fields are gone from the client,
// so no code path can send them: no operation file selects either field.
func TestNoLegacyReferenceOperations1766(t *testing.T) {
	files, err := filepath.Glob("../api/queries/*.graphql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no operation files: %v", err)
	}
	for _, file := range files {
		doc, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"specBacklinks(", "specUnresolvedReferences("} {
			if strings.Contains(string(doc), f) {
				t.Errorf("%s still selects the retired %s…) field", file, f)
			}
		}
	}
}

// Every reference reader's help states the new rule; none still promises the
// retired full-list read or a lint that quietly keeps only the ordinary rules.
func TestReferenceHelpStatesNoFallback1766(t *testing.T) {
	f, _ := testFactory(t)
	for _, verb := range []string{"backlinks", "unresolved", "lint"} {
		c, _, err := NewRootCmd(f).Find([]string{"spec", verb})
		if err != nil || c.Name() != verb {
			t.Fatalf("no spec %s command: %v", verb, err)
		}
		long := strings.Join(strings.Fields(c.Long), " ")
		for _, stale := range []string{"legacy reference read", "full legacy", "only ordinary lint rules run"} {
			if strings.Contains(long, stale) {
				t.Errorf("spec %s help still says %q", verb, stale)
			}
		}
		if !strings.Contains(long, "exit 2") {
			t.Errorf("spec %s help does not say an old server is exit 2", verb)
		}
	}
}
