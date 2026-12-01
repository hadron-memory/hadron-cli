package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3565: Memory.shares answers [] to everyone but the strict owner of a
// personal memory, so an empty table could not tell "shared with nobody" from
// "not yours to see". `memory share list` therefore reads Memory.canSeeShares
// (hadron-server#5840) and refuses with exit 8 and no stdout when it is false.

const (
	shareMemID3565 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	// not visible: what the server answers a grantee (or an impersonated owner)
	hiddenShares3565 = `{"data":{"memory":{"id":"` + shareMemID3565 + `","canSeeShares":false,"shares":[]}}}`
	// visible, with one share
	ownerShares3565 = `{"data":{"memory":{"id":"` + shareMemID3565 + `","canSeeShares":true,"shares":[
		{"role":"reader","createdAt":"2026-06-19T00:00:00Z","grantee":` + memUserJSON + `}]}}}`
	// visible, shared with nobody
	ownerNoShares3565 = `{"data":{"memory":{"id":"` + shareMemID3565 + `","canSeeShares":true,"shares":[]}}}`

	refusal3565 = "memory share list: only this memory's owner can see who it is shared with (exit 8)"
)

func runShareList3565(t *testing.T, resp string, asJSON bool) (stdout string, err error) {
	t.Helper()
	gql, _ := captureGraphQL(t, map[string]string{"MemoryShares": resp})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	args := []string{"memory", "share", "list", shareMemID3565, "--server", gql.URL}
	if asJSON {
		args = append(args, "--json")
	}
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), err
}

func TestShareList3565NotVisibleIsExit8(t *testing.T) {
	// "grantee" and "impersonated owner" reach the CLI as the same answer: the
	// server's false. The CLI reports it; it never decides who is the owner.
	for _, who := range []string{"grantee", "impersonated owner"} {
		for _, asJSON := range []bool{false, true} {
			name := who + "/text"
			if asJSON {
				name = who + "/json"
			}
			t.Run(name, func(t *testing.T) {
				stdout, err := runShareList3565(t, hiddenShares3565, asJSON)
				if err == nil {
					t.Fatalf("exit 0 for a list the caller may not see; stdout:\n%s", stdout)
				}
				if got := exitCodeFor(err); got != exitcode.Forbidden {
					t.Errorf("exit code = %d, want %d (Forbidden): %v", got, exitcode.Forbidden, err)
				}
				if err.Error() != refusal3565 {
					t.Errorf("message = %q, want %q", err.Error(), refusal3565)
				}
				if stdout != "" {
					t.Errorf("a refusal writes nothing to stdout, got:\n%s", stdout)
				}
			})
		}
	}
}

func TestShareList3565VisibleIsUnchanged(t *testing.T) {
	t.Run("json with a share", func(t *testing.T) {
		stdout, err := runShareList3565(t, ownerShares3565, true)
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		var shares []struct {
			Role    string `json:"role"`
			Grantee struct {
				ID string `json:"id"`
			} `json:"grantee"`
		}
		if err := json.Unmarshal([]byte(stdout), &shares); err != nil {
			t.Fatalf("not a JSON array: %v\n%s", err, stdout)
		}
		if len(shares) != 1 || shares[0].Role != "reader" || shares[0].Grantee.ID != "usr1" {
			t.Errorf("shares: %+v", shares)
		}
	})
	t.Run("text with a share", func(t *testing.T) {
		stdout, err := runShareList3565(t, ownerShares3565, false)
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		for _, want := range []string{"GRANTEE ID", "usr1", "reader"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("missing %q in:\n%s", want, stdout)
			}
		}
	})
	t.Run("json shared with nobody stays []", func(t *testing.T) {
		stdout, err := runShareList3565(t, ownerNoShares3565, true)
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		if strings.TrimSpace(stdout) != "[]" {
			t.Errorf("stdout = %q, want []", stdout)
		}
	})
}

// The field answers who may READ the share list. It must never reach a write:
// share create, set-role and rm keep the server's own refusals.
func TestShareList3565OnlyTheListQuerySelectsCanSeeShares(t *testing.T) {
	files, err := filepath.Glob("../api/queries/*.graphql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no query files found: %v", err)
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		// split into top-level operations at each query/mutation keyword
		for _, op := range splitOperations3565(string(b)) {
			if !strings.Contains(op, "canSeeShares") {
				continue
			}
			if !strings.HasPrefix(op, "query MemoryShares(") {
				t.Errorf("%s: only the MemoryShares query may select canSeeShares, found it in:\n%s", filepath.Base(file), firstLine3565(op))
			}
		}
	}
	b, _ := os.ReadFile("../api/queries/memory_access.graphql")
	var found bool
	for _, op := range splitOperations3565(string(b)) {
		if strings.HasPrefix(op, "query MemoryShares(") {
			found = strings.Contains(op, "canSeeShares")
		}
	}
	if !found {
		t.Error("the MemoryShares query must select canSeeShares")
	}
}

func splitOperations3565(src string) []string {
	var ops []string
	cur := ""
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue // a comment may name the field without selecting it
		}
		if strings.HasPrefix(line, "query ") || strings.HasPrefix(line, "mutation ") || strings.HasPrefix(line, "subscription ") || strings.HasPrefix(line, "fragment ") {
			if cur != "" {
				ops = append(ops, cur)
			}
			cur = ""
		}
		cur += line + "\n"
	}
	if cur != "" {
		ops = append(ops, cur)
	}
	return ops
}

func firstLine3565(s string) string {
	if i := strings.Index(s, "\n"); i >= 0 {
		return s[:i]
	}
	return s
}

// A server without the field refuses the document; that refusal is passed on,
// never turned into an empty list (cli#3565: no fallback).
func TestShareList3565ServerWithoutTheFieldIsNeverAnEmptyList(t *testing.T) {
	resp := `{"errors":[{"message":"Cannot query field \"canSeeShares\" on type \"Memory\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	for _, asJSON := range []bool{false, true} {
		stdout, err := runShareList3565(t, resp, asJSON)
		if err == nil {
			t.Fatalf("json=%v: exit 0 against a server without canSeeShares; stdout:\n%s", asJSON, stdout)
		}
		if stdout != "" {
			t.Errorf("json=%v: nothing may reach stdout, got %q", asJSON, stdout)
		}
	}
}
