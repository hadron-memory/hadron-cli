package memory

import (
	"strconv"
	"testing"
)

// hadron-cli#3629: the protected vocabulary names PROTECTED_QUESTION, the code
// hadron-server emits since the Questions rename (hadron-server#4425, Holger's
// clean-break ruling 2026-11-18 on #1641, cor:int:010:01). PROTECTED_DECISION
// is not read: no alias, so a report stored before the rename reads unavailable,
// never clean, until the next sync replaces it. The code sits in the version 1
// table, so every version carries it.

func TestSyncReportProtectedQuestionRecorded3629(t *testing.T) {
	for v := 1; v <= 4; v++ {
		t.Run("v"+strconv.Itoa(v), func(t *testing.T) {
			raw := v3Report(v, "partial", `{"kind":"protected","loc":"q:r","code":"PROTECTED_QUESTION"}`, "")
			text, dto := renderSyncReport(t, raw)
			wantContains(t, text,
				"sync: last sync committed with 1 file(s) skipped or held",
				`- protected: "q:r" (PROTECTED_QUESTION)`)
			if dto["syncReportStatus"] != "recorded" || dto["syncReport"] == nil {
				t.Fatalf("status %v report %v", dto["syncReportStatus"], dto["syncReport"])
			}
		})
	}
}

// The old code reads unavailable, and nothing from the report is printed.
func TestSyncReportProtectedDecisionUnavailable3629(t *testing.T) {
	for v := 1; v <= 4; v++ {
		t.Run("v"+strconv.Itoa(v), func(t *testing.T) {
			wantUnavailable(t, v3Report(v, "partial", `{"kind":"protected","loc":"DO_NOT_PRINT","code":"PROTECTED_DECISION"}`, ""))
		})
	}
}

// The control: a code that was never renamed is unchanged.
func TestSyncReportProtectedLocControl3629(t *testing.T) {
	text, dto := renderSyncReport(t, v3Report(1, "partial", `{"kind":"protected","loc":"a:b","code":"PROTECTED_LOC"}`, ""))
	wantContains(t, text, `- protected: "a:b" (PROTECTED_LOC)`)
	if dto["syncReportStatus"] != "recorded" {
		t.Fatalf("status %v", dto["syncReportStatus"])
	}
}
