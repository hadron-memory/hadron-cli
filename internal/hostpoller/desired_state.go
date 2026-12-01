package hostpoller

import "github.com/hadron-memory/hadron-cli/internal/api/gen"

// The platform's desired-state values this package acts on, taken from the
// generated schema enums so each is spelled once (hadron-cli#3449). A
// RelaunchWorker carries them as strings: Desired is the run state, Reason why.
const (
	desiredRunning = string(gen.DesiredRunStateRunning)
	desiredStopped = string(gen.DesiredRunStateStopped)

	reasonLongLived  = string(gen.DesiredStateReasonLongLived)
	reasonHoldsTask  = string(gen.DesiredStateReasonHoldsTask)
	reasonNoOpenTask = string(gen.DesiredStateReasonNoOpenTask)
)
