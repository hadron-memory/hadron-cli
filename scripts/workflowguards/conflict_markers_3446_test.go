package workflowguards

// hadron-cli#3446: a committed conflict marker passed build, test, lint and the
// help-inventory check, and rendered in a command's --help (cli#3257). The gate is
// scripts/check-conflict-markers.sh over every tracked file, wired into CI.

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

// The marker lines are composed, never written out: this file is tracked, and the
// gate reads it too.
var (
	ours3446   = strings.Repeat("<", 7)
	base3446   = strings.Repeat("|", 7)
	split3446  = strings.Repeat("=", 7)
	theirs3446 = strings.Repeat(">", 7)
)

// tree3446 is a repository tracking one clean file.
func tree3446(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	track3446(t, dir, "README.md", "clean\n")
	return dir
}

// track3446 writes a file and stages it, which is what makes it tracked.
func track3446(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-f", "--", rel)
}

// check3446 runs the gate in dir.
func check3446(t *testing.T, dir string, env ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("bash", repoFile(t, "scripts/check-conflict-markers.sh"))
	cmd.Dir = dir
	cmd.Env = append(isolatedGitEnv(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("running the gate: %v", err)
		}
		return string(out), ee.ExitCode()
	}
	return string(out), 0
}

func TestConflictMarkerGateRefusesEachMarkerLine3446(t *testing.T) {
	for name, line := range map[string]string{
		"ours":                ours3446 + " HEAD",
		"diff3 base":          base3446 + " merged common ancestors",
		"separator":           split3446,
		"theirs":              theirs3446 + " origin/main",
		"separator with CRLF": split3446 + "\r",
		"theirs with CRLF":    theirs3446 + " origin/main\r",
	} {
		t.Run(name, func(t *testing.T) {
			dir := tree3446(t)
			track3446(t, dir, "docs/with space é.md", "one\n"+line+"\nthree\n")
			out, code := check3446(t, dir)
			if code != 1 {
				t.Fatalf("exit %d, want 1:\n%s", code, out)
			}
			// The reader needs the file and the line.
			if !strings.Contains(out, "docs/with space é.md:2:") {
				t.Errorf("the finding must name the file and line:\n%s", out)
			}
		})
	}
}

func TestConflictMarkerGatePassesCleanAndLookalikeLines3446(t *testing.T) {
	dir := tree3446(t)
	track3446(t, dir, "notes.md", strings.Join([]string{
		"Title",
		strings.Repeat("=", 6),
		"Longer title",
		strings.Repeat("=", 8),
		split3446 + " trailing text",
		"  " + ours3446 + " indented",
		"x " + theirs3446 + " mid-line",
		`"` + theirs3446 + ` quoted"`,
		ours3446 + "<",
		ours3446 + "no-space",
		strings.Repeat("|", 6) + " short",
		"| a | table |",
		"",
	}, "\n"))
	if out, code := check3446(t, dir); code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, out)
	}
}

func TestConflictMarkerGateJudgesTrackedFilesOnly3446(t *testing.T) {
	dir := tree3446(t)
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte(theirs3446+" x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A binary file's bytes are not lines anyone merged by hand.
	track3446(t, dir, "blob.bin", "\x00\x01\n"+split3446+"\n")
	if out, code := check3446(t, dir); code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, out)
	}
}

// The gate covers the whole repository from any directory in it.
func TestConflictMarkerGateRunsFromASubdirectory3446(t *testing.T) {
	dir := tree3446(t)
	track3446(t, dir, "top.txt", theirs3446+" origin/main\n")
	track3446(t, dir, "sub/clean.txt", "clean\n")
	out, code := check3446(t, filepath.Join(dir, "sub"))
	if code != 1 || !strings.Contains(out, "top.txt:1:") {
		t.Fatalf("exit %d, want 1 naming top.txt:\n%s", code, out)
	}
}

// A gate that could not look must not pass.
func TestConflictMarkerGateFailsWhenItCannotJudge3446(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	dir := t.TempDir()
	out, code := check3446(t, dir, "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	if code != 2 || !strings.Contains(out, "check-conflict-markers") {
		t.Fatalf("outside a repository: exit %d, want 2 saying why:\n%s", code, out)
	}
}

// A search that failed is not a search that found nothing.
func TestConflictMarkerGateFailsWhenGitGrepFails3446(t *testing.T) {
	dir := tree3446(t)
	if err := os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("not an index"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := check3446(t, dir)
	if code != 2 || !strings.Contains(out, "git grep failed") {
		t.Fatalf("a broken index: exit %d, want 2 saying git grep failed:\n%s", code, out)
	}
}

// main is born green, and stays judged by `go test` as well as by the CI step.
func TestConflictMarkerGateRepositoryIsClean3446(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	root := repoFile(t, ".")
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		t.Skip("not a git checkout")
	}
	if out, code := check3446(t, root); code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, out)
	}
}

// The wiring: one CI build step runs the make target on every event and cannot
// swallow its verdict, and the target runs the script.
func TestCIRunsTheConflictMarkerGate3446(t *testing.T) {
	raw, err := os.ReadFile(repoFile(t, ".github/workflows/ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			If    string `yaml:"if"`
			Steps []struct {
				If              string `yaml:"if"`
				Run             string `yaml:"run"`
				ContinueOnError any    `yaml:"continue-on-error"`
			} `yaml:"steps"`
			ContinueOnError any `yaml:"continue-on-error"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	job := wf.Jobs["build"]
	found := 0
	for _, st := range job.Steps {
		if !strings.Contains(st.Run, "conflict-markers-check") {
			continue
		}
		found++
		if strings.TrimSpace(st.Run) != "make conflict-markers-check" {
			t.Errorf("the step runs %q, want exactly the make target", st.Run)
		}
		if st.If != "" {
			t.Errorf("the step runs only if %q: pushes to main must be judged too", st.If)
		}
		if st.ContinueOnError != nil && st.ContinueOnError != false {
			t.Errorf("the step has continue-on-error %v", st.ContinueOnError)
		}
	}
	if found != 1 {
		t.Fatalf("the build job has %d steps running the gate, want exactly 1", found)
	}
	if job.If != "" || (job.ContinueOnError != nil && job.ContinueOnError != false) {
		t.Errorf("the build job is conditional or continue-on-error: if=%q coe=%v", job.If, job.ContinueOnError)
	}
	mk, err := os.ReadFile(repoFile(t, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^conflict-markers-check:\n\t@?bash scripts/check-conflict-markers\.sh\n`).Match(mk) {
		t.Error("make conflict-markers-check must run scripts/check-conflict-markers.sh and nothing that could swallow its exit")
	}
}
