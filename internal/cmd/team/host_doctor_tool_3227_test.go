package team

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/hostfacts"
)

func TestDoctorUsesExplicitToolProgram3227(t *testing.T) {
	env := doctorEnv3236(true, "ext4")
	name := "work"
	entry := hostfacts.Entry{Family: "deepseek", AgentTool: "claude-code"}
	acc := hostfacts.Accounts{Present: true, Entries: map[string]hostfacts.Entry{name: entry}}
	worker, _ := evalWorker(env, hostAssignmentDTO{WorkerID: "w", Family: "deepseek", AccountProfile: &name}, hostProfileAvailable, acc, nil, "/accounts", nil, nil, false, false)
	if worker.Status != "OK" || worker.Program == nil || *worker.Program != "/bin/claude" {
		t.Fatalf("worker: %+v", worker)
	}
}

func TestDoctorNeedsSelectedToolProgram3227(t *testing.T) {
	dir, err := os.MkdirTemp(settingsTempRoot3227(), "doctor-tool-3227-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "accounts.yaml")
	if err := os.WriteFile(path, []byte("accounts:\n  work:\n    family: deepseek\n    tool: claude-code\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, available := range []bool{true, false} {
		t.Run(fmt.Sprint(available), func(t *testing.T) {
			env := doctorEnv3236(true, "ext4")
			env.AccountsPath = func() (string, error) { return path, nil }
			look := env.Facts.LookPath
			env.Facts.LookPath = func(name string) (string, error) {
				if name == "claude" && !available {
					return "", os.ErrNotExist
				}
				return look(name)
			}
			name := "work"
			env.Setup = func(string) (hostSetupDTO, error) {
				return hostSetupDTO{Source: "SERVER", Profile: hostProfileAvailable, Assignments: []hostAssignmentDTO{{WorkerID: "w", Family: "deepseek", AccountProfile: &name}}}, nil
			}
			d, _, _ := buildHostDoctor(context.Background(), env, "host", true)
			if len(d.Accounts) != 1 || d.Accounts[0].ProgramFound != available {
				t.Fatalf("account: %+v", d.Accounts)
			}
			for _, fact := range d.Facts {
				if fact.Fact == "agent program (claude)" {
					want := "FOUND"
					if !available {
						want = "MISSING"
					}
					if !fact.Needed || fact.Status != want {
						t.Fatalf("fact: %+v", fact)
					}
					return
				}
			}
			t.Fatal("missing Claude program fact")
		})
	}
}
