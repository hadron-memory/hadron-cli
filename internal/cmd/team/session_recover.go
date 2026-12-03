package team

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/bootpreview"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
	"github.com/spf13/cobra"
)

// hadron-cli#2062 (C7, epic hadron-server#4229): `team session recover` is the
// ONE read that replaces four a fresh run makes (session whoami, the state
// note, mentions since the watermark, task mine). It does not print the boot
// prompt: its first line names the boot prompt's revision and the command that
// prints it, `team session boot-prompt` (hadron-cli#3341).
//
// STRICTLY READ-ONLY. Every request here is made on the command's own context,
// which never carries api.WithSession, so no X-Hadron-Session header is sent:
// the server therefore records no heartbeat and no read state for this call,
// and the chat read is the unattributed form that cannot acknowledge anything.
// Reading never makes a session live (pinned in the command tests).

const (
	// recoverReadMarkLagNote is how far (sequence positions: head seq minus read-mark seq, not a count of messages) the read mark may trail the channel head before the mentions line says so
	// (cli#3584 item 3).
	recoverReadMarkLagNote = 500
	// recoverStateNoteLoc is the loc of the per-worker state note in the
	// worker's own working memory, Worker.memoryId (long-lived-agents-on-orca
	// section 4: one note per worker, overwritten). Confirmed by S7's author and
	// the CLI coordinator, 2026-11-15; the boot prompt names the same loc.
	recoverStateNoteLoc = "state"
	// recoverDirectionsHeading is the state note's section holding the
	// human's standing directions, verbatim.
	recoverDirectionsHeading = "standing directions"
	recoverTaskCap           = 200
	recoverMentionsDefault   = 20
)

// recoverDTO is the documented --json shape of `team session recover`
// (agentic-usage.md). Explicit DTOs, never genqlient structs; slices are []
// and never null; a value the server withheld or that does not exist is null.
type recoverDTO struct {
	// BootPrompt names what the worker's next bind would be served and the command that prints it (hadron-cli#3341);
	// null when the read failed (then listed under unavailable).
	BootPrompt         *recoverBootPromptDTO `json:"bootPrompt"`
	Worker             recoverWorkerDTO      `json:"worker"`
	Session            recoverSessionDTO     `json:"session"`
	Tasks              []recoverTaskDTO      `json:"tasks"`
	TasksMore          bool                  `json:"tasksMore"`
	StateNote          *recoverNoteDTO       `json:"stateNote"`
	StandingDirections *string               `json:"standingDirections"`
	Mentions           recoverMentionsDTO    `json:"mentions"`
	// Unavailable lists every section that could not be read, with the
	// reason. A section named here is null/empty because the read failed, NOT
	// because there was nothing: the command also exits 7.
	Unavailable []recoverUnavailableDTO `json:"unavailable"`
}

type recoverBootPromptDTO struct {
	PointerLevel   *string `json:"pointerLevel"`
	CompiledNodeID *string `json:"compiledNodeId"`
	Revision       *int    `json:"revision"`
	Refusal        *string `json:"refusal"`
	Command        string  `json:"command"`
	label          string
}

type recoverWorkerDTO struct {
	ID    string  `json:"id"`
	URN   *string `json:"urn"`
	Name  string  `json:"name"`
	Role  string  `json:"role"`
	AppID string  `json:"appId"`
	// LastActiveAt is the platform's derivation of the worker's last recorded activity (cli#3584); null when never
	// bound or masked. The text read compares it with the state note's age.
	LastActiveAt *string `json:"lastActiveAt"`
}

type recoverSessionDTO struct {
	ID        string `json:"id"`
	StartedAt string `json:"startedAt"`
	Server    string `json:"server"`
	// Open is the server's answer for the bound session: true while it has not
	// ended, false once it ended, null when the read was unavailable.
	Open    *bool   `json:"open"`
	EndedAt *string `json:"endedAt"`
}

type recoverTaskDTO struct {
	ID                string  `json:"id"`
	Handle            string  `json:"handle"`
	Status            string  `json:"status"`
	Priority          int     `json:"priority"`
	Title             string  `json:"title"`
	Blocked           bool    `json:"blocked"`
	WaitingOnChildren bool    `json:"waitingOnChildren"`
	ParentTaskID      *string `json:"parentTaskId"`
}

type recoverNoteDTO struct {
	URN       string `json:"urn"`
	UpdatedAt string `json:"updatedAt"`
	Content   string `json:"content"`
}

type recoverMentionsDTO struct {
	// Watermark is the worker's server read cursor on the team channel; null
	// when the server reports none (never a forged 0).
	Watermark *int `json:"watermark"`
	Head      *int `json:"head"`
	// Items are the messages mentioning this worker after the watermark,
	// oldest first, at most the page size; More says the page was full.
	Items []teamChatMessageDTO `json:"items"`
	More  bool                 `json:"more"`
}

type recoverUnavailableDTO struct {
	Section string `json:"section"`
	Reason  string `json:"reason"`
	// Kind is "error" for a read that failed, which makes recover exit 7, or "not-visible" for a boot prompt the
	// server masks from this credential, which does not (hadron-cli#3346 D3).
	Kind string `json:"kind"`
}

// The kinds of an unavailable entry.
const (
	recoverUnavailableError      = "error"
	recoverUnavailableNotVisible = "not-visible"
)

// standingDirections returns the body of the "Standing directions" section of
// a state note, verbatim, up to the next heading of the same or a higher
// level. ok is false when the note has no such section.
func standingDirections(note string) (string, bool) {
	lines := strings.Split(note, "\n")
	level, start := 0, -1
	for i, ln := range lines {
		n, title, isHeading := markdownHeading(ln)
		if !isHeading {
			continue
		}
		if start < 0 {
			if strings.EqualFold(title, recoverDirectionsHeading) {
				level, start = n, i+1
			}
			continue
		}
		if n <= level {
			return strings.Trim(strings.Join(lines[start:i], "\n"), "\n"), true
		}
	}
	if start < 0 {
		return "", false
	}
	return strings.Trim(strings.Join(lines[start:], "\n"), "\n"), true
}

func markdownHeading(line string) (level int, title string, ok bool) {
	t := strings.TrimRight(line, " \t\r")
	for level < len(t) && t[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || level >= len(t) || t[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(strings.TrimRight(t[level:], "# ")), true
}

func newCmdSessionRecover(f *cmdutil.Factory) *cobra.Command {
	var mentionsLimit int
	cmd := &cobra.Command{
		Use:   "recover",
		Short: "Print what a fresh run needs to resume: boot prompt revision, worker, tasks, state note, mentions",
		Long: `Recover your context in one read-only call. It prints, for this
worktree's bound worker:

  boot prompt  first: the revision the worker's next bind would be served (or
             the refusal code), read for the bound session as that command
             reads it, and the command that prints the text,
             ` + "`" + bootPromptCommand + "`" + `. Read that prompt in full: it is your
             instructions, and recover does not print it
  worker     who you are: name, role, URN, App, and the bound session
             (open or ended, as the server says)
  tasks      your PENDING and STARTED tasks (up to 200; tasksMore says more exist)
  state note the worker's state note: the node "` + recoverStateNoteLoc + `" in its own working
             memory; null when there is none
  directions the note's "Standing directions" section, verbatim; null without one.
             The text read prints it once, inside the note; --json carries it
             as its own field
  mentions   team-chat messages that mention you after your server read
             watermark (oldest first, --mentions-limit, default 20). The text
             read prints the count and seq range and the command that reads
             them, never a body ("read mark is N behind" past 500); --json
             lists the messages
  A "note:" line says when the state note is older than your last recorded
  activity.

It REPLACES: session whoami, the state note read, chat read
--mentions-me --since <watermark>, task mine. It does not replace reading the
boot prompt.

STRICTLY READ-ONLY. It sends no session identity, so it records no
heartbeat and acknowledges nothing: it does not advance your read watermark
(run ` + "`team chat mark-read`" + ` yourself once you have acted on the mentions) and
reading never makes a session live. It needs a worker binding; without one it
exits 2 and names ` + "`team session start`" + `.

A section that cannot be read is listed under "unavailable" with the reason and
"kind":"error", is null or empty in --json, and the command exits 7 after
printing the rest: an unreadable section never reads as "nothing to do". A boot
prompt read the server answers as absent (the case session boot-prompt exits 4
for) is listed with "kind":"not-visible" and does not by itself make the
command exit 7.`,
		Example: "  hadron team session recover\n  hadron team session recover --json | jq '.tasks[].title'",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if mentionsLimit < 1 || mentionsLimit > 200 {
				return exitcode.Newf(exitcode.Usage, "--mentions-limit must be 1 to 200")
			}
			return runSessionRecover(cmd, f, mentionsLimit)
		},
	}
	cmd.Flags().IntVar(&mentionsLimit, "mentions-limit", recoverMentionsDefault, "most mentions to print (1 to 200)")
	return cmd
}

func runSessionRecover(cmd *cobra.Command, f *cmdutil.Factory, mentionsLimit int) error {
	ctx := cmd.Context()
	b, _, err := readBinding(ctx)
	if err != nil {
		return err
	}
	if b == nil || b.SessionID == "" || b.WorkerID == "" || b.AppID == "" {
		return exitcode.Newf(exitcode.Usage, "`session recover` reads the bound worker, and this worktree has no complete worker session binding — `hadron team session start --as <name>` binds it")
	}
	if err := checkBindingServer(f, b); err != nil {
		return err
	}
	client, err := f.GraphQLClient()
	if err != nil {
		return err
	}
	dto := recoverDTO{
		Worker:      recoverWorkerDTO{ID: b.WorkerID, Name: b.WorkerName, Role: b.WorkerRole, AppID: b.AppID},
		Session:     recoverSessionDTO{ID: b.SessionID, StartedAt: b.StartedAt, Server: b.Server},
		Tasks:       []recoverTaskDTO{},
		Mentions:    recoverMentionsDTO{Items: []teamChatMessageDTO{}},
		Unavailable: []recoverUnavailableDTO{},
	}
	fail := func(section string, err error) {
		dto.Unavailable = append(dto.Unavailable, recoverUnavailableDTO{Section: section, Reason: api.MapError(err).Error(), Kind: recoverUnavailableError})
	}

	// Boot prompt: what the next bind would be served, named, not printed (hadron-cli#3341).
	// The same field `session boot-prompt` reads (hadron-cli#3353), so the two cannot disagree.
	if r, err := gen.SessionBootPromptOutcome(ctx, client, b.SessionID); err != nil {
		mapped := mapSessionBootPromptError(err, b.SessionID, b.WorkerName)
		if sessionNotVisible(err) {
			// Not visible, not failed: the server answers a session of someone else's, or none, as absent, the case
			// `boot-prompt` exits 4 for. The answer is final, so a retry cannot change it and recover does not exit 7 for
			// it (hadron-cli#3346 D3). Decided on the server's code, never on the mapped exit code: another not-found
			// (a NOT_FOUND or *_NOT_FOUND code on the default arm) is a failed read and exits 7 (#3358 blind delta F1). And only
			// when the masking code is the ONLY error and sits at sessionBootPrompt's own path: a real failure riding
			// beside it is not folded into not-visible (hadron-cli#3366 E13, #3372 G2).
			//
			// A null outcome on a 200 answer is not this case: it is the server saying nothing, an unread section
			// (kind error, exit 7) below, as a nil worker is. Masking arrives only as the typed error; a field that can
			// be null for another reason (version skew) must never read as "not visible" (hadron-cli#3366 E2).
			dto.Unavailable = append(dto.Unavailable, recoverUnavailableDTO{Section: "bootPrompt", Kind: recoverUnavailableNotVisible, Reason: mapped.Error()})
		} else {
			fail("bootPrompt", mapped)
		}
	} else if r == nil || r.SessionBootPrompt == nil {
		fail("bootPrompt", exitcode.Newf(exitcode.Unavailable, "the server answered without the boot prompt of session %s", output.SafeCell(b.SessionID)))
	} else {
		p := bootpreview.Project(r.SessionBootPrompt, "WORKER", nil)
		dto.BootPrompt = &recoverBootPromptDTO{PointerLevel: p.PointerLevel, CompiledNodeID: p.CompiledNodeID, Revision: p.ServedRevSeq,
			Refusal: p.BootPromptRefusal, Command: bootPromptCommand, label: p.Label()}
	}

	// Session: the server's word on whether the bound session is still open.
	// The same header-free read `whoami --check` makes.
	if live, err := checkSessionLiveness(cmd, f, b); err != nil {
		fail("session", err)
	} else {
		open := live.active
		dto.Session.Open, dto.Session.EndedAt = &open, live.endedAt
	}

	// Worker: canonical identity and its working memory.
	memoryID := ""
	if w, err := gen.RecoverWorker(ctx, client, b.WorkerID); err != nil {
		fail("worker", err)
	} else if w == nil || w.Worker == nil {
		fail("worker", exitcode.Newf(exitcode.NotFound, "the server does not return worker %s for this credential", b.WorkerID))
	} else {
		if w.Worker.MemoryId != nil {
			memoryID = *w.Worker.MemoryId
		}
		dto.Worker.URN, dto.Worker.Name, dto.Worker.LastActiveAt = w.Worker.Urn, w.Worker.Name, w.Worker.LastActiveAt
		if w.Worker.Role != nil {
			dto.Worker.Role = *w.Worker.Role
		}
	}

	// Tasks: `task mine`'s fixed filters.
	worker := b.WorkerID
	if tasks, info, err := taskListPage(ctx, client, b.AppID, taskListQuery{
		assignee: &gen.AgentTaskPartyInput{Worker: &worker},
		status:   []gen.AgentTaskStatus{gen.AgentTaskStatusPending, gen.AgentTaskStatusStarted},
		limit:    recoverTaskCap,
	}); err != nil {
		fail("tasks", err)
	} else {
		for _, t := range tasks {
			dto.Tasks = append(dto.Tasks, recoverTaskDTO{ID: t.ID, Handle: t.Handle, Status: t.Status, Priority: t.Priority,
				Title: t.Title, Blocked: t.Blocked, WaitingOnChildren: t.WaitingOnChildren, ParentTaskID: t.ParentTaskID})
		}
		// The server's answer, not a full-page guess (cli#2734).
		dto.TasksMore = info.HasMore
	}

	// State note and standing directions, from the worker's own working
	// memory. No memoryId (not provisioned, or withheld) reads as no note.
	if memoryID != "" {
		recoverStateNote(ctx, client, memoryID, &dto, fail)
	}

	// Mentions after the watermark, unattributed so nothing is acknowledged.
	state := &chatReadStateDTO{}
	startChatReadMetadata(ctx, f, client, b.AppID, b).wait(f, state)
	dto.Mentions.Watermark, dto.Mentions.Head = state.ReadCursor, state.AllocatedHead
	if state.ReadCursor == nil {
		fail("mentions", exitcode.Newf(exitcode.Unavailable, "the server reports no read watermark for this worker on the team channel, so \"after the watermark\" cannot be answered"))
	} else {
		since, size, me := *state.ReadCursor, mentionsLimit, b.WorkerID
		if page, err := gen.TeamChatReadPage(ctx, client, b.AppID, &since, &me, &size, nil, nil); err != nil {
			fail("mentions", err)
		} else if page == nil || page.TeamChatMessages == nil {
			// A null page is the server saying nothing, not "no messages".
			fail("mentions", exitcode.Newf(exitcode.Unavailable, "the server returned no team-chat page for the mentions read"))
		} else {
			for _, m := range page.TeamChatMessages.Items {
				if m != nil {
					dto.Mentions.Items = append(dto.Mentions.Items, teamChatMessageDTOFromFields(m.TeamChatMessageFields))
				}
			}
			dto.Mentions.More = len(dto.Mentions.Items) >= mentionsLimit
		}
	}

	if err := output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error { return renderRecover(w, dto) }); err != nil {
		return err
	}
	if names := failedSections(dto.Unavailable); len(names) > 0 {
		return exitcode.Newf(exitcode.Unavailable, "recovery incomplete: could not read %s (see \"unavailable\"); an unread section is not an empty one — retry", strings.Join(names, ", "))
	}
	return nil
}

// recoverStateNote reads the state note from the working memory. The memory
// is addressed by id, which the node read does not take as a prefix, so its URN
// is read first (no slug grammar is assumed anywhere). An absent note is
// normal; any other failure is an unavailable section.
func recoverStateNote(ctx context.Context, client graphql.Client, memoryID string, dto *recoverDTO, fail func(string, error)) {
	mem, err := gen.GetMemory(ctx, client, memoryID)
	if err != nil {
		fail("stateNote", err)
		return
	}
	if mem == nil || mem.Memory == nil || mem.Memory.Urn == "" {
		fail("stateNote", exitcode.Newf(exitcode.NotFound, "the server does not return the worker's working memory %s for this credential", memoryID))
		return
	}
	note, err := gen.GetNode(ctx, client, cmdutil.NodeURN(mem.Memory.Urn, recoverStateNoteLoc))
	switch {
	case err != nil && !isNodeNotFound(err):
		fail("stateNote", err)
	case err == nil && note != nil && note.Node != nil && note.Node.Content != nil:
		dto.StateNote = &recoverNoteDTO{URN: note.Node.Urn, UpdatedAt: note.Node.UpdatedAt, Content: *note.Node.Content}
		if d, ok := standingDirections(*note.Node.Content); ok {
			dto.StandingDirections = &d
		}
	}
}

// isNodeNotFound reports a missing node (an absent state note is normal).
func isNodeNotFound(err error) bool {
	return exitcode.FromError(api.MapError(err)) == exitcode.NotFound
}

// failedSections names the unavailable sections that make recover exit 7: every entry but a not-visible one. It
// fails closed (#3358 blind F1): an entry of any other kind, or none, is a failed read, never "nothing to do".
func failedSections(us []recoverUnavailableDTO) []string {
	names := make([]string, 0, len(us))
	for _, u := range us {
		if u.Kind != recoverUnavailableNotVisible {
			names = append(names, u.Section)
		}
	}
	return names
}

// bootPromptNotVisible is true when the boot prompt is listed as masked rather than failed.
func bootPromptNotVisible(d recoverDTO) bool {
	for _, u := range d.Unavailable {
		if u.Section == "bootPrompt" && u.Kind == recoverUnavailableNotVisible {
			return true
		}
	}
	return false
}

func renderRecover(w io.Writer, d recoverDTO) error {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	if d.BootPrompt != nil {
		p("boot prompt: %s; read it in full: `%s`\n\n", d.BootPrompt.label, d.BootPrompt.Command)
	} else if bootPromptNotVisible(d) {
		p("boot prompt: not visible to this credential (see below); `%s` exits 4\n\n", bootPromptCommand)
	} else {
		p("boot prompt: unavailable (see below); read it in full: `%s`\n\n", bootPromptCommand)
	}
	p("worker: %s (%s)\n", output.SafeCell(d.Worker.Name), output.SafeCell(d.Worker.Role))
	if d.Worker.URN != nil {
		p("  urn: %s\n", output.SafeCell(*d.Worker.URN))
	}
	state := "unavailable"
	if d.Session.Open != nil {
		state = "open"
		if !*d.Session.Open {
			state = "ENDED"
		}
	}
	p("  session: %s (%s, started %s)\n\n", output.SafeCell(d.Session.ID), state, output.SafeCell(d.Session.StartedAt))

	p("open tasks: %d\n", len(d.Tasks))
	if len(d.Tasks) > 0 {
		t := output.NewTable(w, "HANDLE", "ID", "STATUS", "PRIORITY", "BLOCKED", "TITLE")
		for _, task := range d.Tasks {
			t.Row(output.SafeCell(task.Handle), output.SafeCell(task.ID), output.SafeCell(task.Status), fmt.Sprint(task.Priority), fmt.Sprint(task.Blocked), output.SafeCell(task.Title))
		}
		if err := t.Flush(); err != nil {
			return err
		}
	}
	if d.TasksMore {
		// The server's hasMore, not a full-page guess (cli#2734): the page can
		// be short and still not be the end.
		p("  (the task page did not end: more tasks may exist)\n")
	}

	p("\nstate note: ")
	if d.StateNote == nil {
		p("none\n")
	} else {
		p("%s (updated %s)\n", output.SafeCell(d.StateNote.URN), output.SafeCell(d.StateNote.UpdatedAt))
		if line := staleNoteLine(d); line != "" {
			p("%s\n", line)
		}
		// The note is printed whole, so its "Standing directions" section appears here once, byte for byte
		// (cor:dmo:050:11); the text read adds no second copy (cli#3584 item 4). --json keeps standingDirections.
		p("%s\n", d.StateNote.Content)
	}

	p("\n%s\n", mentionsLine(d.Mentions))
	if len(d.Unavailable) > 0 {
		p("\nunavailable:\n")
		for _, u := range d.Unavailable {
			p("  %s: %s\n", u.Section, output.SafeCell(u.Reason))
		}
	}
	return nil
}

// staleNoteLine is the one line saying the state note is older than the worker's last recorded activity, so the
// reader knows work in that gap may have reached neither a task nor a node (cli#3584 item 2). Empty when the note is
// as new as the activity, or when either time is unknown or unreadable: a guess is never printed.
func staleNoteLine(d recoverDTO) string {
	if d.StateNote == nil || d.Worker.LastActiveAt == nil {
		return ""
	}
	noteAt, err1 := time.Parse(time.RFC3339, d.StateNote.UpdatedAt)
	activeAt, err2 := time.Parse(time.RFC3339, *d.Worker.LastActiveAt)
	if err1 != nil || err2 != nil || !noteAt.Before(activeAt) {
		return ""
	}
	return fmt.Sprintf("  note: the state note was last updated %s, before your last recorded activity at %s; work done in between may be on no task or node",
		output.SafeCell(d.StateNote.UpdatedAt), output.SafeCell(*d.Worker.LastActiveAt))
}

// mentionsLine is the whole mentions section of the text read (cli#3584 item 3): the count and seq range, never a
// body, and the command that reads them. --json keeps the items. The CLI does not read standing directions, so
// whether to read the mentions stays the worker's call.
func mentionsLine(m recoverMentionsDTO) string {
	wm := "unavailable"
	if m.Watermark != nil {
		wm = fmt.Sprintf("#%d", *m.Watermark)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "mentions after watermark %s: ", wm)
	if len(m.Items) == 0 {
		b.WriteString("0")
	} else {
		count := fmt.Sprint(len(m.Items))
		if m.More {
			count += " or more"
		}
		first, last := m.Items[0].Seq, m.Items[len(m.Items)-1].Seq
		if first == last {
			fmt.Fprintf(&b, "%s (#%d)", count, first)
		} else {
			fmt.Fprintf(&b, "%s (#%d to #%d)", count, first, last)
		}
	}
	if m.Watermark != nil && m.Head != nil && *m.Head-*m.Watermark > recoverReadMarkLagNote {
		fmt.Fprintf(&b, "; read mark is %d behind the channel head", *m.Head-*m.Watermark)
	}
	if len(m.Items) > 0 {
		// Bare `chat read` is the NEWEST page, not the unread one: the command must start at the watermark.
		wmSeq := 0
		if m.Watermark != nil {
			wmSeq = *m.Watermark
		}
		fmt.Fprintf(&b, "\n  read them with `hadron team chat read --mentions-me --since %d` (then its nextSince)", wmSeq)
	}
	return b.String()
}
