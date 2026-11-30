package cmd

import (
	"strings"
	"testing"
)

// cli#3439: two server floors trace to one mid-day server merge, so a release dated that day may or may not carry
// the feature. The help states the conservative date with the qualification, and says "a server without it" rather
// than "older", which read against the date and contradicted the qualification.
func TestHelpFloorWording3439(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		want, gone []string
	}{
		{
			args: []string{"team", "grant", "list", "--help"},
			want: []string{"released on or after 2026-11-30 (some servers released on 2026-11-29 also work); a server without it fails the read"},
			gone: []string{"anything older fails the read"},
		},
		{
			args: []string{"team", "grant", "get", "--help"},
			want: []string{"released on or after 2026-11-30 (some servers released on 2026-11-29 also work); a server without it fails the read"},
			gone: []string{"anything older fails the read"},
		},
		{
			args: []string{"app", "agent", "add", "--help"},
			want: []string{"Reading the report needs a server released on or after 2026-11-30 (some servers released on 2026-11-29 also work); a server without it fails the whole install call, not only the report."},
			gone: []string{"released on or after 2026-11-29;", "an older server fails the whole install call"},
		},
	} {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(tc.args)
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		help := strings.Join(strings.Fields(out.String()), " ")
		for _, w := range tc.want {
			if !strings.Contains(help, w) {
				t.Errorf("%v must say %q:\n%s", tc.args, w, out.String())
			}
		}
		for _, g := range tc.gone {
			if strings.Contains(help, g) {
				t.Errorf("%v still says %q", tc.args, g)
			}
		}
	}
}
