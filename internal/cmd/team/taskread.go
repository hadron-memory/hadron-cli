package team

// `team task get|list|tree` — the read half of #830. Plain reads: no session
// header, no read-state side effects, the server's derivation rendered as
// returned.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// taskStatusDoc is the one help-text spelling of the status set.
const taskStatusDoc = "PENDING, BACKLOG, STARTED, FINISHED or CANCELLED"

// alarmPageLimit bounds the tree's alarm paging even against a server that
// advances: 100 pages at the 200 cap is twenty thousand alarm events, past
// which a render wants a specialist tool, not a wider loop.
const alarmPageLimit = 100

// taskStatuses mirrors AgentTaskStatus; validated client-side so a typo is a
// usage error, not an empty server result.
var taskStatuses = map[string]bool{
	"PENDING":   true,
	"BACKLOG":   true,
	"STARTED":   true,
	"FINISHED":  true,
	"CANCELLED": true,
}

// partyCell renders a party for a table cell: the name when there is one,
// else the id. Never empty enough to look like a bug.
func partyCell(p *taskPartyDTO) string {
	if p == nil {
		return "—"
	}
	if p.Name != nil && *p.Name != "" {
		return output.SafeCell(*p.Name)
	}
	return output.SafeCell(p.ID)
}

// reservedNoProjectParent reports whether a parented task's parent is the
// App's reserved AT0 "No project" project (cli#1320; server#2553,
// cor:agt:050:01). The handle grammar settles this without another read: the
// first segment is the project, AT0 is reserved for "no project", and
// parentage is fixed at creation, so a task parented on the reserved project
// carries exactly the handle AT0.<n>, one child segment. A real project
// (AT<n>, n >= 1), a subtask path (AT0.5.3, parented on a task), or a missing
// or malformed handle is not the reserved parent, and the display keeps the
// parent line: unknown shapes fail open, never hiding a real parent.
func reservedNoProjectParent(handle string) bool {
	rest, ok := strings.CutPrefix(handle, "AT0.")
	if !ok || rest == "" || strings.Contains(rest, ".") {
		return false
	}
	for i, r := range rest {
		// The grammar's child segment: [1-9][0-9]*, no leading zero.
		if r < '0' || r > '9' || (i == 0 && r == '0') {
			return false
		}
	}
	return true
}

// refNamesTask reports whether a task ref, as sent, names the task with this id
// and handle: its id, its bare handle, or its handle qualified as
// hrn:agenttask:<root>:<slug>:<handle> (typed, or composed from --app; flat or
// embedded-App form). The ref is parsed (taskRefParts), so a malformed URN or an
// extra segment does not match on a bare suffix.
//
// It compares the HANDLE only, never the App qualifier's text, on purpose: a
// renamed App's old slug still resolves to the same App (cor:urn:030:01), and
// the caller's rows are one App's chain, the App the server resolved the ref to,
// so a qualifier for "another App" cannot reach a row of this one.
func refNamesTask(ref, id, handle string) bool {
	if ref == id {
		return true
	}
	if handle == "" {
		return false
	}
	if strings.EqualFold(ref, handle) {
		return true
	}
	_, _, refHandle, ok := taskRefParts(ref)
	return ok && strings.EqualFold(refHandle, handle)
}

// ---- get ------------------------------------------------------------------

func newCmdTeamTaskGet(f *cmdutil.Factory) *cobra.Command {
	var clonesLimit, clonesOffset int
	cmd := &cobra.Command{
		Use:   "get <taskId>",
		Short: "Show one task",
		Long: `Show one task: its status, owner, assignee, priority, blocked state, the
project marker, the close-session and finish-with-child choices, its result once finished, the
first 20 dependencies in each direction (total/hasMore included;
` + "`task dependencies`" + ` pages the rest) and its clone links. Check it before a
lifecycle command to see what the task allows (the table in
` + "`team task --help`" + `).

Clone links (` + "`task clone`" + `): "cloned from" names the task this
one was made from, or "replaces" when that source is FINISHED or CANCELLED; it
is null when the task is no clone or the source is not readable to you. "clones"
is the first page of the tasks made from this one (a clone you cannot read is
left out), with total and hasMore; page it with --clones-limit/--clones-offset
(default 20, cap 200). In --json, clonedFrom is an object or null and clones is
{items, total, hasMore} with items [] when none. Reading the links needs a
server released on or after 2026-11-24 (the shared task-record read every task
command uses); an older one rejects the document as schema skew (exit 2).

The task is named by its id or handle (AT0.7, AT1.2). A bare handle is read in
the App you name with --app, else in the App of this worktree's worker-session
binding when it has one. With neither, the server works out the App and refuses
a bare handle that is ambiguous (TASK_HANDLE_QUALIFY, for a person in several
Apps): then use an id, --app, or a qualified handle such as
hrn:agenttask:acme.com:eng-team:AT1.2. A task you may not read answers "not
found", exit 4, exactly like a missing one (no existence oracle).

On a server without finish-with-child, the choice is unknown (null in JSON).

The "end conditions:" line lists the task's end conditions (PR_FROZEN,
SEATS_STARTED), "none" when it has none; --json carries endConditions as an
array, [] when empty. On a server without the field it reads "unknown (older
server)" and endConditions is null. See ` + "`task create --help`" + `.

Text output neutralises terminal controls and bounds displayed values. Multiline
values keep line breaks with indented continuations; --json carries complete,
original values.`,
		Example: "  hadron team task get AT0.7\n  hadron team task get AT0.7 --json\n  hadron team task get AT0.7 --clones-limit 50 --clones-offset 50",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkTaskPage(clonesLimit, clonesOffset); err != nil {
				return err
			}
			taskId, err := taskRefArgFromBinding(cmd.Context(), f, args)
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			resp, err := gen.AgentTaskGet(cmd.Context(), client, taskId, clonesLimit, clonesOffset)
			knownFinishWithChild, knownEndConditions := true, true
			if api.IsFrameworkValidationOnlyFor(err, "finishWithChild", "endConditions") {
				// A ladder of older documents: a server with finishWithChild but not
				// endConditions keeps the choice (cli#3612); one with neither falls to
				// the legacy document and both read as unknown.
				knownEndConditions = false
				mid, midErr := gen.AgentTaskGetNoEndConditions(cmd.Context(), client, taskId, clonesLimit, clonesOffset)
				switch {
				case midErr == nil:
					if resp, err = convertTaskGet(mid.AgentTask); err != nil {
						return err
					}
				case api.IsFrameworkValidationOnlyFor(midErr, "finishWithChild"):
					legacy, legacyErr := gen.AgentTaskGetLegacy(cmd.Context(), client, taskId, clonesLimit, clonesOffset)
					if legacyErr != nil {
						return mapTaskError(legacyErr)
					}
					knownFinishWithChild = false
					if resp, err = convertTaskGet(legacy.AgentTask); err != nil {
						return err
					}
				default:
					return mapTaskError(midErr)
				}
			} else if err != nil {
				return mapTaskError(err)
			}
			if resp.AgentTask == nil {
				return exitcode.Newf(exitcode.NotFound, "task not found (the ref given is not shown)")
			}
			base, err := taskDTOFrom(resp.AgentTask.AgentTaskFields)
			if err != nil {
				return err
			}
			detail := taskDetailDTO{taskDTO: base}
			if knownFinishWithChild {
				detail.FinishWithChild = boolPtr(resp.AgentTask.FinishWithChild)
			}
			if knownEndConditions {
				conditions := endConditionStrings(resp.AgentTask.EndConditions)
				detail.EndConditions = &conditions
			}
			if src := resp.AgentTask.ClonedFrom; src != nil {
				detail.ClonedFrom = &taskDependencyDTO{ID: src.Id, Handle: src.Handle, Title: src.Title, Status: string(src.Status)}
			}
			detail.Clones = &taskDependencyPageDTO{Items: []taskDependencyDTO{}}
			if p := resp.AgentTask.Clones; p != nil {
				if detail.Clones, err = dependencyPage("clones", p.Total, p.HasMore, p.Items); err != nil {
					return err
				}
			}
			return output.Write(f.IOStreams, f.JSON, detail, func(w io.Writer) error {
				if err := renderTaskDetail(w, detail.taskDTO); err != nil {
					return err
				}
				choice := "unknown (older server)"
				if detail.FinishWithChild != nil {
					choice = "no"
				}
				if detail.FinishWithChild != nil && *detail.FinishWithChild {
					choice = "yes"
				}
				if _, err := fmt.Fprintf(w, "  finish with child: %s\n", choice); err != nil {
					return err
				}
				if _, err := fmt.Fprintf(w, "  end conditions: %s\n", renderEndConditions(detail.EndConditions)); err != nil {
					return err
				}
				return renderCloneLinks(w, detail)
			})
		},
	}
	cmd.Flags().IntVar(&clonesLimit, "clones-limit", 20, "clones page size (the server caps it at 200)")
	cmd.Flags().IntVar(&clonesOffset, "clones-offset", 0, "offset into the clones page")
	return cmd
}

// taskDetailDTO is `task get`'s --json shape: the task plus its clone links
// (cli#1565). Other task commands keep taskDTO, so their shape does not move.
type taskDetailDTO struct {
	taskDTO
	FinishWithChild *bool                  `json:"finishWithChild"`
	EndConditions   *[]string              `json:"endConditions"`
	ClonedFrom      *taskDependencyDTO     `json:"clonedFrom"`
	Clones          *taskDependencyPageDTO `json:"clones"`
}

// renderCloneLinks prints the clone links after the task detail. "replaces"
// when the source is ended (FINISHED or CANCELLED), "cloned from" otherwise,
// as the server's schema documents; nothing is printed for a task with no
// link at all.
func renderCloneLinks(w io.Writer, d taskDetailDTO) error {
	if src := d.ClonedFrom; src != nil {
		label := "cloned from"
		if src.Status == "FINISHED" || src.Status == "CANCELLED" {
			label = "replaces"
		}
		if _, err := fmt.Fprintf(w, "  %s: %s (%s) %s: %s\n", label, output.SafeCell(src.Handle), output.SafeCell(src.ID), output.SafeCell(src.Status), output.SafeCell(src.Title)); err != nil {
			return err
		}
	}
	if d.Clones != nil && (d.Clones.Total > 0 || len(d.Clones.Items) > 0) {
		return renderDependencyPage(w, "clones", d.Clones)
	}
	return nil
}

func renderTaskDetail(w io.Writer, task taskDTO) error {
	line := func(format string, a ...any) error {
		_, err := fmt.Fprintf(w, format+"\n", a...)
		return err
	}
	head := output.SafeCell(task.ID)
	if task.Handle != "" {
		head = output.SafeCell(task.Handle) + "  " + output.SafeCell(task.ID)
	}
	if err := line("%s  %s  (%s)", head, output.SafeLine(task.Title, 500), output.SafeCell(task.Status)); err != nil {
		return err
	}
	if err := line("  priority: %d (1 = highest); blocked: %t", task.Priority, task.Blocked); err != nil {
		return err
	}
	if err := renderDependencyPage(w, "blocked by", task.BlockedBy); err != nil {
		return err
	}
	if err := renderDependencyPage(w, "blocks", task.Blocks); err != nil {
		return err
	}
	if task.MatchFailure != nil {
		if err := writeTaskMatchFailure(w, task.MatchFailure); err != nil {
			return err
		}
	}
	if task.Description != nil {
		if err := line("  %s", output.SafeBlock(*task.Description, 20000, "    ")); err != nil {
			return err
		}
	}
	if err := line("  app: %s", output.SafeCell(task.AppID)); err != nil {
		return err
	}
	if err := line("  owner: %s  created by: %s", partyCell(task.Owner), partyCell(task.CreatedBy)); err != nil {
		return err
	}
	if task.Assignee != nil {
		if err := line("  assignee: %s (assigned by %s)", partyCell(task.Assignee), partyCell(task.AssignedBy)); err != nil {
			return err
		}
	} else if task.Queued {
		if err := line("  queued: no assignee yet"); err != nil {
			return err
		}
	}
	if err := writeCloseSessionLine(w, task); err != nil {
		return err
	}
	if task.ParentTaskID != nil {
		if reservedNoProjectParent(task.Handle) {
			// cli#1320, option A (Holger 2026-11-04): the parent is the
			// reserved AT0 "No project" project the server parents every
			// --parent-less task on, not a parent anybody asked for; the
			// task's own handle AT0.<n> already says "no project".
			if err := line("  project: none"); err != nil {
				return err
			}
		} else if err := line("  parent: %s", output.SafeCell(*task.ParentTaskID)); err != nil {
			return err
		}
	}
	if task.IsProject {
		// cli#3109 (cor:agt:150): the marker says the task IS a project,
		// distinct from which project it sits under ("project: none"/"parent:"
		// above); a nested project carries both.
		if err := line("  project marker: yes"); err != nil {
			return err
		}
	}
	if task.WaitingOnChildren {
		if err := line("  waiting on children"); err != nil {
			return err
		}
	}
	if task.StartBy != nil {
		if err := line("  start by: %s", output.SafeCell(*task.StartBy)); err != nil {
			return err
		}
	}
	if task.FinishBy != nil {
		if err := line("  finish by: %s", output.SafeCell(*task.FinishBy)); err != nil {
			return err
		}
	}
	if len(task.Tags) > 0 {
		if err := line("  tags: %s", safeTaskValues(task.Tags, ", ")); err != nil {
			return err
		}
	}
	if task.ExternalID != nil {
		if err := line("  external id: %s", output.SafeLine(*task.ExternalID, 2048)); err != nil {
			return err
		}
	}
	if task.Source != nil {
		if err := line("  source: %s", output.SafeLine(*task.Source, 2048)); err != nil {
			return err
		}
	}
	if len(task.References) > 0 {
		if err := line("  references:"); err != nil {
			return err
		}
		for _, r := range task.References {
			text := output.SafeLine(r.Kind+" "+r.Target, 2048)
			if r.Label != nil {
				text += " (" + output.SafeLine(*r.Label, 512) + ")"
			}
			if err := line("    %s", text); err != nil {
				return err
			}
		}
	}
	if task.HandBack != nil {
		if err := line("  %s", handBackLine(task.HandBack)); err != nil {
			return err
		}
	}
	if len(task.Properties) > 0 {
		// Terminal-safe but not cut at a table cell's width: the server allows
		// 16 KiB and --json carries the value verbatim either way.
		if err := line("  properties: %s", output.SafeLine(string(task.Properties), 17000)); err != nil {
			return err
		}
	}
	if task.Requirements != nil {
		if len(task.Requirements.Roles) > 0 {
			if err := line("  roles: %s", safeTaskRequirementList(task.Requirements.Roles)); err != nil {
				return err
			}
		}
		if task.Requirements.TeamWorkerID != nil {
			if err := line("  team worker id: %s", output.SafeCell(*task.Requirements.TeamWorkerID)); err != nil {
				return err
			}
		}
		if task.Requirements.MinTier != nil {
			if err := line("  minTier: %s", output.SafeCell(*task.Requirements.MinTier)); err != nil {
				return err
			}
		}
		if err := line("  requirements: role=%s familyIn=%s familyNotIn=%s exclude=%s",
			output.SafeCell(strOr(task.Requirements.Role)),
			safeTaskRequirementList(task.Requirements.FamilyIn),
			safeTaskRequirementList(task.Requirements.FamilyNotIn),
			safeTaskRequirementList(task.Requirements.ExcludeWorkerIds)); err != nil {
			return err
		}
		if len(task.Requirements.ModelGroupIn)+len(task.Requirements.ModelGroupNotIn) > 0 {
			if err := line("  modelGroupIn=%s modelGroupNotIn=%s", safeTaskRequirementList(task.Requirements.ModelGroupIn), safeTaskRequirementList(task.Requirements.ModelGroupNotIn)); err != nil {
				return err
			}
		}
	}
	// cli#2206: the settings the task asks for, and beside them what its run
	// applied (cor:agt:050:01); both, or neither.
	if r := task.RunSettings; r != nil && task.AppliedRunSettings != nil {
		if err := line("  run settings: family=%s model=%s tier=%s effort=%s", settingCell(r.Family), settingCell(r.Model), settingCell(r.Tier), settingCell(r.Effort)); err != nil {
			return err
		}
	}
	if r := task.AppliedRunSettings; r != nil && task.RunSettings != nil {
		if err := line("  applied: family=%s model=%s effort=%s", settingCell(r.Family), settingCell(r.Model), settingCell(r.Effort)); err != nil {
			return err
		}
	}
	if task.Result != nil {
		if err := line("  result: %s", output.SafeCell(task.Result.Outcome)); err != nil {
			return err
		}
		if task.Result.Summary != nil {
			if err := line("    %s", output.SafeBlock(*task.Result.Summary, 20000, "      ")); err != nil {
				return err
			}
		}
		if task.Result.Evidence != nil {
			if err := line("    evidence: %s", output.SafeBlock(*task.Result.Evidence, 2048, "      ")); err != nil {
				return err
			}
		}
		if err := workedFromLines(w, task.Result, "    "); err != nil {
			return err
		}
	}
	if err := line("  created: %s", output.SafeCell(task.CreatedAt)); err != nil {
		return err
	}
	for _, stamp := range []struct {
		label string
		at    *string
	}{
		{"started", task.StartedAt},
		{"finished", task.FinishedAt},
		{"cancelled", task.CancelledAt},
		{"updated", task.UpdatedAt},
	} {
		if stamp.at != nil {
			if err := line("  %s: %s", stamp.label, output.SafeCell(*stamp.at)); err != nil {
				return err
			}
		}
	}
	return nil
}

// nullCell is the word a table prints for a null or empty value.
const nullCell = "—"

// strOr renders an optional string, an em dash for none.
func strOr(s *string) string {
	if s == nil || *s == "" {
		return nullCell
	}
	return *s
}

// ---- list -----------------------------------------------------------------

// taskListScope resolves the App scope a task listing runs against, and the
// binding behind it when there is one. BOTH list views (the ordinary one and
// --team) share it so the rationale lives in one place (cli#1289): listing needs
// an App, not a git worktree or a worker session, so the ABSENCE of a worktree
// (errNoWorktree) is not an error here, and resolveTeamAppScope names the App
// remedy when no App is available either. Every other binding error, a corrupt
// file included, is returned unchanged and is never treated as an absent scope.
func taskListScope(ctx context.Context, f *cmdutil.Factory) (appScope, *binding, error) {
	b, err := readBindingOrNilWithApp(ctx, f)
	if err != nil && !errors.Is(err, errNoWorktree) {
		return appScope{}, nil, err
	}
	scope, err := resolveTeamAppScope(ctx, f, b)
	if err != nil {
		return appScope{}, nil, err
	}
	return scope, b, nil
}

func newCmdTeamTaskList(f *cmdutil.Factory) *cobra.Command {
	var statuses []string
	var assignee, owner, creator, parent, tag, team, staleOver, text string
	var queued, rootsOnly, tree, overdue, matchFailed, unresolved bool
	var tagsAny, tagsAll []string
	var source, externalID, refTarget, refKind string
	var times [6]string
	var limit, offset int
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the App's tasks (newest first)",
		Long: `List the team App's tasks, newest first (the server's order). The App comes
from --app, else the configured App context, else the worktree binding; with
none of them the command is refused. No records is []/exit 0.

WHAT IT PRINTS. A table with one row per task: HANDLE (when any task has one),
ID, STATUS, PRIORITY (1 = highest), BLOCKED, BLOCKED BY and BLOCKS (counts),
TITLE, OWNER and ASSIGNEE ("(queued)" for a task waiting with no assignee,
"—" for none); columns are added when a row has the project marker, a minimum
tier, model groups, a finish-by time or a match failure. --json is the list of tasks, each with the
same fields. --limit/--offset page (default 20, cap 200); the server's hasMore
says whether rows remain past the page, and the continuation names the exact
--offset.

FILTERS. All combine with AND, except that repeated --status values are
alternatives (--status PENDING --status STARTED lists both). --status takes
PENDING, BACKLOG, STARTED, FINISHED or CANCELLED. --assignee, --owner and
--creator name a party (worker:<id, URN or name> or user:<id or handle>);
--queued keeps only pending tasks with no assignee; --roots-only drops
children; --parent lists one task's children. --text matches a
case-insensitive substring of title and description only; the server trims it
and refuses a blank or over-200-character value (BAD_USER_INPUT, exit 2).
Tags: --tag filters by one tag, and --tag-any (at least one) and --tag-all
(every one) each take several; a comma is part of a tag, not a separator.
--source matches the exact value, never a prefix, and so does --external-id:
the tasks that claim that outside item. An external id is held by at most one
ACTIVE task (backlog, pending or started) per App; finished and cancelled
tasks keep it, so the list can hold several, newest first. The live holder is
the one still active, and one call finds it, against the same App as the refused
create and with no other narrowing filter:
  --external-id <id> --status BACKLOG --status PENDING --status STARTED
An empty list then means no active
task matched under these filters (the newest ended task is not a holder); any
other filter can hide the holder. --ref <target> lists tasks carrying a typed
reference with exactly that target (never a prefix; the label is ignored), and
--ref-kind (issue, pull-request, node, task, url) narrows it to one kind;
--ref-kind alone is a usage error.
--unresolved narrows to FINISHED tasks with at least one finding without a
disposition (all four dispositions, including deferred, resolve a finding);
false or omission does not narrow. It cannot combine with --team, even when
false, and needs a server released on or after 2026-11-24 (the shared
task-record read). It lists finished tasks only, so with it the holder lookup
above cannot find an active holder.
--match-failed selects tasks marked by an unsuccessful create --match;
--match-failed=false selects unmarked tasks; omission keeps the old list. It
cannot combine with --team (exit 2 before any read). Marked rows show the
reason and time; JSON adds matchFailure only when present. These need a server
released on or after 2026-11-24 (the shared task-record read).

TIME FILTERS. --overdue lists tasks overdue on the server clock: a pending,
not-started task whose start-by has passed, or a pending or started task whose
finish-by has passed. An ended (finished or cancelled) task and a backlog task
are never overdue, and neither is a task with neither time. Blocking is
ignored and a person-assigned task counts like any other; --overdue=false
lists all other tasks. It is a filter, not an alarm (the stall.finish-by
deadline alarm is separate).
--created-/--started-/--finished-after and -before take RFC 3339 times with Z
or an offset and are inclusive bounds; a task with no start or finish time
never matches a range on it. A malformed time is a usage error (exit 2) and
nothing is sent. These filters do not combine with --team.

COORDINATOR VIEW (--team). The work in flight of one coordinator's team: the
coordinator — the bound worker for a bare --team, or --team=worker:<id, URN or
name> (attached with =) — plus every worker whose roster reportsTo chain
reaches them, in this App. It lists the App's tasks a team member OWNS, is
ASSIGNED or CREATED, plus every descendant of those, even where the
descendant's parties sit outside the team; owner/assignee cells say "(outside)"
for a worker in another reporting subtree and "(not on roster)" for one the
roster does not list (a retired worker: their tasks join only as a descendant
or through a current team member). A task a person created does not join
through its creator, and other Apps are never read. It reads every page of the
App's tasks (no truncation; a page that does not advance is refused, exit 1),
then applies --status after the join, so an open task under a finished team
task stays in view. It combines with --status, --text, --tree and
--stale-over. Every other filter, and --limit/--offset, is refused with --team
(exit 2); --tree and --stale-over work only with --team.
  --tree draws parent/child trees with status, idle time, owner, assignee,
    title and open alarms; a row whose parent is not shown is a root.
  --stale-over <duration> (e.g. 1h) keeps PENDING/STARTED tasks idle longer
    than that, where idle runs from the record's updatedAt, else startedAt,
    else createdAt. Records lag real progress (PR pushes, receipts); a stderr
    note says so.
Open alarms: an alarm is the platform's stall warning (` + "`team task tree --help`" + `
explains them). The count is each task's alarms still in
effect, the server's answer (the rows ` + "`team events --alarms-in-effect`" + ` returns),
read by a complete oldest-first walk; an alarm whose escalation ended is not
counted, even unacknowledged, though the end can lag by up to one evaluator
pass. If the walk stops early (the 100-page bound, or the server reports more
events without advancing its cursor) the counts are lower bounds: text prints
one INCOMPLETE line, counts as ≥N, and ? (not —) for an uncounted task;
--json marks every task openAlarmsIncomplete:true (a missing openAlarms then
means unknown, not none) and adds alarmCounts {complete:false, reason,
lastEventId, pages}. Both markers are absent on a complete walk.
--team --json is an object: {appId, coordinator, coordinatorSource, members,
staleOverSeconds, tasks}, each task the plain task plus ownerTeam/assigneeTeam
(team|outside|unknown|user|null), match (party|descendant), ageSeconds and
ageFrom; --tree changes text only.`,
		Example: `  hadron team task list --app acme.com:eng-team --assignee worker:Iris --status PENDING --status STARTED
  hadron team task list --app acme.com:eng-team --queued
  hadron team task list --app acme.com:eng-team --text "release notes" --status PENDING
  hadron team task list --app acme.com:eng-team --team=worker:Iris --tree --stale-over 1h`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			var textArg *string
			if cmd.Flags().Changed("text") {
				textArg = &text
			}
			for _, s := range statuses {
				if !taskStatuses[strings.ToUpper(s)] {
					return exitcode.Newf(exitcode.Usage, "--status takes %s", taskStatusDoc)
				}
			}
			if cmd.Flags().Changed("ref-kind") && !cmd.Flags().Changed("ref") {
				return exitcode.Newf(exitcode.Usage, "--ref-kind narrows --ref: name the target with --ref too (nothing was sent)")
			}
			var refFilter *gen.AgentTaskReferenceFilter
			if cmd.Flags().Changed("ref") {
				if refTarget == "" {
					return exitcode.Newf(exitcode.Usage, "--ref takes the exact target to match, got an empty value")
				}
				refFilter = &gen.AgentTaskReferenceFilter{Target: refTarget}
				if cmd.Flags().Changed("ref-kind") {
					k, err := taskRefKind("--ref-kind", refKind)
					if err != nil {
						return err
					}
					refFilter.Kind = &k
				}
			}
			stale, err := checkTeamListFlags(cmd, args, team, staleOver)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("team") {
				scope, b, err := taskListScope(ctx, f)
				if err != nil {
					return err
				}
				wanted := map[string]bool{}
				for _, s := range statuses {
					wanted[strings.ToUpper(s)] = true
				}
				return listTeamTasks(ctx, f, scope, b, teamTaskQuery{team: team, status: wanted, staleOver: stale, tree: tree, text: textArg})
			}
			if err := checkTaskPage(limit, offset); err != nil {
				return err
			}
			var status []gen.AgentTaskStatus
			for _, s := range statuses {
				status = append(status, gen.AgentTaskStatus(strings.ToUpper(s)))
			}
			var assigneeIn, ownerIn, creatorIn *gen.AgentTaskPartyInput
			if cmd.Flags().Changed("creator") {
				p, e := parseTaskPartyFlag("--creator", creator)
				if e != nil {
					return e
				}
				creatorIn = p
			}
			if assignee != "" {
				p, err := parseTaskPartyFlag("--assignee", assignee)
				if err != nil {
					return err
				}
				assigneeIn = p
			}
			if owner != "" {
				p, err := parseTaskPartyFlag("--owner", owner)
				if err != nil {
					return err
				}
				ownerIn = p
			}
			var bounds [6]*string
			for i, name := range taskTimeFlags {
				if !cmd.Flags().Changed(name) {
					continue
				}
				v, err := cmdutil.ParseTimeFlag(name, times[i])
				if err != nil {
					return err
				}
				bounds[i] = v
			}
			for i := 0; i < 6; i += 2 {
				if bounds[i] == nil || bounds[i+1] == nil {
					continue
				}
				a, _ := cmdutil.ParseStrictDateTime(*bounds[i])
				z, _ := cmdutil.ParseStrictDateTime(*bounds[i+1])
				if a.After(z) {
					return exitcode.Newf(exitcode.Usage, "--%s is after --%s: the range is empty (bounds are inclusive; equal instants are valid)", taskTimeFlags[i], taskTimeFlags[i+1])
				}
			}
			var unresolvedIn *bool
			if cmd.Flags().Changed("unresolved") {
				unresolvedIn = &unresolved
			}
			var matchFailedIn *bool
			if cmd.Flags().Changed("match-failed") {
				matchFailedIn = &matchFailed
			}
			var overdueIn *bool
			if cmd.Flags().Changed("overdue") {
				overdueIn = &overdue
			}
			// --parent names a task: an explicit --app qualifies a bare
			// handle before any read (cli#1831).
			if parent != "" {
				q, err := qualifyTaskRef(f, parent)
				if err != nil {
					return err
				}
				parent = q
			}
			scope, _, err := taskListScope(ctx, f)
			if err != nil {
				return err
			}
			return listTasks(ctx, f, scope, taskListQuery{
				assignee: assigneeIn, owner: ownerIn, creator: creatorIn, parent: optStr(parent), queued: optBool(queued),
				rootsOnly: optBool(rootsOnly), status: status, tag: optStr(tag), text: textArg, limit: limit, offset: offset,
				matchFailed: matchFailedIn,
				unresolved:  unresolvedIn,
				tagsAny:     nilIfEmpty(tagsAny), tagsAll: nilIfEmpty(tagsAll), source: optStr(source), externalID: optStr(externalID), reference: refFilter, overdue: overdueIn,
				createdAfter: bounds[0], createdBefore: bounds[1], startedAfter: bounds[2], startedBefore: bounds[3],
				finishedAfter: bounds[4], finishedBefore: bounds[5],
			})
		},
	}
	cmd.Flags().StringSliceVar(&statuses, "status", nil, "status filter, repeatable ("+taskStatusDoc+")")
	cmd.Flags().StringVar(&assignee, "assignee", "", "party filter (worker:<…> / user:<…>)")
	cmd.Flags().StringVar(&creator, "creator", "", "creator party filter (worker:<…> / user:<…>); not with --team")
	cmd.Flags().StringVar(&owner, "owner", "", "party filter (worker:<…> / user:<…>)")
	cmd.Flags().StringVar(&parent, "parent", "", "list this task's children")
	cmd.Flags().StringVar(&tag, "tag", "", "tag filter")
	cmd.Flags().StringArrayVar(&tagsAny, "tag-any", nil, "match at least one of these tags, repeatable (a comma is part of the tag)")
	cmd.Flags().StringArrayVar(&tagsAll, "tag-all", nil, "match every one of these tags, repeatable (a comma is part of the tag)")
	cmd.Flags().StringVar(&source, "source", "", "exact source value (no prefix matching)")
	cmd.Flags().StringVar(&externalID, "external-id", "", "the tasks claiming exactly this external id, such as an issue URL (no prefix matching); several can match (one ACTIVE holder plus finished or cancelled history, newest first)")
	cmd.Flags().StringVar(&refTarget, "ref", "", "tasks carrying a reference with exactly this target (the label is ignored)")
	cmd.Flags().StringVar(&refKind, "ref-kind", "", "narrow --ref to one kind ("+taskRefKindsDoc+")")
	cmd.Flags().BoolVar(&unresolved, "unresolved", false, "finished tasks with undisposed findings; false/omitted does not narrow; not with --team")
	cmd.Flags().BoolVar(&matchFailed, "match-failed", false, "filter marked match failures; false selects unmarked tasks; not with list --team")
	cmd.Flags().BoolVar(&overdue, "overdue", false, "overdue on the server clock: start-by passed and not started, or finish-by passed and not ended; --overdue=false lists all other tasks")
	for i, name := range taskTimeFlags {
		cmd.Flags().StringVar(&times[i], name, "", "RFC 3339 time with Z or an offset; inclusive bound")
	}
	cmd.Flags().StringVar(&text, "text", "", "case-insensitive substring of title and description only (server validates 1–200 characters)")
	cmd.Flags().BoolVar(&queued, "queued", false, "only queued tasks (pending, no assignee)")
	cmd.Flags().BoolVar(&rootsOnly, "roots-only", false, "drop child tasks")
	cmd.Flags().IntVar(&limit, "limit", taskListDefaultLimit, "page size (the server caps it at 200)")
	cmd.Flags().IntVar(&offset, "offset", 0, "page offset")
	cmd.Flags().StringVar(&team, "team", "", "a coordinator's team view: bare for the bound worker, or --team=worker:<ref>")
	cmd.Flags().Lookup("team").NoOptDefVal = teamFlagBound
	cmd.Flags().BoolVar(&tree, "tree", false, "with --team: render parent/child trees")
	cmd.Flags().StringVar(&staleOver, "stale-over", "", "with --team: keep PENDING/STARTED tasks idle longer than this duration (e.g. 1h)")
	return cmd
}

// taskListQuery is one AgentTaskList request's filters and page.
type taskListQuery struct {
	assignee, owner, creator *gen.AgentTaskPartyInput
	parent, tag, text        *string
	queued, rootsOnly        *bool
	status                   []gen.AgentTaskStatus
	limit, offset            int
	// The #1250 filters; any one set routes the read through AgentTaskListFiltered.
	tagsAny, tagsAll              []string
	source                        *string
	externalID                    *string
	reference                     *gen.AgentTaskReferenceFilter
	overdue                       *bool
	matchFailed                   *bool
	unresolved                    *bool
	createdAfter, createdBefore   *string
	startedAfter, startedBefore   *string
	finishedAfter, finishedBefore *string
}

// taskTimeFlags are the six date-range flags, in taskListQuery's bound order.
var taskTimeFlags = [6]string{"created-after", "created-before", "started-after", "started-before", "finished-after", "finished-before"}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// filtered reports whether a #1250 filter is set.
func (q taskListQuery) filtered() bool {
	return q.matchFailed != nil || q.tagsAny != nil || q.tagsAll != nil || q.source != nil || q.externalID != nil || q.reference != nil || q.overdue != nil ||
		q.createdAfter != nil || q.createdBefore != nil || q.startedAfter != nil || q.startedBefore != nil ||
		q.finishedAfter != nil || q.finishedBefore != nil
}

// taskListDefaultLimit is the page `task list` and `task mine` ask for when
// --limit is unset (cli#967: hidden defaults stay at 20 or less).
const taskListDefaultLimit = 20

func checkTaskPage(limit, offset int) error {
	if limit < 1 || limit > teamEventPageCap {
		return exitcode.Newf(exitcode.Usage, "--limit takes 1 to %d (the server's page cap) — another value would be clamped silently", teamEventPageCap)
	}
	if offset < 0 {
		return exitcode.Newf(exitcode.Usage, "--offset takes a non-negative page offset")
	}
	return nil
}

// taskPageInfo is one agentTasksPage answer's metadata (server#4622): the
// total the items were counted against in the same snapshot, whether rows
// remain past this page, and Served — the row count of the page as the server
// vouched for it. Walks and continuation lines advance by Served, never by a
// DTO list's length, so a continuation offset cannot drift from the server's
// offset even if the copy into taskDTOs ever changed shape (BLIND round 2,
// cli#2734: listTasks printed offset+len(tasks), right only while taskPageOf
// provably copies every row — the count is now carried, not re-derived).
type taskPageInfo struct {
	Total   int
	HasMore bool
	Served  int
}

// malformedTaskPage refuses an agentTasksPage answer that cannot be trusted:
// no page object, or an items list that is missing or null (a decoded empty
// array is non-nil, so that is never a legitimate empty page). The
// dependencyPage precedent (cli#1135): exit 1, never an empty success that
// would claim a quiet App (cli#2734).
func malformedTaskPage(what string) error {
	return exitcode.Newf(exitcode.Error, "server returned a malformed agentTasksPage answer: %s", what)
}

// taskPageOf validates one document's agentTasksPage answer and copies its
// rows and metadata. A null item is refused, not skipped: a silent skip would
// make the rows disagree with the page the server vouched for (cli#1182).
// fields names the embedded AgentTaskFields so the five documents' distinct
// generated item types share one copy.
func taskPageOf[E any, I interface {
	*E
}](items []I, info taskPageInfo, fields func(I) gen.AgentTaskFields) ([]taskDTO, taskPageInfo, error) {
	if items == nil {
		return nil, taskPageInfo{}, malformedTaskPage("items is missing or null")
	}
	// An empty page that claims more remain can never advance a walk: the
	// continuation is offset + rows served (cor:api:120:04), so offset + 0
	// would re-ask the same page forever. Refused as untrustworthy, like any
	// other malformed page, instead of looping to the page bound.
	if len(items) == 0 && info.HasMore {
		return nil, taskPageInfo{}, malformedTaskPage("an empty page claims more remain")
	}
	tasks := []taskDTO{}
	for i, it := range items {
		if it == nil {
			return nil, taskPageInfo{}, exitcode.Newf(exitcode.Error, "server returned a malformed agentTasksPage answer: item %d of %d is empty", i+1, len(items))
		}
		task, err := taskDTOFrom(fields(it))
		if err != nil {
			return nil, taskPageInfo{}, err
		}
		tasks = append(tasks, task)
	}
	// The page's own row count, carried alongside the copy: every walk that
	// advances by rows served reads this, so the offset it sends is the
	// server's arithmetic on the server's count (len(items)), never a
	// re-derivation from the DTO list.
	info.Served = len(items)
	return tasks, info, nil
}

// taskListPage preserves the original operation document when text is absent.
// Omitting a JSON variable alone does not hide an argument from GraphQL validation.
// It returns the page's metadata so callers never guess completeness from a
// full page (cli#2734).
func taskListPage(ctx context.Context, client graphql.Client, appRef string, q taskListQuery) ([]taskDTO, taskPageInfo, error) {
	if q.creator != nil {
		r, err := gen.AgentTaskListCreator(ctx, client, appRef, q.unresolved, q.assignee, q.createdAfter, q.createdBefore, q.finishedAfter, q.finishedBefore,
			q.matchFailed, &q.limit, &q.offset, q.overdue, q.owner, q.parent, q.queued, q.rootsOnly, q.reference, q.source, q.externalID, q.startedAfter, q.startedBefore,
			q.status, q.tag, q.tagsAll, q.tagsAny, q.text, q.creator)
		if err != nil {
			return nil, taskPageInfo{}, mapFindingError(err)
		}
		if r.AgentTasksPage == nil {
			return nil, taskPageInfo{}, malformedTaskPage("the page object is missing or null")
		}
		return taskPageOf(r.AgentTasksPage.Items, taskPageInfo{Total: r.AgentTasksPage.Total, HasMore: r.AgentTasksPage.HasMore},
			func(t *gen.AgentTaskListCreatorAgentTasksPageAgentTaskPageItemsAgentTask) gen.AgentTaskFields {
				return t.AgentTaskFields
			})
	}
	if q.unresolved != nil {
		r, err := gen.AgentTaskListUnresolved(ctx, client, appRef, q.unresolved, q.assignee, q.createdAfter, q.createdBefore, q.finishedAfter, q.finishedBefore,
			q.matchFailed, &q.limit, &q.offset, q.overdue, q.owner, q.parent, q.queued, q.rootsOnly, q.reference, q.source, q.externalID, q.startedAfter, q.startedBefore,
			q.status, q.tag, q.tagsAll, q.tagsAny, q.text)
		if err != nil {
			return nil, taskPageInfo{}, mapFindingError(err)
		}
		if r.AgentTasksPage == nil {
			return nil, taskPageInfo{}, malformedTaskPage("the page object is missing or null")
		}
		return taskPageOf(r.AgentTasksPage.Items, taskPageInfo{Total: r.AgentTasksPage.Total, HasMore: r.AgentTasksPage.HasMore},
			func(t *gen.AgentTaskListUnresolvedAgentTasksPageAgentTaskPageItemsAgentTask) gen.AgentTaskFields {
				return t.AgentTaskFields
			})
	}
	if q.filtered() {
		resp, err := gen.AgentTaskListFiltered(ctx, client, appRef, q.assignee, q.createdAfter, q.createdBefore, q.finishedAfter, q.finishedBefore,
			q.matchFailed, &q.limit, &q.offset, q.overdue, q.owner, q.parent, q.queued, q.rootsOnly, q.reference, q.source, q.externalID, q.startedAfter, q.startedBefore,
			q.status, q.tag, q.tagsAll, q.tagsAny, q.text)
		if err != nil {
			return nil, taskPageInfo{}, mapTaskError(err)
		}
		if resp.AgentTasksPage == nil {
			return nil, taskPageInfo{}, malformedTaskPage("the page object is missing or null")
		}
		return taskPageOf(resp.AgentTasksPage.Items, taskPageInfo{Total: resp.AgentTasksPage.Total, HasMore: resp.AgentTasksPage.HasMore},
			func(t *gen.AgentTaskListFilteredAgentTasksPageAgentTaskPageItemsAgentTask) gen.AgentTaskFields {
				return t.AgentTaskFields
			})
	}
	if q.text != nil {
		resp, err := gen.AgentTaskListText(ctx, client, appRef, q.assignee, &q.limit, &q.offset, q.owner, q.parent, q.queued, q.rootsOnly, q.status, q.tag, q.text)
		if err != nil {
			return nil, taskPageInfo{}, mapTaskError(err)
		}
		if resp.AgentTasksPage == nil {
			return nil, taskPageInfo{}, malformedTaskPage("the page object is missing or null")
		}
		return taskPageOf(resp.AgentTasksPage.Items, taskPageInfo{Total: resp.AgentTasksPage.Total, HasMore: resp.AgentTasksPage.HasMore},
			func(t *gen.AgentTaskListTextAgentTasksPageAgentTaskPageItemsAgentTask) gen.AgentTaskFields {
				return t.AgentTaskFields
			})
	}
	resp, err := gen.AgentTaskList(ctx, client, appRef, q.assignee, &q.limit, &q.offset, q.owner, q.parent, q.queued, q.rootsOnly, q.status, q.tag)
	if err != nil {
		return nil, taskPageInfo{}, mapTaskError(err)
	}
	if resp.AgentTasksPage == nil {
		return nil, taskPageInfo{}, malformedTaskPage("the page object is missing or null")
	}
	return taskPageOf(resp.AgentTasksPage.Items, taskPageInfo{Total: resp.AgentTasksPage.Total, HasMore: resp.AgentTasksPage.HasMore},
		func(t *gen.AgentTaskListAgentTasksPageAgentTaskPageItemsAgentTask) gen.AgentTaskFields {
			return t.AgentTaskFields
		})
}

// taskListPageDTO is `task list` and `task mine` --json (cli#2734): the page
// object — tasks (never null, [] when the page is empty), the total they were
// counted against, and whether rows remain past this page. Breaking change
// from the bare array, per the cli#1919 events precedent; release note added.
type taskListPageDTO struct {
	Tasks   []taskDTO `json:"tasks"`
	Total   int       `json:"total"`
	HasMore bool      `json:"hasMore"`
}

// listTasks is `task list`'s request and render, shared with `task mine`
// so the shortcut's output is the list's own.
func listTasks(ctx context.Context, f *cmdutil.Factory, scope appScope, q taskListQuery) error {
	appLabel := lazyAppLabel(ctx, f, scope)
	client, err := f.GraphQLClient()
	if err != nil {
		return err
	}
	tasks, info, err := taskListPage(ctx, client, scope.Ref, q)
	if err != nil {
		return err
	}
	return output.Write(f.IOStreams, f.JSON, taskListPageDTO{Tasks: tasks, Total: info.Total, HasMore: info.HasMore}, func(w io.Writer) error {
		// Unconditionally, and before the rows (#470): an empty list
		// is the normal steady state of a quiet App, and without this
		// line "no tasks" and "another team's App" look identical.
		if _, err := fmt.Fprintf(w, "app: %s\n", appLabel()); err != nil {
			return err
		}
		withHandle := false
		withMinTier := false
		withFinishBy := false
		withGroups := false
		withFailure := false
		withProject := false
		for _, task := range tasks {
			withFinishBy = withFinishBy || task.FinishBy != nil
			withFailure = withFailure || task.MatchFailure != nil
			withGroups = withGroups || (task.Requirements != nil && len(task.Requirements.ModelGroupIn)+len(task.Requirements.ModelGroupNotIn) > 0)
			withMinTier = withMinTier || (task.Requirements != nil && task.Requirements.MinTier != nil)
			withHandle = withHandle || task.Handle != ""
			withProject = withProject || task.IsProject
		}
		headers := handleHeaders(withHandle, "ID", "STATUS", "PRIORITY", "BLOCKED", "BLOCKED BY", "BLOCKS", "TITLE", "OWNER", "ASSIGNEE")
		if withProject {
			// IS PROJECT, not the bare PROJECT: beside a HANDLE like AT3.405
			// the noun reads as "belongs to a project"; the cell answers
			// whether the task IS one itself.
			headers = append(headers, "IS PROJECT")
		}
		if withMinTier {
			headers = append(headers, "MIN TIER")
		}
		if withGroups {
			headers = append(headers, "MODEL GROUP IN", "MODEL GROUP NOT IN")
		}
		if withFinishBy {
			headers = append(headers, "FINISH BY")
		}
		if withFailure {
			headers = append(headers, "MATCH FAILURE", "FAILED AT")
		}
		t := output.NewTable(w, headers...)
		for _, task := range tasks {
			assignee := "—"
			if task.Queued {
				assignee = "(queued)"
			} else if task.Assignee != nil {
				assignee = partyCell(task.Assignee)
			}
			cells := handleCells(withHandle, task.Handle, output.SafeCell(task.ID), output.SafeCell(task.Status), strconv.Itoa(task.Priority), strconv.FormatBool(task.Blocked), dependencySummary(task.BlockedBy), dependencySummary(task.Blocks), output.SafeCell(task.Title), output.SafeCell(partyCell(task.Owner)), output.SafeCell(assignee))
			if withProject {
				marked := "—"
				if task.IsProject {
					marked = "yes"
				}
				cells = append(cells, marked)
			}
			if withMinTier {
				tier := ""
				if task.Requirements != nil && task.Requirements.MinTier != nil {
					tier = output.SafeCell(*task.Requirements.MinTier)
				}
				cells = append(cells, tier)
			}
			if withGroups {
				in, notIn := "—", "—"
				if task.Requirements != nil {
					in = safeTaskRequirementList(task.Requirements.ModelGroupIn)
					notIn = safeTaskRequirementList(task.Requirements.ModelGroupNotIn)
				}
				cells = append(cells, in, notIn)
			}
			if withFinishBy {
				finishBy := "—"
				if task.FinishBy != nil {
					finishBy = output.SafeCell(*task.FinishBy)
				}
				cells = append(cells, finishBy)
			}
			if withFailure {
				reason, at := "—", "—"
				if task.MatchFailure != nil {
					reason, at = output.SafeCell(task.MatchFailure.Reason), output.SafeCell(task.MatchFailure.FailedAt)
				}
				cells = append(cells, reason, at)
			}
			t.Row(cells...)
		}
		if err := t.Flush(); err != nil {
			return err
		}
		// The page end is the server's (cor:api:120:04), the events precedent
		// (cli#1919): a continuation is named only when hasMore — with the
		// total and the exact --offset that continues the walk. A page that
		// merely happens to be full is the last page when hasMore is false,
		// and an explicit --limit does not suppress the server's truth.
		if info.HasMore {
			// The continuation is offset + the ROWS SERVED, not offset+limit
			// (cor:api:120:04, the cli#1919 events precedent): a short page
			// with hasMore has consumed only the rows it returned, and
			// offset+limit would skip limit-len rows. Served is the page's own
			// row count, so the offset sent is the server's. On stderr with
			// the other continuation lines, so stdout stays the table alone.
			_, err := fmt.Fprintf(f.IOStreams.ErrOut, "more tasks remain of %d total: continue with --offset %d\n", info.Total, q.offset+info.Served)
			return err
		}
		return nil
	})
}

// ---- mine -----------------------------------------------------------------

// newCmdTeamTaskMine is #910 (C4 of hadron-server#2016): "give me my
// assignment". It is `task list` with the filters fixed — the bound worker
// as assignee, PENDING and STARTED — and no way to widen them, so it refuses
// rather than fall back to a person, an unfiltered list or another App.
func newCmdTeamTaskMine(f *cmdutil.Factory) *cobra.Command {
	var limit, offset int
	cmd := &cobra.Command{
		Use:   "mine",
		Short: "List the bound worker's open tasks",
		Long: `List the tasks assigned to this worktree's bound worker that are PENDING or
STARTED — ` + "`task list --assignee worker:<bound worker> --status PENDING --status STARTED`" + `
in the bound worker's App, with the same output. The filters are fixed.
--limit/--offset page (default 20, cap 200); the server's hasMore says whether rows remain past the page, and the continuation names the exact --offset.

It needs a worker session binding: without one, start a session with
` + "`hadron team session start`" + ` (see its --help for resuming a session
versus binding a worker for the first time). --app may name the bound App (by id, URN
or <root>:<slug>) but no other: "mine" never means another App, and the
binding's server must be the one this call targets.`,
		Example: "  hadron team task mine\n  hadron team task mine --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if err := checkTaskPage(limit, offset); err != nil {
				return err
			}
			b, _, err := readBinding(ctx)
			if err != nil {
				return err
			}
			if b == nil {
				return exitcode.Newf(exitcode.Usage, "`task mine` lists the bound worker's tasks, and this worktree has no worker session — start one with `hadron team session start`")
			}
			if b.SessionID == "" || b.WorkerID == "" || b.AppID == "" {
				return exitcode.Newf(exitcode.Usage, "the worker session binding does not record its session, worker and App — re-run `hadron team session start`")
			}
			if !bindingServerMatches(f, b) {
				return exitcode.Newf(exitcode.Usage, "the worker session is bound on %s, and this call targets another server (not shown) — `task mine` reads only the bound server", b.Server)
			}
			// --app may restate the bound App in any spelling: compared by
			// identity, and the query below stays on the bound id.
			if f.AppFlag != "" {
				ref, err := f.App()
				if err != nil {
					return err
				}
				same, err := bindingsAppIdentity(ctx, f, ref, b.AppID)
				if err != nil {
					return err
				}
				if !same {
					return exitcode.Newf(exitcode.Usage, "`task mine` reads the bound worker's App %s; --app (its value is not shown) is not that App (omit --app)", b.AppID)
				}
			}
			worker := b.WorkerID
			return listTasks(ctx, f, appScope{Ref: b.AppID, Source: "from the worktree binding", Ambient: true}, taskListQuery{
				assignee: &gen.AgentTaskPartyInput{Worker: &worker},
				status:   []gen.AgentTaskStatus{gen.AgentTaskStatusPending, gen.AgentTaskStatusStarted},
				limit:    limit,
				offset:   offset,
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", taskListDefaultLimit, "page size (the server caps it at 200)")
	cmd.Flags().IntVar(&offset, "offset", 0, "page offset")
	return cmd
}

// optBool turns a false flag into a nil (omitted) variable: only an explicitly
// set filter goes on the wire.
func optBool(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}

// ---- tree -----------------------------------------------------------------

func newCmdTeamTaskTree(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tree <rootTaskId>",
		Short: "Show a task's parent/child chain",
		Long: `Show a task and every task below it — its children, their children and so
on — as an indented tree. The root is an id or a handle (--app qualifies a bare
handle); a hidden or missing root exits 4.

Each line is:  • <handle> <id> [<status>] <owner> → <assignee>  and, when they apply,
"waiting-on-children" (the task is held until its child tasks end) and
"⏰ N open alarm(s)". An assignee of — means none yet. Sample:
  • AT1 01a2…c3 [STARTED] Eden → Iris  waiting-on-children  ⏰ 1 open alarm
    • AT1.1 01a2…d4 [FINISHED] Iris → Uma

The server returns at most 1000 rows and gives no sign when a larger tree is
cut: if the tree looks short, read the next level with ` + "`team task list --parent <task>`" + `
(one level of children per call) instead.

An alarm is the platform's stall warning (` + "`team stall-schedule get`" + ` shows the
windows). The count is the alarms still in effect, the same rows
` + "`team events --alarms-in-effect`" + ` returns: a stall warning that escalated and
ended is not counted even if nobody acknowledged it, and the server can take
up to one evaluator pass (its periodic check) to record the end, so a
just-ended alarm can still show. To read an alarm in full use ` + "`team events --alarms`" + `; to
acknowledge one, ` + "`team alarm ack`" + `. The counts come from the server and are
joined onto the tree here. If that lookup stops early, the counts are lower
bounds: text prints one INCOMPLETE line and "≥N", and --json marks each task
openAlarmsIncomplete:true (a missing openAlarms then means unknown, not none).

Text cells neutralise terminal controls and are bounded; --json carries
complete, original values.`,
		Example: "  hadron team task tree AT1",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			rootId, err := taskRefArg(f, args)
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			resp, err := gen.AgentTaskTree(ctx, client, rootId)
			if err != nil {
				return mapTaskError(err)
			}
			if len(resp.AgentTaskTree) == 0 {
				return exitcode.Newf(exitcode.NotFound, "task not found (the ref given is not shown)")
			}
			appID := ""
			for _, t := range resp.AgentTaskTree {
				if t != nil {
					appID = t.AppId
					break
				}
			}
			alarmsByTask, alarmStop, err := openAlarmsByTask(ctx, client, f.IOStreams.ErrOut, appID)
			if err != nil {
				return err
			}
			tasks := []taskDTO{}
			for _, t := range resp.AgentTaskTree {
				if t == nil {
					continue
				}
				dto, err := taskDTOFrom(t.AgentTaskFields)
				if err != nil {
					return err
				}
				if n, ok := alarmsByTask[dto.ID]; ok {
					open := n
					dto.OpenAlarms = &open
				}
				if alarmStop != nil {
					incomplete := true
					dto.OpenAlarmsIncomplete = &incomplete
				}
				tasks = append(tasks, dto)
			}
			// The server returns the whole chain root-first but flat; the
			// parent/child shape is this render's. An orphan (its parent row
			// outside the chain) renders at the top level rather than
			// silently dropping a task the read did return. A CYCLE (A under
			// B under A — corrupt parent links, nothing the healthy server
			// mints, but nothing this render may ASSUME either) leaves roots
			// empty; the fallback then renders every row flat, and the
			// visited set stops the walk from chasing the loop forever
			// (cycle 2, Xylon P2-3: the empty-roots case used to render
			// NOTHING at exit 0 — the #470-class sin in this very render).
			children := map[string][]*taskDTO{}
			roots := []*taskDTO{}
			// cli#1320: the reserved AT0 "No project" row is not drawn as a
			// parent node. A task whose parent is AT0 renders as a root (its
			// own handle AT0.<n> already says "no project"), unless AT0 is the
			// root asked for by name (id, handle or qualified handle): then the
			// row is the requested subject, not an implied parent. An AT0 row
			// that no returned row names as its parent is not an implied
			// parent at all, so it renders as a root (#2345 BLIND P2).
			reservedID, reservedAsked := "", false
			for i := range tasks {
				if tasks[i].Handle == "AT0" {
					reservedID = tasks[i].ID
					reservedAsked = refNamesTask(rootId, tasks[i].ID, tasks[i].Handle)
				}
			}
			reservedIsParent := false
			for i := range tasks {
				if reservedID != "" && tasks[i].ParentTaskID != nil && *tasks[i].ParentTaskID == reservedID {
					reservedIsParent = true
					break
				}
			}
			hideReserved := reservedID != "" && reservedIsParent && !reservedAsked
			for i := range tasks {
				if hideReserved && tasks[i].ID == reservedID {
					continue // the implied reserved parent is not drawn
				}
				if tasks[i].ParentTaskID == nil {
					roots = append(roots, &tasks[i])
					continue
				}
				if parent, ok := findByID(tasks, *tasks[i].ParentTaskID); ok && (!hideReserved || parent.ID != reservedID) {
					children[parent.ID] = append(children[parent.ID], &tasks[i])
				} else {
					roots = append(roots, &tasks[i])
				}
			}
			if len(roots) == 0 && len(tasks) > 0 {
				for i := range tasks {
					roots = append(roots, &tasks[i])
				}
			}
			return output.Write(f.IOStreams, f.JSON, tasks, func(w io.Writer) error {
				if alarmStop != nil && len(tasks) > 0 {
					if _, err := fmt.Fprintln(w, alarmStop.explain()); err != nil {
						return err
					}
				}
				visited := map[string]bool{}
				var draw func(*taskDTO, int) error
				draw = func(task *taskDTO, depth int) error {
					if visited[task.ID] {
						return nil
					}
					visited[task.ID] = true
					if err := renderTreeNode(w, task, depth); err != nil {
						return err
					}
					for _, child := range children[task.ID] {
						if err := draw(child, depth+1); err != nil {
							return err
						}
					}
					return nil
				}
				for _, root := range roots {
					if err := draw(root, 0); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	return cmd
}

// alarmWalkStop says why an open-alarm walk ended before the server's page end
// (cli#1919, cor:api:120:04). nil means the walk ended on hasMore:false, so
// the counts are complete. Reason is "page-limit" or "cursor-stalled".
// LastEventID is always an EVENT id — the last one the walk read, empty when
// it read none — never a page cursor. ResumeCursor is set ONLY on a page-limit
// stop, where the cursor is one the walk has not paged from and a
// continuation really can pick up; a cursor-stalled stop carries none,
// because its cursor is one the walk just proved only re-reads pages
// (cli#2349: the page-limit stop also used to store its cursor in LastEventID,
// so the marker claimed an id it did not have).
type alarmWalkStop struct {
	Reason       string
	LastEventID  string
	ResumeCursor string
	Pages        int
}

const (
	alarmStopPageLimit     = "page-limit"
	alarmStopCursorStalled = "cursor-stalled"
)

// stopPoint is where the walk stopped, as every INCOMPLETE line prints it:
// the last event read (or that none was), plus the resume cursor when the
// stop has one. All of it is server text, so it all goes through SafeCell.
func (s *alarmWalkStop) stopPoint() string {
	at := "at " + output.SafeCell(s.LastEventID)
	if s.LastEventID == "" {
		at = "before reading any event"
	}
	if s.ResumeCursor == "" {
		return at
	}
	return at + " (resume cursor " + output.SafeCell(s.ResumeCursor) + ")"
}

// explain is the one stdout line both commands print when the counts are
// lower bounds.
func (s *alarmWalkStop) explain() string {
	return fmt.Sprintf("alarms: open-alarm counts are INCOMPLETE (paging stopped: %s %s after %d pages) — counts are lower bounds; a task with no count may still have open alarms",
		s.Reason, s.stopPoint(), s.Pages)
}

// openAlarmsByTask counts the App's alarms IN EFFECT, keyed by task — `task
// tree`'s alarm join, shared with `task list --team` (cli#2053 F4). "In
// effect" is the server's answer (the alarmsInEffect filter, the same one
// `team events --alarms-in-effect` passes through; cor:agt:050:20, V77): every
// row the server returns is counted and nothing is re-derived here, not even
// from acknowledgedAt, so the count and the events filter cannot disagree on
// one alarm. It walks
// OLDEST-FIRST to the server's page end (hasMore:false): an open alarm can be
// arbitrarily old, so a newest-end window can never prove "no open alarms",
// and a full last page is the last page, never "more". A walk that cannot
// finish — the page bound, or hasMore with a null or repeated cursor — returns
// an alarmWalkStop so every reader can mark its counts incomplete, and writes
// the stderr note as well; a read error stays fatal. An empty appID reads
// nothing.
func openAlarmsByTask(ctx context.Context, client graphql.Client, errOut io.Writer, appID string) (map[string]int, *alarmWalkStop, error) {
	alarmsByTask := map[string]int{}
	if appID == "" {
		return alarmsByTask, nil, nil
	}
	var after *string
	alarmPageSize := teamEventPageCap
	// Each event id counts once across the walk: a server repeating a page
	// must not inflate a lower bound (BLIND F1).
	seen := map[string]bool{}
	// Cursors already paged from: a revisit is a stall, not progress. The
	// server's cursor is an event id (`team events --after` takes one), so a
	// revisit is the same position again, not a new one.
	cursors := map[string]bool{}
	// last is the last event id read anywhere in the walk, not just this page,
	// so an empty final page cannot erase what earlier pages read.
	last := ""
	stop := func(reason, lastEventID, resumeCursor string, pages int) (map[string]int, *alarmWalkStop, error) {
		s := &alarmWalkStop{Reason: reason, LastEventID: lastEventID, ResumeCursor: resumeCursor, Pages: pages}
		fmt.Fprintf(errOut,
			"note: alarm paging stopped (%s) %s without exhausting the stream; open-alarm counts are incomplete\n", reason, s.stopPoint())
		return alarmsByTask, s, nil
	}
	for pages := 1; ; pages++ {
		resp, err := gen.AgentTeamEventsPage(ctx, client, appID, after, nil, nil, nil, nil, boolPtr(true), &alarmPageSize, nil, nil, nil)
		if err != nil {
			return nil, nil, mapTaskError(err)
		}
		page := resp.AgentTeamEventsPage
		if page == nil {
			return nil, nil, exitcode.Newf(exitcode.Error, "the server returned no alarm page; the list cannot be trusted")
		}
		for _, e := range page.Events {
			if e == nil {
				continue
			}
			last = e.Id
			if seen[e.Id] {
				continue
			}
			seen[e.Id] = true
			// Severity says the row is an alarm at all (a type check, not an
			// in-effect rule); acknowledgedAt is deliberately not read.
			if e.Severity != nil && e.TaskId != nil {
				alarmsByTask[*e.TaskId]++
			}
		}
		if !page.HasMore {
			return alarmsByTask, nil, nil
		}
		next := ""
		if page.NextCursor != nil {
			next = *page.NextCursor
		}
		if next == "" {
			return stop(alarmStopCursorStalled, last, "", pages)
		}
		// A cursor the walk has already paged from — the immediate repeat, or
		// a longer A→B→A cycle — can only re-read pages it has read (cli#2349:
		// the old check caught only the immediate repeat and paged a cycle to
		// the page bound). Its cursor is NOT offered as a resume point: the
		// walk just proved it does not progress (cli#2349 BLIND P2).
		if cursors[next] {
			return stop(alarmStopCursorStalled, last, "", pages)
		}
		if pages >= alarmPageLimit {
			return stop(alarmStopPageLimit, last, next, pages)
		}
		cursors[next] = true
		after = &next
	}
}

// alarmCount renders an open-alarm count: a lower bound (≥N) when the walk
// that produced it stopped early.
func alarmCount(n int, incomplete bool) string {
	if incomplete {
		return "≥" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

func findByID(tasks []taskDTO, id string) (*taskDTO, bool) {
	for i := range tasks {
		if tasks[i].ID == id {
			return &tasks[i], true
		}
	}
	return nil, false
}

func renderTreeNode(w io.Writer, task *taskDTO, depth int) error {
	indent := strings.Repeat("  ", depth)
	alarm := ""
	if task.OpenAlarms != nil && *task.OpenAlarms > 0 {
		alarm = fmt.Sprintf("  ⏰ %s open alarm%s", alarmCount(*task.OpenAlarms, task.OpenAlarmsIncomplete != nil && *task.OpenAlarmsIncomplete), plural(*task.OpenAlarms))
	}
	assignee := "—"
	if task.Assignee != nil {
		assignee = partyCell(task.Assignee)
	}
	flags := ""
	if task.WaitingOnChildren {
		flags += "  waiting-on-children"
	}
	if _, err := fmt.Fprintf(w, "%s• %s [%s] %s → %s%s%s\n", indent, taskRef(task.Handle, output.SafeCell(task.ID)), output.SafeCell(task.Status), partyCell(task.Owner), assignee, flags, alarm); err != nil {
		return err
	}
	return nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// Sanitize each server value before adding trusted separators.
func safeTaskValues(values []string, separator string) string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = output.SafeCell(v)
	}
	return strings.Join(out, separator)
}
func safeTaskRequirementList(values []string) string {
	if len(values) == 0 {
		return "—"
	}
	return safeTaskValues(values, ",")
}

// settingCell renders one run setting: its value, or - when the task names none.
func settingCell(v *string) string {
	if v == nil {
		return "-"
	}
	return output.SafeCell(*v)
}

// renderEndConditions is the `task get` line: the names, "none" for an empty
// list, and the older-server wording where the field is unknown (cli#3612).
func renderEndConditions(list *[]string) string {
	switch {
	case list == nil:
		return "unknown (older server)"
	case len(*list) == 0:
		return "none"
	}
	names := make([]string, len(*list))
	for i, c := range *list {
		names[i] = output.SafeCell(c) // the names are the server's words: no terminal controls reach the screen
	}
	return strings.Join(names, ", ")
}

// convertTaskGet copies an older document's task into the current response
// shape through JSON, the fields the older document lacks staying zero. A nil
// task stays nil (not found).
func convertTaskGet(task any) (*gen.AgentTaskGetResponse, error) {
	resp := &gen.AgentTaskGetResponse{}
	b, err := json.Marshal(task)
	if err != nil {
		return nil, err
	}
	if string(b) == "null" {
		return resp, nil
	}
	resp.AgentTask = &gen.AgentTaskGetAgentTask{}
	if err := json.Unmarshal(b, resp.AgentTask); err != nil {
		return nil, err
	}
	return resp, nil
}
