package workflowguards

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// gitIn runs git in dir and fails the test on error (hadron-cli#3351).
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

const srcTmpl = "# provenance\nserver_sha=%SHA%\ntsx=4.23.15\ngraphql=16.15.0\n"

func writeSnap(t *testing.T, dir, schema, sha, tsx string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "schema"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(srcTmpl, "%SHA%", sha)
	if tsx != "" {
		src = strings.ReplaceAll(src, "tsx=4.23.15", "tsx="+tsx)
	}
	for f, c := range map[string]string{"schema/schema.graphql": schema, "schema/SOURCE": src} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSchemaSourceMoveGuard3351 runs scripts/check-schema-source-moves.sh for real
// against throwaway repos: a PR that changes schema/schema.graphql must also change
// schema/SOURCE's server_sha (cli#3336 refreshed the schema and left the pin, and the
// nightly snapshot-reproduces job then failed on every run until cli#3347).
func TestSchemaSourceMoveGuard3351(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	script := repoFile(t, "scripts/check-schema-source-moves.sh")
	const sha1 = "1111111111111111111111111111111111111111"
	const sha2 = "2222222222222222222222222222222222222222"
	cases := []struct {
		name        string
		schema, sha string
		tsx         string
		mainMoves   bool // main moves the snapshot after the PR branched
		want        int
		wantOut     string
	}{
		{name: "neither file changes passes", schema: "type A", sha: sha1, want: 0},
		{name: "schema alone fails", schema: "type B", sha: sha1, want: 1, wantOut: "schema/schema.graphql changed"},
		{name: "schema and server_sha together pass", schema: "type B", sha: sha2, want: 0},
		{name: "SOURCE alone passes", schema: "type A", sha: sha2, want: 0},
		{name: "schema with only another SOURCE line changed fails", schema: "type B", sha: sha1, tsx: "4.99.0", want: 1, wantOut: "server_sha"},
		{name: "main moving server_sha after the branch is not the PR's change", schema: "type A", sha: sha1, mainMoves: true, want: 0},
		{name: "main moving server_sha cannot excuse a PR that changed the schema and left it", schema: "type B", sha: sha1, mainMoves: true, want: 1, wantOut: "server_sha"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			gitIn(t, dir, "init", "-q", "-b", "main")
			writeSnap(t, dir, "type A", sha1, "")
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-q", "-m", "base")
			gitIn(t, dir, "switch", "-q", "-c", "pr")
			writeSnap(t, dir, tc.schema, tc.sha, tc.tsx)
			if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-q", "-m", "pr", "--allow-empty")
			if tc.mainMoves {
				gitIn(t, dir, "switch", "-q", "main")
				writeSnap(t, dir, "type A", sha2, "")
				gitIn(t, dir, "add", "-A")
				gitIn(t, dir, "commit", "-q", "-m", "main moves")
				gitIn(t, dir, "switch", "-q", "pr")
			}
			out, code := run(t, dir, nil, "bash", script, "main", "pr")
			if code != tc.want {
				t.Fatalf("exit %d, want %d:\n%s", code, tc.want, out)
			}
			if tc.wantOut != "" && !strings.Contains(out, tc.wantOut) {
				t.Fatalf("output lacks %q:\n%s", tc.wantOut, out)
			}
		})
	}
}

func TestSchemaSourceMoveGuardRefusesBadInput3351(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	script := repoFile(t, "scripts/check-schema-source-moves.sh")
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	writeSnap(t, dir, "type A", "1111111111111111111111111111111111111111", "")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "base")
	if out, code := run(t, dir, nil, "bash", script); code != 2 || !strings.Contains(out, "usage") {
		t.Fatalf("no args: exit %d, want 2 with usage:\n%s", code, out)
	}
	if out, code := run(t, dir, nil, "bash", script, "main", "nosuchref"); code != 2 {
		t.Fatalf("unknown ref: exit %d, want 2 (a guard that cannot judge must not pass):\n%s", code, out)
	}
	// A SOURCE without exactly one server_sha= line cannot be judged: loud refusal, not a pass.
	gitIn(t, dir, "switch", "-q", "-c", "pr")
	_ = os.WriteFile(filepath.Join(dir, "schema/schema.graphql"), []byte("type B"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "schema/SOURCE"), []byte("tsx=1\n"), 0o644)
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "pr")
	if out, code := run(t, dir, nil, "bash", script, "main", "pr"); code != 2 || !strings.Contains(out, "server_sha") {
		t.Fatalf("SOURCE without server_sha: exit %d, want 2:\n%s", code, out)
	}
}

// TestCIRunsTheSchemaSourceGuardOnPullRequestsWithoutASecret3351 pins the wiring: the
// guard is a step of the CI build job, runs only on pull requests, reads the PR head
// (not the merge ref), and names no secret (fork PRs have none).
func TestCIRunsTheSchemaSourceGuardOnPullRequestsWithoutASecret3351(t *testing.T) {
	raw, err := os.ReadFile(repoFile(t, ".github/workflows/ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string `yaml:"name"`
				If   string `yaml:"if"`
				Run  string `yaml:"run"`
				Env  map[string]string
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, st := range wf.Jobs["build"].Steps {
		if !strings.Contains(st.Run, "check-schema-source-moves.sh") {
			continue
		}
		found++
		if st.If != "github.event_name == 'pull_request'" {
			t.Errorf("the guard step runs under %q, want pull_request only", st.If)
		}
		if !strings.Contains(st.Run, "github.event.pull_request.head.sha") {
			t.Errorf("the guard must judge the PR head, not the merge ref:\n%s", st.Run)
		}
		if strings.Contains(st.Run, "secrets.") || len(st.Env) > 0 {
			t.Errorf("the guard must need no secret or env:\n%s", st.Run)
		}
	}
	if found != 1 {
		t.Fatalf("the build job has %d steps running the guard, want exactly 1", found)
	}
}
