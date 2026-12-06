// Package team implements `hadron team ...` — the team-coordination
// surface (#369, re-keyed to the Worker model in #428 / hadron-server#974).
// An Agent carries role metadata and a compiled boot-prompt pointer; the named identity
// ("Iris") is a WORKER, the casting of an installed Agent into an App
// (cor:dmo:050:11).
//
// TWO facts about a name, and they are not the same one (cor:agt:020:09,
// hadron-cli#487). HELD is whose name it is: held by a PERSON, freed only by
// an explicit release, and what decides whether you may bind. LIVE is whether
// a worker session is open on it right now — derived from an unended Session,
// only ever a question about a name already yours, and never a claim that
// anybody is at the keyboard, since a worker session outlives the chat session
// that started it. An earlier version of this comment called the second one
// "taken right now"; that word named both facts at once, which is the defect
// #487 was filed for.
package team

import (
	"context"
	"strings"

	"github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// NewCmdTeam builds the `hadron team` command group.
func NewCmdTeam(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "team <command>",
		Short: "Team coordination: workers and coding sessions",
		Long: `Coordinate a team of humans and AI agents. A team IS an App:
the installed agents are its cast pool, and its staff are
WORKERS — named castings of an installed agent ("Iris", the backend-engineer
agent cast into this App). A worker is re-driven across many sessions — by
the same or a different human; a session binds the current git worktree to a
worker and records provenance (host, tool, transcript path) so a merged PR
traces back to the session that produced it.

Server-supplied table cells and composition headcount labels replace terminal
control, format and line/paragraph separator characters with spaces. Cells are
limited to 256 runes including a final ellipsis when shortened; --json retains
the original values. Use --json when a complete long value is needed.

GETTING STARTED — standing up a team, in order

Two of the steps are not in this group, so the sequence is not discoverable
from ` + "`hadron team --help`" + ` alone.

  1. hadron agent create --org <org> --name backend-engineer \
       --persona-role backend-engineer
       Create the role Agent, then write boot:source (role boot-prompt) in
       its system memory. Compile with hadron agent compile and approve
       with hadron node approve before serving it.

       Adding a role to a team App you ALREADY have? Pass
       --install-into <app> here and skip step 2 — a new agent is in no
       App's cast pool, so without an install step 4 cannot reach it.

  2. hadron app install --org <org> --agent <agent> --name "<Team>"
       The team APP. ` + "`app agent add`" + ` installs further role agents into
       it; the AppAgent join is the cast pool (` + "`app agent list`" + `).

  3. hadron team role create <role> [--description <d>]
       (optional) A role definition — a label and a description. It used to
       carry a name register the cast allocated from; that is gone, so this
       step no longer affects step 4 and is purely documentation of what the
       role is for.

  4. hadron team worker cast --app <app> --role <role> --name <Name>
       The named identity. The server resolves the agent (--role picks the
       single installed agent with that persona role; --agent names one
       directly), takes the name, binds the template, and provisions the
       worker's working memory. --name is REQUIRED: the name is PERMANENT
       per App, so it is chosen rather than derived —
       preview the irreversible part first with worker cast --dry-run.

  5. hadron team session start --as <worker>
       Binds this worktree. The session is App-bound through the worker,
       and the binding records the worker's App as the worklog home — so
       ` + "`session log`" + ` records milestones with no flags at all.

  6. hadron team init                                 (optional)
       Asks the server to converge the collection schemas it owns — the
       App resolves its own team memory. NOT a precondition for
       anything — useful to repair a memory declared by an older CLI.

Check any of it with ` + "`hadron team worker list --app <app>`" + ` (the staff)
and ` + "`hadron app agent list <app>`" + ` (the installed cast pool).`,
	}
	cmd.AddCommand(newCmdTeamPush(f))
	cmd.AddCommand(newCmdInit(f))
	cmd.AddCommand(newCmdWorker(f))
	cmd.AddCommand(newCmdRole(f))
	cmd.AddCommand(newCmdSession(f))
	cmd.AddCommand(newCmdTeamChat(f))
	cmd.AddCommand(newCmdTeamRegister(f))
	cmd.AddCommand(newCmdTeamChannel(f))
	cmd.AddCommand(newCmdAttention(f))
	cmd.AddCommand(newCmdTeamTask(f))
	cmd.AddCommand(newCmdTeamPRAlias(f))
	cmd.AddCommand(newCmdTeamRoster(f))
	cmd.AddCommand(newCmdTeamComposition(f))
	cmd.AddCommand(newCmdTeamEvents(f))
	cmd.AddCommand(newCmdTeamAlarms(f))
	cmd.AddCommand(newCmdTeamAlarm(f))
	cmd.AddCommand(newCmdTeamAvailability(f))
	cmd.AddCommand(newCmdTeamUtilization(f))
	cmd.AddCommand(newCmdTeamMetrics(f))
	cmd.AddCommand(newCmdTeamStallSchedule(f))
	cmd.AddCommand(newCmdTeamSaturationWakeRoles(f))
	cmd.AddCommand(newCmdTeamRoleLists(f))
	cmd.AddCommand(newCmdTeamDeliverySettings(f))
	cmd.AddCommand(newCmdTeamTicker(f))
	cmd.AddCommand(newCmdTeamExternalTasks(f))
	cmd.AddCommand(newCmdTeamStop(f))
	cmd.AddCommand(newCmdTeamPause(f, true), newCmdTeamPause(f, false))
	cmd.AddCommand(newCmdTeamWakes(f))
	cmd.AddCommand(newCmdTeamWakeSettings(f))
	cmd.AddCommand(newCmdTeamHost(f))
	cmd.AddCommand(newCmdTeamApp(f))
	cmd.AddCommand(newCmdTeamReviewStats(f))
	cmd.AddCommand(newCmdTeamHealth(f))
	cmd.AddCommand(newCmdTeamDark(f))
	cmd.AddCommand(newCmdTeamUsage(f))
	cmd.AddCommand(newCmdTeamGrant(f))
	cmd.AddCommand(newCmdTeamRouter(f))
	return cmd
}

// workerDTO is the stable --json shape for a worker.
type workerRefDTO struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	URN  *string `json:"urn"`
}

func reportingRef(w gen.WorkerReportingRefFields) *workerRefDTO {
	return &workerRefDTO{ID: w.Id, Name: w.Name, URN: w.Urn}
}

func reportsToLabel(ref *workerRefDTO, retired bool, known bool) string {
	if !known {
		return "? (unavailable)"
	}
	if ref == nil {
		return "-"
	}
	label := ref.Name
	if label == "" {
		label = ref.ID
	}
	if retired {
		label += " (retired)"
	}
	return label
}

type workerDTO struct {
	ReportsTo        *workerRefDTO `json:"reportsTo"`
	ReportsToRetired bool          `json:"reportsToRetired"`
	// TeamPlacement is the recorded reporting CHOICE (cli#933): REPORTS_TO,
	// NO_TEAM or UNSET. NOT omitempty: null means WITHHELD from this caller
	// (access-masked) and is never UNSET or NO_TEAM, nor derived from a null
	// reportsTo.
	TeamPlacement *string `json:"teamPlacement"`
	ID            string  `json:"id"`
	// URN is the worker's address (#991), keyed on the permanent derived
	// slug. Null when the App's URN predates the flat grammar-v2 arity it
	// needs, so consumers must tolerate its absence.
	URN *string `json:"urn"`
	// PortalURL is the server-built link that opens this worker
	// (hadron-server#1026, cor:api:230:01) — the one to COPY when signing
	// anything published outside the team, rather than assembling
	// <origin>/app/u/<urn> by hand. Null means the deployment has no usable web
	// origin, or there is no URN to build from; both render as nothing and
	// neither is a cue to compose one.
	PortalURL *string `json:"portalUrl"`
	Slug      string  `json:"slug"`
	AppID     string  `json:"appId"`
	AgentID   string  `json:"agentId"`
	Name      string  `json:"name"`
	Role      *string `json:"role"`
	Prompt    *string `json:"prompt"`

	// Signature / Trailer are the raw per-worker templates (cli#916 C4,
	// cor:agt:040:04), unrendered. NOT omitempty: null means WITHHELD (the
	// read gate masked it), and "" is a real, empty template (D8), so the
	// key must stay to carry the difference.
	Signature *string `json:"signature"`
	Trailer   *string `json:"trailer"`
	// BootPromptRef / BootPromptTargetDeleted are the worker's boot-prompt
	// pointer (cli#916 C2, #2045 S8). NOT omitempty: both null means unset OR
	// withheld, and the CLI cannot tell which.
	BootPromptRef           *string `json:"bootPromptRef"`
	BootPromptTargetDeleted *bool   `json:"bootPromptTargetDeleted"`
	// Repos is the ROLE's repo affinity, resolved (#1024). A SOFT signal —
	// `session start` warns on a mismatch and never refuses. Empty is the
	// answer to every uncertainty (no role, no definition, unreadable memory,
	// or a denied read), so it means "never warn" and NOT "unconfigured";
	// there is deliberately no way to tell those apart, since both mean the
	// same thing to a caller. Initialized to []string{} so it renders as []
	// rather than null.
	Repos    []string `json:"repos"`
	MemoryID *string  `json:"memoryId"`
	// Family is the bound session's model family as the server sends it
	// (hadron-cli#887); same semantics as workerRosterDTO.Family.
	Family *string `json:"family"`
	// HeldByUserID / HeldAt are the HOLD (cor:agt:020:09): whose name this is.
	// The user ID rather than a rendered name, per
	// review:entity-fields-not-display-labels — a label drops the actionable
	// ref, and this one addresses a person a caller may need to contact.
	//
	// Both are masked to null on deny, so absence means "unheld OR not visible
	// to you". There is deliberately NO `held bool` convenience field beside
	// them: it would read as a settled fact and silently answer "no" to a
	// caller who simply cannot see.
	HeldByUserID *string `json:"heldByUserId,omitempty"`
	HeldAt       *string `json:"heldAt,omitempty"`
	// hadron-cli#487 / hadron-server#1086. NOT omitempty, deliberately, and
	// unlike the two above: null on hasLiveSession is the load-bearing answer
	// on this type — it is the signal that says every other working-state null
	// on the row is a mask rather than an absence. A key that vanishes cannot
	// carry that, because an absent key is indistinguishable from a client that
	// did not ask. lastActiveAt keeps its company for the same reason: the pair
	// is read together or not at all.
	//
	// null      → not permitted to know (the read gate masked it)
	// false     → no worker session is open on this name right now
	// true      → one is; which is NOT a claim that anyone is at the keyboard
	HasLiveSession *bool `json:"hasLiveSession"`
	// null on a PERMITTED read (hasLiveSession != null) means never driven —
	// the state hadron-cli#487 was filed for. Under-reports on a reaped
	// session, on purpose and in the safe direction; see the fragment comment
	// in team.graphql, which is read from the resolver rather than from the
	// field's SDL description.
	LastActiveAt *string          `json:"lastActiveAt"`
	CheckStatus  *channelCheckDTO `json:"checkStatus"`
	RetiredAt    *string          `json:"retiredAt"`
	RetiredBy    *string          `json:"retiredBy"`
	CreatedAt    string           `json:"createdAt"`
	CreatedBy    *string          `json:"createdBy"`
	// Retired is the convenience read of retiredAt — a retired worker stops
	// authoring and takes no new sessions; its name stays reserved forever.
	// (Contrast HeldByUserID above, which gets no such convenience and says
	// why: retiredAt is never masked, so its absence is unambiguous.)
	Retired bool `json:"retired"`
}

func workerDTOFromFields(w gen.WorkerFields) workerDTO {
	dto := workerDTO{
		ID: w.Id, URN: w.Urn, PortalURL: w.PortalUrl, Slug: w.Slug, AppID: w.AppId, AgentID: w.AgentId,
		Name: w.Name, Role: w.Role,
		Prompt:    w.Prompt,
		Signature: w.Signature, Trailer: w.Trailer,
		BootPromptRef: w.BootPromptRef, BootPromptTargetDeleted: w.BootPromptTargetDeleted,
		Repos: nonNilRepos(w.Repos), MemoryID: w.MemoryId, Family: w.Family,
		HeldByUserID: w.HeldByUserId, HeldAt: w.HeldAt,
		HasLiveSession: w.HasLiveSession, LastActiveAt: w.LastActiveAt,
		RetiredAt: w.RetiredAt, RetiredBy: w.RetiredBy,
		CreatedAt: w.CreatedAt, CreatedBy: w.CreatedBy,
		Retired: w.RetiredAt != nil,
	}
	if w.CheckStatus != nil {
		dto.CheckStatus = channelCheckFromFields(w.CheckStatus.ChannelCheckFields)
	}
	if w.ReportsTo != nil {
		dto.ReportsTo = reportingRef(w.ReportsTo.WorkerReportingRefFields)
	}
	dto.ReportsToRetired = w.ReportsToRetired
	dto.TeamPlacement = placementString(w.TeamPlacement)
	return dto
}

// workerRosterDTO is the stable --json shape of `worker list` (#459): every
// workerDTO field EXCEPT prompt.
//
// The key is OMITTED, not nulled. Nulling it would preserve the shape while
// silently handing a reader who wanted the briefing nothing at all — a wrong
// answer that looks like an answer, which is worse than an honest absence.
// `worker get` is the prompt surface, as the shipped task nodes already say.
type workerRosterDTO struct {
	ReportsTo        *workerRefDTO `json:"reportsTo"`
	ReportsToRetired bool          `json:"reportsToRetired"`
	// TeamPlacement: same field and null-means-withheld semantics as workerDTO.
	TeamPlacement *string `json:"teamPlacement"`
	ID            string  `json:"id"`
	URN           *string `json:"urn"`
	// PortalURL is the server-built link that opens this worker
	// (cor:api:230:01). Null is a defined answer — no usable web origin on the
	// deployment, or no URN to build one from — and it stays null: the CLI
	// never composes a replacement, which is the defect the field exists to
	// remove. URN beside it is unaffected by the link's absence.
	PortalURL *string `json:"portalUrl"`
	Slug      string  `json:"slug"`
	AppID     string  `json:"appId"`
	AgentID   string  `json:"agentId"`
	Name      string  `json:"name"`
	Role      *string `json:"role"`

	// Same field and same [] semantics as workerDTO.Repos.
	Repos    []string `json:"repos"`
	MemoryID *string  `json:"memoryId"`
	// hadron-cli#887: the bound session's model family as the server sends it.
	// Null is unknown and stays null; never inferred from a tool or host.
	Family *string `json:"family"`
	// hadron-cli#487 — the four the roster needs to answer "is anyone actually
	// driving these names". Same keys, same spellings and same semantics as
	// workerDTO above, including the omitempty split: an entity that answers
	// one shape on `worker get` and another on `worker list` is what an agent
	// has to special-case, which is the rule this projection already follows
	// for portalUrl.
	HeldByUserID   *string `json:"heldByUserId,omitempty"`
	HeldAt         *string `json:"heldAt,omitempty"`
	HasLiveSession *bool   `json:"hasLiveSession"`
	LastActiveAt   *string `json:"lastActiveAt"`
	// hadron-cli#993: self-reported model and the server-derived advisory
	// tier, as the server sends them (null stays null).
	Model           *string `json:"model"`
	ModelReportedAt *string `json:"modelReportedAt"`
	Tier            *string `json:"tier"`
	RetiredAt       *string `json:"retiredAt"`
	RetiredBy       *string `json:"retiredBy"`
	CreatedAt       string  `json:"createdAt"`
	CreatedBy       *string `json:"createdBy"`
	Retired         bool    `json:"retired"`
}

func workerRosterDTOFromFields(w gen.WorkerRosterFields) workerRosterDTO {
	dto := workerRosterDTO{
		ID: w.Id, URN: w.Urn, PortalURL: w.PortalUrl, Slug: w.Slug, AppID: w.AppId, AgentID: w.AgentId,
		Name: w.Name, Role: w.Role,
		Repos:          nonNilRepos(w.Repos),
		MemoryID:       w.MemoryId,
		Family:         w.Family,
		HeldByUserID:   w.HeldByUserId,
		HeldAt:         w.HeldAt,
		HasLiveSession: w.HasLiveSession,
		LastActiveAt:   w.LastActiveAt,
		Model:          w.Model, ModelReportedAt: w.ModelReportedAt, Tier: w.Tier,
		RetiredAt: w.RetiredAt, RetiredBy: w.RetiredBy,
		CreatedAt: w.CreatedAt, CreatedBy: w.CreatedBy,
		Retired: w.RetiredAt != nil,
	}
	if w.ReportsTo != nil {
		dto.ReportsTo = reportingRef(w.ReportsTo.WorkerReportingRefFields)
	}
	dto.ReportsToRetired = w.ReportsToRetired
	dto.TeamPlacement = placementString(w.TeamPlacement)
	return dto
}

// placementString copies a returned teamPlacement as the server sent it; nil
// stays nil (WITHHELD), never defaulted to UNSET.
func placementString(p *gen.WorkerTeamPlacement) *string {
	if p == nil {
		return nil
	}
	s := string(*p)
	return &s
}

// workerRefName is the readable name for a reporting head in placement text:
// the name (not an id) when the readback carries a reporting head, else nil.
func workerRefName(r *workerRefDTO) *string {
	if r == nil {
		return nil
	}
	return &r.Name
}

const workerPageSize = 200

// scanWorkerRoster pages one App's staff for `worker list` (#459), retired
// workers included (hidden client-side), to exhaustion (the issue-#23 rule),
// on the roster projection: no prompt.
// Kept separate rather than parameterised: the two return different generated
// types, and a shared helper would have to erase that difference to a
// lowest-common shape, which is what dragged the prompt into the roster in the
// first place.
func scanWorkerRoster(ctx context.Context, client graphql.Client, appRef string) ([]gen.WorkerRosterFields, error) {
	includeRetired := true
	workers := []gen.WorkerRosterFields{}
	limit := workerPageSize
	for offset := 0; ; {
		off := offset
		resp, err := gen.WorkersRoster(ctx, client, appRef, &includeRetired, &limit, &off)
		if err != nil {
			return nil, api.MapError(err)
		}
		if resp.Workers == nil {
			return workers, nil
		}
		for _, w := range resp.Workers.Items {
			if w == nil {
				continue
			}
			workers = append(workers, w.WorkerRosterFields)
		}
		offset += len(resp.Workers.Items)
		if len(resp.Workers.Items) < workerPageSize || offset >= resp.Workers.Total {
			return workers, nil
		}
	}
}

// resolveWorker turns a worker name or a worker id into the worker row.
// Names are App-scoped (unique per App, case-insensitively — cor:agt:020:02),
// so a name needs an App to resolve in: appRef may be empty, in which case
// only the App-free spellings can succeed: the worker's URN (#991 — keyed on
// its derived permanent slug) or its id, both of which `worker(ref:)` takes.
// The name pass sees retired workers too — retiring must not make
// `worker get Iris` a not-found.
//
// The name pass is ONE read: worker(appRef:, ref:) resolves the name within
// the App server-side (cli#1459). It used to page the App's whole staff with
// every worker's boot briefing, 3.4 MB and ~13 s of server time on a
// 100-worker App (hadron-server#2970). A caller that needs only the id uses
// resolveWorkerID, whose name read selects nothing else.
func resolveWorker(ctx context.Context, client graphql.Client, appRef, arg string) (gen.WorkerFields, error) {
	_, w, err := lookupWorker(ctx, client, appRef, arg, true)
	if err != nil {
		return gen.WorkerFields{}, err
	}
	return *w, nil
}

// resolveWorkerID is resolveWorker for a caller that needs only the worker's
// id (a filter, a ref to pass on): the same lookup and the same refusals,
// without reading the worker's row and briefing on the name path.
func resolveWorkerID(ctx context.Context, client graphql.Client, appRef, arg string) (string, error) {
	id, _, err := lookupWorker(ctx, client, appRef, arg, false)
	return id, err
}

// lookupWorker is the shared lookup. It returns the worker's id, and its full
// row unless `full` is false and the name path answered (the URN and id paths
// read the row anyway). With full=true the row is never nil on success.
func lookupWorker(ctx context.Context, client graphql.Client, appRef, arg string, full bool) (string, *gen.WorkerFields, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "", nil, exitcode.Newf(exitcode.Usage, "empty worker reference")
	}
	// A worker URN addresses ONE casting App-independently (#991/#445), so it
	// dispatches FIRST — before any ambient App scope. Scanning an App's staff
	// ahead of it would let a stale, uninstalled or unreadable --app/context
	// break a ref that is by construction self-contained, and would then bury
	// the real error under "no worker … in this App" (PR #446 review).
	if strings.HasPrefix(strings.ToLower(arg), "hrn:worker:") {
		resp, err := gen.GetWorker(ctx, client, arg)
		if err != nil {
			return "", nil, api.MapError(err)
		}
		if resp.Worker == nil {
			return "", nil, exitcode.Newf(exitcode.NotFound, "no worker has that ref (the ref given is not shown)")
		}
		return resp.Worker.Id, &resp.Worker.WorkerFields, nil
	}
	if appRef != "" {
		// One read, the name resolved server-side within the App: unique per
		// App by the database's lower(), retired workers included, and an id
		// in `arg` wins over appRef exactly as the old scan's id match and id
		// fallback did. Denial, an unresolvable App and absence all refuse
		// WORKER_NOT_FOUND by design (no roster oracle), so that code is the
		// not-found answer; anything else (auth, transport) is itself.
		var (
			id  string
			row *gen.WorkerFields
		)
		if full {
			resp, err := gen.GetWorkerInApp(ctx, client, appRef, arg)
			if err == nil && resp.Worker != nil {
				id, row = resp.Worker.Id, &resp.Worker.WorkerFields
			} else if err != nil && !api.HasErrorCode(err, "WORKER_NOT_FOUND") {
				return "", nil, api.MapError(err)
			}
		} else {
			resp, err := gen.GetWorkerIdInApp(ctx, client, appRef, arg)
			if err == nil && resp.Worker != nil {
				id = resp.Worker.Id
			} else if err != nil && !api.HasErrorCode(err, "WORKER_NOT_FOUND") {
				return "", nil, api.MapError(err)
			}
		}
		if id == "" {
			return "", nil, exitcode.Newf(exitcode.NotFound,
				"no worker in this App has that name or ref (the one given is not shown) — `hadron team worker list` shows the staff")
		}
		return id, row, nil
	}
	// No App to look in: only an id (or URN, above) can resolve.
	resp, err := gen.GetWorker(ctx, client, arg)
	if err == nil && resp.Worker != nil {
		return resp.Worker.Id, &resp.Worker.WorkerFields, nil
	}
	// The id lookup was the ONLY lookup, so its failure is the answer — but
	// WHICH failure decides what to say, so branch on the CODE rather than
	// on err != nil (#464). A name-shaped argument is never a valid id, so
	// this lookup always errors for the very input the message below was
	// written for; keying on presence made that message unreachable and
	// leaked `input:3: worker Worker not found.` instead.
	//
	// #566 has since removed that prefix, so the same regression today
	// would leak a tidy `Worker not found.` — which is WORSE for this
	// guard, not better. The old leak announced itself as machinery and
	// invited a fix; the clean one reads like a deliberate message and
	// would survive review. The branch below is what produces the sentence
	// that actually helps (it names the ref AND tells the caller about
	// --app), and it is load-bearing independently of how the server's
	// refusal is packaged.
	//
	// WORKER_NOT_FOUND is what the server returns for every "cannot resolve
	// this ref" shape — verified live against a bare name, a malformed ref,
	// and a well-formed URN that does not exist. Anything else (auth,
	// transport, 5xx) still surfaces as itself, which is the outage-honesty
	// the original comment protects: an outage must not read as "the worker
	// does not exist".
	if err != nil && !api.HasErrorCode(err, "WORKER_NOT_FOUND") {
		return "", nil, api.MapError(err)
	}
	// Covers BOTH readings of the argument rather than guessing which was
	// meant (PR #483 review). An id that does not exist returns the same
	// WORKER_NOT_FOUND as a name with no scope, and --app cannot make a
	// nonexistent id resolve — so advising it alone would misdirect every
	// id-based caller. resolveWorker is shared by worker get/retire/rm and
	// `session start --as`, all of which take name-or-id, so one message
	// serves all of them.
	//
	// Deliberately NOT shape-sniffing the argument to pick a branch: worker
	// names are free-form, so no name-vs-id test is safe, and guessing is
	// the smell review:no-hand-parsed-ref-labels exists to catch.
	return "", nil, exitcode.Newf(exitcode.NotFound,
		"no worker found (the ref given is not shown) — if that is a NAME it resolves only within an App, so pass --app <ref> (or set an App context); an id or URN (hrn:worker:…) needs no App scope, so if you passed one, nothing by that ref exists")
}

// describeApp renders a team App the way a reader can act on it: its URN,
// which carries the App slug in readable form, plus its display name. The
// ambient resolution answers with whatever ref won — often the binding's raw
// AppID — so the readable form takes one extra read.
//
// BEST-EFFORT BY DESIGN: this decorates a render, it never gates one. A
// failed or unreadable App lookup degrades to the ref we already have rather
// than turning a working `worker list` into an error, and callers pass a ref
// they have already used successfully, so a failure here means the App RECORD
// is unreadable, not that the scope was wrong.
func describeApp(ctx context.Context, f *cmdutil.Factory, ref string) string {
	if ref == "" {
		return "—"
	}
	client, err := f.GraphQLClient()
	if err != nil {
		return output.SafeCell(ref)
	}
	resp, err := gen.TeamAppIdentity(ctx, client, ref)
	if err != nil || resp.App == nil {
		return output.SafeCell(ref)
	}
	// The URN and the name are server text printed in a terminal line (cli#3685).
	readable := output.SafeCell(resp.App.Urn)
	if resp.App.Urn == "" {
		readable = output.SafeCell(ref)
	}
	if resp.App.Name != "" {
		// An em dash, not parentheses: the list's scope line already ends in a
		// parenthesised source, and two bracketed groups in a row read as noise.
		return readable + " — " + output.SafeCell(resp.App.Name)
	}
	return readable
}

// isBindingsApp answers "is the App this command resolved to the SAME App the
// worktree is bound to?" — the question a per-binding cursor has to get right
// before it writes (PR #493 review).
//
// A raw `scope.Ref == b.AppID` is not that question. `--app <urn>` and the
// documented `hadron app set-active <app-urn>` both put a URN in scope.Ref
// while the binding stores the server id, so the strings differ for the same
// App. Answering "different team" there is not a safe conservative default: it
// pins the watermark forever, and `session log` then claims on every run that
// this worktree has never read the chat. A nudge that is always wrong is
// ignored, which costs more than the case it was guarding.
//
// One round trip, and only in the ambiguous case — the ids match outright for
// a binding-sourced scope and for `--app <id>`. Unresolvable means unknown,
// and unknown must not write.
func isBindingsApp(ctx context.Context, f *cmdutil.Factory, ref, bindingAppID string) bool {
	match, _ := bindingsAppIdentity(ctx, f, ref, bindingAppID)
	return match
}

// bindingsAppIdentity keeps lookup errors available to callers whose scope
// guard must distinguish an unknown identity from an authentication or
// transport failure. Cursor updates use isBindingsApp's conservative bool.
func bindingsAppIdentity(ctx context.Context, f *cmdutil.Factory, ref, bindingAppID string) (bool, error) {
	if ref == "" || bindingAppID == "" {
		return false, nil
	}
	if ref == bindingAppID {
		return true, nil
	}
	client, err := f.GraphQLClient()
	if err != nil {
		return false, err
	}
	resp, err := gen.TeamAppIdentity(ctx, client, ref)
	if err != nil {
		// App-scoped team refusals hide existence: a permission refusal is
		// indistinguishable from a missing App (cli#1896, V58). Credential
		// scope refusals, mixed failures and transport errors keep their codes.
		if api.OnlyErrorCodes(err, "FORBIDDEN") && api.OAuthScopeRefusal(err) == "" {
			return false, nil
		}
		return false, api.MapError(err)
	}
	if resp.App == nil {
		return false, nil
	}
	return resp.App.Id == bindingAppID, nil
}

// lazyAppLabel renders a resolved App scope as "<readable app> (<source>)",
// on first call only, and caches it (#468).
//
// Every site that prints this is GUARDED: `--json` never runs the human
// branch, and `--yes` skips a confirmation prompt entirely. So the read must
// not fire until a site that actually prints it fires — an agent running
// `role rm --yes --json` should pay nothing — and must not fire twice when a
// command both prompts and prints a receipt.
func lazyAppLabel(ctx context.Context, f *cmdutil.Factory, scope appScope) func() string {
	return lazyOnce(func() string {
		return describeApp(ctx, f, scope.Ref) + " (" + scope.Source + ")"
	})
}

// lazyOnce defers read until the first call and caches the result. Extracted
// from lazyAppLabel so the laziness itself is testable without a Factory or a
// GraphQL stub (PR #471 review): the test that used to cover this
// reimplemented the caching inline, so it would have passed even if the real
// helper stopped caching.
func lazyOnce(read func() string) func() string {
	var cached string
	var done bool
	return func() string {
		if !done {
			cached, done = read(), true
		}
		return cached
	}
}

// nonNilRepos keeps an absent affinity rendering as [] rather than null — the
// slice rule from conventions:output-contract. It matters more than usual
// here: [] is the field's MEANINGFUL value ("never warn"), so a null would
// read as a third state the contract does not have.
func nonNilRepos(r []string) []string {
	if r == nil {
		return []string{}
	}
	return r
}

func roleSuffix(role *string) string {
	if role == nil || *role == "" {
		return ""
	}
	return " (" + *role + ")"
}

func dash(s *string) string {
	if s == nil || *s == "" {
		return "—"
	}
	return *s
}

// optStr returns a pointer for a non-empty value, else nil (omitted on the wire).
func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
