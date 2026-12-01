package team

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/hostpoller"
	"github.com/hadron-memory/hadron-cli/internal/hostrelaunch"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

type attemptJournal3526 struct{ rec hostrelaunch.Record }

func (j *attemptJournal3526) Load(string) (hostrelaunch.Record, error)   { return j.rec, nil }
func (j *attemptJournal3526) Save(_ string, r hostrelaunch.Record) error { j.rec = r; return nil }

func TestRelaunchSourceToPrinter3526(t *testing.T) {
	for _, budget := range []string{"crash", "proven-reset"} {
		t.Run(budget, func(t *testing.T) {
			sentinel := errors.New("test refusal")
			target := hostrelaunch.Target{AppID: "a", HostID: "h", WorkerID: "w", SessionID: "s", Server: "https://example.invalid", Worktree: t.TempDir()}
			runner := hostrelaunch.Runner{Sweep: 1, Journal: &attemptJournal3526{}, Now: func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) },
				Current: func(context.Context, hostrelaunch.Target) (hostrelaunch.Desired, error) {
					return hostrelaunch.Desired{Target: target, SweepMode: "APPLY", State: "RUNNING", Reason: "HOLDS_TASK"}, nil
				},
				Binding: func(context.Context, hostrelaunch.Target) (hostrelaunch.Binding, error) {
					return hostrelaunch.Binding{AppID: "a", WorkerID: "w", SessionID: "s", Server: target.Server, Usable: true}, nil
				},
				Probe: func(context.Context, hostrelaunch.Target) (hostrelaunch.Observation, error) {
					return hostrelaunch.Observation{Proven: true}, nil
				},
				Prepare: func(context.Context, hostrelaunch.Target) (hostrelaunch.Prepared, error) {
					return hostrelaunch.Prepared{Fingerprint: "p", Launch: func(context.Context) (hostrelaunch.Agent, error) { return nil, sentinel }}, nil
				},
				Lock: func(context.Context, hostrelaunch.Target) (func(), error) { return func() {}, nil },
			}
			if budget == "proven-reset" {
				runner.ExitProof = func(context.Context, hostrelaunch.Target) (bool, error) { return true, nil }
			} else {
				first, err := runner.Execute(context.Background(), target)
				if err != nil || first.Status != hostrelaunch.Skipped || first.Reason != hostrelaunch.Pending || first.Attempt != 0 || first.AttemptBudget != "" {
					t.Fatalf("first sweep must be pending with no budget: %+v err=%v", first, err)
				}
				runner.Sweep++
			}
			result, err := runner.Execute(context.Background(), target)
			if !errors.Is(err, sentinel) || result.Status != hostrelaunch.Failed || result.Reason != hostrelaunch.LaunchFailed || result.Attempt != 1 || result.AttemptBudget != budget {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			event := hostpoller.Event{Kind: "relaunch", Type: "worker.relaunch", Attempt: result.Attempt, AttemptBudget: result.AttemptBudget}
			for _, jsonMode := range []bool{false, true} {
				var out bytes.Buffer
				hostEventPrinter(&cmdutil.Factory{JSON: jsonMode, IOStreams: &output.IOStreams{Out: &out}})(event)
				expected := fmt.Sprintf("attemptBudget=%s, attempt=1", budget)
				if jsonMode {
					expected = fmt.Sprintf(`"attemptBudget":"%s"`, budget)
				}
				if !strings.Contains(out.String(), expected) {
					t.Errorf("json=%t: %s", jsonMode, out.String())
				}
			}
		})
	}
}
