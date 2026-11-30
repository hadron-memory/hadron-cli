package team

import (
	"context"
	"errors"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
)

// OpenTasks answers whether any task assigned to the worker in the App is still
// pending or started: the fresh "task finished" read of the stop after an
// agent-ended session (hadron-cli#2980). Host key, no worker session. Any
// error, and an answer row that is not PENDING or STARTED, is an error: the
// caller then stops nothing (unknown is never "no open task").
func (s *hostServer) OpenTasks(ctx context.Context, appID, workerID string) (bool, error) {
	if appID == "" || workerID == "" {
		return false, errors.New("the open-task read names no App or worker")
	}
	ctx, cancel := context.WithTimeout(api.WithoutSession(ctx), 30*time.Second)
	defer cancel()
	resp, err := gen.HostWorkerOpenTasks(ctx, s.client, appID, workerID)
	if err != nil {
		return false, api.MapError(err)
	}
	if resp == nil || resp.AgentTasksPage == nil {
		return false, errors.New("the server answered the open-task read with no page")
	}
	page := resp.AgentTasksPage
	// The count and the items must agree with the filter: a negative total, a
	// total with no item, an item with no total, or an item outside PENDING and
	// STARTED is a malformed answer, never "no open task".
	if page.Total < 0 || (page.Total > 0) != (len(page.Items) > 0) {
		return false, errors.New("the open-task read's count and items disagree")
	}
	for _, t := range page.Items {
		if t == nil || (t.Status != gen.AgentTaskStatusPending && t.Status != gen.AgentTaskStatusStarted) {
			return false, errors.New("the open-task read returned a task that is not pending or started")
		}
	}
	return page.Total > 0, nil
}
