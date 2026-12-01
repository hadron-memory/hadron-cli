package team

import (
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
