package team

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmd/servedprompt"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/hostpoller"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// newSessionID is a seam for tests; startSession takes a client-minted id.
var newSessionID = uuid.NewString

func newCmdSession(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "session <command>",
		Aliases: []string{"sessions"},
		Short:   "Drive a worker from this worktree — worker sessions",
		Long: `A WORKER SESSION binds the current git worktree to a worker and records
who is driving it, from where, with which tool. The binding lives under the
worktree's git dir, so it survives a context compaction — ` + "`whoami`" + ` reads
it back.

A directory that is NOT a git checkout works too (a non-coding worker needs
no repository): start, resume and shed there keep the binding in a hidden
.hadron-team/ directory inside that directory, under the same lock. Such a
directory binds ONE worker: another worker's start there is refused, never
shared — give each worker its own directory. Only the directory a command
runs in is looked at, never a parent. Running git init in such a directory
makes it a worktree: the binding then lives in the git dir and the cache in
.hadron-team/ is no longer read, so whoami there shows no binding until you
start or resume again, which creates the worktree's binding.

WHICH COMMAND, IN ORDER:
  am I already bound?          session whoami (--check to test it in a script)
  start working as a worker    session start --as <worker> (the worker must
                               exist: ` + "`team worker list`" + `, or ` + "`team worker cast`" + `)
  record a PR, commit, branch  session log
  finished a task, PR or chat  NOTHING — keep the session; it spans tasks
  reset my context, keep work  session reset-context (its immediate relaunch
                               needs ` + "`team host run`" + `), or session shed
                               then your host's own reset; session resume-claim
                               alone for a manual one
  get my bearings afterwards   session recover (worker, tasks, state note, mentions)
  read what my reset left      session take-checkpoint (once; then the node it names)
  stop being this worker       session end --handoff-file <notes> — only now
  see sessions                 session list
  report my model or effort    session set-model (sync-model is the hook form)
  read a worker's worklog      session work-items --worker <ref>
  restart a dark worker        session restart <worker> --reason <text> (needs a grant)
  read one session's prompts   session served-prompts <session-id>
  record how a session went    session outcome <session-id> <0..1>

TWO THINGS ARE CALLED A SESSION, AND ENDING ONE DOES NOT END THE OTHER.
This group manages the first:

  worker session   the Hadron binding above — what makes your work
                   attributable, and what holds the worker
  chat session     the conversation you are in — the Claude Desktop window,
                   the Claude Code session, the IDE chat

Closing your CHAT SESSION does not end the worker session. It outlives the
chat, and no idle window ends it either. Apart from a hard deadline some
sessions are given at start (whoami --check then says auto-expired), two
things end it: ` + "`session end`" + `, and your own NEXT BIND of
the same worker (from any worktree, --force or not), which ends your old open
sessions on it without a handoff (` + "`session start --help`" + `). A resume of the
same session is not a new bind. Being TAKEN is separate and does clear
on its own: the server derives it from recent driving. So when you do stop
being this worker, end the session yourself: ` + "`session end`" + ` is the only
path that leaves a handoff.
Finishing a task, a PR or a chat is not stopping (` + "`session end --help`" + `).

TAKEN is not HELD. Ending the session frees the SESSION; a PERSON binding a
worker also claims its name, and that hold stays yours until you run
` + "`worker release`" + ` — no session end, idle window, expiry or reap ever
clears one. An APP-KEY session claims no hold (an App key
holds nothing), so it has nothing to release.`,
	}
	cmd.AddCommand(newCmdSessionStart(f))
	cmd.AddCommand(newCmdSessionRestart(f))
	cmd.AddCommand(newCmdSessionWhoami(f))
	cmd.AddCommand(newCmdSessionRecover(f))
	cmd.AddCommand(newCmdSessionBootPrompt(f))
	cmd.AddCommand(newCmdSessionTakeCheckpoint(f))
	cmd.AddCommand(newCmdSessionLog(f))
	cmd.AddCommand(newCmdSessionEnd(f))
	cmd.AddCommand(newCmdSessionResumeClaim(f))
	cmd.AddCommand(newCmdSessionShed(f))
	cmd.AddCommand(newCmdSessionResetContext(f))
	cmd.AddCommand(newCmdSessionList(f))
	cmd.AddCommand(newCmdSessionWorkItems(f))
	cmd.AddCommand(newCmdSessionOutcome(f))
	cmd.AddCommand(servedprompt.NewSession(f))
	cmd.AddCommand(newCmdSessionSyncModel(f))
	cmd.AddCommand(newCmdSessionSetModel(f))
	return cmd
}

// sessionDTO is the stable --json shape for a session.
type sessionDTO struct {
	ReportsTo        *workerRefDTO `json:"reportsTo"`
	ReportsToRetired bool          `json:"reportsToRetired"`
	ReportingKnown   bool          `json:"reportingKnown"`
	ID               string        `json:"id"`
	// AgentID is the role-agent driving the session; with workerId set it is
	// the agent behind the casting (stamped server-side, cor:agt:020:03).
	AgentID    *string `json:"agentId"`
	WorkerID   *string `json:"workerId"`
	WorkerName *string `json:"workerName"`
	// WorkerRole is the cast-list role behind the name — what a worker IS,
	// as opposed to what it is called (#486). Already nested on
	// TeamSessionFields and discarded here until now, so it costs no query
	// change and no round trip.
	//
	// Nil whenever the NESTED worker is absent — unreadable, or a session that
	// predates worker binding. Deliberately not phrased in terms of WorkerName,
	// which can be populated from fallbackName (a provenance stub's worklog
	// name) on exactly those rows, so the two are not nil together (PR #521
	// review, @copilot). Rendered as a dash rather than guessed at.
	WorkerRole *string `json:"workerRole"`
	// Role is the role the session was BOUND under (Session.role,
	// cor:dmo:050:11): a worker's role follows its agent, so after the agent
	// changes WorkerRole moves and an open or past session keeps the role it
	// ran under. Null for a session without a worker, or one bound before the
	// server stamped a role. The human ROLE column shows this, falling back to
	// WorkerRole for such a row. A server without Session.role refuses the whole
	// session document (GraphQL validation), so this is no old-server shim.
	Role      *string `json:"role"`
	UserID    *string `json:"userId"`
	Type      string  `json:"type"`
	Repo      *string `json:"repo"`
	Branch    *string `json:"branch"`
	PRNumber  *int    `json:"prNumber"`
	StartedAt string  `json:"startedAt"`
	EndedAt   *string `json:"endedAt"`
	// AutoExpiredAt says HOW it ended, where EndedAt says whether (#484). The
	// reaper stamps both to the same instant so "active" can stay the single
	// predicate `endedAt IS NULL` — which is exactly why a session someone
	// ENDED and one the server reaped read identically without this field.
	AutoExpiredAt  *string `json:"autoExpiredAt"`
	Host           *string `json:"host"`
	Tool           *string `json:"tool"`
	TranscriptPath *string `json:"transcriptPath"`
	LLMModel       *string `json:"llmModel"`
	// Worklog is populated by provenance queries only. Each entry keeps its
	// own event-time reported model; a session may switch models between rows.
	Worklog []worklogMilestoneDTO `json:"worklog,omitempty"`
	// Active means "not ended" (endedAt IS NULL) and NOTHING MORE. It is not
	// a liveness signal, and since hadron-server#1114 it is not even a proxy
	// for one: a developer session ends only on an explicit endSession, so an
	// abandoned one stays Active indefinitely while the server's DERIVED
	// liveness goes false. Liveness is Worker.hasLiveSession — not ended AND
	// driven inside the idle window. (Hard expiry still applies to the
	// CHATBOT path, which stamps expiresAt.)
	Active bool `json:"active"`
}

// boundRole is the role a session row shows: the one it was bound under, else
// the worker's current role (a session without a stamped role).
func (s sessionDTO) boundRole() *string {
	if s.Role != nil {
		return s.Role
	}
	return s.WorkerRole
}

type worklogMilestoneDTO struct {
	NodeID string  `json:"nodeId"`
	Action string  `json:"action"`
	At     string  `json:"at"`
	Tool   string  `json:"tool"`
	Model  *string `json:"model"`
}

// sessionDTOFromFields maps a session row. The worker name comes from the
// nested Session.worker (#980 / #432 — resolves for retired workers too, no
// per-row round trip); fallbackName covers rows where the server nested none
// (a provenance stub's worklog name). A session whose worker is unreadable
// keeps a nil name and the caller renders the raw id — surfaced, not
// silently dropped (the visibility-gap rule).
func sessionDTOFromFields(s gen.TeamSessionFields, fallbackName *string) sessionDTO {
	name := fallbackName
	var role *string
	if s.Worker != nil {
		name = &s.Worker.Name
		// No fallback for the role: unlike the name, nothing else on the wire
		// carries it, so absent stays absent rather than being inferred.
		role = s.Worker.Role
	}
	dto := sessionDTO{
		ID: s.Id, AgentID: s.AgentId, WorkerID: s.WorkerId, WorkerName: name, WorkerRole: role, Role: s.Role,
		UserID: s.UserId,
		Type:   s.Type, Repo: s.Repo, Branch: s.Branch, PRNumber: s.PrNumber,
		StartedAt: s.StartedAt, EndedAt: s.EndedAt, AutoExpiredAt: s.AutoExpiredAt,
		Host: s.Host, Tool: s.Tool,
		TranscriptPath: s.TranscriptPath, LLMModel: s.LlmModel, Active: s.EndedAt == nil,
	}
	if s.Worker != nil {
		dto.ReportingKnown = s.Worker.ReportsTo != nil || workingStateVisible(s.Worker.HasLiveSession)
		dto.ReportsToRetired = s.Worker.ReportsToRetired
		if s.Worker.ReportsTo != nil {
			dto.ReportsTo = reportingRef(s.Worker.ReportsTo.WorkerReportingRefFields)
		}
	}
	return dto
}

const sessionPageSize = 200

// sessionScanRestarts bounds how often a scan that fell short of the total
// starts over from offset 0 (cli#2030).
const sessionScanRestarts = 3

// scanSessions pages sessionsPage (cli#1339; ordered startedAt desc; the server
// has no active filter) and calls visit per session until visit returns false
// or the list is exhausted. workerRef narrows server-side to one worker's
// sessions (#974). The page's own total proves the end: unique rows reaching it
// with no more pages. A page that adds nothing new while the server says more
// exist means the list is not advancing (a server ignoring the offset), which
// fails the read rather than looping or returning a partial list; a row shifted
// onto the next page by a concurrent insert is skipped as the duplicate it is.
//
// An insert between page reads shifts the offsets (cor:api:120:05: offset paging
// skips or repeats rows on a changing list), so the newest row can land before
// the offset and the scan ends one short of the total (cli#2030). That is not a
// server fault: the scan restarts from offset 0, keeping what it has seen so no
// session is visited twice, up to sessionScanRestarts times. Rows are collected
// and visited only once the list is complete: a restart finds the concurrent
// insert after the older rows, so the recovered list is put back in the
// documented newest-first order (startedAt desc, id desc) before any caller
// sees it — callers slice and pick "the newest" from that order. It stays
// fail-closed (cor:api:120:04) — when the restarts run out the read fails and
// never reports a partial list as complete, or as "unbound".
func scanSessions(ctx context.Context, client graphql.Client, repo, workerRef *string, visit func(gen.TeamSessionFields) bool) error {
	return scanSessionsFiltered(ctx, client, repo, workerRef, nil, nil, visit)
}
func scanSessionsFiltered(ctx context.Context, client graphql.Client, repo, workerRef, customer, typ *string, visit func(gen.TeamSessionFields) bool) error {
	limit := sessionPageSize
	seen := map[string]bool{}
	var rows []gen.TeamSessionFields
	restarts, readAtRestart := 0, -1
	finish := func() error {
		if restarts > 0 {
			sortNewestFirst(rows)
		}
		for _, r := range rows {
			if !visit(r) {
				return nil
			}
		}
		return nil
	}
	for offset := 0; ; {
		off := offset
		resp, err := sessionPage1337(ctx, client, repo, workerRef, customer, typ, &limit, &off)
		if err != nil {
			return api.MapError(err)
		}
		page := resp.SessionsPage
		fresh := 0
		for _, s := range page.Items {
			if s == nil || seen[s.Id] {
				continue
			}
			seen[s.Id] = true
			fresh++
			rows = append(rows, s.TeamSessionFields)
		}
		offset += len(page.Items)
		if !page.HasMore && len(seen) >= page.Total {
			return finish()
		}
		if fresh == 0 && len(seen) >= page.Total && len(page.Items) > 0 && offset < page.Total {
			// A restarted pass re-walking pages it has already read: every row the
			// server counts is in hand, so keep paging to the end. Bounded by the
			// offset reaching the total, and an empty page still fails below, so a
			// server that ignores the offset or claims more forever cannot loop.
			continue
		}
		if fresh == 0 {
			// Nothing new while the total is still unmet is a partial list, whatever
			// hasMore says. A concurrent insert is the usual cause: start over
			// (bounded) rather than return it; out of restarts, fail.
			//
			// Churn and a stuck server look alike on one page, but not across
			// passes: churn leaves each restarted pass with a row it had not read,
			// a stuck server (offset ignored, or a total that never matches) leaves
			// it exactly where the last pass stopped. Retrying cannot help the
			// second, so it keeps the "not advancing" diagnosis.
			if len(seen) == readAtRestart {
				return exitcode.Newf(exitcode.Unavailable, "the server's session list is not advancing: %d of %d read, offset %d", len(seen), page.Total, offset)
			}
			if restarts < sessionScanRestarts {
				restarts++
				readAtRestart = len(seen)
				offset = 0
				continue
			}
			return exitcode.Newf(exitcode.Unavailable, "the session list changed while it was being read (%d of %d sessions read after %d restarts); retry the command", len(seen), page.Total, restarts)
		}
	}
}

// sortNewestFirst restores the server's session order (startedAt desc, id desc)
// after a restarted scan appended a concurrent insert last (cli#2030).
//
// One total order, on one precomputed key per row (cli#2049): rows whose
// startedAt parses as RFC 3339 come first, by instant descending then id
// descending; rows whose startedAt does not parse come last, by id descending.
// An unparsable row's text is never compared, and never mixed with an instant,
// so the order cannot depend on how the rows were permuted going in.
func sortNewestFirst(rows []gen.TeamSessionFields) {
	type key struct {
		parsed  bool
		instant time.Time
		id      string
	}
	keys := make(map[string]key, len(rows))
	for _, r := range rows {
		t, err := time.Parse(time.RFC3339Nano, r.StartedAt)
		keys[r.Id] = key{parsed: err == nil, instant: t, id: r.Id}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := keys[rows[i].Id], keys[rows[j].Id]
		if a.parsed != b.parsed {
			return a.parsed
		}
		if a.parsed && !a.instant.Equal(b.instant) {
			return a.instant.After(b.instant)
		}
		return a.id > b.id
	})
}

// workerActivity reads the worker's most recent session and its most recent
// still-open one, narrowed server-side by sessions(workerRef:) (#974). The scan
// runs to exhaustion unless an open session shows up: open sessions are not
// necessarily the newest rows, so absence can only be proven by reading the
// worker's whole list.
//
// NARRATION, NOT THE TAKEN CHECK — it used to be both, and #550 is what that
// cost. What these rows supply is the driver, tool, host and session id a
// takeover has to show (`cor:agt:020:03`: informed, never silent). Whether the
// name is taken is `workerLiveness`, off the worker row. Do not reintroduce a
// decision here: an OPEN session is permanent for an abandoned worker since
// hadron-server#1114, so anything gated on one is gated on a condition that
// never clears.
func workerActivity(ctx context.Context, client graphql.Client, workerID string) (sessionNarration, error) {
	n := sessionNarration{answered: true}
	err := scanSessions(ctx, client, nil, &workerID, func(s gen.TeamSessionFields) bool {
		if n.last == nil {
			cp := s
			n.last = &cp
		}
		if s.EndedAt == nil {
			cp := s
			n.active = &cp
			return false
		}
		return true
	})
	if err != nil {
		return sessionNarration{}, err
	}
	return n, nil
}

// sessionNarration is what the sessions read produced — the rows, AND whether
// the read ANSWERED at all.
//
// The flag exists because a nil `active` has three different meanings and the
// caller has to tell them apart (#553): the read failed; the read answered and
// the caller may not see the row; the read answered and there is no row. Only
// the last is "an unknown driver".
//
// Returning bare nils threw that away, so a failed read rendered as a driver
// who could not be identified — a claim about the worker made from a fact about
// the transport. This is the same three-state shape `currentUserID` carries a
// few hundred lines down, for the same reason and against the same rule
// (review:a-claim-must-not-outrun-its-evidence): a failed read is not evidence
// of absence. A `(*T, *T, error)` triple is the shape that invites collapsing
// them, because the error is easy to drop on the floor once it has been logged.
type sessionNarration struct {
	last, active *gen.TeamSessionFields
	// answered records that the sessions query returned, whatever it returned.
	// False ONLY on a failed read — never on an empty one, which is a perfectly
	// good answer and the expected one for a caller outside the session read
	// scope (hadron-server: `sessions(workerRef:)` filters, so an invisible
	// worker yields `[]` rather than an error; measured by @Dara, 2026-09-03).
	answered bool
}

// liveness is what this CLI may honestly say about whether a worker is being
// driven — THREE values, because the answer can be withheld.
//
// #550: the TAKEN pre-flight used to read `endedAt == nil` off a session row.
// Since hadron-server#1114 nothing ends an abandoned DEVELOPER session, so that
// condition is PERMANENT: the refusal could never clear, waiting could never
// help, and the server's own derived gate — which would have allowed the bind,
// because the name is no longer live — was never reached, since the client
// returned first. A refusal that cannot be satisfied by doing the thing it
// implies is not a guard, it is a wall.
//
// Liveness is `Worker.hasLiveSession`: not ended AND driven inside the window,
// computed server-side by the same predicate the bind gate applies
// (cor:agt:020:11). It rides on WorkerFields, so reading it costs no round trip.
type liveness int

const (
	// liveUnknown — the working-state group was masked, i.e. the caller did not
	// pass the worker read gate. NOT a synonym for "not live": the server
	// declined to answer, and absence of evidence is not evidence of absence.
	liveUnknown liveness = iota
	// liveNo — provably not being driven. An OPEN session may still exist and
	// says nothing (that is #1114's whole point).
	liveNo
	// liveYes — provably being driven, in the derived sense: recently, not
	// necessarily this minute and never "somebody is at the keyboard".
	liveYes
)

// workerLiveness reads the derived answer off the worker row.
//
// Deliberately NOT a bool with a separate ok: every caller here has to treat
// unknown as its own case, and a `(bool, bool)` pair is exactly the shape that
// invites `if live` and silently collapses masked into false — which would
// refuse a caller the server would have admitted, on a fact it was not shown.
func workerLiveness(w gen.WorkerFields) liveness {
	if !workingStateVisible(w.HasLiveSession) {
		return liveUnknown
	}
	if *w.HasLiveSession {
		return liveYes
	}
	return liveNo
}

// tookOver renders liveness as the nullable `tookOver` key: a takeover happened
// iff the name was live, and stays UNKNOWN when liveness was masked.
func tookOver(live liveness) *bool {
	if live == liveUnknown {
		return nil
	}
	took := live == liveYes
	return &took
}

// drivenBy names the driver in a TAKEN refusal or a takeover note.
//
// The session row is NARRATION; the DECISION is workerLiveness above, and the
// two are separate reads. So a name the server calls live whose session list is
// unreadable — or whose row ended between the two reads — must still refuse,
// with the clause it can honestly fill rather than a nil deref.
//
// FOUR outcomes, because "no row" is not one situation (#553, coordinator
// ruling on cor:agt:020:03). An informed override is satisfied by telling the
// caller the truth INCLUDING THE LIMIT OF WHAT THEY CAN BE TOLD; proceeding as
// though nothing were there is the silence the clause forbids, and so is
// dressing a masked driver or a failed read up as an unidentifiable one.
//
// The masked case is not guessed, and it takes THREE conditions rather than the
// two that look sufficient. `hasLiveSession` is "not ended AND driven inside the
// window", so when it is true an unended row EXISTS; a read that answered and
// returned NOTHING AT ALL has not been shown that row. That inference only holds
// because the failed read is carved off first — which is why the `answered` case
// is tested before the liveness one, and why `--force` refuses outright rather
// than degrading into this branch.
//
// `last == nil` is the third condition and the one that is easy to drop, because
// the argument reads as complete without it. It is not: the two reads are
// separate, so the open session can END between them. That caller sees the
// worker's ENDED rows and no open one — `last != nil, active == nil` — and is
// fully permitted. Claiming a permissions limit there is a false statement about
// the reader, made from a race, and it is the same defect PR #504 shipped when
// it argued a nil holder meant unheld (review:a-tidy-argument-is-not-a-checked-one).
// A masked caller is scope-filtered out of the whole list, so seeing ANY row is
// evidence the gate is open — a probe rather than an argument about who can see
// what.
//
// "an unknown driver" is the server's own wording on the WORKER_TAKEN path,
// kept for the case it actually describes so the two refusals do not describe
// one situation two ways.
//
// The other two say "someone", not "a driver" (@copilot). Every return here is
// interpolated into BOTH "being driven by %s" and "taking over worker %s from
// %s", so a phrase naming its own subject reads as "being driven by a driver
// this CLI could not read" — the noun twice, and in the failed-read case the
// verb twice as well. The parenthetical stays parenthetical rather than
// becoming a dash: the refusal at the holdUnknownWhose site already spends two
// em-dashes on its own clauses, and a third would collide. The server's wording keeps its article because it is a
// quotation, not a phrasing choice: changing it would reintroduce the two
// vocabularies #552 removed.
func drivenBy(n sessionNarration, live liveness, describe func(*gen.TeamSessionFields) string) string {
	switch {
	case n.active != nil:
		return describe(n.active)
	case !n.answered:
		return "someone this CLI could not identify (the session list could not be read)"
	case live == liveYes && n.last == nil:
		return "someone you are not permitted to see"
	default:
		return "an unknown driver"
	}
}

func describeSession(s *gen.TeamSessionFields) string {
	who := "an unknown user"
	if s.UserId != nil && *s.UserId != "" {
		who = "user " + *s.UserId
	}
	parts := []string{who}
	if s.Tool != nil && *s.Tool != "" {
		parts = append(parts, "via "+*s.Tool)
	}
	if s.Host != nil && *s.Host != "" {
		parts = append(parts, "on "+*s.Host)
	}
	when := "since " + s.StartedAt
	if s.EndedAt != nil {
		when = "ended " + *s.EndedAt
	}
	return fmt.Sprintf("%s %s (session %s)", strings.Join(parts, " "), when, s.Id)
}

// checkExistingBinding refuses a second binding in one worktree only when the
// bound session may still be live. An ended or lapsed binding can be replaced
// by a plain start without ending its old session (#791).
//
// The live-binding guard remains necessary. Offering --force for a LIVE binding
// answers the wrong problem: it replaces the binding and relabels which worker
// gets blamed, while leaving two agents editing one
// index and one working tree. It is worse than neutral, because afterwards the
// second agent believes it is correctly bound — the one signal that something
// was off has been cleared.
//
// Scope, stated honestly because the message cannot: this catches a second
// BINDING. A second agent working UNBOUND in the same checkout does identical
// damage and nothing here fires. That is why hadron-docs#233 exists.
// Takes the FACTORY, not a client, and builds the client itself (PR #478
// review). Before #472 this guard ran before any client construction, so it
// answered for a signed-out caller too. Hoisting f.GraphQLClient() above it
// would have replaced the documented exit-5 conflict with an auth or config
// error — losing the safe worktree remedy at exactly the moment the caller
// cannot fix the situation any other way. A client that cannot be built is
// simply unknown liveness, which already leads with that remedy.
// The bool reports an open but lapsed binding, for a post-bind note. A false
// bool with no error means the old session had already ended.
func checkExistingBinding(ctx context.Context, f *cmdutil.Factory, existing *binding) (bool, error) {
	// This path can now ADMIT a bind, so it must not read an unrelated server's
	// colliding session id and treat its liveness as proof about the binding.
	if err := checkBindingServer(f, existing); err != nil {
		return false, err
	}
	const separate = "give this worker its own checkout:\n" +
		"    git worktree add -b <new-branch> ../<name>     # new branch\n" +
		"    git worktree add ../<name> <existing-branch>   # a branch that already exists\n" +
		"(-b is load-bearing: a bare fresh name fails, and a tag or sha gives a detached HEAD.)\n" +
		"Two agents in one worktree share an index and a working tree: whichever commits with `git add -A`\n" +
		"absorbs the other's in-flight edits, and Session.branch is captured once at bind and never revisited,\n" +
		"so the provenance record goes false with no signal. A merged PR stops tracing back to the work that\n" +
		"produced it — which is the whole reason the binding exists."

	// The guard needs the exact bound session's derived liveness. A different
	// session of the same Worker can be live while this binding has lapsed, so
	// Worker.hasLiveSession cannot answer this question. Keep the isLive selection
	// separate from GetTeamSession: an old server rejects an unknown field before
	// executing even the fields it does know.
	var resp *gen.GetBoundSessionLivenessResponse
	client, err := f.GraphQLClient()
	if err == nil {
		resp, err = gen.GetBoundSessionLiveness(ctx, client, existing.SessionID)
	}
	if api.IsGraphQLValidationFor(err, "isLive") {
		// Older servers can prove an ENDED binding inactive with the ordinary
		// query. An open row cannot prove liveness either way, so fail closed
		// with an unknown-state explanation rather than calling it live.
		legacy, legacyErr := gen.GetTeamSession(ctx, client, existing.SessionID)
		if legacyErr == nil && legacy != nil && legacy.Session != nil && legacy.Session.EndedAt != nil {
			return false, nil
		}
	}
	switch {
	case err != nil || resp == nil || resp.Session == nil:
		// Cannot tell. The caller can choose --force if they know this is an
		// abandoned binding, but an open row alone is never proof of that.
		return false, exitcode.Newf(exitcode.Conflict,
			"this worktree is already bound to worker %s (session %s), and whether that session is live could not be checked — %s\n"+
				"If you are certain the binding is abandoned, --force replaces it; it does NOT separate the working trees.",
			existing.WorkerName, existing.SessionID, separate)
	case resp.Session.IsLive:
		// LIVE. The worktree is the answer; --force is named only so the
		// reader knows it is the wrong tool here rather than wondering.
		return false, exitcode.Newf(exitcode.Conflict,
			"this worktree is already bound to worker %s (session %s, started %s and still live) — if another agent is working here, %s\n"+
				"`--force` replaces the binding WITHOUT separating the working trees; use it only to take over an abandoned binding.",
			existing.WorkerName, existing.SessionID, resp.Session.StartedAt, separate)
	default:
		// Ended or lapsed: a normal bind can replace the local pointer. The
		// bind then supersedes it server-side if it is the caller's own (#894).
		return resp.Session.EndedAt == nil, nil
	}
}

// holdVerdict is what the CLI can honestly say about whose name this is
// (cor:agt:020:09). It has four values rather than a bool because
// `heldByUserId` masks to null on deny, so "no hold visible" is NOT "unheld",
// and a failed identity read is NOT "held by somebody else" — the two
// unknowns fall on opposite sides and collapsing either one produces a
// confident wrong sentence (review:a-claim-must-not-outrun-its-evidence).
type holdVerdict int

const (
	// holdNoneVisible — no hold on the row. Either nobody holds the name or
	// the caller cannot see who does; the CLI must not assert which, so it
	// asserts nothing and lets the server be the gate.
	holdNoneVisible holdVerdict = iota
	// holdByMe — the caller's own name. TAKEN is forceable here, and only
	// here, because the driver deciding is the driver affected.
	holdByMe
	// holdByOther — provably somebody else's. --force cannot help.
	holdByOther
	// holdUnknownWhose — held, but this CLI could not read its own identity
	// to say by whom. Held is a FACT; whether it is yours is the open part.
	holdUnknownWhose
)

// classifyHold answers "whose name is this?" for a worker row, returning the
// holder as a human label alongside the verdict. Best-effort by construction:
// both reads it makes are decoration-or-classification, never gates, and a
// failure downgrades the verdict rather than failing the command.
func classifyHold(ctx context.Context, client graphql.Client, w gen.WorkerFields) (string, holdVerdict) {
	if w.HeldByUserId == nil {
		return "", holdNoneVisible
	}
	holder := describeHolder(ctx, client, *w.HeldByUserId)
	me, known := currentUserID(ctx, client)
	switch {
	case !known:
		return holder, holdUnknownWhose
	case me == *w.HeldByUserId:
		// me == "" is an App-key caller, which never equals a real user id —
		// correct, since per cor:agt:020:09 an App key holds nothing and so
		// is never the holder.
		return holder, holdByMe
	default:
		return holder, holdByOther
	}
}

// repoInAffinity reports whether repo is one of the affinity entries.
//
// Case-insensitive, because GitHub repository paths are: `Acme/Widgets` and
// `acme/widgets` are one repo, and treating them as two would fire a mismatch
// warning at somebody who typed their own repo correctly. That is the rule
// canonicalRepo already applies to every artifact ref, applied here too rather
// than invented separately — but WITHOUT its validation, since an affinity
// entry the server stored is not ours to reject and a --repo we cannot parse
// should silently not match rather than error out of a nudge.
func repoInAffinity(repo string, affinity []string) bool {
	want := strings.ToLower(strings.TrimSpace(repo))
	for _, r := range affinity {
		if strings.ToLower(strings.TrimSpace(r)) == want {
			return true
		}
	}
	return false
}

// warnRepoAffinity prints the #456 nudge when --repo sits outside the bound
// worker's role affinity. Best-effort and side-effect-free by construction:
// every uncertainty resolves to SILENCE, never to a warning and never to an
// error, because the one thing a soft signal must not do is cost somebody a
// session they legitimately started.
//
// Silent when:
//   - --repo was not passed (nothing to compare);
//   - the affinity is empty, which per the server's contract is the answer to
//     "no role", "role has no definition", "system memory unreadable" AND
//     "you may not read this field" alike — so a denied caller simply gets no
//     warning, which is the safe direction;
//   - the repo IS in the affinity, the ordinary case.
func warnRepoAffinity(ctx context.Context, f *cmdutil.Factory, client graphql.Client, w gen.WorkerFields, repo string) {
	if strings.TrimSpace(repo) == "" || len(w.Repos) == 0 || repoInAffinity(repo, w.Repos) {
		return
	}
	fmt.Fprintf(f.IOStreams.ErrOut, "! %s%s normally works in %s, but --repo is %s\n",
		w.Name, roleSuffix(w.Role), strings.Join(w.Repos, ", "), repo)
	// The suggestion is the part that makes this actionable rather than
	// merely correct, and it is deliberately only offered when it is
	// UNAMBIGUOUS: exactly one non-retired teammate claims this repo. Two
	// candidates and a guess would be worse than none, since the whole nudge
	// rests on the reader trusting it.
	//
	// Reached only on the mismatch path, so the roster read costs nothing in
	// the ordinary case; and its failure is swallowed, because a decoration
	// that cannot be computed must not turn into noise on a session that
	// started fine.
	if name := soleWorkerForRepo(ctx, client, w, repo); name != "" {
		fmt.Fprintf(f.IOStreams.ErrOut, "  bind %s if that is what you meant.\n", name)
	}
	fmt.Fprintf(f.IOStreams.ErrOut, "  `hadron team worker list` shows the roster. The session started; this is a nudge, not a refusal.\n")
}

// soleWorkerForRepo returns the name of the ONE non-retired worker in this
// App whose role claims repo, or "" when there is no such worker or more than
// one. Errors resolve to "" — see warnRepoAffinity on why silence is the only
// safe failure here.
// scanWorkerRoster, NOT a prompt-bearing read: the roster projection exists precisely to
// leave the resolved multi-KB boot briefing on the server (#459), and `repos`
// was added to it in this change FOR this lookup — then the first draft called
// the prompt-bearing scan anyway, which on a name-based start repeated a
// roster read `resolveWorker` had already done, briefings and all (PR #516
// review, Codex P2 + Copilot). Everything this needs — id, name, role, repos,
// retiredAt — is in the trimmed projection. (Since cli#1459 name resolution
// is a single worker(appRef:, ref:) read, not a scan.)
func soleWorkerForRepo(ctx context.Context, client graphql.Client, bound gen.WorkerFields, repo string) string {
	workers, err := scanWorkerRoster(ctx, client, bound.AppId)
	if err != nil {
		return ""
	}
	found := ""
	for _, cand := range workers {
		// Never suggest a retired worker: `session start` refuses one
		// outright (WORKER_RETIRED), so naming it would hand the reader a
		// remedy that cannot be run — the same defect the held refusal had
		// before #511.
		if cand.RetiredAt != nil || cand.Id == bound.Id || !repoInAffinity(repo, cand.Repos) {
			continue
		}
		if found != "" {
			return "" // ambiguous: name the mismatch, suggest nothing
		}
		found = cand.Name + roleSuffix(cand.Role)
	}
	return found
}

// heldRefusal is the WORKER_HELD refusal, in one place because two paths
// reach it — the pre-flight that reads the hold off the worker row, and the
// server's own refusal, which is the authority and also covers the race the
// pre-flight cannot close.
//
// The remedy is the load-bearing half. #492 recorded a driver meeting a
// refusal whose only advertised way forward was `--force`; the answer then was
// "the register holds a free name", and when the register went (#500) the
// refusal was left with no remedy at all. cor:agt:020:09 supplies the real
// one: cast your own worker. Naming the holder is what makes the other route —
// ask them to release — actionable rather than theoretical.
// A remedy is only a remedy if the caller can run it as written, so BOTH
// commands here name their App scope: `release` through an App-independent
// ref, and `cast`, which has no such spelling — a worker that does not exist
// yet cannot be addressed — through an explicit --app placeholder. The release
// ref is the server's worker id: it resolves with no App (a name resolves only
// within one, cor:agt:020:02), and unlike the name or the URN it never holds
// what the operator typed (cli#3114).
func heldRefusal(workerID, holder string, heldAt *string) error {
	who := holder
	if who == "" {
		// Reached when the server sent no heldByName and no heldBy, or when
		// the holder's user record is unreadable. The refusal still stands;
		// only the label is missing.
		who = "another person"
	}
	since := ""
	if heldAt != nil && *heldAt != "" {
		since = fmt.Sprintf(" since %s", *heldAt)
	}
	return exitcode.Newf(exitcode.Conflict,
		"the name (not shown) is held by %s%s — a HELD name is not a TAKEN one: no session ending, idle window, expiry or reap frees it, and --force does NOT apply (cor:agt:020:09). "+
			"Cast your own worker for the role (`hadron team worker cast --app <app> --name <n> --role <role>`), or ask the holder — or an App/org admin — to run `hadron team worker release %s`",
		who, since, workerID)
}

func newCmdSessionStart(f *cmdutil.Factory) *cobra.Command {
	var as, repo, branch, transcript, host, tool, model, teamMemory, reportsTo, launchGrantFlag, pick string
	var force bool
	var extra sessionStartInputs
	cmd := &cobra.Command{
		Use:   "start [--as <worker> | --launch-grant <grant> | --session <id>] [--transcript <path>] [--tool <t>] [--force]",
		Short: "Start a worker session: bind this worktree to a worker",
		Long: `Start a worker session: bind this worktree to a worker and print its briefing.

BEFORE YOU START:
  1. Sign in (` + "`hadron auth login`" + `, or HADRON_TOKEN) and work in a git worktree of
     your own — one worktree per worker (below). A worker that writes no code
     may use a plain directory of its own instead: the binding is cached in
     its .hadron-team/, and another worker's start there is refused.
  2. Ask the server whether this worktree is already bound:
     ` + "`hadron team session whoami --check`" + `.
       server: still open   you are already that worker, even after a
                context reset: keep the session (` + "`team worker get <name>`" + `
                re-prints the briefing); do not start again.
       server: ENDED   the binding outlived its session: an ordinary start
                (step 4) replaces it.
       no binding, but it answers from the server with your open session:
                OPEN is not LIVE, and this check does not tell them apart.
                Try a plain ` + "`start`" + `: it RESUMES that session if it is
                still live or you hold an unused resume claim (below). Exit 4
                (NOTHING_TO_RESUME) means it is open but lapsed. To keep that
                session, write a claim for it
                (` + "`session resume-claim --session <id>`" + `) and run the plain
                ` + "`start`" + ` again within 60 seconds. A DORMANT one (idle past
                the App's dormancy threshold, 90 days by default) refuses
                RESUME_REFUSED. ` + "`start --as <worker>`" + ` (no --force needed)
                instead starts a NEW session and ends the old one without a
                handoff.
       no binding and no open session (exit 4): go on.
     If the check cannot answer, do not assume the session ended and do not
     reach for --force: retry it.
  3. Pick a worker that EXISTS: ` + "`hadron team worker list --app <app>`" + `. If
     none fits, cast one first (` + "`hadron team worker cast --help`" + `).
  4. Start: ` + "`--as <worker> --tool <tool>`" + `, plus --repo owner/repo and --branch
     if you want ` + "`session log`" + ` to accept bare refs (a bare number, a sha, a branch name).
     Neither is guessed from git: omitted, nothing is recorded.

THREE DIFFERENT STARTS — pick one:
  first bind / ordinary start   start --as <worker>
  recover after a context reset start            (no --as: RESUMES a live one, below)
  take over a live session      start --as <worker> --force (TAKEN, below)

Additional new-session provenance can be supplied with --agent, --customer,
--family, --language, --parent-session, --previous-session, --plan, --pr-number
and --type. Omitted values are not sent; the server resolves references.
--description applies only to the no-worker resume mode: it sets the plan
when redemption starts a new session, never replaces an open session's plan.
--family also refreshes the family of a resumed open session.

The session is recorded server-side
(with the provenance fields: repo, branch, host, tool, transcript path,
model) and the binding is written under this worktree's git dir so
` + "`whoami`" + ` can recover it. The session binds the WORKER;
the server stamps the role-agent and the worker's App itself, so every
worker session is App-bound. On success the worker's resolved boot
briefing (its prompt) is printed — adopt it. The previous
stint's continuity record is delivered above the briefing: CURRENT includes its
handoff URN and prose; MISSING names the gap before showing any older
handoff as history; FIRST_STINT says there is no previous handoff. --json
adds continuity with the same status, handoff and previousSession fields.
Null continuity means unavailable, not "no handoff". Older servers that
predate the record still bind and omit the text quietly.

--as takes three spellings. The worker's NAME resolves within the team App,
from -m, the persistent --app flag, or the configured App context. Its URN
(` + "`hrn:worker:<root>:<app-slug>:<slug>`" + `) and its id need no App scope at all —
and the URN is tried FIRST, before any ambient App is even consulted, so it
is the spelling that still works when the App context is wrong, stale or
missing. Prefer it in anything scripted.

ONE WORKTREE PER WORKER. Do not drive two workers from one
checkout. Two agents there share an index and a working tree: whichever
commits with ` + "`git add -A`" + ` absorbs the other's in-flight edits, and
Session.branch is captured once here and never revisited, so a session
keeps reporting a branch it left hours ago. Both failures are silent, and
the one that matters is the provenance: a merged PR stops tracing back to
the work that produced it, which is the whole reason binding a worker
exists. Give each worker its own tree with
` + "`git worktree add -b <new-branch> ../<name>`" + ` (or a bare
<existing-branch> in place of -b) — the binding lives under the
worktree's own git dir, so linked worktrees are already independent.

TWO REFUSALS, AND ONLY ONE OF THEM IS FORCEABLE. Read
this before reaching for --force, because the flag answers exactly one of
them:

  HELD    whose name it is. A PERSON holds a name from the moment they
          bind it, and only an explicit ` + "`worker release`" + ` ends the hold —
          no session end, idle window, expiry or reap ever does. NOT
          forceable, by design: the person who would force is not the
          person who would lose, so consent cannot be given by the party
          doing the taking. The remedy is to CAST YOUR OWN WORKER for the
          role, or to ask the holder (or an App/org admin) to release it.
  TAKEN   a live worker session already exists. Forceable — because a
          hold means this is now only ever a question about your OWN
          name, so the driver deciding is the driver affected.

A worker with a LIVE session is taken: the takeover requires --force, and
the last driver and start time are shown (an informed override,
never silent).

Live is DERIVED, not stored: the server computes it
at read time from when the session was last driven, so a name whose
driver stopped stops being taken on its own. Nothing ends the session to
make that happen — it stays open until its driver's next bind of that
worker, so the CHANCE to write a handoff is still there for its driver to take. There is no handoff until somebody
writes one: leaving the row open preserves the opportunity the old
reaper foreclosed, not a record that does not exist.

So an OPEN session tells you nothing about whether the name is taken.
Liveness does — and it means DRIVEN RECENTLY, not that somebody is at the
keyboard: the window is generous. ` + "`worker list`'s" + ` LAST RECORDED ACTIVITY
column is where to read it, and binding a name whose session is open but
no longer live is NOT a takeover: it needs no --force.

A BIND ENDS YOUR OTHER OPEN SESSIONS ON THAT WORKER.
Every bind, plain or --force, ends the same person's other open sessions
on the worker, lapsed or live, without a handoff: their end reason is
superseded and the new session chains to the newest of them. Write the old
session's handoff first if you still can. Another person's session and an
App-key session are never ended by your bind.

WHEN LIVENESS IS NOT VISIBLE TO YOU, THE SERVER DECIDES. Liveness rides on
the worker's working-state fields, which are gated: a caller outside that
gate is shown null rather than an answer, and null is withheld, not "no".
This command does not refuse on it — it binds, and the server applies the
same rule atomically and refuses TAKEN or HELD if it must. In ` + "`--json`" + `
that case is ` + "`tookOver: null`" + `, distinct from ` + "`false`" + `.

When this worktree already has a binding, a plain start replaces an ended
or lapsed binding once the server confirms it is not live; --force
replaces a live one. Either way the rule above ends your old session. It
never separates two live agents working in one tree.

A LAUNCH THAT RECORDS ITS TRANSCRIPT. The host poller sets
HADRON_RECORD_TRANSCRIPT=claude or codex in the agent it launches. With it
set and no --transcript, a start (or its resume) records the file named by
that tool's own session id: Claude Code's
$CLAUDE_CONFIG_DIR/projects/<project>/<CLAUDE_CODE_SESSION_ID>.jsonl, or
Codex's rollout-…-<CODEX_THREAD_ID>.jsonl under $CODEX_HOME/sessions. Only
exactly one matching file is recorded, never the newest; otherwise one stderr
note, no transcript, and the bind goes on. ` + "`sync-model`" + ` reads that file.

A LAUNCHED AGENT binds with --launch-grant instead. The host poller
(` + "`team host run`" + `) hands the agent it starts
a single-use grant in HADRON_LAUNCH_GRANT, and this command reads it from
there when neither --launch-grant nor --as is given. The grant names the
worker, so --as is not needed with it; --as with --launch-grant has the
server check both name the same worker. A plain ` + "`start --as <worker>`" + ` ignores
the variable, so a spent grant left in the environment never gets in the
way of an ordinary bind later. When the host could not apply the run
settings its start named (for example a worker whose command is fixed), it
also sets HADRON_START_SETTINGS_APPLIED=false; with a grant, this command then
tells the server (startSettingsApplied: false) so the bind records none of
those settings as run, and it does not send --model either, since that may
name the model the start asked for. Any other value sends nothing. Redeem
it with the HOLDER's own token: an App key, the host's own included, never
redeems one (exit 8, LAUNCH_GRANT_INVALID, also for an unknown, expired or
used grant). A changed hold or a worker that is already live refuses the
bind and fails the start (exit 5, LAUNCH_REFUSED). --force never applies to
a launch: nothing overrides a refused one.

--reports-to optionally names the worker this worker reports to (name, URN or
id). The server sets it at bind; omit the flag to preserve the existing relation.
The relation lives on the worker and survives session changes.

Binding a worker CLAIMS its name for you. Casting one does not: a roster
staffed by a coordinator is unheld until each person binds their own, and
an APP-KEY session claims nothing at all (an App key is not a person and
holds nothing).

WITH NO WORKER NAMED AND NO GRANT, START RESUMES. It asks the server to
recover your worker, judged only by your own token: an unused resume claim
of yours (written by ` + "`session end --resume-claim`" + ` or
` + "`session resume-claim`" + ` before a context reset,
redeemable for 60 seconds) binds it, RESUMED to the open session or STARTED
as the worker's next one. With no claim, your one live worker session is
RESUMED. Either way the worktree binding is written and the briefing
printed, as for any bind. Several candidates bind nothing: they are listed,
exit 2, and --session <id> picks one. Nothing at all refuses
NOTHING_TO_RESUME (exit 4), and nothing is posted or recorded on your
behalf. A worktree with a binding file sends that worker as the expected
worker (needs server 0.48.0 or later; an older server refuses that
resume, exit 2, consuming nothing: use start --as <worker>): if nothing of
that worker's waits but another worker's claim or live session does, the
resume is refused (exit 5, RESUME_REFUSED, reason WORKER_MISMATCH) and
spends nothing: that worker's item
is untouched, no binding is written; run start in that worker's own worktree,
or start --as <worker>. Any other refused resume (exit 5, RESUME_REFUSED) has
spent its claim.
--tool, --host, --model, --transcript, --description and --family ride along.
--repo, --branch, --reports-to, -m, --force, --agent, --customer, --language,
--parent-session, --previous-session, --plan, --pr-number and --type do not
apply and are refused. A worktree still
bound to a live session refuses first, before any claim is spent, as does a
directory where git fails for any reason other than "not a git repository".
A plain (non-git) directory resumes and caches the binding in .hadron-team/.
A failure after the server answered never
ends the recovered session: run start again to pick it up.`,
		Example: `  # ordinary start, recording the repo and branch for ` + "`session log`" + `
  hadron team session start --as Iris --app acme.com:eng-team --tool claude-code \
      --repo acme/widgets --branch iris/work \
      --transcript ~/.claude/projects/x/transcript.jsonl

  # after a context reset, in a context with NO binding (a resume claim or
  # your one live session is recovered; nothing new is bound)
  hadron team session start --tool claude-code`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			// start judges an existing binding itself (checkExistingBinding:
			// an ended one is replaced), and it IS the rebind the #914 notice
			// recommends, so the notice would only repeat it.
			suppressEndedBindingCheck()
			if cmd.Flags().Changed("reports-to") && strings.TrimSpace(reportsTo) == "" {
				return exitcode.Newf(exitcode.Usage, "--reports-to must name a worker; omit it to preserve the relation")
			}
			// An EMPTY --as is not an absent one (#842): `--as "$W"` with W
			// unset must not fall through to a resume, which could bind a
			// different worker (your claim, or your one live session).
			if cmd.Flags().Changed("as") && strings.TrimSpace(as) == "" {
				return exitcode.Newf(exitcode.Usage, "--as must name a worker; omit it to resume (start with no worker named)")
			}
			grant, err := launchGrantFrom(cmd, launchGrantFlag, as)
			if err != nil {
				return err
			}
			if err := extra.validate(cmd, grant == "" && strings.TrimSpace(as) == ""); err != nil {
				return err
			}
			if grant == "" && strings.TrimSpace(as) == "" {
				// hadron-cli#842: no worker named and no grant is a RESUME.
				return runSessionResume(cmd, f, resumeFlags{
					pick: pick, tool: tool, host: host, model: model, transcript: transcript, transcriptGiven: cmd.Flags().Changed("transcript"), description: changedString1337(cmd, "description", extra.description), family: changedString1337(cmd, "family", extra.family), effort: extra.effortLevel(cmd),
				})
			}
			if cmd.Flags().Changed("session") {
				return exitcode.Newf(exitcode.Usage, "--session picks a candidate of a resume (start with no worker named); it does not apply with --as or a launch grant")
			}
			if grant != "" && force {
				return exitcode.Newf(exitcode.Usage, "--force does not apply to a launch grant: a refused launch is not overridable (cor:agt:070:08)")
			}
			existing, plainDir, err := readBindingForBind(ctx)
			if err != nil {
				return err
			}
			// A plain directory binds one worker (cli#1391, ruling 0230):
			// another worker's binding there refuses BEFORE anything else,
			// --force included — a takeover would end that worker's session
			// and then share its directory. A launch grant's worker is only
			// known after the bind; writeBinding's check under the lock
			// refuses that one, and the bind is rolled back below.
			if plainDir && existing != nil && strings.TrimSpace(as) != "" && !namesBoundWorker(existing, as) {
				return errDirectoryHeld(heldCachePath(), existing)
			}
			// The client opens early only for the plain-directory read below;
			// everywhere else it opens after the existing-binding check, as
			// before, so that refusal still comes ahead of a sign-in error.
			var client graphql.Client
			// The App scope for resolving a worker NAME: -m names the team
			// memory (its appId IS the team App), else the ambient --app /
			// configured context. A worker ID resolves without any of them.
			appScope := ""
			var appRefArg *string
			resolveScope := func() error {
				if teamMemory != "" {
					resolved, aerr := appForTeamMemory(ctx, client, cmdutil.CanonicalMemoryRef(teamMemory))
					if aerr != nil {
						return aerr
					}
					appScope = resolved
					// Passed through to startSession too: the server verifies it
					// matches the worker's App, so a `-m` naming another team's
					// memory fails loudly instead of silently binding elsewhere.
					appRefArg = &resolved
				} else if ambient, aerr := f.App(); aerr == nil && ambient != "" {
					appScope = ambient
				}
				return nil
			}
			var w gen.WorkerFields
			resolved := false
			// The name check above only refuses; a MATCH proves nothing, because
			// a worker name is App-scoped and a URN's last segment is only a
			// slug — "Iris" may resolve to another App's Iris (Gizelle's LOCAL
			// F1 on #1968). So in a plain directory the decision is the
			// RESOLVED worker's id against the cached one, taken with reads
			// only, before --force ends the cached session and before any
			// start. A cache with no worker id cannot prove sameness: refused.
			if plainDir && existing != nil && strings.TrimSpace(as) != "" {
				if client, err = f.GraphQLClient(); err != nil {
					return err
				}
				if err := resolveScope(); err != nil {
					return err
				}
				if w, err = resolveWorker(ctx, client, appScope, as); err != nil {
					return err
				}
				resolved = true
				if existing.WorkerID == "" || w.Id != existing.WorkerID {
					return errDirectoryHeld(heldCachePath(), existing)
				}
			}
			var lapsedBinding bool
			if existing != nil && !force {
				lapsedBinding, err = checkExistingBinding(ctx, f, existing)
				if err != nil {
					return err
				}
			}
			if client == nil {
				if client, err = f.GraphQLClient(); err != nil {
					return err
				}
			}
			userLabel := sessionUserLabeller(ctx, client)
			// --force over an existing binding: best-effort end the session it
			// names before replacing it, so the overwritten binding does not
			// leave a session open. Since hadron-server#1114 there is no
			// backstop at all — nothing expires it, ever — so this end is
			// the ONLY thing that closes it, not merely the faster of two
			// routes. Do not read it as an optimisation. Best-effort
			// because that session may already be ended — or live on another
			// server, which `session end`'s server guard would catch but a
			// takeover deliberately steamrolls.
			if existing != nil && force {
				// No handoff: this ends SOMEBODY ELSE'S abandoned session, and a
				// continuity record is the departing driver's account of their
				// own work. Composing one on their behalf would put words in
				// the worker's handoff sequence that nobody wrote.
				if _, endErr := gen.EndTeamSession(ctx, client, existing.SessionID, nil, nil); endErr != nil {
					fmt.Fprintf(f.IOStreams.ErrOut, "note: could not end previously bound session %s (%v) — if it is still active, end it manually\n", existing.SessionID, endErr)
				} else {
					fmt.Fprintf(f.IOStreams.ErrOut, "previously bound session %s is ended\n", existing.SessionID)
					fmt.Fprintln(f.IOStreams.ErrOut, "the old session is ended without a handoff from this command; any handoff it already saved is kept")
				}
			}
			live := liveNo
			if !resolved {
				if err := resolveScope(); err != nil {
					return err
				}
				if strings.TrimSpace(as) != "" {
					w, err = resolveWorker(ctx, client, appScope, as)
					if err != nil {
						return err
					}
				}
			}
			if w.Id != "" && w.RetiredAt != nil {
				return exitcode.Newf(exitcode.Usage,
					"worker %s retired %s — a retired worker takes no new sessions (cast a new worker for the role)", w.Name, *w.RetiredAt)
			}
			// A launch skips the pre-flight below: the server decides a launched
			// bind atomically (LAUNCH_REFUSED for a changed hold or a live
			// worker), and there is no takeover to inform since --force is
			// refused with a grant.
			if grant == "" {
				describe := sessionDescriber(userLabel)
				// LIVENESS FIRST, because it is what decides whether the read below
				// is narration or the decision — and it costs nothing, being a field
				// on the worker row already in hand.
				live = workerLiveness(w)
				// NARRATION, so it degrades — except where the narration IS the
				// decision (#553, coordinator ruling).
				//
				// #552 demoted this read: the TAKEN gate is `workerLiveness` above.
				// A read the command no longer depends on must not be able to fail
				// the command — that refuses a caller who can see the worker but not
				// its session list, by a dependency that was removed, which is #550
				// in a different costume.
				//
				// The exception is a bind that MAY DISPLACE SOMEBODY, because
				// cor:agt:020:03 makes the override informed or nothing: a takeover
				// that cannot see who it displaces has nothing left to be informed
				// by. This is the ONE thing here that is allowed to be fatal.
				//
				// It is gated on `live != liveNo` and NOT on `force` alone — the
				// distinction @codex and @copilot both caught, and @codex's reason
				// is the one that makes it urgent. **--force is not only a takeover
				// flag**: it also explicitly replaces an abandoned local worktree
				// binding, and that path has ALREADY ENDED the previous session by
				// the time it arrives here. Aborting on a narration blip therefore
				// leaves the old session ended and the local binding intact. A plain
				// start can replace an ended binding since #791, but the forced path
				// must still avoid turning a best-effort narration read into a bind
				// refusal.
				//
				// `liveNo` and not `liveYes` is the direction, because degrading
				// needs POSITIVE evidence that nobody is displaced. `liveUnknown`
				// means the server declined to say, and "it did not tell me somebody
				// is there" is not "nobody is there".
				//
				// BOTH conditions, and the `force` half is not redundant: a bind
				// WITHOUT --force against a live name is about to refuse anyway, with
				// exit 5 and a sentence naming liveness. Turning that into a
				// transport error would replace an answer about the worker with an
				// answer about the network — the mirror of the defect above, and the
				// shape #556 already fixed once by hoisting a guard above the client.
				narr, aerr := workerActivity(ctx, client, w.Id)
				if aerr != nil {
					if force && live != liveNo {
						// Preserve the mapped code — a gateway 5xx must still exit
						// 7, not collapse to a generic 1 because we added a
						// sentence. The bind is refused, not attempted.
						return exitcode.New(exitcode.FromError(aerr), fmt.Errorf(
							"could not read who is driving worker %s, so --force cannot say whom it takes over from (cor:agt:020:03). Retry: %w",
							w.Name, aerr))
					}
					// No claim about what happens next: this note is printed on
					// paths that go on to refuse as well as ones that bind, so
					// promising that the server decides would be false on the first
					// (@copilot).
					fmt.Fprintf(f.IOStreams.ErrOut, "note: could not read %s's session detail (%v) — continuing; the bind does not depend on it\n", w.Name, aerr)
				}
				last, active := narr.last, narr.active
				// TAKEN is DERIVED liveness, never an open session row (#550).
				//
				// MASKED DEFERS TO THE SERVER, deliberately, and this is the one
				// place that decides it. A caller outside the worker read gate is
				// not shown liveness; refusing them on that absence would refuse
				// somebody the server would have admitted, and would make --force
				// the routine path for everyone outside the gate — which is how an
				// override stops meaning anything. The bind that follows is not
				// unguarded: startSession applies this same predicate atomically
				// and refuses WORKER_TAKEN / WORKER_HELD, whose extensions payloads
				// this command already renders below. So the loosening costs one
				// round trip on the refusal path and gives up no safety.
				// (Decision: Holger, 2026-09-03.)
				if live == liveYes && !force {
					// --force is the remedy for a TAKEN worker, and cor:agt:020:09
					// says TAKEN is only ever a question about your OWN name: the
					// driver deciding is the driver affected. When the name is HELD
					// by somebody else the server refuses WORKER_HELD *before* it
					// weighs liveness at all, and no --force gets past it — so
					// offering the flag here would send the driver at the one door
					// the spec says is locked. That is #487's conflation arriving as
					// advice rather than as vocabulary.
					//
					// This classification stays INSIDE the liveness gate on purpose,
					// which #550 asked about. HELD and TAKEN are independent
					// (cor:agt:020:09) and the server checks HELD first — but the
					// server is also the authority on it, and the WORKER_HELD branch
					// below renders the SAME refusal from its extensions. So a hold
					// on a name that is not live already reaches the identical
					// sentence one round trip later, while hoisting this out would
					// spend two extra reads (holder + identity) on every ordinary
					// bind — every one of which holds its own name. What the
					// pre-flight buys is message quality on the path that was going
					// to refuse anyway; it is not, and must not become, the gate.
					switch holder, verdict := classifyHold(ctx, client, w); verdict {
					case holdByOther:
						return heldRefusal(w.Id, holder, w.HeldAt)
					case holdUnknownWhose:
						return exitcode.Newf(exitcode.Conflict,
							"the worker (the ref given is not shown) is live — being driven by %s — and the name is held by %s: this CLI could not read your own identity to tell whether that is you. If it is, --force takes over; if it is not, nothing does: a held name is not forceable, and the remedy is to cast your own worker (cor:agt:020:09)",
							drivenBy(narr, live, describe), holder)
					}
					// "clears on its own", NOT "nothing frees it by waiting"
					// (@codex, P2). The first draft said the second, which is the
					// pre-#1114 conclusion about an OPEN session row attached to
					// LIVENESS, where the opposite holds: liveness is derived from
					// recent driving, so it lapses when the driver stops. Waiting is
					// a real remedy here and the sentence sent readers at --force
					// instead. #550's own defect, in the message announcing the fix.
					return exitcode.Newf(exitcode.Conflict,
						"the worker (the ref given is not shown) is live — being driven by %s. Live means DRIVEN RECENTLY (the server derives it; an open session row is not it), so it lapses on its own once nobody is driving; --force takes over now",
						drivenBy(narr, live, describe))
				}
				// Under --force a LIVE worker is classified too (#1859): the takeover
				// line below is a claim that --force is about to take the name from
				// its driver, and when the name is HELD by somebody else that claim
				// is false — a HELD name is not forceable (cor:agt:020:09), and the
				// server refuses WORKER_HELD before it weighs liveness. Gated on
				// live == liveYes, NOT on --force alone: --force also means "replace
				// a local binding", and a name that is not live never reaches the
				// takeover line, so it must not pay the two extra reads (holder +
				// identity). The server stays the gate; this only keeps the CLI from
				// narrating a takeover it cannot make.
				forceHeldBy := ""
				if live == liveYes && force {
					switch holder, verdict := classifyHold(ctx, client, w); verdict {
					case holdByOther:
						return heldRefusal(w.Id, holder, w.HeldAt)
					case holdUnknownWhose:
						// Could not tell whether the hold is the caller's: refusing
						// would block a legitimate self-takeover whenever the
						// identity read blips, so say what is known and let the
						// server decide (plan ruling R2).
						forceHeldBy = holder
					}
				}
				switch {
				case live == liveYes && forceHeldBy != "":
					fmt.Fprintf(f.IOStreams.ErrOut, "worker %s is live — being driven by %s — and the name is held by %s; this CLI could not read your own identity to tell whether that is you, so the server decides: it takes over if the hold is yours and refuses if it is not (a held name is not forceable, cor:agt:020:09)\n", w.Name, drivenBy(narr, live, describe), forceHeldBy)
				case live == liveYes:
					// Reached only under --force: the gate above refuses otherwise.
					fmt.Fprintf(f.IOStreams.ErrOut, "taking over worker %s from %s\n", w.Name, drivenBy(narr, live, describe))
				case live == liveNo && active != nil:
					// The ordinary post-#1114 shape, and worth naming rather than
					// calling a takeover: the name is free, and the open row is
					// somebody's unfinished stint. Binding takes nothing from another
					// driver, but the server supersedes the SAME person's other open
					// sessions on the worker at bind (hadron-server#1617 C, #894).
					// This response cannot show whether the row is the caller's, and
					// the bind has not happened yet, so the line names both outcomes
					// and claims neither as done.
					fmt.Fprintf(f.IOStreams.ErrOut, "worker %s is not live; an earlier session is open (%s). A successful bind supersedes it if it is your own (it then takes no handoff); another driver's session is left open for them\n", w.Name, describe(active))
				case active != nil:
					// live == liveUnknown. State the row, claim nothing about it:
					// "not live" would be a fact the server declined to show us.
					fmt.Fprintf(f.IOStreams.ErrOut, "worker %s has an open session (%s); whether the name is live is not visible to you, so the server decides at bind\n", w.Name, describe(active))
				case last != nil:
					// Informational, not a conflict: the last stint ended.
					fmt.Fprintf(f.IOStreams.ErrOut, "worker %s was last driven by %s\n", w.Name, describe(last))
				}
			}
			if host == "" {
				host, _ = os.Hostname()
			}
			// hadron-cli#3523: report only a full model id, and never the
			// start's requested model when the host could not apply it. Judged
			// here, after every local refusal above, so those refusals never
			// print the note.
			model = bindModel(f.IOStreams.ErrOut, model, startSettingsNotApplied(grant, os.Getenv(hostpoller.StartSettingsAppliedEnvVar)) != nil)
			transcript = bindTranscript(f.IOStreams.ErrOut, transcript, cmd.Flags().Changed("transcript"))
			input := &gen.SessionInput{
				Id:          newSessionID(),
				ReportsTo:   optStr(reportsTo),
				WorkerRef:   optStr(w.Id),
				AppRef:      appRefArg,
				LaunchGrant: optStr(grant),
				// #2209: the host's "settings not applied", only with a grant.
				StartSettingsApplied: startSettingsNotApplied(grant, os.Getenv(hostpoller.StartSettingsAppliedEnvVar)),
				Repo:                 optStr(repo),
				Branch:               optStr(branch),
				Host:                 optStr(host),
				Tool:                 optStr(tool),
				TranscriptPath:       optStr(transcript),
				LlmModel:             optStr(model),
			}
			// #940/#432: the server refuses a taken worker atomically
			// (WORKER_TAKEN) unless force rides along — the activity check
			// above is the friendly pre-flight, this is the race-safe gate.
			// Sent only on --force so the override stays explicit.
			//
			// AND only when the client has NOT proved the name free (@codex P1
			// on #558). --force is not only a takeover flag — it also replaces
			// an abandoned worktree binding — so forwarding it on a `liveNo`
			// read waives the server's atomic gate for a caller who was told
			// there is nothing to waive. If somebody binds in the window
			// between the worker read and this call, that waiver takes the name
			// out from under a driver who arrived AFTER our evidence, silently
			// and without naming them: the exact silence cor:agt:020:03
			// forbids, reached by a flag the user passed for another purpose.
			//
			// Withholding it costs a round trip in that race and buys the
			// informed path: the server refuses WORKER_TAKEN, this command
			// renders it WITH the driver from the extensions payload, and the
			// retry with --force is then an override that knows whom it
			// displaces. `liveUnknown` still forwards, because a masked caller
			// has no evidence either way and refusing them the override is
			// #550's mistake.
			if force && live != liveNo {
				input.Force = &force
			}
			extra.apply(cmd, input)
			resp, err := gen.StartTeamSession(ctx, client, input)
			if err != nil {
				// The race the pre-flight can't close: the worker was free a
				// moment ago and another driver bound it first. Render the
				// refusal from the WORKER_TAKEN EXTENSIONS payload (#940 —
				// the documented contract; the message narration is not),
				// with the override the pre-flight refusal already offers.
				// HELD is checked first because the server raises it first
				// (and harder): a name held by another person refuses every
				// binder but its holder, force or not. Rendering it as a
				// takeover would be the exact misdirection this branch exists
				// to remove.
				if detail, held := api.WorkerHeldDetail(err); held {
					return heldRefusal(w.Id, detail.Holder(), optStr(detail.HeldAt))
				}
				if detail, taken := api.WorkerTakenDetail(err); taken {
					who := detail.LastDriver
					if who == "" {
						who = "an unknown driver"
					} else {
						// Older providers may send a handle rather than an id here;
						// the same best-effort lookup preserves that raw ref on refusal.
						who = userLabel(&who)
					}
					seen := detail.LastSeenAt
					if seen == "" {
						seen = "unknown"
					}
					// The server's TAKEN refusal, and it must say what the
					// client's says (@codex, P2). It explained itself by the
					// session being OPEN — the conflation this change removes —
					// and #550 made this path NEWLY REACHABLE, since a masked
					// liveness now defers here rather than refusing above. So
					// the one wording left teaching open-equals-taken would have
					// been the one a caller outside the read gate always gets.
					//
					// Round 6 of #549 in miniature: one explanation in two
					// places, edited in one.
					return exitcode.Newf(exitcode.Conflict,
						"the worker (the ref given is not shown) is live — being driven by %s, last seen %s (worker session %s). Live means DRIVEN RECENTLY, derived server-side, not merely a session left open; it lapses on its own once nobody is driving. --force takes over now (informed override, cor:agt:020:03)",
						who, seen, detail.SessionID)
				}
				return api.MapError(err)
			}
			if resp.StartSession == nil {
				return exitcode.Newf(exitcode.Error, "server returned no session")
			}
			s := resp.StartSession.TeamSessionFields
			// Which worker read the briefing comes from: a launch reads the
			// worker AFTER the bind (below), which is already post-bind.
			readAfterBind := false
			if grant != "" && w.Id == "" {
				readAfterBind = true
				// The grant named the worker: read it now, for the binding and
				// the briefing. Without it this worktree cannot end the session
				// it just bound, so a failed read rolls the bind back, as a
				// failed binding write does below.
				w, err = launchedWorker(ctx, client, s)
				if err != nil {
					if _, endErr := gen.EndTeamSession(ctx, client, s.Id, nil, nil); endErr != nil {
						return fmt.Errorf("%w; additionally, rolling back launched session %s failed (%v) — end it with `hadron team session end --session %s`", err, s.Id, endErr, s.Id)
					}
					return fmt.Errorf("%w (launched session %s was rolled back)", err, s.Id)
				}
			}
			if !readAfterBind {
				// cli#947: w was read BEFORE the bind, so its prompt was rendered
				// while the previous session was the newest open one. Print the
				// bind response's rendering instead. Only a NULL falls back: an
				// empty prompt is a real answer. The bind is never repeated.
				if bw := resp.StartSession.BoundWorker; bw != nil && bw.Prompt != nil {
					w.Prompt = bw.Prompt
				} else {
					fmt.Fprintf(f.IOStreams.ErrOut, "note: the briefing below was read before this bind and may show the previous session's model; `hadron team worker get %s` shows the current one\n", w.Name)
				}
			}
			server, _ := f.Server()
			teamMem := ""
			if teamMemory != "" {
				teamMem = cmdutil.CanonicalMemoryRef(teamMemory)
			}
			// #399: the binding records the worker's App — the worklog home.
			// The worklog surface is App-addressed, so `session log` and the
			// provenance query need no -m at all; the old "no worklog home"
			// warning is gone because the condition it warned about is gone.
			path, err := writeBinding(ctx, &binding{
				AppBound:   true, // a worker session is always App-bound (cor:agt:020:03)
				SessionID:  s.Id,
				WorkerID:   w.Id,
				WorkerName: w.Name,
				WorkerRole: strOrEmpty(w.Role),
				AgentID:    w.AgentId,
				AppID:      w.AppId,
				Server:     server,
				StartedAt:  s.StartedAt,
				TeamMemory: teamMem,
				Tool:       tool,
				Repo:       repo,
				Model:      model,
			})
			if err != nil {
				// The server session already exists; without a binding this
				// worktree cannot end it, and since hadron-server#1114
				// nothing else will — it would stay open indefinitely, with
				// its handoff unwritable. Compensating here is mandatory,
				// not tidy.
				if _, endErr := gen.EndTeamSession(ctx, client, s.Id, nil, nil); endErr != nil {
					return fmt.Errorf("%w; additionally, rolling back session %s failed (%v) — end it with `hadron team session end --session %s`", err, s.Id, endErr, s.Id)
				}
				// NOT "is not held": ending a session never clears a hold
				// (cor:agt:020:09), so the rollback frees the SESSION and
				// leaves any name this bind claimed.
				//
				// CONDITIONAL, though, and that is the second correction here:
				// only a PERSON's bind claims a name — an App key holds nothing
				// — and this error path has no cheap way to know which
				// credential it ran under. Asserting "HELD by you" would send an
				// App-key caller to release a name it never took, which for
				// somebody else's hold is a force-release with a chat post.
				// Naming the condition costs one clause and cannot misdirect
				// (PR #504 review, twice).
				// DISCLOSE, do not prescribe — the third revision of this
				// sentence, and each earlier one was confidently wrong:
				//
				//   1. "worker %s is not held"      — ending a session never
				//      clears a hold, so this stranded one silently.
				//   2. "%s is now HELD by you, run worker release" — an App key
				//      claims no hold, so that sent it to release somebody
				//      else's name (a force-release, with a chat post).
				//   3. still prescribing release — but a person who ALREADY
				//      held this name and bound a second session acquired
				//      nothing new here, and releasing would discard the hold
				//      they had all along, handing the worker's memory and
				//      history to whoever takes the name next.
				//
				// This path cannot tell which of the three it is in without
				// reads it has no business making while reporting a failure. So
				// it states what is certain — the SESSION is gone, a hold is
				// not — and leaves the remedy to a caller who knows.
				return fmt.Errorf("%w (session %s was rolled back. Ending a session never clears a name HOLD, "+
					"so if this bind claimed one it is still yours — `hadron team worker get %s` shows the "+
					"current holder, and `worker release` gives the name up if that is what you want.)",
					err, s.Id, w.Name)
			}
			return finishBind(cmd, f, client, s, w, path, lapsedBinding, existing, live, repo, nil, tool)
		},
	}
	extra.flags(cmd)
	cmd.Flags().StringVar(&as, "as", "", "worker to drive: its URN or id (no App scope needed), or its name within the team App; omit it (and any launch grant) to resume")
	cmd.Flags().StringVar(&launchGrantFlag, "launch-grant", "", "single-use launch grant from the host poller (default: $"+launchGrantEnv+"); binds the worker it names")
	// LIVE, not "active": the gate is derived liveness, and an ACTIVE session
	// is precisely the thing that no longer decides it (#550). Readers scan
	// labels, so a corrected paragraph over a stale one-liner is the miss this
	// repo's review:sweep-the-subject-not-the-removed-rule was written for.
	cmd.Flags().BoolVar(&force, "force", false, "take over a worker with a LIVE session (never a name HELD by someone else); also replaces this worktree's binding, ending its session first (best-effort)")
	cmd.Flags().StringVar(&repo, "repo", "", "repository the session works on, e.g. owner/repo")
	cmd.Flags().StringVar(&branch, "branch", "", "branch the session works on")
	cmd.Flags().StringVar(&transcript, "transcript", "", "path of the driving tool's transcript on this host")
	cmd.Flags().StringVar(&host, "host", "", "machine identifier (defaults to this hostname)")
	cmd.Flags().StringVar(&tool, "tool", "", "driving tool, e.g. claude-code or codex")
	cmd.Flags().StringVar(&model, "model", "", "full model id driving the session, e.g. claude-opus-5-5; an alias such as sonnet is not reported")
	cmd.Flags().StringVar(&reportsTo, "reports-to", "", "worker to report to at bind (name, URN or id); omit to preserve")
	cmd.Flags().StringVarP(&teamMemory, "memory", "m", "", "explicit team memory (optional: the worker's App is recorded as the worklog home; -m also cross-checks the App at start)")
	cmd.Flags().StringVar(&pick, "session", "", "resume only: pick this candidate (a session id a resume listed)")
	return cmd
}

// finishBind is everything a bind does once the server has bound a session
// and the worktree binding is written: the continuity read, the receipt, the
// briefing and the repo nudge. `session start --as`, a launch grant and a
// resume (hadron-cli#842) all end here, so a recovered worker is briefed
// exactly as a bound one is. resumeOutcome is nil except on a resume.
func finishBind(cmd *cobra.Command, f *cmdutil.Factory, client graphql.Client, s gen.TeamSessionFields, w gen.WorkerFields,
	path string, lapsedBinding bool, existing *binding, live liveness, repo string, resumeOutcome *string, tool string) error {
	ctx := cmd.Context()
	// Read the handoff AFTER the bind. With --force, ending the old
	// worktree session above may be the event that makes its handoff
	// MISSING, so a pre-bind worker projection could be stale. Keep this
	// in a separate operation: older servers reject an unknown
	// Worker.continuity field at document validation time, and must not
	// lose the ordinary worker lookup or the successful bind (#790).
	var continuity *sessionStartContinuity
	continuityResp, continuityErr := gen.GetWorkerContinuity(ctx, client, w.Id)
	switch {
	case continuityErr == nil && continuityResp.Worker != nil:
		continuity = sessionStartContinuityDTO(continuityResp.Worker.Continuity)
	case continuityErr == nil:
		fmt.Fprintln(f.IOStreams.ErrOut, "note: worker continuity was unavailable after bind")
	case api.IsGraphQLValidationFor(continuityErr, "continuity"):
		// An older server has no field. The bind already succeeded;
		// omitting this optional projection is its compatibility path.
	default:
		fmt.Fprintf(f.IOStreams.ErrOut, "note: could not read worker continuity after bind (%v)\n", api.MapError(continuityErr))
	}
	if lapsedBinding {
		fmt.Fprintf(f.IOStreams.ErrOut, "note: replaced lapsed local binding for session %s; if it was your own session on this worker, the server superseded it with this bind (no handoff possible now), otherwise it stays open for its driver\n", existing.SessionID)
	}
	result := struct {
		Session sessionDTO `json:"session"`
		// sessionStartWorker, not workerDTO: this response is built from
		// the PRE-mutation read, so the fields the bind itself changes
		// are omitted rather than reported stale. See its doc.
		Worker      sessionStartWorker `json:"worker"`
		BindingPath string             `json:"bindingPath"`
		// Null means unavailable (old server, masked read, or read
		// failure), never "no handoff". FIRST_STINT/MISSING carry that
		// distinction explicitly when the server supports it.
		Continuity *sessionStartContinuity `json:"continuity"`
		// TookOver: did this bind displace a driver?
		//
		// NULLABLE since #550, for the reason releaseResultDTO's
		// WasHeld and Forced are: the answer can be WITHHELD. It is
		// derived liveness — true when the name was live and --force
		// took it, false when it provably was not live, and NULL when
		// the working-state group was masked, where the CLI cannot
		// tell and `false` would be a claim with no evidence behind it.
		//
		// It used to be `active != nil` — an OPEN session row — which
		// since hadron-server#1114 answers a different question:
		// nothing ends an abandoned session, so binding over one
		// displaces nobody while this reported a takeover anyway. Same
		// wrong fact as the refusal, in the --json contract.
		//
		// `null` degrades where `false` did: falsy in jq and in JS, and
		// a Go consumer decoding into a plain `bool` is unaffected —
		// MEASURED, since @copilot read it the other way. Go's
		// encoding/json treats null as "not present": it produces no
		// error and LEAVES THE VALUE UNCHANGED, so a freshly-decoded
		// struct reads the zero value, false. (A type mismatch does
		// error — `"yes"` into a bool fails — so the null case is a
		// defined no-op, not a swallowed error.)
		TookOver *bool `json:"tookOver"`
		// ResumeOutcome (hadron-cli#842): RESUMED or STARTED when this bind
		// redeemed a resume claim or the caller's one live session (start
		// with no worker named), null on an ordinary or launched bind.
		ResumeOutcome *string `json:"resumeOutcome"`
	}{sessionDTOFromFields(s, &w.Name), sessionStartWorkerDTO(w), path, continuity, tookOver(live), resumeOutcome}
	if err := output.Write(f.IOStreams, f.JSON, result, func(out io.Writer) error {
		verb := "started session"
		switch {
		case resumeOutcome != nil && *resumeOutcome == string(gen.ResumeOutcomeResumed):
			verb = "resumed session"
		case resumeOutcome != nil:
			verb = "started the next session"
		}
		if _, err := fmt.Fprintf(out, "✓ %s %s as %s%s\n  binding: %s\n", verb, s.Id, w.Name, roleSuffix(w.Role), path); err != nil {
			return err
		}
		// The worker's portal link, at the bind (#510, beyond that
		// issue's literal list of worker get/list — say so and it comes
		// out). Two reasons it belongs here more than anywhere:
		//
		// PARITY: hadron_start_session already returns this line, so a
		// desktop-track worker is handed its link at bind and a CLI
		// one was not — the same surface, two answers.
		//
		// ADJACENCY: the boot briefing printed immediately below tells
		// this worker to sign whatever it publishes with a CLICKABLE
		// URN (hadron-server#1008). This is the one place where that
		// instruction and the string it needs are on the same screen,
		// which is what lets the briefing's "the ONE portal link you
		// may construct yourself" carve-out be retired.
		//
		// Absent stays absent, as everywhere else (cor:api:230:01).
		if w.PortalUrl != nil && *w.PortalUrl != "" {
			if _, err := fmt.Fprintf(out, "  URL: %s\n", *w.PortalUrl); err != nil {
				return err
			}
		}
		if continuity != nil {
			if err := renderSessionStartContinuity(out, continuity); err != nil {
				return err
			}
		}
		// The resolved boot briefing (template bound + override) is
		// what the driver adopts — print it where they will see it.
		if w.Prompt != nil && *w.Prompt != "" {
			if _, err := fmt.Fprintf(out, "\n%s\n", *w.Prompt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	// #456 — the role/repo mismatch nudge, and its PLACEMENT is the
	// feature. The bind receipt has always printed the role
	// (`roleSuffix`), so the information was never missing; it is
	// missable, because the several-hundred-word boot briefing prints
	// directly after it and pushes it off screen. A warning emitted
	// before the briefing would land in exactly the spot the issue
	// exists because nobody reads, which is why this sits AFTER
	// output.Write rather than inside its callback.
	//
	// stderr, not stdout: it is a nudge about the invocation rather
	// than part of the session record, so it must not enter a --json
	// consumer's parse. It still prints under --json for the same
	// reason — a wrong binding is worth telling an agent about too, and
	// stderr is not the JSON channel.
	//
	// WARN, NEVER REFUSE (cor:agt:020 / the server's own SDL note):
	// cross-repo work is legitimate — a coordinator does it by
	// definition and sibling repos share code — so the exit code is
	// untouched, the session is already started and the binding
	// already written by the time this runs.
	warnRepoAffinity(cmd.Context(), f, client, w, repo)
	warnNoTool(f, tool)
	return nil
}

// warnNoTool says, at the bind, that the binding records no tool (cli#960).
// `session log` sends the binding's tool and the server refuses a work-log row
// without one, so a worker that omitted --tool used to find out late, while
// recording a PR or merge. `tool` is the EFFECTIVE value the binding was
// written with — for a resume that is the session's recorded tool, or the
// flag only when the session lacks one — never the bare flag, so a known-tool
// resume stays quiet when this invocation omits --tool.
//
// stderr only (a nudge, not session data: --json stdout is unchanged), a
// WARNING never a refusal (the session is bound and nothing is retried,
// overwritten or ended), and it prints neither the transcript path nor any
// credential. It does not guess a tool. The repair it names for an
// already-live session is cli#2940's: the first `session log --tool <name>`
// fills the binding and later milestones reuse the fill — a promise that
// holds wherever a worklog row is written (this App's worklog, or a team
// memory / -m on a binding that records one); a binding that writes no
// worklog row at all has nothing to label and refuses --tool.
func warnNoTool(f *cmdutil.Factory, tool string) {
	if strings.TrimSpace(tool) != "" {
		return
	}
	_, _ = fmt.Fprintln(f.IOStreams.ErrOut, "warning: this binding has no tool recorded, so `hadron team session log` will ask for one. "+
		"The first `hadron team session log --tool <name>` fills this binding and later milestones reuse it "+
		"(a provenance label, never authorization), or pass --tool when you start a session that will log work. "+
		"On a binding that writes no worklog row (no App and no team memory recorded) there is nothing to label and --tool is refused. "+
		"This session is already bound and was left unchanged.")
}

// whoamiDTO is the stable --json shape of `session whoami`.
//
// The embedded *binding keeps every key the worktree branch already emitted —
// this command's contract predates the server fallback and agents read
// `sessionId` off it. The two additions are additive by construction:
//
//   - Source says WHICH mechanism answered ("worktree" | "server"), because
//     after #623 the same payload can come from two places and a caller that
//     cares whether its answer survived a lost directory must be able to ask.
//   - Candidates is the server branch's full list. It is []sessionDTO{} and
//     never null on the worktree branch, so a consumer can iterate it blind.
//
// On the server branch the embedded binding is SYNTHESIZED from the session,
// and only when exactly one matched: with several open sessions there is no
// single answer, so the session fields stay empty rather than naming an
// arbitrary one, and Candidates carries them all.
type whoamiDTO struct {
	ReportsTo        *workerRefDTO `json:"reportsTo"`
	ReportsToRetired bool          `json:"reportsToRetired"`
	ReportingKnown   bool          `json:"reportingKnown"`
	*binding
	BindingPath string       `json:"bindingPath"`
	Source      string       `json:"source"`
	Candidates  []sessionDTO `json:"candidates"`
	// Checked says whether --check ran, and Active is the answer. They are
	// SEPARATE because false and unknown are different facts and a single
	// boolean cannot carry both: without Checked, `"active": false` on a
	// default (local) read would assert the session is dead when nothing
	// asked. Active is therefore a pointer and is null unless Checked is true.
	//
	// ACTIVE, not "live" (@codex P1 on PR #626). It is the same predicate
	// sessionDTO.Active already carries — `endedAt IS NULL` and NOTHING MORE —
	// and that field's own comment is the warning: an abandoned session stays
	// active indefinitely while the server's DERIVED liveness
	// (Worker.hasLiveSession) says otherwise. Naming it "live" here would have
	// promised presence, which is precisely what this command documents itself
	// as unable to report, and an agent branching on it would read an
	// abandoned worker as currently driven.
	Checked bool  `json:"checked"`
	Active  *bool `json:"active"`
	// EndedAt answers WHETHER the session ended; AutoExpiredAt answers HOW —
	// non-null only when the SERVER reaped it rather than a person ending it
	// (#484). Both null on a live session and on an unchecked read.
	EndedAt       *string `json:"endedAt"`
	AutoExpiredAt *string `json:"autoExpiredAt"`
	// Live, LapsesAt and State are the server's own per-session state
	// (Session.isLive / lapsesAt / state, cor:agt:020:13), additive beside the
	// keys above and null unless --check ran (State is "unknown", never null,
	// when --check ran against a server that predates the field). The CLI
	// derives none of them: no clock, no idle or dormancy policy. Active keeps
	// its stable meaning (open row), and is NOT replaced by these.
	Live     *bool   `json:"live"`
	LapsesAt *string `json:"lapsesAt"`
	State    *string `json:"state"`
	// CandidateStates answers the same for every candidate of the server
	// fallback under --check (several sessions have no single answer above). It
	// is [] and never null everywhere else, so a consumer can iterate it blind.
	CandidateStates []candidateStateDTO `json:"candidateStates"`
}

// setState records the server's state answer on the DTO.
func (d *whoamiDTO) setState(st sessionStateDTO) {
	d.Live, d.LapsesAt = st.Live, st.LapsesAt
	state := st.State
	d.State = &state
}

// livenessLine renders --check's answer, and distinguishes the two ways a
// session can be gone because the remedies differ: a session a PERSON ended is
// one you (or a colleague) chose to close, while one the SERVER reaped expired
// under a hard deadline promised at start. Collapsing them to "ended" would
// hide which of those happened at the one moment a reader is asking.
func livenessLine(d whoamiDTO) string {
	if d.Active != nil && *d.Active {
		return "still open"
	}
	ended := "(instant unknown)"
	if d.EndedAt != nil {
		ended = *d.EndedAt
	}
	if d.AutoExpiredAt != nil {
		return fmt.Sprintf("ENDED %s — auto-expired by the server, not closed by anyone; rebind with `hadron team session start --as %s`", ended, d.WorkerName)
	}
	return fmt.Sprintf("ENDED %s — this binding is stale; rebind with `hadron team session start --as %s`", ended, d.WorkerName)
}

// livenessResult is what --check learned about the bound session.
type livenessResult struct {
	active        bool
	endedAt       *string
	autoExpiredAt *string
}

// checkSessionLiveness asks the server whether the BOUND session is still open.
//
// This is the #484 half that survives hadron-server#1114. The original defect —
// a reaper killing a session under you, with a failed write as the first
// symptom — cannot happen any more: a developer session gets no inactivity
// deadline, so nothing ends it but an explicit end. What remains is narrower
// and real: `session end --session <id>` ends a session from ANYWHERE, and
// clears only the binding of the worktree it ran in. Every other worktree's
// file keeps describing a session that is gone.
//
// This answers only OPEN (endedAt IS NULL), the stable `active` meaning: an
// open session not driven for months is correctly open under #1114. Liveness is
// a separate question the server answers as Session.state, which the caller
// reads through fetchSessionState (cli#815); nothing here derives it.
func checkSessionLiveness(cmd *cobra.Command, f *cmdutil.Factory, b *binding) (livenessResult, error) {
	// A binding from another deployment describes a session this server has
	// never heard of, and "not found" would read as "ended". Refuse with the
	// mismatch instead, which is the honest answer and already this file's
	// idiom.
	if err := checkBindingServer(f, b); err != nil {
		return livenessResult{}, err
	}
	client, err := f.GraphQLClient()
	if err != nil {
		return livenessResult{}, err
	}
	resp, err := gen.GetTeamSession(cmd.Context(), client, b.SessionID)
	if err != nil {
		return livenessResult{}, api.MapError(err)
	}
	if resp == nil || resp.Session == nil {
		// session(id:) answers null for a session that does not exist AND for
		// one this caller may not read — indistinguishable, as elsewhere on
		// this API. One message covering both, and NOT "it ended": reporting a
		// death this read cannot see is the failure mode #484 is about,
		// inverted.
		return livenessResult{}, exitcode.Newf(exitcode.NotFound,
			"the server does not report session %s — it may not exist, or may not be readable with this credential; the binding is unchanged", b.SessionID)
	}
	s := resp.Session.TeamSessionFields
	return livenessResult{active: s.EndedAt == nil, endedAt: s.EndedAt, autoExpiredAt: s.AutoExpiredAt}, nil
}

// openWorkerSessionsForCaller returns the caller's own OPEN, WORKER-BOUND
// sessions — the three predicates that turn the server's session list into an
// answer to "what am I driving?".
//
// All three are load-bearing and none is server-side. `sessions()` is
// documented as "Sessions VISIBLE to the caller … NOT only the caller's own",
// and unfiltered it is also every session `type`, worker-bound or not
// (hadron-server#1034) — so presenting it raw would offer a COLLEAGUE'S session
// as yours, on a surface whose printed remedy is `session end`. Too wide a
// filter here proposes a destructive action against someone else's work, which
// is why each predicate has its own test.
//
// The scan runs to exhaustion (scanSessions, issue #23): since #1114 removed
// the idle reaper, worker sessions are long-lived, so an open one is NOT
// necessarily among the newest rows and absence can only be proven by reading
// the whole list.
func openWorkerSessionsForCaller(ctx context.Context, client graphql.Client) ([]sessionDTO, error) {
	// AuthContext, not `me` — and the difference is a WRONG MESSAGE, not a
	// style preference. `me` answers null for a valid App key AND for a
	// rejected credential alike, so classifying on it reports "nothing to
	// recover" to someone whose token was simply not accepted. Measured on PR
	// #625: a bogus HADRON_TOKEN produced exactly that, while `auth whoami` —
	// which reads authContext — correctly said the token was not accepted.
	// authContext is the credential-type-agnostic read that separates them
	// (it is populated for an App key, and null only when the credential does
	// not resolve). Caught by @copilot.
	ac, err := gen.AuthContext(ctx, client)
	if err != nil {
		return nil, api.MapError(err)
	}
	if ac == nil || ac.AuthContext == nil {
		return nil, exitcode.Newf(exitcode.AuthRequired, "token was not accepted — run `hadron auth login`")
	}
	if ac.AuthContext.User == nil || ac.AuthContext.User.Id == "" {
		// A VALID credential carrying no user identity — an App key. NOT
		// AuthRequired: it is authenticated, so "log in" would be a false
		// remedy. Without an identity the self-filter cannot run, and the
		// unfiltered list is OTHER PEOPLE'S sessions, so refuse rather than
		// over-report.
		return nil, exitcode.Newf(exitcode.NotFound,
			"no worker session can be attributed to this credential — it carries no user identity (an App key has none), so there is nothing to recover here")
	}
	meID := ac.AuthContext.User.Id
	mine := []sessionDTO{}
	err = scanSessions(ctx, client, nil, nil, func(s gen.TeamSessionFields) bool {
		if s.EndedAt != nil || strOrEmpty(s.WorkerId) == "" || strOrEmpty(s.UserId) != meID {
			return true
		}
		mine = append(mine, sessionDTOFromFields(s, nil))
		return true
	})
	if err != nil {
		return nil, err
	}
	return mine, nil
}

// whoamiFromServer answers whoami when this worktree has no binding — the
// #623 fallback that makes a lost binding a cache miss instead of an orphaned
// session.
func whoamiFromServer(cmd *cobra.Command, f *cmdutil.Factory, inWorktree, check bool) error {
	client, err := f.GraphQLClient()
	if err != nil {
		return err
	}
	mine, err := openWorkerSessionsForCaller(cmd.Context(), client)
	if err != nil {
		return err
	}
	if len(mine) == 0 {
		// Now a MEASURED negative rather than an unanswered question: there is
		// no binding AND the server has none attributed to you.
		return noOpenWorkerSessionErr(inWorktree)
	}
	dto := whoamiDTO{binding: &binding{PRNumbers: []int{}}, Source: "server", Candidates: mine, CandidateStates: []candidateStateDTO{}}
	if check {
		// One state read per candidate: --check is the one network path, and
		// "every listed session" is the acceptance. Sequential and bounded by
		// the number of open sessions the caller holds.
		for _, s := range mine {
			st, serr := fetchSessionState(cmd.Context(), client, s.ID)
			if serr != nil {
				return serr
			}
			dto.CandidateStates = append(dto.CandidateStates, candidateStateDTO{SessionID: s.ID, Live: st.Live, LapsesAt: st.LapsesAt, State: st.State})
		}
		// --check must not be SILENTLY downgraded here (@copilot on PR #626).
		// Its answer would otherwise depend on whether the local cache happens
		// to exist, which is the opposite of what the flag is for.
		//
		// Nothing extra is read: this branch already asked the server and
		// already filtered on `endedAt IS NULL`, so the sessions it returns
		// are open on the server's word — the same predicate --check applies,
		// reached by a different query. Reporting checked:false here would
		// understate what was measured.
		dto.Checked = true
		if len(mine) == 1 {
			// Only with ONE candidate is there a subject to answer about;
			// several leaves Active null exactly as it leaves sessionId empty.
			open := true
			dto.Active = &open
			only := dto.CandidateStates[0]
			dto.setState(sessionStateDTO{Live: only.Live, LapsesAt: only.LapsesAt, State: only.State})
		}
	}
	if len(mine) == 1 {
		// Unambiguous, so the session fields answer as the worktree branch
		// would. This REPORTS; it does not re-create the binding — whoami is a
		// read, and rebinding is `session start`'s to do.
		s := mine[0]
		dto.ReportsTo = s.ReportsTo
		dto.ReportsToRetired = s.ReportsToRetired
		dto.ReportingKnown = s.ReportingKnown
		dto.binding = &binding{
			SessionID: s.ID, WorkerID: strOrEmpty(s.WorkerID), WorkerName: strOrEmpty(s.WorkerName),
			WorkerRole: strOrEmpty(s.boundRole()), StartedAt: s.StartedAt,
			Tool: strOrEmpty(s.Tool), Repo: strOrEmpty(s.Repo), Model: strOrEmpty(s.LLMModel),
			// [] and never null, matching what readBinding normalizes the
			// worktree branch to. Both synthesized bindings need it, and this
			// one REPLACES the empty binding above rather than mutating it —
			// which is how the initialisation there stops covering this path.
			PRNumbers: []int{},
		}
	}
	return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
		fmt.Fprintf(w, "%s — answering from the server\n\n", noBindingReason(inWorktree))
		if len(mine) == 1 {
			// Unambiguous: read like the binding branch, which is what the
			// caller recovering a lost binding is expecting to see.
			s := mine[0]
			fmt.Fprintf(w, "%s%s\n  worker session: %s (started %s)\n  worker: %s\n",
				strOrEmpty(s.WorkerName), roleSuffix(s.boundRole()), s.ID, s.StartedAt, strOrEmpty(s.WorkerID))
			fmt.Fprintf(w, "  reports to: %s\n", reportsToLabel(s.ReportsTo, s.ReportsToRetired, s.ReportingKnown))
			if r := strOrEmpty(s.Repo); r != "" {
				fmt.Fprintf(w, "  repo: %s\n", r)
			}
			if check {
				fmt.Fprintf(w, "  server: %s\n", stateLine(dto))
			}
		} else {
			// A TABLE, because several is the ordinary case rather than the
			// exception — one driver with a worker per worktree had 17 open at
			// once, measured. Seventeen detail blocks is not a list anyone can
			// pick from, and picking is the whole purpose here.
			fmt.Fprintf(w, "%d open worker sessions are yours; none is bound here, so pick one by SESSION.\n\n", len(mine))
			header := []string{"WORKER", "ROLE", "REPORTS TO", "REPO", "STARTED", "SESSION"}
			if check {
				header = append(header, "STATE")
			}
			t := output.NewTable(w, header...)
			for i, s := range mine {
				row := []string{output.SafeCell(dash(s.WorkerName)), output.SafeCell(dash(s.boundRole())), output.SafeCell(reportsToLabel(s.ReportsTo, s.ReportsToRetired, s.ReportingKnown)), output.SafeCell(dash(s.Repo)), output.SafeCell(s.StartedAt), output.SafeCell(s.ID)}
				if check {
					row = append(row, stateCell(dto.CandidateStates[i]))
				}
				t.Row(row...)
			}
			if err := t.Flush(); err != nil {
				return err
			}
		}
		// The recovery the binding used to be the only route to. Ending is NOT
		// the expected action — sessions are long-lived (hadron-server#1114) —
		// it is simply the one that needed the id the lost file was holding.
		fmt.Fprintln(w)
		if inWorktree {
			fmt.Fprintf(w, "To keep working here: `hadron team session start --as <name>` rebinds this worktree.\n")
		}
		fmt.Fprintf(w, "To end one without a binding: `hadron team session end --session <id> --handoff <text>`.\n")
		return nil
	})
}

// noOpenWorkerSessionErr is the refusal for no binding and no open worker
// session on the server. One function, because `whoami --signature/--trailer`
// must refuse with exactly what `whoami --check` says here (cli#1525).
func noOpenWorkerSessionErr(inWorktree bool) error {
	return exitcode.Newf(exitcode.NotFound,
		"%s, and you have no open worker session on the server — `hadron team session start --as <name>` opens one",
		noBindingReason(inWorktree))
}

// renderedSignatureDTO / renderedTrailerDTO are the --json shapes of `whoami
// --signature` and `--trailer` (cli#1525): the one value, and nothing else.
type renderedSignatureDTO struct {
	RenderedSignature string `json:"renderedSignature"`
}

type renderedTrailerDTO struct {
	RenderedTrailer string `json:"renderedTrailer"`
}

// whoamiSigning answers `whoami --signature` / `--trailer` (cli#1525): the
// bound worker's signature or trailer exactly as the server renders it
// (hadron-server#2969), on one line, so `$(hadron team session whoami
// --signature)` can be used in a script. The CLI fills no variable itself.
//
// The worker is found the way whoami finds it: this worktree's binding, else
// the server fallback when exactly ONE open worker session is yours. No session
// refuses exactly as `whoami --check` does; several refuse rather than picking.
func whoamiSigning(cmd *cobra.Command, f *cmdutil.Factory, trailer bool) error {
	ctx := cmd.Context()
	what := "signature"
	if trailer {
		what = "trailer"
	}
	b, _, err := readBinding(ctx)
	inWorktree := true
	if errors.Is(err, errNoWorktree) {
		inWorktree, b, err = false, nil, nil
	}
	if err != nil {
		return err
	}
	client, err := f.GraphQLClient()
	if err != nil {
		return err
	}
	// The read goes out AS the resolved session (cli#1529 LOCAL P2): the server
	// fills the lines from that session's recorded bind, not today's values,
	// and only the session id tells it which bind that is.
	var workerID, sessionID string
	if b != nil {
		if b.WorkerID == "" {
			return exitcode.Newf(exitcode.NotFound,
				"this worktree's binding predates the Worker model, so it names no worker to read the %s of — end it with `hadron team session end` and start a new worker session", what)
		}
		// A binding from another deployment names a worker and session this
		// server does not have: refuse, as every session read here does.
		if err := checkBindingServer(f, b); err != nil {
			return err
		}
		workerID, sessionID = b.WorkerID, b.SessionID
	} else {
		mine, err := openWorkerSessionsForCaller(ctx, client)
		if err != nil {
			return err
		}
		switch len(mine) {
		case 0:
			return noOpenWorkerSessionErr(inWorktree)
		case 1:
			workerID, sessionID = strOrEmpty(mine[0].WorkerID), mine[0].ID
		default:
			return exitcode.Newf(exitcode.NotFound,
				"%s, and %d open worker sessions are yours, so there is no single worker to read the %s of — run this from the bound worktree, or see `hadron team session whoami`",
				noBindingReason(inWorktree), len(mine), what)
		}
	}
	sig, tr, supported, err := readWorkerRendered(ctx, client, workerID, sessionID)
	if err != nil {
		return err
	}
	if !supported {
		return exitcode.Newf(exitcode.Error,
			"this server predates the rendered %s (hadron-server#2969); `hadron team worker get <name>` shows the template", what)
	}
	value := sig
	if trailer {
		value = tr
	}
	if value == nil {
		// Null is the server's answer for a caller the worker's served prompt
		// does not reach — never an empty line, which would sign as nobody.
		return exitcode.Newf(exitcode.Forbidden,
			"the server returned no rendered %s for worker %s: it is withheld from callers the worker's served prompt does not reach", what, workerID)
	}
	var dto any = renderedSignatureDTO{RenderedSignature: *value}
	if trailer {
		dto = renderedTrailerDTO{RenderedTrailer: *value}
	}
	return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
		_, err := fmt.Fprintln(w, *value)
		return err
	})
}

// noBindingReason distinguishes the two ways whoami reaches the server, because
// "no binding in this worktree" is simply false where there is no worktree —
// and that caller (a non-coding worker, Cowork) is the one the fallback is most
// for, so telling them about a worktree they do not have is the wrong answer.
func noBindingReason(inWorktree bool) string {
	if inWorktree {
		return "no binding in this worktree"
	}
	return "not in a git worktree, so there is no binding to read"
}

func newCmdSessionWhoami(f *cmdutil.Factory) *cobra.Command {
	var check, signature, trailer bool
	cmd := &cobra.Command{
		Use:   "whoami [--check | --signature | --trailer]",
		Short: "Show which worker you are driving (worker session)",
		Long: `Answer "what am I driving?" — the read to run after your context is reset or compacted.

It prefers this worktree's binding and FALLS BACK TO THE SERVER when there is
none, so losing the binding is a cache miss rather than data loss. The
binding lives under the worktree's git dir, and ` + "`git worktree remove`" + ` takes it
with the directory — which does NOT end the session. Without the fallback,
that would leave a session open with its only local handle gone.

--json carries "source": "worktree" when the binding answered, "server" when
the fallback did. A binding answer also carries the optional "chatSeenSeq": how
far this worktree has rendered the team chat (absent when it never read or the
binding predates the field, 0 when it read an empty chat). It is a per-worktree
rendering cache, never an unread position and never your read state; only
` + "`" + `chat read` + "`" + ` consults it, and ` + "`" + `chat mark-read` + "`" + ` on the team chat also writes it.
A read can only advance it when ` + "`" + `--since` + "`" + ` is at or below the cache, or is ` + "`" + `0` + "`" + `
when there is none. Then the cache advances and the server-side read mark is
sent. That is necessary, not sufficient: a read with no cursor, ` + "`" + `--before` + "`" + `, a
filter or ` + "`" + `--thread` + "`" + ` never qualifies. Every unread count comes from the
server read cursor.

--check ASKS THE SERVER about the bound session. The
binding identity remains available locally for compaction recovery. The default
also reads the worker's CURRENT reports-to relation (best effort, at most five
seconds); failed or masked reads show ? (unavailable), not nobody. It never
caches that relation in the binding. Use --check when the binding may
have outlived what it describes — a session can be ended from ANOTHER worktree
or machine with ` + "`session end --session <id>`" + `, which does not clear this
worktree's file. It reports "ended" and, when the server reaped it rather than
a person ending it, says so: endedAt answers WHETHER, autoExpiredAt answers HOW.
The --json answer is "active", meaning only that the session is not ended,
never "live" — an active session is not necessarily a driven one.

--check asks the server about the session and shows its own state, never one
the CLI works out: "live, lapses at <instant>", "LAPSED at <instant>" (open but
not live; rebind), "DORMANT" (no agent act resumes it; its human holder must
rebind) or "ENDED" (also shown when a session has hard-expired but is not yet
reaped). A developer session has no inactivity deadline, and an open one not
driven for months is open, not stale. --json adds
` + "`live`, `lapsesAt`, `state` (live|lapsed|dormant|ended|unknown)" + ` and
` + "`candidateStates`" + `; ` + "`active`" + ` keeps its stable meaning (the row is
not ended) and is NOT liveness. A server that predates Session.state answers
state "unknown". Plain whoami (no --check) makes no session-state read (it still
reads the worker reporting line).

With no binding here, the server fallback runs the same check on every candidate
session it lists: a STATE column in the table, ` + "`candidateStates`" + ` in --json, and one
state read per candidate. Exit 14 belongs to the bound session only: the
fallback lists only open sessions and never exits 14.

The fallback lists only sessions that are attributed to YOU, worker-bound, and
still open. The server's session list is deliberately wider than that — it
shows everything you may SEE, including other people's — so it is filtered here
rather than presented as yours.

Neither branch asks whether a reported session is healthy; see ` + "`session list`" + `.

If you are here because a chat session ended and you are not sure what you
are still driving: the worker session survived it. YOU PROBABLY DO NOT NEED TO
END IT. Worker sessions are meant to be long-lived (no idle reaper ends one,
because silence is not abandonment), so ending is
for when the WORK ends — not when a chat session, a branch or a worktree does.
` + "`session end`" + ` is what ends it, and it does NOT release the NAME: a person who
binds a worker holds its name until ` + "`worker release`" + `.

--signature and --trailer print ONLY the bound worker's signature or trailer,
as the server renders it from the worker's templates, on
one line with no label: ` + "`$(hadron team session whoami --signature)`" + ` is the
signature to put under anything you publish. The CLI fills in no variable
itself. --json gives {"renderedSignature": "…"} or {"renderedTrailer": "…"}.
The worker is the one whoami would answer for: this worktree's binding, else
your one open worker session on the server, and the value is read AS that
session, so it carries the values the session was bound with. No open session
refuses exactly as --check does (exit 4); several open sessions and no binding
also exit 4 rather than picking one; a binding made against another server
exits 2. A value the server withholds exits 8 and prints nothing; a server that
predates the field exits 1. The three flags exclude each other (exit 2).`,
		Example: `  hadron team session whoami --check
  git commit -m "fix: …" -m "$(hadron team session whoami --trailer)"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if signature || trailer {
				return whoamiSigning(cmd, f, trailer)
			}
			// --check answers the same question itself, from the server
			// (#914: the ended-binding notice would only double it).
			if check {
				suppressEndedBindingCheck()
			}
			b, path, err := readBinding(cmd.Context())
			// No worktree is not a failure for THIS command — it is the case
			// the fallback exists for. A non-coding worker and a Cowork session
			// have no worktree at all, so requiring one to ask "what am I
			// driving?" excluded them by construction (#623).
			if errors.Is(err, errNoWorktree) {
				return whoamiFromServer(cmd, f, false, check)
			}
			if err != nil {
				return err
			}
			if b == nil {
				return whoamiFromServer(cmd, f, true, check)
			}
			result := whoamiDTO{binding: b, BindingPath: path, Source: "worktree", Candidates: []sessionDTO{}, CandidateStates: []candidateStateDTO{}}
			if check {
				live, cerr := checkSessionLiveness(cmd, f, b)
				if cerr != nil {
					return cerr
				}
				result.Checked = true
				result.Active = &live.active
				result.EndedAt = live.endedAt
				result.AutoExpiredAt = live.autoExpiredAt
				// The state read is its own operation (an older server degrades
				// to "unknown"); the open-row answer above is already in hand.
				client, cerr := f.GraphQLClient()
				if cerr != nil {
					return cerr
				}
				st, cerr := fetchSessionState(cmd.Context(), client, b.SessionID)
				if cerr != nil {
					return cerr
				}
				result.setState(st)
			}
			loadReporting(cmd.Context(), f, b, &result)
			if err := output.Write(f.IOStreams, f.JSON, result, func(w io.Writer) error {
				if b.WorkerID == "" {
					// A binding written by a pre-Worker CLI: the session id is
					// still good (and `session end` is the recovery), but the
					// worker fields are unknown.
					fmt.Fprintf(w, "(binding predates the Worker model — end it with `hadron team session end` and start a new worker session)\n")
				}
				fmt.Fprintf(w, "%s%s\n  worker session: %s (started %s)\n  worker: %s\n", b.WorkerName, roleSuffix(optStr(b.WorkerRole)), b.SessionID, b.StartedAt, b.WorkerID)
				fmt.Fprintf(w, "  reports to: %s\n", reportsToLabel(result.ReportsTo, result.ReportsToRetired, result.ReportingKnown))
				if b.AppID != "" {
					fmt.Fprintf(w, "  app: %s (the worklog home — `session log` needs no -m)\n", b.AppID)
				}
				if len(b.PRNumbers) > 0 {
					prs := make([]string, len(b.PRNumbers))
					for i, n := range b.PRNumbers {
						prs[i] = fmt.Sprintf("#%d", n)
					}
					fmt.Fprintf(w, "  prs: %s\n", strings.Join(prs, " "))
				}
				if result.Checked {
					fmt.Fprintf(w, "  server: %s\n", stateLine(result))
				}
				return nil
			}); err != nil {
				return err
			}
			// The ended answer is printed (text or --json, end time included)
			// and then exits SessionEnded, so a script or boot prompt can branch
			// without parsing it (#1835). Only the server's `active == false`
			// counts: an open session — quiet or dormant — and an unanswered
			// check never reach here as "ended".
			if result.Checked && result.Active != nil && !*result.Active {
				return exitcode.Silent(exitcode.SessionEnded)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "ask the server about the bound session: live, lapsed, dormant or ended; exits 14 if it has ended. With no binding it checks each candidate session instead (a STATE column) and never exits 14")
	cmd.Flags().BoolVar(&signature, "signature", false, "print only the bound worker's rendered signature")
	cmd.Flags().BoolVar(&trailer, "trailer", false, "print only the bound worker's rendered commit trailer")
	cmd.MarkFlagsMutuallyExclusive("check", "signature", "trailer")
	return cmd
}

// logResultDTO is the stable --json shape of `session log`. Recorded says
// where the milestone durably landed: "worklog" (the object-store row — the
// real provenance record) or "session" (only the Session.prNumber
// denormalization, when no team memory is configured). The pre-worklog
// stopgap value was "local".
type logResultDTO struct {
	SessionID string `json:"sessionId"`
	Kind      string `json:"kind"`
	Ref       string `json:"ref"`
	// PRNumber is set for kind "pr" (0 otherwise) — the value denormalized
	// onto Session.prNumber.
	PRNumber int    `json:"prNumber"`
	Recorded string `json:"recorded"`
	// #559: who the record was attributed to — the binding's worker. Names the
	// author on the one write surface that cannot be corrected (the worklog is
	// append-only, cor:agt:020:05), so a shell that wandered into a
	// differently-bound worktree is caught on sight. Omitted for a pre-Worker
	// binding, which carries no worker name.
	WorkerName string `json:"workerName,omitempty"`
	WorkerID   string `json:"workerId,omitempty"`
	// Model is the server's event-time attribution, not the binding's initial
	// model and not the artifact-host Tool. Null means unknown.
	Model *string `json:"model"`
}

// noteUnreadTeamChat tells a heads-down worker what landed in the team chat
// while they were not looking (#474, @Ada's option 2).
//
// WHY HERE. The role prompts already say "read everything, not just what
// mentions you" — the rule existed and did not hold, because nothing
// interrupts a focused worker to apply it. `session log` fires at exactly the
// moments a worker is about to publish something durable, and it already talks
// to the server, so it is the one place a signal costs nothing to deliver and
// arrives when it still changes a decision. That is the same argument as
// #468/#469/#470: put it in the reader's path.
//
// WHERE "UNREAD" COMES FROM (cli#2858, cor:dmo:090:06). Unread is derived: the gap
// between the channel's head and the attendee's SERVER-side read state. So the count
// starts at the bound worker's server read cursor, the one `team chat read` and
// `team chat mark-read` move, and never at the worktree's rendering cache (the binding's
// ChatSeenSeq), which only some reads move and so lags or is absent: it once produced
// "111213 new messages" and `--since 20250` against a true gap of about 136. The server
// wins where they disagree, so the cache plays no part here.
//
// WHEN IT CANNOT KNOW. If the cursor cannot be read (no worker, no channel, the read
// failed, no row, or a legacy / previous-incarnation cursor that is not a watermark: the
// rule `team chat check` and `session shed` apply), the note says so and states no count
// and no `--since` remedy: a guessed start is how a worker is sent into a bogus catch-up.
//
// STDERR, always: the --json stdout contract is untouched, and an agent piping
// a milestone write is exactly the caller most likely to have missed a ruling.
//
// BEST-EFFORT, always: a milestone is already recorded server-side by the time
// this runs. A courtesy read that fails, or a worktree with no App, must not
// turn a successful write into a failure — so no path here returns an error.
func noteUnreadTeamChat(ctx context.Context, f *cmdutil.Factory, b *binding) {
	if b == nil || b.AppID == "" {
		return // pre-#399 binding: no App to address the chat with.
	}
	client, err := f.GraphQLClient()
	if err != nil {
		return
	}
	if b.SessionID != "" {
		ctx = api.WithSession(ctx, b.SessionID)
	}
	seen, known := serverReadCursor(ctx, client, b)
	if !known {
		fmt.Fprintf(f.IOStreams.ErrOut,
			"note: session log includes this reminder because team chat carries decisions; it cannot read your server-side team-chat read position, so it states no unread count; "+
				"`hadron team chat read --all` reads the chat from the oldest page, and the portal shows what is unread\n")
		return
	}
	one := 1
	// No beforeSeq: this asks "how many since the cursor", and `total` is
	// the count of everything matching — collection-scoped precisely BECAUSE
	// there is no backward cursor here (see the operation's note on #1121).
	resp, err := gen.TeamChatMessages(ctx, client, b.AppID, &seen, nil, &one, nil, nil)
	if err != nil || resp.TeamChatMessages == nil || resp.TeamChatMessages.Total == 0 {
		return // caught up, or unreadable — either way, nothing useful to say.
	}
	total := resp.TeamChatMessages.Total

	// The mentions count is a SECOND query rather than a client-side filter,
	// because the server owns mention resolution (hadron-server#979: a token
	// may match several workers, and matching is not ours to reimplement).
	// Cheap: total is exact under limit 1, verified against the live server —
	// and asked only once the total says there is something to qualify, so the
	// steady state (caught up) stays one round trip.
	//
	// Two ways the answer can be wrong, and both resolve to the same thing:
	//
	//   - the query FAILED, so the count is unknown;
	//   - the query SUCCEEDED but a message arrived between the two round
	//     trips, so mentions can exceed the earlier total — "1 new message
	//     (2 mentioning you)" is not merely stale, it is impossible, and an
	//     impossible receipt is the kind readers stop believing.
	//
	// Both print the count without the clause. "none mentioning you" is the
	// phrase that decides whether the reader stops to look, so it is only ever
	// said when it is actually known (PR #493 review).
	mentions, mentionsKnown := 0, false
	if b.WorkerID != "" {
		if m, merr := gen.TeamChatMessages(ctx, client, b.AppID, &seen, &b.WorkerID, &one, nil, nil); merr == nil && m.TeamChatMessages != nil {
			mentions, mentionsKnown = m.TeamChatMessages.Total, m.TeamChatMessages.Total <= total
		}
	}
	detail := ""
	if mentionsKnown {
		detail = " (" + pluralMentions(mentions) + ")"
	}
	fmt.Fprintf(f.IOStreams.ErrOut,
		"note: %s in the team chat since you last read%s — `hadron team chat read --since %d`\n",
		pluralMessages(total), detail, seen)
}

// serverReadCursor reads the bound worker's server-side read cursor on the App's team chat
// (the one `team chat read` and `mark-read` move). known is false whenever it cannot be
// trusted as a watermark: no worker on the binding, no team Channel, a failed or empty read,
// or a cursor whose incarnation is missing or is not the channel's (a legacy or
// previous-incarnation cursor).
func serverReadCursor(ctx context.Context, client graphql.Client, b *binding) (seq int, known bool) {
	if b.WorkerID == "" {
		return 0, false
	}
	ch, err := gen.TeamDefaultChannel(ctx, client, b.AppID)
	if err != nil || ch.App == nil || ch.App.DefaultChannel == nil {
		return 0, false
	}
	c, err := gen.CheckChatCursor(ctx, client, ch.App.DefaultChannel.Id, b.WorkerID, b.AppID)
	if err != nil || c.ChannelReadState == nil {
		return 0, false
	}
	r := c.ChannelReadState
	if r.CursorIncarnation == nil || *r.CursorIncarnation != r.ChannelIncarnation {
		return 0, false
	}
	return r.LastSeenSeq, true
}

func pluralMessages(n int) string {
	if n == 1 {
		return "1 new message"
	}
	return fmt.Sprintf("%d new messages", n)
}

func pluralMentions(n int) string {
	switch n {
	case 0:
		return "none mentioning you"
	case 1:
		return "1 mentioning you"
	default:
		return fmt.Sprintf("%d mentioning you", n)
	}
}

func newCmdSessionLog(f *cmdutil.Factory) *cobra.Command {
	var pr, issue, commit, branch, action, detail, memory, model, tool string
	cmd := &cobra.Command{
		Use:   "log (--pr | --issue | --commit | --branch) <ref> [--action <a>]",
		Short: "Record an artifact milestone for the current worker session",
		Long: `Record an external-artifact milestone for this worktree's session in the
team worklog — the collection behind the provenance query
(` + "`session list --pr <ref>`" + `: which sessions produced this PR?).

No memory flag is needed — just pick one artifact flag: the binding records
the bound worker's App, the worklog is App-addressed, and the collection
schema is the server's — no ` + "`team init`" + ` first, no -m. --memory stays as an
explicit override;
it fails SESSION_NOT_IN_APP when it names a DIFFERENT App's memory than
the bound worker's (drop -m, or pass the worker's own team memory). Only
bindings written by OLDER CLIs differ: a binding that records no App but
does record a team memory falls back to that team memory and behaves as
before; a binding that records neither an App nor a team memory degrades —
--pr/--branch write only the session's own PR and branch fields, --issue/--commit
refuse — with a note naming the remedy.

Refs are normalized to one canonical string per artifact (owner/repo#371,
owner/repo@sha, owner/repo:branch) — a URL, the short form, or a bare
number/sha/branch are all accepted; a bare value is qualified by the
session's recorded --repo (or the git remote). --pr and --branch
additionally copy onto the session's PR number and branch fields (latest
wins; display convenience only). Every logged milestone, issue and
commit included, counts as activity for the server's liveness check, so
logging keeps the worker taken while work is in flight.

It also tells you what landed in the TEAM CHAT while you were heads-down: a
stderr note counting messages since your server-side read position (the one
` + "`chat read`" + ` and ` + "`chat mark-read`" + ` move), and how many mention you. This fires
here because it is the moment before you publish something durable, which is the
last point a decision you missed can still change what you do. Best-effort and on
stderr: the milestone is already recorded by the time it runs, so it never
fails the write, and --json is untouched.

The count starts at your read position on the server, never at a local file, so a
read made in the portal or under another binding counts. When that position
cannot be read (no worker on the binding, no team chat, a failed read, or a
cursor from before the chat was reset) the note says so and states no count and
no --since remedy.

--model reports the LLM that produced THIS milestone, for a model switch or a
late record. Without it the server uses the recording session's initial model,
if known; the CLI never copies a possibly stale model from its binding. The
receipt and provenance query show the model stored on each worklog row. This
is reported attribution, not cryptographic verification. An old server can
still record ordinary milestones, but cannot accept an explicit --model.

--tool names the tool driving this session, for bindings that record none —
bound before --tool existed, or without it (the server refuses a worklog row
with an empty tool, and without this flag such a binding could never log).
The first --tool FILLS the binding and every later milestone reuses it: one
spelling on the record and on the binding — the SERVER's spelling, which the
CLI persists after the row is recorded. A binding that already records a
tool keeps it — a --tool naming a different tool there is refused (case and
surrounding space do not make a tool different), not silently used — and
the value is a provenance label, never authorization. The CLI repairs only
its local binding: the tool rides the milestone's worklog row as always,
with no separate server write for the repair. A binding that writes no
worklog row at all — no recorded App or team memory, and no -m — has nothing
to label, so --tool is refused there rather than silently dropped.`,
		Example: `  hadron team session log --pr acme/widgets#7 --action merged
  # bare refs need the repo recorded at ` + "`session start --repo acme/widgets`" + `
  hadron team session log --pr 371
  # a binding with no tool: the first --tool fills it for good
  hadron team session log --pr 371 --tool claude-code
  hadron team session log --commit 1234567 --action pushed
  hadron team session log --branch team-chat --action pushed`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if cmd.Flags().Changed("model") {
				model = strings.TrimSpace(model)
				if model == "" {
					return exitcode.Newf(exitcode.Usage, "--model must name the model that produced this milestone; omit it to use the server's session-model fallback")
				}
			}
			// A blank tool is refused HERE, before any call (cli#2940), so the
			// server's exit-2 "tool must be a non-empty string" can never
			// recur from this command.
			toolFlag := ""
			if cmd.Flags().Changed("tool") {
				toolFlag = strings.TrimSpace(tool)
				if toolFlag == "" {
					return exitcode.Newf(exitcode.Usage, "--tool must name the tool driving this session (a provenance label, never authorization); it cannot be blank")
				}
			}
			kind, raw := "", ""
			switch {
			case pr != "":
				kind, raw = "pr", pr
			case issue != "":
				kind, raw = "issue", issue
			case commit != "":
				kind, raw = "commit", commit
			case branch != "":
				kind, raw = "branch", branch
			}
			var detailRaw json.RawMessage
			if detail != "" {
				if !json.Valid([]byte(detail)) {
					return exitcode.Newf(exitcode.Usage, "--detail must be valid JSON")
				}
				detailRaw = json.RawMessage(detail)
			}
			b, _, err := readBinding(ctx)
			if err != nil {
				return err
			}
			if b == nil {
				return noBindingRefusal("this work record", false)
			}
			if err := checkBindingServer(f, b); err != nil {
				return err
			}
			// cli#2940: --tool FILLS a binding whose tool
			// is empty, it never changes one that records a tool. The trimmed
			// flag value becomes BOTH the tool on this milestone's row AND —
			// once the row is recorded — the binding's stored value, so later
			// milestones reuse one spelling with no flag. Whitespace-only
			// binding tools count as none (the server would refuse them).
			effectiveTool := b.Tool
			fillTool := ""
			if strings.TrimSpace(b.Tool) == "" {
				if toolFlag != "" {
					effectiveTool = toolFlag
					fillTool = toolFlag
				}
			} else if toolFlag != "" && !strings.EqualFold(toolFlag, strings.TrimSpace(b.Tool)) {
				// The server's token equality is trim+lowercase (vocabToken),
				// so "Claude-Code" and the stored "claude-code" are the SAME
				// value and restatements must not be refused as a change
				// (blind F1 on PR #2966). Only a different token refused.
				return exitcode.Newf(exitcode.Usage,
					"this binding already records tool %q; --tool only fills a binding with no tool and never changes a recorded one — nothing was recorded", b.Tool)
			}
			canonical, number, err := normalizeArtifactRef(kind, raw, defaultRepo(ctx, b))
			if err != nil {
				return exitcode.New(exitcode.Usage, err)
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			// #399: the worklog surface is App-addressed, and the binding
			// carries the bound worker's App — so no flag is needed at all.
			// Explicit -m stays as the override (resolved to ITS App, so a
			// mismatch fails honestly); a pre-#399 binding falls back to its
			// recorded team memory, and a pre-Worker binding has neither.
			appRef := ""
			switch {
			case memory != "":
				appRef, err = appForTeamMemory(ctx, client, cmdutil.CanonicalMemoryRef(memory))
			case b.AppID != "":
				appRef = b.AppID
			case b.TeamMemory != "":
				appRef, err = appForTeamMemory(ctx, client, b.TeamMemory)
			}
			if err != nil {
				return err
			}
			if appRef == "" && kind != "pr" && kind != "branch" {
				return exitcode.Newf(exitcode.Usage,
					"an %s milestone lives only in the team worklog, and this binding predates the App-recording CLI — pass -m <team-memory> here, or `hadron team session end` and start a fresh session", kind)
			}
			if appRef == "" && cmd.Flags().Changed("model") {
				return exitcode.Newf(exitcode.Usage, "--model requires a team worklog record, but this binding predates App recording — pass -m <team-memory> or start a new worker session")
			}
			// cli#2940: --tool labels a WORKLOG row, and the degraded path
			// above writes none — so there is nothing to label. Refusing is
			// louder and cheaper than recording a Session-field milestone the
			// caller believes carries a tool label it never got. In the other
			// direction, any WORKER-ERA binding that WILL write a worklog row
			// this call — appRef resolved from its recorded App, its team
			// memory, or -m — and has no tool anywhere is refused HERE, before
			// any write, with the repair named: the defect this issue exists
			// for surfaced as an opaque server exit 2 mid-record, and the
			// repair lands on every one of those paths (the fill below is not
			// App-gated; blind F2 on PR #2966: a team-memory binding with no
			// App hit the server refusal). A PRE-Worker binding (no workerId,
			// no App) is deliberately left to the server's own diagnosis
			// below: its session may never have been App-bound at all, and
			// the honest remedy there is end-and-restart — the SESSION_NOT_IN_
			// APP fork says so — not a --tool that cannot land.
			if appRef == "" && toolFlag != "" {
				return exitcode.Newf(exitcode.Usage,
					"--tool labels a worklog milestone, but this binding predates App recording and writes no worklog row — nothing was recorded; start a new worker session (`session start --as <worker> --tool <name>`) to record worklog milestones")
			}
			if appRef != "" && fillTool == "" && strings.TrimSpace(b.Tool) == "" &&
				(b.AppID != "" || b.WorkerID != "") {
				return exitcode.Newf(exitcode.Usage,
					"this binding records no tool, and the server refuses a worklog row without one — pass --tool <name> to record this milestone under a tool and fill the binding's gap (a provenance label, never authorization; later milestones reuse it); nothing was recorded")
			}
			// EVERY milestone touches the session: prNumber for PRs, branch
			// (the name, without the repo qualifier) for branches, and the
			// EMPTY update for issue/commit — the #932-designed liveness
			// touch (any authorized update bumps updatedAt), which is one of
			// the three inputs the server derives liveness from — so a
			// driver logging only commits keeps reading as live, and the
			// worker stays taken while the work is in flight.
			var prArg *int
			var branchArg *string
			switch kind {
			case "pr":
				prArg = &number
			case "branch":
				_, branchName, _ := strings.Cut(canonical, ":")
				branchArg = &branchName
			}
			//
			// #1278: the touch runs AFTER the worklog record, never before. A
			// refused record (for example "Team Agent cannot be inferred")
			// used to leave the PR/branch pointer already moved with no worklog
			// row and an error that said nothing about it. Record first, then
			// move the pointer: a refusal now leaves nothing half-applied, and
			// the reverse partial (row written, pointer refused) is named.
			touchSession := func(rowWritten bool) error {
				if _, err := gen.UpdateTeamSession(ctx, client, b.SessionID, prArg, branchArg, nil, nil, nil); err != nil {
					mapped := api.MapError(err)
					if rowWritten {
						// Claim "NOT updated" only for a definitive refusal. A
						// lost or undecodable answer, or an internal fault, may
						// have committed the update, so say the row
						// WAS recorded and the pointer could not be confirmed;
						// either way do not retry the log (it would duplicate
						// the recorded milestone).
						//
						// "NOT updated" needs a POSITIVE refusal: the server
						// answered with a GraphQL error envelope that is not an
						// internal fault. Anything else (lost answer, an
						// undecodable body, a bare HTTP error) proves nothing
						// about whether the update landed.
						definitiveRefusal := isDefinitiveRefusal(err)
						if !definitiveRefusal {
							fmt.Fprintf(f.IOStreams.ErrOut, "note: the worklog row WAS recorded, but the session pointer (PR/branch/liveness) update could NOT be confirmed and may have been applied: %v — check `hadron team session list --active` before touching it; do not re-run this log, it would duplicate the row\n", err)
						} else {
							fmt.Fprintf(f.IOStreams.ErrOut, "note: the worklog row WAS recorded, but the session pointer (PR/branch/liveness) was NOT updated: %v\n", err)
						}
					}
					return mapped
				}
				return nil
			}
			recorded := "session"
			var recordedModel *string
			// cli#2940: the tool the SERVER stored, for the binding fill below
			// (the response's spelling, not the flag's — see the fill).
			storedTool := fillTool
			if appRef != "" {
				// #396: the dedicated operation owns the record — its field set, the
				// `at` stamp, and the worker derivation (the server resolves the
				// session's worker, or the attributed user's handle, rather than
				// trusting the binding's copy). The CLI used to compose all of that
				// and write it through the generic object surface, which put the
				// record shape in two places with nothing keeping them in step.
				var detailArg *json.RawMessage
				if detailRaw != nil {
					detailArg = &detailRaw
				}
				var modelArg *string
				if cmd.Flags().Changed("model") {
					modelArg = &model
				}
				// cli#1495: the answer to a RECORD call that is lost,
				// undecodable, or an internal fault leaves the row possibly
				// written. Without a note a re-run — the natural reflex after
				// a failed command — would duplicate it. The pointer was not
				// touched: it moves only after a recorded row (#1278). Used by
				// the current AND the legacy (old-server) record call.
				noteLostRecordAnswer := func(e error) {
					if isDefinitiveRefusal(e) {
						return
					}
					fmt.Fprintf(f.IOStreams.ErrOut, "note: the answer to the worklog record could NOT be confirmed, so the row may or may not have been recorded (the session pointer was not touched): %v — check `hadron team session list --%s %s` for it before re-running; a re-run may duplicate the row\n", e, kind, canonical)
				}
				logged, rerr := gen.RecordTeamWork(
					ctx, client, appRef, b.SessionID, effectiveTool, kind, canonical, action, detailArg, modelArg,
				)
				if unsupportedWorklogModel(rerr) {
					if modelArg != nil {
						return exitcode.Newf(exitcode.Usage, "this server does not support per-milestone model attribution (#1398) — nothing was recorded in the worklog; omit --model for ordinary logging or use a newer server")
					}
					legacy, lerr := gen.RecordTeamWorkLegacy(ctx, client, appRef, b.SessionID, effectiveTool, kind, canonical, action, detailArg)
					if lerr != nil {
						noteLostRecordAnswer(lerr)
						return api.MapError(lerr)
					}
					if legacy.RecordTeamWork.Ref != "" {
						canonical = legacy.RecordTeamWork.Ref
					}
					if legacy.RecordTeamWork.Tool != "" {
						storedTool = legacy.RecordTeamWork.Tool
					}
					rerr = nil
				} else if rerr == nil {
					// The server returns the attribution actually stored, including
					// its session fallback when --model was omitted.
					recordedModel = logged.RecordTeamWork.Model
				}
				if rerr != nil {
					// A 5xx envelope is no proof of a refusal (cli#1495): it falls
					// through to the lost-answer note below, not this diagnosis.
					if api.HasErrorCode(rerr, "SESSION_NOT_IN_APP") && !api.FromNon200Envelope(rerr) {
						// A WORKER session binds to the worker's App, so for one
						// this means -m named a different App's memory — a
						// mismatch, not a rescue candidate. A binding written by
						// a pre-Worker CLI (no workerId) may instead name a
						// session that was never App-bound at all, and nothing
						// can bind it afterwards — the old end-and-restart
						// remedy still applies there.
						if b.WorkerID == "" {
							return exitcode.Newf(exitcode.Usage,
								"session %s is not a session of this App and this binding predates the Worker model, so it may never have been App-bound — nothing can bind it afterwards; `hadron team session end`, then `session start --as <worker>`",
								b.SessionID)
						}
						return exitcode.Newf(exitcode.Usage,
							"session %s is not a session of %s's App — the -m memory names a different App than the bound worker's; drop -m (the binding's App is the worklog home) or pass the worker's own team memory",
							b.SessionID, b.WorkerName)
					}
					noteLostRecordAnswer(rerr)
					return api.MapError(rerr)
				}
				// Prefer the server's canonical spelling for display and local state:
				// it is the equality key the provenance query matches on, so echoing
				// our own would let the two diverge.
				if logged != nil && logged.RecordTeamWork != nil && logged.RecordTeamWork.Ref != "" {
					canonical = logged.RecordTeamWork.Ref
				}
				// cli#2940: ONE spelling. The server normalizes the
				// tool token (vocabToken trims and lowercases it), so the row's
				// spelling is the RESPONSE's, not the flag's — persist that, for
				// the same reason the ref above prefers the server's: later
				// milestones and whoami then carry exactly what the row carries.
				if logged != nil && logged.RecordTeamWork != nil && logged.RecordTeamWork.Tool != "" {
					storedTool = logged.RecordTeamWork.Tool
				}
				// The fill runs AFTER the record (a refused row fills nothing —
				// the flag is simply passed again) and BEFORE the session touch
				// (a touch failure must not un-fill a tool the append-only row
				// already carries). Report, don't fail: the server write already
				// succeeded, and a binding left unfilled self-heals — the next
				// log refuses client-side and names --tool again. Fill, never
				// change, against what is on disk NOW: a concurrent log may have
				// filled another tool, and a concurrent start bound a different
				// session entirely.
				if fillTool != "" {
					racedTool := ""
					if err := updateBinding(ctx, func(cur *binding) error {
						if cur.SessionID != b.SessionID {
							return errBindingChangedSession
						}
						if strings.TrimSpace(cur.Tool) == "" {
							cur.Tool = storedTool
						} else if !strings.EqualFold(strings.TrimSpace(cur.Tool), storedTool) {
							// A concurrent log filled a DIFFERENT tool while
							// this one was in flight; fill-never-change leaves
							// it, but the divergence from THIS row deserves a
							// note, not silence (blind F6 on PR #2966).
							racedTool = cur.Tool
						}
						return nil
					}); err != nil {
						fmt.Fprintf(f.IOStreams.ErrOut, "note: the milestone was recorded under tool %q, but filling this binding's tool locally failed: %v — pass --tool again on the next log\n", storedTool, err)
					} else if racedTool != "" {
						fmt.Fprintf(f.IOStreams.ErrOut, "note: this milestone was recorded under tool %q, but a concurrent log already filled this binding with tool %q, which later milestones will reuse — nothing was overwritten\n", storedTool, racedTool)
					}
				}
				if err := touchSession(true); err != nil {
					return err
				}
				recorded = "worklog"
			} else {
				if err := touchSession(false); err != nil {
					return err
				}
				// #414/#399: reachable only by a binding that predates the
				// App-recording CLI (no appId, no teamMemory). The note must
				// name the real cause and the real remedy — for a pre-Worker
				// binding the session may not be App-bound at all, where only
				// end-and-restart helps.
				if b.WorkerID == "" {
					fmt.Fprintf(f.IOStreams.ErrOut,
						"note: this milestone went only to the Session field — not the worklog. "+
							"This binding predates the Worker model, so its session may not be App-bound at all; if `-m <team-memory>` "+
							"fails SESSION_NOT_IN_APP, run `hadron team session end`, then `session start --as <worker>`.\n")
				} else {
					fmt.Fprintf(f.IOStreams.ErrOut,
						"note: this milestone went only to the Session field — not the worklog. "+
							"This binding predates the App-recording CLI: pass `-m <team-memory>` here, or `hadron team session end` "+
							"and start a fresh session (new bindings need no -m).\n")
				}
			}
			if kind == "pr" {
				// #499: append under the binding lock, with BOTH checks INSIDE
				// the mutation. `b` is the snapshot this command read before it
				// talked to the server; the mutation runs later, under the
				// lock, against a fresh read — so anything decided from `b`
				// alone is stale by construction.
				//
				// SESSION FIRST (PR #519 review, @codex P2). A concurrent
				// `session start` can replace the binding in that gap, and
				// appending then would file this PR under a session that never
				// logged it — contaminating the NEW session's whoami history
				// with the old one's work. The watermark mutation already
				// guarded this; the append did not.
				//
				// Then membership, also against what is on disk now: a
				// concurrent agent may have appended this very number since,
				// and a dedupe checked against `b` would let the serialized
				// write faithfully preserve a duplicate.
				//
				// The server writes already succeeded, so a failed local append
				// only degrades whoami's history — report, don't fail. A
				// binding removed by a concurrent `session end` is the ordinary
				// shape of that, not an anomaly: the milestone is recorded
				// server-side either way.
				err := updateBinding(ctx, func(cur *binding) error {
					if cur.SessionID != b.SessionID {
						return errBindingChangedSession
					}
					for _, n := range cur.PRNumbers {
						if n == number {
							return errPRAlreadyKnown
						}
					}
					cur.PRNumbers = append(cur.PRNumbers, number)
					return nil
				})
				switch {
				case err == nil, errors.Is(err, errPRAlreadyKnown):
				case errors.Is(err, errBindingChangedSession):
					fmt.Fprintf(f.IOStreams.ErrOut, "note: recorded server-side for session %s, but this worktree is now bound to a different one — not adding it to that session's local history\n", b.SessionID)
				case errors.Is(err, errNoBinding):
					fmt.Fprintf(f.IOStreams.ErrOut, "note: recorded server-side, but this worktree's binding is gone — a concurrent `session end`?\n")
				default:
					fmt.Fprintf(f.IOStreams.ErrOut, "note: recorded server-side, but updating the local binding failed: %v\n", err)
				}
			}
			// #474: say what landed in the team chat while you were heads-down.
			// AFTER the milestone is recorded — this is a courtesy, and it must
			// never sit between the caller and their write.
			noteUnreadTeamChat(ctx, f, b)
			result := logResultDTO{SessionID: b.SessionID, Kind: kind, Ref: canonical, PRNumber: number, Recorded: recorded, WorkerName: b.WorkerName, WorkerID: b.WorkerID, Model: recordedModel}
			return output.Write(f.IOStreams, f.JSON, result, func(w io.Writer) error {
				// Name the WORKER, not just the session UUID (#559): the worklog
				// is append-only, so a record filed under the wrong worker — a
				// shell that `cd`'d into a differently-bound worktree — is
				// permanent, and a UUID is the one thing the operator cannot
				// recognise on sight. A pre-Worker binding has no name, so it
				// keeps the session-only line.
				if b.WorkerName != "" {
					_, err := fmt.Fprintf(w, "✓ logged %s %s as %s (session %s, %s, reported model: %s)\n", kind, canonical, b.WorkerName, b.SessionID, recorded, worklogModelLabel(recordedModel, recorded))
					return err
				}
				_, err := fmt.Fprintf(w, "✓ logged %s %s for session %s (%s, reported model: %s)\n", kind, canonical, b.SessionID, recorded, worklogModelLabel(recordedModel, recorded))
				return err
			})
		},
	}
	cmd.Flags().StringVar(&pr, "pr", "", "pull-request ref: number, owner/repo#N, or URL")
	cmd.Flags().StringVar(&issue, "issue", "", "issue ref: number, owner/repo#N, or URL")
	cmd.Flags().StringVar(&commit, "commit", "", "commit ref: sha, owner/repo@sha, or URL")
	cmd.Flags().StringVar(&branch, "branch", "", "branch ref: name, owner/repo:branch, or /tree/ URL")
	cmd.Flags().StringVar(&action, "action", "worked-on", "what happened to the artifact (e.g. opened, merged, pushed)")
	cmd.Flags().StringVar(&detail, "detail", "", "optional JSON bag of display extras stored with the milestone")
	cmd.Flags().StringVar(&model, "model", "", "LLM model that produced this milestone; omit for server-side session fallback")
	cmd.Flags().StringVar(&tool, "tool", "", "tool driving this session; fills a binding that records none (a provenance label, never authorization) — refused when the binding already has one")
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "explicit team-memory override (the binding's App is the default worklog home)")
	cmd.MarkFlagsMutuallyExclusive("pr", "issue", "commit", "branch")
	cmd.MarkFlagsOneRequired("pr", "issue", "commit", "branch")
	return cmd
}

// Only a validation error for the new model field/argument admits the legacy
// operation. Auth, scope and transport errors must never be retried as a
// second mutation.
func unsupportedWorklogModel(err error) bool {
	return api.IsGraphQLValidationFor(err, "model")
}

func worklogModelLabel(model *string, recorded string) string {
	if recorded != "worklog" {
		return "not recorded"
	}
	if model == nil || *model == "" {
		return "unknown"
	}
	return *model
}

// appForTeamMemory resolves the team App from the team MEMORY the caller
// named. Deliberately NOT resolveTeamApp: that prefers --app / the configured
// App context, so an explicit `-m <memory>` (on `session log` or the provenance
// query) could act against a different App than the memory it names — and with
// the session-to-App gate on the worklog write, fail confusingly as
// SESSION_NOT_IN_APP rather than honestly as a mismatch. The team memory IS the
// App's shared app-class memory, so Memory.appId is the answer.
func appForTeamMemory(ctx context.Context, client graphql.Client, teamMem string) (string, error) {
	resp, err := gen.TeamMemoryApp(ctx, client, teamMem)
	if err != nil {
		return "", api.MapError(err)
	}
	if resp.Memory == nil || resp.Memory.AppId == nil || *resp.Memory.AppId == "" {
		return "", exitcode.Newf(exitcode.Usage,
			"the memory (the ref given is not shown) is not an App memory — the worklog lives in a team App's shared memory")
	}
	return *resp.Memory.AppId, nil
}

// namesBoundWorker reports whether --as COULD name the worker a binding
// records: its name (case-insensitively), id or URN slug. It is a fast, local
// refusal only — a non-match is certainly another worker, but a match is not
// proof of sameness, since names are App-scoped and a slug repeats across
// Apps; the plain-directory start decides on the resolved worker's id
// (Gizelle's LOCAL F1 on #1968). The same worker under an unmatched spelling
// is refused with a message naming it.
func namesBoundWorker(b *binding, as string) bool {
	as = strings.TrimSpace(as)
	if strings.EqualFold(as, b.WorkerName) || (b.WorkerID != "" && as == b.WorkerID) {
		return true
	}
	if i := strings.LastIndex(as, ":"); i >= 0 && strings.HasPrefix(as, "hrn:worker:") {
		return strings.EqualFold(as[i+1:], b.WorkerName)
	}
	return false
}

// defaultRepo qualifies bare artifact numbers/shas: the binding's recorded
// --repo first (nil binding tolerated — the provenance query runs from
// unbound checkouts too), else the worktree's github origin remote. The env
// override (tests, exotic setups) suppresses the git call the same way
// gitDir's does.
func defaultRepo(ctx context.Context, b *binding) string {
	if b != nil && b.Repo != "" {
		return b.Repo
	}
	if os.Getenv(GitDirEnv) != "" {
		return ""
	}
	out, err := exec.CommandContext(ctx, "git", "config", "--get", "remote.origin.url").Output()
	if err != nil {
		return ""
	}
	return repoFromRemote(string(out))
}

// checkBindingServer refuses a session mutation when the binding records a
// different server than this invocation targets: the mutation would miss the
// real session (or hit an unrelated one) while the real session keeps
// holding its worker.
func checkBindingServer(f *cmdutil.Factory, b *binding) error {
	if bindingServerMatches(f, b) {
		return nil
	}
	return exitcode.Newf(exitcode.Usage,
		"this worktree's session was started against %s, but the current server is another one (not shown) — rerun with `--server %s`",
		b.Server, b.Server)
}

// bindingServerMatches is the same comparison as a predicate, for the caller
// that must not REFUSE a cross-server invocation but must not act on it either
// (PR #493 review). `chat read --server <other>` against a second deployment is
// a legitimate read; writing that deployment's seq into this binding is not.
// App ids are not globally unique across deployments — a clone or a restore
// carries them over — so the id comparison alone cannot catch this.
func bindingServerMatches(f *cmdutil.Factory, b *binding) bool {
	if b == nil {
		return false
	}
	server, _ := f.Server()
	return b.Server == "" || server == "" || b.Server == server
}

// endResultDTO is the stable --json shape of `session end`.
type endResultDTO struct {
	SessionID  string `json:"sessionId"`
	WorkerName string `json:"workerName"`
	EndedAt    string `json:"endedAt"`
	// ResumeClaim (hadron-cli#842): --resume-claim was passed and the server
	// wrote the claim before the end. False on a plain end.
	ResumeClaim bool `json:"resumeClaim"`
	// Handoff (cli#1720) is the URN of the handoff node this end saved, read
	// back from Worker.continuity. Omitted when no handoff was sent or the
	// read-back could not prove the node belongs to THIS end.
	Handoff string `json:"handoff,omitempty"`
	// handoffNote is the human-only line for a handoff that was saved but whose
	// URN was not read back. Never in --json.
	handoffNote string
}

// handoffReadBack1720 asks where the handoff of the session just ended landed.
// The end is already committed, so nothing here may change the outcome: it
// returns the URN, or a reason it could not be shown. An older server that does
// not know Worker.continuity returns neither (today's output).
func handoffReadBack1720(ctx context.Context, client graphql.Client, workerID *string, endedID string) (urn, reason string) {
	if workerID == nil || *workerID == "" {
		return "", "the server did not name the worker"
	}
	r, err := gen.GetWorkerHandoffReadBack(ctx, client, *workerID)
	switch {
	case err != nil && api.IsGraphQLValidationFor(err, "continuity"):
		return "", ""
	case err != nil:
		return "", api.MapError(err).Error()
	case r == nil || r.Worker == nil || r.Worker.Continuity == nil:
		return "", "continuity unavailable"
	}
	c := r.Worker.Continuity
	switch {
	case c.Status != gen.WorkerContinuityStatusCurrent:
		return "", "continuity status is " + string(c.Status)
	case c.PreviousSession == nil || c.PreviousSession.Id != endedID:
		return "", "continuity names a different session"
	case c.Handoff == nil || c.Handoff.Urn == "":
		return "", "continuity carries no handoff"
	}
	return c.Handoff.Urn, ""
}

func newCmdSessionEnd(f *cmdutil.Factory) *cobra.Command {
	var summary, sessionID, handoff, handoffFile string
	var resumeClaim bool
	var inputTokens, outputTokens, turns, errorsCount int
	cmd := &cobra.Command{
		Use:   "end [--handoff <text> | --handoff-file <path>] [--summary <text>] [--session <id>] [--resume-claim]",
		Short: "End this worktree's worker session — the session, not the name",
		Long: `End the WORKER SESSION this worktree is bound to and clear the binding.

MOST OF THE TIME, DO NOT END IT. End it only when you stop being this
worker for good — not when a task, a chat session, a branch, a PR or a
worktree ends; the session spans all of those. To reset your context and keep
working as the same worker, use ` + "`session shed`" + ` instead. When you do end it,
leave a handoff (--handoff-file below): it is what the next driver reads.

This is the deliberate way to end a session and the only one that leaves a
handoff. Optional --input-tokens, --output-tokens, --turns and --errors
record the supplied counters at end; unset values are omitted and explicit
zero is sent. These counts do not determine whether ending is permitted.
The other one you cause is your own next bind of the same worker
(a resume of the same session is not one), which ends your old open sessions
on it WITHOUT a handoff — so write the handoff here first.
Another person's or an App key's session on the worker is not ended by
either; ` + "`session list --active --as <worker>`" + ` shows what is still open.

IT DOES NOT RELEASE THE NAME. A person who binds a worker claims its name,
and no session end, idle window, expiry or reap ever clears that hold
— only ` + "`worker release`" + ` does. So ending here frees the
worker to be BOUND by you again; it does not hand the name to anyone else.

Closing your CHAT SESSION does not do this. Archive the Desktop window or
quit the Claude Code session and the worker session stays open, holding the
worker — no idle window ends it either. Only an end
here, your own next bind of the worker, or a hard deadline set at start does.

WHY NOT END IT. Worker sessions are meant to be
long-lived: no idle reaper ends one, because silence is not evidence of
abandonment. Re-binding is not free: it re-renders the boot briefing and
costs you several manual steps. If you are ending a healthy session to tidy
something up, the tidying is the thing to reconsider.

A WORKTREE IS REMOVABLE WITHOUT TOUCHING THE SESSION. The binding lives
under the worktree's git dir, so ` + "`git worktree remove`" + ` deletes it — and that
does NOT end the session. It used to leave the session open with its only
local handle gone; ` + "`session whoami`" + ` now falls back to the server, so
the id is recoverable and --session below ends it without a binding.

--handoff IS WHAT THE NEXT DRIVER READS. Prose about
what landed, what is open, what is blocked, and what they should not
repeat — the server files it in the worker's own memory, and the next bind
hands it over. Because handoffs follow the NAME rather than the holder,
it may well be a colleague who receives it.

Written BEFORE the session ends, and a failed write REFUSES the end
(HANDOFF_WRITE_FAILED, exit 1) rather than ending anyway: a still-bound
worker is recoverable — retry, or end without a handoff deliberately —
while an ended session whose handoff evaporated is not, because the
context that composed it is gone. A session with no worker has no worker memory
to write to, so passing --handoff there is refused rather than dropped.
That ordering is a platform guarantee, not this client's choice.

AFTER A SUCCESSFUL END THAT SENT A HANDOFF, the saved node is read back and
its URN printed under the ✓ line ("handoff saved: <urn>"), and --json gains
"handoff". The URN shows only when the worker's continuity is CURRENT and names
THIS session; otherwise the end still succeeds, exit 0, with one line "handoff
saved; URN not read back (<reason>)" and no "handoff" key. The end is already
committed: nothing is retried and no second handoff is written. Ending without
a handoff, or against an older server that has no continuity record, prints what it
always did.

RETRY IS SAFE, and cannot double-write. One stint records one handoff,
and that is keyed on the STINT rather than on whether a write already
happened — so a crash between the handoff and the close does not leave a
second attempt appending a duplicate.

IF THE END FAILS WHILE CARRYING A HANDOFF, THIS SAVES THE PROSE. It is
written to a temp file and the path printed with the retry that recovers
it — a ready-to-run command line on POSIX, where single-quoting makes
every argument literal, and the same arguments listed as raw values on
Windows, where no quoting survives both cmd.exe and PowerShell.
The guarantee above protects the SESSION; it cannot protect text that
only ever existed in this process, which is the case whenever the handoff
came from stdin and the pipe has already been drained.

--handoff-file reads it from a file, and ` + "`--handoff -`" + ` from stdin. A
handoff is prose of real length, and putting a paragraph through shell
quoting is its own hazard. ` + "`--handoff -`" + ` is for a pipe: it is refused when
stdin is an interactive terminal, which can truncate long input before the
CLI sees it; use --handoff-file there.

--SUMMARY IS A DIFFERENT FIELD AND THE NEXT DRIVER NEVER SEES IT. It is a
short label on the session row; nothing reads it back. That is not a
quirk of today's build: the platform makes --handoff the ONE field
carrying continuity, and any other free-text field on a session is
display-only unless the platform's documentation says otherwise — so
writing continuity into --summary is a silent loss, not a naming
preference: it produces no error and no record. Both flags are kept
deliberately; if you are writing one thing for whoever comes next,
write --handoff.

--session ends an explicit worker session id instead — the recovery path
when the binding is gone or unusable (a lost worktree, a failed binding
write, a binding written by a pre-Worker CLI) but the server-side worker
session is still open.

--resume-claim is for a ROTATION: the server
writes a resume claim after the handoff and before the end, so the fresh
context that follows recovers this worker by running ` + "`hadron team session start`" + `
with no worker named, within 60 seconds. That start begins the worker's
next session. The claim is redeemable only with your own token, and carries
nothing to keep. If the server cannot write it, the end is refused and
nothing ends. For a SHED, which keeps the session open, use
` + "`team session resume-claim`" + ` instead.`,
		Example: `  # stop being this worker: write the handoff first, then end
  hadron team session end --handoff-file handoff.md

  # the worktree (and its binding) is gone but the session is open
  hadron team session whoami                 # falls back to the server; prints the id
  hadron team session end --session <id> --handoff-file handoff.md`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			// It addresses the bound session directly, and the server
			// answers for an ended one: no #914 notice on top.
			suppressEndedBindingCheck()
			// THE HANDOFF IS TAKEN FIRST — before the binding preflight, not
			// merely before the client (PR #528 review, Codex, third round).
			//
			// The previous revision put this below `readBinding` and
			// `checkBindingServer`, and those return for the ordinary reasons:
			// no binding in this worktree, an unreadable one, a binding whose
			// server disagrees with --server. On a real pipe each of those
			// closes the consumer end with the prose still in it.
			//
			// So the invariant written one commit ago — "if you gave us a
			// handoff and we did not record it, we saved it and said where" —
			// was already untrue for three returns sitting above it. Taking the
			// text first is what makes it true, and it costs nothing: reading
			// stdin cannot fail in a way the binding preflight would have
			// prevented.
			text, src, err := resolveHandoff(cmd, handoff, handoffFile, f.IOStreams.In, f.IOStreams.IsInputTerminal())
			if err != nil {
				return err // nothing was successfully taken; there is nothing to rescue
			}
			b, _, err := readBinding(ctx)
			if err != nil && sessionID == "" {
				return rescueHandoff(f, handoffRescue{text: text, src: src, sessionID: sessionID, summary: summary, answered: true}, err)
			}
			id := sessionID
			workerName := ""
			if id == "" {
				if b == nil {
					return rescueHandoff(f, handoffRescue{text: text, src: src, summary: summary, answered: true},
						exitcode.Newf(exitcode.NotFound,
							"no active session in this worktree — pass --session <id> to end one without a binding"))
				}
				id = b.SessionID
				workerName = b.WorkerName
				if err := checkBindingServer(f, b); err != nil {
					// The BINDING's server, not this invocation's: the retry
					// carries an explicit --session, which bypasses this very
					// check, so printing the rejected server would hand the
					// caller a command that does the thing just refused.
					return rescueHandoff(f, handoffRescue{text: text, src: src, sessionID: id, server: b.Server, summary: summary, answered: true}, err)
				}
			}
			// Why the ordering above is what it is (PR #528, Codex P1 + P2).
			// An earlier revision authenticated first, so a signed-out caller
			// was refused before their pipe was read — "never take custody of
			// prose we cannot deliver". Two objections killed it:
			//
			//  1. NOT READING IS NOT THE SAME AS NOT LOSING. On a real pipe,
			//     returning without reading closes the consumer end: buffered
			//     prose is discarded and the producer can take SIGPIPE. "The
			//     caller still has it" was an assumption about the producer,
			//     not a property of the pipe — and `echo … |` has already
			//     written and exited.
			//  2. IT MOVED THE EXIT CODES. Validation lives in resolveHandoff,
			//     so authenticating first meant an explicit empty --handoff or
			//     an unreadable --handoff-file reported AuthRequired instead of
			//     the documented Usage (exit 2) — a contract agents branch on,
			//     and invisible to a suite whose factory is always signed in.
			//
			// INVARIANT: past resolveHandoff, every error return carries the
			// text through rescueHandoff. A bare `return err` below silently
			// re-opens the hole this whole command exists to close.
			client, err := f.GraphQLClient()
			if err != nil {
				// The BINDING's server, when this session came from one (PR #528
				// review, Codex). If the config cannot be loaded and no --server
				// was passed, f.Server() fails the same way inside retryLine and
				// the printed command would omit --server entirely — repeating
				// the configuration failure, while the binding held the
				// deployment to use all along.
				bound := ""
				if b != nil && b.SessionID == id {
					bound = b.Server
				}
				return rescueHandoff(f, handoffRescue{
					text: text, src: src, sessionID: id, server: bound, summary: summary, answered: true,
				}, err)
			}
			// A separate operation, not a flag on EndTeamSession: an older
			// server rejects the unknown argument at validation even when
			// it is omitted, so a plain end keeps the document it always sent.
			var ended *gen.TeamSessionFields
			if cmd.Flags().Changed("input-tokens") || cmd.Flags().Changed("output-tokens") || cmd.Flags().Changed("turns") || cmd.Flags().Changed("errors") {
				if resumeClaim {
					r, e := gen.EndTeamSessionWithStatsAndResumeClaim(ctx, client, id, changedInt1337(cmd, "input-tokens", inputTokens), changedInt1337(cmd, "output-tokens", outputTokens), changedInt1337(cmd, "turns", turns), changedInt1337(cmd, "errors", errorsCount), optStr(summary), optStr(text))
					err = e
					if err == nil && r.EndSession != nil {
						ended = &r.EndSession.TeamSessionFields
					}
				} else {
					r, e := gen.EndTeamSessionWithStats(ctx, client, id, changedInt1337(cmd, "input-tokens", inputTokens), changedInt1337(cmd, "output-tokens", outputTokens), changedInt1337(cmd, "turns", turns), changedInt1337(cmd, "errors", errorsCount), optStr(summary), optStr(text))
					err = e
					if err == nil && r.EndSession != nil {
						ended = &r.EndSession.TeamSessionFields
					}
				}
			} else if resumeClaim {
				var r *gen.EndTeamSessionWithResumeClaimResponse
				r, err = gen.EndTeamSessionWithResumeClaim(ctx, client, id, optStr(summary), optStr(text))
				if err == nil && r.EndSession != nil {
					ended = &r.EndSession.TeamSessionFields
				}
			} else {
				var r *gen.EndTeamSessionResponse
				r, err = gen.EndTeamSession(ctx, client, id, optStr(summary), optStr(text))
				if err == nil && r.EndSession != nil {
					ended = &r.EndSession.TeamSessionFields
				}
			}
			if err != nil {
				// The handoff does not evaporate with the call that carried it.
				// Only THIS path can be ambiguous: everything above either never
				// reached the server or was refused locally.
				//
				// The definite wording is earned by a SPEC GUARANTEE, not
				// inferred from the response shape (PR #528 review, Codex,
				// twice). `cor:agt:020:10` says a failed handoff write refuses
				// the end, so HANDOFF_WRITE_FAILED proves nothing committed.
				// Nothing else does: GraphQL returns data AND errors when a
				// nested resolver fails after the mutation ran, and null-
				// bubbling from a non-null child nulls the payload even though
				// the write happened — so neither an error's presence nor a
				// payload's absence is proof.
				return rescueHandoff(f, handoffRescue{
					text: text, src: src, sessionID: id, summary: summary,
					answered: api.EndRefusedBeforeCommit(err),
				}, api.MapError(err))
			}
			// Clear the binding when it names the session we just ended.
			if b != nil && b.SessionID == id {
				if err := clearBinding(ctx); err != nil {
					return err
				}
			}
			var endedAt string
			if ended != nil && ended.EndedAt != nil {
				endedAt = *ended.EndedAt
			}
			result := endResultDTO{SessionID: id, WorkerName: workerName, EndedAt: endedAt, ResumeClaim: resumeClaim}
			// cli#1720: the end is committed and, with a handoff, the server wrote
			// the handoff first (cor:agt:020:10), so "ended" implies "saved". Show
			// where. A read-back that fails or does not match changes nothing but
			// one line: no exit code, no retry, no second write.
			if text != "" {
				var workerID *string
				if ended != nil {
					workerID = ended.WorkerId
				}
				urn, reason := handoffReadBack1720(ctx, client, workerID, id)
				result.Handoff = urn
				if urn == "" && reason != "" {
					result.handoffNote = "handoff saved; URN not read back (" + reason + ")"
				}
			}
			return output.Write(f.IOStreams, f.JSON, result, func(w io.Writer) error {
				who := ""
				if workerName != "" {
					who = " (worker " + workerName + ")"
				}
				if _, err := fmt.Fprintf(w, "✓ ended session %s%s\n", id, who); err != nil {
					return err
				}
				if result.Handoff != "" {
					if _, err := fmt.Fprintf(w, "  handoff saved: %s\n", result.Handoff); err != nil {
						return err
					}
				} else if result.handoffNote != "" {
					if _, err := fmt.Fprintf(w, "  %s\n", result.handoffNote); err != nil {
						return err
					}
				}
				if resumeClaim {
					_, err := fmt.Fprintln(w, "  resume claim written: within 60 seconds, `hadron team session start` with no worker named starts this worker's next session")
					return err
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&handoff, "handoff", "", "continuity record for the next driver — what landed, what is open, what is blocked (a lone - reads piped stdin, refused from a terminal)")
	cmd.Flags().StringVar(&handoffFile, "handoff-file", "", "read the handoff from a file (multi-line safe)")
	cmd.Flags().StringVar(&summary, "summary", "", "short session label — DISPLAY ONLY, the next driver never sees it (use --handoff for that)")
	cmd.MarkFlagsMutuallyExclusive("handoff", "handoff-file")
	cmd.Flags().StringVar(&sessionID, "session", "", "end this session id instead of the worktree's bound one (recovery)")
	cmd.Flags().IntVar(&inputTokens, "input-tokens", 0, "input-token count to record at end (unset omits it)")
	cmd.Flags().IntVar(&outputTokens, "output-tokens", 0, "output-token count to record at end (unset omits it)")
	cmd.Flags().IntVar(&turns, "turns", 0, "turn count to record at end (unset omits it)")
	cmd.Flags().IntVar(&errorsCount, "errors", 0, "error count to record at end (unset omits it)")
	cmd.Flags().BoolVar(&resumeClaim, "resume-claim", false, "also write a resume claim before the end (a rotation): the next context recovers this worker by running team session start with no worker named")
	return cmd
}

func newCmdSessionList(f *cmdutil.Factory) *cobra.Command {
	var as, repo, pr, issue, commit, branch, memory string
	var customer, sessionType string
	var active bool
	var limit, offset int
	cmd := &cobra.Command{
		Use:     "list [--active] [--as <worker>] [--repo <r>] | (--pr | --issue | --commit | --branch) <ref> [-m <team-memory>]",
		Aliases: []string{"ls"},
		Short:   "List worker sessions — open sessions and provenance",
		Long: `List sessions, newest first, with each session's worker joined in.

WHOSE SESSIONS: every session the server lets you SEE, not only yours — the
sessions of Apps in any org you belong to, of Apps you own, and the ones
attributed to you. So rows from other people and other Apps are expected.
--app does not narrow a plain listing; --as <worker> (one worker) and
--repo <owner/repo> (the repository a session recorded at ` + "`session start`" + `)
do.

--active narrows to sessions that never ENDED, which is not the same as
team presence: no idle window ends a developer session. Only
` + "`session end`" + `, the same person's next bind of that worker,
or a hard deadline set at start does, so an abandoned one stays listed until
then. For "was this name driven recently, and does the server still count it
as taken", read ` + "`worker list`'s" + ` LAST RECORDED ACTIVITY. --as narrows to one
worker's sessions (server-side, via the worker binding on the session).
--active narrows client-side over the full list; plain listings page
server-side.

--pr <ref> is THE provenance query: which sessions produced this PR? It
looks the normalized ref up in the team worklog (` + "`session log`" + ` writes it)
and resolves each recorded session — several rows per PR are expected and
desirable (a PR spanning three sessions yields three transcripts).
--issue/--commit/--branch ask the same question of the other artifact
kinds. The worklog's App comes from the worktree binding, or from --app /
-m when running unbound. A recorded session that is no longer
visible to you still lists (id only), rather than being silently
dropped. The provenance JSON includes each matching worklog milestone with
its reported event-time model; the human output prints those milestones below
the session table. SESSION MODEL is the session's initial model and may differ
from a later milestone's REPORTED MODEL.`,
		Example: `  hadron team session list --active --as Iris --app acme.com:eng-team
  hadron team session list --repo acme/widgets
  # which sessions produced a PR or commit (refs as ` + "`session log`" + ` recorded them)
  hadron team session list --pr acme/widgets#371 --app acme.com:eng-team
  hadron team session list --commit acme/widgets@1234567 --app acme.com:eng-team`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			for _, flag := range []string{"customer", "type"} {
				if cmd.Flags().Changed(flag) {
					v, _ := cmd.Flags().GetString(flag)
					if strings.TrimSpace(v) == "" {
						return exitcode.Newf(exitcode.Usage, "--%s must not be empty", flag)
					}
				}
			}
			if limit < 0 || offset < 0 {
				return exitcode.Newf(exitcode.Usage, "--limit and --offset must be non-negative")
			}
			kind, ref := "", ""
			switch {
			case pr != "":
				kind, ref = "pr", pr
			case issue != "":
				kind, ref = "issue", issue
			case commit != "":
				kind, ref = "commit", commit
			case branch != "":
				kind, ref = "branch", branch
			}
			if ref != "" && (active || as != "" || repo != "" ||
				cmd.Flags().Changed("limit") || cmd.Flags().Changed("offset") || cmd.Flags().Changed("customer") || cmd.Flags().Changed("type")) {
				return exitcode.Newf(exitcode.Usage, "--%s is the worklog provenance query — it does not combine with --active/--as/--repo/--customer/--type/--limit/--offset", kind)
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			if ref != "" {
				return runProvenanceQuery(cmd, f, client, kind, ref, memory)
			}
			// cli#1653: sessionsPage has no App argument, so an explicit --app
			// cannot narrow this listing. Say so on stderr rather than let a
			// table of other Apps' sessions read as that App's. stdout and
			// --json are untouched; an ambient App (config, binding) is not an
			// explicit flag and prints nothing.
			if f.AppFlag != "" {
				fmt.Fprintf(f.IOStreams.ErrOut, "app: %s (from --app) — does not filter this listing by App (it only scopes --as worker-name lookup); without --as/--repo it lists every session you can see; narrow with --as <worker> or --repo <owner/repo>\n", f.AppFlag)
			}
			var asWorkerRef *string
			if as != "" {
				// The App scope for a worker NAME comes from --app / the App
				// context / the binding, like the other worker-taking commands.
				b, bErr := readBindingOrNilWithApp(ctx, f)
				if bErr != nil {
					b = nil
				}
				appScope, aErr := resolveTeamApp(ctx, f, b)
				if aErr != nil {
					appScope = ""
				}
				id, wErr := resolveWorkerID(ctx, client, appScope, as)
				if wErr != nil {
					return wErr
				}
				asWorkerRef = &id
			}

			sessions := []sessionDTO{}
			if active {
				// The active filter is client-side and needs the whole list;
				// --limit/--offset then slice the filtered result.
				err = scanSessionsFiltered(ctx, client, optStr(repo), asWorkerRef, changedString1337(cmd, "customer", customer), changedString1337(cmd, "type", sessionType), func(s gen.TeamSessionFields) bool {
					if s.EndedAt != nil {
						return true
					}
					sessions = append(sessions, sessionDTOFromFields(s, nil))
					return true
				})
				if err != nil {
					return err
				}
				if offset > 0 {
					if offset >= len(sessions) {
						sessions = []sessionDTO{}
					} else {
						sessions = sessions[offset:]
					}
				}
				if cmd.Flags().Changed("limit") && limit < len(sessions) {
					sessions = sessions[:limit]
				}
			} else if !cmd.Flags().Changed("limit") && !cmd.Flags().Changed("offset") {
				// No --limit/--offset: the whole list, not one server page
				// (cli#967).
				err = scanSessionsFiltered(ctx, client, optStr(repo), asWorkerRef, changedString1337(cmd, "customer", customer), changedString1337(cmd, "type", sessionType), func(s gen.TeamSessionFields) bool {
					sessions = append(sessions, sessionDTOFromFields(s, nil))
					return true
				})
				if err != nil {
					return err
				}
			} else {
				var lim, off *int
				if cmd.Flags().Changed("limit") {
					lim = &limit
				}
				if cmd.Flags().Changed("offset") {
					off = &offset
				}
				resp, err := sessionPage1337(ctx, client, optStr(repo), asWorkerRef, changedString1337(cmd, "customer", customer), changedString1337(cmd, "type", sessionType), lim, off)
				if err != nil {
					return api.MapError(err)
				}
				for _, s := range resp.SessionsPage.Items {
					if s == nil {
						continue
					}
					sessions = append(sessions, sessionDTOFromFields(s.TeamSessionFields, nil))
				}
				// The twin's real total (cli#1339); stdout and --json stay the bare array.
				first := 0
				if off != nil {
					first = *off
				}
				if len(sessions) == 0 {
					_, _ = fmt.Fprintf(f.IOStreams.ErrOut, "no sessions at offset %d (total %d)\n", first, resp.SessionsPage.Total)
				} else {
					_, _ = fmt.Fprintf(f.IOStreams.ErrOut, "showing %d-%d of %d\n", first+1, first+len(sessions), resp.SessionsPage.Total)
				}
				if resp.SessionsPage.HasMore {
					_, _ = fmt.Fprintf(f.IOStreams.ErrOut, "more: --offset %d\n", first+len(sessions))
				}
			}
			return output.Write(f.IOStreams, f.JSON, sessions, func(w io.Writer) error {
				// WORKER first, ROLE beside it, SESSION last (#486). The id
				// anchored the reader's eye while being the one value a human
				// cannot act on; it stays because `session end --session <id>`
				// and the worklog join need it, and stays FULL because a
				// truncated id breaks copy-paste into that flag — shortening is
				// only safe once --session learns prefix resolution, which is a
				// deliberate change rather than an assumption.
				// Resolved inside the render callback, never in RunE: --json does
				// not run this branch, so an agent path must not pay for a round
				// trip it never renders (the PR #504 rule).
				userLabel := sessionUserLabeller(ctx, client)
				t := output.NewTable(w, "WORKER", "ROLE", "USER", "REPO", "PR", "STARTED", "ENDED", "TOOL", "SESSION")
				for _, s := range sessions {
					pr := "—"
					if s.PRNumber != nil {
						pr = fmt.Sprintf("#%d", *s.PRNumber)
					}
					// A session whose worker is unreadable (or that predates
					// worker binding) shows the raw ids rather than nothing.
					worker := s.WorkerName
					if worker == nil {
						worker = s.WorkerID
					}
					if worker == nil {
						worker = s.AgentID
					}
					t.Row(output.SafeCell(dash(worker)), output.SafeCell(dash(s.boundRole())), output.SafeCell(userLabel(s.UserID)), output.SafeCell(dash(s.Repo)), output.SafeCell(pr), output.SafeCell(s.StartedAt), output.SafeCell(dash(s.EndedAt)), output.SafeCell(dash(s.Tool)), output.SafeCell(s.ID))
				}
				return t.Flush()
			})
		},
	}
	// NO BACKTICKS: cobra reads a backticked word in a usage string as the
	// flag's PLACEHOLDER name, so "see `worker list`" rendered the flag as
	// "--active worker list" (review:backticks-in-flag-usage-become-the-placeholder,
	// caught by TestFlagUsagePlaceholdersAreDeliberate).
	cmd.Flags().StringVar(&customer, "customer", "", "only sessions for this customer id (server-side)")
	cmd.Flags().StringVar(&sessionType, "type", "", "only sessions with this recorded type (server-side)")
	cmd.Flags().BoolVar(&active, "active", false, "only sessions that never ENDED — not presence; see worker list's LAST RECORDED ACTIVITY")
	cmd.Flags().StringVar(&as, "as", "", "only one worker's sessions (name within the team App, or worker id)")
	cmd.Flags().StringVar(&repo, "repo", "", "only sessions that recorded this repository at start (owner/repo)")
	cmd.Flags().StringVar(&pr, "pr", "", "provenance query: sessions behind this PR (number, owner/repo#N, or URL)")
	cmd.Flags().StringVar(&issue, "issue", "", "provenance query: sessions behind this issue")
	cmd.Flags().StringVar(&commit, "commit", "", "provenance query: sessions behind this commit")
	cmd.Flags().StringVar(&branch, "branch", "", "provenance query: sessions behind this branch")
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "explicit team-memory override for the provenance query (binding/--app are the defaults)")
	cmd.MarkFlagsMutuallyExclusive("pr", "issue", "commit", "branch")
	cmd.Flags().IntVar(&limit, "limit", 0, "max results (one page of that size); unset lists everything")
	cmd.Flags().IntVar(&offset, "offset", 0, "results to skip (one page, like --limit)")
	return cmd
}

// runProvenanceQuery answers "which sessions produced this artifact":
// normalize the ref, equality-match (ref, kind) in the worklog, resolve each
// recorded session. The worklog is the N:M join (D13/D14) — the denormalized
// Session columns are never consulted. Worker names come from the worklog
// rows themselves (TeamWorkItem.workerName, denormalized at write — #974),
// so no roster read is needed.
func runProvenanceQuery(cmd *cobra.Command, f *cmdutil.Factory, client graphql.Client, kind, ref, memory string) error {
	ctx := cmd.Context()
	// The binding supplies defaults (the worker's App, repo for bare numbers)
	// but the query must also run from an unbound checkout with -m or --app.
	b, _, err := readBinding(ctx)
	if err != nil {
		b = nil
	}
	// #399: the worklog read addresses the APP, and the binding records the
	// bound worker's App — so a bound worktree needs no flag. Precedence is
	// specificity: an explicit -m (resolved to ITS App — deliberately not
	// resolveTeamApp, which would let an ambient App context override the
	// memory the caller named, the Codex P1 on PR #409), then the explicit
	// --app flag, then the binding (appId, or a pre-#399 binding's team
	// memory), then the ambient App context.
	//
	// Each branch also names ITSELF (#481). Knowing the scope resolved is the
	// much less useful half — the reader needs to know WHICH branch answered,
	// because "-m you typed" and "a binding you forgot about" are the same
	// output otherwise. This chain deliberately differs from
	// resolveTeamAppScope's (see above), so the phrases are set here rather
	// than by reusing that helper, which would reintroduce the precedence bug
	// the comment above records.
	appRef := ""
	scope := appScope{}
	switch {
	case memory != "":
		appRef, err = appForTeamMemory(ctx, client, cmdutil.CanonicalMemoryRef(memory))
		scope.Source = "from -m"
	case f.AppFlag != "":
		appRef, err = cmdutil.CanonicalAppRef("--app", f.AppFlag)
		scope.Source = "from --app"
	case b != nil && b.AppID != "":
		appRef = b.AppID
		scope.Source, scope.Ambient = "from the worktree binding", true
	case b != nil && b.TeamMemory != "":
		appRef, err = appForTeamMemory(ctx, client, b.TeamMemory)
		scope.Source, scope.Ambient = "from the worktree binding's team memory", true
	default:
		if ambient, aerr := f.App(); aerr == nil && ambient != "" {
			appRef = ambient
			scope.Source, scope.Ambient = "from the App context", true
		}
	}
	scope.Ref = appRef
	if err != nil {
		return err
	}
	if appRef == "" {
		return exitcode.Newf(exitcode.Usage, "the provenance query reads a team App's worklog — pass --app <ref> or -m <team-memory> (or run it from a bound worktree)")
	}
	canonical, _, err := normalizeArtifactRef(kind, ref, defaultRepo(ctx, b))
	if err != nil {
		return exitcode.New(exitcode.Usage, err)
	}
	// #396: the dedicated provenance read replaces a generic findObjects loop
	// over the `worklog` collection. kind stays part of the match — PRs and
	// issues share GitHub's number space, so ref alone would mix an issue's
	// sessions into a PR's provenance — but the server now normalizes the ref
	// filter to the same canonical key it stored, so the client no longer has
	// to agree with it about spelling.
	type workerRef struct {
		id   *string
		name *string
	}
	sessionIDs := []string{}
	workerBySession := map[string]workerRef{}
	worklogBySession := map[string][]worklogMilestoneDTO{}
	seen := map[string]bool{}
	pageSize := sessionPageSize
	legacyWorklogSchema := false
	for offset := 0; ; {
		var total int
		off := offset
		var resp *gen.TeamWorkItemsResponse
		var werr error
		if !legacyWorklogSchema {
			resp, werr = gen.TeamWorkItems(ctx, client, appRef, nil, &canonical, &kind, nil, &pageSize, &off)
		}
		type worklogHit struct {
			sessionID, workerName string
			workerID              *string
			milestone             worklogMilestoneDTO
		}
		items := []worklogHit{}
		if legacyWorklogSchema || unsupportedWorklogModel(werr) {
			legacyWorklogSchema = true
			legacy, lerr := gen.TeamWorkItemsLegacy(ctx, client, appRef, nil, &canonical, &kind, nil, &pageSize, &off)
			if lerr != nil {
				return api.MapError(lerr)
			}
			total = legacy.TeamWorkItems.Total
			for _, it := range legacy.TeamWorkItems.Items {
				items = append(items, worklogHit{sessionID: it.SessionId, workerName: it.WorkerName, workerID: it.WorkerId,
					milestone: worklogMilestoneDTO{NodeID: it.NodeId, Action: it.Action, At: it.At, Tool: it.Tool}})
			}
		} else if werr != nil {
			return api.MapError(werr)
		} else {
			total = resp.TeamWorkItems.Total
			for _, it := range resp.TeamWorkItems.Items {
				items = append(items, worklogHit{sessionID: it.SessionId, workerName: it.WorkerName, workerID: it.WorkerId,
					milestone: worklogMilestoneDTO{NodeID: it.NodeId, Action: it.Action, At: it.At, Tool: it.Tool, Model: it.Model}})
			}
		}
		for _, it := range items {
			if it.sessionID != "" {
				worklogBySession[it.sessionID] = append(worklogBySession[it.sessionID], it.milestone)
			}
			if it.sessionID != "" && !seen[it.sessionID] {
				seen[it.sessionID] = true
				sessionIDs = append(sessionIDs, it.sessionID)
				ref := workerRef{id: it.workerID}
				if it.workerName != "" {
					name := it.workerName
					ref.name = &name
				}
				workerBySession[it.sessionID] = ref
			}
		}
		// Page to exhaustion — --pr promises the COMPLETE provenance set, and
		// an unbounded read is one default page (the issue-#23 rule).
		// Stop only on an empty page or a reached total, advancing by the rows
		// served — a short page is not the last one (cli#967).
		offset += len(items)
		if len(items) == 0 || offset >= total {
			break
		}
	}
	sessions := []sessionDTO{}
	for _, id := range sessionIDs {
		resp, err := gen.GetTeamSession(ctx, client, id)
		if err != nil {
			return api.MapError(err)
		}
		if resp.Session == nil {
			// The worklog names it but this principal can't read it — surface
			// the id rather than silently dropping the row (the nodes-list
			// visibility-gap rule applies to fan-outs like this one). The
			// worklog row still supplies the worker id + name, so the stub
			// keeps the actionable ref alongside the label.
			fmt.Fprintf(f.IOStreams.ErrOut, "note: session %s is recorded in the worklog but not visible to you\n", id)
			sessions = append(sessions, sessionDTO{ID: id, WorkerID: workerBySession[id].id, WorkerName: workerBySession[id].name, Worklog: worklogBySession[id]})
			continue
		}
		s := sessionDTOFromFields(resp.Session.TeamSessionFields, workerBySession[id].name)
		s.Worklog = worklogBySession[id]
		sessions = append(sessions, s)
	}
	return output.Write(f.IOStreams, f.JSON, sessions, func(w io.Writer) error {
		// #481: this command answers "who produced this artifact", and an empty
		// table used to answer THREE different questions identically — nobody
		// logged it, you are asking the wrong App, or the ref matched nothing.
		// Those want opposite reactions, and the inference a reader actually
		// draws from a bare header row is the one that is wrong: that the
		// worklog is broken.
		//
		// Both lines print BEFORE the payload and on an empty result, which is
		// precisely the case review:ambient-scope-must-report-its-source calls
		// the worst one: with zero rows there is not even data to cross-check
		// the scope against.
		if _, err := fmt.Fprintf(w, "app: %s (%s)\n", describeApp(ctx, f, scope.Ref), scope.Source); err != nil {
			return err
		}
		// Echo what the input NORMALIZED to, not what was typed. A reader who
		// pasted a URL can then see the repo and number the lookup actually
		// used — which is how a wrong-repo or wrong-number mistake becomes
		// self-diagnosable — and it confirms normalization ran at all.
		if _, err := fmt.Fprintf(w, "%s: %s\n", kind, canonical); err != nil {
			return err
		}
		if len(sessions) == 0 {
			// Say the true thing, which is NOT "no results". Work done outside
			// a worker session is invisible to the worklog by construction —
			// that is correct behaviour and worth knowing, rather than a
			// failure. Naming the App in the same breath covers the second
			// reading (wrong team) without claiming which of the two it is.
			_, err := fmt.Fprintf(w,
				"\nno worklog records — no worker session logged %s in this App.\n"+
					"That is not an error: work done outside a worker session is not recorded here.\n"+
					"If you expected a record, check the App above and the ref above.\n",
				canonical)
			return err
		}
		userLabel := sessionUserLabeller(ctx, client)
		// Same treatment as the listing table above (#486).
		t := output.NewTable(w, "WORKER", "ROLE", "USER", "TOOL", "HOST", "SESSION MODEL", "STARTED", "TRANSCRIPT", "SESSION")
		for _, s := range sessions {
			t.Row(output.SafeCell(dash(s.WorkerName)), output.SafeCell(dash(s.boundRole())), output.SafeCell(userLabel(s.UserID)), output.SafeCell(dash(s.Tool)), output.SafeCell(dash(s.Host)), output.SafeCell(dash(s.LLMModel)), output.SafeCell(s.StartedAt), output.SafeCell(dash(s.TranscriptPath)), output.SafeCell(s.ID))
		}
		if err := t.Flush(); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(w, "\nworklog milestones (reported model at record time):"); err != nil {
			return err
		}
		work := output.NewTable(w, "AT", "ACTION", "ARTIFACT TOOL", "REPORTED MODEL", "SESSION")
		for _, s := range sessions {
			for _, item := range s.Worklog {
				work.Row(output.SafeCell(item.At), output.SafeCell(item.Action), output.SafeCell(item.Tool), output.SafeCell(worklogModelLabel(item.Model, "worklog")), output.SafeCell(s.ID))
			}
		}
		return work.Flush()
	})
}

func strOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// sessionStartWorker is the worker as `session start` reports it: everything
// workerDTO carries EXCEPT the four fields the bind itself invalidates.
//
// This whole response is built from the PRE-MUTATION read, so every
// working-state field on it describes the moment BEFORE the bind:
//
//   - startSession CLAIMS the hold for a person (cor:agt:020:09 — "casting does
//     not hold; binding claims"), so heldByUserId/heldAt would tell a caller
//     `heldByUserId: null` immediately after the bind that set it (PR #504).
//   - startSession OPENS a session, so hasLiveSession would report `false`
//     immediately after the call that made it true, and lastActiveAt would
//     predate the stint being reported (PR #523 review, Codex P1). That one is
//     worse than stale: it is the NEGATION of the operation that just
//     succeeded, in the same document that reports its success.
//
// Omitted rather than re-read: `session start` reports the session it just
// created, not current staffing, and a round trip on the hot path to decorate
// fields nobody asked for is the wrong trade. `worker get` is the staffing read.
//
// Omitted rather than NULLED, and the four need different machinery to achieve
// that. The hold pair carries `omitempty` on workerDTO, so nil omits. The
// activity pair deliberately does NOT — a null there is load-bearing on
// `worker list`, where it is the signal that the read was gated — so nilling
// them here would publish `hasLiveSession: null`, i.e. "you are not permitted
// to know", which is a false account of why the value is missing. They are
// shadowed with omitempty instead: the outer fields sit at depth 0 and win over
// the embedded ones, so a nil drops the key entirely.
type sessionStartWorker struct {
	workerDTO
	// The bind changes the checking clock; do not publish a pre-bind status.
	CheckStatus *channelCheckDTO `json:"checkStatus,omitempty"`
	// Shadowing workerDTO's fields of the same name. Always nil in practice;
	// present only so encoding/json takes THESE tags rather than the embedded
	// ones. If either is ever populated here, it must come from a post-bind
	// read, not from `w`.
	HasLiveSession *bool   `json:"hasLiveSession,omitempty"`
	LastActiveAt   *string `json:"lastActiveAt,omitempty"`
}

func sessionStartWorkerDTO(w gen.WorkerFields) sessionStartWorker {
	dto := workerDTOFromFields(w)
	dto.HeldByUserID, dto.HeldAt = nil, nil
	dto.HasLiveSession, dto.LastActiveAt = nil, nil
	return sessionStartWorker{workerDTO: dto}
}

// resolveHandoff reads the continuity record from --handoff, --handoff-file, or
// stdin (`--handoff -`), returning "" when none was asked for.
//
// It deliberately does NOT reuse chat.ResolveBody, which the flag shape is
// modelled on: a chat body is REQUIRED and an empty one is an error, while a
// handoff is optional — ending a session without one is a normal thing to do,
// and the server treats an omitted handoff as "no continuity record" rather
// than a failure.
//
// What it keeps from that precedent is refusing an EXPLICIT empty: someone who
// typed --handoff "" or pointed at an empty file meant to write something, and
// silently ending with no record is the outcome #1029 exists to prevent.
// rescueHandoff spills a handoff the server did not accept, and tells the
// caller where it went and how to retry with it.
//
// `cor:agt:020:10` refuses the END when the handoff write fails, precisely so a
// transient failure cannot destroy "prose that exists nowhere else … at the
// moment its author has stopped working and cannot be asked to retype it".
// That protects the SESSION. It does not protect the PROSE, and this client had
// a path where the client itself was the destroyer: `--handoff -` drains stdin
// into memory, so a refused end discarded the only copy and the pipe was
// already consumed. The spec's own rationale, one layer below the layer it
// governs.
//
// Spills on ANY end failure, not only HANDOFF_WRITE_FAILED. A transport error
// leaves us unable to tell whether the handoff was written, and a spare file is
// cheap while retyping a stint's closing prose is not. Retrying against it is
// safe either way: the sequence is append-only per STINT, not per write, so a
// handoff already recorded is not duplicated by a second attempt
// (`cor:agt:020:10`).
//
// BEST EFFORT, and never masks the real error. A failure to spill is reported
// and the original error still returns — swapping the server's refusal for a
// local file-write error would hide the thing the caller has to act on.
// handoffRescue is what a failed end was carrying, and what a retry needs to
// reproduce the SAME invocation.
//
// A struct rather than five positional arguments: the two booleans-and-strings
// nearest each other (server, summary) are both "carry this across to the
// retry", and getting them the wrong way round would compile.
type handoffRescue struct {
	text string
	// src is where the prose came from, and it decides what the last-resort
	// branch may PRINT. Only a consumed stdin has no other copy.
	src       handoffSource
	sessionID string
	// server OVERRIDES the invocation's own --server in the printed retry.
	// Exactly one caller needs that and the reason is sharp (PR #528 review,
	// Codex): on a binding/server MISMATCH the invocation resolved the WRONG
	// deployment — that is what was refused — so composing the retry from it
	// would print a command carrying the rejected server plus an explicit
	// --session, which bypasses the very check that refused. Pasting it would
	// send the handoff to the wrong deployment, and to an unrelated session
	// there if ids overlap.
	server string
	// summary is carried so a retry reproduces the whole invocation. Dropping
	// it would let a pasted command succeed while silently leaving a label the
	// caller explicitly asked for unset (PR #528 review, Codex).
	summary string
	// answered: the server responded AND committed nothing, so the handoff is
	// definitely not recorded. False for a transport failure (the request may
	// have been applied and only the reply lost) and for a PARTIAL SUCCESS —
	// GraphQL returns data plus errors when a nested resolver fails after the
	// mutation ran, and this operation selects a nullable nested worker, so an
	// answer alone does not mean a refusal. See rescueHandoff.
	answered bool
}

// rescueHandoff spills a handoff the server did not record, and tells the
// caller where it went and how to retry with it.
//
// `cor:agt:020:10` refuses the END when the handoff write fails, precisely so a
// transient failure cannot destroy "prose that exists nowhere else … at the
// moment its author has stopped working and cannot be asked to retype it".
// That protects the SESSION. It does not protect the PROSE, and this client had
// a path where the client itself was the destroyer: `--handoff -` drains stdin
// into memory, so a refused end discarded the only copy and the pipe was
// already consumed. The spec's own rationale, one layer below the layer it
// governs.
//
// WHAT IT CLAIMS DEPENDS ON WHAT IT KNOWS (PR #528 review, Codex). A refusal
// the server ANSWERED means nothing was committed, and saying so is a fact. A
// transport failure means the end may have succeeded with only the reply lost,
// and asserting "NOT recorded" there is a claim about server state the client
// does not have — the more so because a later retry failing would then look
// like confirmation of data loss. The REMEDY is identical either way, because
// one stint records one handoff and a duplicate cannot be appended, so only the
// wording changes.
//
// BEST EFFORT, and never masks the real error. A failure to spill is reported
// and the original error still returns — swapping the server's refusal for a
// local file-write error would hide the thing the caller has to act on.
func rescueHandoff(f *cmdutil.Factory, r handoffRescue, cause error) error {
	if strings.TrimSpace(r.text) == "" {
		return cause // nothing was at risk
	}
	outcome := "may not have been recorded"
	if r.answered {
		outcome = "was NOT recorded"
	}
	path, werr := spillHandoff(r.text)

	// JSON MODE PUTS THIS INSIDE THE ERROR, NOT BESIDE IT (PR #528 review,
	// Codex P1). Under --json the error envelope `{"error":{…}}` is the
	// document the caller parses — on stdout since #334 (renderError) — so a
	// notice printed beside it lands on a stream the caller may not be reading,
	// on precisely the recovery path an agent most needs to read (cli#3521).
	// The human branch prints separately because there stderr carries no
	// document.
	//
	// Folded into the message rather than added as a new key: the `--json`
	// error shape is `{code, message}` for every command, and widening it from
	// one command's rescue path would be a contract change made in the wrong
	// place.
	if f.JSON {
		if werr != nil {
			return exitcode.New(exitcode.FromError(cause),
				fmt.Errorf("%w — the handoff %s and could not be saved locally either (%v). %s",
					cause, outcome, werr, strings.TrimSpace(lastResort(r))))
		}
		return exitcode.New(exitcode.FromError(cause),
			fmt.Errorf("%w — the handoff %s and was saved to %s; %s (safe to retry: one stint "+
				"records one handoff, so this cannot double-write)",
				cause, outcome, path, retryLine(f, r, path)))
	}

	if werr != nil {
		fmt.Fprintf(f.IOStreams.ErrOut,
			"! the handoff %s, and could not be saved locally either (%v).\n%s",
			outcome, werr, lastResort(r))
		return cause
	}
	fmt.Fprintf(f.IOStreams.ErrOut,
		"! the handoff %s. Saved it to %s\n"+
			"  %s\n"+
			"  (safe to retry — one stint records one handoff, so this cannot double-write.)\n",
		outcome, path, retryLine(f, r, path))
	return cause
}

// lastResort says how to recover the prose when even the spill failed.
//
// PRINTING IT IS THE LAST OPTION, not the first (PR #528 review, Codex). A
// handoff is a stint's working notes — what is blocked, what is half-done, which
// customer — and stderr is retained in CI logs and agent transcripts. Dumping it
// there when a perfectly good copy already exists is needless exposure of
// exactly the content this team is careful about elsewhere.
//
// So it is printed only when the prose genuinely has nowhere else to be: a
// CONSUMED STDIN. A --handoff-file still has its file (checked, not assumed —
// the spill may have failed because the disk filled, which could equally have
// truncated something else), and an inline --handoff was typed as an argument,
// so the caller's shell history or the agent's own context still holds it.
func lastResort(r handoffRescue) string {
	if r.src.path != "" {
		if _, err := os.Stat(r.src.path); err == nil {
			return "  Your handoff is unchanged at " + r.src.path + " — retry with --handoff-file.\n"
		}
		// The source is GONE, so the in-memory copy is now the only one. Checked
		// rather than assumed for exactly this reason: the spill may have failed
		// because the disk filled or the volume went away, and either could have
		// taken the source with it. Pointing at a file that is not there would
		// be the most confident possible way to lose the prose.
		return printableHandoff(r.text)
	}
	if !r.src.fromStdin {
		// Passed as an argument: the caller's shell history or the calling
		// process still has it, so print the remedy rather than the content.
		return "  Re-run with --handoff-file, or pass the same --handoff text again.\n"
	}
	// Consumed from a pipe and never displayed: there is no scrollback holding
	// it and it is gone when this process exits.
	return printableHandoff(r.text)
}

// printableHandoff renders the prose itself, delimited so multi-line text is
// separable from the diagnostics around it by eye and by script.
func printableHandoff(text string) string {
	return "  It is printed below because there is nowhere else it survives — copy it now.\n" +
		"----- handoff begins -----\n" + text + "\n----- handoff ends -----\n"
}

// retryLine renders the recovery command, carrying enough of the ORIGINAL
// invocation that running it targets the same thing and asks for the same
// outcome.
//
// TWO SHAPES, because "ready-to-run" is only a promise that can be kept on
// POSIX (PR #528 review, Codex). There, single-quoting makes every argument
// literal and the line is pasteable as printed. On Windows the arguments are
// listed as DATA instead: no quoting a Go process can apply survives both
// cmd.exe's %VAR% and PowerShell's $var expansion, and it cannot tell which it
// is talking to — so printing a command line there would be advertising a
// guarantee that does not hold, which is the defect this whole command exists
// to stop, applied to its own output.
//
// Without a session id there is no full command to give: the failure happened
// before one was resolved (no binding in this worktree, or an unreadable one).
// It names the flag as the thing the caller must supply instead of pretending
// to know it.
func retryLine(f *cmdutil.Factory, r handoffRescue, path string) string {
	server := r.server
	if server == "" {
		server, _ = f.Server()
	}
	// The placeholder is NOT quoted: it is a slot for the reader to fill, and
	// `'<id>'` reads like a value they should paste verbatim. Kept out of
	// shellQuote rather than special-cased inside it, so that function keeps
	// one job.
	session := "<id>"
	if r.sessionID != "" {
		session = shellQuote(r.sessionID)
	}
	if runtime.GOOS == "windows" {
		out := "retry `hadron team session end` with:"
		if server != "" {
			out += "\n            --server        " + server
		}
		// --json is carried because an agent chose it: a retry that succeeds
		// with human output breaks the parser waiting on the other end (PR #528
		// review, Codex).
		if f.JSON {
			out += "\n            --json"
		}
		if r.summary != "" {
			out += "\n            --summary       " + r.summary
		}
		out += "\n            --session       " + session +
			"\n            --handoff-file  " + path +
			"\n          (values shown raw — quote them as your shell requires)"
		if r.sessionID == "" {
			out += "\n          (this failed before a session was resolved, so supply the id)"
		}
		return out
	}
	args := "hadron team session end"
	if server != "" {
		args += " --server " + shellQuote(server)
	}
	if f.JSON {
		args += " --json"
	}
	if r.summary != "" {
		args += " --summary " + shellQuote(r.summary)
	}
	args += " --session " + session + " --handoff-file " + shellQuote(path)
	if r.sessionID == "" {
		return "retry:  " + args +
			"\n          (this failed before a session was resolved, so supply the id)"
	}
	return "retry:  " + args
}

// shellQuote makes an argument safe to paste into a POSIX shell.
//
// POSIX ONLY, deliberately, and the retry rendering below is what makes that
// honest: on Windows the command is not presented as pasteable at all.
//
// The history is worth keeping, because the second attempt looked right (PR
// #528 review, Codex, three times). Single-quoting is wrong on Windows —
// backslashes are the path separator, and cmd.exe reads single quotes as
// literal characters. Double quotes are ALSO wrong: cmd.exe still expands
// %VAR% inside them and PowerShell still expands $var, so a summary containing
// either is silently altered by the command that promised to reproduce the
// invocation. And a Go process cannot reliably tell which of the two shells it
// would be pasted into.
//
// So there is no double-quote rule that serves both, which means the fix is not
// better escaping — it is not claiming to have escaped. Inside single quotes on
// POSIX every character except `'` is literal, so that promise IS keepable
// there, and it is kept.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n\r\v\"'\\$`&;|<>()*?[]{}#~!=") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// spillHandoff writes the prose somewhere the caller can get it back.
//
// Cleans up after itself on failure and CHECKS Close (PR #528 review, Copilot).
// Close is part of the write, not a formality: a deferred, ignored Close can
// swallow a flush error, and this function's whole contract is that the path it
// returns holds the prose. Returning a path to a truncated file would be the
// reassurance-without-the-thing failure, in the one place a caller has nothing
// else left to fall back on.
func spillHandoff(text string) (string, error) {
	f, err := os.CreateTemp("", "hadron-handoff-*.md")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		_ = os.Remove(name) // no half-written file left claiming to be a handoff
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// handoffSource says where the prose came from, which decides what the
// last-resort branch may print (PR #528 review, Codex).
type handoffSource struct {
	path      string // non-empty when it came from --handoff-file
	fromStdin bool   // `--handoff -`: consumed, and held nowhere else
}

// resolveHandoff takes the handoff text. A handoff is a DOCUMENT (#648), so
// `--handoff -` from an interactive terminal is refused before anything is
// read: the line discipline can truncate it, and a truncated handoff is the
// lost continuity it exists to prevent. Refusing here, first, leaves nothing
// taken and so nothing for rescueHandoff to save.
func resolveHandoff(cmd *cobra.Command, handoff, handoffFile string, stdin io.Reader, stdinIsTerminal bool) (string, handoffSource, error) {
	changed := cmd.Flags().Changed
	if !changed("handoff") && !changed("handoff-file") {
		return "", handoffSource{}, nil
	}
	var text string
	var src handoffSource
	switch {
	case changed("handoff-file"):
		data, err := os.ReadFile(handoffFile) // #nosec G304 — an operator-supplied path is the point
		if err != nil {
			return "", handoffSource{}, exitcode.Newf(exitcode.Usage, "reading --handoff-file: %v", err)
		}
		text, src.path = string(data), handoffFile
	case handoff == "-":
		if err := cmdutil.RefuseDocumentStdinFromTerminal(stdinIsTerminal, "--handoff -", "--handoff-file"); err != nil {
			return "", handoffSource{}, err
		}
		data, err := io.ReadAll(stdin)
		if err != nil {
			return "", handoffSource{}, exitcode.Newf(exitcode.Usage, "reading the handoff from stdin: %v", err)
		}
		text, src.fromStdin = string(data), true
	default:
		text = handoff
	}
	if strings.TrimSpace(text) == "" {
		return "", handoffSource{}, exitcode.Newf(exitcode.Usage,
			"the handoff is empty — write what the next driver needs, or omit --handoff to end without a continuity record")
	}
	return text, src, nil
}

// describeSessionUser renders a session's USER cell as the person's URN
// (hadron-cli#455).
//
// The raw `userId` the column used to print — `019d28f166d979d09438cd92e832194c`
// — is a PK: unrecognisable, unpronounceable, and not accepted by anything a
// reader would type next. `hrn:user:holger` is both readable and addressable,
// which is the same argument `worker list` already made for showing the worker
// URN instead of AGENT ID.
//
// BEST-EFFORT, like describeApp: this decorates a render and never gates one.
// An unreadable user, a failed lookup, or a user with no URN (the server
// composes it from the handle, so a handle-less account has none) all degrade
// to the id already in hand — which is strictly what the column showed before,
// so the worst case is today's behaviour rather than a blank cell.
//
// Deliberately NOT a friendly label like describeHolder's `Name (@handle)`.
// That is the right shape for HELD BY, where the question is "who do I ask";
// here the question is "who produced this", the answer travels into a PR
// comment or another command, and review:entity-fields-not-display-labels is
// explicit that a display label drops the actionable ref. The URN is both.
func describeSessionUser(ctx context.Context, client graphql.Client, userID string) string {
	if userID == "" {
		return ""
	}
	resp, err := gen.GetUser(ctx, client, userID)
	if err != nil || resp.User == nil {
		return userID
	}
	if resp.User.Urn == nil || *resp.User.Urn == "" {
		return userID
	}
	return *resp.User.Urn
}

// sessionDescriber decorates a copy for narration only. It reuses the same
// best-effort, memoized user-URN lookup as session tables; lookup failures must
// not change the separate driver-read/liveness decision or the wire DTO.
func sessionDescriber(label func(*string) string) func(*gen.TeamSessionFields) string {
	return func(s *gen.TeamSessionFields) string {
		cp := *s
		if s.UserId != nil && *s.UserId != "" {
			user := label(s.UserId)
			cp.UserId = &user
		}
		return describeSession(&cp)
	}
}

// sessionUserLabeller memoizes describeSessionUser across a table.
//
// Memoization is what makes the per-row read affordable rather than a clever
// extra: `Session` has no nested `user` (unlike `worker`, which #980 nested for
// exactly this reason), and `UserFilter` takes only a `query` string, so there
// is no batch-by-ids call to make. What saves it is the shape of the data —
// a team's sessions are driven by a handful of people, so a hundred rows
// resolve to two or three distinct lookups.
//
// It reuses holderLabeller rather than growing a second cache with the same
// body; that helper is already the memoizing wrapper `worker list` drives.
func sessionUserLabeller(ctx context.Context, client graphql.Client) func(*string) string {
	label := holderLabeller(func(id string) string {
		return describeSessionUser(ctx, client, id)
	})
	return func(id *string) string {
		if id == nil || *id == "" {
			return "—"
		}
		return label(*id)
	}
}

// isDefinitiveRefusal reports whether err proves the server REFUSED the call,
// so that nothing it asked for was applied. A positive refusal needs all of:
// the server answered with a GraphQL error envelope, the mapped exit is in
// the refusal family, the envelope did not ride a 5xx, and it is not an
// internal fault. Anything else — a lost or undecodable answer, a bare HTTP
// error, a gateway 502/504 carrying a JSON `errors` list — proves nothing about
// whether the call landed (cli#1495).
func isDefinitiveRefusal(err error) bool {
	return len(api.ServerMessages(err)) > 0 &&
		pointerRefusalExit(exitcode.FromError(api.MapError(err))) &&
		!api.FromNon200Envelope(err) &&
		!api.HasErrorCode(err, api.InternalServerErrorCode)
}

// pointerRefusalExit reports whether a mapped exit code belongs to the family
// a server REFUSAL maps to (usage 2, auth 3, not found 4, conflict 5, forbidden 8).
// Anything else — an unavailable answer (7), a generic failure (1), or a code
// outside the family
// — proves nothing about whether the update landed (cli#1495).
func pointerRefusalExit(code int) bool {
	switch code {
	case exitcode.Usage, exitcode.AuthRequired, exitcode.NotFound, exitcode.Conflict, exitcode.Forbidden:
		return true
	}
	return false
}
