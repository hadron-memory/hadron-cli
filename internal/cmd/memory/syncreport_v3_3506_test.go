package memory

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// hadron-cli#3506: Git-sync report version 3 (cor:int:010:01, built by
// hadron-server#5154). Version 3 is version 2 plus the `oversize` entry kind
// (code NODE_CONTENT_TOO_LARGE) and the FAILED report code
// OWNER_LIMIT_REACHED; both are admitted only in version 3 and later. Version 4
// is read since hadron-cli#3527 (syncreport_v4_3527_test.go); version 5 and
// anything later stay unavailable.

const v3RecordedAt = "2026-12-01T10:00:00.000Z"

func v3Report(version int, outcome, entries, code string) string {
	s := `{"version":` + strconv.Itoa(version) + `,"outcome":"` + outcome + `","recordedAt":"` + v3RecordedAt + `","entries":[` + entries + `]`
	if code != "" {
		s += `,"code":"` + code + `"`
	}
	return s + "}"
}

// renderSyncReport runs the stored string through memory get's parser, then
// its text block and the --json DTO, the way get.go builds them.
func renderSyncReport(t *testing.T, raw string) (string, map[string]any) {
	t.Helper()
	src, synced := "https://github.com/acme/kb", "2026-12-01T09:59:00Z"
	dto := memoryDetailDTO{Source: &src, SyncStatus: "OK", LastSyncedAt: &synced}
	dto.SyncReport, dto.SyncReportStatus = parseSyncReport(&raw)
	var text bytes.Buffer
	writeSyncBlock(&text, dto)
	b, err := json.Marshal(dto)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return text.String(), out
}

func wantContains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q in:\n%s", w, text)
		}
	}
}

func wantUnavailable(t *testing.T, raw string) {
	t.Helper()
	text, dto := renderSyncReport(t, raw)
	if !strings.Contains(text, "sync: report unavailable") || strings.Contains(text, "DO_NOT_PRINT") {
		t.Errorf("want report unavailable, nothing from it printed:\n%s", text)
	}
	if v, present := dto["syncReport"]; !present || v != nil || dto["syncReportStatus"] != "unavailable" {
		t.Errorf("json syncReport=%v (present %v) status=%v, want null/unavailable", v, present, dto["syncReportStatus"])
	}
}

// Acceptance 1 and 5: a committed version 3 report renders every entry,
// `oversize` included (label, loc, fromLoc for a move, code), in text and
// --json, and --json carries the version and the entries as received.
func TestSyncReportV3CommittedOversize3506(t *testing.T) {
	raw := v3Report(3, "partial",
		`{"kind":"protected","loc":"a:b","code":"PROTECTED_LOC"},`+
			`{"kind":"attestation_refused","loc":"c:d","code":"AUTHOR_TASK_BROKEN"},`+
			`{"kind":"oversize","loc":"big:node","code":"NODE_CONTENT_TOO_LARGE"},`+
			`{"kind":"oversize","loc":"new:place","fromLoc":"old:place","code":"NODE_CONTENT_TOO_LARGE"}`, "")
	text, dto := renderSyncReport(t, raw)
	wantContains(t, text,
		"sync: last sync committed with 4 file(s) skipped or held",
		`- protected: "a:b" (PROTECTED_LOC)`,
		`- attestation refused: "c:d" (AUTHOR_TASK_BROKEN)`,
		`- too large: "big:node" (NODE_CONTENT_TOO_LARGE)`,
		`- too large: "new:place" from "old:place" (NODE_CONTENT_TOO_LARGE)`,
	)
	if dto["syncReportStatus"] != "recorded" {
		t.Fatalf("syncReportStatus = %v, want recorded", dto["syncReportStatus"])
	}
	rep, _ := dto["syncReport"].(map[string]any)
	if rep["version"] != float64(3) || rep["outcome"] != "partial" || rep["recordedAt"] != v3RecordedAt {
		t.Errorf("report header = %v", rep)
	}
	got, _ := json.Marshal(rep["entries"])
	want := `[{"code":"PROTECTED_LOC","kind":"protected","loc":"a:b"},` +
		`{"code":"AUTHOR_TASK_BROKEN","kind":"attestation_refused","loc":"c:d"},` +
		`{"code":"NODE_CONTENT_TOO_LARGE","kind":"oversize","loc":"big:node"},` +
		`{"code":"NODE_CONTENT_TOO_LARGE","fromLoc":"old:place","kind":"oversize","loc":"new:place"}]`
	if string(got) != want {
		t.Errorf("entries\n got %s\nwant %s", got, want)
	}
}

// Acceptance 2: a version 3 FAILED report with OWNER_LIMIT_REACHED renders in
// text and --json.
func TestSyncReportV3FailedOwnerLimit3506(t *testing.T) {
	text, dto := renderSyncReport(t, v3Report(3, "failed", "", "OWNER_LIMIT_REACHED"))
	wantContains(t, text, "sync: last sync failed (OWNER_LIMIT_REACHED)")
	if dto["syncReportStatus"] != "recorded" {
		t.Fatalf("syncReportStatus = %v, want recorded", dto["syncReportStatus"])
	}
	rep, _ := dto["syncReport"].(map[string]any)
	entries, isList := rep["entries"].([]any)
	if rep["version"] != float64(3) || rep["outcome"] != "failed" || rep["code"] != "OWNER_LIMIT_REACHED" || !isList || len(entries) != 0 {
		t.Errorf("report = %v", rep)
	}
}

// Acceptance 3: OWNER_LIMIT_REACHED and `oversize` are version 3 vocabulary
// only. The same report reads at version 3 and is unavailable at 1 and 2.
func TestSyncReportV3VocabularyOnlyInV3_3506(t *testing.T) {
	for name, build := range map[string]func(int) string{
		"OWNER_LIMIT_REACHED": func(v int) string { return v3Report(v, "failed", "", "OWNER_LIMIT_REACHED") },
		"oversize": func(v int) string {
			return v3Report(v, "partial", `{"kind":"oversize","loc":"DO_NOT_PRINT","code":"NODE_CONTENT_TOO_LARGE"}`, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, dto := renderSyncReport(t, build(3)); dto["syncReportStatus"] != "recorded" {
				t.Errorf("version 3: syncReportStatus = %v, want recorded", dto["syncReportStatus"])
			}
			for _, v := range []int{1, 2} {
				wantUnavailable(t, build(v))
			}
		})
	}
}

// Controls (green on main and after).

// Versions 1 and 2 render unchanged.
func TestSyncReportV1V2Unchanged3506(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		wants []string
	}{
		{v3Report(1, "partial", `{"kind":"held_move","loc":"n:new","fromLoc":"n:old","code":"MOVE_HELD"}`, ""),
			[]string{"sync: last sync committed with 1 file(s) skipped or held", `- move held: "n:new" from "n:old" (MOVE_HELD)`}},
		{v3Report(2, "partial", `{"kind":"attestation_refused","loc":"c:d","code":"AUTHORING_ATTESTATION_STALE"}`, ""),
			[]string{"sync: last sync committed with 1 file(s) skipped or held", `- attestation refused: "c:d" (AUTHORING_ATTESTATION_STALE)`}},
		{v3Report(1, "failed", "", "SYNC_FAILED"), []string{"sync: last sync failed (SYNC_FAILED)"}},
		{v3Report(1, "failed", "", "BAD_USER_INPUT"), []string{"sync: last sync failed (BAD_USER_INPUT)"}},
	} {
		text, dto := renderSyncReport(t, tc.raw)
		wantContains(t, text, tc.wants...)
		if dto["syncReportStatus"] != "recorded" {
			t.Errorf("%s: status %v", tc.raw, dto["syncReportStatus"])
		}
	}
}

// Version 5 and later are unavailable, even when their content is valid
// version 3 vocabulary (version 4 is read since hadron-cli#3527).
func TestSyncReportV5Unavailable3506(t *testing.T) {
	for _, v := range []int{5, 6} {
		wantUnavailable(t, v3Report(v, "partial", `{"kind":"oversize","loc":"DO_NOT_PRINT","code":"NODE_CONTENT_TOO_LARGE"}`, ""))
		wantUnavailable(t, v3Report(v, "partial", `{"kind":"reserved_key","loc":"DO_NOT_PRINT","code":"JSON_KEY_RESERVED"}`, ""))
		wantUnavailable(t, v3Report(v, "failed", "", "OWNER_LIMIT_REACHED"))
	}
}

// Version 3's vocabulary is closed: an unknown kind, an unknown code, or a
// code on the wrong kind (either direction) makes the whole report
// unavailable, and so does an unknown report code.
func TestSyncReportV3UnknownVocabulary3506(t *testing.T) {
	prefix := `{"kind":"protected","loc":"DO_NOT_PRINT","code":"PROTECTED_LOC"},`
	for name, raw := range map[string]string{
		"unknown kind":              v3Report(3, "partial", prefix+`{"kind":"FUTURE_KIND","loc":"DO_NOT_PRINT","code":"NODE_CONTENT_TOO_LARGE"}`, ""),
		"unknown code on oversize":  v3Report(3, "partial", prefix+`{"kind":"oversize","loc":"DO_NOT_PRINT","code":"FUTURE_CODE"}`, ""),
		"oversize code wrong kind":  v3Report(3, "partial", prefix+`{"kind":"protected","loc":"DO_NOT_PRINT","code":"NODE_CONTENT_TOO_LARGE"}`, ""),
		"v1 code on oversize":       v3Report(3, "partial", prefix+`{"kind":"oversize","loc":"DO_NOT_PRINT","code":"PROTECTED_LOC"}`, ""),
		"v4 kind in v3":             v3Report(3, "partial", prefix+`{"kind":"reserved_key","loc":"DO_NOT_PRINT","code":"JSON_KEY_RESERVED"}`, ""),
		"unknown report code in v3": v3Report(3, "failed", "", "FUTURE_CODE"),
	} {
		t.Run(name, func(t *testing.T) { wantUnavailable(t, raw) })
	}
}

// Version 3 vocabulary in an earlier version stays unavailable: the
// stand-alone controls behind acceptance 3 (green on main, where no version
// admits it; mutant (b), OWNER_LIMIT_REACHED in every version, turns the
// first red).
func TestSyncReportV3VocabularyRefusedInV1V2_3506(t *testing.T) {
	for _, v := range []int{1, 2} {
		t.Run("v"+strconv.Itoa(v), func(t *testing.T) {
			wantUnavailable(t, v3Report(v, "failed", "", "OWNER_LIMIT_REACHED"))
			wantUnavailable(t, v3Report(v, "partial", `{"kind":"oversize","loc":"DO_NOT_PRINT","code":"NODE_CONTENT_TOO_LARGE"}`, ""))
		})
	}
}

// BLIND F1 at a3adb3a7: OWNER_LIMIT_REACHED is a failed-report code
// (cor:int:010:01 Version 3: "a version 3 FAILED report carrying that code";
// the producer writes it only on a failed report). On a partial or unknown
// report it is a contradiction, so the report is unavailable. The older codes
// keep their existing, outcome-independent rule.
func TestSyncReportV3OwnerLimitOnlyOnFailed3506(t *testing.T) {
	for _, outcome := range []string{"partial", "unknown"} {
		t.Run(outcome, func(t *testing.T) {
			wantUnavailable(t, v3Report(3, outcome, `{"kind":"oversize","loc":"DO_NOT_PRINT","code":"NODE_CONTENT_TOO_LARGE"}`, "OWNER_LIMIT_REACHED"))
			wantUnavailable(t, v3Report(3, outcome, "", "OWNER_LIMIT_REACHED"))
		})
	}
}
