package chat

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// modelCallTimeout is how long `chat turn` and `chat judge` wait for an answer.
// The server allows a 60 s request around its model call, so the ordinary 30 s
// timeout would drop answers that are still coming.
const modelCallTimeout = 90 * time.Second

// turnResponseDTO is the server's whole ChatResponseResult.
type turnResponseDTO struct {
	ChatEnded             bool    `json:"chatEnded"`
	ConversationCompleted *string `json:"conversationCompleted"`
	ConversationHandoff   *string `json:"conversationHandoff"`
	DetourReturned        bool    `json:"detourReturned"`
	DisplayMessage        string  `json:"displayMessage"`
	NewStageName          *string `json:"newStageName"`
	OffTrackReason        *string `json:"offTrackReason"`
	OnTrack               bool    `json:"onTrack"`
	RejectedNextStage     *string `json:"rejectedNextStage"`
	RoutingSkipped        bool    `json:"routingSkipped"`
	StageTransitioned     bool    `json:"stageTransitioned"`
}

// turnDTO is `chat turn --json`.
type turnDTO struct {
	TurnID             string           `json:"turnId"`
	State              string           `json:"state"`
	Replayed           bool             `json:"replayed"`
	AssistantMessageID *string          `json:"assistantMessageId"`
	Response           *turnResponseDTO `json:"response"`
	ErrorCode          *string          `json:"errorCode"`
}

// judgeDTO is `chat judge --json`.
type judgeDTO struct {
	JudgeID   string   `json:"judgeId"`
	State     string   `json:"state"`
	Replayed  bool     `json:"replayed"`
	Evaluated bool     `json:"evaluated"`
	Score     *float64 `json:"score"`
	Rationale *string  `json:"rationale"`
	ErrorCode *string  `json:"errorCode"`
}

func newCmdTurn(f *cmdutil.Factory) *cobra.Command {
	var message, clientKey string
	cmd := &cobra.Command{
		Use:   "turn <chat-id> --message <text> --client-key <key>",
		Short: "Have the server run one turn of a chatbot chat",
		Long: `Send one user message to a chatbot chat and have the server run the turn: it
makes one model call with the chat's own AI config, which spends tokens, and
records the message and the reply. The chat id, message and key are sent as
given; "-" is literal text here, not standard input.

<chat-id> is the chatbot chat's own id, from the application that holds it, not
a team-chat Channel id or node URN. You need to be signed in as a person (not an
App key) with write access to the chat, and the chat needs an AI config with its
own stored key (without one the server refuses, exit 1). The server decides who
may run a turn: a chat you may not use answers like a missing one, "chat not
found".

THE CLIENT KEY. --client-key is yours to choose, 1 to 200 characters, one per
turn. This command never makes one up and never retries. If the answer is lost,
run the same command with the SAME key: a turn the server already stored comes
back (replayed) with no second model call. A new key is a new attempt and can
spend again.

--json: {turnId, state, replayed, assistantMessageId, response, errorCode};
response holds the reply and the routing facts, or null.

` + exitHelp + `
Another turn of this chat in flight is refused with CHAT_TURN_BUSY, exit 5.`,
		Example: `  hadron chat turn chat_123 --message "What did we decide?" --client-key turn-2026-12-05-1
  hadron chat turn chat_123 --message "Again, shorter" --client-key turn-2 --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireUTF8(args[0], map[string]string{"--message": message, "--client-key": clientKey}); err != nil {
				return err
			}
			client, err := f.SlowGraphQLClient(modelCallTimeout)
			if err != nil {
				return err
			}
			resp, err := gen.RunChatTurn(cmd.Context(), client, args[0], message, clientKey)
			if err != nil {
				return modelCallError(err)
			}
			r := resp.RunChatTurn
			if r == nil {
				return noResult()
			}
			dto := turnDTO{TurnID: r.TurnId, State: string(r.State), Replayed: r.Replayed,
				AssistantMessageID: r.AssistantMessageId, ErrorCode: r.ErrorCode}
			if v := r.Response; v != nil {
				dto.Response = &turnResponseDTO{ChatEnded: v.ChatEnded, ConversationCompleted: v.ConversationCompleted,
					ConversationHandoff: v.ConversationHandoff, DetourReturned: v.DetourReturned, DisplayMessage: v.DisplayMessage,
					NewStageName: v.NewStageName, OffTrackReason: v.OffTrackReason, OnTrack: v.OnTrack,
					RejectedNextStage: v.RejectedNextStage, RoutingSkipped: v.RoutingSkipped, StageTransitioned: v.StageTransitioned}
			}
			if err := output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error { return writeTurn(w, dto) }); err != nil {
				return err
			}
			return stateExit(dto.State)
		},
	}
	cmd.Flags().StringVar(&message, "message", "", "the user message, sent as given (required; the server judges it)")
	cmd.Flags().StringVar(&clientKey, "client-key", "", "your key for this turn, 1-200 characters (required; reuse it only to recover this turn)")
	_ = cmd.MarkFlagRequired("message")
	_ = cmd.MarkFlagRequired("client-key")
	return cmd
}

func newCmdJudge(f *cmdutil.Factory) *cobra.Command {
	var messageID, criterion, clientKey string
	cmd := &cobra.Command{
		Use:   "judge <chat-id> --message-id <id> --criterion <text> --client-key <key>",
		Short: "Have the server score one assistant reply against a criterion",
		Long: `Have the server judge one assistant reply of a chatbot chat against a criterion,
with the chat's own AI config: one model call, which spends tokens.
--message-id is the id of the reply ("assistant message" in "chat turn"), not
its text. Everything is sent as given. <chat-id> is the chatbot chat's own id,
as for "chat turn". You need what a turn needs and you must also manage the
chat's Agent. The server decides who may judge: a chat or message you may not
use answers "chat not found".

"score: not evaluated" (--json evaluated: false, score: null) means the judge
gave no score. It is not a failed score.

THE CLIENT KEY. --client-key is yours to choose, 1 to 200 characters, one per
judgement. This command never makes one up and never retries. Run again with the
SAME key to recover a stored verdict with no second model call; a new key is a
new spend.

--json: {judgeId, state, replayed, evaluated, score, rationale, errorCode}.

` + exitHelp,
		Example: `  hadron chat judge chat_123 --message-id msg_456 --criterion "Answers the question asked" --client-key judge-1
  hadron chat judge chat_123 --message-id msg_456 --criterion "Is polite" --client-key judge-2 --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireUTF8(args[0], map[string]string{"--message-id": messageID, "--criterion": criterion, "--client-key": clientKey}); err != nil {
				return err
			}
			client, err := f.SlowGraphQLClient(modelCallTimeout)
			if err != nil {
				return err
			}
			resp, err := gen.JudgeChatReply(cmd.Context(), client, args[0], messageID, criterion, clientKey)
			if err != nil {
				return modelCallError(err)
			}
			r := resp.JudgeChatReply
			if r == nil {
				return noResult()
			}
			dto := judgeDTO{JudgeID: r.JudgeId, State: string(r.State), Replayed: r.Replayed,
				Evaluated: r.Evaluated, Score: r.Score, Rationale: r.Rationale, ErrorCode: r.ErrorCode}
			if err := output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error { return writeJudge(w, dto) }); err != nil {
				return err
			}
			return stateExit(dto.State)
		},
	}
	cmd.Flags().StringVar(&messageID, "message-id", "", "id of the assistant reply to judge (required)")
	cmd.Flags().StringVar(&criterion, "criterion", "", "what to judge the reply against (required; the server judges its length)")
	cmd.Flags().StringVar(&clientKey, "client-key", "", "your key for this judgement, 1-200 characters (required; reuse it only to recover it)")
	_ = cmd.MarkFlagRequired("message-id")
	_ = cmd.MarkFlagRequired("criterion")
	_ = cmd.MarkFlagRequired("client-key")
	return cmd
}

// exitHelp is the shared result-state exit contract of turn and judge.
const exitHelp = `EXIT CODES. The result is printed whatever its state, so the id is never lost:
APPLIED 0; FAILED or UNKNOWN 1 (UNKNOWN is never success: the model may have
answered); PENDING or RUNNING 5, meaning not finished yet (elsewhere 5 is a
state conflict). Refusals: not found 4, quota or rate limit 1. A request whose
answer never arrived is 7.`

// requireUTF8 refuses a value JSON could not carry unchanged: encoding would
// silently replace the bad bytes, and a changed client key is a new spend.
func requireUTF8(chatID string, flags map[string]string) error {
	if !utf8.ValidString(chatID) {
		return exitcode.Newf(exitcode.Usage, "<chat-id> is not valid UTF-8")
	}
	for _, name := range []string{"--message", "--message-id", "--criterion", "--client-key"} {
		if !utf8.ValidString(flags[name]) {
			return exitcode.Newf(exitcode.Usage, "%s is not valid UTF-8", name)
		}
	}
	return nil
}

// modelRefusal keeps the server's code and retry facts on the --json envelope.
type modelRefusal struct {
	error
	code  string
	retry map[string]any
}

func (e *modelRefusal) Unwrap() error                     { return e.error }
func (e *modelRefusal) ServerCode() string                { return e.code }
func (e *modelRefusal) RefusalExtensions() map[string]any { return e.retry }

func modelCallError(err error) error {
	// One sentence for every refusal of who may spend: never the server's
	// wording, so nothing can read as "exists but forbidden".
	if api.HasErrorCode(err, "CHAT_NOT_FOUND") {
		return &modelRefusal{error: exitcode.Newf(exitcode.NotFound, "chat not found"), code: "CHAT_NOT_FOUND"}
	}
	code := api.ServerCodeOf(err)
	if code == "" {
		return api.MapError(err)
	}
	return &modelRefusal{error: api.MapError(err), code: code, retry: api.RetryMetadata(err, code)}
}

func noResult() error {
	return exitcode.Newf(exitcode.Unavailable, "the server returned no result; the outcome is unknown — the same --client-key recovers a stored one")
}

// stateExit turns a returned state into the exit code, after the result is
// printed. A state this build does not know is never success.
func stateExit(state string) error {
	switch gen.ChatTurnState(state) {
	case gen.ChatTurnStateApplied:
		return nil
	case gen.ChatTurnStatePending, gen.ChatTurnStateRunning:
		return exitcode.Silent(exitcode.Conflict)
	}
	return exitcode.Silent(exitcode.Error)
}

func writeHead(w io.Writer, label, id, state string, replayed bool) error {
	yes := "no"
	if replayed {
		yes = "yes"
	}
	_, err := fmt.Fprintf(w, "%s: %s\nstate: %s\nreplayed: %s\n", label, output.SafeCell(id), output.SafeCell(state), yes)
	return err
}

func writeTurn(w io.Writer, d turnDTO) error {
	if err := writeHead(w, "turn", d.TurnID, d.State, d.Replayed); err != nil {
		return err
	}
	if d.AssistantMessageID != nil {
		if _, err := fmt.Fprintf(w, "assistant message: %s\n", output.SafeCell(*d.AssistantMessageID)); err != nil {
			return err
		}
	}
	if d.ErrorCode != nil {
		if _, err := fmt.Fprintf(w, "error code: %s\n", output.SafeCell(*d.ErrorCode)); err != nil {
			return err
		}
	}
	var err error
	switch {
	case d.Response != nil:
		_, err = fmt.Fprintf(w, "\n%s\n", output.SafeBlock(d.Response.DisplayMessage, math.MaxInt, ""))
	case gen.ChatTurnState(d.State) == gen.ChatTurnStateApplied:
		_, err = fmt.Fprintln(w, "reply: not returned")
	}
	return err
}

func writeJudge(w io.Writer, d judgeDTO) error {
	if err := writeHead(w, "judge", d.JudgeID, d.State, d.Replayed); err != nil {
		return err
	}
	score := "not evaluated"
	if d.Evaluated && d.Score != nil {
		score = strconv.FormatFloat(*d.Score, 'f', -1, 64)
	}
	if _, err := fmt.Fprintf(w, "score: %s\n", score); err != nil {
		return err
	}
	if d.ErrorCode != nil {
		if _, err := fmt.Fprintf(w, "error code: %s\n", output.SafeCell(*d.ErrorCode)); err != nil {
			return err
		}
	}
	if d.Rationale != nil {
		if _, err := fmt.Fprintf(w, "rationale:\n%s\n", output.SafeBlock(*d.Rationale, math.MaxInt, "")); err != nil {
			return err
		}
	}
	return nil
}
