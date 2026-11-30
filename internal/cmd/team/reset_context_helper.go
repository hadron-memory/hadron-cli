package team

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/config"
)

// hadron-cli#3299: on the exit-now branch of `team session reset-context` (the checkpoint and the relaunch stamp
// are written, the agent's own pid could not be pinned) the command finishes the reset through a HOST-CONFIGURED
// exit helper, so one command works on every host.
//
// The helper is named in user-level host configuration: a file `session-exit-helper` in the Hadron config
// directory holding ONE absolute path. A file, not an environment variable, so an agent that is already running
// gets it without a wrapper restart; never read from a repository, a binding or the server. The helper is run
// without a shell as `<helper> --checkpoint <node URN> --prompt-file <path>` (the prompt file since hadron-cli#3341:
// the rendered recovery prompt, so a host stages the CLI's text), with a bounded timeout, its output discarded (so --json
// stdout stays one receipt and nothing the helper prints reaches the receipt or a reason).
//
// The helper ends the AGENT only, never the session (cor:agt:050:27: a reset is a shed, the binding and session
// stay and the host relaunches the agent). Its contract: it returns promptly, and ends the agent only after this
// command has returned and the agent is idle.

const (
	// exitHelperFile is the config file naming the helper.
	exitHelperFile = "session-exit-helper"
	// agentHelperPending: the helper is validated and is run after this receipt. NOT success: the agent is ended
	// later, by the helper, and the outcome is not in this receipt.
	agentHelperPending = "helper-pending"

	exitHelperReadLimit = 4096
)

// exitHelperWalkEnd ends the helper's ancestor walk at a directory a test built itself ("" in production: the walk goes
// to the filesystem root). Without it, a helper under the host's TMPDIR would be judged by the host's own ancestors,
// which can be group-writable on a developer or CI host (cli#3316). Set only by SetExitHelperWalkEndForTest, which
// refuses to run outside a test binary.
var exitHelperWalkEnd string

// SetExitHelperWalkEndForTest ends the ancestor walk at dir (a resolved path the test owns) and returns a restore func.
//
// #3348 item 3: an export_test.go home would keep it out of production builds entirely, but it is impossible here -
// the end-to-end test in internal/cmd (package cmd) sets it cross-package, and export_test.go is invisible across
// packages - so the export stays and the setter instead panics outside a test binary (testing.Testing): production
// code can no longer bound the walk. The panic branch has no pin: testing.Testing is true everywhere a test can run.
func SetExitHelperWalkEndForTest(dir string) func() {
	if !testing.Testing() {
		panic("SetExitHelperWalkEndForTest called outside a test binary")
	}
	old := exitHelperWalkEnd
	exitHelperWalkEnd = dir
	return func() { exitHelperWalkEnd = old }
}

// exitHelperTimeout bounds one helper run. It is a variable so a test can shorten it.
var exitHelperTimeout = 10 * time.Second

// helperPendingReason is the receipt's reason on helper-pending. It must not say or imply that the session or the
// binding ends (cor:agt:050:27).
const helperPendingReason = "your exit helper is asked to end this agent once it is idle: end your turn now and run nothing more; the session and binding stay and the host relaunches the agent"

// exitHelperRefusal is the receipt's reason when a configured helper is refused. why is one of a fixed set of
// phrases, never a path or the helper's output.
func exitHelperRefusal(why string) string {
	return "the exit helper named in " + exitHelperFile + " was not run: " + why + "; exit your agent yourself"
}

// lookupExitHelper finds the configured helper. configured is false when there is none (the behaviour as before
// #3299); refusal is non-empty when one is named and refused (fixed phrases only).
func lookupExitHelper() (path string, validated os.FileInfo, refusal string, configured bool) {
	if runtime.GOOS == "windows" {
		return "", nil, "", false
	}
	dir, err := config.Dir()
	if err != nil {
		return "", nil, "the configuration directory cannot be found", true
	}
	cfg := filepath.Join(dir, exitHelperFile)
	fi, err := os.Lstat(cfg)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, "", false
	}
	if err != nil {
		return "", nil, "the configuration file cannot be read", true
	}
	if why := unsafeFile(fi); why != "" {
		return "", nil, "the configuration file " + why, true
	}
	named, why := readOnePath(cfg)
	if why != "" {
		return "", nil, why, true
	}
	if !filepath.IsAbs(named) {
		return "", nil, "the helper path is not absolute", true
	}
	hfi, err := os.Lstat(named)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, "the helper is missing", true
	}
	if err != nil {
		return "", nil, "the helper cannot be read", true
	}
	if why := unsafeFile(hfi); why != "" {
		return "", nil, "the helper " + why, true
	}
	if hfi.Mode().Perm()&0o100 == 0 {
		return "", nil, "the helper is not executable by you", true
	}
	// The file may be safe while its directory is not: another user who can write a directory on the path can
	// swap the helper (or a link in the path) between this check and the run (BLIND P2 on #3309).
	if why := unsafeAncestors(named); why != "" {
		return "", nil, "the helper " + why, true
	}
	return named, hfi, "", true
}

// readOnePath reads the config file (without following a symlink, so the checks above hold for what is read) and
// returns the one path it holds.
func readOnePath(cfg string) (string, string) {
	f, err := openNoFollow(cfg)
	if err != nil {
		return "", "the configuration file cannot be read"
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, exitHelperReadLimit+1))
	if err != nil {
		return "", "the configuration file cannot be read"
	}
	if len(raw) > exitHelperReadLimit {
		return "", "the configuration file is too large"
	}
	var paths []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			paths = append(paths, l)
		}
	}
	if len(paths) != 1 || strings.ContainsRune(paths[0], 0) {
		return "", "the configuration file must name exactly one path"
	}
	return paths[0], ""
}

// runExitHelper runs the helper without a shell, bounded, with no standard streams (so nothing it prints reaches
// this command's receipt) and without the API token in its environment.
func runExitHelper(path, checkpoint, promptFile string) error {
	ctx, cancel := context.WithTimeout(context.Background(), exitHelperTimeout)
	defer cancel()
	args := []string{"--checkpoint", checkpoint}
	if promptFile != "" {
		args = append(args, "--prompt-file", promptFile)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = envWithout(os.Environ(), "HADRON_TOKEN")
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("timed out")
		}
		return fmt.Errorf("failed")
	}
	return nil
}

func envWithout(env []string, name string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		if !strings.HasPrefix(e, name+"=") {
			out = append(out, e)
		}
	}
	return out
}

// exitHelper is a validated helper as the "agent" finishResetContext ends: signal runs it, after the receipt.
type exitHelper struct {
	path, checkpoint string
	// promptFile is the rendered recovery prompt's file (hadron-cli#3341), or "" when it could not be written.
	promptFile string
	validated  os.FileInfo
}

// The pre-run re-check's sentinels (#3348 item 2): signal refused every changed helper with one fixed phrase, so
// nothing could say WHICH check refused. Each sentinel names its check; where one wraps a phrase, the phrase is one
// of the fixed refusal phrases, never a path. Nothing a person sees changes: finishResetContext prints its own line
// and discards this error.
var (
	errExitHelperReread   = errors.New("the exit helper cannot be read again")
	errExitHelperUnsafe   = errors.New("the exit helper file changed")
	errExitHelperSwapped  = errors.New("the exit helper was swapped after it was checked")
	errExitHelperAncestry = errors.New("a directory on the way to the exit helper changed")
)

func (h exitHelper) signal() error {
	// Re-judged right before the run, so a swap after the receipt (which can be slow to write) is refused.
	fi, err := os.Lstat(h.path)
	if err != nil {
		return errExitHelperReread
	}
	if why := unsafeFile(fi); why != "" {
		return fmt.Errorf("%w (%s)", errExitHelperUnsafe, why)
	}
	if !os.SameFile(fi, h.validated) {
		return errExitHelperSwapped
	}
	if why := unsafeAncestors(h.path); why != "" {
		return fmt.Errorf("%w (%s)", errExitHelperAncestry, why)
	}
	return runExitHelper(h.path, h.checkpoint, h.promptFile)
}
func (h exitHelper) close() {}

func (exitHelper) receiptFailed() string {
	return "hadron: team session reset-context: the receipt could not be written, so the exit helper was not run: exit your agent yourself; the host relaunches the worker."
}

func (exitHelper) signalFailed() string {
	return "hadron: team session reset-context: the exit helper failed or timed out after the receipt: exit your agent yourself; the host relaunches the worker."
}
