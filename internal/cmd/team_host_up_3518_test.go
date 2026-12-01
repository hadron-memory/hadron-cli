package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func repairFixture3518(t *testing.T, host any) *hostUpFixture1389 {
	t.Helper()
	fx := newHostUpFixture1389(t)
	fx.present("Iris", 0)
	var hostObj any
	if host != nil {
		hostObj = map[string]any{"id": host}
	}
	body, err := json.Marshal(map[string]any{"data": map[string]any{"worker": map[string]any{"id": "wkr-iris", "terminal": map[string]any{"host": hostObj, "checkedAt": "2026-01-01T00:00:00Z", "reportedAt": "2026-01-01T00:00:01Z", "repair": "RELAUNCH_REFUSED", "repairReason": "NO_LAUNCHER_PROFILE", "repairAttempt": 2}}}})
	if err != nil {
		t.Fatal(err)
	}
	fx.repairRaw = string(body)
	fx.writeDesired("APPLY", hostUpWorker1389{ID: "wkr-iris", Name: "Iris", Desired: "RUNNING", Reason: "LONG_LIVED", Session: "open"})
	return fx
}

func humanRepair3518(t *testing.T, fx *hostUpFixture1389) string {
	return humanRepairHost3518(t, fx, "orca1")
}

func humanRepairHost3518(t *testing.T, fx *hostUpFixture1389, selected string) string {
	t.Helper()
	writeTeamBinding(t)
	setTeamBindingServer(t, fx.srv.URL)
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", fx.srv.URL, "team", "host", "up", "--host", selected, "--worktrees-root", fx.root, "--orca-bin", fx.orcaBin, "--desired-state-file", fx.desired})
	if err := root.Execute(); err != nil {
		t.Fatalf("host up: %v\n%s", err, out.String())
	}
	return out.String()
}

func TestHostUpRepairReportingHostIndicator3518(t *testing.T) {
	for _, tc := range []struct {
		name string
		host any
		want string
	}{
		{"same", "orca1", "orca1 (this host)"},
		{"other", "orca2", "orca2 (another host)"},
		{"unknown", nil, "- (unknown host)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := repairFixture3518(t, tc.host)
			got := humanRepair3518(t, fx)
			for _, want := range []string{"RELAUNCH_UNPROVEN", "the session is open and its agent is missing; the sweep does not relaunch it; the host poller owns relaunch", fmt.Sprintf("last recorded repair: RELAUNCH_REFUSED, NO_LAUNCHER_PROFILE, attempt 2, reporting host %s, checked 2026-01-01T00:00:00Z, reported 2026-01-01T00:00:01Z", tc.want)} {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in %s", want, got)
				}
			}
		})
	}
}

// A conforming server supplies a host; null exercises client tolerance, not a server state.
func TestHostUpRepairNullHostJSONClientTolerance3518(t *testing.T) {
	fx := repairFixture3518(t, nil)
	_, raw, err := fx.run()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Skipped []struct {
			Repair map[string]any `json:"repair"`
		} `json:"skipped"`
	}
	if err = json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Skipped) != 1 {
		t.Fatalf("skipped: %s", raw)
	}
	v, ok := doc.Skipped[0].Repair["hostId"]
	if !ok || v != nil {
		t.Fatalf("hostId must be explicit null: %s", raw)
	}
	if got := humanRepair3518(t, fx); !strings.Contains(got, "reporting host - (unknown host)") {
		t.Fatalf("unknown label missing: %s", got)
	}
}

func TestHostUpRepairHostControlSafe3518(t *testing.T) {
	hostile := "orca1\x1b[31m"
	fx := repairFixture3518(t, hostile)
	_, raw, err := fx.run()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Skipped []struct {
			Repair struct {
				HostID string `json:"hostId"`
			} `json:"repair"`
		} `json:"skipped"`
	}
	if err = json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Skipped) != 1 || doc.Skipped[0].Repair.HostID != hostile {
		t.Fatalf("raw host altered: %s", raw)
	}
	// Match the rendered hostile ID to the selected ID: comparing after
	// sanitizing would incorrectly call this the same host.
	selected := "orca1 [31m"
	fx.registryHost = selected
	body, err := os.ReadFile(fx.desired)
	if err != nil {
		t.Fatal(err)
	}
	var desired map[string]any
	if err = json.Unmarshal(body, &desired); err != nil {
		t.Fatal(err)
	}
	desired["hostId"] = selected
	body, err = json.Marshal(desired)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(fx.desired, body, 0600); err != nil {
		t.Fatal(err)
	}
	got := humanRepairHost3518(t, fx, selected)
	if strings.Contains(got, "\x1b") || !strings.Contains(got, "orca1 [31m (another host)") {
		t.Fatalf("unsafe output or raw comparison lost: %q", got)
	}
}

func TestHostUpRepairProvenanceHelp3518(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "host", "up", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	want := "JSON `repair` includes `hostId` (the reporting host id or null), `checkedAt` (when the host checked) and `reportedAt` (when the server stored the report). Human detail identifies the reporting host as this host, another host, or unknown. A report can be stale or from another host; it is not proof of the poller's present state."
	if !strings.Contains(strings.Join(strings.Fields(out.String()), " "), want) {
		t.Fatalf("help lacks provenance paragraph: %s", out.String())
	}
}
