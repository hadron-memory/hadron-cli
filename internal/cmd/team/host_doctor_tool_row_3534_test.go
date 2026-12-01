package team

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cli#3534: doctor's human account row names the resolved tool, the same internal value --json already
// reports; the JSON itself does not move.
func TestDoctorAccountRowNamesTheTool3534(t *testing.T) {
	dir, err := os.MkdirTemp(settingsTempRoot3227(), "doctor-row-3534-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "accounts.yaml")
	body := "accounts:\n  ds:\n    family: deepseek\n    tool: claude-code\n  cx:\n    family: claude\n    tool: codex\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		present  bool
		wantRows []string
		wantJSON string
	}{
		{
			name: "programs present", present: true,
			wantRows: []string{"  account ds (deepseek, tool=claude): ok", "  account cx (claude, tool=codex): ok"},
			wantJSON: `[{"name":"cx","family":"claude","tool":"codex","program":"/bin/codex","programFound":true,"configDir":null,"configDirFound":null,"problems":[]},{"name":"ds","family":"deepseek","tool":"claude","program":"/bin/claude","programFound":true,"configDir":null,"configDirFound":null,"problems":[]}]`,
		},
		{
			name: "programs missing", present: false,
			wantRows: []string{"  account ds (deepseek, tool=claude): MISSING", "  account cx (claude, tool=codex): MISSING"},
			wantJSON: `[{"name":"cx","family":"claude","tool":"codex","program":null,"programFound":false,"configDir":null,"configDirFound":null,"problems":[{"code":"ACCOUNT_PROGRAM_NOT_FOUND","message":"` + bq3534("codex") + ` is not on PATH","fix":"install ` + bq3534("codex") + `, or name the program's absolute path as ` + bq3534("program") + ` in an entry of the accounts file"}]},{"name":"ds","family":"deepseek","tool":"claude","program":null,"programFound":false,"configDir":null,"configDirFound":null,"problems":[{"code":"ACCOUNT_PROGRAM_NOT_FOUND","message":"` + bq3534("claude") + ` is not on PATH","fix":"install ` + bq3534("claude") + `, or name the program's absolute path as ` + bq3534("program") + ` in an entry of the accounts file"}]}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := doctorEnv3236(true, "ext4")
			env.AccountsPath = func() (string, error) { return path, nil }
			look := env.Facts.LookPath
			env.Facts.LookPath = func(name string) (string, error) {
				if (name == "claude" || name == "codex") && !tc.present {
					return "", os.ErrNotExist
				}
				return look(name)
			}
			d, _, _ := buildHostDoctor(context.Background(), env, "", false)
			got, err := json.Marshal(d.Accounts)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.wantJSON {
				t.Fatalf("--json accounts moved:\n got %s\nwant %s", got, tc.wantJSON)
			}
			var out bytes.Buffer
			if err := renderHostDoctor(&out, d); err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(out.String(), "\n")
			for _, want := range tc.wantRows {
				found := false
				for _, l := range lines {
					found = found || l == want
				}
				if !found {
					t.Fatalf("human output lacks the row %q:\n%s", want, out.String())
				}
			}
		})
	}
}

// bq3534 backquotes s, for the JSON goldens' Markdown code spans.
func bq3534(s string) string { return "`" + s + "`" }
