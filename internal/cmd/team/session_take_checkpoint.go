package team

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// hadron-cli#3341 item 6 over hadron-server#5532 item 2: the recovering worker takes the checkpoint its reset
// registered, once. The server returns the node's URN and clears the registration in one guarded update, so a
// second take, or two at once, answers none for all but one. Nothing here ever looks up "the newest" node.

// takeCheckpointDTO is the stable --json shape: the taken node's URN, or null when none was waiting.
type takeCheckpointDTO struct {
	Checkpoint *string `json:"checkpoint"`
}

// takeCheckpointNone names every cause the server answers null for (hadron-cli#3360 item 2): it also spends the take
// and answers null when the registered node is gone or no longer in the worker's own working memory.
const takeCheckpointNone = "none: no checkpoint is waiting for this session (the reset wrote none, it was already taken, or the node it registered is gone or no longer in your own working memory), so there is no checkpoint to read: do not look for one."

// takeCheckpointDiscarded is a draining take's line (hadron-cli#3360 item 1): whatever it spent is never named, so
// an older registration a failed clear left armed is never presented as this reset's checkpoint.
const takeCheckpointDiscarded = "none: any checkpoint still registered for this session was spent unread, as a draining take does; it is not yours to read. There is no checkpoint to read: do not look for one."

// checkpointDrainFile is the drain marker beside the binding (hadron-cli#3360 item 1): a reset whose clear or
// registration failed twice writes it, a confirmed hand-over removes it, and while it names the bound session every
// take in this worktree drains: it spends the registration and names nothing.
const checkpointDrainFile = "hadron-team-checkpoint-drain.json"

type checkpointDrain struct {
	SessionID string `json:"sessionId"`
}

func checkpointDrainPath(ctx context.Context) (string, error) {
	loc, err := locateBinding(ctx, false)
	if err != nil {
		return "", err
	}
	return filepath.Join(loc.dir, checkpointDrainFile), nil
}

// markCheckpointDrain is best effort: when it cannot be written, the guard is the receipt (handover "failed" and
// handoverFailedLine on stderr) and, when a prompt is rendered, its draining `take-checkpoint --discard` step.
func markCheckpointDrain(ctx context.Context, sessionID string) {
	path, err := checkpointDrainPath(ctx)
	if err != nil {
		return
	}
	data, _ := json.Marshal(checkpointDrain{SessionID: sessionID})
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

// removeCheckpointDrain runs after a confirmed hand-over or a draining take. Best effort: a marker left behind drains
// one more take, which errs toward never showing an older node.
func removeCheckpointDrain(ctx context.Context) {
	if path, err := checkpointDrainPath(ctx); err == nil {
		_ = os.Remove(path)
	}
}

// checkpointDrainPending says whether the marker names this session. A marker it cannot read (other than absent) or
// parse drains too: it is only ever written after a failed hand-over, so doubt fails closed (#3376 blind P3).
func checkpointDrainPending(ctx context.Context, sessionID string) bool {
	path, err := checkpointDrainPath(ctx)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path) // #nosec G304 — derived from the worktree's own git dir
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	var d checkpointDrain
	if json.Unmarshal(data, &d) != nil {
		return true
	}
	return d.SessionID == sessionID
}

func newCmdSessionTakeCheckpoint(f *cmdutil.Factory) *cobra.Command {
	var discard bool
	cmd := &cobra.Command{
		Use:   "take-checkpoint",
		Short: "Take, once, the checkpoint your last reset registered for this worker session",
		Long: `Take the checkpoint the last ` + "`session shed`" + ` or ` + "`session reset-context`" + `
of this worker session registered, and print its node URN. Read that node once,
as a status note; your boot prompt is your instructions.

A take is single use. The server clears the registration in the same step, so
a second run says none. It also says none when the reset wrote no checkpoint,
because it had no note or transcript tail, and when the node it registered is
gone or no longer in your own working memory. None means there is no checkpoint:
never look for the newest ` + "`sheds:`" + ` or ` + "`checkpoints:`" + ` node instead.

--discard drains: it spends whatever is registered and names nothing, and says
none. A reset whose clear failed (handover "failed") may leave an earlier
reset's registration armed; its recovery prompt then says to run this once.
Until a later reset hands over cleanly, a plain take in this worktree drains
the same way, so an older node is never presented as your checkpoint.

It needs a worker binding; without one it exits 2 and names ` + "`team session start`" + `.
Only the caller's own open worker session can take; an ended one is refused.

--json prints {"checkpoint": "<node URN>"} or {"checkpoint": null}; a draining
take always prints {"checkpoint": null}.

Exits: 0 taken, or none waiting; 2 no binding, or the server does not know
the session as yours (an unknown or another user's session answers the same);
5 the session has ended (SESSION_ENDED); 7 the server could not be reached or
its answer was lost. Any other refusal exits 1 with its code.

A take is spent on the server even when its answer is lost. After an exit 7 a
retry may say none: the checkpoint is then the node the reset's own receipt
named (` + "`shed --json`" + ` "node"), which you may read once, as above.`,
		Example: `  hadron team session take-checkpoint
  hadron team session take-checkpoint --json | jq -r '.checkpoint // empty'
  hadron team session take-checkpoint --discard`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSessionTakeCheckpoint(cmd, f, discard)
		},
	}
	cmd.Flags().BoolVar(&discard, "discard", false, "spend whatever checkpoint is registered without naming it (after a failed hand-over)")
	return cmd
}

func runSessionTakeCheckpoint(cmd *cobra.Command, f *cmdutil.Factory, discard bool) error {
	ctx := cmd.Context()
	b, _, err := readBinding(ctx)
	if err != nil {
		return err
	}
	if b == nil || b.SessionID == "" {
		return exitcode.Newf(exitcode.Usage, "`session take-checkpoint` takes the bound session's checkpoint, and this worktree has no worker session binding — `hadron team session start` recovers it")
	}
	if err := checkBindingServer(f, b); err != nil {
		return err
	}
	client, err := f.GraphQLClient()
	if err != nil {
		return err
	}
	drain := discard || checkpointDrainPending(ctx, b.SessionID)
	resp, err := gen.TakeSessionCheckpoint(api.WithSession(ctx, b.SessionID), client, b.SessionID)
	if err != nil {
		return api.MapError(err) // a drain marker stays: the retry drains too
	}
	dto := takeCheckpointDTO{}
	if drain {
		removeCheckpointDrain(ctx)
		return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
			_, e := fmt.Fprintln(w, takeCheckpointDiscarded)
			return e
		})
	}
	if resp != nil && resp.TakeSessionCheckpoint != nil && *resp.TakeSessionCheckpoint != "" {
		urn := *resp.TakeSessionCheckpoint
		dto.Checkpoint = &urn
	}
	return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
		if dto.Checkpoint == nil {
			_, e := fmt.Fprintln(w, takeCheckpointNone)
			return e
		}
		_, e := fmt.Fprintln(w, output.SafeCell(*dto.Checkpoint))
		return e
	})
}
