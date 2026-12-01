package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// hadron-cli#3506 at the command level (blind F2 at a3adb3a7): version 3
// reports through `memory get` and `memory sync pull`, text, --json and exit.

func v3PartialOversize() string {
	return `{"version":3,"outcome":"partial","recordedAt":"` + recordedAt + `","entries":[{"kind":"oversize","loc":"big:node","code":"NODE_CONTENT_TOO_LARGE"}]}`
}

func v3FailedOwnerLimit() string {
	return `{"version":3,"outcome":"failed","recordedAt":"` + recordedAt + `","entries":[],"code":"OWNER_LIMIT_REACHED"}`
}

func TestMemoryGetSyncReportV3_3506(t *testing.T) {
	for _, tc := range []struct{ report, want string }{
		{v3PartialOversize(), `- too large: "big:node" (NODE_CONTENT_TOO_LARGE)`},
		{v3FailedOwnerLimit(), "sync: last sync failed (OWNER_LIMIT_REACHED)"},
	} {
		m := syncMemoryJSON(t, sp(gitSource), sp(syncedAt), nil, sp(tc.report), "OK")
		out, err := runMemoryGetSync(t, m, false)
		if err != nil || !strings.Contains(out, tc.want) {
			t.Fatalf("out=%q err=%v, want %q", out, err, tc.want)
		}
		dto := memoryGetSyncJSON(t, m)
		rep, _ := dto["syncReport"].(map[string]any)
		if dto["syncReportStatus"] != "recorded" || rep["version"] != float64(3) {
			t.Fatalf("json = %v", dto)
		}
	}
}

// sync pull: a v3 partial report is a recorded, non-clean success (exit 0);
// a v3 failed report exits 1 and is recorded, code and all.
func TestMemorySyncPullV3_3506(t *testing.T) {
	for _, tc := range []struct {
		name, report string
		exit         int
		code         any
	}{
		{"partial oversize", v3PartialOversize(), 0, nil},
		{"failed owner limit", v3FailedOwnerLimit(), 1, "OWNER_LIMIT_REACHED"},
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
			if dto["clean"] != false || dto["syncReportStatus"] != "recorded" || rep["version"] != float64(3) || rep["code"] != tc.code {
				t.Fatalf("json = %v", dto)
			}
		})
	}
	// Text: the failed v3 report prints its code.
	gql, _ := captureSyncPull60(t, map[string]string{"SyncMemory": `{"data":{"syncMemory":` + syncMemoryJSON(t, sp(gitSource), sp(syncedAt), nil, sp(v3FailedOwnerLimit()), "OK") + `}}`})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "sync", "pull", "acme.com:kb", "--yes", "--server", gql.URL})
	err := root.Execute()
	if exitCodeFor(err) != 1 || !strings.Contains(out.String(), "sync: last sync failed (OWNER_LIMIT_REACHED)") {
		t.Fatalf("out=%q err=%v", out.String(), err)
	}
}
