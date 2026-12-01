package hostpoller

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The model-report Stop hook (hadron-cli#3524): before it launches an agent,
// the poller adds `team session sync-model --hook` to the tool's own config,
// the worktree's .claude/settings.local.json for the Claude family and
// $CODEX_HOME/hooks.json for Codex. It only ever ADDS to that file: what it
// cannot read and merge it leaves exactly as it is. The hook is a report, never
// a control (cor:agt:060:04), so no failure here stops a launch; each is said
// in the poller's log.

const (
	modelHookCommand = "hadron team session sync-model --hook"
	claudeHookRel    = ".claude/settings.local.json"
	codexHookRel     = "hooks.json"
	// maxHookConfig bounds the existing file the poller reads.
	maxHookConfig = 1 << 20
)

// modelHookTarget is the file a launch adds the hook to: rel (slash-separated)
// under root. worktree marks a root that is a worktree, where the file must not
// dirty the tree. skip says why there is no file.
type modelHookTarget struct {
	root, rel string
	worktree  bool
	skip      string
}

// launchTool is the tool a launch runs, "claude" or "codex" ("" for neither),
// picked the way LaunchArgv picks its template.
func launchTool(prof LauncherProfile, acct AccountProfile) string {
	fam := CanonicalFamily(prof.Family)
	switch {
	case acct.Tool == "claude" || acct.Tool == "" && claudeFamily[fam]:
		return "claude"
	case acct.Tool == "codex" || acct.Tool == "" && fam == "codex":
		return "codex"
	}
	return ""
}

// modelHookFor picks the target from the launch's tool.
func modelHookFor(prof LauncherProfile, acct AccountProfile, w WorkerConfig, dir string) modelHookTarget {
	switch launchTool(prof, acct) {
	case "claude":
		return modelHookTarget{root: dir, rel: claudeHookRel, worktree: true}
	case "codex":
		home := firstNonEmpty(acct.CodexHome, w.CodexHome)
		if home == "" {
			return modelHookTarget{skip: "the account and the worker name no codex_home, so the Codex hooks.json the launched agent reads is unknown"}
		}
		return modelHookTarget{root: home, rel: codexHookRel}
	}
	return modelHookTarget{skip: fmt.Sprintf("no model-report hook is known for family %q", prof.Family)}
}

// modelHookMu serializes this poller's own read-and-replace: one Codex home is
// shared by every worker on its account.
var modelHookMu sync.Mutex

// modelHookTimeout bounds the install's Git runs, so a stalled one costs the
// hook and not the launch. A variable so a test need not wait it out.
var modelHookTimeout = 30 * time.Second

// beforeHookReplace runs just before a rewritten file replaces the old one. A
// variable so a test can edit the old one at that point.
var beforeHookReplace = func(rel string) {}

// writeModelHook installs the hook and logs what happened.
func (p *Poller) writeModelHook(ctx context.Context, opID, opType string, t modelHookTarget) {
	if t.skip != "" {
		p.log("model-hook-skipped", opID, opType, "", t.skip)
		return
	}
	if t.root == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, modelHookTimeout)
	defer cancel()
	wrote, err := installModelHook(ctx, t)
	name := filepath.Join(t.root, filepath.FromSlash(t.rel))
	switch {
	case err != nil:
		p.log("model-hook-skipped", opID, opType, "", fmt.Sprintf("model-report hook not installed in %s: %s", name, err))
	case wrote:
		p.log("model-hook", opID, opType, "", "added the model-report Stop hook to "+name)
	}
}

// installModelHook merges the hook into t's file. wrote is false when the file
// already has it. Every access goes through an os.Root, and a symlink at the
// file or its directory is refused: the worktree is the agent's to write, and
// the poller must never be led to write elsewhere.
func installModelHook(ctx context.Context, t modelHookTarget) (wrote bool, err error) {
	modelHookMu.Lock()
	defer modelHookMu.Unlock()
	root, err := os.OpenRoot(t.root)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	parent := path.Dir(t.rel)
	if parent != "." {
		switch fi, err := root.Lstat(parent); {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return false, err
		case !fi.IsDir():
			return false, fmt.Errorf("%s is not a plain directory", parent)
		}
	}
	old, mode, exists, err := readHookConfig(root, t.rel)
	if err != nil {
		return false, err
	}
	merged, changed, err := mergeModelHook(old)
	if err != nil || !changed {
		return false, err
	}
	if t.worktree {
		if err := keepTreeClean(ctx, t.root, t.rel, exists); err != nil {
			return false, err
		}
	}
	if parent != "." {
		if err := root.Mkdir(parent, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return false, err
		}
	}
	return true, replaceFile(root, t.rel, merged, mode)
}

// readHookConfig reads the existing file, if any, and its mode.
func readHookConfig(root *os.Root, rel string) (b []byte, mode fs.FileMode, exists bool, err error) {
	fi, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o600, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, false, fmt.Errorf("%s is not a regular file", rel)
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, 0, false, err
	}
	defer func() { _ = f.Close() }()
	b, err = io.ReadAll(io.LimitReader(f, maxHookConfig+1))
	if err != nil {
		return nil, 0, false, err
	}
	if len(b) > maxHookConfig {
		return nil, 0, false, fmt.Errorf("%s is over %d bytes", rel, maxHookConfig)
	}
	return b, fi.Mode().Perm(), true, nil
}

// mergeModelHook adds the Stop hook to a tool config, keeping every other
// setting. A config that is not the expected shape is an error, never replaced.
func mergeModelHook(old []byte) ([]byte, bool, error) {
	cfg := map[string]any{}
	if len(bytes.TrimSpace(old)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(old))
		dec.UseNumber() // numbers are written back as they were
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, false, fmt.Errorf("the existing file is not JSON: %w", err)
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return nil, false, errors.New("the existing file holds more than one JSON value")
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false, errors.New("the existing file is not a JSON object")
		}
		cfg = m
	}
	hooks := map[string]any{}
	if v, ok := cfg["hooks"]; ok {
		if hooks, ok = v.(map[string]any); !ok {
			return nil, false, errors.New(`the existing "hooks" is not an object`)
		}
	}
	var stop []any
	if v, ok := hooks["Stop"]; ok {
		if stop, ok = v.([]any); !ok {
			return nil, false, errors.New(`the existing "hooks.Stop" is not an array`)
		}
	}
	if hasModelHook(stop) {
		return nil, false, nil
	}
	hooks["Stop"] = append(stop, map[string]any{"hooks": []any{map[string]any{"type": "command", "command": modelHookCommand}}})
	cfg["hooks"] = hooks
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return nil, false, err
	}
	return out.Bytes(), true, nil
}

// hasModelHook reports whether a Stop group already runs the command.
func hasModelHook(stop []any) bool {
	for _, g := range stop {
		group, _ := g.(map[string]any)
		list, _ := group["hooks"].([]any)
		for _, h := range list {
			if hook, _ := h.(map[string]any); hook["command"] == modelHookCommand {
				return true
			}
		}
	}
	return false
}

// replaceFile writes a private temporary file beside rel and renames it over,
// so the tool never reads a half-written config.
func replaceFile(root *os.Root, rel string, b []byte, mode fs.FileMode) (err error) {
	var rb [8]byte
	if _, err := rand.Read(rb[:]); err != nil {
		return err
	}
	tmp := rel + "." + hex.EncodeToString(rb[:]) + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = root.Remove(tmp)
		}
	}()
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(mode)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	beforeHookReplace(rel)
	return root.Rename(tmp, rel)
}

// keepTreeClean keeps the poller's write from making a Git worktree dirty,
// which would refuse its next reset and its removal. A tracked file is never
// edited. A file the poller is about to create, and no ignore rule covers, is
// added to the repository's own info/exclude; one that already exists keeps
// whatever Git says about it. A directory that is not a worktree root needs
// nothing.
func keepTreeClean(ctx context.Context, dir, rel string, exists bool) error {
	if root, err := isWorktreeRoot(ctx, dir); err != nil || !root {
		return err
	}
	if why := untrustedRepoConfig(ctx, dir); why != "" {
		return errors.New(why)
	}
	tracked, errOut, err := runGitTree(ctx, dir, "ls-files", "--", rel)
	if err != nil {
		return fmt.Errorf("git ls-files: %s", firstNonEmpty(errOut, err.Error()))
	}
	if tracked != "" {
		return fmt.Errorf("%s is tracked by Git; editing it would leave the worktree dirty", rel)
	}
	if exists {
		return nil
	}
	_, errOut, err = runGitTree(ctx, dir, "check-ignore", "-q", "--", rel)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil // ignored already
	case !errors.As(err, &exit) || exit.ExitCode() != 1:
		return fmt.Errorf("git check-ignore: %s", firstNonEmpty(errOut, err.Error()))
	}
	exclude, errOut, err := runGitTree(ctx, dir, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return fmt.Errorf("git rev-parse --git-path info/exclude: %s", firstNonEmpty(errOut, err.Error()))
	}
	if !filepath.IsAbs(exclude) {
		exclude = filepath.Join(dir, exclude)
	}
	if err := appendExclude(exclude, "/"+rel); err != nil {
		return fmt.Errorf("excluding %s from Git: %w", rel, err)
	}
	// A negated rule elsewhere outranks info/exclude: write only what Git
	// will in fact ignore.
	if _, _, err := runGitTree(ctx, dir, "check-ignore", "-q", "--", rel); err != nil {
		return fmt.Errorf("%s would show as untracked despite %s", rel, strings.TrimSpace(exclude))
	}
	return nil
}

// appendExclude adds one pattern line to an info/exclude file, which must be a
// regular file or absent.
func appendExclude(file, line string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Dir(file))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	name := filepath.Base(file)
	old, mode, exists, err := readHookConfig(root, name)
	if err != nil {
		return err
	}
	if !exists {
		mode = 0o644
	}
	if len(old) > 0 && old[len(old)-1] != '\n' {
		old = append(old, '\n')
	}
	return replaceFile(root, name, append(old, line+"\n"...), mode)
}
