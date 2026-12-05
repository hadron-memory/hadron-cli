package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

func TestUsageAllSkippedReportsFailureWithoutWrites3228(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "usage.yaml")
	body := "memory: hrn:mem:acme.com:team\naccounts:\n  - label: unknown\n    configDir: " + filepath.Join(root, "missing") + "\n    family: deepseek\n"
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	srv, us := newUsageServer(t, noObjects)
	f, out := testFactory(t)
	var stderr strings.Builder
	f.IOStreams.ErrOut = &stderr
	cmd := NewRootCmd(f)
	cmd.SetArgs([]string{"team", "usage", "collect", "--config", cfg, "--json", "--server", srv.URL})
	err := cmd.Execute()
	if exitcode.FromError(err) != exitcode.Error || len(us.creates) != 0 || len(us.finds) != 0 {
		t.Fatalf("err=%v writes=%v reads=%v", err, us.creates, us.finds)
	}
	var got struct {
		Records []any `json:"records"`
		Skipped []struct {
			Label  string `json:"label"`
			Family string `json:"family"`
			Reason string `json:"reason"`
		} `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatal(err)
	}
	if got.Records == nil || len(got.Records) != 0 || len(got.Skipped) != 1 || got.Skipped[0].Label != "unknown" || got.Skipped[0].Family != "deepseek" || got.Skipped[0].Reason != "no usage reader" {
		t.Fatalf("output: %s", out.String())
	}
	if !strings.Contains(stderr.String(), "unknown") || !strings.Contains(stderr.String(), "no usage reader") {
		t.Fatalf("stderr=%q", stderr.String())
	}
}

func TestUsageShowReportsUnsupportedConfigWithoutInventingRecord3228(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "usage.yaml")
	body := "memory: hrn:mem:acme.com:team\naccounts:\n  - label: unknown\n    configDir: " + filepath.Join(root, "missing") + "\n    family: deepseek\n"
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	srv, us := newUsageServer(t, noObjects)
	f, out := testFactory(t)
	var stderr strings.Builder
	f.IOStreams.ErrOut = &stderr
	cmd := NewRootCmd(f)
	cmd.SetArgs([]string{"team", "usage", "show", "--config", cfg, "--json", "--server", srv.URL})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Accounts []any `json:"accounts"`
	}
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatal(err)
	}
	if got.Accounts == nil || len(got.Accounts) != 0 || len(us.creates) != 0 {
		t.Fatalf("output=%s writes=%v", out.String(), us.creates)
	}
	if !strings.Contains(stderr.String(), "unknown") || !strings.Contains(stderr.String(), "no usage reader") {
		t.Fatalf("stderr=%q", stderr.String())
	}
}

func TestUsageMixedWarnsOnStderrForJSON3228(t *testing.T) {
	root := t.TempDir()
	known := filepath.Join(root, "known")
	if err := os.MkdirAll(filepath.Join(known, "hadron-usage"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(root, "usage.yaml")
	body := "memory: hrn:mem:acme.com:team\naccounts:\n  - label: unknown\n    configDir: " + filepath.Join(root, "missing") + "\n    family: deepseek\n  - label: known\n    configDir: " + known + "\n    family: claude\n"
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	srv, us := newUsageServer(t, noObjects)
	f, out := testFactory(t)
	var stderr strings.Builder
	f.IOStreams.ErrOut = &stderr
	cmd := NewRootCmd(f)
	cmd.SetArgs([]string{"team", "usage", "collect", "--config", cfg, "--json", "--server", srv.URL})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Records []any `json:"records"`
		Skipped []struct {
			Label  string `json:"label"`
			Family string `json:"family"`
			Reason string `json:"reason"`
		} `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatal(err)
	}
	if len(us.creates) != 1 || len(got.Records) != 1 || len(got.Skipped) != 1 || got.Skipped[0].Label != "unknown" || got.Skipped[0].Family != "deepseek" || got.Skipped[0].Reason != "no usage reader" {
		t.Fatalf("output=%s writes=%v", out.String(), us.creates)
	}
	if !strings.Contains(stderr.String(), "unknown (deepseek): no usage reader; skipped") {
		t.Fatalf("stderr=%q", stderr.String())
	}
}
