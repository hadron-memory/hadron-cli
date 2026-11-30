// Package terminalprobe holds the read-probe output contracts of
// `hadron orca terminal input|last-turn|context|model-family` (cli#1390):
// terminal-input@1, terminal-last-turn@1, terminal-context@1 and
// terminal-model-family@1.
//
// As with terminal-status@1 (package terminalstatus), nothing here knows about
// Orca: another terminal environment could ship its own command emitting the
// same contracts. Each contract reports only what the terminal positively
// shows. A fact the screen does not show is a typed unknown with a Reason,
// never a guess.
package terminalprobe

import "time"

// Contract names. The version moves only with an incompatible change.
const (
	InputContract       = "terminal-input@1"
	LastTurnContract    = "terminal-last-turn@1"
	ContextContract     = "terminal-context@1"
	ModelFamilyContract = "terminal-model-family@1"
	// ContextResetContract is `terminal context reset`'s receipt, the one
	// command here that types into a terminal.
	ContextResetContract = "terminal-context-reset@1"
)

// Reason is why a probe answered unknown, or why a context reset refused. It is null whenever the probe
// answered.
type Reason string

const (
	// NoAgent: the terminal is not connected.
	NoAgent Reason = "no_agent"
	// NoScreen: the terminal environment gave no rendered screen.
	NoScreen Reason = "no_screen"
	// BareShell: the terminal shows a shell prompt, no agent.
	BareShell Reason = "bare_shell"
	// MultipleTerminals: more than one agent terminal is bound to the worker,
	// so no single terminal can be read.
	MultipleTerminals Reason = "multiple_terminals"
	// Unrecognized: the screen is not one the probe recognizes (also the
	// fail-closed answer when two signals disagree).
	Unrecognized Reason = "unrecognized"
	// RateLimited: the agent shows a usage-limit screen, which hides the fact.
	RateLimited Reason = "rate_limited"
	// MenuOrQuestion: a menu or question covers the screen and hides the fact.
	MenuOrQuestion Reason = "menu_or_question"
	// NotShown: the screen is recognized, but it does not draw this fact now
	// (no finished-turn stamp, no context figure, no model name).
	NotShown Reason = "not_shown"
)

// The reasons only a context reset refuses with, beside the ones above.
const (
	// Busy: a turn is running.
	Busy Reason = "busy"
	// Draft: text sits in the prompt box.
	Draft Reason = "draft"
	// TerminalChanged: between the check and the send the terminal went
	// away, or Orca named another process behind it, or the identity that
	// would prove it unchanged was missing.
	TerminalChanged Reason = "terminal_changed"
)

// ResetReasons is the closed list a context reset refuses with.
var ResetReasons = []Reason{Busy, Draft, MenuOrQuestion, RateLimited, NoAgent, NoScreen, BareShell, MultipleTerminals, Unrecognized, TerminalChanged}

// Reasons is the closed list, in documentation order.
var Reasons = []Reason{NoAgent, NoScreen, BareShell, MultipleTerminals, Unrecognized, RateLimited, MenuOrQuestion, NotShown}

// Input is what sits in the agent's prompt box.
type Input string

const (
	InputEmpty   Input = "empty"
	InputDraft   Input = "draft"
	InputMenu    Input = "menu"
	InputUnknown Input = "unknown"
)

// InputResult is terminal-input@1. Text is the typed text for a draft whose
// text the screen shows, and null otherwise.
type InputResult struct {
	Contract  string    `json:"contract"`
	Worker    *string   `json:"worker"`
	Terminal  *string   `json:"terminal"`
	Input     Input     `json:"input"`
	Text      *string   `json:"text"`
	Reason    *Reason   `json:"reason"`
	CheckedAt time.Time `json:"checkedAt"`
}

// Turn is the state of the agent's latest turn.
type Turn string

const (
	TurnRunning  Turn = "running"
	TurnFinished Turn = "finished"
	TurnUnknown  Turn = "unknown"
)

// LastTurnResult is terminal-last-turn@1. EndedAt and DurationSeconds are set
// only for a finished turn whose stamp the screen shows.
type LastTurnResult struct {
	Contract        string     `json:"contract"`
	Worker          *string    `json:"worker"`
	Terminal        *string    `json:"terminal"`
	Turn            Turn       `json:"turn"`
	EndedAt         *time.Time `json:"endedAt"`
	DurationSeconds *int       `json:"durationSeconds"`
	Reason          *Reason    `json:"reason"`
	CheckedAt       time.Time  `json:"checkedAt"`
}

// ContextResult is terminal-context@1. PercentLeft and Measure are both set,
// or both null: a figure is never reported without what it measures.
type ContextResult struct {
	Contract    string    `json:"contract"`
	Worker      *string   `json:"worker"`
	Terminal    *string   `json:"terminal"`
	PercentLeft *int      `json:"percentLeft"`
	Measure     *string   `json:"measure"`
	Reason      *Reason   `json:"reason"`
	CheckedAt   time.Time `json:"checkedAt"`
}

// ModelFamilyResult is terminal-model-family@1. Agent is the harness the
// screen shows (claude-code or codex); Model the model name it draws; Family
// the team's family for it (claude, codex, glm or kimi). Any of the three is
// null when not shown; Reason is set when Family is null.
type ModelFamilyResult struct {
	Contract  string    `json:"contract"`
	Worker    *string   `json:"worker"`
	Terminal  *string   `json:"terminal"`
	Agent     *string   `json:"agent"`
	Family    *string   `json:"family"`
	Model     *string   `json:"model"`
	Reason    *Reason   `json:"reason"`
	CheckedAt time.Time `json:"checkedAt"`
}

// Agent names.
const (
	AgentClaudeCode = "claude-code"
	AgentCodex      = "codex"
)

// ResetOutcome is what a context reset did.
type ResetOutcome string

const (
	// ResetSent: the clear command was typed and Orca accepted it. It says
	// the keystrokes landed, not what the agent did with them.
	ResetSent ResetOutcome = "sent"
	// ResetRefused: nothing was typed (see reason).
	ResetRefused ResetOutcome = "refused"
	// ResetSendFailed: every check passed and Orca did not accept the send.
	ResetSendFailed ResetOutcome = "send_failed"
)

// ContextResetResult is terminal-context-reset@1. Command is the clear
// command for the agent shown ("/clear" for Claude Code, "/new" for Codex),
// null when none was chosen.
type ContextResetResult struct {
	Contract  string       `json:"contract"`
	Worker    *string      `json:"worker"`
	Terminal  *string      `json:"terminal"`
	Result    ResetOutcome `json:"result"`
	Command   *string      `json:"command"`
	Reason    *Reason      `json:"reason"`
	CheckedAt time.Time    `json:"checkedAt"`
}
