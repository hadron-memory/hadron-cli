package cmd

import (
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
}
