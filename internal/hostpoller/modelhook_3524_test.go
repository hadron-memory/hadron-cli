package hostpoller

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// cli#3524: the poller writes the model-report Stop hook into the worktree's
// per-tool config, merged and never overwritten, and its first prompt passes
// the bind's --model only for a full model id.

// hookStart runs one worker.start whose worktree directory exists (the fake
// host only pretends), after seed has prepared it.
func hookStart(t *testing.T, prof LauncherProfile, acct AccountProfile, args map[string]any, seed func(worktree string)) (report, *recordedOrca, string) {
	t.Helper()
	p, srv, _ := testPoller(t)
	orcaWorker(p, filepath.Join(t.TempDir(), "disk"), prof, acct)
	rec := &recordedOrca{}
	p.EnableOrcaLaunch(rec.launch, ConfigProfiles{Cfg: p.startCfg})
	dir := p.startCfg.WorktreePath("repo/iris")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if seed != nil {
		seed(dir)
	}
	srv.notDone["s1"] = 2
	op := startOp()
	for k, v := range args {
		op.Args[k] = v
	}
	srv.batches = [][]Operation{{op}}
	step(t, p)
	return only(t, srv), rec, dir
}

// stopCommands are the commands of the file's Stop hooks.
func stopCommands(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("hook config not written: %v", err)
	}
	var cfg struct {
		Hooks struct {
			Stop []struct {
				Hooks []struct {
					Type    string `json:"type"`
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"Stop"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatalf("hook config is not JSON: %v\n%s", err, b)
	}
	var out []string
	for _, g := range cfg.Hooks.Stop {
		for _, h := range g.Hooks {
			if h.Type != "command" {
				t.Fatalf("hook type %q", h.Type)
			}
			out = append(out, h.Command)
		}
	}
	return out
}

const wantHookCommand = "hadron team session sync-model --hook"

func claudeHookFile(dir string) string { return filepath.Join(dir, ".claude", "settings.local.json") }

func TestStartWithAFullModelWritesTheHookAndBindsTheModel3524(t *testing.T) {
	r, rec, dir := hookStart(t, claudeProf, claudeAcct, map[string]any{"model": "claude-sonnet-5-5"}, nil)
	if r.outcome != Succeeded || len(rec.specs) != 1 {
		t.Fatalf("report %+v, launches %d", r, len(rec.specs))
	}
	if got := stopCommands(t, claudeHookFile(dir)); len(got) != 1 || got[0] != wantHookCommand {
		t.Fatalf("stop hooks = %q", got)
	}
	if !strings.Contains(rec.specs[0].Prompt, "--model claude-sonnet-5-5 ") {
		t.Fatalf("prompt = %q", rec.specs[0].Prompt)
	}
}

func TestStartWithAnAliasWritesTheHookAndBindsNoModel3524(t *testing.T) {
	for name, args := range map[string]map[string]any{
		"tier":          {"tier": "mid"},
		"alias model":   {"model": "sonnet"},
		"profile alias": {"effort": "HIGH"}, // claudeProf launches "opus"
	} {
		t.Run(name, func(t *testing.T) {
			r, rec, dir := hookStart(t, claudeProf, claudeAcct, args, nil)
			if r.outcome != Succeeded || len(rec.specs) != 1 {
				t.Fatalf("report %+v, launches %d", r, len(rec.specs))
			}
			if got := stopCommands(t, claudeHookFile(dir)); len(got) != 1 || got[0] != wantHookCommand {
				t.Fatalf("stop hooks = %q", got)
			}
			// The agent still launches the alias; only the bind says nothing.
			if argv := strings.Join(rec.specs[0].Argv, " "); !strings.Contains(argv, "--model ") {
				t.Fatalf("argv = %q", argv)
			}
			if strings.Contains(rec.specs[0].Prompt, "--model") || !strings.Contains(rec.specs[0].Prompt, "--family claude") {
				t.Fatalf("prompt = %q", rec.specs[0].Prompt)
			}
		})
	}
}

func TestStartMergesTheHookIntoExistingClaudeSettings3524(t *testing.T) {
	const existing = `{
  "env": {"KEEP": "me"},
  "big": 12345678901234567890,
  "hooks": {
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "guard"}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "other-stop"}]}]
  }
}`
	r, _, dir := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) {
		writeFile3524(t, claudeHookFile(dir), existing)
	})
	if r.outcome != Succeeded {
		t.Fatalf("%+v", r)
	}
	if got := stopCommands(t, claudeHookFile(dir)); strings.Join(got, "|") != "other-stop|"+wantHookCommand {
		t.Fatalf("stop hooks = %q", got)
	}
	b, _ := os.ReadFile(claudeHookFile(dir))
	for _, keep := range []string{`"KEEP": "me"`, "12345678901234567890", `"PreToolUse"`, `"matcher": "Bash"`, `"guard"`} {
		if !strings.Contains(string(b), keep) {
			t.Fatalf("existing setting %s did not survive:\n%s", keep, b)
		}
	}
}

func TestStartWritesTheHookOnceOnly3524(t *testing.T) {
	const existing = `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"hadron team session sync-model --hook"}]}]}}`
	_, _, dir := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) {
		writeFile3524(t, claudeHookFile(dir), existing)
	})
	if b, _ := os.ReadFile(claudeHookFile(dir)); string(b) != existing {
		t.Fatalf("a file that already has the hook was rewritten:\n%s", b)
	}
}

func TestStartNeverOverwritesSettingsItCannotMerge3524(t *testing.T) {
	for name, existing := range map[string]string{
		"not JSON":          `{"env": `,
		"not an object":     `["a"]`,
		"null":              `null`,
		"trailing content":  `{} {}`,
		"hooks not object":  `{"hooks": "x"}`,
		"Stop not an array": `{"hooks": {"Stop": {"a": 1}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			r, rec, dir := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) {
				writeFile3524(t, claudeHookFile(dir), existing)
			})
			if r.outcome != Succeeded || len(rec.specs) != 1 {
				t.Fatalf("a report hook must never block a start: %+v", r)
			}
			if b, _ := os.ReadFile(claudeHookFile(dir)); string(b) != existing {
				t.Fatalf("overwritten:\n%s", b)
			}
		})
	}
}

// The worktree is the agent's to write: a symlink must never send the
// poller's write somewhere else.
func TestStartNeverWritesTheHookThroughASymlink3524(t *testing.T) {
	for name, link := range map[string]func(dir, outside string) (string, string){
		"the directory": func(dir, outside string) (string, string) { return outside, filepath.Join(dir, ".claude") },
		"the file": func(dir, outside string) (string, string) {
			_ = os.MkdirAll(filepath.Join(dir, ".claude"), 0o700)
			return filepath.Join(outside, "settings.local.json"), claudeHookFile(dir)
		},
	} {
		t.Run(name, func(t *testing.T) {
			outside := t.TempDir()
			writeFile3524(t, filepath.Join(outside, "settings.local.json"), `{}`)
			r, _, _ := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) {
				from, to := link(dir, outside)
				if err := os.Symlink(from, to); err != nil {
					t.Skip(err)
				}
			})
			if r.outcome != Succeeded {
				t.Fatalf("%+v", r)
			}
			if b, _ := os.ReadFile(filepath.Join(outside, "settings.local.json")); string(b) != `{}` {
				t.Fatalf("written through a symlink: %s", b)
			}
		})
	}
}

func TestStartWritesTheCodexHookUnderTheAccountsHome3524(t *testing.T) {
	home := t.TempDir()
	writeFile3524(t, filepath.Join(home, "hooks.json"), `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"keep"}]}]}}`)
	prof := LauncherProfile{Family: "codex", Mode: ModeLong, Account: "a"}
	r, rec, dir := hookStart(t, prof, AccountProfile{Bin: "codex", CodexHome: home}, map[string]any{"family": "codex", "model": "gpt-6.1-sol"}, nil)
	if r.outcome != Succeeded || len(rec.specs) != 1 {
		t.Fatalf("%+v", r)
	}
	if got := stopCommands(t, filepath.Join(home, "hooks.json")); len(got) != 1 || got[0] != wantHookCommand {
		t.Fatalf("stop hooks = %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "hooks.json")); !strings.Contains(string(b), `"keep"`) {
		t.Fatalf("existing hook lost: %s", b)
	}
	if !strings.Contains(rec.specs[0].Prompt, "--model gpt-6.1-sol ") {
		t.Fatalf("prompt = %q", rec.specs[0].Prompt)
	}
	if _, err := os.Stat(claudeHookFile(dir)); !os.IsNotExist(err) {
		t.Fatalf("a Codex start wrote Claude settings: %v", err)
	}
}

func writeFile3524(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A tree the poller dirties would refuse its next reset and its removal.
func TestStartKeepsAGitWorktreeCleanWhenItWritesTheHook3524(t *testing.T) {
	r, _, dir := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) { gitInit3524(t, dir) })
	if r.outcome != Succeeded {
		t.Fatalf("%+v", r)
	}
	if got := stopCommands(t, claudeHookFile(dir)); len(got) != 1 {
		t.Fatalf("stop hooks = %q", got)
	}
	if status := git3524(t, dir, "status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Fatalf("the worktree is dirty: %q", status)
	}
}

func TestStartNeverEditsATrackedSettingsFile3524(t *testing.T) {
	r, rec, dir := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) {
		gitInit3524(t, dir)
		writeFile3524(t, claudeHookFile(dir), `{}`)
		git3524(t, dir, "add", "-f", ".claude/settings.local.json")
		git3524(t, dir, "commit", "-qm", "settings")
	})
	if r.outcome != Succeeded || len(rec.specs) != 1 {
		t.Fatalf("%+v", r)
	}
	if b, _ := os.ReadFile(claudeHookFile(dir)); string(b) != `{}` {
		t.Fatalf("a tracked file was edited: %s", b)
	}
}

// A repository that un-ignores the file outranks info/exclude: nothing is
// written rather than leave the tree dirty.
func TestStartWritesNothingWhenTheFileCannotBeIgnored3524(t *testing.T) {
	r, _, dir := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) {
		gitInit3524(t, dir)
		writeFile3524(t, filepath.Join(dir, ".gitignore"), "!.claude/settings.local.json\n")
		git3524(t, dir, "add", ".gitignore")
		git3524(t, dir, "commit", "-qm", "ignore")
	})
	if r.outcome != Succeeded {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(claudeHookFile(dir)); !os.IsNotExist(err) {
		t.Fatalf("written although Git would show it: %v", err)
	}
}

func TestMergeModelHookCreatesAndKeepsAnEmptyFile3524(t *testing.T) {
	for _, old := range []string{"", " \n", "{}"} {
		b, changed, err := mergeModelHook([]byte(old))
		if err != nil || !changed || !strings.Contains(string(b), wantHookCommand) {
			t.Fatalf("%q: %v %v %s", old, changed, err, b)
		}
	}
}

func TestRelaunchPathWritesTheHookToo3524(t *testing.T) {
	spec, err := orcaProfileLaunchSpec("iris", WorkerConfig{DiskTmp: t.TempDir()}, "/wt", "", "", claudeProf, claudeAcct, Bind{})
	if err != nil || spec.ModelHook != (modelHookTarget{root: "/wt", rel: claudeHookRel, worktree: true}) {
		t.Fatalf("%+v %v", spec.ModelHook, err)
	}
}

func gitInit3524(t *testing.T, dir string) {
	t.Helper()
	git3524(t, dir, "init", "-q")
	git3524(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
}

func git3524(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// The bind learns which tool's session id names its transcript; an inherited
// value never reaches a launch.
func TestStartMarksTheLaunchForTranscriptRecording3524(t *testing.T) {
	for tool, c := range map[string]struct {
		prof LauncherProfile
		acct AccountProfile
	}{
		"claude": {claudeProf, claudeAcct},
		"codex":  {LauncherProfile{Family: "codex", Mode: ModeLong, Account: "a"}, codexAcct},
	} {
		args := map[string]any{"family": tool}
		_, rec, _ := hookStart(t, c.prof, c.acct, args, nil)
		if len(rec.specs) != 1 || !slices.Contains(rec.specs[0].Env, "HADRON_RECORD_TRANSCRIPT="+tool) {
			t.Fatalf("%s: %+v", tool, rec.specs)
		}
	}
	env := agentEnv([]string{"HADRON_RECORD_TRANSCRIPT=claude", "KEEP=1"}, hostKey)
	if !reflect.DeepEqual(env, []string{"KEEP=1"}) {
		t.Fatalf("env = %q", env)
	}
}

// A link that stays inside the worktree is refused too: the poller edits plain
// files in plain directories only.
func TestStartNeverFollowsASymlinkInsideTheWorktree3524(t *testing.T) {
	for _, name := range []string{"the directory", "the file"} {
		t.Run(name, func(t *testing.T) {
			var link, target string
			r, _, _ := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) {
				target = filepath.Join(dir, "other", "settings.local.json")
				writeFile3524(t, target, `{}`)
				to := "other"
				link = filepath.Join(dir, ".claude")
				if name == "the file" {
					if err := os.Mkdir(link, 0o700); err != nil {
						t.Fatal(err)
					}
					link, to = claudeHookFile(dir), "../other/settings.local.json"
				}
				if err := os.Symlink(to, link); err != nil {
					t.Skip(err)
				}
			})
			if r.outcome != Succeeded {
				t.Fatalf("%+v", r)
			}
			if b, _ := os.ReadFile(target); string(b) != `{}` {
				t.Fatalf("written through a symlink: %s", b)
			}
			if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("the link was replaced: %v %v", fi, err)
			}
		})
	}
}

func TestStartLeavesAnOversizedSettingsFile3524(t *testing.T) {
	// Valid JSON even when cut at the limit, so only the limit refuses it.
	big := "{}" + strings.Repeat(" ", maxHookConfig)
	r, _, dir := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) { writeFile3524(t, claudeHookFile(dir), big) })
	if r.outcome != Succeeded {
		t.Fatalf("%+v", r)
	}
	if b, _ := os.ReadFile(claudeHookFile(dir)); string(b) != big {
		t.Fatalf("an oversized file was rewritten (%d bytes)", len(b))
	}
}

// Git is not run in a repository whose own config could execute something.
func TestStartWritesNothingInARepositoryWithUntrustedConfig3524(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	r, _, dir := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) {
		gitInit3524(t, dir)
		git3524(t, dir, "config", "core.fsmonitor", "touch "+marker+"; true")
	})
	if r.outcome != Succeeded {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(claudeHookFile(dir)); !os.IsNotExist(err) {
		t.Fatalf("written: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the repository's command ran: %v", err)
	}
}

func TestCodexHookWithNoKnownHomeSaysSo3524(t *testing.T) {
	prof := LauncherProfile{Family: "codex"}
	if got := modelHookFor(prof, AccountProfile{}, WorkerConfig{}, "/wt"); got.root != "" || got.skip == "" {
		t.Fatalf("%+v", got)
	}
	if got := modelHookFor(prof, AccountProfile{}, WorkerConfig{CodexHome: "/h"}, "/wt"); got != (modelHookTarget{root: "/h", rel: codexHookRel}) {
		t.Fatalf("%+v", got)
	}
}

// The install has its own deadline: when its Git runs outlast it the hook is
// skipped and the start goes on.
func TestStartGoesOnWhenTheHookInstallTimesOut3524(t *testing.T) {
	old := modelHookTimeout
	modelHookTimeout = 0
	t.Cleanup(func() { modelHookTimeout = old })
	r, rec, dir := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) { gitInit3524(t, dir) })
	if r.outcome != Succeeded || len(rec.specs) != 1 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(claudeHookFile(dir)); !os.IsNotExist(err) {
		t.Fatalf("written after the deadline: %v", err)
	}
}
