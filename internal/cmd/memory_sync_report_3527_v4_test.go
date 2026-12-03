package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// hadron-cli#3630 (blind F2 of #3626): version 4 reports through the commands,
// not only through renderSyncReport. `memory get` and `memory sync pull`, text,
// --json and exit.

func v4PartialReserved() string {
	return `{"version":4,"outcome":"partial","recordedAt":"` + recordedAt + `","entries":[{"kind":"reserved_key","loc":"cfg:settings","code":"JSON_KEY_RESERVED"}]}`
}

// The producer never writes version 4 for a failed report; the reader
// tolerates it, so a failed v4 pull must still exit 1.
func v4FailedOwnerLimit() string {
	return `{"version":4,"outcome":"failed","recordedAt":"` + recordedAt + `","entries":[],"code":"OWNER_LIMIT_REACHED"}`
}

func TestMemoryGetSyncReportV4_3630(t *testing.T) {
	for _, tc := range []struct{ report, want string }{
		{v4PartialReserved(), `- reserved key: "cfg:settings" (JSON_KEY_RESERVED)`},
		{v4FailedOwnerLimit(), "sync: last sync failed (OWNER_LIMIT_REACHED)"},
	} {
		m := syncMemoryJSON(t, sp(gitSource), sp(syncedAt), nil, sp(tc.report), "OK")
		out, err := runMemoryGetSync(t, m, false)
		if err != nil || !strings.Contains(out, tc.want) {
			t.Fatalf("out=%q err=%v, want %q", out, err, tc.want)
		}
		dto := memoryGetSyncJSON(t, m)
		rep, _ := dto["syncReport"].(map[string]any)
		if dto["syncReportStatus"] != "recorded" || rep["version"] != float64(4) {
			t.Fatalf("json = %v", dto)
		}
	}
}

// sync pull: a v4 partial report is a recorded, non-clean success (exit 0);
// a v4 failed report exits 1 and is recorded, code and all.
func TestMemorySyncPullV4_3630(t *testing.T) {
	for _, tc := range []struct {
		name, report string
		exit         int
		code         any
	}{
		{"partial reserved key", v4PartialReserved(), 0, nil},
		{"failed owner limit", v4FailedOwnerLimit(), 1, "OWNER_LIMIT_REACHED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gql, _ := captureSyncPull60(t, map[string]string{"SyncMemory": `{"data":{"syncMemory":` + syncMemoryJSON(t, sp(gitSource), sp(syncedAt), nil, sp(tc.report), "OK") + `}}`})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"memory", "sync", "pull", "acme.com:kb", "--yes", "--json", "--server", gql.URL})
			err := root.Execute()
			if exitCodeFor(err) != tc.exit {
				t.Fatalf("exit %d (err %v), want %d", exitCodeFor(err), err, tc.exit)
			}
			var dto map[string]any
			if e := json.Unmarshal([]byte(out.String()), &dto); e != nil {
				t.Fatal(e, out.String())
			}
			rep, _ := dto["syncReport"].(map[string]any)
			if dto["clean"] != false || dto["syncReportStatus"] != "recorded" || rep["version"] != float64(4) || rep["code"] != tc.code {
				t.Fatalf("json = %v", dto)
			}
		})
	}
	// Text: the partial v4 report prints the reserved-key line; the failed one its code.
	for _, tc := range []struct {
		report, want string
		exit         int
	}{
		{v4PartialReserved(), `- reserved key: "cfg:settings" (JSON_KEY_RESERVED)`, 0},
		{v4FailedOwnerLimit(), "sync: last sync failed (OWNER_LIMIT_REACHED)", 1},
	} {
		gql, _ := captureSyncPull60(t, map[string]string{"SyncMemory": `{"data":{"syncMemory":` + syncMemoryJSON(t, sp(gitSource), sp(syncedAt), nil, sp(tc.report), "OK") + `}}`})
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs([]string{"memory", "sync", "pull", "acme.com:kb", "--yes", "--server", gql.URL})
		err := root.Execute()
		if exitCodeFor(err) != tc.exit || !strings.Contains(out.String(), tc.want) {
			t.Fatalf("out=%q err=%v, want exit %d and %q", out.String(), err, tc.exit, tc.want)
		}
	}
}
