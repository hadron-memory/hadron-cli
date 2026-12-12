package team

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Khan/genqlient/graphql"
	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/delivery"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/guardedpush"
	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
	"github.com/hadron-memory/hadron-cli/internal/output"
	"github.com/spf13/cobra"
)

// The runner has no retry. Do not use orcaterm.Client.Send: it may retry an ambiguous send.
var pushRunner = func() orcaterm.Runner { return orcaterm.Exec("orca", 5*time.Second) }

func newCmdTeamPush(f *cmdutil.Factory) *cobra.Command {
	var text, file string
	var seq int
	o := guardedpush.Defaults()
	cmd := &cobra.Command{Use: "push <worker> (--text <message> | --message-file <path>)", Short: "Send once through a guarded agent composer", Long: `Send one message directly to another worker's terminal, typed into its input box.
<worker> is the recipient's name, URN or id. It works only from a worktree with an
open worker-session binding, and only when the recipient has exactly one
connected, writable local terminal for the same App, server and session, running
an interface the command positively recognizes (Claude or Codex). A busy
terminal is waited for; one it cannot identify is left untouched.

When the recipient's input is empty and idle, the message is sent promptly. If a
draft is being typed, the command waits at least 30s and the draft must stay
byte-for-byte unchanged for at least 30s (overlapping intervals, not their sum).
The captured draft is then cleared and re-sent once, labelled as unfinished and
not submitted by the author, in the SAME input as your message. If the command
cannot prove how to clear that interface, it holds and sends nothing. It needs
fresh on-screen evidence that this attempt's turn started; an accepted send
receipt alone is not confirmation. It never resends and never presses Enter again.

Exit codes specific to push: 0 sent; 9 sent with a draft included (SUCCESS, NEVER
RETRY); 10 held, terminal busy; 11 held, terminal state unknown (both send
nothing); 12 unconfirmed (the input may have been changed, DO NOT RETRY). Other
errors keep their usual codes. JSON carries only outcome, phase, reason,
recipient, seq and draftIncluded.

Timing defaults: total wait before sending 120s, draft wait 30s, unchanged-draft
interval 30s (not below 30s), confirmation 10s, poll 250ms. Every duration must
be positive and at most 24h. --seq only labels the message with a chat sequence
number: it posts nothing and marks nothing. Prefer --message-file for sensitive
text, because --text is visible in the process list. No input, screen or draft
text is logged or stored.

Limits: the lock serializes only this command's own attempts, and the terminal
host (Orca) has no atomic conditional send, so a person or another tool typing at
the same moment can race the final read and the send. A captured draft is held in
memory only, so killing the process can lose it.`, Example: `  hadron team push Iris --message-file ./note.txt
  hadron team push Iris --text "Please check the team chat" --wait-timeout 5m`, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if !o.Validate() || seq < 0 {
			return exitcode.Newf(exitcode.Usage, "invalid push timing or seq (stability must be at least 30s)")
		}
		if cmd.Flags().Changed("text") == cmd.Flags().Changed("message-file") {
			return exitcode.Newf(exitcode.Usage, "choose exactly one of --text or --message-file")
		}
		started := time.Now()
		parent := cmd.Context()
		preCtx, cancelPre := context.WithTimeout(parent, o.Wait)
		defer cancelPre()
		message := text
		if file != "" {
			rd, err := os.Open(file)
			if err != nil {
				return exitcode.Newf(exitcode.Usage, "message file unavailable")
			}
			defer func() { _ = rd.Close() }()
			info, err := rd.Stat()
			if err != nil || !info.Mode().IsRegular() {
				return exitcode.Newf(exitcode.Usage, "message file must be a regular file")
			}
			b, err := io.ReadAll(io.LimitReader(rd, orcaterm.MaxSendTextBytes+1))
			if err != nil {
				return exitcode.Newf(exitcode.Usage, "message file unreadable")
			}
			message = string(b)
		}
		if message == "" || len(message) > orcaterm.MaxSendTextBytes {
			return exitcode.Newf(exitcode.Usage, "message empty or too large")
		}
		b, _, err := readBindingFile(preCtx)
		if err != nil || b == nil || b.WorkerID == "" || b.SessionID == "" || b.AppID == "" || !pushServerMatches(f, b) {
			return exitcode.Newf(exitcode.Usage, "push needs a matching worker-session binding")
		}
		client, err := f.GraphQLClient()
		if err != nil {
			return exitcode.Newf(exitcode.AuthRequired, "push credentials unavailable")
		}
		if !pushSession(preCtx, client, b) {
			return exitcode.Newf(exitcode.Usage, "push sender session unavailable or ended")
		}
		sender, err := gen.GetWorker(preCtx, client, b.WorkerID)
		if err != nil || sender.Worker == nil || sender.Worker.Id != b.WorkerID || sender.Worker.RetiredAt != nil || sender.Worker.AppId != b.AppID {
			return exitcode.Newf(exitcode.Usage, "push sender identity unavailable")
		}
		app, err := resolveTeamApp(preCtx, f, b)
		if err != nil {
			return exitcode.Newf(exitcode.Usage, "push App unavailable")
		}
		w, err := resolveWorker(preCtx, client, app, args[0])
		if err != nil || w.Id == "" || w.AppId != b.AppID || w.RetiredAt != nil {
			return exitcode.Newf(exitcode.NotFound, "push recipient unavailable in sender App")
		}
		nonce := make([]byte, 8)
		if _, err = rand.Read(nonce); err != nil {
			return exitcode.Newf(exitcode.Error, "push attempt unavailable")
		}
		runner := pushRunner()
		a := &pushTerminal{run: runner, verify: func(ctx context.Context, path, family string) (string, error) {
			target, err := pushBinding(ctx, path)
			if err != nil || target.WorkerID != w.Id {
				return "", errPushUnknown
			}
			if target.AppID != b.AppID || target.SessionID == "" || !pushServerMatches(f, target) || !pushSessionFamily(ctx, client, target, family) {
				return "", errPushUnknown
			}
			return target.SessionID, nil
		}}
		cfg, err := os.UserCacheDir()
		if err != nil {
			return exitcode.Newf(exitcode.Error, "push lock directory unavailable")
		}
		e := guardedpush.Engine{Now: time.Now, Sleep: func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		}, Observe: func(ctx context.Context) (guardedpush.Frame, error) {
			if !pushSenderCurrent(ctx, client, f, b) {
				return guardedpush.Frame{}, errPushUnknown
			}
			return a.observe(ctx)
		}, Clear: a.clear, Submit: a.submit, Locked: func(id string, work func(func() bool) guardedpush.Result) guardedpush.Result {
			var r guardedpush.Result
			sum := sha256.Sum256([]byte(strings.SplitN(id, "\x00", 2)[0]))
			err := delivery.WithWorkerLock(filepath.Join(cfg, "hadron", "team-push"), hex.EncodeToString(sum[:]), func(owned func() bool) error { r = work(owned); return nil })
			if err != nil {
				return guardedpush.Result{Outcome: guardedpush.HeldBusy, Phase: "preflight", Reason: "locked"}
			}
			return r
		}}
		var r guardedpush.Result
		remaining := o.Wait - time.Since(started)
		if remaining <= 0 || preCtx.Err() != nil {
			r = guardedpush.Result{Outcome: guardedpush.HeldBusy, Phase: "preflight", Reason: "deadline-or-cancelled"}
		} else {
			o.Wait = remaining
			// Poll is bounded by the remaining budget without weakening draft stability.
			if o.Poll > o.Wait {
				o.Poll = o.Wait
			}
			r = e.Run(parent, guardedpush.Request{Sender: sender.Worker.Name, Message: message, Attempt: hex.EncodeToString(nonce), Seq: seq}, o)
		}
		dto := struct {
			guardedpush.Result
			Recipient string `json:"recipient"`
			Seq       *int   `json:"seq"`
		}{Result: r, Recipient: w.Id}
		if cmd.Flags().Changed("seq") {
			dto.Seq = &seq
		}
		if err := output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
			_, err := fmt.Fprintf(w, "%s to %s in App %s (from sender binding; %s: %s)\n", r.Outcome, dto.Recipient, b.AppID, r.Phase, r.Reason)
			return err
		}); err != nil {
			if r.Outcome == guardedpush.Sent || r.Outcome == guardedpush.SentWithDraft || r.Outcome == guardedpush.Unconfirmed {
				return exitcode.Newf(12, "push receipt output failed; outcome unconfirmed; do not retry")
			}
			return exitcode.Newf(exitcode.Error, "push receipt output failed; no composer input")
		}
		if code := pushOutcomeExit(r.Outcome); code != 0 {
			return exitcode.Silent(code)
		}
		return nil
	}}
	cmd.Flags().StringVar(&text, "text", "", "message (argv-visible; prefer --message-file)")
	cmd.Flags().StringVar(&file, "message-file", "", "UTF-8 message file")
	cmd.Flags().IntVar(&seq, "seq", 0, "optional chat sequence label only")
	cmd.Flags().DurationVar(&o.Wait, "wait-timeout", o.Wait, "total pre-send wait")
	cmd.Flags().DurationVar(&o.DraftWait, "draft-wait", o.DraftWait, "minimum observed draft wait")
	cmd.Flags().DurationVar(&o.Stable, "draft-stable-for", o.Stable, "unchanged draft interval (minimum 30s)")
	cmd.Flags().DurationVar(&o.Confirm, "confirm-timeout", o.Confirm, "fresh screen confirmation deadline")
	cmd.Flags().DurationVar(&o.Poll, "poll-interval", o.Poll, "observation interval")
	return cmd
}

var errPushUnknown = errors.New("push observation unavailable")

func pushSession(ctx context.Context, c graphql.Client, b *binding) bool {
	r, err := gen.GetTeamSession(ctx, c, b.SessionID)
	return err == nil && r.Session != nil && r.Session.Id == b.SessionID && r.Session.WorkerId != nil && *r.Session.WorkerId == b.WorkerID && r.Session.EndedAt == nil && pushExactSessionLive(ctx, c, b)
}
func pushBinding(ctx context.Context, dir string) (*binding, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, errPushUnknown
	}
	raw, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		return nil, errPushUnknown
	}
	data, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(raw)), bindingFileName))
	if err != nil {
		return nil, errPushUnknown
	}
	var b binding
	if json.Unmarshal(data, &b) != nil {
		return nil, errPushUnknown
	}
	return &b, nil
}

// Terminal metadata and binding/session authority are freshly read on EVERY observation.
// Missing booleans, malformed drafts and ambiguous candidates never prove permission to type.
type pushTerminal struct {
	run    orcaterm.Runner
	verify func(context.Context, string, string) (string, error)
	handle string
	now    func() time.Time // the clock; nil is time.Now
}

func (a *pushTerminal) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *pushTerminal) observe(ctx context.Context) (guardedpush.Frame, error) {
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			Terminals []struct {
				Handle, WorktreePath string
				AgentIdentity        *string
				Connected, Writable  *bool
			} `json:"terminals"`
		} `json:"result"`
	}
	res := a.run(ctx, []string{"terminal", "list", "--json"})
	if res.Code != 0 || json.Unmarshal([]byte(res.Stdout), &env) != nil || !env.OK {
		return guardedpush.Frame{}, errPushUnknown
	}
	var f guardedpush.Frame
	count := 0
	for _, t := range env.Result.Terminals {
		if t.AgentIdentity == nil || *t.AgentIdentity == "" {
			continue
		}
		session, err := a.verify(ctx, t.WorktreePath, *t.AgentIdentity)
		if err != nil {
			continue
		}
		count++
		if count > 1 || t.Handle == "" || t.Connected == nil || t.Writable == nil || !*t.Connected || !*t.Writable {
			return guardedpush.Frame{}, errPushUnknown
		}
		var screen struct {
			OK     bool `json:"ok"`
			Result struct {
				Terminal *struct {
					Source string          `json:"source"`
					Tail   []string        `json:"tail"`
					Draft  json.RawMessage `json:"draft"`
				} `json:"terminal"`
			} `json:"result"`
		}
		r := a.run(ctx, []string{"terminal", "read", "--terminal", t.Handle, "--screen", "--json"})
		if r.Code != 0 || !utf8.ValidString(r.Stdout) || json.Unmarshal([]byte(r.Stdout), &screen) != nil || !screen.OK || screen.Result.Terminal == nil {
			return guardedpush.Frame{}, errPushUnknown
		}
		sc := screen.Result.Terminal
		if sc.Source != "screen" || sc.Tail == nil {
			return guardedpush.Frame{}, errPushUnknown
		}
		family := orcaterm.ScreenAgentFamily(&orcaterm.Screen{Source: sc.Source, Tail: sc.Tail})
		if family != *t.AgentIdentity || (family != "claude" && family != "codex") {
			return guardedpush.Frame{}, errPushUnknown
		}
		var draft string
		if len(sc.Draft) > 0 && string(sc.Draft) != "null" && json.Unmarshal(sc.Draft, &draft) != nil {
			return guardedpush.Frame{}, errPushUnknown
		}
		if strings.ContainsRune(draft, utf8.RuneError) {
			return guardedpush.Frame{}, errPushUnknown
		}
		// A lifted usage limit's placeholder (cli#3406) and the resend hint under
		// a harness 529 (cli#3750) are no draft. The idle proof reads the draft
		// Orca reported, before the lift: the 529 reading is keyed on it (cli#3756).
		now := a.clock()
		reported := draft
		if orcaterm.LiftedPlaceholderDraft(sc.Tail, draft, family, now) {
			draft = ""
		}
		state := guardedpush.Unknown
		live, _ := orcaterm.IdleProofAt(&orcaterm.Screen{Source: sc.Source, Tail: sc.Tail, Draft: reported}, family, now)
		if live == orcaterm.Idle {
			state = guardedpush.Idle
		}
		if live == orcaterm.Busy {
			state = guardedpush.Busy
		}
		composer, _ := orcaterm.ReadComposer(&orcaterm.Screen{Source: sc.Source, Tail: sc.Tail, Draft: draft}, family)
		f = guardedpush.Frame{Identity: t.Handle + "\x00" + t.WorktreePath + "\x00" + session, Family: family, Draft: draft, Screen: strings.Join(sc.Tail, "\n"), State: state, Empty: draft == "" && composer == orcaterm.ComposerEmpty}
		a.handle = t.Handle
	}
	if count != 1 {
		return guardedpush.Frame{}, errPushUnknown
	}
	return f, nil
}
func (a *pushTerminal) send(ctx context.Context, text string, enter bool) error {
	args := []string{"terminal", "send", "--terminal", a.handle, "--text", text}
	if enter {
		args = append(args, "--enter")
	}
	args = append(args, "--json")
	r := a.run(ctx, args)
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			Send struct {
				Accepted bool `json:"accepted"`
			} `json:"send"`
		} `json:"result"`
	}
	if r.Code != 0 || json.Unmarshal([]byte(r.Stdout), &env) != nil || !env.OK || !env.Result.Send.Accepted {
		return errPushUnknown
	}
	return nil
}
func (a *pushTerminal) clear(ctx context.Context, draft string) error {
	return a.send(ctx, delivery.ClearKeys(draft), false)
}
func (a *pushTerminal) submit(ctx context.Context, text string) error { return a.send(ctx, text, true) }

// Push never accepts the legacy empty-server binding fallback used by observational commands.
func pushServerMatches(f *cmdutil.Factory, b *binding) bool {
	server, err := f.Server()
	return err == nil && server != "" && b != nil && b.Server != "" && api.Endpoint(server) == api.Endpoint(b.Server)
}

func pushSessionFamily(ctx context.Context, c graphql.Client, b *binding, family string) bool {
	r, err := gen.GetTeamSession(ctx, c, b.SessionID)
	if err != nil || r.Session == nil || r.Session.Id != b.SessionID || r.Session.WorkerId == nil || *r.Session.WorkerId != b.WorkerID || r.Session.EndedAt != nil || r.Session.Tool == nil {
		return false
	}
	tool := *r.Session.Tool
	return ((family == "claude" && (tool == "claude-code" || tool == "claude")) || (family == "codex" && tool == "codex")) && pushExactSessionLive(ctx, c, b)
}

func pushOutcomeExit(k guardedpush.Outcome) int {
	switch k {
	case guardedpush.Sent:
		return 0
	case guardedpush.SentWithDraft:
		return 9
	case guardedpush.HeldBusy:
		return 10
	case guardedpush.HeldUnknown:
		return 11
	default:
		return 12
	}
}

// Open is not live. The provider judges this exact immutable session id; no
// Worker.hasLiveSession, guessed timestamp or old-server fallback authorizes input.
func pushExactSessionLive(ctx context.Context, c graphql.Client, b *binding) bool {
	r, err := gen.GetBoundSessionLiveness(ctx, c, b.SessionID)
	return err == nil && r.Session != nil && r.Session.Id == b.SessionID && r.Session.EndedAt == nil && r.Session.IsLive
}

// Waiting may outlive the initial sender proof. Every fresh observation, hence
// every pre-clear/pre-submit check, also revalidates its unchanged binding/live session.
func pushSenderCurrent(ctx context.Context, c graphql.Client, f *cmdutil.Factory, original *binding) bool {
	current, _, err := readBindingFile(ctx)
	return err == nil && current != nil && current.WorkerID == original.WorkerID && current.SessionID == original.SessionID && current.AppID == original.AppID && pushServerMatches(f, current) && pushSession(ctx, c, current)
}
