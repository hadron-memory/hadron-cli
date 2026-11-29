package team

import (
	"strings"
	"testing"
)

// hadron-cli#3321 D3: only ASCII letters fold; the Kelvin sign and the long s do not alias k and s.
func TestAsciiEqualFold3321(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Example.COM:443", "example.com:443", true},
		{"example.com", "example.com", true},
		{"example.com", "example.org", false},
		{"example.com", "example.com.", false},
		{"locals.example", "localſ.example", false}, // U+017F long s
		{"kube.example", "Kube.example", false},     // U+212A Kelvin sign
		{"a", "ab", false},
	} {
		if got := asciiEqualFold(c.a, c.b); got != c.want {
			t.Errorf("asciiEqualFold(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// D1 (exact match, no normalization) and D2 (the host-mismatch refusal names the leave remediation).
func TestProbeTransport3321HostMismatch(t *testing.T) {
	for _, c := range []struct{ entry, session string }{
		{"https://hadron.example.com", "https://hadron.example.com:443"},
		{"http://localhost:8080", "http://127.0.0.1:8080"},
		{"http://127.0.0.1:8080", "http://[::1]:8080"},
		{"https://hadron.example.com", "https://hadron.example.com."},
		{"https://locals.example", "https://localſ.example"},
	} {
		err := probeTransport(c.entry, c.session)
		if err == nil {
			t.Errorf("%s vs %s: want a refusal", c.entry, c.session)
			continue
		}
		if !strings.Contains(err.Error(), "team host leave") || !strings.Contains(err.Error(), "--server "+strings.SplitN(c.entry, "//", 2)[0]+"//") {
			t.Errorf("%s vs %s: the refusal names the leave remediation for the stored server: %v", c.entry, c.session, err)
		}
	}
	if err := probeTransport("https://Hadron.Example.com", "https://hadron.example.com"); err != nil {
		t.Errorf("ASCII case is ignored: %v", err)
	}
}

// refuseClearJoin: what it accepts and refuses (blind P3), before any request.
func TestRefuseClearJoin3321(t *testing.T) {
	for server, ok := range map[string]bool{
		"https://hadron.example.com":    true,
		"HTTPS://hadron.example.com":    true,
		"http://127.0.0.1:8080":         true,
		"http://localhost:3000":         true,
		"http://[::1]:8080":             true,
		"http://localho\u017ft:8080":    false, // U+017F long s is not "localhost" (the transport's ASCII-only rule)
		"http://app.localhost:8080":     true,
		"http://evillocalhost":          false,
		"http://foo.localhost.evil.com": false,
		"http://hadron.example.com":     false,
		"http://203.0.113.5":            false,
		"ftp://hadron.example.com":      false,
		"hadron.example.com":            false,
		"":                              false,
		"http://localhost.example.com":  false,
		"http://127.0.0.1.example.com":  false,
	} {
		if err := refuseClearJoin(server); (err == nil) != ok {
			t.Errorf("refuseClearJoin(%q) = %v, accepted should be %v", server, err, ok)
		}
	}
}

// loopbackHost is the transport's own rule, so leave's probe and join agree on it (local P3, sec10 P3).
func TestLoopbackHost3321FoldsASCIIOnly(t *testing.T) {
	for h, want := range map[string]bool{"localhost": true, "LOCALHOST": true, "app.localhost": true, "127.0.0.1": true, "::1": true, "localho\u017ft": false, "evillocalhost": false, "example.com": false} {
		if got := loopbackHost(h); got != want {
			t.Errorf("loopbackHost(%q) = %v, want %v", h, got, want)
		}
	}
}
