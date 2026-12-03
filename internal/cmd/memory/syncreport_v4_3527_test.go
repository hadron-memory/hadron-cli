package memory

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// hadron-cli#3527: Git-sync report version 4 (cor:int:010:01, produced by
// hadron-server#5753). Version 4 is version 3 plus one entry kind,
// `reserved_key`, whose only code is JSON_KEY_RESERVED. Failed reports are
// unchanged (the producer never writes version 4 for one; reading it is
// tolerance, kept as a control). Version 5 and later stay unavailable. The
// helpers (v3Report, renderSyncReport, wantContains, wantUnavailable) are
// the ones syncreport_v3_3506_test.go defines.

const v4ReservedEntry = `{"kind":"reserved_key","loc":"cfg:settings","code":"JSON_KEY_RESERVED"}`

// Acceptance 1: a committed version 4 report renders a representative set of
// version 3 kinds (the rest are pinned in memory_sync_report_1014_test.go) plus
// `reserved_key` (label "reserved key"), in text and --json. Red on main,
// where version 4 reads as unavailable.
func TestSyncReportV4CommittedRendersRepresentativeKinds3527(t *testing.T) {
	raw := v3Report(4, "partial",
		`{"kind":"protected","loc":"a:b","code":"PROTECTED_LOC"},`+
			`{"kind":"attestation_refused","loc":"c:d","code":"AUTHOR_TASK_BROKEN"},`+
			`{"kind":"oversize","loc":"big:node","code":"NODE_CONTENT_TOO_LARGE"},`+
			`{"kind":"held_move","loc":"n:new","fromLoc":"n:old","code":"MOVE_HELD"},`+
			v4ReservedEntry, "")
	text, dto := renderSyncReport(t, raw)
	wantContains(t, text,
		"sync: last sync committed with 5 file(s) skipped or held",
		`- protected: "a:b" (PROTECTED_LOC)`,
		`- attestation refused: "c:d" (AUTHOR_TASK_BROKEN)`,
		`- too large: "big:node" (NODE_CONTENT_TOO_LARGE)`,
		`- move held: "n:new" from "n:old" (MOVE_HELD)`,
		`- reserved key: "cfg:settings" (JSON_KEY_RESERVED)`,
	)
	if dto["syncReportStatus"] != "recorded" {
		t.Fatalf("syncReportStatus = %v, want recorded", dto["syncReportStatus"])
	}
	rep, _ := dto["syncReport"].(map[string]any)
	if rep == nil || rep["version"] != float64(4) {
		t.Fatalf("--json syncReport = %v, want version 4", dto["syncReport"])
	}
	entries, _ := rep["entries"].([]any)
	if len(entries) != 5 {
		t.Fatalf("--json entries = %v, want 5", entries)
	}
	last, _ := entries[4].(map[string]any)
	if last["kind"] != "reserved_key" || last["loc"] != "cfg:settings" || last["code"] != "JSON_KEY_RESERVED" {
		t.Errorf("--json reserved_key entry = %v", last)
	}
}

// Acceptance 2: a `reserved_key` entry shows its loc and code only. The
// reader never prints a key path or a value, whether the wire carries them in
// extra fields (it must not) or a fromLoc (a move field the kind does not
// have). Red on main (the whole report is unavailable there, so the loc
// check fails first).
func TestSyncReportV4ReservedKeyShowsLocAndCodeOnly3527(t *testing.T) {
	raw := `{"version":4,"outcome":"partial","recordedAt":"` + v3RecordedAt + `","entries":[` +
		`{"kind":"reserved_key","loc":"cfg:settings","fromLoc":"DO_NOT_PRINT_FROM","keyPath":"DO_NOT_PRINT_PATH","value":"DO_NOT_PRINT_VALUE","code":"JSON_KEY_RESERVED"}]}`
	text, dto := renderSyncReport(t, raw)
	wantContains(t, text, `- reserved key: "cfg:settings" (JSON_KEY_RESERVED)`)
	if strings.Contains(text, "DO_NOT_PRINT") {
		t.Errorf("text printed more than the loc and code:\n%s", text)
	}
	rep, _ := dto["syncReport"].(map[string]any)
	entries, _ := rep["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("--json entries = %v, want 1", entries)
	}
	e, _ := entries[0].(map[string]any)
	if len(e) != 3 || e["kind"] != "reserved_key" || e["loc"] != "cfg:settings" || e["code"] != "JSON_KEY_RESERVED" {
		t.Errorf("--json reserved_key entry = %v, want kind, loc and code only", e)
	}
	if strings.Contains(mustJSONString(t, rep), "DO_NOT_PRINT") {
		t.Errorf("--json carries a hidden field: %v", rep)
	}
}

// Acceptance 3: a version 4 FAILED report renders as version 3 does
// (OWNER_LIMIT_REACHED, SYNC_FAILED, BAD_USER_INPUT). The producer never
// writes it; this is reader tolerance, pinned as a control.
func TestSyncReportV4FailedRendersAsV3Does3527(t *testing.T) {
	for _, code := range []string{"OWNER_LIMIT_REACHED", "SYNC_FAILED", "BAD_USER_INPUT"} {
		t.Run(code, func(t *testing.T) {
			text, dto := renderSyncReport(t, v3Report(4, "failed", "", code))
			wantContains(t, text, "sync: last sync failed ("+code+")")
			if dto["syncReportStatus"] != "recorded" {
				t.Errorf("syncReportStatus = %v, want recorded", dto["syncReportStatus"])
			}
		})
	}
}

// Acceptance 4 (controls, green on main for the refusals): `reserved_key`
// and JSON_KEY_RESERVED exist only in version 4. In versions 1-3 they leave
// the report unavailable; version 5 and later stay unavailable even with
// valid version 4 content; and the pairing is closed in both directions.
func TestSyncReportV4VocabularyClosed3527(t *testing.T) {
	for _, v := range []int{1, 2, 3} {
		t.Run("reserved_key in v"+strconv.Itoa(v), func(t *testing.T) {
			wantUnavailable(t, v3Report(v, "partial", strings.Replace(v4ReservedEntry, "cfg:settings", "DO_NOT_PRINT", 1), ""))
		})
	}
	for _, v := range []int{5, 6} {
		t.Run("v"+strconv.Itoa(v)+" unavailable", func(t *testing.T) {
			wantUnavailable(t, v3Report(v, "partial", strings.Replace(v4ReservedEntry, "cfg:settings", "DO_NOT_PRINT", 1), ""))
			wantUnavailable(t, v3Report(v, "failed", "", "OWNER_LIMIT_REACHED"))
		})
	}
	prefix := `{"kind":"protected","loc":"DO_NOT_PRINT","code":"PROTECTED_LOC"},`
	for name, raw := range map[string]string{
		"reserved_key with another code":   v3Report(4, "partial", prefix+`{"kind":"reserved_key","loc":"DO_NOT_PRINT","code":"PROTECTED_LOC"}`, ""),
		"reserved_key with a v3 code":      v3Report(4, "partial", prefix+`{"kind":"reserved_key","loc":"DO_NOT_PRINT","code":"NODE_CONTENT_TOO_LARGE"}`, ""),
		"JSON_KEY_RESERVED on protected":   v3Report(4, "partial", prefix+`{"kind":"protected","loc":"DO_NOT_PRINT","code":"JSON_KEY_RESERVED"}`, ""),
		"JSON_KEY_RESERVED on oversize":    v3Report(4, "partial", prefix+`{"kind":"oversize","loc":"DO_NOT_PRINT","code":"JSON_KEY_RESERVED"}`, ""),
		"unknown kind in v4":               v3Report(4, "partial", prefix+`{"kind":"FUTURE_KIND","loc":"DO_NOT_PRINT","code":"JSON_KEY_RESERVED"}`, ""),
		"JSON_KEY_RESERVED as report code": v3Report(4, "failed", "", "JSON_KEY_RESERVED"),
	} {
		t.Run(name, func(t *testing.T) { wantUnavailable(t, raw) })
	}
}

func mustJSONString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
