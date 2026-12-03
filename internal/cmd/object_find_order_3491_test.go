package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
)

func TestObjectFindNoticeOrderAndQueries3491(t *testing.T) {
	for _, field := range []string{"degraded", "encryptedLeftOut"} {
		selected := func(query string) bool {
			for _, line := range strings.Split(query, "\n") {
				if strings.TrimSpace(line) == field {
					return true
				}
			}
			return false
		}
		if !selected(gen.FindObjectsWithNotice_Operation) {
			t.Fatalf("FindObjectsWithNotice does not select %s", field)
		}
		if selected(gen.FindObjects_Operation) {
			t.Fatalf("FindObjects unexpectedly selects %s (the old-server query must not)", field)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"findObjects":{"objects":[],"total":0,"degraded":"notice"}}}`)
	}))
	defer srv.Close()
	f, _ := testFactory(t)
	var both strings.Builder
	f.IOStreams.Out, f.IOStreams.ErrOut = &both, &both
	root := NewRootCmd(f)
	root.SetArgs([]string{"object", "find", "-m", "acme.com::market", "--type", "thing", "--server", srv.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if got, want := both.String(), "\n0 shown, 0 total\nnote: object find degraded: notice\n"; got != want {
		t.Fatalf("combined output %q, want %q", got, want)
	}
}

func TestObjectFindNoticeJSONIndependently3491(t *testing.T) {
	for _, tc := range []struct{ fields, present, absent string }{
		{`,"degraded":"future","encryptedLeftOut":[]`, "degraded", "encryptedLeftOut"},
		{`,"degraded":null,"encryptedLeftOut":["hrn:mem:a:x"]`, "encryptedLeftOut", "degraded"},
	} {
		out, stderr, _, err := runObjectNotice3491(t, func(_ string, _ json.RawMessage) string {
			return `{"data":{"findObjects":{"objects":[],"total":0` + tc.fields + `}}}`
		}, true)
		var decoded map[string]json.RawMessage
		if err != nil || stderr != "" || json.Unmarshal([]byte(out), &decoded) != nil || decoded[tc.present] == nil || decoded[tc.absent] != nil {
			t.Fatalf("output=%q stderr=%q err=%v", out, stderr, err)
		}
	}
}
