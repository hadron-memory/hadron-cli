package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

// cli#3524: on a launch the host poller marked (HADRON_RECORD_TRANSCRIPT),
// `session start` records the transcript the tool's OWN session id names, so
// the model-report hook has a file to read. Exactly one match, never a
// "newest file", and never over an explicit --transcript.

const (
	claudeID3524      = "693233eb-7c31-4348-bea4-e77b622c60fd"
	codexID3524       = "01a232b1-1a18-7ea3-baf1-638ebbb49c81"
	noteNoFile3524    = "note: transcript not recorded: no single transcript file matches this tool's session id, so the model-report hook cannot report this session's model\n"
	otherSession3524  = "00000000-1111-2222-3333-444444444444"
	recordEnvVar3524  = "HADRON_RECORD_TRANSCRIPT"
	claudeEnvVar3524  = "CLAUDE_CODE_SESSION_ID"
	codexEnvVar3524   = "CODEX_THREAD_ID"
	claudeHomeVar3524 = "CLAUDE_CONFIG_DIR"
)

// transcripts3524 lays out both tools' homes and points the environment at
// them, with another session's newer file beside each.
func transcripts3524(t *testing.T) (claudeFile, codexFile string) {
	t.Helper()
	claude, codex := t.TempDir(), t.TempDir()
	t.Setenv(claudeHomeVar3524, claude)
	t.Setenv("CODEX_HOME", codex)
	t.Setenv(claudeEnvVar3524, claudeID3524)
	t.Setenv(codexEnvVar3524, codexID3524)
	claudeFile = filepath.Join(claude, "projects", "-work-widgets", claudeID3524+".jsonl")
	day := filepath.Join(codex, "sessions", "2026", "12", "01")
	codexFile = filepath.Join(day, "rollout-2026-12-01T17-39-58-"+codexID3524+".jsonl")
	for _, f := range []string{claudeFile, codexFile,
		filepath.Join(claude, "projects", "-work-widgets", otherSession3524+".jsonl"),
		filepath.Join(day, "rollout-2026-12-01T18-00-00-"+otherSession3524+".jsonl")} {
		touch3524(t, f)
	}
	return claudeFile, codexFile
}

func touch3524(t *testing.T, f string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSessionStartRecordsTheLaunchedToolsTranscript3524(t *testing.T) {
	for _, tool := range []string{"claude", "codex"} {
		claudeFile, codexFile := transcripts3524(t)
		want := map[string]string{"claude": claudeFile, "codex": codexFile}[tool]
		t.Setenv(recordEnvVar3524, tool)
		in, stderr := bindModelStart(t, "")
		if in["transcriptPath"] != want {
			t.Errorf("%s: transcriptPath = %#v, want %s", tool, in["transcriptPath"], want)
		}
		if stderr != "" {
			t.Errorf("%s: stderr = %q", tool, stderr)
		}
	}
}

func TestSessionStartRecordsNoTranscriptUnlessAsked3524(t *testing.T) {
	for _, v := range []string{"", "gemini"} {
		transcripts3524(t)
		t.Setenv(recordEnvVar3524, v)
		in, stderr := bindModelStart(t, "")
		if got, sent := in["transcriptPath"]; sent {
			t.Errorf("%q: transcriptPath sent: %#v", v, got)
		}
		if stderr != "" {
			t.Errorf("%q: stderr = %q", v, stderr)
		}
	}
}

func TestSessionStartKeepsAnExplicitTranscript3524(t *testing.T) {
	for _, explicit := range []string{"/mine.jsonl", ""} {
		transcripts3524(t)
		t.Setenv(recordEnvVar3524, "claude")
		in, _ := bindModelStart(t, "", "--transcript", explicit)
		got, sent := in["transcriptPath"]
		if explicit == "" && sent || explicit != "" && got != explicit {
			t.Errorf("--transcript %q: sent %#v (%v)", explicit, got, sent)
		}
	}
}

func TestSessionStartRecordsOnlyOneExactMatch3524(t *testing.T) {
	for name, c := range map[string]struct {
		tool  string
		spoil func(t *testing.T, claudeFile, codexFile string)
	}{
		"no session id": {"claude", func(t *testing.T, _, _ string) { t.Setenv(claudeEnvVar3524, "") }},
		"no file":       {"claude", func(_ *testing.T, f, _ string) { _ = os.Remove(f) }},
		"two projects": {"claude", func(t *testing.T, f, _ string) {
			touch3524(t, filepath.Join(filepath.Dir(filepath.Dir(f)), "-other", filepath.Base(f)))
		}},
		"two rollouts": {"codex", func(t *testing.T, _, f string) {
			touch3524(t, filepath.Join(filepath.Dir(f), "rollout-2026-12-01T19-00-00-"+codexID3524+".jsonl"))
		}},
		"a path for an id": {"claude", func(t *testing.T, _, _ string) {
			t.Setenv(claudeEnvVar3524, "../-work-widgets/"+claudeID3524)
		}},
		"a wildcard for an id": {"codex", func(t *testing.T, _, _ string) { t.Setenv(codexEnvVar3524, "*") }},
		"not a regular file": {"claude", func(t *testing.T, f, _ string) {
			_ = os.Remove(f)
			if err := os.Symlink(filepath.Join(filepath.Dir(f), otherSession3524+".jsonl"), f); err != nil {
				t.Skip(err)
			}
		}},
		"not an id shape": {"claude", func(t *testing.T, f, _ string) {
			t.Setenv(claudeEnvVar3524, "latest")
			touch3524(t, filepath.Join(filepath.Dir(f), "latest.jsonl"))
		}},
		// A second match could hide in a directory that cannot be read.
		"an unreadable directory": {"claude", func(t *testing.T, f, _ string) {
			unreadable3524(t, filepath.Join(filepath.Dir(filepath.Dir(f)), "-closed"))
		}},
		"an unreadable day": {"codex", func(t *testing.T, _, f string) { unreadable3524(t, filepath.Join(filepath.Dir(filepath.Dir(f)), "02")) }},
		// A Codex agent may inherit a Claude id: only the launched tool's counts.
		"another tool's id": {"codex", func(t *testing.T, _, _ string) { t.Setenv(codexEnvVar3524, "") }},
	} {
		t.Run(name, func(t *testing.T) {
			claudeFile, codexFile := transcripts3524(t)
			t.Setenv(recordEnvVar3524, c.tool)
			c.spoil(t, claudeFile, codexFile)
			in, stderr := bindModelStart(t, "")
			if got, sent := in["transcriptPath"]; sent {
				t.Errorf("transcriptPath sent: %#v", got)
			}
			if stderr != noteNoFile3524 {
				t.Errorf("stderr = %q, want %q", stderr, noteNoFile3524)
			}
		})
	}
}

func TestSessionResumeRecordsTheLaunchedToolsTranscript3524(t *testing.T) {
	claudeFile, _ := transcripts3524(t)
	t.Setenv(recordEnvVar3524, "claude")
	in, stderr := resumeWithModel(t, "")
	if in["transcriptPath"] != claudeFile {
		t.Errorf("transcriptPath = %#v, want %s", in["transcriptPath"], claudeFile)
	}
	if stderr != "" {
		t.Errorf("stderr = %q", stderr)
	}
}

// Pin (g): a match reached only through a symlinked directory below the
// transcript root lies outside it, so it is not recorded.
func TestSessionStartRecordsNothingOutsideTheTranscriptRoot3524(t *testing.T) {
	for _, tool := range []string{"claude", "codex"} {
		claudeFile, codexFile := transcripts3524(t)
		file := map[string]string{"claude": claudeFile, "codex": codexFile}[tool]
		dir := filepath.Dir(file)
		outside := filepath.Join(t.TempDir(), "moved")
		if err := os.Rename(dir, outside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, dir); err != nil {
			t.Skip(err)
		}
		t.Setenv(recordEnvVar3524, tool)
		in, stderr := bindModelStart(t, "")
		if got, sent := in["transcriptPath"]; sent {
			t.Errorf("%s: transcriptPath sent: %#v", tool, got)
		}
		if stderr != noteNoFile3524 {
			t.Errorf("%s: stderr = %q, want %q", tool, stderr, noteNoFile3524)
		}
	}
}

// The root itself may be a symlink (account profiles share one projects
// directory that way): it is still the tool's transcript root, the one
// `sync-model` resolves too.
func TestSessionStartFollowsASymlinkedTranscriptRoot3524(t *testing.T) {
	claudeFile, _ := transcripts3524(t)
	root := filepath.Dir(filepath.Dir(claudeFile))
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Rename(root, shared); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, root); err != nil {
		t.Skip(err)
	}
	t.Setenv(recordEnvVar3524, "claude")
	in, _ := bindModelStart(t, "")
	if in["transcriptPath"] != claudeFile {
		t.Errorf("transcriptPath = %#v, want %s", in["transcriptPath"], claudeFile)
	}
}

func unreadable3524(t *testing.T, dir string) {
	t.Helper()
	if err := os.Mkdir(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("this user reads any directory")
	}
}
