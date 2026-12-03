package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"time"
)

// Memory.lastSyncReport (hadron-cli#1014; provider hadron-server#2366,
// src/integrations/github/syncReport.ts) is JSON text — version 1, version 2
// since hadron-server#3612's reviewed vocabulary, or version 3 since
// hadron-server#5154 (cor:int:010:01; read here since hadron-cli#3506) — the
// server writes after
// every sync attempt, or null after a clean completed one. The CLI renders it
// and never repairs it: anything it cannot read is "report unavailable",
// never a clean or a failed claim of its own.

// syncReportDTO is the parsed report in `memory get --json`; Version carries
// the wire version.
type syncReportDTO struct {
	Version    int                  `json:"version"`
	Outcome    string               `json:"outcome"`
	RecordedAt string               `json:"recordedAt"`
	Entries    []syncReportEntryDTO `json:"entries"`
	Code       *string              `json:"code,omitempty"`
}

type syncReportEntryDTO struct {
	Kind    string  `json:"kind"`
	Loc     string  `json:"loc"`
	FromLoc *string `json:"fromLoc,omitempty"`
	Code    string  `json:"code"`
}

// syncReportStatus values: whether the server stored a report, and whether the
// CLI could read it.
const (
	syncReportRecorded    = "recorded"
	syncReportNone        = "none"
	syncReportUnavailable = "unavailable"
)

// parseSyncReport reads the stored string. A nil input is "none"; anything
// that is not a well-formed version 1, 2 or 3 report (bad JSON, another
// version, a non-object, an outcome or field outside the version, an omitted
// or null entries array) is "unavailable" with no report. Entry kinds,
// per-kind codes and report codes are closed sets per version (see
// syncVocabularies): unknown vocabulary makes the entire report unavailable.
func parseSyncReport(raw *string) (*syncReportDTO, string) {
	if raw == nil {
		return nil, syncReportNone
	}
	var wire struct {
		Version    *int    `json:"version"`
		Outcome    *string `json:"outcome"`
		RecordedAt *string `json:"recordedAt"`
		Entries    *[]struct {
			Kind    *string `json:"kind"`
			Loc     *string `json:"loc"`
			FromLoc *string `json:"fromLoc"`
			Code    *string `json:"code"`
		} `json:"entries"`
		Code *string `json:"code"`
	}
	trimmed := bytes.TrimSpace([]byte(*raw))
	if len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(trimmed, &wire) != nil {
		return nil, syncReportUnavailable
	}
	if wire.Version == nil || wire.Outcome == nil || wire.RecordedAt == nil || wire.Entries == nil {
		return nil, syncReportUnavailable
	}
	vocab, known := syncVocabularies[*wire.Version]
	if !known {
		return nil, syncReportUnavailable
	}
	switch *wire.Outcome {
	case "partial", "failed", "unknown":
	default:
		return nil, syncReportUnavailable
	}
	// recordedAt is printed bare, so it must be the timestamp it claims to be.
	if _, err := time.Parse(time.RFC3339Nano, *wire.RecordedAt); err != nil {
		return nil, syncReportUnavailable
	}
	if wire.Code != nil && !vocab.reportCodes[*wire.Code] {
		return nil, syncReportUnavailable
	}
	// A failed-only code on another outcome contradicts itself (cli#3506
	// blind F1); the older codes keep their outcome-independent rule.
	if wire.Code != nil && syncFailedOnlyReportCodes[*wire.Code] && *wire.Outcome != "failed" {
		return nil, syncReportUnavailable
	}
	rep := &syncReportDTO{
		Version:    *wire.Version,
		Outcome:    *wire.Outcome,
		RecordedAt: *wire.RecordedAt,
		Entries:    []syncReportEntryDTO{},
		Code:       wire.Code,
	}
	for _, e := range *wire.Entries {
		if e.Kind == nil || e.Loc == nil || e.Code == nil || !vocab.entryCodes[*e.Kind][*e.Code] {
			return nil, syncReportUnavailable
		}
		entry := syncReportEntryDTO{Kind: *e.Kind, Loc: *e.Loc, FromLoc: e.FromLoc, Code: *e.Code}
		// A reserved_key entry is its loc and code only (cor:int:010:01 version 4):
		// a move field it does not have is not carried or printed (hadron-cli#3527).
		if entry.Kind == "reserved_key" {
			entry.FromLoc = nil
		}
		rep.Entries = append(rep.Entries, entry)
	}
	return rep, syncReportRecorded
}

// Human labels and closed per-kind vocabulary (cor:int:010:01). The protected
// codes are PROTECTED_LOC, PROTECTED_COMMENT, PROTECTED_BOOT_PROMPT and
// PROTECTED_QUESTION; PROTECTED_DECISION was renamed with the Questions epic
// (hadron-server#4425, clean break, no alias; hadron-cli#3629), so a report that
// still carries it reads unavailable, never clean, until the next sync. Each version
// is the previous one plus its additions: version 2 adds the reviewed
// attestation kind (hadron-server#3612); version 3 adds the `oversize` kind
// and the OWNER_LIMIT_REACHED report code (hadron-server#5154); version 4 adds
// the `reserved_key` kind (code JSON_KEY_RESERVED, hadron-server#5753) and
// no report code, and failed reports are unchanged. The label map
// is shared: an earlier version can never carry a later kind or code, because
// its table refuses it.
var (
	syncKindLabels = map[string]string{
		"protected":            "protected",
		"object_type_rejected": "object type rejected",
		"undeclared_role":      "undeclared role",
		"invalid_include":      "invalid include",
		"deferred":             "deferred",
		"held_move":            "move held",
		"attestation_refused":  "attestation refused",
		"oversize":             "too large",
		"reserved_key":         "reserved key",
	}
	syncEntryCodesV1 = map[string]map[string]bool{
		"protected":            {"PROTECTED_LOC": true, "PROTECTED_COMMENT": true, "PROTECTED_BOOT_PROMPT": true, "PROTECTED_QUESTION": true},
		"object_type_rejected": {"OBJECT_TYPE_REJECTED": true},
		"undeclared_role":      {"ROLE_NOT_DECLARED": true},
		"invalid_include":      {"INVALID_INCLUDE": true, "INCLUDE_CYCLE": true, "INCLUDE_TARGET_UNAVAILABLE": true},
		"deferred":             {"ROW_CHANGED": true},
		"held_move":            {"MOVE_HELD": true, "DESTINATION_PROTECTED": true},
	}
	syncEntryCodesV2 = mergeEntryCodes(syncEntryCodesV1, map[string]map[string]bool{
		"attestation_refused": {
			"AUTHORING_ATTESTATION_MISSING":    true,
			"AUTHORING_ATTESTATION_WRONG_TASK": true,
			"AUTHORING_ATTESTATION_STALE":      true,
			"AUTHOR_TASK_BROKEN":               true,
		},
	})
	syncEntryCodesV3 = mergeEntryCodes(syncEntryCodesV2, map[string]map[string]bool{
		"oversize": {"NODE_CONTENT_TOO_LARGE": true},
	})
	syncEntryCodesV4 = mergeEntryCodes(syncEntryCodesV3, map[string]map[string]bool{
		"reserved_key": {"JSON_KEY_RESERVED": true},
	})
	// syncReportCodesBase is the report-level code set of versions 1 and 2.
	syncReportCodesBase = map[string]bool{"SYNC_FAILED": true, "BAD_USER_INPUT": true}
	syncReportCodesV3   = map[string]bool{"SYNC_FAILED": true, "BAD_USER_INPUT": true, "OWNER_LIMIT_REACHED": true}
	// syncFailedOnlyReportCodes are admitted only on a failed report:
	// cor:int:010:01 Version 3 opens the failed-attempt code set to
	// OWNER_LIMIT_REACHED, and the producer writes it only on a failed report.
	syncFailedOnlyReportCodes = map[string]bool{"OWNER_LIMIT_REACHED": true}

	// syncVocabularies is the closed set of versions the CLI reads; any other
	// version is unavailable. Version 4 reads a failed report like version 3
	// (the producer never writes one; that is reader tolerance, hadron-cli#3527).
	syncVocabularies = map[int]syncVocabulary{
		1: {entryCodes: syncEntryCodesV1, reportCodes: syncReportCodesBase},
		2: {entryCodes: syncEntryCodesV2, reportCodes: syncReportCodesBase},
		3: {entryCodes: syncEntryCodesV3, reportCodes: syncReportCodesV3},
		4: {entryCodes: syncEntryCodesV4, reportCodes: syncReportCodesV3},
	}
)

// syncVocabulary is one report version's closed vocabulary: entry kind to
// its codes, and the report-level (failed-attempt) codes.
type syncVocabulary struct {
	entryCodes  map[string]map[string]bool
	reportCodes map[string]bool
}

// mergeEntryCodes returns a fresh table: base plus add, sharing the inner code
// sets (they are read-only after construction).
func mergeEntryCodes(base, add map[string]map[string]bool) map[string]map[string]bool {
	merged := make(map[string]map[string]bool, len(base)+len(add))
	for kind, codes := range base {
		merged[kind] = codes
	}
	for kind, codes := range add {
		merged[kind] = codes
	}
	return merged
}

// syncReportSaysFailed preserves pull's failed-attempt exit independently of
// whether the shared display parser can understand its vocabulary. It reads
// only the outcome; it does not certify or expose the report's other fields.
func syncReportSaysFailed(raw *string) bool {
	if raw == nil {
		return false
	}
	var header struct {
		Outcome string `json:"outcome"`
	}
	return json.Unmarshal([]byte(*raw), &header) == nil && header.Outcome == "failed"
}

const (
	syncEntryCap    = 50  // entries printed before "… and N more"
	syncStringCap   = 200 // runes of a loc
	syncErrorRunCap = 500 // runes of syncError
)

// quoteCapped renders a server-supplied string for a terminal: truncated to
// max runes (marked with a trailing …) and Go-quoted, so control and escape
// sequences print as escapes instead of acting on the terminal.
func quoteCapped(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return strconv.Quote(s)
	}
	return strconv.Quote(string(r[:max])) + "…"
}

// urlUserinfo matches the credentials part of a URL (`scheme://user:pass@`),
// up to the LAST @ before the host so an unencoded @ in a password is masked
// whole. Scheme-less scp-style remotes (`user:token@host:path`) are not masked:
// the mask covers URL remotes only.
var urlUserinfo = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/\s?#]+@`)

// bareTokenShapes covers the well-known prefixed token formats a git or
// provider failure can quote outside a URL: GitHub ghp_/gho_/ghu_/ghs_/ghr_ and
// github_pat_, GitLab glpat-. A token of any other shape cannot be recognised
// by any mask, so this is a floor, not a guarantee (cli#2513, cli#3210).
var bareTokenShapes = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,}|glpat-[A-Za-z0-9_-]{8,})`)

// maskSyncText is the one masker for every surface that prints the server's
// sync text: pull's stored syncError and its refusals, memory get's stored
// syncError, and push's refusals (cli#3210). It strips URL userinfo and redacts
// the well-known bare token shapes. syncError is a server-stored message; the
// server already replaces git failures with a fixed text, and this keeps any
// other error that quotes an authenticated remote or a token from printing it.
func maskSyncText(s string) string {
	m := urlUserinfo.ReplaceAllString(s, "${1}[redacted]@")
	return bareTokenShapes.ReplaceAllString(m, "[redacted]")
}

// maskSyncError is maskSyncText for a nullable stored field.
func maskSyncError(s *string) *string {
	if s == nil {
		return nil
	}
	m := maskSyncText(*s)
	return &m
}

// maskSourceURL strips URL userinfo from a stored source URL and nothing else:
// maskSyncText's token pattern would rewrite a repository path that merely looks
// like a token (cli#3244). The server accepts only userinfo-free sources today,
// so this is defence in depth against an older or directly written value.
func maskSourceURL(s *string) *string {
	if s == nil {
		return nil
	}
	m := urlUserinfo.ReplaceAllString(*s, "${1}[redacted]@")
	return &m
}

// writeSyncBlock prints the text-mode sync lines. The summary never claims
// more than the stored facts: a null report reads as clean only after a
// completed OK sync, and never for a memory that has not synced.
func writeSyncBlock(w io.Writer, dto memoryDetailDTO) {
	fmt.Fprintf(w, "  sync: %s\n", syncSummary(dto))
	last := "never"
	if dto.LastSyncedAt != nil {
		last = *dto.LastSyncedAt
	}
	fmt.Fprintf(w, "  sync status: %s, last synced %s\n", dto.SyncStatus, last)
	if rep := dto.SyncReport; rep != nil {
		fmt.Fprintf(w, "  sync report recorded: %s\n", rep.RecordedAt)
		for i, e := range rep.Entries {
			if i == syncEntryCap {
				fmt.Fprintf(w, "    … and %d more\n", len(rep.Entries)-syncEntryCap)
				break
			}
			from := ""
			if e.FromLoc != nil {
				from = " from " + quoteCapped(*e.FromLoc, syncStringCap)
			}
			fmt.Fprintf(w, "    - %s: %s%s (%s)\n", syncKindLabels[e.Kind], quoteCapped(e.Loc, syncStringCap), from, e.Code)
		}
	}
	if dto.SyncError != nil {
		fmt.Fprintf(w, "  sync error: %s\n", quoteCapped(*dto.SyncError, syncErrorRunCap))
	}
}

func syncSummary(dto memoryDetailDTO) string {
	switch dto.SyncReportStatus {
	case syncReportUnavailable:
		return "report unavailable"
	case syncReportRecorded:
		rep := dto.SyncReport
		switch rep.Outcome {
		case "partial":
			return fmt.Sprintf("last sync committed with %d file(s) skipped or held", len(rep.Entries))
		case "failed":
			if rep.Code != nil {
				return "last sync failed (" + *rep.Code + ")"
			}
			return "last sync failed"
		default: // "unknown"
			return "last sync completed but some skips could not be listed"
		}
	}
	// No stored report: the status and the sync time decide.
	switch {
	case dto.SyncStatus == "ERROR":
		return "last sync failed, no per-file report recorded"
	case dto.SyncStatus == "SYNCING":
		return "sync in progress, no per-file report recorded"
	case dto.LastSyncedAt == nil:
		return "never synced"
	case dto.SyncStatus == "PENDING":
		return "sync pending, no per-file report recorded"
	default:
		return "last sync completed, no per-file issues recorded"
	}
}

// hasSyncHistory: print the block only for a memory that syncs or has synced,
// so a plain memory's get output is unchanged.
func hasSyncHistory(dto memoryDetailDTO, rawReport *string) bool {
	return (dto.Source != nil && *dto.Source != "") || dto.LastSyncedAt != nil || rawReport != nil || dto.SyncError != nil
}
