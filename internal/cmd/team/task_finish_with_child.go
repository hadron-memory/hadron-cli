package team

import (
	"context"

	"github.com/Khan/genqlient/graphql"
	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

const finishWithChildHelp = `--finish-with-child enables automatic completion of a STARTED parent once it has at least one direct child and every direct child has finished. Cancelled or BACKLOG children block completion. Each level is checked separately. The last child's outcome, summary and evidence are copied with a note. This does not end a worker session. Use --finish-with-child=false to disable it. Omission defaults to false at creation and preserves the existing or cloned choice on update or clone. If the copied outcome is not allowed, or a review seat lacks a verdict, the parent stays started.`

// Probe a skipped field: validation occurs without resolving or changing a task.
func requireFinishWithChild(ctx context.Context, client graphql.Client) error {
	_, err := gen.AgentTaskFinishWithChildProbe(ctx, client)
	if api.IsFrameworkValidationOnlyFor(err, "finishWithChild") {
		return exitcode.Newf(exitcode.Usage, "--finish-with-child needs a newer server that supports finishWithChild; nothing was written")
	}
	if err != nil {
		return mapTaskError(err)
	}
	return nil
}
