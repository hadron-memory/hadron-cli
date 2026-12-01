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

func bindModelStart(t *testing.T, applied string, args ...string) (map[string]any, string) {
	t.Helper()
	teamGitDir(t)
	t.Setenv("HADRON_LAUNCH_GRANT", "hlg_abc")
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

const (
	noteAlias3523      = "note: --model not reported: it is a model alias (such as sonnet or fable), not a full model id; the running model is recorded only once `hadron team session sync-model` or `set-model` reports it\n"
	noteNotApplied3523 = "note: --model not reported: this launch's run settings were not applied, so it may name the model the start asked for rather than the one running; the running model is recorded only once `hadron team session sync-model` or `set-model` reports it\n"
)

// Claude Code's own alias table (2.1.333: sonnet, opus, haiku, fable, best,
// opusplan and the [1m] forms), plus default and the tier name mythos. The
// exact stderr comparison proves one line and no echo of the value at once.
func TestSessionStartDropsAModelAlias3523(t *testing.T) {
	for _, alias := range []string{
		"sonnet", "opus", "haiku", "fable", "best", "opusplan", "default", "mythos",
		"Opus", " sonnet ", "sonnet[1m]", "opus[1m]", "fable[1m]", "sonnet [1m]",
	} {
		in, stderr := bindModelStart(t, "", "--model", alias)
		if v, sent := in["llmModel"]; sent {
			t.Errorf("--model %q: an alias must not be sent, got llmModel=%#v", alias, v)
		}
		if stderr != noteAlias3523 {
			t.Errorf("--model %q: stderr = %q, want exactly %q", alias, stderr, noteAlias3523)
		}
	}
}

// A blank value (--model "$M" with M unset) is an omitted one: nothing sent,
// nothing noted.
func TestSessionStartTreatsABlankModelAsOmitted3523(t *testing.T) {
	for _, m := range []string{"", "   "} {
		in, stderr := bindModelStart(t, "", "--model", m)
		if v, sent := in["llmModel"]; sent {
			t.Errorf("--model %q: a blank model must not be sent, got %#v", m, v)
		}
		if stderr != "" {
			t.Errorf("--model %q: nothing to note, got %q", m, stderr)
		}
	}
}

func TestSessionStartSendsAFullModelID3523(t *testing.T) {
	for _, id := range []string{"claude-opus-5-5", "gpt-6.1-terra", "deepseek/deepseek-v4-pro-0813", "claude-sonnet-5-5[1m]"} {
		for _, applied := range []string{"", "true"} {
			in, stderr := bindModelStart(t, applied, "--model", id)
			if in["llmModel"] != id {
				t.Errorf("--model %s (applied %q): a full id must be sent, got %#v", id, applied, in["llmModel"])
			}
			if stderr != "" {
				t.Errorf("--model %s (applied %q): nothing to note, got %q", id, applied, stderr)
			}
		}
	}
}

// HADRON_START_SETTINGS_APPLIED=false with a grant: the server keeps only what
// the bind reports (hadron-server#5791 R14), so a --model here would be
// recorded as run. It is dropped, even a full id: the bind cannot tell it from
// the start's request.
func TestSessionStartNeverReportsTheRequestedModelWhenSettingsNotApplied3523(t *testing.T) {
	for _, m := range []string{"claude-opus-5-5", "sonnet"} {
		in, stderr := bindModelStart(t, "false", "--model", m)
		if in["startSettingsApplied"] != false {
			t.Fatalf("precondition: startSettingsApplied must be false, input %#v", in)
		}
		if v, sent := in["llmModel"]; sent {
			t.Errorf("--model %s with settings not applied must not be sent, got %#v", m, v)
		}
		if stderr != noteNotApplied3523 {
			t.Errorf("--model %s: stderr = %q, want exactly %q", m, stderr, noteNotApplied3523)
		}
	}
}

// Without a grant the not-applied signal does not apply (the server refuses
// false without one, #2209), so a full id still rides.
func TestSessionStartWithoutAGrantSendsAFullIDEvenWhenNotApplied3523(t *testing.T) {
	teamGitDir(t)
	t.Setenv("HADRON_LAUNCH_GRANT", "")
	t.Setenv("HADRON_START_SETTINGS_APPLIED", "false")
	gql, captured := captureGraphQL(t, map[string]string{
		"GetWorker":        `{"data":{"worker":` + irisWorkerJSON + `}}`,
		"TeamSessionsPage": `{"data":{"sessionsPage":{"total":0,"hasMore":false,"items":[]}}}`,
		"StartTeamSession": `{"data":{"startSession":` + startedSessionJSON + `}}`,
	})
	f, _ := testFactory(t)
	var errOut bytes.Buffer
	f.IOStreams.ErrOut = &errOut
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "start", "--as", "wkr1", "--tool", "claude-code", "--model", "claude-opus-5-5", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	in, stderr := startInput(t, captured["StartTeamSession"]), errOut.String()
	if in["llmModel"] != "claude-opus-5-5" {
		t.Errorf("a grantless bind must send a full id, got %#v (input %#v)", in["llmModel"], in)
	}
	if strings.Contains(stderr, "--model not reported") {
		t.Errorf("nothing to note, got %q", stderr)
	}
}

// A locally refused command prints no model note: the note is judged after
// local refusals, just before the bind.
func TestSessionStartRefusalPrintsNoModelNote3523(t *testing.T) {
	teamGitDir(t)
	t.Setenv("HADRON_LAUNCH_GRANT", "hlg_abc")
	t.Setenv("HADRON_START_SETTINGS_APPLIED", "")
	gql, _ := captureGraphQL(t, launchGrantStubs())
	f, _ := testFactory(t)
	var errOut bytes.Buffer
	f.IOStreams.ErrOut = &errOut
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "start", "--tool", "claude-code", "--force", "--model", "sonnet", "--server", gql.URL})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "--force does not apply to a launch grant") {
		t.Fatalf("expected the --force launch-grant refusal, got %v", err)
	}
	if strings.Contains(errOut.String(), "--model not reported") {
		t.Errorf("a refused command must not print the model note, got %q", errOut.String())
	}
}

func resumeWithModel(t *testing.T, model string) (map[string]any, string) {
	t.Helper()
	teamGitDir(t)
	t.Setenv("HADRON_LAUNCH_GRANT", "")
	gql, captured := captureGraphQL(t, resumeStubs("STARTED"))
	f, _ := testFactory(t)
	var errOut bytes.Buffer
	f.IOStreams.ErrOut = &errOut
	root := NewRootCmd(f)
	root.SetArgs([]string{"team", "session", "start", "--tool", "claude-code", "--model", model, "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return resumeInput(t, captured["ResumeTeamSession"]), errOut.String()
}

func TestSessionResumeDropsAModelAlias3523(t *testing.T) {
	for _, alias := range []string{"sonnet", "fable[1m]"} {
		in, stderr := resumeWithModel(t, alias)
		if v, sent := in["llmModel"]; sent {
			t.Errorf("--model %s: a resume must not send an alias, got llmModel=%#v", alias, v)
		}
		if stderr != noteAlias3523 {
			t.Errorf("--model %s: stderr = %q, want exactly %q", alias, stderr, noteAlias3523)
		}
	}
}

func TestSessionResumeSendsAFullModelID3523(t *testing.T) {
	in, stderr := resumeWithModel(t, "claude-opus-5-5")
	if in["llmModel"] != "claude-opus-5-5" {
		t.Errorf("a resume must send a full id, got %#v", in["llmModel"])
	}
	if stderr != "" {
		t.Errorf("nothing to note, got %q", stderr)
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
