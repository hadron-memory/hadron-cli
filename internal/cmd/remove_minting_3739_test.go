package cmd

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3739: minting is removed from the platform. These pins hold the client
// leg: no command or flag offers it, no operation asks for it, and no read
// shows it — including against a server that still answers the mint fields.

func TestNoMintCommandOrFlag3739(t *testing.T) {
	for _, args := range [][]string{
		{"spec", "mint", "-m", specMem},
		{"spec", "mint", "-m", specMem, "--yes"},
		{"node", "mint", "-m", specMem},
		{"spec", "list", "-m", specMem, "--minted"},
		{"spec", "list", "-m", specMem, "--unminted"},
		{"app", "nodes", "acme.com:team", "--minted"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(args, "--server", gql.URL))
			if got := exitCodeFor(root.Execute()); got != exitcode.Usage {
				t.Errorf("exit = %d, want %d", got, exitcode.Usage)
			}
			if len(captured) != 0 {
				t.Errorf("a removed command or flag must send nothing, sent %v", captured)
			}
		})
	}
}

const approvedBatch3739 = `{"data":{"nodeBatch":{"truncated":false,"omitted":[],"unavailable":[],"nodes":[{"id":"%ID%","revision":4,"authorship":null,"contentValidation":null,"approvalStatus":{"state":"APPROVED","approval":null},"mintStatus":{"minted":true,"mintedAt":"2026-10-01T23:00:00Z","mintedBy":null,"mintedByInfo":"app:abc","revision":4,"hash":"aaaa"}}]}}}`

func TestNodeGetShowsNoMint3739(t *testing.T) {
	for _, asJSON := range []bool{true, false} {
		gql, captured := captureGraphQL(t, map[string]string{
			"ResolveUrn":                resolveNodeJSON,
			"GetNode":                   `{"data":{"node":` + nodeDetailJSON + `}}`,
			"NodeLiveRevisionsApproved": strings.Replace(approvedBatch3739, "%ID%", "n1", 1),
		})
		f, out := testFactory(t)
		root := NewRootCmd(f)
		args := []string{"node", "get", nodeURN, "--server", gql.URL}
		if asJSON {
			args = append(args, "--json")
		}
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("json=%t: %v", asJSON, err)
		}
		if strings.Contains(strings.ToLower(out.String()), "mint") {
			t.Errorf("json=%t: the mint mark is still shown:\n%s", asJSON, out.String())
		}
		if !strings.Contains(out.String(), "APPROVED") {
			t.Errorf("json=%t: approval must stay:\n%s", asJSON, out.String())
		}
		if _, sent := captured["NodeLiveRevisionsMinted"]; sent {
			t.Errorf("json=%t: the mint read was still sent", asJSON)
		}
	}
}

func TestSpecListShowsNoMint3739(t *testing.T) {
	for _, asJSON := range []bool{true, false} {
		gql, captured := captureGraphQL(t, map[string]string{
			"FindNodes":                 `{"data":{"nodes":[` + specNodeList("msg:010:02", `["spec"]`) + `]}}`,
			"SpecMemory":                memoryExistsJSON,
			"SpecPlaceholderScan":       placeholderScanJSON(map[string]bool{}),
			"NodeLiveRevisionsApproved": strings.Replace(approvedBatch3739, "%ID%", "id-msg:010:02", 1),
		})
		f, out := testFactory(t)
		root := NewRootCmd(f)
		args := []string{"spec", "list", "-m", specMem, "--server", gql.URL}
		if asJSON {
			args = append(args, "--json")
		}
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("json=%t: %v", asJSON, err)
		}
		if strings.Contains(strings.ToLower(out.String()), "mint") {
			t.Errorf("json=%t: the mint mark is still shown:\n%s", asJSON, out.String())
		}
		if !strings.Contains(out.String(), "APPROVED") {
			t.Errorf("json=%t: approval must stay:\n%s", asJSON, out.String())
		}
		for _, op := range []string{"NodeLiveRevisionsMinted", "SpecCorpusState"} {
			if _, sent := captured[op]; sent {
				t.Errorf("json=%t: %s was still sent", asJSON, op)
			}
		}
	}
}

// A server older than hadron-server#6252 refuses the governed replace door on a
// selection holding a minted spec. The preview falls back to the generic door,
// which such a server serves; nothing was written by the refused call.
func TestSpecReplaceOlderServerRefusalUsesGenericDoor3739(t *testing.T) {
	for _, refusal := range []string{
		`{"errors":[{"message":"refused","extensions":{"code":"SEARCH_REPLACE_NOT_DRAFT"}}]}`,
		`{"errors":[{"message":"Cannot query field \"searchReplaceInSpecNodes\" on type \"Mutation\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`,
	} {
		gql, captured := captureGraphQL(t, map[string]string{
			"FindNodes":                `{"data":{"nodes":[` + specNodeListWithRole("msg:010:02", `["spec"]`) + `]}}`,
			"SearchReplaceInSpecNodes": refusal,
			"SearchReplaceInNodes":     noMatchReplaceResp(0),
		})
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs([]string{"spec", "replace", "x", "y", "-m", specMem, "--dry-run", "--server", gql.URL})
		if err := root.Execute(); err != nil {
			t.Fatalf("%s: %v", refusal, err)
		}
		if _, sent := captured["SearchReplaceInNodes"]; !sent {
			t.Errorf("%s: the generic door was not used", refusal)
		}
		if _, sent := captured["SpecCorpusState"]; sent {
			t.Errorf("%s: the corpus state was still read", refusal)
		}
	}
}

// Any other refusal of the governed door is the answer, never a reason to try
// the other door. MIXED_CORPUS is one: it means the selection is not (or is no
// longer) wholly in the memory, and the generic door has no memory scope.
func TestSpecReplaceOtherRefusalDoesNotChangeDoor3739(t *testing.T) {
	for code, want := range map[string]int{
		"SPEC_CORPUS_BUSY":            exitcode.Conflict,
		"SEARCH_REPLACE_MIXED_CORPUS": 0, // any failure
	} {
		for _, mode := range []string{"--dry-run", "--yes"} {
			gql, captured := captureGraphQL(t, map[string]string{
				"FindNodes":                `{"data":{"nodes":[` + specNodeListWithRole("msg:010:02", `["spec"]`) + `]}}`,
				"SearchReplaceInSpecNodes": `{"errors":[{"message":"refused","extensions":{"code":"` + code + `"}}]}`,
				"SearchReplaceInNodes":     noMatchReplaceResp(0),
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"spec", "replace", "x", "y", "-m", specMem, mode, "--server", gql.URL})
			got := exitCodeFor(root.Execute())
			if got == exitcode.OK || (want != 0 && got != want) {
				t.Errorf("%s %s: exit = %d", code, mode, got)
			}
			if _, sent := captured["SearchReplaceInNodes"]; sent {
				t.Errorf("%s %s: must not fall back to the generic door", code, mode)
			}
		}
	}
}

// A server old enough to refuse the reference report on a minted corpus must
// not fail lint for it: lint reported no such findings there before.
func TestSpecLintOlderServerMintedCorpusStillLints3739(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"FindNodes": `{"data":{"nodes":[` + specNodeList("msg:010:02", `["spec","p1"]`) + `]}}`,
		"NodeBatch": `{"data":{"nodeBatch":{"truncated":false,"omitted":[],"unavailable":[],"nodes":[` +
			specBatchNode("msg:010:02") + `]}}}`,
		"Memories":                     memListMicromentorJSON,
		"GetMemory":                    memGetVectorEnabledJSON,
		"SpecMemory":                   memoryExistsJSON,
		"SpecPlaceholderScan":          placeholderScanJSON(map[string]bool{}),
		"SpecUnresolvedReferencesPage": `{"errors":[{"message":"refused","extensions":{"code":"SPEC_CORPUS_NOT_DRAFT"}}]}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "lint", "--all", "-m", specMem, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("lint: %v\n%s", err, out.String())
	}
}

// The issue's Done-when, as a grep: no reference to the mint surface outside
// the allowlist below. Tests are not scanned (they hold the old names to prove
// the CLI ignores them), nor are the schema snapshot and generated code, which
// mirror the server until hadron-server#6253 removes the fields; the operation
// documents inside the generated code are checked separately.
var (
	mintSurface3739 = regexp.MustCompile(`mintStatus|MintStatus|corpusState|CorpusState|corpusMintedAt|CorpusMintedAt|` +
		`[mM]intMemoryNodes|[mM]intSpecCorpus|SpecCorpusMint|SpecMint|NodeMint|spec mint\b|node mint\b|[uU]nminted|` +
		`\| mint -m|approval/mint|, mint$|\bmint (record|stale|filter|state|status|mark|report|check|maintenance)`)
	mintWord3739 = regexp.MustCompile(`(?i)\bminted\b`)

	// Files where "minted" is about a token, key, ticket, run, grant or id.
	otherMinting3739 = map[string]bool{
		"internal/api/errors.go":                true,
		"internal/api/queries/auth.graphql":     true,
		"internal/api/queries/memories.graphql": true,
		"internal/api/queries/runs.graphql":     true,
		"internal/api/queries/team.graphql":     true,
		"internal/cmd/app/keycreate.go":         true,
		"internal/cmd/auth/token.go":            true,
		"internal/cmd/chat/chat.go":             true,
		"internal/cmd/chat/post.go":             true,
		"internal/cmd/connection/connect.go":    true,
		"internal/cmd/memory/linkuser.go":       true,
		"internal/cmd/memory/memory.go":         true,
		"internal/cmd/node/add.go":              true,
		"internal/cmd/node/import.go":           true,
		"internal/cmd/org/signing.go":           true,
		"internal/cmd/team/host_join.go":        true,
		"internal/cmd/team/session.go":          true,
		"internal/cmd/ticket/common.go":         true,
		"internal/cmd/ticket/ls.go":             true,
		"internal/cmd/ticket/mint.go":           true,
		"internal/cmd/ticket/ticket.go":         true,
		"internal/secretfile/secretfile.go":     true,
		".github/workflows/schema-drift.yml":    true,
	}

	// agentic-usage.md: unrelated minting (tokens, URNs, tickets, names, keys).
	// That file is not exempt as a whole; each line is named by its words, and
	// only the bare word is excused, never an identifier of the mint surface.
	otherMintingLines3739 = regexp.MustCompile(`personal access tokens, minted with|auth token create --help|team host join \[--label|\*\*re-minted\*\*|the minted-name gate|ledger — minted / consumed-by-which-run`)

	// Exact lines kept on purpose.
	keptMintLines3739 = []*regexp.Regexp{
		// Until the schema drops NodeFilter.minted, genqlient must be told to
		// omit it; without this line the CLI would send "minted": null.
		regexp.MustCompile(`^# @genqlient\(for: "NodeFilter\.minted", omitempty: true\)$`),
		// A status word of the external decision registry the ledger parses.
		regexp.MustCompile(`"Codified \(unminted\)"|Codified \(unminted\)`),
		// The coverage matrix names the deprecated server arguments the CLI does
		// not send, until hadron-server#6253 drops them.
		regexp.MustCompile(`^(Mutation\.moveNode\(requireUnminted\)|Query\.(appNodesPage|findNodes)\(filter\.minted\)) +excluded deprecated: `),
	}
)

func TestNoMintSurfaceRemains3739(t *testing.T) {
	root := filepath.Join("..", "..")
	var found []string
	for _, dir := range []string{"cmd", "internal", "docs/how-to", ".github", "README.md"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if strings.HasSuffix(rel, "_test.go") || strings.Contains(rel, "/testdata/") || strings.HasPrefix(rel, "internal/api/gen/") {
				return nil
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
		lines:
			for i, line := range strings.Split(string(body), "\n") {
				word := mintWord3739.MatchString(line) && !otherMinting3739[rel] && !otherMintingLines3739.MatchString(line)
				if !mintSurface3739.MatchString(line) && !word {
					continue
				}
				for _, kept := range keptMintLines3739 {
					if kept.MatchString(line) {
						continue lines
					}
				}
				found = append(found, rel+":"+strconv.Itoa(i+1)+": "+strings.TrimSpace(line))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(found) > 0 {
		t.Errorf("%d line(s) still name minting:\n%s", len(found), strings.Join(found, "\n"))
	}
}

func TestNoOperationSelectsMintFields3739(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "api", "gen", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	docs := regexp.MustCompile("(?s)_Operation = `(.*?)`").FindAllStringSubmatch(string(body), -1)
	if len(docs) < 100 {
		t.Fatalf("found only %d operation documents; the pattern no longer matches the generated code", len(docs))
	}
	field := regexp.MustCompile(`\b(mintStatus|NodeMintStatus|corpusState|corpusMintedAt|mintMemoryNodes|mintSpecCorpus|minted)\b`)
	for _, doc := range docs {
		if m := field.FindString(doc[1]); m != "" {
			t.Errorf("an operation still names %q:\n%s", m, doc[1])
		}
	}
}

// The filter input still has the field until hadron-server#6253, so a listing
// must keep omitting it rather than send "minted": null.
func TestAppNodesOmitsRemovedFilter3739(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{"AppNodesPage": emptyAppPage1642})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "nodes", "acme.com:team", "--prefix", "x", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(captured["AppNodesPage"]), "mint") {
		t.Errorf("the removed filter reached the wire: %s", captured["AppNodesPage"])
	}
}

// A compatibility refusal counts only when it is the whole answer: another
// error beside it is a failure to report, never a reason to change door.
func TestSpecReplaceMixedEnvelopeDoesNotChangeDoor3739(t *testing.T) {
	const notDraft = `{"message":"refused","extensions":{"code":"SEARCH_REPLACE_NOT_DRAFT"}}`
	const noMutation = `{"message":"Cannot query field \"searchReplaceInSpecNodes\" on type \"Mutation\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`
	for _, envelope := range []string{
		notDraft + `,{"message":"no","extensions":{"code":"FORBIDDEN"}}`,
		notDraft + `,{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR"}}`,
		noMutation + `,{"message":"no","extensions":{"code":"FORBIDDEN"}}`,
	} {
		gql, captured := captureGraphQL(t, map[string]string{
			"FindNodes":                `{"data":{"nodes":[` + specNodeListWithRole("msg:010:02", `["spec"]`) + `]}}`,
			"SearchReplaceInSpecNodes": `{"errors":[` + envelope + `]}`,
			"SearchReplaceInNodes":     noMatchReplaceResp(0),
		})
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs([]string{"spec", "replace", "x", "y", "-m", specMem, "--yes", "--server", gql.URL})
		if exitCodeFor(root.Execute()) == exitcode.OK {
			t.Errorf("%s: exit 0", envelope)
		}
		if _, sent := captured["SearchReplaceInNodes"]; sent {
			t.Errorf("%s: fell back to the generic door", envelope)
		}
	}
}

// A server without the governed mutation also rejects its input type; both
// errors together are still only that absence.
func TestSpecReplaceServerWithoutTheDoorStillFallsBack3739(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"FindNodes": `{"data":{"nodes":[` + specNodeListWithRole("msg:010:02", `["spec"]`) + `]}}`,
		"SearchReplaceInSpecNodes": `{"errors":[{"message":"Unknown type \"SpecSearchReplaceInput\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},` +
			`{"message":"Cannot query field \"searchReplaceInSpecNodes\" on type \"Mutation\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`,
		"SearchReplaceInNodes": noMatchReplaceResp(0),
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "replace", "x", "y", "-m", specMem, "--dry-run", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, sent := captured["SearchReplaceInNodes"]; !sent {
		t.Error("the generic door was not used")
	}
}

func TestSpecLintMixedRefusalStillFails3739(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"FindNodes": `{"data":{"nodes":[` + specNodeList("msg:010:02", `["spec","p1"]`) + `]}}`,
		"NodeBatch": `{"data":{"nodeBatch":{"truncated":false,"omitted":[],"unavailable":[],"nodes":[` +
			specBatchNode("msg:010:02") + `]}}}`,
		"Memories":            memListMicromentorJSON,
		"GetMemory":           memGetVectorEnabledJSON,
		"SpecMemory":          memoryExistsJSON,
		"SpecPlaceholderScan": placeholderScanJSON(map[string]bool{}),
		"SpecUnresolvedReferencesPage": `{"errors":[{"message":"refused","extensions":{"code":"SPEC_CORPUS_NOT_DRAFT"}},` +
			`{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "lint", "--all", "-m", specMem, "--json", "--server", gql.URL})
	if err := root.Execute(); err == nil {
		t.Fatalf("lint reported success:\n%s", out.String())
	}
}
