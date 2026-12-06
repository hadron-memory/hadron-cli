package team

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// cli#3685 blind F1: describeApp's fallback paths return the ref the caller used. A flag value is validated before
// it gets here, but the helper takes any string, so it must not print one unneutralised when the identity lookup
// fails, returns no App or returns an empty URN.
func TestDescribeAppFallbacksNeutraliseTheRef3685(t *testing.T) {
	const esc = "\u001b[31m\u001b]0;pwn\u0007\u202e"
	for name, body := range map[string]string{
		"lookup fails": `{"errors":[{"message":"boom"}]}`,
		"no app":       `{"data":{"app":null}}`,
		"empty urn":    `{"data":{"app":{"id":"a1","urn":"","name":""}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("HADRON_TOKEN", "synthetic-key")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			streams, _, _ := output.Test()
			f := &cmdutil.Factory{IOStreams: streams, ServerFlag: srv.URL}
			got := describeApp(context.Background(), f, "acme.com:eng"+esc)
			for _, bad := range []string{"\u001b", "\u0007", "\u202e"} {
				if strings.Contains(got, bad) {
					t.Fatalf("label carries %q: %q", bad, got)
				}
			}
			if !strings.HasPrefix(got, "acme.com:eng") {
				t.Fatalf("the label must still name the ref: %q", got)
			}
		})
	}
}
