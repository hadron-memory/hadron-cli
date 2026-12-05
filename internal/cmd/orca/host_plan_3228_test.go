package orca

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestHostRosterAcceptsNewFamily3228(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "roster.json")
	body := fmt.Sprintf(`{"version":1,"app":"hrn:app:example.com:team","workers":[{"worker":"Alex","repo":%q,"family":"deepseek"}]}`, dir)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readHostRoster(path); err != nil {
		t.Fatalf("valid new family rejected: %v", err)
	}
}

func TestHostRosterNormalizesAndValidatesFamily3228(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		in, want string
		valid    bool
	}{{" ANTHROPIC ", "claude", true}, {"OpenAI", "codex", true}, {"DeepSeek.v2", "deepseek.v2", true}, {"bad/family", "", false}, {"", "", false}, {strings.Repeat("a", 64), strings.Repeat("a", 64), true}, {strings.Repeat("a", 65), "", false}} {
		t.Run(tc.in, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "roster.json")
			body := fmt.Sprintf(`{"version":1,"app":"hrn:app:example.com:team","workers":[{"worker":"Alex","repo":%q,"family":%q}]}`, dir, tc.in)
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := readHostRoster(path)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
			if err == nil && got.Workers[0].Family != tc.want {
				t.Fatalf("family %q", got.Workers[0].Family)
			}
		})
	}
}

func TestHostPlanNewFamilyReachesReadOnlyPlanner3228(t *testing.T) {
	repo := hostRepo1635(t)
	path := roster1635(t, repo, "Iris")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), `"codex"`, `"deepseek"`, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	calls := []string{}
	env := fakePlan1635(hostInventory{Repos: map[string]string{repo: "common"}}, &calls)
	env.Worker = func(context.Context, string, string) (hostWorkerIdentity, error) {
		return hostWorkerIdentity{ID: "id-iris", AppID: "app-id", Family: "deepseek"}, nil
	}
	before := snapshotHost1635(t, repo)
	dto, code, out := executePlan1635(t, path, env)
	if code != 0 || !dto.Complete || !dto.ReadOnly || len(dto.Workers) != 1 || dto.Workers[0].Family != "deepseek" || len(dto.Conflicts) != 0 {
		t.Fatalf("code=%d output=%s", code, out)
	}
	if !reflect.DeepEqual(before, snapshotHost1635(t, repo)) {
		t.Fatal("planner changed host state")
	}
}
