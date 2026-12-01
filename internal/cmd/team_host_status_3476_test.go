package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHostStatusLeaveAloneAndUnknown3476(t *testing.T) {
	cfg := writeHostConfig(t, "    worktrees: [repo/iris]\n  dara:\n    family: codex\n    launch: [x]\n    worktrees: [repo/dara]\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.OperationName {
		case "HostRegistrations":
			_, _ = w.Write([]byte(`{"data":{"hostRegistrations":[]}}`))
		case "GetWorkerLeaveAlone":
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
}
