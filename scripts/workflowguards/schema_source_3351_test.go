package workflowguards

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// isolatedGitEnv is the process environment with every GIT_* variable removed (a
// hook or a parent git can export GIT_DIR, GIT_INDEX_FILE and friends, which would
// point the throwaway repos at the real one) and the user's and system's git config
// switched off (a global init.defaultBranch, commit.gpgsign or core.hooksPath would
// change what the tests build), then a fixed identity (hadron-cli#3363 item 5).
// GIT_CONFIG_GLOBAL needs git 2.32 or newer (an older git ignores it and reads the
// user's global config); GIT_EXEC_PATH is kept, since it names git's own helper
// directory and not a repository (hadron-cli#3371 item 6).
func isolatedGitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "GIT_EXEC_PATH=") {
			env = append(env, kv)
		}
	}
	return append(env,
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
}

// runGuard runs the guard in dir under the isolated git environment.
func runGuard(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{repoFile(t, "scripts/check-schema-source-moves.sh")}, args...)...)
	cmd.Dir = dir
	cmd.Env = isolatedGitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("running the guard: %v", err)
		}
		return string(out), ee.ExitCode()
	}
	return string(out), 0
}

// gitIn runs git in dir and fails the test on error (hadron-cli#3351).
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = isolatedGitEnv()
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
// schema/SOURCE's server_sha (hadron-cli#3336 refreshed the schema and left the pin, and the
// nightly snapshot-reproduces job then failed on every run until hadron-cli#3347).
func TestSchemaSourceMoveGuard3351(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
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
			out, code := runGuard(t, dir, "main", "pr")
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
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	writeSnap(t, dir, "type A", "1111111111111111111111111111111111111111", "")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "base")
	if out, code := runGuard(t, dir); code != 2 || !strings.Contains(out, "usage") {
		t.Fatalf("no args: exit %d, want 2 with usage:\n%s", code, out)
	}
	if out, code := runGuard(t, dir, "main", "nosuchref"); code != 2 {
		t.Fatalf("unknown ref: exit %d, want 2 (a guard that cannot judge must not pass):\n%s", code, out)
	}
	// A SOURCE without exactly one server_sha= line cannot be judged: loud refusal, not a pass.
	gitIn(t, dir, "switch", "-q", "-c", "pr")
	_ = os.WriteFile(filepath.Join(dir, "schema/schema.graphql"), []byte("type B"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "schema/SOURCE"), []byte("tsx=1\n"), 0o644)
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "pr")
	if out, code := runGuard(t, dir, "main", "pr"); code != 2 || !strings.Contains(out, "server_sha") {
		t.Fatalf("SOURCE without server_sha: exit %d, want 2:\n%s", code, out)
	}
}

// guardInvocation matches the one line that runs the guard: "bash" (the script is
// not executable in every checkout, so no bare path and no sh), the script, a base
// and a head that may be quoted, and nothing after them (hadron-cli#3371 item 5).
var guardInvocation = regexp.MustCompile(`(?m)^[ \t]*bash[ \t]+(?:\./)?scripts/check-schema-source-moves\.sh[ \t]+("[^"\n]*"|[^\s"';&|<>]+)[ \t]+("[^"\n]*"|\$\{\{[^}]*\}\}|[^\s"';&|<>]+)[ \t]*$`)

// TestGuardInvocationPattern3371 pins what the invocation pattern accepts and refuses.
func TestGuardInvocationPattern3371(t *testing.T) {
	head := "${{ github.event.pull_request.head.sha }}"
	for _, ok := range []string{
		"bash scripts/check-schema-source-moves.sh origin/main " + head,
		"bash scripts/check-schema-source-moves.sh origin/main \"" + head + "\"",
		"\tbash\tscripts/check-schema-source-moves.sh\torigin/main\t" + head + "\t",
		"bash ./scripts/check-schema-source-moves.sh \"origin/main\" \"" + head + "\"",
	} {
		if !guardInvocation.MatchString(ok) {
			t.Errorf("the pattern refuses a valid invocation %q", ok)
		}
	}
	for _, bad := range []string{
		"sh scripts/check-schema-source-moves.sh origin/main " + head,
		"scripts/check-schema-source-moves.sh origin/main " + head,
		"bash scripts/check-schema-source-moves.sh origin/main " + head + " || true",
		"bash scripts/check-schema-source-moves.sh origin/main",
		"# bash scripts/check-schema-source-moves.sh origin/main " + head,
		"bash scripts/check-schema-source-moves.sh origin/main x;true",
		"bash scripts/check-schema-source-moves.sh \"origin/main " + head,
		"bash scripts/check-schema-source-moves.sh \"origin/main\nx\" " + head,
	} {
		if guardInvocation.MatchString(bad) {
			t.Errorf("the pattern accepts %q", bad)
		}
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
				// ContinueOnError is continue-on-error: a bool or an expression, so any value.
				ContinueOnError any `yaml:"continue-on-error"`
			} `yaml:"steps"`
			ContinueOnError any `yaml:"continue-on-error"`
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
		// The invocation is "bash scripts/check-schema-source-moves.sh <base> <head>":
		// base must be origin/main and head the PR head SHA, in that order (the head
		// SHA as base would compare the PR with itself and always pass), matched on
		// the invocation line so a reworded comment or extra flag does not break it.
		inv := guardInvocation.FindStringSubmatch(st.Run)
		if inv == nil {
			t.Fatalf("no plain 'check-schema-source-moves.sh <base> <head>' line in the step (a trailing '|| true' would swallow the verdict):\n%s", st.Run)
		}
		if strings.Trim(inv[1], `"'`) != "origin/main" {
			t.Errorf("the guard's base is %q, want origin/main", inv[1])
		}
		if !strings.Contains(inv[2], "github.event.pull_request.head.sha") {
			t.Errorf("the guard must judge the PR head, not the merge ref, got %q", inv[2])
		}
		if regexp.MustCompile(`\|\|\s*(true|:|exit\s+0)`).MatchString(st.Run) {
			t.Errorf("the step must not swallow the guard's exit code:\n%s", st.Run)
		}
		if st.ContinueOnError != nil && st.ContinueOnError != false {
			t.Errorf("the step has continue-on-error %v: a failing guard would not fail CI", st.ContinueOnError)
		}
		if strings.Contains(st.Run, "secrets.") || len(st.Env) > 0 {
			t.Errorf("the guard must need no secret or env:\n%s", st.Run)
		}
	}
	if c := wf.Jobs["build"].ContinueOnError; c != nil && c != false {
		t.Errorf("the build job has continue-on-error %v: a failing guard would not fail CI", c)
	}
	if found != 1 {
		t.Fatalf("the build job has %d steps running the guard, want exactly 1", found)
	}
}

// prRepo builds a throwaway repo with main at (type A, sha1) and a branch pr that
// changes the schema to type B and sets SOURCE's server_sha line to srcLine.
func prRepo(t *testing.T, srcLine string) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	writeSnap(t, dir, "type A", "1111111111111111111111111111111111111111", "")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "base")
	gitIn(t, dir, "switch", "-q", "-c", "pr")
	writeSnap(t, dir, "type B", "x", "")
	src := "# provenance\n" + srcLine + "tsx=4.23.15\ngraphql=16.15.0\n"
	if err := os.WriteFile(filepath.Join(dir, "schema/SOURCE"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "pr")
	return dir
}

// A stale pin is judged the same from a subdirectory: the schema pathspec is
// top-anchored, not cwd-relative (hadron-cli#3363 item 1).
func TestSchemaSourceMoveGuardRunsFromASubdirectory3363(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	writeSnap(t, dir, "type A", "1111111111111111111111111111111111111111", "")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "base")
	gitIn(t, dir, "switch", "-q", "-c", "pr")
	writeSnap(t, dir, "type B", "1111111111111111111111111111111111111111", "")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "pr")
	if err := os.MkdirAll(filepath.Join(dir, "schema", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"schema", "schema/sub"} {
		if out, code := runGuard(t, filepath.Join(dir, sub), "main", "pr"); code != 1 {
			t.Fatalf("run from %q: exit %d, want 1 (a stale pin must not pass from a subdirectory):\n%s", sub, code, out)
		}
	}
}

// server_sha must be 40 lowercase hex at the head, else the guard cannot judge:
// an emptied, TODO, spaced, CRLF or uppercase value is not a commit (item 2).
func TestSchemaSourceMoveGuardRequiresA40HexServerSha3363(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	good := strings.Repeat("a", 40)
	cases := map[string]string{
		"empty":       "server_sha=\n",
		"TODO":        "server_sha=TODO\n",
		"trailing sp": "server_sha=" + good + " \n",
		"CRLF":        "server_sha=" + good + "\r\n",
		"uppercase":   "server_sha=" + strings.ToUpper(good) + "\n",
		"short":       "server_sha=" + good[:39] + "\n",
		"long":        "server_sha=" + good + "a\n",
	}
	for name, line := range cases {
		t.Run(name, func(t *testing.T) {
			out, code := runGuard(t, prRepo(t, line), "main", "pr")
			if code != 2 || !strings.Contains(out, "40 lowercase hex") {
				t.Fatalf("exit %d, want 2 naming the 40 lowercase hex rule:\n%s", code, out)
			}
		})
	}
	if out, code := runGuard(t, prRepo(t, "server_sha="+good+"\n"), "main", "pr"); code != 0 {
		t.Fatalf("a valid moved server_sha: exit %d, want 0:\n%s", code, out)
	}
}

// Each way the guard cannot find what it must compare is a loud exit 2, never a
// pass (item 3: surviving mutants of the first version).
func TestSchemaSourceMoveGuardRefusesWhatItCannotCompare3363(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	t.Run("no merge base", func(t *testing.T) {
		dir := prRepo(t, "server_sha="+strings.Repeat("a", 40)+"\n")
		gitIn(t, dir, "switch", "-q", "--orphan", "other")
		writeSnap(t, dir, "type C", strings.Repeat("b", 40), "")
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "-q", "-m", "unrelated")
		out, code := runGuard(t, dir, "other", "pr")
		if code != 2 || !strings.Contains(out, "no merge base") {
			t.Fatalf("exit %d, want 2 naming the missing merge base:\n%s", code, out)
		}
	})
	t.Run("SOURCE missing at the merge base", func(t *testing.T) {
		dir := t.TempDir()
		gitIn(t, dir, "init", "-q", "-b", "main")
		if err := os.MkdirAll(filepath.Join(dir, "schema"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "schema/schema.graphql"), []byte("type A"), 0o644)
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "-q", "-m", "base without SOURCE")
		gitIn(t, dir, "switch", "-q", "-c", "pr")
		writeSnap(t, dir, "type B", strings.Repeat("a", 40), "")
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "-q", "-m", "pr")
		out, code := runGuard(t, dir, "main", "pr")
		if code != 2 || !strings.Contains(out, "schema/SOURCE is missing at") {
			t.Fatalf("exit %d, want 2 naming the missing SOURCE:\n%s", code, out)
		}
	})
	t.Run("unknown base and unknown head", func(t *testing.T) {
		dir := prRepo(t, "server_sha="+strings.Repeat("a", 40)+"\n")
		if out, code := runGuard(t, dir, "nosuchbase", "pr"); code != 2 || !strings.Contains(out, "unknown ref nosuchbase") {
			t.Fatalf("unknown base: exit %d:\n%s", code, out)
		}
		if out, code := runGuard(t, dir, "main", "nosuchhead"); code != 2 || !strings.Contains(out, "unknown ref nosuchhead") {
			t.Fatalf("unknown head: exit %d:\n%s", code, out)
		}
	})
}

// A change to schema/SOURCE alone is judged too: a server_sha that is not 40
// lowercase hex is refused whether or not schema.graphql moved with it, and the
// refusal carries the workflow annotation (hadron-cli#3371 items 2 and 3).
func TestSchemaSourceMoveGuardValidatesASourceOnlyChange3371(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	build := func(t *testing.T, line string) string {
		t.Helper()
		dir := t.TempDir()
		gitIn(t, dir, "init", "-q", "-b", "main")
		writeSnap(t, dir, "type A", strings.Repeat("1", 40), "")
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "-q", "-m", "base")
		gitIn(t, dir, "switch", "-q", "-c", "pr")
		src := "# provenance\n" + line + "tsx=4.23.15\ngraphql=16.15.0\n"
		if err := os.WriteFile(filepath.Join(dir, "schema/SOURCE"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "-q", "-m", "pr")
		return dir
	}
	out, code := runGuard(t, build(t, "server_sha=TODO\n"), "main", "pr")
	if code != 2 || !strings.Contains(out, "40 lowercase hex") {
		t.Fatalf("SOURCE-only TODO: exit %d, want 2 naming the 40 lowercase hex rule:\n%s", code, out)
	}
	if !strings.Contains(out, "::error file=schema/SOURCE::") {
		t.Errorf("the refusal lacks the ::error file=schema/SOURCE:: annotation:\n%s", out)
	}
	if out, code := runGuard(t, build(t, "server_sha="+strings.Repeat("a", 40)+"\n"), "main", "pr"); code != 0 {
		t.Fatalf("SOURCE-only valid sha: exit %d, want 0:\n%s", code, out)
	}
	// The documented tool-bump route: SOURCE changes, server_sha stays, the schema is
	// untouched. Nothing moved that needs a new pin, so it passes.
	if out, code := runGuard(t, build(t, "server_sha="+strings.Repeat("1", 40)+"\n# tool bump\n"), "main", "pr"); code != 0 {
		t.Fatalf("SOURCE-only change at the same server_sha: exit %d, want 0:\n%s", code, out)
	}
}

// A PR that repairs a SOURCE that was broken on main (no server_sha= line at the
// merge base) and leaves the schema alone must pass: the base value is only needed
// when the schema changed (hadron-cli#3379 blind finding).
func TestSchemaSourceMoveGuardRepairsABrokenBaseSource3371(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	writeSnap(t, dir, "type A", strings.Repeat("1", 40), "")
	if err := os.WriteFile(filepath.Join(dir, "schema/SOURCE"), []byte("tsx=4.23.15\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "base with a broken SOURCE")
	gitIn(t, dir, "switch", "-q", "-c", "pr")
	writeSnap(t, dir, "type A", strings.Repeat("a", 40), "")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "repair")
	if out, code := runGuard(t, dir, "main", "pr"); code != 0 {
		t.Fatalf("repairing a broken base SOURCE: exit %d, want 0:\n%s", code, out)
	}
	// With the schema changed too, the base value is needed and its absence is refused.
	writeSnap(t, dir, "type B", strings.Repeat("b", 40), "")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "schema too")
	if out, code := runGuard(t, dir, "main", "pr"); code != 2 {
		t.Fatalf("schema changed against a broken base SOURCE: exit %d, want 2:\n%s", code, out)
	}
}

// The rejected server_sha is file content a PR (a fork's too) controls, so it must
// not reach a workflow command unescaped: % becomes %25 in the annotation.
func TestSchemaSourceMoveGuardEscapesTheAnnotationValue3371(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	out, code := runGuard(t, prRepo(t, "server_sha=a%0A::error::x\n"), "main", "pr")
	if code != 2 {
		t.Fatalf("exit %d, want 2:\n%s", code, out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "::error file=schema/SOURCE::") && strings.Contains(line, "%0A") && !strings.Contains(line, "%250A") {
			t.Fatalf("the annotation carries a raw %%0A from the file:\n%s", line)
		}
	}
	if !strings.Contains(out, "%250A") {
		t.Fatalf("the annotation does not show the escaped value:\n%s", out)
	}
}
