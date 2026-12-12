package team

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/guardedpush"
	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
)

func pushIdle(family string) []string {
	name := "c30-restart"
	if family == "codex" {
		name = "x21-done"
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "orcaterm", "testdata", "scratch-2026-10-18", name+".json"))
	if err != nil {
		panic(err)
	}
	var env struct {
		Result struct {
			Terminal struct {
				Tail []string `json:"tail"`
			} `json:"terminal"`
		} `json:"result"`
	}
	if err = json.Unmarshal(raw, &env); err != nil {
		panic(err)
	}
	return env.Result.Terminal.Tail
}

func envelope(v any) orcaterm.Result {
	b, _ := json.Marshal(map[string]any{"ok": true, "result": v})
	return orcaterm.Result{Stdout: string(b)}
}
func TestPushAdapterRecognizedMetadataAndDraft(t *testing.T) {
	for _, family := range []string{"claude", "codex"} {
		t.Run(family, func(t *testing.T) {
			a := pushTerminal{verify: func(_ context.Context, path, _ string) (string, error) {
				if path != "/repo/iris" {
					return "", errors.New("no")
				}
				return "session", nil
			}, run: func(_ context.Context, args []string) orcaterm.Result {
				if args[1] == "list" {
					return envelope(map[string]any{"terminals": []any{map[string]any{"handle": "term", "worktreePath": "/repo/iris", "agentIdentity": family, "connected": true, "writable": true}}})
				}
				return envelope(map[string]any{"terminal": map[string]any{"source": "screen", "tail": pushIdle(family), "draft": ""}})
			}}
			f, err := a.observe(context.Background())
			if err != nil || f.State != guardedpush.Idle || !f.Empty || f.Family != family || !strings.Contains(f.Identity, "session") {
				t.Fatalf("%s %+v %v", family, f, err)
			}
		})
	}
}
func TestPushAdapterAmbiguityAndMalformedHold(t *testing.T) {
	for _, mode := range []string{"duplicate", "disconnected", "missing-writable", "malformed-draft", "unknown-screen", "wrong-interface", "wrong-binding", "source-tail", "read-error", "list-error"} {
		t.Run(mode, func(t *testing.T) {
			row := map[string]any{"handle": "term", "worktreePath": "/repo/iris", "agentIdentity": "claude", "connected": true, "writable": true}
			rows := []any{row}
			if mode == "duplicate" {
				rows = append(rows, row)
			}
			if mode == "disconnected" {
				row["connected"] = false
			}
			if mode == "missing-writable" {
				delete(row, "writable")
			}
			if mode == "wrong-interface" {
				row["agentIdentity"] = "codex"
			}
			a := pushTerminal{verify: func(context.Context, string, string) (string, error) {
				if mode == "wrong-binding" {
					return "", errors.New("PRIVATE-BINDING")
				}
				return "session", nil
			}, run: func(_ context.Context, args []string) orcaterm.Result {
				if args[1] == "list" {
					if mode == "list-error" {
						return orcaterm.Result{Code: 1, Stderr: "SECRET"}
					}
					return envelope(map[string]any{"terminals": rows})
				}
				s := map[string]any{"source": "screen", "tail": pushIdle("claude"), "draft": ""}
				switch mode {
				case "malformed-draft":
					s["draft"] = true
				case "null-draft":
					s["draft"] = nil
				case "missing-draft":
					delete(s, "draft")
				case "source-tail":
					s["source"] = "tail"
				case "unknown-screen":
					s["tail"] = []string{"arbitrary unknown screen"}
				case "read-error":
					return orcaterm.Result{Code: 1, Stdout: "SECRET"}
				}
				return envelope(map[string]any{"terminal": s})
			}}
			f, err := a.observe(context.Background())
			if err == nil && f.State != guardedpush.Unknown {
				t.Fatalf("unsafe proof %+v", f)
			}
		})
	}
}
func TestPushAdapterClearAndSubmitAreSingleCallsWithoutRetry(t *testing.T) {
	for _, family := range []string{"claude", "codex"} {
		t.Run(family, func(t *testing.T) {
			var calls [][]string
			a := pushTerminal{handle: "term", run: func(_ context.Context, args []string) orcaterm.Result {
				calls = append(calls, args)
				return envelope(map[string]any{"send": map[string]any{"accepted": true, "prompt": map[string]any{"requestId": "never-retry", "stages": []string{"turn_started"}}}})
			}}
			if err := a.clear(context.Background(), "unfinished 🐋\nline"); err != nil {
				t.Fatal(err)
			}
			if err := a.submit(context.Background(), "PAYLOAD"); err != nil {
				t.Fatal(err)
			}
			if len(calls) != 2 {
				t.Fatal("repeated send")
			}
			for i, args := range calls {
				hasEnter := false
				for _, s := range args {
					if s == "--enter" {
						hasEnter = true
					}
					if s == "--retry-request" || s == "--wait-submit" || s == "--interrupt" {
						t.Fatalf("unexpected semantics %s", s)
					}
					if strings.ContainsAny(s, "\x03\x15\x1b") {
						t.Fatal("destructive clear")
					}
				}
				if hasEnter != (i == 1) {
					t.Fatal("clear submitted or submit missing enter")
				}
			}
			if calls[0][5] != strings.Repeat("\x7f", len([]rune("unfinished 🐋\nline"))) {
				t.Fatal("not proven backspace sequence")
			}
		})
	}
}
func TestPushSendFailureDoesNotReplayRequestIDOrLeakError(t *testing.T) {
	calls := 0
	a := pushTerminal{handle: "term", run: func(context.Context, []string) orcaterm.Result {
		calls++
		return orcaterm.Result{Code: 1, Stdout: `{"ok":false,"error":{"code":"SECRET","requestId":"replay-me","message":"PRIVATE-DRAFT"}}`, Stderr: "PRIVATE-KEY"}
	}}
	err := a.submit(context.Background(), "PRIVATE-MESSAGE")
	if calls != 1 || err == nil || strings.Contains(err.Error(), "PRIVATE") || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("calls%d error%v", calls, err)
	}
}

func TestPushCommandSpecificExitContract(t *testing.T) {
	for k, want := range map[guardedpush.Outcome]int{guardedpush.Sent: 0, guardedpush.SentWithDraft: 9, guardedpush.HeldBusy: 10, guardedpush.HeldUnknown: 11, guardedpush.Unconfirmed: 12} {
		if got := pushOutcomeExit(k); got != want {
			t.Fatalf("%s exit%d want%d", k, got, want)
		}
	}
}

// These existing REAL captures omit draft on empty frames; invented always-present
// draft fixtures must not make the no-draft path impossible on the actual host.
func TestPushAdapterExistingScratchCaptureContract(t *testing.T) {
	for _, c := range []struct {
		name, family string
		empty        bool
		draft        bool
	}{{"c01-start", "claude", true, false}, {"c30-restart", "claude", true, false}, {"x01-start", "codex", true, false}, {"x21-done", "codex", true, false}, {"c02-draft", "claude", false, true}, {"c09-multiline", "claude", false, true}, {"x02-draft", "codex", false, true}, {"x04-ml", "codex", false, true}} {
		t.Run(c.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "orcaterm", "testdata", "scratch-2026-10-18", c.name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			a := pushTerminal{verify: func(context.Context, string, string) (string, error) { return "session", nil }, run: func(_ context.Context, args []string) orcaterm.Result {
				if args[1] == "list" {
					return envelope(map[string]any{"terminals": []any{map[string]any{"handle": "t", "worktreePath": "/repo/iris", "agentIdentity": c.family, "connected": true, "writable": true}}})
				}
				return orcaterm.Result{Stdout: string(raw)}
			}}
			f, err := a.observe(context.Background())
			if err != nil || f.Empty != c.empty || (f.Draft != "") != c.draft {
				t.Fatalf("capture contract: empty%t draft%t error%v", f.Empty, f.Draft != "", err)
			}
		})
	}
}

// cli#3406: team push reads a lifted usage limit as the status command does:
// the placeholder's cursor cell is no draft past the reset, and holds before it.
func TestPushAdapterUsageLimit3406(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "orcaterm", "testdata", "usage-limit-3090", "wrap-after-date.json"))
	if err != nil {
		t.Fatal(err)
	}
	var screen map[string]any
	var env struct {
		Result struct {
			Terminal map[string]any `json:"terminal"`
		} `json:"result"`
	}
	if err = json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	screen = env.Result.Terminal
	observe := func(t *testing.T, draft string, now time.Time) guardedpush.Frame {
		s := map[string]any{}
		for k, v := range screen {
			s[k] = v
		}
		s["draft"] = draft
		a := pushTerminal{now: func() time.Time { return now }, verify: func(context.Context, string, string) (string, error) { return "session", nil },
			run: func(_ context.Context, args []string) orcaterm.Result {
				if args[1] == "list" {
					return envelope(map[string]any{"terminals": []any{map[string]any{"handle": "term", "worktreePath": "/repo/iris", "agentIdentity": "claude", "connected": true, "writable": true}}})
				}
				return envelope(map[string]any{"terminal": s})
			}}
		f, err := a.observe(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	reset := time.Date(2026, 11, 30, 3, 22, 43, 0, time.UTC)
	t.Run("past the reset it is empty and idle", func(t *testing.T) {
		if f := observe(t, "R", reset.Add(time.Hour)); f.Draft != "" || !f.Empty || f.State != guardedpush.Idle {
			t.Fatalf("%+v", f)
		}
	})
	t.Run("before the reset it holds on the draft", func(t *testing.T) {
		if f := observe(t, "R", reset.Add(-time.Second)); f.Draft != "R" || f.Empty {
			t.Fatalf("%+v", f)
		}
	})
	t.Run("another draft holds past the reset", func(t *testing.T) {
		if f := observe(t, "Retry", reset.Add(time.Hour)); f.Draft != "Retry" || f.Empty {
			t.Fatalf("%+v", f)
		}
	})
}

// cli#3756: the guarded-push entry reads a harness API 529 as the status
// command does: the whole resend phrase is no draft and the pane is idle; every
// other reading holds as before.
func TestPushAdapterResendHint529(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "orcaterm", "testdata", "api-529-3750", "resend-hint.json"))
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Result struct {
			Terminal struct {
				Source string   `json:"source"`
				Tail   []string `json:"tail"`
			} `json:"terminal"`
		} `json:"result"`
	}
	if err = json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	const phrase = "Resend your message to try again"
	observe := func(t *testing.T, draft string, edit func(tail []string)) guardedpush.Frame {
		tail := append([]string(nil), env.Result.Terminal.Tail...)
		if edit != nil {
			edit(tail)
		}
		s := map[string]any{"source": env.Result.Terminal.Source, "tail": tail, "draft": draft}
		a := pushTerminal{now: time.Now, verify: func(context.Context, string, string) (string, error) { return "session", nil },
			run: func(_ context.Context, args []string) orcaterm.Result {
				if args[1] == "list" {
					return envelope(map[string]any{"terminals": []any{map[string]any{"handle": "term", "worktreePath": "/repo/iris", "agentIdentity": "claude", "connected": true, "writable": true}}})
				}
				return envelope(map[string]any{"terminal": s})
			}}
		f, err := a.observe(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	t.Run("the placeholder is no draft and the pane is idle", func(t *testing.T) {
		if f := observe(t, phrase, nil); f.Draft != "" || !f.Empty || f.State != guardedpush.Idle {
			t.Fatalf("%+v", f)
		}
	})
	for _, draft := range []string{"R", "retry the build"} {
		t.Run("a real draft holds and is not read idle: "+draft, func(t *testing.T) {
			if f := observe(t, draft, nil); f.Draft != draft || f.Empty || f.State == guardedpush.Idle {
				t.Fatalf("%+v", f)
			}
		})
	}
	t.Run("without the 529 line the phrase is a draft and the pane is not idle", func(t *testing.T) {
		f := observe(t, phrase, func(tail []string) { tail[2] = "  some ordinary output" })
		if f.Draft != phrase || f.Empty || f.State == guardedpush.Idle {
			t.Fatalf("%+v", f)
		}
	})
	t.Run("a busy pane is never read idle", func(t *testing.T) {
		f := observe(t, phrase, func(tail []string) { tail[0] = "✻ Brewing… (12s · esc to interrupt)" })
		if f.State != guardedpush.Busy {
			t.Fatalf("%+v", f)
		}
	})
}
