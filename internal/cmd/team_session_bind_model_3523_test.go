package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hadron-cli#3523 (hadron-server#5791 slice 1): a bind reports a model only
// when it is a full model id. A bare alias is dropped locally with one stderr
// line; a launch whose run settings were not applied never reports its
// --model, which may be the start's requested one; a full id still rides.

func bindModelStart(t *testing.T, grant, applied string, args ...string) (map[string]any, string) {
	t.Helper()
	teamGitDir(t)
	t.Setenv("HADRON_LAUNCH_GRANT", grant)
	t.Setenv("HADRON_START_SETTINGS_APPLIED", applied)
	gql, captured := captureGraphQL(t, launchGrantStubs())
	f, _ := testFactory(t)
	var errOut bytes.Buffer
	f.IOStreams.ErrOut = &errOut
	root := NewRootCmd(f)
	root.SetArgs(append([]string{"team", "session", "start", "--tool", "claude-code", "--server", gql.URL}, args...))
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return startInput(t, captured["StartTeamSession"]), errOut.String()
}

func TestSessionStartDropsAModelAlias3523(t *testing.T) {
	for _, alias := range []string{"sonnet", "opus", "haiku", "Opus", "sonnet[1m]"} {
		in, stderr := bindModelStart(t, "hlg_abc", "", "--model", alias)
		if v, sent := in["llmModel"]; sent {
			t.Errorf("--model %s: an alias must not be sent, got llmModel=%#v", alias, v)
		}
		if strings.Count(stderr, "--model not reported") != 1 || !strings.Contains(stderr, "alias") {
			t.Errorf("--model %s: want one stderr line naming the alias drop, got %q", alias, stderr)
		}
		if strings.Contains(stderr, alias) && alias != "opus" && alias != "sonnet" && alias != "haiku" {
			t.Errorf("--model %s: the value must not be echoed, got %q", alias, stderr)
		}
	}
}

func TestSessionStartSendsAFullModelID3523(t *testing.T) {
	for _, id := range []string{"claude-opus-5-5", "gpt-6.1-terra", "deepseek/deepseek-v4-pro-0813", "claude-sonnet-5-5[1m]"} {
		in, stderr := bindModelStart(t, "hlg_abc", "", "--model", id)
		if in["llmModel"] != id {
			t.Errorf("--model %s: a full id must be sent, got %#v", id, in["llmModel"])
		}
		if strings.Contains(stderr, "--model not reported") {
			t.Errorf("--model %s: nothing to note, got %q", id, stderr)
		}
	}
}

// HADRON_START_SETTINGS_APPLIED=false with a grant: the server keeps only what
// the bind reports (resolvers.mutation.session.ts:331-353), so a --model here
// would be recorded as run. It is dropped, even a full id: the bind cannot
// tell it from the start's request.
func TestSessionStartNeverReportsTheRequestedModelWhenSettingsNotApplied3523(t *testing.T) {
	for _, m := range []string{"claude-opus-5-5", "sonnet"} {
		in, stderr := bindModelStart(t, "hlg_abc", "false", "--model", m)
		if in["startSettingsApplied"] != false {
			t.Fatalf("precondition: startSettingsApplied must be false, input %#v", in)
		}
		if v, sent := in["llmModel"]; sent {
			t.Errorf("--model %s with settings not applied must not be sent, got %#v", m, v)
		}
		if strings.Count(stderr, "--model not reported") != 1 || !strings.Contains(stderr, "not applied") {
			t.Errorf("--model %s: want one stderr line naming the not-applied drop, got %q", m, stderr)
		}
	}
}

func TestSessionResumeDropsAModelAlias3523(t *testing.T) {
	teamGitDir(t)
	t.Setenv("HADRON_LAUNCH_GRANT", "")
	gql, captured := captureGraphQL(t, resumeStubs("STARTED"))
	f, _ := testFactory(t)
	var errOut bytes.Buffer
	f.IOStreams.ErrOut = &errOut
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "start", "--tool", "claude-code", "--model", "sonnet", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	in := resumeInput(t, captured["ResumeTeamSession"])
	if v, sent := in["llmModel"]; sent {
		t.Errorf("a resume must not send an alias, got llmModel=%#v", v)
	}
	if strings.Count(errOut.String(), "--model not reported") != 1 {
		t.Errorf("want one stderr line, got %q", errOut.String())
	}
}

// A Codex-native Stop hook invocation, through the --hook entry. The stdin
// payload and the rollout are those of a real `codex exec` run (codex-cli
// 0.171.0, 2026-12-01) with only its paths replaced: Codex passes
// session_id, transcript_path and cwd plus its own fields (hook_event_name,
// model, turn_id, permission_mode, stop_hook_active, last_assistant_message),
// and its rollout under $CODEX_HOME/sessions carries the identity in
// session_meta and the model in turn_context.
func TestSyncModelHookReportsTheModelOfANativeCodexStopHook3523(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	b := filepath.Join(teamGitDir(t), "hadron-team-session.json")
	if err := os.WriteFile(b, []byte(bindingWithTeamFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(codexHome, "sessions", "2026", "12", "01")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(dir, "rollout-2026-12-01T14-06-58-01a231ee-1be8-7a11-b42a-e0394102adbc.jsonl")
	fixture := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("testdata", "codex-native-hook-3523", name))
		if err != nil {
			t.Fatal(err)
		}
		r := strings.NewReplacer(`"@CWD@"`, jsonString(cwd), `"@TRANSCRIPT@"`, jsonString(rollout))
		return r.Replace(string(raw))
	}
	// The hook payload carries its own "model" too, equal to the rollout's in
	// the real run. The rollout's turn_context is given a distinct id here, so
	// the pin shows the model is read from the recorded transcript, never
	// taken from the hook's claim.
	body := strings.Replace(fixture("rollout.jsonl"), `"model":"gpt-6.1-terra"`, `"model":"gpt-6.1-terra-rollout"`, 1)
	if !strings.Contains(body, "gpt-6.1-terra-rollout") {
		t.Fatal("fixture: no turn_context model to replace")
	}
	if err := os.WriteFile(rollout, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	gql, captured := captureGraphQL(t, map[string]string{
		"GetTeamSession":    sessionWithTranscript(rollout),
		"UpdateTeamSession": modelLogSessionJSON,
	})
	out, stderr, err := runSyncOut(t, fixture("stop-hook-stdin.json"), gql.URL, "sync-model", "--hook")
	if err != nil {
		t.Fatalf("hook mode must exit 0: %v (stderr %q)", err, stderr)
	}
	// Codex reads a Stop hook's stdout as JSON control output: empty is the
	// only safe answer.
	if out != "" {
		t.Errorf("a Codex Stop hook must print nothing on stdout, got %q", out)
	}
	v := updateVars(t, captured)
	if v == nil {
		t.Fatalf("a native Codex hook must reach updateSession (stderr %q)", stderr)
	}
	if v["id"] != "s-new" || v["llmModel"] != "gpt-6.1-terra-rollout" {
		t.Errorf("vars = %v", v)
	}
}
