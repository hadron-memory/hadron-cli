package workflowguards

// hadron-server#6153 moves every file under the server's src/ into per-module folders (src/composition,
// src/modules/<name>, src/tools/<name>), keeping the rest of each path. The drift workflow reads server files
// in two jobs, and each must accept a commit from before the move and one from after it (and one from after the
// schema text was cut into one file per module, which #6153 does next): `schema-drift` checks
// out server main, `snapshot-reproduces` the commit schema/SOURCE records, which stays an older one until the
// snapshot is refreshed. Both sparse lists are applied here by git itself, in non-cone mode as the workflow
// sets it, to a fixture repository in each layout.

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type serverLayout6153 struct {
	name string
	// manifest is the layout's scripts/sdl-export-files.txt: the files the SDL export imports.
	manifest []string
	// read is every other file the schema-drift job reads: the tool registries and the host-operation types.
	read []string
	// other is in the repository and no job reads it.
	other []string
}

var serverLayouts6153 = []serverLayout6153{
	{
		name:     "before the move",
		manifest: []string{"scripts/export-graphql-sdl.mjs", "src/api/graphql/schema/typeDefs.ts", "src/lib/agentTasks/teamMetricsCaps.ts"},
		read: []string{
			"src/mcp/server.ts", "src/mcp/extra/nestedTools.ts", "src/lib/runner/tools/read.ts",
			"src/lib/hostOperations/types.ts",
		},
		other: []string{"README.md", "src/server.ts", "src/lib/other.ts", "src/api/graphql/schema/resolvers.ts"},
	},
	{
		name:     "after the move",
		manifest: []string{"scripts/export-graphql-sdl.mjs", "src/composition/api/graphql/schema/typeDefs.ts", "src/modules/team/lib/agentTasks/teamMetricsCaps.ts"},
		read: []string{
			"src/composition/mcp/server.ts", "src/modules/core/mcp/nodeTools.ts", "src/tools/gh/mcp/extra/nestedTools.ts",
			// a module that has no tools today
			"src/modules/later/mcp/laterTools.ts",
			"src/composition/lib/runner/tools/a.ts", "src/modules/platform/lib/runner/tools/read.ts",
			"src/tools/gh/lib/runner/tools/gh.ts", "src/modules/later/lib/runner/tools/later.ts",
			"src/modules/team/lib/hostOperations/types.ts",
		},
		other: []string{
			"README.md", "src/composition/server.ts", "src/modules/core/lib/other.ts",
			"src/composition/api/graphql/schema/resolvers.ts",
			// a folder named like a registry, deeper than a module's own
			"src/modules/auth/test/mcp/fixture.ts", "src/modules/auth/test/lib/runner/tools/fixture.ts",
		},
	},
	{
		// The schema text is one file per module, joined by the composition's (the manifest lists each part).
		name: "after the schema text was cut into parts",
		manifest: []string{
			"scripts/export-graphql-sdl.mjs", "src/composition/api/graphql/schema/typeDefs.ts",
			"src/shared/api/graphql/schema/typeDefs.ts", "src/modules/auth/api/graphql/schema/typeDefs.ts",
			// a module whose part is cut out later, and a tool's
			"src/modules/later/api/graphql/schema/typeDefs.ts", "src/tools/gh/api/graphql/schema/typeDefs.ts",
			"src/modules/team/lib/agentTasks/teamMetricsCaps.ts",
		},
		read: []string{
			"src/composition/mcp/server.ts", "src/modules/core/mcp/nodeTools.ts", "src/tools/gh/mcp/extra/nestedTools.ts",
			"src/composition/lib/runner/tools/a.ts", "src/modules/platform/lib/runner/tools/read.ts",
			"src/modules/team/lib/hostOperations/types.ts",
		},
		other: []string{
			"README.md", "src/composition/server.ts", "src/modules/core/lib/other.ts",
			// beside a part of the schema text, and not one
			"src/composition/api/graphql/schema/resolvers.ts", "src/modules/auth/api/graphql/schema/resolvers.ts",
			"src/modules/auth/api/graphql/schema/typeDefs.test.ts", "src/modules/auth/module.ts",
			// a file of the same name, deeper than a module's own schema folder or outside one
			"src/modules/auth/test/api/graphql/schema/typeDefs.ts", "src/modules/auth/lib/typeDefs.ts",
			"src/modules/a/b/api/graphql/schema/typeDefs.ts",
		},
	},
}

func git6153(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// sparseCheckout6153 commits the layout's files to a repository and returns the files a clone holds after the
// sparse list is applied the way actions/checkout applies it with sparse-checkout-cone-mode: false (the list
// appended to info/sparse-checkout, then a checkout).
func sparseCheckout6153(t *testing.T, l serverLayout6153, sparse string) []string {
	t.Helper()
	tmp := t.TempDir()
	origin, clone := filepath.Join(tmp, "origin"), filepath.Join(tmp, "clone")
	all := append(append(append([]string{}, l.manifest...), l.read...), l.other...)
	for _, rel := range all {
		p := filepath.Join(origin, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(rel+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git6153(t, origin, "init", "-q")
	git6153(t, origin, "add", "-A")
	git6153(t, origin, "commit", "-q", "--no-gpg-sign", "-m", "x")
	git6153(t, tmp, "clone", "-q", "--no-checkout", origin, clone)
	git6153(t, clone, "config", "core.sparseCheckout", "true")
	info := filepath.Join(clone, ".git", "info", "sparse-checkout")
	if err := os.WriteFile(info, []byte("\n"+strings.TrimRight(sparse, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git6153(t, clone, "checkout", "-q", "--force", "HEAD")
	var got []string
	err := filepath.Walk(clone, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if fi.IsDir() {
			if fi.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(clone, p)
		if err != nil {
			return err
		}
		got = append(got, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	return got
}

func sorted6153(lists ...[]string) []string {
	var all []string
	for _, l := range lists {
		all = append(all, l...)
	}
	sort.Strings(all)
	return all
}

// The schema-drift job: the manifest step, run for real against a stub gh that serves the layout's manifest,
// prints a sparse list under which git checks out exactly the files the job reads, in either layout. A step
// that required typeDefs.ts at one path alone would refuse the other layout's manifest here.
func TestDriftSparseListChecksOutBothServerLayouts6153(t *testing.T) {
	for _, tool := range []string{"bash", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
	}
	script := manifestStepRun3021(t)
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for _, l := range serverLayouts6153 {
		t.Run(l.name, func(t *testing.T) {
			tmp := t.TempDir()
			bin := filepath.Join(tmp, "bin")
			if err := os.MkdirAll(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			manifest := "# generated\n" + strings.Join(l.manifest, "\n") + "\n"
			gh := "case \"$*\" in *commits/HEAD*) echo " + sha + ";; *contents*) printf '%s' '" + manifest + "';; esac"
			if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+gh+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			outFile := filepath.Join(tmp, "github-output")
			out, code := run(t, repoFile(t, "."), []string{
				"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"RUNNER_TEMP=" + tmp, "GITHUB_OUTPUT=" + outFile,
			}, "bash", "-e", "-c", script)
			if code != 0 {
				t.Fatalf("the manifest step refused the layout's manifest (exit %d):\n%s", code, out)
			}
			raw, err := os.ReadFile(outFile)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
			if len(lines) < 4 || lines[0] != "sha="+sha || !strings.HasPrefix(lines[1], "sparse<<") {
				t.Fatalf("the output is not the sha then the sparse block:\n%s", raw)
			}
			sparse := strings.Join(lines[2:len(lines)-1], "\n")
			got := sparseCheckout6153(t, l, sparse)
			want := sorted6153(l.manifest, l.read)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("checked out:\n  %s\nwant exactly what the job reads:\n  %s\nsparse list:\n%s",
					strings.Join(got, "\n  "), strings.Join(want, "\n  "), sparse)
			}
		})
	}
}

// The snapshot-reproduces job: its hand-kept sparse list checks out the files the SDL export imports at a
// recorded commit of either layout, and nothing no job reads.
func TestSnapshotSparseListChecksOutBothServerLayouts6153(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	raw, err := os.ReadFile(repoFile(t, ".github/workflows/schema-drift.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string         `yaml:"name"`
				With map[string]any `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	var sparse string
	for _, s := range wf.Jobs["snapshot-reproduces"].Steps {
		if s.Name == "Check out hadron-server at the recorded commit" {
			sparse, _ = s.With["sparse-checkout"].(string)
			if cone, ok := s.With["sparse-checkout-cone-mode"].(bool); !ok || cone {
				t.Errorf("the list holds file paths, so the checkout must set sparse-checkout-cone-mode: false (got %v)", s.With["sparse-checkout-cone-mode"])
			}
		}
	}
	if strings.TrimSpace(sparse) == "" {
		t.Fatal("no sparse list on the snapshot-reproduces server checkout")
	}
	for _, l := range serverLayouts6153 {
		t.Run(l.name, func(t *testing.T) {
			got := map[string]bool{}
			for _, f := range sparseCheckout6153(t, l, sparse) {
				got[f] = true
			}
			for _, f := range l.manifest {
				if !got[f] {
					t.Errorf("%s, which the export imports, is not checked out; sparse list:\n%s", f, sparse)
				}
			}
			for _, f := range l.other {
				if got[f] {
					t.Errorf("%s is checked out and no job reads it; sparse list:\n%s", f, sparse)
				}
			}
		})
	}
}
