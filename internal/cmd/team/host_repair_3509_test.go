package team

import (
	"context"
	"fmt"
	"testing"
)

// cli#3509 guard 6: a repair record needs an attempt number of 1 or more
// (cor:agt:070:01). Zero and negative attempts are no record; 1 is the boundary
// that is one.
func TestHostUpRepairNeedsAPositiveAttempt3509(t *testing.T) {
	for _, tc := range []struct {
		attempt int
		present bool
	}{{-1, false}, {0, false}, {1, true}} {
		t.Run(fmt.Sprint("attempt ", tc.attempt), func(t *testing.T) {
			body := fmt.Sprintf(`{"data":{"worker":{"id":"w1","terminal":{"repair":"RELAUNCH_FAILED","repairReason":"NO_LAUNCHER_PROFILE","repairAttempt":%d}}}}`, tc.attempt)
			got := hostUpRepair(context.Background(), opClient2061{by: map[string]string{"HostUpWorkerRepair": body}}, "app", "w1")
			if (got != nil) != tc.present {
				t.Fatalf("attempt %d: repair=%+v, want present=%v", tc.attempt, got, tc.present)
			}
			if got != nil && got.Attempt != tc.attempt {
				t.Fatalf("attempt = %d", got.Attempt)
			}
		})
	}
}
