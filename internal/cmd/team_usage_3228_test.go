package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUsageCollectSkipsUnsupportedFamily3228(t *testing.T) {
	root := t.TempDir()
	known := filepath.Join(root, "known")
	if err := os.MkdirAll(filepath.Join(known, "hadron-usage"), 0700); err != nil {
		t.Fatal(err)
	}
	snapshot := `{"observedAt":1793476800,"five_hour":{"used_percentage":42.5,"resets_at":1793481600}}`
	if err := os.WriteFile(filepath.Join(known, "hadron-usage", "rate-limits.json"), []byte(snapshot), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(root, "usage.yaml")
	body := "memory: hrn:mem:acme.com:team\naccounts:\n  - label: unknown\n    configDir: " + filepath.Join(root, "unknown") + "\n    family: deepseek\n  - label: known\n    configDir: " + known + "\n    family: claude\n"
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	srv, us := newUsageServer(t, noObjects)
	out, err := runUsage(t, srv.URL, "collect", "--config", cfg, "--json")
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if len(us.creates) != 1 || fieldsOf(t, us.creates[0])["label"] != "known" {
		t.Fatalf("writes: %+v", us.creates)
	}
	if !strings.Contains(out, "unknown") || !strings.Contains(out, "no usage reader") {
		t.Fatalf("missing skip report: %s", out)
	}
	srvText, textWrites := newUsageServer(t, noObjects)
	f, text := testFactory(t)
	var stderr strings.Builder
	f.IOStreams.ErrOut = &stderr
	rootCmd := NewRootCmd(f)
	rootCmd.SetArgs([]string{"team", "usage", "collect", "--config", cfg, "--server", srvText.URL})
	err = rootCmd.Execute()
	if err != nil || len(textWrites.creates) != 1 || !strings.Contains(stderr.String(), "unknown (deepseek): no usage reader; skipped") {
		t.Fatalf("text=%q stderr=%q writes=%d err=%v", text.String(), stderr.String(), len(textWrites.creates), err)
	}
}

func TestUsageCollectJSONEmptySkipped3228(t *testing.T) {
	cfg, _, _ := usageFixture(t)
	srv, _ := newUsageServer(t, noObjects)
	out, err := runUsage(t, srv.URL, "collect", "--config", cfg, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Skipped []any `json:"skipped"`
		Records []any `json:"records"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Skipped == nil || len(got.Skipped) != 0 || got.Records == nil {
		t.Fatalf("unexpected arrays: %s", out)
	}
}
