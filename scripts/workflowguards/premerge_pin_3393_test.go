package workflowguards

// hadron-cli#3393 item 1: schema/SOURCE may name an unmerged server PR head under a
// "# PRE-MERGE PIN" block, and its exit (re-export at the server main sha, delete the block,
// before the ready call) was manual. scripts/check-premerge-pin.sh refuses a SOURCE that still
// carries the block; CI runs it on a pull request that is not a draft, and the Release workflow
// runs it before goreleaser.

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

// tree3393 is a repository tracking schema/SOURCE with the given body ("" tracks none).
func tree3393(t *testing.T, source string) string {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	if source != "" {
		p := filepath.Join(dir, "schema", "SOURCE")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func check3393(t *testing.T, dir string, env ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("bash", repoFile(t, "scripts/check-premerge-pin.sh"))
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

const pinBlock3393 = "# PRE-MERGE PIN (hadron-cli#3388, the CLI half of hadron-server#5280): server_sha is the head\n" +
	"# of that unmerged PR.\n"

func TestPreMergePinGateRefusesAnActiveBlock3393(t *testing.T) {
	for name, body := range map[string]string{
		"block header":          "# provenance\n" + pinBlock3393 + "server_sha=" + strings.Repeat("a", 40) + "\n",
		"no space after hash":   "#PRE-MERGE PIN (x)\nserver_sha=" + strings.Repeat("a", 40) + "\n",
		"several spaces":        "#   PRE-MERGE PIN (x)\nserver_sha=" + strings.Repeat("a", 40) + "\n",
		"CRLF line":             "# PRE-MERGE PIN (x)\r\nserver_sha=" + strings.Repeat("a", 40) + "\r\n",
		"block at the file end": "server_sha=" + strings.Repeat("a", 40) + "\n# PRE-MERGE PIN (x)",
	} {
		t.Run(name, func(t *testing.T) {
			dir := tree3393(t, body)
			out, code := check3393(t, dir)
			if code != 1 {
				t.Fatalf("exit %d, want 1:\n%s", code, out)
			}
			if !strings.Contains(out, "schema/SOURCE:") || !strings.Contains(out, "PRE-MERGE PIN") {
				t.Errorf("the finding must name the file and the line:\n%s", out)
			}
		})
	}
}

func TestPreMergePinGatePassesASourceWithoutABlock3393(t *testing.T) {
	for name, body := range map[string]string{
		"plain":                    "# provenance\nserver_sha=" + strings.Repeat("a", 40) + "\n",
		"prose mentions the words": "# which is on hadron-server main (except while a PRE-MERGE PIN block below names an\nserver_sha=" + strings.Repeat("a", 40) + "\n",
		"lower case":               "# pre-merge pin retired\nserver_sha=" + strings.Repeat("a", 40) + "\n",
		"not a comment":            "PRE-MERGE PIN\nserver_sha=" + strings.Repeat("a", 40) + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := tree3393(t, body)
			if out, code := check3393(t, dir); code != 0 {
				t.Fatalf("exit %d, want 0:\n%s", code, out)
			}
		})
	}
}

func TestPreMergePinGateRunsFromASubdirectory3393(t *testing.T) {
	dir := tree3393(t, pinBlock3393+"server_sha="+strings.Repeat("a", 40)+"\n")
	sub := filepath.Join(dir, "schema")
	if out, code := check3393(t, sub); code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
}

// A gate that could not look must not pass.
func TestPreMergePinGateFailsWhenItCannotJudge3393(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	outside := t.TempDir()
	out, code := check3393(t, outside, "GIT_CEILING_DIRECTORIES="+filepath.Dir(outside))
	if code != 2 || !strings.Contains(out, "check-premerge-pin") {
		t.Fatalf("outside a repository: exit %d, want 2 saying why:\n%s", code, out)
	}
	dir := tree3393(t, "")
	out, code = check3393(t, dir)
	if code != 2 || !strings.Contains(out, "schema/SOURCE is missing") {
		t.Fatalf("no schema/SOURCE: exit %d, want 2 saying why:\n%s", code, out)
	}
}

// There is deliberately no test that runs the gate on this repository's own schema/SOURCE: that
// file may legitimately carry a PRE-MERGE PIN block while a PR is a draft, and `go test` has no
// draft exemption, so such a test would turn the draft red. The enforcement is the CI step (a pull
// request that is not a draft) and the Release step, both pinned below.

type workflow3393 struct {
	On struct {
		PullRequest struct {
			Types []string `yaml:"types"`
		} `yaml:"pull_request"`
	} `yaml:"on"`
	Jobs map[string]struct {
		If              string `yaml:"if"`
		ContinueOnError any    `yaml:"continue-on-error"`
		Steps           []struct {
			If              string `yaml:"if"`
			Run             string `yaml:"run"`
			Uses            string `yaml:"uses"`
			ContinueOnError any    `yaml:"continue-on-error"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

func readWorkflow3393(t *testing.T, rel string) workflow3393 {
	t.Helper()
	raw, err := os.ReadFile(repoFile(t, rel))
	if err != nil {
		t.Fatal(err)
	}
	var wf workflow3393
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	return wf
}

func TestMakeTargetRunsThePreMergePinGate3393(t *testing.T) {
	mk, err := os.ReadFile(repoFile(t, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^premerge-pin-check:\n\t@?bash scripts/check-premerge-pin\.sh\n`).Match(mk) {
		t.Error("make premerge-pin-check must run scripts/check-premerge-pin.sh and nothing that could swallow its exit")
	}
	if !regexp.MustCompile(`(?m)^\.PHONY:.*\bpremerge-pin-check\b`).Match(mk) {
		t.Error("premerge-pin-check must be listed in .PHONY")
	}
}

// pinIf3393 is the whole condition of the CI step: a pull request that is not a draft.
const pinIf3393 = "github.event_name == 'pull_request' && github.event.pull_request.draft == false"

// pinIfOK3393 reports whether a step condition is exactly pinIf3393, whitespace aside.
func pinIfOK3393(cond string) bool {
	norm := strings.Join(strings.Fields(cond), " ")
	return strings.Contains(norm, "github.event_name == 'pull_request'") && strings.Contains(norm, "github.event.pull_request.draft == false")
}

// cli#3571 item 2 (blind #3570 F6): a condition that merely contains both clauses can still run
// the gate on a draft or always, so the comparison is equality, not containment.
func TestPreMergePinIfComparisonIsEquality3571(t *testing.T) {
	for name, cond := range map[string]string{
		"unmutated": pinIf3393,
		"rewrapped": "github.event_name == 'pull_request' &&\n  github.event.pull_request.draft == false",
	} {
		if !pinIfOK3393(cond) {
			t.Errorf("%s: %q must pass", name, cond)
		}
	}
	for name, cond := range map[string]string{
		"or true":        pinIf3393 + " || true",
		"or always":      pinIf3393 + " || always()",
		"dropped !draft": "github.event_name == 'pull_request'",
		"dropped event":  "github.event.pull_request.draft == false",
		"draft inverted": "github.event_name == 'pull_request' && github.event.pull_request.draft == true",
		"empty":          "",
		"or other event": "github.event_name == 'push' || " + pinIf3393,
	} {
		if pinIfOK3393(cond) {
			t.Errorf("%s: %q must fail the pin", name, cond)
		}
	}
}

// CI: one step in the build job, only for a pull request that is not a draft, and a PR that turns
// ready without a new push is judged too (ready_for_review is not a default pull_request type).
func TestCIRunsThePreMergePinGateOnNonDraftPullRequests3393(t *testing.T) {
	wf := readWorkflow3393(t, ".github/workflows/ci.yml")
	types := strings.Join(wf.On.PullRequest.Types, ",")
	for _, want := range []string{"opened", "synchronize", "reopened", "ready_for_review"} {
		if !strings.Contains(","+types+",", ","+want+",") {
			t.Errorf("on.pull_request.types = [%s] lacks %q: a draft marked ready would not be judged", types, want)
		}
	}
	job := wf.Jobs["build"]
	found := 0
	for _, st := range job.Steps {
		if !strings.Contains(st.Run, "premerge-pin-check") {
			continue
		}
		found++
		if strings.TrimSpace(st.Run) != "make premerge-pin-check" {
			t.Errorf("the step runs %q, want exactly the make target", st.Run)
		}
		if !pinIfOK3393(st.If) {
			t.Errorf("the step runs only if %q, want exactly %q", st.If, pinIf3393)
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
}

// Release: the gate runs before goreleaser publishes, unconditionally, and cannot be swallowed.
func TestReleaseRunsThePreMergePinGateBeforeGoreleaser3393(t *testing.T) {
	wf := readWorkflow3393(t, ".github/workflows/release.yml")
	job := wf.Jobs["release"]
	gate, publish := -1, -1
	for i, st := range job.Steps {
		if strings.Contains(st.Run, "premerge-pin-check") {
			if gate != -1 {
				t.Fatal("the release job runs the gate more than once")
			}
			gate = i
			if strings.TrimSpace(st.Run) != "make premerge-pin-check" {
				t.Errorf("the step runs %q, want exactly the make target", st.Run)
			}
			if st.If != "" || (st.ContinueOnError != nil && st.ContinueOnError != false) {
				t.Errorf("the gate step is conditional or continue-on-error: if=%q coe=%v", st.If, st.ContinueOnError)
			}
		}
		if strings.HasPrefix(st.Uses, "goreleaser/goreleaser-action@") {
			publish = i
		}
	}
	if gate == -1 || publish == -1 || gate > publish {
		t.Fatalf("the gate step (%d) must run before the goreleaser step (%d)", gate, publish)
	}
	if job.If != "" || (job.ContinueOnError != nil && job.ContinueOnError != false) {
		t.Errorf("the release job is conditional or continue-on-error: if=%q coe=%v", job.If, job.ContinueOnError)
	}
}
