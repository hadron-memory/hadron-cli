package team

import (
	"context"
	"encoding/json"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"strings"
	"testing"
)

func TestHostUpRepairRecordedAndUnavailable3476(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		present    bool
	}{
		{"recorded", `{"data":{"worker":{"id":"w1","terminal":{"repair":"RELAUNCH_REFUSED","repairReason":"NO_LAUNCHER_PROFILE","repairAttempt":2}}}}`, true},
		{"none", `{"data":{"worker":{"id":"w1","terminal":null}}}`, false},
		{"masked", `{"errors":[{"message":"forbidden"}]}`, false},
		{"other worker", `{"data":{"worker":{"id":"w2","terminal":{"repair":"RELAUNCH_REFUSED","repairReason":"NO_LAUNCHER_PROFILE","repairAttempt":2}}}}`, false},
		{"unknown reason", `{"data":{"worker":{"id":"w1","terminal":{"repair":"RELAUNCH_REFUSED","repairReason":"FREE_TEXT","repairAttempt":2}}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := hostUpRepair(context.Background(), opClient2061{by: map[string]string{"HostUpWorkerRepair": tc.body}}, "app", "w1")
			if (got != nil) != tc.present {
				t.Fatalf("repair=%+v", got)
			}
			if got != nil && (got.Repair != "RELAUNCH_REFUSED" || got.Reason != "NO_LAUNCHER_PROFILE" || got.Attempt != 2) {
				t.Fatalf("repair=%+v", got)
			}
		})
	}
}

func TestHostDiagnosticSelectionsStayNarrow3476(t *testing.T) {
	for _, tc := range []struct {
		name, query  string
		want, forbid []string
	}{
		{"repair", gen.HostUpWorkerRepair_Operation, []string{"repair", "repairReason", "repairAttempt"}, []string{"prompt", "leaveAlone"}},
		{"marker", gen.HostStatusLeaveAlone_Operation, []string{"leaveAlone"}, []string{"leaveAloneReason", "leaveAloneBy", "prompt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, w := range tc.want {
				if !strings.Contains(tc.query, w) {
					t.Errorf("missing %s", w)
				}
			}
			for _, w := range tc.forbid {
				if strings.Contains(tc.query, w) {
					t.Errorf("unnecessary %s", w)
				}
			}
		})
	}
}

func TestHostUpRepairIncludesReportProvenance3476(t *testing.T) {
	body := `{"data":{"worker":{"id":"w1","terminal":{"host":{"id":"other-host"},"checkedAt":"2026-01-01T00:00:00Z","reportedAt":"2026-01-01T00:00:01Z","repair":"RELAUNCH_REFUSED","repairReason":"NO_LAUNCHER_PROFILE","repairAttempt":2}}}}`
	got := hostUpRepair(context.Background(), opClient2061{by: map[string]string{"HostUpWorkerRepair": body}}, "app", "w1")
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"other-host", "2026-01-01T00:00:00Z", "2026-01-01T00:00:01Z"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s from %s", want, b)
		}
	}
}
