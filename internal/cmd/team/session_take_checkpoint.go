package team

import (
	"fmt"
	"io"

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

const takeCheckpointNone = "none: no checkpoint is waiting for this session (the reset wrote none, or it was already taken), so there is no checkpoint to read: do not look for one."

func newCmdSessionTakeCheckpoint(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "take-checkpoint",
		Short: "Take, once, the checkpoint your last reset registered for this worker session",
		Long: `Take the checkpoint the last ` + "`session shed`" + ` or ` + "`session reset-context`" + `
of this worker session registered, and print its node URN. Read that node once,
as a status note; your boot prompt is your instructions.

A take is single use. The server clears the registration in the same step, so
a second run says none. It also says none when the reset wrote no checkpoint,
because it had no note or transcript tail. None means there is no checkpoint:
never look for the newest ` + "`sheds:`" + ` or ` + "`checkpoints:`" + ` node instead.

It needs a worker binding; without one it exits 2 and names ` + "`team session start`" + `.
Only the caller's own open worker session can take; an ended one is refused.

--json prints {"checkpoint": "<node URN>"} or {"checkpoint": null}.

Exits: 0 taken, or none waiting; 2 no binding, or the server does not know
the session as yours (an unknown or another user's session answers the same);
5 the session has ended (SESSION_ENDED); 7 the server could not be reached or
its answer was lost. Any other refusal exits 1 with its code.

A take is spent on the server even when its answer is lost. After an exit 7 a
retry may say none: the checkpoint is then the node the reset's own receipt
named (` + "`shed --json`" + ` "node"), which you may read once, as above.`,
		Example: `  hadron team session take-checkpoint
  hadron team session take-checkpoint --json | jq -r '.checkpoint // empty'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSessionTakeCheckpoint(cmd, f)
		},
	}
}

func runSessionTakeCheckpoint(cmd *cobra.Command, f *cmdutil.Factory) error {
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
	resp, err := gen.TakeSessionCheckpoint(api.WithSession(ctx, b.SessionID), client, b.SessionID)
	if err != nil {
		return api.MapError(err)
	}
	dto := takeCheckpointDTO{}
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
