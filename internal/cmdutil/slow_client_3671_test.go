package cmdutil

import (
	"net/http"
	"testing"
	"time"
)

// A server-run model call outlives the ordinary 30 s timeout (the server allows
// a 60 s request).
func TestWithHTTPTimeoutOnlyLengthensACopy3671(t *testing.T) {
	f := NewFactory()
	orig := f.HTTPClient
	got := withHTTPTimeout(orig, 90*time.Second)
	if got.Timeout != 90*time.Second || orig.Timeout != 30*time.Second || got == orig {
		t.Fatalf("got %v, original %v", got.Timeout, orig.Timeout)
	}
	if longer := withHTTPTimeout(&http.Client{Timeout: 0}, time.Second); longer.Timeout != 0 {
		t.Fatalf("no timeout must stay none, got %v", longer.Timeout)
	}
}
