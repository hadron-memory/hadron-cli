package cmd

import (
	"encoding/json"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// Draft spec corpora and minting (hadron-server#1447, cli#777).

const notDraftErr = `{"errors":[{"message":"Only a draft spec corpus can reserve a citation: this memory is minted.","extensions":{"code":"SPEC_CORPUS_NOT_DRAFT"}}]}`

const placeholderBlocker = `[{"kind":"PLACEHOLDER","rule":null,"loc":"pas:010:04","targetLoc":null,"message":"reserved, not written"}]`

// newVarServer is a fake GraphQL server whose answer depends on the request's
// variables as well as its operation — what the mint flow needs, since the
// check and the real mint are the SAME operation told apart by dryRun.
func newVarServer(t *testing.T, respond func(op string, vars json.RawMessage) string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			OperationName string          `json:"operationName"`
			Variables     json.RawMessage `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(respond(body.OperationName, body.Variables)))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSpecReserveSendsCitationAndOmitsUnsetName(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"Memories": memListJSON,
		"ReserveSpecCitation": `{"data":{"reserveSpecCitation":{"id":"n1","loc":"pas:010:04","name":"pas:010:04",` +
			`"role":"spec","isPlaceholder":true}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "reserve", "pas:010:04", "-m", "mem1", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["ReserveSpecCitation"], &vars)
	if vars["memoryRef"] != "mem1" || vars["loc"] != "pas:010:04" {
		t.Errorf("unexpected variables: %v", vars)
	}
	if _, sent := vars["name"]; sent {
		t.Errorf("an unset --name must be omitted, not sent: %v", vars)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatalf("--json: %v (%q)", err, out.String())
	}
	if got["placeholder"] != true || got["loc"] != "pas:010:04" || got["role"] != "spec" {
		t.Errorf("unexpected DTO: %v", got)
	}
}

func TestSpecReserveBlankNameRefusedOffline(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	// No server: a blank --name must be refused before any request.
	root.SetArgs([]string{"spec", "reserve", "pas:010:04", "-m", "mem1", "--name", "  ", "--server", "http://127.0.0.1:1"})
	if got := exitCodeFor(root.Execute()); got != exitcode.Usage {
		t.Errorf("a blank --name should exit 2, got %d", got)
	}
}

// A minted corpus refuses every draft-only command with SPEC_CORPUS_NOT_DRAFT;
// the corpus's state refuses, and no retry changes a one-way mint: exit 5.
func TestSpecCorpusCommandsOlderServerRefusalExit5(t *testing.T) {
	for _, c := range []struct {
		op   string
		args []string
	}{
		{"ReserveSpecCitation", []string{"spec", "reserve", "pas:010:04"}},
		{"SpecBacklinksPage", []string{"spec", "backlinks", "pas:010:04"}},
		{"SpecUnresolvedReferencesPage", []string{"spec", "unresolved"}},
		{"RenumberSpec", []string{"spec", "renumber", "pas:010:04", "pas:010:05"}},
	} {
		gql := fakeGraphQL(t, map[string]string{"Memories": memListJSON, c.op: notDraftErr})
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(append(c.args, "-m", "mem1", "--server", gql.URL))
		if got := exitCodeFor(root.Execute()); got != exitcode.Conflict {
			t.Errorf("%s refused by an older server should exit 5, got %d", c.op, got)
		}
	}
}

func TestSpecBacklinksEmptyIsArrayNotNull(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"Memories":          memListJSON,
		"SpecBacklinksPage": referencePage1766("specBacklinksPage"),
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "backlinks", "pas:010:01", "-m", "mem1", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("backlinks: %v", err)
	}
	if !strings.Contains(out.String(), `"references": []`) {
		t.Errorf("an empty result must render references as [], got %s", out.String())
	}
}

func TestSpecBacklinksAndUnresolvedCarryTheReference(t *testing.T) {
	ref := `{"kind":"URN","field":"content","sourceLoc":"pas:010","sourceNodeId":"n9","targetLoc":"pas:010:01",` +
		`"text":"hrn:node:micromentor.org:specs-draft:pas:010:01"`
	gql := fakeGraphQL(t, map[string]string{
		"Memories":                     memListJSON,
		"SpecBacklinksPage":            referencePage1766("specBacklinksPage", ref+`}`),
		"SpecUnresolvedReferencesPage": referencePage1766("specUnresolvedReferencesPage", ref+`,"reason":"PLACEHOLDER"}`),
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "backlinks", "pas:010:01", "-m", "mem1", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("backlinks: %v", err)
	}
	var bl struct {
		References []map[string]any `json:"references"`
	}
	_ = json.Unmarshal([]byte(out.String()), &bl)
	if len(bl.References) != 1 || bl.References[0]["sourceLoc"] != "pas:010" || bl.References[0]["kind"] != "URN" {
		t.Errorf("unexpected backlinks: %s", out.String())
	}
	if _, has := bl.References[0]["reason"]; has {
		t.Errorf("backlinks carry no reason: %s", out.String())
	}

	f, out = testFactory(t)
	root = NewRootCmd(f)
	root.SetArgs([]string{"spec", "unresolved", "-m", "mem1", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("unresolved exits 0 even with references listed: %v", err)
	}
	var un struct {
		References []map[string]any `json:"references"`
	}
	_ = json.Unmarshal([]byte(out.String()), &un)
	if len(un.References) != 1 || un.References[0]["reason"] != "PLACEHOLDER" {
		t.Errorf("unexpected unresolved: %s", out.String())
	}
}

func TestSpecRenumberSameCitationRefusedOffline(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "renumber", "pas:010:04", " pas:010:04 ", "-m", "mem1", "--server", "http://127.0.0.1:1"})
	if got := exitCodeFor(root.Execute()); got != exitcode.Usage {
		t.Errorf("renumbering a citation onto itself should exit 2, got %d", got)
	}
}

// A FAILED rewrite leaves the move standing and a node still naming the old
// citation — a partial write, reported in full and exiting non-zero.
func TestSpecRenumberFailedRewriteReportsAndExits1(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"Memories": memListJSON,
		"RenumberSpec": `{"data":{"renumberSpec":{"dryRun":false,` +
			`"moved":[{"fromLoc":"pas:010:04","toLoc":"pas:010:02"}],` +
			`"rewrites":[{"nodeId":"n1","loc":"pas:010","status":"REWRITTEN","fields":["content"],"count":2,"error":null},` +
			`{"nodeId":"n2","loc":"pas:030:01","status":"FAILED","fields":["content"],"count":0,"error":"kept conflicting"}],` +
			`"textCitations":[{"sourceNodeId":"n1","sourceLoc":"pas:010","field":"content","citation":"pas:010:04","excerpt":"[… [pas:010:04]](…)"}]}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "renumber", "pas:010:04", "pas:010:02", "-m", "mem1", "--json", "--server", gql.URL})
	if got := exitCodeFor(root.Execute()); got != exitcode.Error {
		t.Errorf("a FAILED rewrite should exit 1, got %d", got)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["RenumberSpec"], &vars)
	if vars["dryRun"] != false || vars["fromLoc"] != "pas:010:04" || vars["toLoc"] != "pas:010:02" {
		t.Errorf("unexpected variables: %v", vars)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatalf("the report must still be written: %v (%q)", err, out.String())
	}
	if got["failed"] != float64(1) || len(got["textCitations"].([]any)) != 1 || len(got["rewrites"].([]any)) != 2 {
		t.Errorf("unexpected report: %v", got)
	}
}

func TestSpecRenumberDryRunSendsDryRun(t *testing.T) {
	gql, captured := captureGraphQL(t, map[string]string{
		"Memories": memListJSON,
		"RenumberSpec": `{"data":{"renumberSpec":{"dryRun":true,"moved":[{"fromLoc":"a:1","toLoc":"a:2"}],` +
			`"rewrites":[{"nodeId":"n1","loc":"a","status":"PLANNED","fields":["content"],"count":1,"error":null}],"textCitations":[]}}}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "renumber", "a:1", "a:2", "-m", "mem1", "--dry-run", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	var vars map[string]any
	_ = json.Unmarshal(captured["RenumberSpec"], &vars)
	if vars["dryRun"] != true {
		t.Errorf("--dry-run must send dryRun:true, got %v", vars)
	}
	if !strings.Contains(out.String(), "dry run, nothing written") {
		t.Errorf("the text output must say nothing was written: %q", out.String())
	}
}

func TestSpecDescribeSeparatesDraftPlaceholders(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"Memories":   memListJSON,
		"GetMemory":  memGetJSON(`null`),
		"FindNodes":  `{"data":{"nodes":[` + specNodeListWithRole("msg:010:01", `["spec"]`) + `,` + specNodeListWithRole("msg:010:02", `["spec"]`) + `,` + specNodeListWithRole("msg:010:03", `["spec"]`) + `]}}`,
		"SpecMemory": memoryExistsJSON,
		"SpecPlaceholderScan": placeholderScanJSON(map[string]bool{
			"msg:010:02": true, "msg:010:03": false, "msg:010:01": true,
		}),
	})
	for _, jsonOutput := range []bool{true, false} {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		args := []string{"spec", "describe", "-m", specMem, "--server", gql.URL}
		if jsonOutput {
			args = append(args, "--json")
		}
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("describe: %v", err)
		}
		if jsonOutput {
			var got struct {
				Specs            int      `json:"specs"`
				PlaceholderCount *int     `json:"placeholderCount"`
				Placeholders     []string `json:"placeholders"`
			}
			if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
				t.Fatal(err)
			}
			if got.Specs != 3 || got.PlaceholderCount == nil || *got.PlaceholderCount != 2 || strings.Join(got.Placeholders, ",") != "msg:010:01,msg:010:02" {
				t.Errorf("describe must separate and sort placeholders: %+v", got)
			}
		} else if !strings.Contains(out.String(), "placeholders: 2 (msg:010:01, msg:010:02)") {
			t.Errorf("human describe must list placeholders: %s", out.String())
		}
	}
}

func TestSpecDescribePlaceholderAvailability(t *testing.T) {
	for _, tc := range []struct {
		name, state, scan string
		wantKnown         bool
	}{
		{"no placeholders", memoryExistsJSON, placeholderScanJSON(map[string]bool{}), true},
		{"older placeholder slice", memoryExistsJSON,
			`{"errors":[{"message":"Cannot query field \"isPlaceholder\" on type \"Node\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			responses := map[string]string{
				"Memories": memListJSON, "GetMemory": memGetJSON(`null`),
				"FindNodes":  `{"data":{"nodes":[` + specNodeList("msg:010:02", `["spec"]`) + `]}}`,
				"SpecMemory": tc.state,
			}
			if tc.scan != "" {
				responses["SpecPlaceholderScan"] = tc.scan
			}
			gql := fakeGraphQL(t, responses)
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"spec", "describe", "-m", specMem, "--json", "--server", gql.URL})
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
				t.Fatal(err)
			}
			_, known := got["placeholderCount"]
			if known != tc.wantKnown {
				t.Errorf("placeholder availability = %v, want %v: %s", known, tc.wantKnown, out.String())
			}
			if tc.wantKnown && (got["placeholderCount"] != float64(0) || len(got["placeholders"].([]any)) != 0) {
				t.Errorf("an inventory without placeholders must report known empty placeholders: %s", out.String())
			}
			if tc.wantKnown && !strings.Contains(out.String(), `"placeholders": []`) {
				t.Errorf("known empty placeholder list must be [], not null: %s", out.String())
			}
		})
	}
}

// hadron-cli#3292: --draft-corpus is an honest no-op since hadron-server#1591 (the
// server accepts and ignores it; a memory's draft or minted state is derived from
// its nodes, cor:spc:020:02 rescinded). A create with it is an ordinary create:
// no draft-only operation, no draftCorpus on the wire, no corpus-state read-back.
func TestMemorySetDraftCorpusIsInertOnCreate3292(t *testing.T) {
	created := `{"data":{"createMemory":{"id":"m9","urn":"acme.com:product-specs","name":"Product specs",` +
		`"shortDescription":null,"class":"knowledge","visibility":"ORGANIZATION","organizationId":"o1",` +
		`"isEncrypted":false,"maxRevCount":10,"updatedAt":"2026-09-29T00:00:00Z"}}}`
	for name, c := range map[string]struct {
		extra []string
		op    string
	}{
		"plain": {nil, "CreateMemory"},
		"slug":  {[]string{"--slug", "specs"}, "CreateMemoryWithSlug"},
	} {
		t.Run(name, func(t *testing.T) {
			gql, captured := captureGraphQL(t, map[string]string{c.op: created})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(append([]string{"memory", "set", "--org", "acme.com", "--name", "Product specs", "--draft-corpus", "--json"}, c.extra...), "--server", gql.URL))
			if err := root.Execute(); err != nil {
				t.Fatalf("create: %v", err)
			}
			// The surviving create documents stay free of draftCorpus: GraphQL validates
			// the whole document, so a draftCorpus argument in it would make a pre-#1447
			// server refuse every create.
			for name, doc := range map[string]string{"CreateMemory": gen.CreateMemory_Operation, "CreateMemoryWithSlug": gen.CreateMemoryWithSlug_Operation} {
				if strings.Contains(doc, "draftCorpus") {
					t.Errorf("%s must not carry a draftCorpus argument", name)
				}
			}
			raw, ok := captured[c.op]
			if !ok {
				t.Fatalf("the ordinary %s must be sent; got %v", c.op, captured)
			}
			var vars map[string]any
			_ = json.Unmarshal(raw, &vars)
			if _, sent := vars["draftCorpus"]; sent {
				t.Errorf("no draftCorpus may be sent: %v", vars)
			}
			for op := range captured {
				if strings.Contains(op, "Draft") || op == "SpecMemory" {
					t.Errorf("the flag must not select %s (no draft-only operation, no state read-back)", op)
				}
			}
			if strings.Contains(out.String(), "corpusState") && strings.Contains(out.String(), "DRAFT") {
				t.Errorf("a create must not claim a draft state it did not read: %s", out.String())
			}
		})
	}
}

// The two retired refusals: an update, and an App-scoped create, no longer exit 2.
// The flag changes nothing, so each behaves exactly as it does without it.
func TestMemorySetDraftCorpusIsNoLongerRefused3292(t *testing.T) {
	updated := `{"data":{"updateMemory":{"id":"m9","urn":"acme.com:kb","name":"KB",` +
		`"shortDescription":null,"class":"knowledge","visibility":"ORGANIZATION","organizationId":"o1",` +
		`"isEncrypted":false,"maxRevCount":10,"updatedAt":"2026-09-29T00:00:00Z"}}}`
	appMem := `{"data":{"createAppMemory":{"id":"m3","urn":"hrn:mem:acme.com:runbook","name":"Runbook","shortDescription":null,` +
		`"class":"app","visibility":null,"organizationId":"o1","isEncrypted":false,"maxRevCount":25,"updatedAt":"2026-10-29T00:00:00Z"}}}`
	inApp := strings.Replace(appMem, "createAppMemory", "createMemoryInApp", 1)
	run := func(args ...string) (int, map[string]json.RawMessage) {
		gql, captured := captureGraphQL(t, map[string]string{"GetMemory": `{"data":{"memory":` + memoryJSON + `}}`, "UpdateMemory": updated, "CreateAppMemory": appMem, "CreateMemoryInApp": inApp})
		f, _ := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(append(args, "--server", gql.URL))
		err := root.Execute()
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "draft") {
			t.Errorf("%v: the retired draft refusal is back: %v", args, err)
		}
		return exitCodeFor(err), captured
	}
	opNames := func(m map[string]json.RawMessage) string {
		var names []string
		for k := range m {
			names = append(names, k)
		}
		sort.Strings(names)
		return strings.Join(names, ",")
	}
	for name, c := range map[string]struct{ with, without []string }{
		"update with a field, =false": {[]string{"memory", "set", "acme.com:kb", "--draft-corpus=false", "--name", "KB"}, []string{"memory", "set", "acme.com:kb", "--name", "KB"}},
		"update, the flag alone":      {[]string{"memory", "set", "acme.com:kb", "--draft-corpus"}, []string{"memory", "set", "acme.com:kb"}},
		"App-scoped, no agent":        {[]string{"memory", "set", "--app", "hrn:app:acme.com:coach", "--class", "app", "--name", "Runbook", "--draft-corpus"}, []string{"memory", "set", "--app", "hrn:app:acme.com:coach", "--class", "app", "--name", "Runbook"}},
		"App-scoped with an Agent":    {[]string{"memory", "set", "--app", "hrn:app:acme.com:coach", "--agent", "hrn:agent:acme.com:a", "--class", "app", "--name", "Runbook", "--draft-corpus"}, []string{"memory", "set", "--app", "hrn:app:acme.com:coach", "--agent", "hrn:agent:acme.com:a", "--class", "app", "--name", "Runbook"}},
	} {
		t.Run(name, func(t *testing.T) {
			gotWith, opsWith := run(c.with...)
			gotWithout, opsWithout := run(c.without...)
			if gotWith != gotWithout || opNames(opsWith) != opNames(opsWithout) {
				t.Errorf("the flag must change nothing: exit %d ops [%s] with it, exit %d ops [%s] without", gotWith, opNames(opsWith), gotWithout, opNames(opsWithout))
			}
			// The three cases that carry a real request must succeed outright: the
			// equivalence check alone would pass if both runs failed the same way.
			// "update, the flag alone" is exempt: with no field to change, an update
			// has nothing to send and exits 2 with or without the flag.
			if name != "update, the flag alone" && gotWith != exitcode.OK {
				t.Errorf("%v: exit %d, want 0", c.with, gotWith)
			}
			for op, raw := range opsWith {
				if strings.Contains(string(raw), "draftCorpus") {
					t.Errorf("%s carries draftCorpus: %s", op, raw)
				}
			}
		})
	}
}

// No help or agentic-usage line says the flag creates a draft corpus, or lists it as
// a live surface entry (cli#3292).
func TestDraftCorpusFlagIsNotDocumentedAsLive3292(t *testing.T) {
	read := func(args ...string) string {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetOut(f.IOStreams.Out)
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(out.String()), " ")
	}
	usage := read("agentic-usage")
	if strings.Contains(usage, "[--draft-corpus]") {
		t.Error("the surface line must not list --draft-corpus as a live flag")
	}
	if !strings.Contains(usage, "`memory set --draft-corpus` is a hidden no-op") {
		t.Error("the per-node-minting paragraph must say the flag is a hidden no-op")
	}
	for _, retired := range []string{"exit 2 on an update or with `--app/--agent`", "a create echoes the `corpusState` it read back", "starts DRAFT"} {
		if strings.Contains(usage, retired) {
			t.Errorf("agentic-usage still describes the retired behaviour: %q", retired)
		}
	}
	helps := [][]string{{"memory", "set", "--help"}, {"spec", "--help"}}
	f, _ := testFactory(t)
	for _, c := range NewRootCmd(f).Commands() {
		if c.Name() == "spec" {
			for _, sub := range c.Commands() {
				helps = append(helps, []string{"spec", sub.Name(), "--help"})
			}
		}
	}
	for _, args := range helps {
		if h := read(args...); strings.Contains(h, "--draft-corpus") {
			t.Errorf("%v help mentions the hidden flag: %s", args, h)
		}
	}
}

// Empty collections render as [], never null (stable-json-dto), for every
// array in the new DTOs.
func TestSpecCorpusEmptyCollectionsAreArrays(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"Memories":                     memListJSON,
		"SpecUnresolvedReferencesPage": referencePage1766("specUnresolvedReferencesPage"),
		"RenumberSpec":                 `{"data":{"renumberSpec":{"dryRun":true,"moved":[],"rewrites":[],"textCitations":[]}}}`,
	})
	for _, c := range []struct {
		args []string
		keys []string
	}{
		{[]string{"spec", "unresolved"}, []string{`"references": []`}},
		{[]string{"spec", "renumber", "a:1", "a:2", "--dry-run"}, []string{`"moved": []`, `"rewrites": []`, `"textCitations": []`}},
	} {
		f, out := testFactory(t)
		root := NewRootCmd(f)
		root.SetArgs(append(c.args, "-m", "mem1", "--json", "--server", gql.URL))
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		for _, k := range c.keys {
			if !strings.Contains(out.String(), k) {
				t.Errorf("%v: want %s in %s", c.args, k, out.String())
			}
		}
	}
}

// ── slice 2: draft awareness in lint / list / get ──

const memoryExistsJSON = `{"data":{"memory":{"id":"mem1"}}}`

func placeholderScanJSON(locs map[string]bool) string {
	var hits []string
	for loc, ph := range locs {
		b := "false"
		if ph {
			b = "true"
		}
		hits = append(hits, `{"node":{"loc":"`+loc+`","isPlaceholder":`+b+`}}`)
	}
	return `{"data":{"findNodes":{"hits":[` + strings.Join(hits, ",") + `]}}}`
}

// In a draft, a placeholder is reported once as `placeholder` — not linted as
// a malformed spec (this one is untagged, which would be a tag-spec ERROR) —
// and an unresolved reference is a warning at the citing spec, in scope only.
func TestSpecLintDraftReportsPlaceholdersAndUnresolved(t *testing.T) {
	const written, placeholder = "msg:010:02", "msg:010:03"
	responses := map[string]string{
		"FindNodes": `{"data":{"nodes":[` + specNodeList(written, `["spec","p1"]`) + `,` + specNodeList(placeholder, `[]`) + `]}}`,
		"NodeBatch": `{"data":{"nodeBatch":{"truncated":false,"omitted":[],"unavailable":[],"nodes":[` +
			specBatchNode(written) + `,` + specBatchNodeWithTags(placeholder, `[]`) + `]}}}`,
		"Memories":            memListMicromentorJSON,
		"GetMemory":           memGetVectorEnabledJSON,
		"SpecMemory":          memoryExistsJSON,
		"SpecPlaceholderScan": placeholderScanJSON(map[string]bool{written: false, placeholder: true}),
		"SpecUnresolvedReferencesPage": referencePage1766("specUnresolvedReferencesPage",
			`{"kind":"URN","field":"content","reason":"MISSING","sourceLoc":"`+written+`","sourceNodeId":"n1","targetLoc":"msg:010:09","text":"x"}`,
			`{"kind":"EDGE","field":"edge","reason":"PLACEHOLDER","sourceLoc":"zzz:out:of:scope","sourceNodeId":"n2","targetLoc":"`+placeholder+`","text":"cites"}`),
	}
	gql := fakeGraphQL(t, responses)
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "lint", "--all", "-m", specMem, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("warnings only must exit 0, got %v\n%s", err, out.String())
	}
	var findings []map[string]any
	if err := json.Unmarshal([]byte(out.String()), &findings); err != nil {
		t.Fatalf("--json: %v (%q)", err, out.String())
	}
	var sawPlaceholder, sawUnresolved bool
	for _, fnd := range findings {
		switch {
		case fnd["citation"] == placeholder && fnd["rule"] == "placeholder" && fnd["severity"] == "warning":
			sawPlaceholder = true
		case fnd["citation"] == placeholder:
			t.Errorf("a placeholder must not be linted as a spec: %v", fnd)
		case fnd["rule"] == "unresolved-reference" && fnd["citation"] == written && fnd["severity"] == "warning":
			sawUnresolved = true
		case fnd["citation"] == "zzz:out:of:scope":
			t.Errorf("an unresolved reference from outside the linted scope must not be reported: %v", fnd)
		}
	}
	if !sawPlaceholder || !sawUnresolved {
		t.Errorf("want one placeholder and one in-scope unresolved-reference warning, got %s", out.String())
	}

	// --strict escalates them like any warning.
	f, _ = testFactory(t)
	root = NewRootCmd(f)
	root.SetArgs([]string{"spec", "lint", "--all", "-m", specMem, "--strict", "--server", gql.URL})
	if got := exitCodeFor(root.Execute()); got != exitcode.Conflict {
		t.Errorf("--strict must fail on the draft warnings, got %d", got)
	}
}

func TestSpecListMarksPlaceholdersInADraft(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"FindNodes":           `{"data":{"nodes":[` + specNodeList("msg:010:02", `["spec"]`) + `,` + specNodeList("msg:010:03", `["spec"]`) + `]}}`,
		"Memories":            memListMicromentorJSON,
		"SpecMemory":          memoryExistsJSON,
		"SpecPlaceholderScan": placeholderScanJSON(map[string]bool{"msg:010:02": false, "msg:010:03": true}),
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "list", "-m", specMem, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("list: %v", err)
	}
	var specs []map[string]any
	if err := json.Unmarshal([]byte(out.String()), &specs); err != nil {
		t.Fatalf("--json: %v (%q)", err, out.String())
	}
	for _, s := range specs {
		want := s["citation"] == "msg:010:03"
		if (s["placeholder"] == true) != want {
			t.Errorf("placeholder marking wrong for %v", s)
		}
		if !want {
			if _, present := s["placeholder"]; present {
				t.Errorf("a written spec must not carry the key at all (omitempty): %v", s)
			}
		}
	}

	f, out = testFactory(t)
	root = NewRootCmd(f)
	root.SetArgs([]string{"spec", "list", "-m", specMem, "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(out.String(), "[placeholder]") {
		t.Errorf("the table must mark the placeholder: %q", out.String())
	}
}

// A -m naming no memory must not read as an empty corpus (#799).
func TestSpecListMissingMemoryIsNotFound(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"FindNodes":  `{"data":{"nodes":[]}}`,
		"Memories":   memListMicromentorJSON,
		"SpecMemory": `{"data":{"memory":null}}`,
	})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "list", "-m", "hrn:mem:mentor-co:does-not-exist", "--server", gql.URL})
	err := root.Execute()
	if err == nil {
		t.Fatal("want not-found error, got nil")
	}
	if got := exitCodeFor(err); got != exitcode.NotFound {
		t.Errorf("exit code = %d, want %d (%v)", got, exitcode.NotFound, err)
	}
}

// Control for the not-found case: an existing memory with no specs is still an
// empty list and exit 0 (#799).
func TestSpecListExistingEmptyMemoryIsEmpty(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"FindNodes":           `{"data":{"nodes":[]}}`,
		"Memories":            memListMicromentorJSON,
		"SpecMemory":          memoryExistsJSON,
		"SpecPlaceholderScan": placeholderScanJSON(map[string]bool{}),
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"spec", "list", "-m", specMem, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("list: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "[]" {
		t.Errorf("output = %q, want []", got)
	}
}
