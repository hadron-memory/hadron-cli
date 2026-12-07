package team

// `team task list --team [--tree] [--stale-over <d>]` — #1044 slice 1: a
// coordinator's work in flight. The team is the coordinator plus every worker
// whose roster reportsTo chain reaches them, within the one App read. The
// rows are that App's tasks a team member owns, is assigned or created, plus every
// descendant of those (a child's owner is its parent's assignee, so a seat
// task's own children can sit wholly outside the team). One read gate: the
// existing agentTasks read, paged to the end, joined to the roster
// client-side. The creator counts (slice 2); cross-App rows are not read
// (hadron-server#2370).

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// teamFlagBound is --team's value when it is given bare: the bound worker.
const teamFlagBound = "@bound"

// teamTaskPageLimit bounds the whole-App read: 500 pages at the 200 cap is a
// hundred thousand tasks, past which the view refuses rather than spin.
const teamTaskPageLimit = 500

// teamListFlagConflicts are the plain list's server filters and paging. The
// team view reads the whole App and selects by the roster join, so each of
// these would either narrow the read below the recursion or page a view that
// is not a page; refused rather than half-honoured.
var teamListFlagConflicts = []string{"assignee", "owner", "creator", "parent", "tag", "queued", "roots-only", "limit", "offset",
	"tag-any", "tag-all", "source", "external-id", "ref", "ref-kind", "overdue", "match-failed", "unresolved",
	"created-after", "created-before", "started-after", "started-before", "finished-after", "finished-before"}

// teamTaskDTO is one row of the team view: the plain task plus how it joined.
// OwnerTeam / AssigneeTeam: "team" (a worker in the requested team), "outside"
// (a worker on this App's roster outside it), "unknown" (a worker the roster
// does not list — retired), "user" (a person), null for no party. Match:
// "party" (a team member owns, is assigned or created it) or "descendant" (under such
// a task). AgeSeconds counts from AgeFrom: updatedAt, else startedAt, else
// createdAt.
type teamTaskDTO struct {
	taskDTO
	OwnerTeam    *string `json:"ownerTeam"`
	AssigneeTeam *string `json:"assigneeTeam"`
	Match        string  `json:"match"`
	AgeSeconds   int64   `json:"ageSeconds"`
	AgeFrom      string  `json:"ageFrom"`
}

type teamTaskListDTO struct {
	AppID             string         `json:"appId"`
	Coordinator       taskPartyDTO   `json:"coordinator"`
	CoordinatorSource string         `json:"coordinatorSource"`
	Members           []taskPartyDTO `json:"members"`
	StaleOverSeconds  *int64         `json:"staleOverSeconds"`
	Tasks             []teamTaskDTO  `json:"tasks"`
	// AlarmCounts is present only when the open-alarm walk stopped early
	// (cli#1919); each task then also carries openAlarmsIncomplete.
	AlarmCounts *alarmCountsDTO `json:"alarmCounts,omitempty"`
}

type alarmCountsDTO struct {
	Complete    bool   `json:"complete"`
	Reason      string `json:"reason"`
	LastEventID string `json:"lastEventId"`
	// ResumeCursor is a page-limit stop's continuation cursor — one the walk
	// has not paged from; a cursor-stalled stop carries none, its cursor being
	// known only to re-read pages. lastEventId is always an event id, empty
	// when the walk read none, never a cursor (cli#2349).
	ResumeCursor string `json:"resumeCursor,omitempty"`
	Pages        int    `json:"pages"`
}

type teamTaskQuery struct {
	team      string
	text      *string
	status    map[string]bool
	staleOver time.Duration
	tree      bool
}

// checkTeamListFlags validates the team view's flags before any read.
func checkTeamListFlags(cmd *cobra.Command, args []string, team, staleOver string) (time.Duration, error) {
	if !cmd.Flags().Changed("team") {
		for _, name := range []string{"tree", "stale-over"} {
			if cmd.Flags().Changed(name) {
				return 0, exitcode.Newf(exitcode.Usage, "--%s works on the team view: add --team (the bound worker's team) or --team=worker:<ref>", name)
			}
		}
		return 0, nil
	}
	if len(args) > 0 {
		return 0, exitcode.Newf(exitcode.Usage, "unexpected argument (the argument given is not shown): --team takes its worker attached, as --team=worker:<ref>")
	}
	for _, name := range teamListFlagConflicts {
		if cmd.Flags().Changed(name) {
			return 0, exitcode.Newf(exitcode.Usage, "--%s does not combine with --team: the team view reads the whole App and selects by the roster (combine --status, --text, --tree, --stale-over)", name)
		}
	}
	if team != teamFlagBound {
		p, err := parseTaskPartyFlag("--team", team)
		if err != nil {
			return 0, err
		}
		if p.Worker == nil {
			return 0, exitcode.Newf(exitcode.Usage, "--team names a worker (worker:<id, URN or name>); the value given is not shown")
		}
	}
	if !cmd.Flags().Changed("stale-over") {
		return 0, nil
	}
	d, err := time.ParseDuration(staleOver)
	if err != nil || d <= 0 {
		return 0, exitcode.Newf(exitcode.Usage, "--stale-over takes a positive duration such as 30m or 1h")
	}
	return d, nil
}

// rosterWorker is the roster's view of one worker, for the team join.
type rosterWorker struct {
	party     taskPartyDTO
	reportsTo string
}

// resolveTeam finds the coordinator on the roster and walks reportsTo down
// from them. Members come back coordinator first, then breadth-first in
// roster order; a reportsTo cycle cannot loop the walk.
func resolveTeam(workers []rosterWorker, coordinatorRef string) (taskPartyDTO, []taskPartyDTO, bool) {
	var coordinator *rosterWorker
	for i := range workers {
		w := &workers[i]
		if w.party.ID == coordinatorRef ||
			(w.party.Urn != nil && *w.party.Urn == coordinatorRef) ||
			(w.party.Name != nil && strings.EqualFold(*w.party.Name, coordinatorRef)) {
			coordinator = w
			break
		}
	}
	if coordinator == nil {
		return taskPartyDTO{}, nil, false
	}
	members := []taskPartyDTO{coordinator.party}
	seen := map[string]bool{coordinator.party.ID: true}
	for queue := []string{coordinator.party.ID}; len(queue) > 0; queue = queue[1:] {
		for _, w := range workers {
			if w.reportsTo == queue[0] && !seen[w.party.ID] {
				seen[w.party.ID] = true
				members = append(members, w.party)
				queue = append(queue, w.party.ID)
			}
		}
	}
	return coordinator.party, members, true
}

// readAllTasks pages the App's task read to the end: it stops on the server's
// hasMore, never a full-page guess (cli#2734). The walk advances by the rows
// served (cor:api:120:04), not by the page size, so a short page with hasMore
// skips nothing; a page that adds no new task is a server ignoring the offset:
// refused, never silently repeated.
//
// status, when set, is the server's status filter (cli#3664).
func readAllTasks(ctx context.Context, f *cmdutil.Factory, appRef string, text *string, status []gen.AgentTaskStatus) ([]taskDTO, error) {
	client, err := f.GraphQLClient()
	if err != nil {
		return nil, err
	}
	tasks := []taskDTO{}
	seen := map[string]bool{}
	limit := teamEventPageCap
	offset := 0
	for page := 0; ; page++ {
		if page >= teamTaskPageLimit {
			return nil, exitcode.Newf(exitcode.Error, "the App's task read did not end after %d pages of %d; nothing shown", page, limit)
		}
		rows, info, err := taskListPage(ctx, client, appRef, taskListQuery{limit: limit, offset: offset, text: text, status: status})
		if err != nil {
			return nil, err
		}
		added := 0
		for _, t := range rows {
			if seen[t.ID] {
				continue
			}
			seen[t.ID] = true
			added++
			tasks = append(tasks, t)
		}
		if !info.HasMore {
			return tasks, nil
		}
		if added == 0 {
			// "every row it served", not "a full page": the page can be short
			// (BLIND round 2, cli#2734) — all it takes is every row, however
			// many, being one already seen.
			return nil, exitcode.Newf(exitcode.Error, "the App's task read did not advance at offset %d (every row it served was already read); nothing shown", offset)
		}
		offset += info.Served
	}
}

// ancestorBatchSize is N: the most unseen parents one request reads, as
// aliased agentTask(ref:) fields (cli#3730). Each field expands the whole
// AgentTaskFields selection (~100 selections), and the server refuses a
// request over GRAPHQL_MAX_SELECTIONS (default 1000): a live server accepted 9
// aliases and refused 10 ("recursively requests too many selections", QA on
// #3731). 8 leaves one alias of headroom for a field added to the fragment;
// raise it only with that limit measured again.
const ancestorBatchSize = 8

// readAncestors completes tasks with every ancestor it does not already hold,
// walking up level by level until each chain reaches a task already read or a
// root (cli#3664). Each level's distinct unseen parents are read in batches of
// at most ancestorBatchSize aliased agentTask(ref:) fields (cli#3730), so a
// view with ~300 distinct parents costs ceil(300/N) = 38 requests per level, not
// 300. The team join needs the parents of the rows it shows, not the App's
// history. An ancestor the server will not serve is refused (the whole batch
// with it): dropping it would silently lose the "descendant of a team task"
// rows below it.
func readAncestors(ctx context.Context, client graphql.Client, appID string, tasks []taskDTO) ([]taskDTO, error) {
	seen := map[string]bool{}
	for _, t := range tasks {
		seen[t.ID] = true
	}
	frontier := tasks
	for len(frontier) > 0 {
		type want struct{ ref, child string }
		var wants []want
		asked := map[string]bool{}
		for _, t := range frontier {
			if t.ParentTaskID == nil || seen[*t.ParentTaskID] || asked[*t.ParentTaskID] {
				continue
			}
			asked[*t.ParentTaskID] = true
			wants = append(wants, want{ref: *t.ParentTaskID, child: t.ID})
		}
		var next []taskDTO
		for start := 0; start < len(wants); start += ancestorBatchSize {
			end := min(start+ancestorBatchSize, len(wants))
			batch := wants[start:end]
			refs := make([]string, len(batch))
			for i, w := range batch {
				refs[i] = w.ref
			}
			answers, err := readTasksByRef(ctx, client, refs)
			if err != nil {
				return nil, mapTaskError(err)
			}
			for i, w := range batch {
				fields := answers[i]
				if fields == nil {
					return nil, exitcode.Newf(exitcode.Error, "the ancestor %s of task %s could not be read; nothing shown (the team view cannot say whether the task descends from a team task)", w.ref, w.child)
				}
				parent, err := taskDTOFrom(*fields)
				if err != nil {
					return nil, err
				}
				// The answer must be the task asked for, in the App being listed: an
				// unrelated row would cut the real chain or add a foreign team match.
				if parent.ID != w.ref || parent.AppID != appID {
					return nil, exitcode.Newf(exitcode.Error, "the ancestor %s of task %s was answered with a different task or App; nothing shown", w.ref, w.child)
				}
				seen[parent.ID] = true
				next = append(next, parent)
			}
		}
		tasks = append(tasks, next...)
		frontier = next
	}
	return tasks, nil
}

// readTasksByRef reads the tasks at refs in ONE request: aliased
// agentTask(ref:) fields over the generated AgentTaskFields selection, which
// genqlient cannot express (a variable-length alias list). The answers are in
// refs order, nil where the server answered null.
func readTasksByRef(ctx context.Context, client graphql.Client, refs []string) ([]*gen.AgentTaskFields, error) {
	vars := map[string]any{}
	var decl, body strings.Builder
	for i, ref := range refs {
		if i > 0 {
			decl.WriteString(", ")
		}
		fmt.Fprintf(&decl, "$r%d: ID!", i)
		fmt.Fprintf(&body, "  t%d: agentTask(ref: $r%d) { ...AgentTaskFields }\n", i, i)
		vars[fmt.Sprintf("r%d", i)] = ref
	}
	// The fragment definitions are the generated operation's own, so they
	// cannot drift from AgentTaskFields.
	frags := gen.AgentTaskByRef_Operation[strings.Index(gen.AgentTaskByRef_Operation, "fragment "):]
	req := &graphql.Request{
		OpName:    "AgentTaskByRefBatch",
		Query:     fmt.Sprintf("query AgentTaskByRefBatch(%s) {\n%s}\n%s", decl.String(), body.String(), frags),
		Variables: vars,
	}
	data := map[string]*gen.AgentTaskByRefAgentTask{}
	if err := client.MakeRequest(ctx, req, &graphql.Response{Data: &data}); err != nil {
		return nil, err
	}
	out := make([]*gen.AgentTaskFields, len(refs))
	for i := range refs {
		if a := data[fmt.Sprintf("t%d", i)]; a != nil {
			out[i] = &a.AgentTaskFields
		}
	}
	return out, nil
}

// statusFilter is the --status selection as the server's filter, in the
// fixed status order.
func statusFilter(sel map[string]bool) []gen.AgentTaskStatus {
	out := []gen.AgentTaskStatus{}
	for _, s := range []string{"PENDING", "BACKLOG", "STARTED", "FINISHED", "CANCELLED"} {
		if sel[s] {
			out = append(out, gen.AgentTaskStatus(s))
		}
	}
	return out
}

// teamReadStatuses is the status filter the team view can push to the server:
// the statuses it shows, narrowed to the open ones under --stale-over (which
// shows open tasks only). narrowed says whether the view selects statuses at
// all: with it false the view shows every status and the whole App must be
// read; with it true and no statuses (--status FINISHED --stale-over: nothing
// can match) there is nothing to read, which is not the same as no filter.
func teamReadStatuses(q teamTaskQuery) (statuses []gen.AgentTaskStatus, narrowed bool) {
	open := map[string]bool{"PENDING": true, "STARTED": true}
	picked := []string{}
	for _, s := range []string{"PENDING", "BACKLOG", "STARTED", "FINISHED", "CANCELLED"} {
		switch {
		case len(q.status) > 0 && !q.status[s]:
		case q.staleOver > 0 && !open[s]:
		case len(q.status) == 0 && q.staleOver <= 0:
		default:
			picked = append(picked, s)
		}
	}
	out := make([]gen.AgentTaskStatus, 0, len(picked))
	for _, s := range picked {
		out = append(out, gen.AgentTaskStatus(s))
	}
	return out, len(q.status) > 0 || q.staleOver > 0
}

// taskAge is the task record's idle time: from updatedAt, else startedAt,
// else createdAt.
func taskAge(t taskDTO, now time.Time) (time.Duration, string, error) {
	at, from := t.CreatedAt, "createdAt"
	if t.UpdatedAt != nil {
		at, from = *t.UpdatedAt, "updatedAt"
	} else if t.StartedAt != nil {
		at, from = *t.StartedAt, "startedAt"
	}
	parsed, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return 0, "", exitcode.Newf(exitcode.Error, "task %s has an unreadable %s %q", t.ID, from, at)
	}
	return now.Sub(parsed), from, nil
}

func listTeamTasks(ctx context.Context, f *cmdutil.Factory, scope appScope, b *binding, q teamTaskQuery) error {
	// checkTeamListFlags has already refused anything but worker:<ref>.
	_, coordinatorRef, _ := strings.Cut(q.team, ":")
	source := "from --team"
	if q.team == teamFlagBound {
		if b == nil || b.WorkerID == "" {
			return exitcode.Newf(exitcode.Usage, "a bare --team means the bound worker's team, and this worktree has no worker session — name one with --team=worker:<ref>")
		}
		coordinatorRef, source = b.WorkerID, "the bound worker"
	}
	appLabel := lazyAppLabel(ctx, f, scope)
	client, err := f.GraphQLClient()
	if err != nil {
		return err
	}
	roster, err := gen.TeamReportingLines(ctx, client, scope.Ref)
	if err != nil {
		return mapTaskError(err)
	}
	workers := []rosterWorker{}
	for _, w := range roster.TeamRoster.Workers {
		if w == nil || w.Worker == nil {
			continue
		}
		rw := rosterWorker{party: *partyDTO(w.Worker)}
		if w.ReportsTo != nil {
			rw.reportsTo = w.ReportsTo.Id
		}
		workers = append(workers, rw)
	}
	coordinator, members, ok := resolveTeam(workers, coordinatorRef)
	if !ok {
		return exitcode.Newf(exitcode.NotFound, "the worker (the ref given is not shown) is not on the roster of the App (the roster lists active workers; a retired worker leads no team here)")
	}
	// Keep the ancestry read unfiltered. Ask the server for matching IDs in a
	// separate paged read before scanning ancestry, so invalid text fails fast.
	// Intersect only after the full descendant join.
	// With a status selection the server filters the read (cli#3664) and only
	// the ancestors of the rows read are fetched afterwards; with none, every
	// task is a row and the whole App is read as before.
	readStatus, narrowed := teamReadStatuses(q)
	emptySelection := narrowed && len(readStatus) == 0
	var textMatches map[string]bool
	if q.text != nil {
		var filtered []taskDTO
		var err error
		if emptySelection {
			// No task can match, so no history is paged; one row's worth of the
			// text read, status-filtered like every read here, still lets the
			// server validate the text.
			_, _, err = taskListPage(ctx, client, scope.Ref, taskListQuery{limit: 1, text: q.text, status: statusFilter(q.status)})
		} else {
			filtered, err = readAllTasks(ctx, f, scope.Ref, q.text, readStatus)
		}
		if err != nil {
			return err
		}
		textMatches = map[string]bool{}
		for _, task := range filtered {
			textMatches[task.ID] = true
		}
	}
	all := []taskDTO{}
	if !emptySelection {
		all, err = readAllTasks(ctx, f, scope.Ref, nil, readStatus)
		if err != nil {
			return err
		}
	}
	if len(readStatus) > 0 {
		if all, err = readAncestors(ctx, client, roster.TeamRoster.AppId, all); err != nil {
			return err
		}
	}
	alarms, alarmStop, err := openAlarmsByTask(ctx, client, f.IOStreams.ErrOut, roster.TeamRoster.AppId)
	if err != nil {
		return err
	}

	inTeam := map[string]bool{}
	for _, m := range members {
		inTeam[m.ID] = true
	}
	onRoster := map[string]bool{}
	for _, w := range workers {
		onRoster[w.party.ID] = true
	}
	label := func(p *taskPartyDTO) *string {
		if p == nil {
			return nil
		}
		l := "user"
		if p.Kind == string(gen.AgentTaskPartyKindWorker) {
			switch {
			case inTeam[p.ID]:
				l = "team"
			case onRoster[p.ID]:
				l = "outside"
			default:
				l = "unknown"
			}
		}
		return &l
	}

	match := selectTeamTasks(all, inTeam)

	now := time.Now()
	dto := teamTaskListDTO{
		AppID:             roster.TeamRoster.AppId,
		Coordinator:       coordinator,
		CoordinatorSource: source,
		Members:           members,
		Tasks:             []teamTaskDTO{},
	}
	if q.staleOver > 0 {
		s := int64(q.staleOver / time.Second)
		dto.StaleOverSeconds = &s
	}
	if alarmStop != nil {
		dto.AlarmCounts = &alarmCountsDTO{Complete: false, Reason: alarmStop.Reason, LastEventID: alarmStop.LastEventID, ResumeCursor: alarmStop.ResumeCursor, Pages: alarmStop.Pages}
	}
	for _, t := range all {
		how, ok := match[t.ID]
		if !ok || (textMatches != nil && !textMatches[t.ID]) {
			continue
		}
		if len(q.status) > 0 && !q.status[t.Status] {
			continue
		}
		age, from, err := taskAge(t, now)
		if err != nil {
			return err
		}
		open := t.Status == "STARTED" || t.Status == "PENDING"
		if q.staleOver > 0 && (!open || age <= q.staleOver) {
			continue
		}
		if n, ok := alarms[t.ID]; ok {
			open := n
			t.OpenAlarms = &open
		}
		if alarmStop != nil {
			incomplete := true
			t.OpenAlarmsIncomplete = &incomplete
		}
		dto.Tasks = append(dto.Tasks, teamTaskDTO{
			taskDTO:      t,
			OwnerTeam:    label(t.Owner),
			AssigneeTeam: label(t.Assignee),
			Match:        how,
			AgeSeconds:   int64(age / time.Second),
			AgeFrom:      from,
		})
	}
	if q.staleOver > 0 {
		_, _ = fmt.Fprintln(f.IOStreams.ErrOut, "note: age is the time since the task record changed (updatedAt, else startedAt, else createdAt); records lag real progress such as PR pushes and receipts")
	}

	return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
		// Both scope lines unconditionally and first (#470): the App and the
		// team are each resolved from a fallback, and an empty view must still
		// say what it read.
		if _, err := fmt.Fprintf(w, "app: %s\n", appLabel()); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "team: %s (%s) — %d worker%s\n", partyCell(&dto.Coordinator), source, len(members), plural(len(members))); err != nil {
			return err
		}
		if len(dto.Tasks) == 0 {
			_, err := fmt.Fprintln(w, "no tasks")
			return err
		}
		if alarmStop != nil {
			if _, err := fmt.Fprintln(w, alarmStop.explain()); err != nil {
				return err
			}
		}
		if q.tree {
			return renderTeamTree(w, dto.Tasks)
		}
		withHandle := false
		for _, task := range dto.Tasks {
			withHandle = withHandle || task.Handle != ""
		}
		t := output.NewTable(w, handleHeaders(withHandle, "ID", "STATUS", "PRIORITY", "BLOCKED", "IDLE", "TITLE", "OWNER", "ASSIGNEE", "ALARMS")...)
		for _, task := range dto.Tasks {
			t.Row(handleCells(withHandle, task.Handle, output.SafeCell(task.ID), output.SafeCell(task.Status), strconv.Itoa(task.Priority), strconv.FormatBool(task.Blocked), output.SafeCell(idleCell(task.AgeSeconds)), output.SafeCell(task.Title),
				output.SafeCell(teamPartyCell(task.Owner, task.OwnerTeam)), output.SafeCell(teamAssigneeCell(task)), output.SafeCell(alarmCell(task.OpenAlarms, task.OpenAlarmsIncomplete != nil && *task.OpenAlarmsIncomplete)))...)
		}
		return t.Flush()
	})
}

// teamPartyCell is partyCell plus the join's verdict when it is not "team".
func teamPartyCell(p *taskPartyDTO, team *string) string {
	cell := partyCell(p)
	if team != nil && (*team == "outside" || *team == "unknown") {
		cell += " (" + map[string]string{"outside": "outside", "unknown": "not on roster"}[*team] + ")"
	}
	return cell
}

func teamAssigneeCell(task teamTaskDTO) string {
	if task.Queued {
		return "(queued)"
	}
	return teamPartyCell(task.Assignee, task.AssigneeTeam)
}

// alarmCell: a count, a lower bound (≥N) when the walk stopped early, and for
// a task with no count "—" (none) on a complete walk but "?" (unknown) on an
// incomplete one — the dash must never say "none" about a partial read.
func alarmCell(n *int, incomplete bool) string {
	if n == nil || *n == 0 {
		if incomplete {
			return "?"
		}
		return "—"
	}
	return alarmCount(*n, incomplete)
}

// idleCell renders an age in whole minutes, hours and days.
func idleCell(seconds int64) string {
	d := time.Duration(seconds) * time.Second
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// renderTeamTree draws the selected rows as parent/child trees, in the
// server's order. A row whose parent was not selected (filtered by status or
// staleness, or outside the view) is a root; a cycle in corrupt parent links
// cannot hide a row, because anything the walk did not reach renders at the
// top afterwards.
func renderTeamTree(w io.Writer, tasks []teamTaskDTO) error {
	byID := map[string]int{}
	for i, t := range tasks {
		byID[t.ID] = i
	}
	// cli#1320: nothing nests under the reserved AT0 "No project" row; a
	// task parented on it is a root, its own handle AT0.<n> already saying
	// "no project". The row was selected on its own merits here, so it still
	// renders as a plain root; only the parent display goes.
	// EVERY reserved row counts, not just the first: the team listing reads one
	// App today (hadron-server#2370, the help says so), and the law gives each
	// App its own AT0 (cor:agt:050:01), so the render must not depend on that.
	reserved := map[string]bool{}
	for _, t := range tasks {
		if t.Handle == "AT0" {
			reserved[t.ID] = true
		}
	}
	children := map[string][]int{}
	roots := []int{}
	for i, t := range tasks {
		if t.ParentTaskID != nil {
			if _, ok := byID[*t.ParentTaskID]; ok && !reserved[*t.ParentTaskID] {
				children[*t.ParentTaskID] = append(children[*t.ParentTaskID], i)
				continue
			}
		}
		roots = append(roots, i)
	}
	visited := map[int]bool{}
	var draw func(int, int) error
	draw = func(i, depth int) error {
		if visited[i] {
			return nil
		}
		visited[i] = true
		t := tasks[i]
		alarm := ""
		if t.OpenAlarms != nil && *t.OpenAlarms > 0 {
			alarm = fmt.Sprintf("  ⏰ %s open alarm%s", alarmCount(*t.OpenAlarms, t.OpenAlarmsIncomplete != nil && *t.OpenAlarmsIncomplete), plural(*t.OpenAlarms))
		}
		if _, err := fmt.Fprintf(w, "%s• %s [%s] idle %s  %s → %s  %s%s\n", strings.Repeat("  ", depth), taskRef(t.Handle, t.ID), t.Status,
			idleCell(t.AgeSeconds), teamPartyCell(t.Owner, t.OwnerTeam), teamAssigneeCell(t), t.Title, alarm); err != nil {
			return err
		}
		for _, c := range children[t.ID] {
			if err := draw(c, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	for _, r := range roots {
		if err := draw(r, 0); err != nil {
			return err
		}
	}
	for i := range tasks {
		if err := draw(i, 0); err != nil {
			return err
		}
	}
	return nil
}

// selectTeamTasks is the team view's task set: a team worker who owns, is
// assigned or created a task, then every descendant of a selected task (#1044
// slice 2: the creator counts; createdBy is a person for a task they made
// themselves, never a team worker, so the worker kind is part of the test).
// The value is "party" or "descendant". `team alarms` reads the same set
// (cli#1829), so the two views cannot disagree on what "my team's tasks" is.
func selectTeamTasks(all []taskDTO, inTeam map[string]bool) map[string]string {
	match := map[string]string{}
	children := map[string][]string{}
	for _, t := range all {
		if t.ParentTaskID != nil {
			children[*t.ParentTaskID] = append(children[*t.ParentTaskID], t.ID)
		}
		isTeamWorker := func(p *taskPartyDTO) bool {
			return p != nil && p.Kind == string(gen.AgentTaskPartyKindWorker) && inTeam[p.ID]
		}
		if isTeamWorker(t.Owner) || isTeamWorker(t.Assignee) || isTeamWorker(t.CreatedBy) {
			match[t.ID] = "party"
		}
	}
	queue := []string{}
	for id := range match {
		queue = append(queue, id)
	}
	for ; len(queue) > 0; queue = queue[1:] {
		for _, child := range children[queue[0]] {
			if _, ok := match[child]; !ok {
				match[child] = "descendant"
				queue = append(queue, child)
			}
		}
	}
	return match
}
