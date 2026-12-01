package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A server predating #5656 rejects either new ObjectList field before execution.
// Both team usage consumers must keep using the old document, without a retry.
func TestTeamUsageOldServer3544(t *testing.T) {
	for _, action := range []string{"show", "collect"} {
		t.Run(action, func(t *testing.T) {
			cfg, _, _ := usageFixture(t)
			finds, creates := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					_, _ = io.WriteString(w, `{"capabilities":[]}`)
					return
				}
				var req struct {
					OperationName string `json:"operationName"`
					Query         string `json:"query"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch req.OperationName {
				case "FindObjects":
					finds++
					if strings.Contains(req.Query, "degraded") || strings.Contains(req.Query, "encryptedLeftOut") {
						_, _ = io.WriteString(w, `{"errors":[{"message":"Cannot query field \"degraded\" on type \"ObjectList\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`)
						return
					}
					_, _ = io.WriteString(w, noObjects)
				case "CreateObject":
					creates++
					_, _ = io.WriteString(w, `{"data":{"createObject":{"id":"obj"}}}`)
				default:
					t.Errorf("unexpected operation %q", req.OperationName)
				}
			}))
			defer srv.Close()
			out, err := runUsage(t, srv.URL, action, "--config", cfg, "--json")
			if err != nil {
				t.Fatalf("%s on old server: %v", action, err)
			}
			if finds != 1 {
				t.Fatalf("find requests = %d, want 1", finds)
			}
			if action == "show" && !strings.Contains(out, `"accounts": []`) {
				t.Fatalf("show output: %s", out)
			}
			if action == "collect" && creates != 2 {
				t.Fatalf("collect created %d records, want 2", creates)
			}
		})
	}
}
