package team

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/config"
	"github.com/hadron-memory/hadron-cli/internal/delivery"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// binding is the per-worktree worker↔session binding that `session start`
// writes and `whoami` reads back after a context compaction. It lives under
// the worktree's RESOLVED git dir — `git rev-parse --git-dir`, never a
// literal .git/ path: a linked worktree's .git is a file pointing at
// <main>/.git/worktrees/<name>, and the binding must be per-worktree.
type binding struct {
	SessionID string `json:"sessionId"`
	// WorkerID is the bound Worker's id (#428). A
	// binding written by a pre-Worker CLI carries agentId/personaName instead
	// and unmarshals with WorkerID empty: a DEGRADED read, not an error —
	// `session end` still works (SessionID is all it needs, and it is the
	// recovery path), while commands that need the worker (--mentions-me)
	// say to start a new session.
	WorkerID   string `json:"workerId"`
	WorkerName string `json:"workerName"`
	WorkerRole string `json:"workerRole"`
	// AppID is the bound worker's App (#399) — the worklog home. It is what
	// lets `session log` and the provenance query run with no -m at all: the
	// worklog surface is App-addressed, and the team memory was only ever an
	// indirection back to this value. Absent on bindings written before #399
	// (those fall back to TeamMemory, then to the degraded diagnostics).
	AppID string `json:"appId,omitempty"`
	// AgentID is the role-agent behind the casting — informational (the
	// server stamps Session.agentId itself from the worker).
	AgentID   string `json:"agentId"`
	Server    string `json:"server"`
	StartedAt string `json:"startedAt"`
	// AppBound records whether startSession was given an appRef — from -m, or
	// from an ambient --app context. It decides which remedy a worklog
	// diagnostic can honestly offer: `session log -m <mem>` can only work on a
	// session that IS App-bound (recordTeamWork refuses others with
	// SESSION_NOT_IN_APP, and no mutation can bind a session after the fact).
	// Absent on bindings written by older CLIs, where false means "unknown" —
	// so the diagnostics phrase the unbound branch as a possibility, not a
	// certainty.
	AppBound bool `json:"appBound,omitempty"`
	// TeamMemory is the team App memory holding the worklog collection
	// (`session start -m`); log/list read it back so worklog writes and the
	// provenance query need no per-call flag.
	TeamMemory string `json:"teamMemory"`
	// Tool, Repo, and Model mirror the startSession provenance inputs: Tool
	// flows into every worklog row (a flat queried field, D13/D14), Repo
	// qualifies bare `--pr 371`-style refs, and Model becomes the chat
	// identity of worker-posted messages. Tool has a second writer since
	// cli#2940: `session log --tool` FILLS it on a binding that records none,
	// persisting the server's stored spelling so later rows match.
	Tool  string `json:"tool"`
	Repo  string `json:"repo"`
	Model string `json:"model"`
	// ChatSeenSeq is a per-worktree RENDERING CACHE: how far this worktree has
	// actually READ the team chat (#474). `chat read` records the seq it returned
	// and is its only consumer (`chat mark-read` on the team chat also writes it,
	// cli#1854, but never consults it): the contiguity check there (chat.go) decides
	// whether a read counts as read-through, and so whether the server-side mark
	// counts. It is never an unread position and never the attendee's read
	// state: every unread claim (`session log`, `chat check`) derives from the
	// SERVER read cursor (cor:dmo:090:06), because one worker bound in two
	// worktrees holds two of these. `session log` stopped reading it (#2858).
	//
	// NIL means never read through THIS binding, which is a distinct and
	// louder signal than "nothing new" — it is the state Gil was in when a
	// ratified commit-trailer change reached the chat four hours before he
	// merged with the retired form. So callers must branch on it rather than
	// treating it as seq 0.
	//
	// A POINTER for exactly that reason (PR #493 review): on a bare int, 0 had
	// to mean both "never read" and "read a chat that was empty", so reading an
	// empty team chat could never be recorded and every later `session log`
	// nagged forever. Only an unfiltered read of the binding's OWN App records
	// here — see the write site in chat.go for why both qualifiers are load-
	// bearing.
	ChatSeenSeq *int `json:"chatSeenSeq,omitempty"`
	// Rev counts the writes that have landed (#499). It is NOT load-bearing:
	// serialization comes from the lock in withBindingLock, and this started
	// life as the version field of a compare-and-swap scheme that could not be
	// built on a plain file (see docs/plans/binding-write-serialization.md).
	//
	// Kept because it is free and useful: it makes concurrent behaviour
	// observable in tests and tells anyone reading a binding by hand how much
	// has happened to it. Absent (0) on a binding written before #499, and no
	// migration is needed — the first update reads 0 and writes 1.
	Rev int `json:"rev,omitempty"`
	// PRNumbers is `session log --pr`'s local history — the server's
	// Session.prNumber holds only the latest (#932), so whoami keeps the
	// full list. TODO(#369 slice 3): the worklog collection becomes the
	// durable multi-ref record.
	PRNumbers []int `json:"prNumbers"`
}

const bindingFileName = "hadron-team-session.json"

// BindingFileName is bindingFileName for the command package's tests, so they
// name the file this package owns (cli#1969 F10).
const BindingFileName = bindingFileName

// GitDirEnv overrides the git call that locates the worktree binding — for
// tests, and for environments with no git binary. Exported so the test
// sandbox names the same string this reads rather than a copy of it: two
// spellings of one well-known key is how a sandbox silently stops sandboxing
// (hadron-cli#498).
const GitDirEnv = "HADRON_TEAM_GIT_DIR"

// gitDirOrPlain resolves the current worktree's git dir (GitDirEnv overrides
// the git call: tests, and environments without a git binary), and says
// whether a failure was "this is not a git checkout" (cli#1391). Only that
// answer — git's own "not a git repository", or no git binary at all — makes
// a directory PLAIN. Any other
// git failure (a dubious-ownership refusal, a corrupt repository) stays the
// hard errNoWorktree it always was: reading a real worktree as a plain
// directory would put its binding in the wrong place.
func gitDirOrPlain(ctx context.Context) (dir string, plain bool, err error) {
	if d := os.Getenv(GitDirEnv); d != "" {
		return d, false, nil
	}
	out, stderr, err := runGitDir(ctx)
	if err != nil {
		detail := strings.TrimSpace(string(stderr))
		if detail == "" {
			detail = err.Error()
		}
		// The DISCOVERY form only: git also says "not a git repository:
		// <path>" for a worktree whose admin dir is gone or a bad GIT_DIR —
		// a real checkout, which must stay the hard error (Rico's §10 P3,
		// #1968). The C locale in runGitDir keeps this wording stable.
		plain = errors.Is(err, exec.ErrNotFound) || strings.Contains(strings.ToLower(detail), "not a git repository (or any of the parent directories)")
		return "", plain, exitcode.Newf(exitcode.Usage, "%w — a team session binds to one (%s)", errNoWorktree, detail)
	}
	d, err := filepath.Abs(strings.TrimSpace(string(out)))
	return d, false, err
}

// GitDirRunner asks git for the current directory's git dir: its stdout, its
// stderr when it refused, and the error. It is the seam tests replace so "is
// this a plain directory?" is decided by an injected answer on every platform,
// not by a shell script on PATH (cli#1969 F6).
type GitDirRunner func(ctx context.Context) (stdout, stderr []byte, err error)

var runGitDir GitDirRunner = func(ctx context.Context) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--git-dir")
	// git localizes "not a git repository" (gettext): the C locale keeps the
	// one message this classifies on in English (Gloria's BLIND F1, #1968).
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANGUAGE=C")
	out, err := cmd.Output()
	var stderr []byte
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		stderr = exitErr.Stderr
	}
	return out, stderr, err
}

// SetGitDirRunner replaces the git call for a test and returns the function
// that restores it. Tests only: production never calls it.
func SetGitDirRunner(r GitDirRunner) (restore func()) {
	prev := runGitDir
	runGitDir = r
	return func() { runGitDir = prev }
}

// beforeCacheChmod is the moment between the cache directory's checks and its
// chmod; a test replaces it to swap the directory for a symlink there.
var beforeCacheChmod = func(string) {}

// mkdirCache creates the cache directory, owner-only after the secure step
// below sets the exact mode through the opened handle. The process umask is
// never touched (Go runs goroutines on several threads, so changing it leaks
// into unrelated creates; Jibril's BLIND and Jake's LOCAL on #2229). A
// directory that already exists is left for secureCacheDir to judge. A mask
// that strips the owner's own read or search bit leaves a directory this
// process cannot open, and the bind is refused with that error.
func mkdirCache(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

// afterCacheSecure is the moment after the cache directory is secured; a test
// replaces it to swap the directory there.
var afterCacheSecure = func(string) {}

// plainDirCacheName is the binding cache's home in a directory that is not a
// git checkout (cli#1391, ruling 0230 = B): a hidden directory in the
// directory the command runs from, holding the same binding and lock files a
// worktree keeps in its git dir. The CURRENT directory only — never a parent —
// so a command can never pick up the binding of a directory above it.
const plainDirCacheName = ".hadron-team"

// PlainDirCacheName is plainDirCacheName for the command package's tests, so
// they name the directory this package owns rather than a second spelling
// (cli#1969 F10).
const PlainDirCacheName = plainDirCacheName

// bindingLoc is where this context's binding cache lives.
type bindingLoc struct {
	dir   string // the directory holding the binding and lock files
	plain bool   // a plain directory's cache, not a git dir (cli#1391)
}

// locateBinding finds the binding cache's directory.
//
// In a git worktree it is the git dir, exactly as before. In a plain
// directory it is plainDirCacheName in the current directory, and the two
// modes differ on purpose:
//
//   - a READ (writable false) sees a plain directory's cache only when the
//     binding file is already there; otherwise it gets errNoWorktree, as
//     every reader always has, so the server fallbacks (whoami, signing,
//     the unbound-write refusal) behave exactly as they did;
//   - a BINDING WRITE (writable true: start, resume, shed's stamp) gets the
//     cache directory, which withBindingLock creates.
func locateBinding(ctx context.Context, writable bool) (bindingLoc, error) {
	// A deleted or unreadable working directory is named first: real git
	// answers it with "Unable to read current working directory", which is
	// not "not a git repository" and would otherwise surface as a missing
	// worktree (cli#1969 F3, QA on #2229). GitDirEnv names a directory
	// outright and needs no cwd.
	if os.Getenv(GitDirEnv) == "" {
		if _, werr := os.Getwd(); werr != nil {
			return bindingLoc{}, exitcode.Newf(exitcode.Usage, "cannot determine the working directory: %w", werr)
		}
	}
	dir, plain, err := gitDirOrPlain(ctx)
	if err == nil {
		return bindingLoc{dir: dir}, nil
	}
	if !plain {
		return bindingLoc{}, err
	}
	cwd, werr := os.Getwd()
	if werr != nil {
		// A deleted or unreadable working directory is not "no worktree":
		// say what is wrong (cli#1969 F3).
		return bindingLoc{}, exitcode.Newf(exitcode.Usage, "cannot determine the working directory: %w", werr)
	}
	loc := bindingLoc{dir: filepath.Join(cwd, plainDirCacheName), plain: true}
	if writable {
		return loc, nil
	}
	if _, serr := os.Stat(filepath.Join(loc.dir, bindingFileName)); serr != nil {
		return bindingLoc{}, err // no cache here: the reader's errNoWorktree, unchanged
	}
	return loc, nil
}

// errNoWorktree marks "there is no git worktree here" as a DISTINCT condition
// rather than one more failure string.
//
// For the commands that write a binding it is fatal — there is nowhere to put
// one. For `session whoami` it is not: since #623 the server answers, and the
// callers who most need that answer are exactly the ones with no worktree —
// a non-coding role, or Cowork. Treating this as a hard error is what made a
// worktree a precondition for asking "what am I driving?", which is the
// coupling #623 exists to remove.
var errNoWorktree = errors.New("not inside a git worktree")

func bindingPath(ctx context.Context) (string, error) {
	loc, err := locateBinding(ctx, false)
	if err != nil {
		return "", err
	}
	return filepath.Join(loc.dir, bindingFileName), nil
}

// readBinding returns the worktree's binding and its path, or a nil binding
// when none is recorded.
// readBinding is how a command consumes the worktree binding, so it is also
// where a call through a binding learns that its session ended (#914): the
// first read of a session binding per command runs that check.
func readBinding(ctx context.Context) (*binding, string, error) {
	b, path, err := readBindingFile(ctx)
	if err == nil && b != nil {
		noteEndedBinding(ctx, b)
	}
	return b, path, err
}

// readBindingFile reads the binding with no server check. For paths that read
// it without consuming it, such as AuthoredWriteContext's per-request look,
// which checks only when it actually attaches the session.
func readBindingFile(ctx context.Context) (*binding, string, error) {
	path, err := bindingPath(ctx)
	if err != nil {
		return nil, "", err
	}
	b, err := readBindingAt(path)
	return b, path, err
}

// readBindingAt reads a binding file, or nil when there is none.
func readBindingAt(path string) (*binding, error) {
	data, err := os.ReadFile(path) // #nosec G304 — path is derived from the worktree's git dir or the plain directory's cache
	return decodeBinding(path, data, err)
}

// decodeBinding turns one read of the binding file into the binding, or nil
// when there is none.
func decodeBinding(path string, data []byte, err error) (*binding, error) {
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading session binding %s: %w", path, err)
	}
	var b binding
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("session binding %s is corrupt (%v) — remove it and start a new session", path, err)
	}
	// Keep the --json contract's slice non-null even for a file written
	// without the key.
	if b.PRNumbers == nil {
		b.PRNumbers = []int{}
	}
	return &b, nil
}

// readBindingForBind reads the binding a bind is about to replace, from where
// that bind would write it: in a plain directory with no cache yet that is
// "no binding" (nil), not errNoWorktree, so start and resume can run there
// (cli#1391). Plain reports which kind of directory it is.
func readBindingForBind(ctx context.Context) (b *binding, plain bool, err error) {
	loc, err := locateBinding(ctx, true)
	if err != nil {
		return nil, false, err
	}
	// Both kinds of directory read the binding where a bind would write it
	// and then run the same ended-session note (#914), so a worktree start
	// and a plain-directory start agree (cli#1969 F5).
	b, err = readBindingAt(filepath.Join(loc.dir, bindingFileName))
	if err == nil && b != nil {
		noteEndedBinding(ctx, b)
	}
	return b, loc.plain, err
}

// heldCachePath is the absolute path of the plain directory's binding file,
// the spelling every "remove <path>" refusal uses so they agree with
// writeBinding's (cli#1969 F4). Without a working directory it falls back to
// the relative spelling.
func heldCachePath() string {
	rel := filepath.Join(plainDirCacheName, bindingFileName)
	if cwd, err := os.Getwd(); err == nil {
		return filepath.Join(cwd, rel)
	}
	return rel
}

// errDirectoryHeld refuses a second worker's bind in a plain directory that
// already caches another worker's binding (ruling 0230): a directory holds ONE
// worker's binding, refused rather than shared, so two workers can never read
// each other's binding there. A worktree keeps its documented replace.
func errDirectoryHeld(path string, held *binding) error {
	return exitcode.Newf(exitcode.Conflict,
		"this directory already holds worker %s's session binding (%s, session %s): a plain directory binds one worker, and another worker's binding is never shared or replaced here. Start this worker from its own directory; or, if %s's session is over, run `hadron team session end` here (or remove %s)",
		held.WorkerName, path, held.SessionID, held.WorkerName, path)
}

// heldByOtherWorker reports whether a plain directory's cached binding may
// name a different worker than the one being bound. A binding with no worker
// id cannot show it is the same worker, so it counts as held — the safe
// direction, as the start's pre-check reads it (Gloria's BLIND F2, #1968).
func heldByOtherWorker(held *binding, workerID string) bool {
	return held != nil && (strings.TrimSpace(held.WorkerID) == "" || held.WorkerID != workerID)
}

func writeBinding(ctx context.Context, b *binding) (string, error) {
	loc, err := locateBinding(ctx, true)
	if err != nil {
		return "", err
	}
	path := filepath.Join(loc.dir, bindingFileName)
	data, err := marshalBinding(b)
	if err != nil {
		return "", err
	}
	// Under the lock like every other writer (#499), so a bind cannot land in
	// the middle of another command's read-modify-write.
	// Atomic (same-dir temp + rename): this is the durable recovery record —
	// a crash mid-write must never leave whoami/end with truncated JSON.
	//
	// Unconditional, and only `session start` may call it: establishing a
	// binding REPLACES whatever was there, which is the documented behaviour
	// of a fresh bind. Every other writer goes through updateBinding (#499).
	var held *binding
	if err := withBindingLockAt(loc, func(h cacheHandle) error {
		if loc.plain {
			// Under the lock, against a fresh read: the backstop for a bind
			// whose worker was only known after the server answered (a launch
			// grant, a resume), and for two starts racing in one directory.
			cur, rerr := h.readBinding()
			if rerr != nil {
				return rerr
			}
			if heldByOtherWorker(cur, b.WorkerID) {
				held = cur
				return errBindingHeld
			}
		}
		return h.writeAtomic(bindingFileName, data)
	}); err != nil {
		if held != nil {
			return "", errDirectoryHeld(path, held)
		}
		return "", fmt.Errorf("writing session binding %s: %w", path, err)
	}
	return path, nil
}

var errBindingHeld = errors.New("directory holds another worker's binding")

// errNoBinding is returned by updateBinding when the worktree has no binding.
// A distinct value because the ONE thing an update must never do is create
// one: `session end` removes the file, and a concurrent read-modify-write that
// recreated it would leave the worktree bound to a session the server has
// already closed, which whoami would then report as live.
var errNoBinding = errors.New("no session binding for this worktree")

const bindingLockFileName = "hadron-team-session.lock"

// withBindingLock runs fn while holding an exclusive lock on the worktree's
// binding, serializing every writer against every other (#499).
//
// WHY A LOCK, having set out to do compare-and-swap. A plain file offers no
// atomic compare-and-swap: WriteFileAtomic is temp-plus-rename, an
// UNCONDITIONAL replace. The best an optimistic scheme can do is write and
// then read back — and reading back only proves nobody had clobbered you by
// the moment you looked, not that your write survived. Measured: six
// concurrent writers, all six reporting success, two edits landing. The
// stale-snapshot case it did fix is real and is the one the issue describes,
// but it is not the general case.
//
// The objection to locking was stale locks. It does not apply to flock(2) /
// LockFileEx, which the kernel releases when the descriptor closes, INCLUDING
// on process death. No age heuristic, no timeout policy, nothing to clean up.
//
// The lock lives on its OWN file, never on the binding. WriteFileAtomic
// renames a fresh inode over the binding, and a lock is held on an inode — so
// a lock taken on the binding itself would be silently replaced mid-critical-
// section by the very write it was meant to serialize. The lock file is
// created once and never removed or renamed; an empty leftover is inert,
// which is precisely why this has no recovery path.
//
// EVERY writer goes through here, clearBinding included: a lock three of four
// writers respect is not a lock.
func withBindingLock(ctx context.Context, fn func(cacheHandle) error) error {
	// Read mode: an existing cache only. Only a bind creates a plain
	// directory's cache, so an update, a clear or a check in a plain
	// directory with none gets errNoWorktree, as it always has.
	loc, err := locateBinding(ctx, false)
	if err != nil {
		return err
	}
	return withBindingLockAt(loc, fn)
}

// withBindingLockAt is withBindingLock at a located cache. A plain
// directory's cache directory is created here, owner-only, and only for a
// bind (locateBinding's writable mode is the only way to reach a missing one).
func withBindingLockAt(loc bindingLoc, fn func(cacheHandle) error) error {
	h := cacheHandle{loc: loc}
	if loc.plain {
		// A symlinked cache is refused: MkdirAll accepts it, and the chmod
		// below would change a shared target's mode (Jibril's BLIND P2 on
		// #2229). The cache is always the directory itself.
		if st, err := os.Lstat(loc.dir); err == nil && st.Mode()&os.ModeSymlink != 0 {
			return exitcode.Newf(exitcode.Usage, "the session binding cache %s is a symbolic link: it must be a real directory, so nothing is written through it (remove the link, then start again)", loc.dir)
		}
		if err := mkdirCache(loc.dir); err != nil {
			return fmt.Errorf("creating the session binding cache %s: %w", loc.dir, err)
		}
		// MkdirAll leaves an existing directory as it was, so a bind
		// tightens one an earlier version or a person made loose: the
		// cache is owner-only after every bind (cli#1969 F8). The directory
		// is then HELD (an os.Root on exactly the directory that was
		// secured), and the lock and every later read, write and removal
		// under the lock go through that handle, never through the path
		// again, so nothing can be redirected by a swap (Jibril's BLIND
		// delta on #2229).
		beforeCacheChmod(loc.dir)
		root, err := secureCacheDir(loc.dir)
		if err != nil {
			return fmt.Errorf("securing the session binding cache %s: %w", loc.dir, err)
		}
		defer func() { _ = root.Close() }()
		h.root = root
		afterCacheSecure(loc.dir)
	}
	path := h.path(bindingLockFileName)
	f, err := h.openLock()
	if err != nil {
		return fmt.Errorf("opening session binding lock %s: %w", path, err)
	}
	defer func() { _ = f.Close() }() // closing releases the lock even if unlock below is skipped
	if err := lockFile(f); err != nil {
		return fmt.Errorf("acquiring the session binding lock %s: %w", path, err)
	}
	defer func() { _ = unlockFile(f) }()
	return fn(h)
}

// cacheHandle is the binding cache directory a lock is held in. For a plain
// directory root holds exactly the directory that was secured, and every
// access goes through it; for a worktree's git dir root is nil and the paths
// are used as they always were.
type cacheHandle struct {
	loc  bindingLoc
	root *os.Root
}

func (h cacheHandle) path(name string) string { return filepath.Join(h.loc.dir, name) }

// lockCreatedHook runs right after a new lock file exists and before its
// creator has finished with it; a test opens the file there (cli#2238).
var lockCreatedHook func(path string)

// lockLinkHook, when set, stands in for the hard link that publishes a new
// lock: a test makes it fail the way a filesystem without links does.
var lockLinkHook func() error

// lockFallbackChmodHook, when set, runs in the no-hard-link fallback after the
// lock is created and before its chmod: a test pauses the creator there, or
// returns an error to fail the chmod step.
var lockFallbackChmodHook func() error

// lockPermRetryHook, when set, runs each time a permission refusal is about
// to be retried: a test releases a paused creator only once the second opener
// has really met the restrictive mode.
var lockPermRetryHook func()

const (
	lockPermRetries    = 20
	lockPermRetryEvery = 10 * time.Millisecond
)

func (h cacheHandle) openLock() (*os.File, error) {
	open := func(name string, flag int) (*os.File, error) {
		if h.root != nil {
			return h.root.OpenFile(name, flag, 0o600)
		}
		return os.OpenFile(h.path(name), flag, 0o600) // #nosec G304 — derived from the worktree's git dir
	}
	// openExisting opens the lock as it is, never chmodded. A permission
	// refusal is retried for a bounded moment: it can only be a creator on a
	// filesystem without hard links still between its create and its chmod
	// (below); a genuinely inaccessible file fails after the same bound.
	openExisting := func() (*os.File, error) {
		var f *os.File
		var err error
		for range lockPermRetries {
			f, err = open(bindingLockFileName, os.O_RDWR)
			if !errors.Is(err, fs.ErrPermission) {
				return f, err
			}
			if lockPermRetryHook != nil {
				lockPermRetryHook()
			}
			time.Sleep(lockPermRetryEvery)
		}
		if errors.Is(err, fs.ErrPermission) {
			err = fmt.Errorf("%w (the lock file is not readable and writable by you; an interrupted create can leave it so; remove %s only if %s)", err, h.path(bindingLockFileName), delivery.LockUsersHint)
		}
		return f, err
	}
	f, err := openExisting()
	if !errors.Is(err, fs.ErrNotExist) {
		return f, err
	}
	// A missing one is created WITH ITS FINAL MODE: the create mode is
	// 0600 &^ umask (r-------- under 0277, 000 under 0777), so a file made at
	// its own name and chmodded afterwards is visible, for a moment, in a mode
	// a concurrent opener cannot open (cli#2238, Julius's P2). Instead a
	// private temporary is created exclusively, set to exactly 0600 through
	// its descriptor, and linked to the lock's name in one step: the name never
	// exists in any other mode, and a lost race (the link finds the name taken)
	// reopens the winner's file.
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return nil, err
	}
	tmp := bindingLockFileName + ".new-" + hex.EncodeToString(suffix)
	f, err = open(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, err
	}
	removeTmp := func() {
		if h.root != nil {
			_ = h.root.Remove(tmp)
		} else {
			_ = os.Remove(h.path(tmp))
		}
	}
	if lockCreatedHook != nil {
		lockCreatedHook(h.path(bindingLockFileName))
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		removeTmp()
		return nil, err
	}
	switch {
	case lockLinkHook != nil:
		err = lockLinkHook()
	case h.root != nil:
		err = h.root.Link(tmp, bindingLockFileName)
	default:
		err = os.Link(h.path(tmp), h.path(bindingLockFileName))
	}
	removeTmp()
	if errors.Is(err, fs.ErrExist) {
		_ = f.Close()
		return openExisting() // another bind published it first
	}
	if err == nil {
		return f, nil
	}
	_ = f.Close()
	if !linkFallbackApplies(err) {
		return nil, err // a real fault (EIO ...) surfaces; it is not "no hard links"
	}
	// The filesystem has no hard links (FAT/exFAT, some network mounts): the
	// CLI worked there before, so it still does. Create the lock at its own
	// name and set it exact at once; the window in which a concurrent opener
	// could see a restrictive mode is covered by openExisting's bounded retry.
	f, err = open(bindingLockFileName, os.O_RDWR|os.O_CREATE|os.O_EXCL)
	if errors.Is(err, fs.ErrExist) {
		return openExisting()
	}
	if err != nil {
		return nil, err
	}
	if lockFallbackChmodHook != nil {
		err = lockFallbackChmodHook()
	}
	if err == nil {
		err = f.Chmod(0o600)
	}
	if err != nil {
		// The file is ours (O_EXCL) but not usable. It is NOT removed: a name
		// is never deleted on a guess about which inode it still names, since a
		// racing actor could have replaced it and the lock's mutual exclusion
		// would go with it. The error says how to clear it (cli#2238).
		_ = f.Close()
		return nil, fmt.Errorf("setting the session binding lock mode: %w (remove %s only if %s)", err, h.path(bindingLockFileName), delivery.LockUsersHint)
	}
	return f, nil
}

// readBinding reads the binding file, or nil when there is none.
func (h cacheHandle) readBinding() (*binding, error) {
	if h.root != nil {
		data, err := h.root.ReadFile(bindingFileName)
		return decodeBinding(h.path(bindingFileName), data, err)
	}
	return readBindingAt(h.path(bindingFileName))
}

// writeAtomic replaces name with data through a same-directory temp file and a
// rename, as config.WriteFileAtomic does by path.
func (h cacheHandle) writeAtomic(name string, data []byte) error {
	const perm os.FileMode = 0o600 // every file in the binding cache is private
	if h.root == nil {
		return config.WriteFileAtomic(h.path(name), data, perm)
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := "." + name + ".tmp-" + hex.EncodeToString(nonce[:])
	f, err := h.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	defer func() { _ = h.root.Remove(tmp) }() // a no-op once the rename has consumed it
	// The exact mode, whatever the umask: OpenFile only asks for it (Jake's
	// LOCAL P2 on #2229), as config.WriteFileAtomic's chmod always did.
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return h.root.Rename(tmp, name)
}

func (h cacheHandle) remove(name string) error {
	if h.root != nil {
		return h.root.Remove(name)
	}
	return os.Remove(h.path(name))
}

// updateBinding applies mutate to the binding under an exclusive lock, and is
// the only way any command may modify an existing one (#499).
//
// Before this, two read-modify-write sequences could interleave and the later
// writer silently discarded the earlier one's edit — `session log --pr`
// appended a PR number, and a watermark write that began from an older
// snapshot wrote its own copy back with the PR number simply gone. No error,
// no torn file.
//
// Two properties, and only one of them comes from the lock:
//
//   - SERIALIZED. The read, the mutation and the write happen with no other
//     writer in between, so the mutation always sees current state. This is
//     why the mutation itself must do any membership or precondition checks —
//     the caller's snapshot from before the lock is stale by definition.
//   - NEVER CREATES. An update refuses a binding that is not there, which is
//     structural rather than a consequence of locking. `session end` removes
//     the file; a read-modify-write that recreated it would leave the worktree
//     bound to a session the server has already closed, and whoami would
//     report it as live.
func updateBinding(ctx context.Context, mutate func(*binding) error) error {
	return withBindingLock(ctx, func(h cacheHandle) error {
		// The raw read: never a server round trip under the lock (#914).
		path := h.path(bindingFileName)
		current, err := h.readBinding()
		if err != nil {
			return err
		}
		if current == nil {
			return errNoBinding
		}
		next := *current
		// The slice too: a struct copy shares the backing array, so a mutation
		// that appends could otherwise reach the caller's snapshot.
		next.PRNumbers = append([]int(nil), current.PRNumbers...)
		if err := mutate(&next); err != nil {
			return err
		}
		next.Rev = current.Rev + 1

		data, err := marshalBinding(&next)
		if err != nil {
			return err
		}
		if err := h.writeAtomic(bindingFileName, data); err != nil {
			return fmt.Errorf("writing session binding %s: %w", path, err)
		}
		return nil
	})
}

// marshalBinding is the one encoder every binding write goes through: stable
// JSON formatting, and a non-nil PRNumbers so the --json contract renders []
// rather than null.
func marshalBinding(b *binding) ([]byte, error) {
	if b.PRNumbers == nil {
		b.PRNumbers = []int{}
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// recordChatWatermark stores the team-chat watermark (#474).
//
// This is the write that motivated #499: every other binding write follows a
// user action that just read the file, while this one lands after a paginated
// fetch and a full render, so the snapshot it began from can be SECONDS old —
// and two agents in one worktree is the normal case here, not a hypothetical
// (dev:findings:concurrent-agent-sessions-share-one-worktree).
//
// updateBinding now supplies what the hand-rolled re-read approximated: it
// refuses a write it did not produce and reapplies to the winner's state, and
// it never recreates a binding a concurrent `session end` removed.
//
// The session check stays INSIDE the mutation, which runs under the lock
// against a fresh read: by then the worktree may belong to a different session
// — `session start` may have replaced the binding while this command was
// rendering — in which case this cache value is not ours to record.
//
// Best-effort throughout: the caller has already delivered the messages, and a
// failed bookkeeping write must not turn that into an error.
//
// It REPORTS whether the worktree is still bound to sessionID — checked under
// the lock, against a fresh read — because `team chat read`'s server-side mark
// (#1353) must not go out for a session that `session end` or a rebind retired
// while the messages were rendering (PR #732, @copilot). "Someone already read
// further" is still ours; a removed binding, another session, or a failed
// write is not, and the mark is then skipped — the loss-safe direction, a
// duplicate nudge at worst.
func recordChatWatermark(ctx context.Context, sessionID string, seq int) (stillOurs bool) {
	err := updateBinding(ctx, func(b *binding) error {
		if b.SessionID != sessionID {
			return errBindingChangedSession // a different session owns this worktree now
		}
		if b.ChatSeenSeq != nil && seq <= *b.ChatSeenSeq {
			return errWatermarkNotOurs // someone read further while we were rendering
		}
		b.ChatSeenSeq = &seq
		return nil
	})
	return err == nil || errors.Is(err, errWatermarkNotOurs)
}

// bindingIsSession reports, under the binding lock against a fresh read,
// whether the worktree is still bound to sessionID. A command that read the
// binding earlier asks this immediately before acting for that session on the
// server, so a concurrent `session start --force` or `session end` is not
// acted through (PR #732, @copilot). The window between this check and the
// server call remains; it is the same one `team chat read`'s mark has.
func bindingIsSession(ctx context.Context, sessionID string) bool {
	ours := false
	_ = withBindingLock(ctx, func(h cacheHandle) error {
		cur, err := h.readBinding()
		ours = err == nil && cur != nil && cur.SessionID == sessionID
		return nil
	})
	return ours
}

// errWatermarkNotOurs aborts the watermark update without writing. A sentinel
// rather than a nil-return-no-op, because updateBinding must be able to tell
// "nothing to do" from "mutation succeeded" — the latter writes.
var errWatermarkNotOurs = errors.New("watermark not applicable to the current binding")

// errPRAlreadyKnown aborts the PR append when the number is already on the
// binding — checked inside the mutation, against what is on disk now.
var errPRAlreadyKnown = errors.New("pr already recorded on this binding")

// errBindingChangedSession aborts a mutation when the worktree is no longer
// bound to the session the command acted for — a concurrent `session start`
// replaced it while the command was talking to the server.
var errBindingChangedSession = errors.New("the worktree is bound to a different session now")

func clearBinding(ctx context.Context) error {
	path, err := bindingPath(ctx)
	if err != nil {
		return err
	}
	// Under the lock too. This is the writer the issue singles out: a lock
	// three of four writers respect is not a lock, and removal is exactly the
	// operation a concurrent read-modify-write must not straddle.
	if err := withBindingLock(ctx, func(h cacheHandle) error {
		if err := h.remove(bindingFileName); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}); err != nil {
		return fmt.Errorf("removing session binding %s: %w", path, err)
	}
	return nil
}
