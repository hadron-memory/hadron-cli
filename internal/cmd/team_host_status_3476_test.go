package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestHostStatusLeaveAloneAndUnknown3476(t *testing.T) {
	cfg := writeHostConfig(t, "    worktrees: [repo/iris]\n  dara:\n    family: codex\n    launch: [x]\n    worktrees: [repo/dara]\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hk_host_key" {
			t.Error("host status did not use the host key")
		}
		if r.Header.Get("X-Hadron-Session") != "" {
			t.Error("host status read carried a worker session")
		}
		var req struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.OperationName {
		case "HostRegistrations":
			_, _ = w.Write([]byte(`{"data":{"hostRegistrations":[]}}`))
		case "HostStatusLeaveAlone":
			if req.Variables["ref"] == "iris" {
				_, _ = w.Write([]byte(`{"data":{"worker":{"id":"w1","leaveAlone":true}}}`))
			} else {
				_, _ = w.Write([]byte(`{"data":{"worker":{"id":"w2","leaveAlone":null}}}`))
			}
		default:
			t.Errorf("unexpected operation %s", req.OperationName)
		}
	}))
	defer srv.Close()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "host", "status", "--config", cfg, "--server", srv.URL, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var d struct {
		Workers []struct {
			Worker     string `json:"worker"`
			LeaveAlone *bool  `json:"leaveAlone"`
		} `json:"workers"`
	}
	if !strings.Contains(out.String(), `"leaveAlone": null`) {
		t.Fatalf("unknown marker must be present as null: %s", out.String())
	}
	if err := json.Unmarshal([]byte(out.String()), &d); err != nil {
		t.Fatal(err)
	}
	seen := map[string]*bool{}
	for _, w := range d.Workers {
		seen[w.Worker] = w.LeaveAlone
	}
	if seen["iris"] == nil || !*seen["iris"] {
		t.Errorf("marked worker missing: %s", out.String())
	}
	if _, ok := seen["dara"]; !ok || seen["dara"] != nil {
		t.Errorf("unreadable marker not unknown: %s", out.String())
	}
	f, human := testFactory(t)
	root = NewRootCmd(f)
	root.SetArgs([]string{"team", "host", "status", "--config", cfg, "--server", srv.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"LEAVE ALONE", "true", "unknown"} {
		if !strings.Contains(human.String(), want) {
			t.Errorf("human status lacks %q: %s", want, human.String())
		}
	}
}

func TestHostStatusStillRefusesIncompleteLaunchProfiles3476(t *testing.T) {
	for _, tc := range []struct{ name, profile, want string }{
		{"no profile", "", "launcher_profile"},
		{"unsupported family", "    launcher_profile: {family: private.a, mode: long, account: holger}\n", "no launch template"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := orcaWorkerConfig(t, tc.profile, orcaTop)
			if tc.name == "unsupported family" {
				raw, err := os.ReadFile(cfg)
				if err != nil {
					t.Fatal(err)
				}
				raw = []byte(strings.Replace(string(raw), "family: claude\n", "family: private.a\n", 1))
				if err = os.WriteFile(cfg, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := runHostStatus(t, cfg)
			if err == nil || !strings.Contains(err.Error(), "iris") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v; want worker and %s", err, tc.want)
			}
		})
	}
}

func TestHostStatusLargeRosterMarkers3476(t *testing.T) {
	var extra strings.Builder
	extra.WriteString("    worktrees: [repo/iris]\n")
	for i := 0; i < 105; i++ {
		fmt.Fprintf(&extra, "  worker%03d:\n    family: codex\n    launch: [x]\n    worktrees: [repo/w%03d]\n", i, i)
	}
	cfg := writeHostConfig(t, extra.String())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OperationName string `json:"operationName"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req.OperationName == "HostRegistrations" {
			_, _ = w.Write([]byte(`{"data":{"hostRegistrations":[]}}`))
			return
		}
		time.Sleep(60 * time.Millisecond)
		_, _ = w.Write([]byte(`{"data":{"worker":{"id":"w","leaveAlone":true}}}`))
	}))
	defer srv.Close()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "host", "status", "--config", cfg, "--server", srv.URL, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Workers []struct {
			Worker     string `json:"worker"`
			LeaveAlone *bool  `json:"leaveAlone"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Workers) != 106 {
		t.Fatalf("got %d workers", len(got.Workers))
	}
	for _, w := range got.Workers {
		if w.LeaveAlone == nil || !*w.LeaveAlone {
			t.Fatalf("worker %s missing marker", w.Worker)
		}
	}
}
