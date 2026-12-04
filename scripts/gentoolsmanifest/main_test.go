// Package gentoolsmanifest holds no code — only the test that drives
// scripts/gen-tools-manifest.sh against a fixture server tree (hadron-cli#901).
//
// The generator once read only src/mcp/server.ts, so every tool registered in a
// split module (src/mcp/agentDefinitionTools.ts, signingTools.ts, …) was
// missing from the embedded manifest and `spec check-tools` reported the specs
// that cite them as drift. The fixture reproduces that layout, so a module the
// generator does not read fails here and not on the next spec that cites it.
package gentoolsmanifest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// generate runs the script against a fixture and returns the tool names (the
// non-comment lines), in the order printed.
func generate(t *testing.T, root string) []string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(wd, "..", "gen-tools-manifest.sh"))
	cmd.Env = append(os.Environ(), "HADRON_SERVER_DIR="+root)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generator failed: %v\n%s", err, out)
	}
	var names []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			names = append(names, line)
		}
	}
	return names
}

func fixture(t *testing.T) string {
	root := t.TempDir()
	write(t, root, "src/mcp/server.ts", "server.tool(\n  'hadron_get_node',\n  'desc',\n  {},\n  h);\n")
	// A split module, multi-line registration, name on the following line.
	write(t, root, "src/mcp/agentDefinitionTools.ts", "export function register(server) {\n  server.tool(\n    'hadron_agent_tasks',\n    'List tasks',\n    {},\n    h);\n}\n")
	// A split module, single-line registration.
	write(t, root, "src/mcp/automationPinTools.ts", "  server.tool('hadron_preview_automation', 'Review', schema, h);\n")
	// Registered but gated behind a feature: still a registered name.
	write(t, root, "src/mcp/signingTools.ts", "export function register(server, enabled) {\n  if (enabled) {\n    server.tool(\n      \"hadron_request_signature\",\n      'Ask',\n      {},\n      h);\n  }\n}\n")
	// A nested module is a module too.
	write(t, root, "src/mcp/extra/nestedTools.ts", "server.tool('hadron_nested_tool', 'x', {}, h);\n")
	// Test files register fixtures, not tools.
	write(t, root, "src/mcp/server.fixture.test.ts", "server.tool('hadron_only_in_a_test', 'x', {}, h);\n")
	// Runner tools stay in, and a duplicate of an MCP name appears once.
	write(t, root, "src/lib/runner/tools/read.ts", "export const t = { name: 'hadron_read_node' };\nexport const u = { name: 'hadron_get_node' };\n")
	// The disabled-tool switch (hadron-server#3082, plan D1a): a module that
	// binds the helper must exist, or the generator refuses to run (Q2).
	write(t, root, "src/mcp/disabledTools.ts", "export const offTeamTool = (_server) => (() => {});\n")
	write(t, root, "src/mcp/teamTools.ts", "export function register(server) {\n  const off = offTeamTool(server);\n  off(\n    'hadron_team_disabled',\n    'x', {}, h);\n}\n")
	return root
}

// disabledSet returns the names the generator extracted as disabled, read from
// its GEN_TOOLS_PRINT_DISABLED stderr dump: a disabled name that never entered
// the MCP candidate set cannot prove, by absence from the manifest, that it was
// recognised (cli#1511 BLIND P3).
func disabledSet(t *testing.T, root string) map[string]bool {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(wd, "..", "gen-tools-manifest.sh"))
	cmd.Env = append(os.Environ(), "HADRON_SERVER_DIR="+root, "GEN_TOOLS_PRINT_DISABLED=1")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("generator failed: %v\n%s", err, stderr.String())
	}
	set := map[string]bool{}
	for _, n := range strings.Fields(stderr.String()) {
		set[n] = true
	}
	return set
}

// names returns the set of printed tool names.
func names(t *testing.T, root string) map[string]int {
	t.Helper()
	set := map[string]int{}
	for _, n := range generate(t, root) {
		set[n]++
	}
	return set
}

// A kept single-line server.tool( directly above a disabled off( line: the
// generator's one-line-after grep used to print the disabled name (the -A1
// leak, cli#1511). The disabled name is subtracted by name instead.
func TestDisabledToolAfterKeptSingleLineOpenerIsAbsent(t *testing.T) {
	root := fixture(t)
	write(t, root, "src/mcp/server.ts", "const off = offTeamTool(server);\nserver.tool('hadron_kept', 'd', {}, h);\noff('hadron_gone', 'd', {}, h);\n")
	set := names(t, root)
	if set["hadron_kept"] != 1 {
		t.Errorf("kept tool must be listed once: %v", set)
	}
	if set["hadron_gone"] != 0 {
		t.Errorf("disabled tool leaked into the manifest: %v", set)
	}
}

// The same in a nested split module: the switch is read in every module.
func TestDisabledToolInNestedModuleIsAbsent(t *testing.T) {
	root := fixture(t)
	write(t, root, "src/mcp/extra/teamTools.ts", "const off = offTeamTool(server);\nserver.tool('hadron_kept_nested', 'd', {}, h);\noff('hadron_gone_nested', 'd', {}, h);\n")
	set := names(t, root)
	if set["hadron_kept_nested"] != 1 || set["hadron_gone_nested"] != 0 {
		t.Errorf("nested module: %v", set)
	}
}

// The name on the line after the opener is disabled too, and the declared
// alias need not be called `off`.
func TestDisabledToolMultiLineOpenerAndAliasName(t *testing.T) {
	root := fixture(t)
	write(t, root, "src/mcp/aliasTools.ts", "export function register(server) {\n  server.tool('hadron_kept_alias', 'd', {}, h);\n  let disable = offTeamTool(server);\n  disable(\n    'hadron_gone_multiline',\n    'd', {}, h);\n}\n")
	set := names(t, root)
	if set["hadron_kept_alias"] != 1 || set["hadron_gone_multiline"] != 0 {
		t.Errorf("alias form: %v", set)
	}
	if d := disabledSet(t, root); !d["hadron_gone_multiline"] || d["hadron_kept_alias"] {
		t.Errorf("multi-line disabled opener not extracted as disabled: %v", d)
	}
}

// The direct form offTeamTool(server)('name', …) is the other shape.
func TestDisabledToolDirectForm(t *testing.T) {
	root := fixture(t)
	write(t, root, "src/mcp/directTools.ts", "server.tool('hadron_kept_direct', 'd', {}, h);\noffTeamTool(server)('hadron_gone_direct', 'd', {}, h);\n")
	set := names(t, root)
	if set["hadron_kept_direct"] != 1 || set["hadron_gone_direct"] != 0 {
		t.Errorf("direct form: %v", set)
	}
}

// A disabled opener's neighbour is not disabled: a kept tool on the line
// after a one-line off( stays listed.
func TestKeptToolAfterDisabledSingleLineOpenerStays(t *testing.T) {
	root := fixture(t)
	write(t, root, "src/mcp/afterTools.ts", "const off = offTeamTool(server);\noff('hadron_gone_first', 'd', {}, h);\nserver.tool('hadron_kept_after', 'd', {}, h);\n")
	set := names(t, root)
	if set["hadron_kept_after"] != 1 || set["hadron_gone_first"] != 0 {
		t.Errorf("neighbour wrongly disabled: %v", set)
	}
}

// A runner tool that shares a disabled MCP name stays: the subtraction is
// scoped to the MCP registry (#3082 keeps runner hadron_task_create).
func TestRunnerToolSurvivesDisabledMCPName(t *testing.T) {
	root := fixture(t)
	write(t, root, "src/mcp/runnerNameTools.ts", "server.tool('hadron_keep_neighbour', 'd', {}, h);\nconst off = offTeamTool(server);\noff('hadron_task_create', 'd', {}, h);\n")
	write(t, root, "src/lib/runner/tools/taskTools.ts", "export const c = { name: 'hadron_task_create' };\n")
	set := names(t, root)
	if set["hadron_task_create"] != 1 {
		t.Errorf("runner tool must be listed exactly once, got %d: %v", set["hadron_task_create"], set)
	}
	if d := disabledSet(t, root); !d["hadron_task_create"] || d["hadron_keep_neighbour"] {
		t.Errorf("the MCP twin must be extracted as disabled (so the subtraction is what the runner survives): %v", d)
	}
}

// An identifier that merely ends in the alias name is not the alias.
func TestAliasBoundary(t *testing.T) {
	root := fixture(t)
	write(t, root, "src/mcp/boundaryTools.ts", "const off = offTeamTool(server);\nserver.tool('hadron_kept_b', 'd', {}, h);\nturnoff('hadron_kept_b2', 'd', {}, h);\nserver.tool('hadron_kept_b3', 'd', {}, h);\nx.off('hadron_kept_b4', 'd', {}, h);\n")
	set := names(t, root)
	for _, n := range []string{"hadron_kept_b", "hadron_kept_b2", "hadron_kept_b3", "hadron_kept_b4"} {
		if set[n] != 1 {
			t.Errorf("%s wrongly treated as disabled: %v", n, set)
		}
	}
}

// Fail loud (Q2): a server tree with no switch at all is an error, never a
// quiet "nothing is disabled".
func TestMissingSwitchFailsLoudly(t *testing.T) {
	root := t.TempDir()
	write(t, root, "src/mcp/server.ts", "server.tool('hadron_get_node', 'd', {}, h);\n")
	wd, _ := os.Getwd()
	cmd := exec.Command("bash", filepath.Join(wd, "..", "gen-tools-manifest.sh"))
	cmd.Env = append(os.Environ(), "HADRON_SERVER_DIR="+root)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 2 {
		t.Fatalf("want exit 2, got %v\nstdout: %s", err, stdout.String())
	}
	if !strings.Contains(stderr.String(), "offTeamTool") {
		t.Errorf("stderr must name the expected helper: %s", stderr.String())
	}
	if strings.Contains(stdout.String(), "hadron_get_node") {
		t.Errorf("no manifest may be printed on failure: %s", stdout.String())
	}
}

// A helper binding with zero calls is also an unforgeable-empty failure.
func TestHelperWithNoDisabledCallsFailsLoudly(t *testing.T) {
	root := t.TempDir()
	write(t, root, "src/mcp/server.ts", "const off = offTeamTool(server);\nserver.tool('hadron_get_node', 'd', {}, h);\n")
	wd, _ := os.Getwd()
	cmd := exec.Command("bash", filepath.Join(wd, "..", "gen-tools-manifest.sh"))
	cmd.Env = append(os.Environ(), "HADRON_SERVER_DIR="+root)
	if err := cmd.Run(); err == nil {
		t.Fatal("an empty disabled set must fail, not print a manifest")
	}
}

func TestGeneratorScansEverySplitMCPModule(t *testing.T) {
	got := generate(t, fixture(t))
	set := map[string]int{}
	for _, n := range got {
		set[n]++
	}
	for _, want := range []string{
		"hadron_get_node",           // server.ts
		"hadron_agent_tasks",        // split module, multi-line
		"hadron_preview_automation", // split module, single-line
		"hadron_request_signature",  // registered but gated
		"hadron_nested_tool",        // nested module
		"hadron_read_node",          // runner tool
	} {
		if set[want] != 1 {
			t.Errorf("%s appears %d times, want exactly once\nall: %v", want, set[want], got)
		}
	}
	if set["hadron_only_in_a_test"] != 0 {
		t.Errorf("a *.test.ts registration must not count: %v", got)
	}
}

func TestGeneratorOutputIsSorted(t *testing.T) {
	got := generate(t, fixture(t))
	for i := 1; i < len(got); i++ {
		if got[i-1] >= got[i] {
			t.Fatalf("not sorted/unique at %d: %v", i, got)
		}
	}
}

func TestGeneratorLocaleIndependentBytes(t *testing.T) {
	root := fixture(t)
	write(t, root, "src/mcp/locale.ts", "server.tool('hadron_re_adopt_automation', 'x', {}, h);\n")
	locales, err := exec.Command("locale", "-a").Output()
	if err != nil || !strings.Contains(strings.ToLower(string(locales)), "en_us.utf8") {
		t.Skip("en_US.utf8 unavailable; TestGeneratorPinsByteCollation checks the controlled sort environment")
	}
	var first string
	for _, locale := range []string{"C", "en_US.utf8"} {
		cmd := exec.Command("bash", "../gen-tools-manifest.sh")
		cmd.Env = append(os.Environ(), "HADRON_SERVER_DIR="+root, "LC_ALL="+locale)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", locale, err, out)
		}
		if first == "" {
			first = string(out)
		} else if first != string(out) {
			t.Fatalf("generator bytes depend on %s", locale)
		}
	}
}

func TestGeneratorPinsByteCollation(t *testing.T) {
	root := fixture(t)
	sortPath, err := exec.LookPath("sort")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	// A controlled sort shim observes the environment at the actual pipeline
	// boundary, so this guard also runs on CI images lacking a second locale.
	shim := "#!/bin/sh\n[ \"$LC_ALL\" = C ] || { echo 'sort must use LC_ALL=C' >&2; exit 42; }\nexec \"$REAL_SORT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "sort"), []byte(shim), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "../gen-tools-manifest.sh")
	cmd.Env = append(os.Environ(), "HADRON_SERVER_DIR="+root, "LC_ALL=C.utf8", "REAL_SORT="+sortPath, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("byte-collation guard: %v\n%s", err, out)
	}
}

// hadron-server#6153 moves src/ into per-module folders, keeping the rest of
// each path: what was in src/mcp and src/lib/runner/tools is spread over
// src/composition, src/modules/<name> and src/tools/<name>. movedFixture is
// fixture(t) after that move, registration for registration.
func movedFixture(t *testing.T) string {
	root := t.TempDir()
	write(t, root, "src/composition/mcp/server.ts", "server.tool(\n  'hadron_get_node',\n  'desc',\n  {},\n  h);\n")
	write(t, root, "src/modules/proj/mcp/agentDefinitionTools.ts", "export function register(server) {\n  server.tool(\n    'hadron_agent_tasks',\n    'List tasks',\n    {},\n    h);\n}\n")
	write(t, root, "src/modules/platform/mcp/automationPinTools.ts", "  server.tool('hadron_preview_automation', 'Review', schema, h);\n")
	write(t, root, "src/modules/core/mcp/signingTools.ts", "export function register(server, enabled) {\n  if (enabled) {\n    server.tool(\n      \"hadron_request_signature\",\n      'Ask',\n      {},\n      h);\n  }\n}\n")
	write(t, root, "src/tools/gh/mcp/extra/nestedTools.ts", "server.tool('hadron_nested_tool', 'x', {}, h);\n")
	write(t, root, "src/composition/mcp/server.fixture.test.ts", "server.tool('hadron_only_in_a_test', 'x', {}, h);\n")
	write(t, root, "src/modules/platform/lib/runner/tools/read.ts", "export const t = { name: 'hadron_read_node' };\n")
	write(t, root, "src/tools/gh/lib/runner/tools/get.ts", "export const u = { name: 'hadron_get_node' };\n")
	write(t, root, "src/composition/mcp/disabledTools.ts", "export const offTeamTool = (_server) => (() => {});\n")
	write(t, root, "src/modules/team/mcp/teamTools.ts", "export function register(server) {\n  const off = offTeamTool(server);\n  off(\n    'hadron_team_disabled',\n    'x', {}, h);\n}\n")
	return root
}

// output runs the generator and returns its stdout whole, header included, and
// its exit code.
func output(t *testing.T, root string) (string, string, int) {
	t.Helper()
	cmd := exec.Command("bash", "../gen-tools-manifest.sh")
	cmd.Env = append(os.Environ(), "HADRON_SERVER_DIR="+root)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

// The move changes no tool, so the manifest of the moved tree is the manifest
// of the tree before it, byte for byte: neither merge order of the server move
// and this change reports drift.
func TestMovedServerLayoutGivesTheSameBytes6153(t *testing.T) {
	before, _, code := output(t, fixture(t))
	if code != 0 || !strings.Contains(before, "hadron_get_node") {
		t.Fatalf("the fixture from before the move did not generate (exit %d):\n%s", code, before)
	}
	after, stderr, code := output(t, movedFixture(t))
	if code != 0 {
		t.Fatalf("the moved layout did not generate (exit %d):\n%s", code, stderr)
	}
	if after != before {
		t.Errorf("the moved layout changed the manifest:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if d := disabledSet(t, movedFixture(t)); !d["hadron_team_disabled"] || len(d) != 1 {
		t.Errorf("the disabled set of the moved layout: %v", d)
	}
}

// The module folders are found by pattern: a module that gains tools later is
// read without a change here, and a directory that only looks like one is not
// (hadron-server keeps a non-test module with server.tool( calls under a
// test folder).
func TestMovedServerLayoutFindsModulesByPattern6153(t *testing.T) {
	root := movedFixture(t)
	write(t, root, "src/modules/later/mcp/laterTools.ts", "server.tool('hadron_later_mcp', 'd', {}, h);\nconst off = offTeamTool(server);\noff('hadron_later_gone', 'd', {}, h);\n")
	write(t, root, "src/tools/later/lib/runner/tools/later.ts", "export const l = { name: 'hadron_later_runner' };\n")
	write(t, root, "src/composition/lib/runner/tools/shared.ts", "export const s = { name: 'hadron_composition_runner' };\n")
	write(t, root, "src/composition/mcp/sessionTools.ts", "server.tool('hadron_composition_mcp', 'd', {}, h);\n")
	write(t, root, "src/modules/auth/test/writeSites.ts", "server.tool('hadron_not_a_registry', 'd', {}, h);\n")
	write(t, root, "src/modules/auth/lib/mcp/helper.ts", "server.tool('hadron_not_a_module_dir', 'd', {}, h);\n")
	write(t, root, "src/modules/auth/lib/other/runner/tools/x.ts", "export const x = { name: 'hadron_not_a_runner_dir' };\n")
	set := names(t, root)
	for _, want := range []string{"hadron_later_mcp", "hadron_later_runner", "hadron_composition_runner", "hadron_composition_mcp", "hadron_get_node"} {
		if set[want] != 1 {
			t.Errorf("%s appears %d times, want exactly once: %v", want, set[want], set)
		}
	}
	for _, not := range []string{"hadron_later_gone", "hadron_not_a_registry", "hadron_not_a_module_dir", "hadron_not_a_runner_dir"} {
		if set[not] != 0 {
			t.Errorf("%s must not be listed: %v", not, set)
		}
	}
}

// The refusals keep their meaning after the move: a tree without server.ts is
// not a server checkout (it sits in src/composition/mcp there), and a tree whose
// modules disable nothing prints no manifest.
func TestMovedServerLayoutKeepsTheRefusals6153(t *testing.T) {
	noServer := t.TempDir()
	write(t, noServer, "src/modules/core/mcp/nodeTools.ts", "const off = offTeamTool(server);\nserver.tool('hadron_get_node', 'd', {}, h);\noff('hadron_gone', 'd', {}, h);\n")
	stdout, stderr, code := output(t, noServer)
	if code != 2 || !strings.Contains(stderr, "src/composition/mcp/server.ts") || !strings.Contains(stderr, "src/mcp/server.ts") {
		t.Errorf("a tree with no server.ts: want exit 2 naming both places it may be, got %d %q", code, stderr)
	}
	if stdout != "" {
		t.Errorf("no manifest may be printed on failure: %s", stdout)
	}
	noSwitch := t.TempDir()
	write(t, noSwitch, "src/composition/mcp/server.ts", "server.tool('hadron_get_node', 'd', {}, h);\n")
	write(t, noSwitch, "src/modules/team/mcp/teamTools.ts", "const off = offTeamTool(server);\nserver.tool('hadron_team_kept', 'd', {}, h);\n")
	stdout, stderr, code = output(t, noSwitch)
	if code != 2 || !strings.Contains(stderr, "offTeamTool") || !strings.Contains(stderr, "src/modules/team/mcp") {
		t.Errorf("an empty disabled set: want exit 2 naming the helper and the directories read, got %d %q", code, stderr)
	}
	if stdout != "" {
		t.Errorf("no manifest may be printed on failure: %s", stdout)
	}
}
