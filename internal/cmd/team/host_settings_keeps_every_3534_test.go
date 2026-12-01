package team

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
	"github.com/spf13/cobra"
)

// runSettingsHost3534 runs `settings-check --host h` with env as the doctor env, an empty HOME, and a
// Claude launcher link that names no version. It returns stdout and the exit code.
func runSettingsHost3534(t *testing.T, env hostDoctorEnv, asJSON bool) (string, int) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	prev := newHostDoctorEnv
	newHostDoctorEnv = func(*cobra.Command, *cmdutil.Factory) hostDoctorEnv { return env }
	t.Cleanup(func() { newHostDoctorEnv = prev })
	streams, out, _ := output.Test()
	cmd := newCmdTeamHostSettingsCheck(&cmdutil.Factory{IOStreams: streams, JSON: asJSON})
	cmd.SetArgs([]string{"--host", "h", "--claude-bin", filepath.Join(t.TempDir(), "claude")})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	return out.String(), exitcode.FromError(err)
}

// accounts3534 writes a trusted accounts file and points env at it.
func accounts3534(t *testing.T, env *hostDoctorEnv, body string) {
	t.Helper()
	dir, err := os.MkdirTemp(settingsTempRoot3227(), "settings-3534-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "accounts.yaml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	env.AccountsPath = func() (string, error) { return path, nil }
}

func setup3534(source, profile string, as ...hostAssignmentDTO) func(string) (hostSetupDTO, error) {
	return func(string) (hostSetupDTO, error) {
		return hostSetupDTO{Source: source, Profile: profile, Assignments: as}, nil
	}
}

func strp3534(s string) *string { return &s }

// cli#3534: one unresolved assignment no longer stops the check before any report. Each is its own
// DRIFT / ACCOUNT_UNKNOWN row with nothing guessed, the healthy worker is still checked, and the run exits 5.
func TestSettingsCheckKeepsEveryAssignment3534(t *testing.T) {
	for _, tc := range []struct {
		name string
		bad  hostAssignmentDTO
	}{
		{"missing account", hostAssignmentDTO{WorkerID: "w-bad", Workdir: "r/bad", Family: "claude", AccountProfile: strp3534("gone")}},
		{"family mismatch", hostAssignmentDTO{WorkerID: "w-bad", Workdir: "r/bad", Family: "claude", AccountProfile: strp3534("cx")}},
		{"unknown family without account", hostAssignmentDTO{WorkerID: "w-bad", Workdir: "r/bad", Family: "deepseek"}},
		// BLIND F1: a server-sent worker name does not change the worker ref the unresolved set is keyed by.
		{"named worker with a missing account", hostAssignmentDTO{WorkerID: "w-bad", WorkerName: strp3534("Bad"), Workdir: "r/bad", Family: "claude", AccountProfile: strp3534("gone")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := doctorEnv3236(true, "ext4")
			accounts3534(t, &env, "accounts:\n  cx:\n    family: codex\n")
			env.Setup = setup3534("SERVER", hostProfileAvailable,
				hostAssignmentDTO{WorkerID: "w-ok", Workdir: "r/ok", Family: "claude"}, tc.bad)
			out, code := runSettingsHost3534(t, env, true)
			if code != exitcode.Conflict {
				t.Fatalf("exit %d, want 5\n%s", code, out)
			}
			var raw struct {
				Worktrees []map[string]json.RawMessage `json:"worktrees"`
			}
			if err := json.Unmarshal([]byte(out), &raw); err != nil {
				t.Fatalf("the full report must print: %v\n%s", err, out)
			}
			rows := map[string]map[string]json.RawMessage{}
			for _, r := range raw.Worktrees {
				var w string
				_ = json.Unmarshal(r["worker"], &w)
				rows[w] = r
			}
			if _, ok := rows["w-ok"]; !ok {
				t.Fatalf("the healthy worker's row is missing:\n%s", out)
			}
			bad, ok := rows["w-bad"]
			if !ok {
				t.Fatalf("the unresolved worker's row is missing:\n%s", out)
			}
			keys := []string{}
			for k := range bad {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if strings.Join(keys, ",") != "effective,path,reasons,source,status,worker,worktree" {
				t.Fatalf("row keys moved: %v", keys)
			}
			for k, want := range map[string]string{"status": `"DRIFT"`, "reasons": `["ACCOUNT_UNKNOWN"]`, "effective": "null", "source": "null"} {
				var c bytes.Buffer
				if err := json.Compact(&c, bad[k]); err != nil {
					t.Fatal(err)
				}
				if got := c.String(); got != want {
					t.Fatalf("unresolved row %s = %s, want %s\n%s", k, got, want, out)
				}
			}
		})
	}
}

// The human table prints the same rows, never OFF or NOT_APPLICABLE for an unresolved assignment.
func TestSettingsCheckUnresolvedHumanRow3534(t *testing.T) {
	env := doctorEnv3236(true, "ext4")
	accounts3534(t, &env, "accounts:\n  cx:\n    family: codex\n")
	env.Setup = setup3534("SERVER", hostProfileAvailable,
		hostAssignmentDTO{WorkerID: "w-ok", Workdir: "r/ok", Family: "claude"},
		hostAssignmentDTO{WorkerID: "w-bad", Workdir: "r/bad", Family: "claude", AccountProfile: strp3534("cx")})
	out, code := runSettingsHost3534(t, env, false)
	if code != exitcode.Conflict {
		t.Fatalf("exit %d, want 5\n%s", code, out)
	}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) > 0 && f[0] == "w-bad" {
			if strings.Join(f[1:], " ") != "— DRIFT unknown ACCOUNT_UNKNOWN -" {
				t.Fatalf("unresolved human row %q", l)
			}
			return
		}
	}
	t.Fatalf("no row for w-bad:\n%s", out)
}

// HOST-sourced setup has its own exact refusal; a server without account profiles has another.
func TestSettingsCheckSetupRefusals3534(t *testing.T) {
	const hostMsg = "App uses HOST-sourced setup; use --config <host.yaml>; no workers were checked"
	env := doctorEnv3236(true, "ext4")
	env.Setup = setup3534("HOST", hostProfileAvailable, hostAssignmentDTO{WorkerID: "w", Family: "claude"})
	_, _, err := settingsPlatformConfig(t.Context(), env, "h")
	if exitcode.FromError(err) != exitcode.Conflict || err.Error() != hostMsg {
		t.Fatalf("HOST source: %v (exit %d), want exit 5 %q", err, exitcode.FromError(err), hostMsg)
	}
	env.Setup = setup3534("SERVER", hostProfileUnavailable, hostAssignmentDTO{WorkerID: "w", Family: "claude"})
	_, _, err = settingsPlatformConfig(t.Context(), env, "h")
	if exitcode.FromError(err) != exitcode.Conflict || err == nil || err.Error() == hostMsg || strings.Contains(err.Error(), "host setup or") {
		t.Fatalf("unavailable profiles: %v (exit %d), want its own exit-5 refusal", err, exitcode.FromError(err))
	}
}

// A refused whole accounts file still refuses with no report; Orca unavailable still exits 10.
func TestSettingsCheckWholeFileAndOrcaRefusals3534(t *testing.T) {
	env := doctorEnv3236(true, "ext4")
	accounts3534(t, &env, "accounts: [broken")
	env.Setup = setup3534("SERVER", hostProfileAvailable, hostAssignmentDTO{WorkerID: "w", Workdir: "r/w", Family: "claude"})
	if out, code := runSettingsHost3534(t, env, true); code != exitcode.Conflict || out != "" {
		t.Fatalf("unreadable accounts file: exit %d, out %q; want exit 5 and no report", code, out)
	}
	env = doctorEnv3236(false, "ext4")
	accounts3534(t, &env, "accounts:\n  cx:\n    family: codex\n")
	env.Setup = setup3534("SERVER", hostProfileAvailable, hostAssignmentDTO{WorkerID: "w", Workdir: "r/w", Family: "claude", AccountProfile: strp3534("gone")})
	if out, code := runSettingsHost3534(t, env, true); code != exitcode.OrcaUnreachable || out != "" {
		t.Fatalf("Orca unavailable: exit %d, out %q; want exit 10 and no report", code, out)
	}
}
