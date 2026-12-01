package orcaterm

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
)

// Terminal is one `orca terminal list` row.
type Terminal struct {
	Handle        string  `json:"handle"`
	WorktreePath  string  `json:"worktreePath"`
	AgentIdentity *string `json:"agentIdentity"`
	Connected     bool    `json:"connected"`
	Writable      bool    `json:"writable"`
	// TabID names the tab a terminal pane sits in; a tab's title is shared
	// by its panes (#2027: empty when Orca says none — tabs cannot then be
	// counted, and no tab is ever closed). Title is the tab's current
	// title, as the list reports it (#2017).
	TabID string `json:"tabId"`
	Title string `json:"title"`
	// LastOutputAt is Orca's last-output stamp for the terminal as the list
	// printed it (a number of milliseconds, kept as its text), "" when the
	// row has none. Equal stamps mean no new output between two lists
	// (#2181); a missing one proves nothing.
	LastOutputAt string `json:"-"`
	// IncarnationID is Orca's id for the process the terminal runs now, ""
	// when the row has none. A changed id is a different process behind the
	// same handle (cli#1390: context reset re-checks it before it types).
	IncarnationID string `json:"incarnationId"`
}

// UnmarshalJSON reads Orca's row with router.ts's defaults: connected and
// writable count unless explicitly false.
func (t *Terminal) UnmarshalJSON(b []byte) error {
	var raw struct {
		Handle        string          `json:"handle"`
		WorktreePath  string          `json:"worktreePath"`
		AgentIdentity *string         `json:"agentIdentity"`
		Connected     *bool           `json:"connected"`
		Writable      *bool           `json:"writable"`
		TabID         string          `json:"tabId"`
		Title         string          `json:"title"`
		LastOutputAt  json.RawMessage `json:"lastOutputAt"`
		IncarnationID string          `json:"incarnationId"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*t = Terminal{Handle: raw.Handle, WorktreePath: raw.WorktreePath, AgentIdentity: raw.AgentIdentity,
		Connected: raw.Connected == nil || *raw.Connected, Writable: raw.Writable == nil || *raw.Writable,
		TabID: raw.TabID, Title: raw.Title, LastOutputAt: stampText(raw.LastOutputAt), IncarnationID: raw.IncarnationID}
	return nil
}

// stampText is a lastOutputAt as text: a JSON number or string, "" for
// anything else (null, absent, an object), which proves nothing.
func stampText(raw json.RawMessage) string {
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

// Identity is the agent Orca says runs in the terminal, or "".
func (t Terminal) Identity() string {
	if t.AgentIdentity == nil {
		return ""
	}
	return *t.AgentIdentity
}

// envelope is Orca's `--json` envelope. Error is read for its code only: an
// error's message may quote input, and nothing here repeats input.
type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code string `json:"code"`
	} `json:"error"`
}

func parse(res Result) (envelope, bool) {
	var env envelope
	if json.Unmarshal([]byte(res.Stdout), &env) != nil {
		return env, false
	}
	return env, true
}

// ErrOrca is a failed or unparsable `orca` call. Its text is a code, never
// Orca's output.
var ErrOrca = errors.New("orca call failed")

// ErrMalformedList is `orca terminal list` answering ok with a payload the
// reader cannot trust: an unparsable result, a missing terminal array or a
// row without a handle. It is ErrOrca to errors.Is, so every existing caller
// keeps failing closed; the filter report uses it to tell a malformed answer
// (a failed scan) from an Orca that never answered or refused (the off-Orca
// refusal, cli#2483 F12).
var ErrMalformedList = malformedListError{}

type malformedListError struct{}

func (malformedListError) Error() string { return "orca terminal list malformed" }
func (malformedListError) Unwrap() error { return ErrOrca }

// Client makes the four terminal calls through a guarded runner.
type Client struct {
	run                  Runner
	requireTerminalArray bool
}

// NewClient wraps run in Guard.
func NewClient(run Runner) *Client { return &Client{run: Guard(run)} }

// NewSweepClient wraps run in SweepGuard: the team health sweep's client,
// whose close verb delivery's Guard refuses on purpose (#2027).
func NewSweepClient(run Runner) *Client { return &Client{run: SweepGuard(run)} }

// List is every live terminal, looked up fresh: delivery never caches one.
// The list says when it is not the whole roster (truncated, totalCount): it
// is then read once more with every row asked for, and a list that is still
// short fails closed. A truncated list is never a roster, so a terminal it
// lacks is never "gone" (#2181).
func (c *Client) List(ctx context.Context) ([]Terminal, error) {
	terms, total, short, err := c.listCall(ctx, nil)
	if err != nil || !short {
		return terms, err
	}
	terms, _, short, err = c.listCall(ctx, []string{"--limit", strconv.Itoa(max(total, len(terms)))})
	if err != nil || short {
		return nil, ErrOrca
	}
	return terms, nil
}

func (c *Client) listCall(ctx context.Context, extra []string) (terms []Terminal, total int, short bool, err error) {
	argv := append([]string{"terminal", "list"}, extra...)
	env, ok := parse(c.run(ctx, append(argv, "--json")))
	if !ok || !env.OK {
		return nil, 0, false, ErrOrca
	}
	var result struct {
		Terminals  []Terminal `json:"terminals"`
		TotalCount int        `json:"totalCount"`
		Truncated  bool       `json:"truncated"`
	}
	if json.Unmarshal(env.Result, &result) != nil || (c.requireTerminalArray && result.Terminals == nil) {
		return nil, 0, false, ErrMalformedList
	}
	if c.requireTerminalArray {
		for _, t := range result.Terminals {
			if t.Handle == "" {
				return nil, 0, false, ErrMalformedList
			}
		}
	}
	// Short is either signal: Orca says so, or it declares a total it did not
	// return. A payload with no total (0) is judged by `truncated` alone.
	short = result.Truncated || (result.TotalCount > 0 && len(result.Terminals) < result.TotalCount)
	return result.Terminals, result.TotalCount, short, nil
}

// SourceScreen and SourceScreenUnavailable are Orca's own `source` values on a
// screen read, copied verbatim from its JSON: a full rendered frame, and "no
// rendered screen was available, so this is accumulated output" (cli#2677).
const (
	SourceScreen            = "screen"
	SourceScreenUnavailable = "screen-unavailable"
)

// Screen is one `orca terminal read --screen` result: the rendered tail, the
// optional draft field, and the source (only "screen" is a full frame).
// Draft is held only to be tested; it is never logged or reported.
type Screen struct {
	Source string
	Tail   []string
	Draft  string
}

func (sc *Screen) usable() bool { return sc != nil && sc.Source == SourceScreen && sc.Tail != nil }

// ReadScreen is the terminal's rendered full-frame screen, or nil when
// unreadable.
func (c *Client) ReadScreen(ctx context.Context, handle string) *Screen {
	env, ok := parse(c.run(ctx, []string{"terminal", "read", "--terminal", handle, "--screen", "--json"}))
	if !ok || !env.OK {
		return nil
	}
	var result struct {
		Terminal *struct {
			Source string          `json:"source"`
			Tail   json.RawMessage `json:"tail"`
			Draft  json.RawMessage `json:"draft"`
		} `json:"terminal"`
	}
	if json.Unmarshal(env.Result, &result) != nil || result.Terminal == nil {
		return nil
	}
	sc := &Screen{Source: result.Terminal.Source}
	var tail []string
	if json.Unmarshal(result.Terminal.Tail, &tail) == nil && tail != nil {
		sc.Tail = tail
	}
	// Any present, non-null, non-"" draft is a draft, whatever its JSON type.
	if d := result.Terminal.Draft; len(d) > 0 && string(d) != "null" && string(d) != `""` {
		var s string
		if json.Unmarshal(d, &s) != nil {
			s = string(d)
		}
		sc.Draft = s
	}
	return sc
}

// CloseTab closes the whole tab the terminal lives in, and waits for Orca's
// durable persistence (`--tab`). Sweep-only (#2027): the caller has
// positively classified the tab a bare shell first, and re-read it
// immediately before, so nothing mid-turn is ever closed. The answer is
// acceptance only, never screen text.
func (c *Client) CloseTab(ctx context.Context, handle string) error {
	env, ok := parse(c.run(ctx, []string{"terminal", "close", "--terminal", handle, "--tab", "--json"}))
	if !ok || !env.OK {
		return ErrOrca
	}
	return nil
}

// Receipt is what a send established. It carries Orca's stages and an error
// code, never the text sent.
type Receipt struct {
	// Accepted is Orca's input acceptance.
	Accepted bool
	// TurnStarted is the strong delivery evidence: the agent began a turn.
	TurnStarted bool
	Stages      []string
	// ErrCode is Orca's error code when not accepted.
	ErrCode string
}

// SendOptions shape one send.
type SendOptions struct {
	// Interrupt sends as interrupt-style input. Only a batch that says so
	// (a halt, S6) sets it.
	Interrupt bool
	// EnterOnly submits what the composer already holds: no text is typed.
	EnterOnly bool
	// NoEnter types text without submitting it: a family's clearing
	// keystroke, never a message.
	NoEnter bool
}

// MaxSendTextBytes is the longest text Send can carry: it travels as one
// argv string (orca terminal send has no file or stdin input), and Linux
// caps one argument at MAX_ARG_STRLEN, 131,072 bytes with its NUL.
const MaxSendTextBytes = 131_072 - 1

// Send types text into the terminal and submits it. An observed send (text
// plus Enter, no interrupt) retries once, with Orca's durable request id,
// only after an ambiguous transport failure, as
// Orca prescribes: the id is bound to the payload and the terminal process,
// so a retry re-issues, never re-types. Nothing else ever retries a send.
func (c *Client) Send(ctx context.Context, handle, text string, o SendOptions) Receipt {
	argv := []string{"terminal", "send", "--terminal", handle}
	if !o.EnterOnly {
		argv = append(argv, "--text", text)
	}
	if !o.NoEnter {
		argv = append(argv, "--enter")
	}
	if o.Interrupt {
		argv = append(argv, "--interrupt")
	}
	// Orca observes submission, and offers a retry id, only for text plus
	// Enter without an interrupt; it refuses --wait-submit on any other send
	// (invalid_argument, scratch capture cli#907). Those sends carry no
	// stages, so the caller confirms by re-reading the screen.
	observed := !o.EnterOnly && !o.NoEnter && !o.Interrupt
	if observed {
		argv = append(argv, "--wait-submit", strconv.Itoa(SubmitWait))
	}
	argv = append(argv, "--json")
	rc, retryID := readReceipt(c.run(ctx, argv))
	if rc.Accepted || retryID == "" || !observed {
		return rc
	}
	rc, _ = readReceipt(c.run(ctx, append(argv, "--retry-request", retryID)))
	return rc
}

func readReceipt(res Result) (Receipt, string) {
	var raw struct {
		OK     bool `json:"ok"`
		Result struct {
			Send struct {
				Accepted bool `json:"accepted"`
				Prompt   struct {
					Stages []string `json:"stages"`
				} `json:"prompt"`
			} `json:"send"`
		} `json:"result"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(res.Stdout), &raw) != nil {
		return Receipt{ErrCode: "unparsable"}, ""
	}
	if raw.OK && raw.Result.Send.Accepted {
		stages := raw.Result.Send.Prompt.Stages
		return Receipt{Accepted: true, Stages: stages, TurnStarted: slices.Contains(stages, "turn_started")}, ""
	}
	var generic any
	_ = json.Unmarshal([]byte(res.Stdout), &generic)
	code := "unknown"
	if raw.Error != nil && raw.Error.Code != "" {
		code = raw.Error.Code
	}
	return Receipt{ErrCode: code}, findRequestID(generic)
}

// findRequestID is the first `requestId` anywhere in a receipt.
func findRequestID(node any) string {
	switch v := node.(type) {
	case []any:
		for _, e := range v {
			if id := findRequestID(e); id != "" {
				return id
			}
		}
	case map[string]any:
		if id, ok := v["requestId"].(string); ok {
			return id
		}
		for _, e := range v {
			if id := findRequestID(e); id != "" {
				return id
			}
		}
	}
	return ""
}

// RenameTab sets one terminal tab's title through run, which is the raw runner:
// the delivery Guard allows only the four delivery calls, and a rename is not
// one of them, so the title pass owns this single extra call. title must be
// non-empty (an empty title would reset the tab to its automatic one). It is
// passed as --title=<text> so a name starting with "-" is never read as a flag.
// The error is a code, never Orca's output.
func RenameTab(ctx context.Context, run Runner, handle, title string) error {
	if handle == "" || title == "" {
		return ErrOrca
	}
	env, ok := parse(run(ctx, []string{"terminal", "rename", "--terminal", handle, "--title=" + title, "--json"}))
	if !ok {
		return ErrOrca
	}
	if !env.OK {
		if env.Error != nil && env.Error.Code != "" {
			return &CodeError{Code: env.Error.Code}
		}
		return ErrOrca
	}
	return nil
}

// CodeError is a failed `orca` call that answered with an error code. It is
// ErrOrca to errors.Is and carries Orca's
// code, an opaque string from another system: callers pass it through, never
// branch on its value or list the values (cli#2040). Orca's message is never
// kept, since it may quote input. Compatibility is for errors.Is/errors.As
// only: a direct err == ErrOrca comparison no longer matches, so callers must
// use errors.Is (cli#2337: none compares directly; RenameTab's one caller reads
// the code with ErrorCode).
type CodeError struct{ Code string }

func (e *CodeError) Error() string { return ErrOrca.Error() }
func (e *CodeError) Unwrap() error { return ErrOrca }

// ErrorCode is the code Orca answered with, or "" when err carries none.
func ErrorCode(err error) string {
	var ce *CodeError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

// NewReadOnlyClient permits only terminal list/read, for report-only diagnostics.
func NewReadOnlyClient(run Runner) *Client {
	return &Client{run: guardFor(map[string]bool{"terminal list": true, "terminal read": true}, run), requireTerminalArray: true}
}
