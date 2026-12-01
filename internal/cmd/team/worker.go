package team

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/bootpreview"
	"github.com/hadron-memory/hadron-cli/internal/cmd/lintwarn"
	"github.com/hadron-memory/hadron-cli/internal/cmd/servedprompt"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/instruction"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

func newCmdWorker(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "worker <command>",
		Aliases: []string{"workers", "staff"},
		Short:   "Manage the team's staff — named castings of installed agents",
		Long: `A worker is the NAMED CASTING of an installed agent into this App:
"Iris" is the backend-engineer agent cast into the
eng-team App. The name is unique per App and binds to this one casting
forever — retiring a worker keeps its name reserved (PR trailers and chat
history reference it), so there is no rename, and ` + "`worker rm`" + ` only removes
a casting that never did anything.

The worker carries the identity; the agent carries the reusable persona
dressing (role + prompt template, edited with ` + "`agent update`" + `). One agent
can be cast many times — Iris and Henry can both be the backend-engineer.

Commands take the worker's name (resolved within the App from --app, the
App context, or the worktree binding), its URN, or its id. The URN
(hrn:worker:<root>:<app-slug>:<slug>) keys on a permanent DERIVED
slug — never on the name, since two names may legally slugify to one token
— and needs no App context, which makes it the portable way to name a
worker in scripts.

LIFECYCLE: cast (create) → a person binds it with ` + "`team session start`" + ` →
release (give up the name's hold) or retire (end the casting for good; the
name stays reserved). rm deletes only a casting that never did anything.

RELATED, NOT HERE:
  who is free, working, OVERDUE   team roster (states and CHECK column)
  take a worker off new work      team availability set --worker <w>
                                  --state unavailable --reason <r>
                                  (not retire, not release)
  why a worker went dark          team events --alarms (alarm.dark-worker)
  its open tasks                  team task list --assignee worker:<w>`,
	}
	cmd.AddCommand(newCmdWorkerCast(f))
	cmd.AddCommand(newCmdWorkerList(f))
	cmd.AddCommand(newCmdWorkerHeld(f))
	cmd.AddCommand(newCmdWorkerGet(f))
	cmd.AddCommand(newCmdWorkerTerminalTitle(f))
	cmd.AddCommand(servedprompt.NewWorker(f))
	cmd.AddCommand(newCmdWorkerUpdate(f))
	cmd.AddCommand(newCmdWorkerChangeAgent(f))
	cmd.AddCommand(newCmdWorkerSetReportsTo(f))
	cmd.AddCommand(newCmdWorkerSetBootPrompt(f))
	cmd.AddCommand(newCmdWorkerCompile(f))
	cmd.AddCommand(newCmdWorkerApprove(f))
	cmd.AddCommand(newCmdWorkerLeaveAlone(f))
	cmd.AddCommand(newCmdWorkerRelease(f))
	cmd.AddCommand(newCmdWorkerRetire(f))
	cmd.AddCommand(newCmdWorkerRm(f))
	cmd.AddCommand(newCmdWorkerOnboard(f))
	cmd.AddCommand(newCmdWorkerFindFiltered(f))
	return cmd
}

// castPreviewDTO is the stable --json shape of `worker cast --dry-run` —
// scalars plus the ids behind each name (the actionable refs). Reserved is
// always false: the preview holds nothing (cor:agt:020:03 — no lease by law).
//
// `teamAgentId`/`teamAgentName` are GONE (hadron-cli#496): they named the Team
// Agent whose register resolved the name, and there is no register. Casting
// reads no system memory at all now, so there is nothing to report.
type castPreviewDTO struct {
	Name               string  `json:"name"`
	Role               *string `json:"role"`
	AgentID            string  `json:"agentId"`
	AgentName          string  `json:"agentName"`
	Prompt             *string `json:"prompt"`
	HasNamePlaceholder *bool   `json:"hasNamePlaceholder"` // Retired S12 probe; retained as null for JSON compatibility.
	Reserved           bool    `json:"reserved"`
	// TeamPlacement is the reporting choice the cast WOULD record, as the
	// server returns it (cli#933): REPORTS_TO, NO_TEAM or UNSET. A preview is
	// not an authorization; the cast decides.
	TeamPlacement     string  `json:"teamPlacement"`
	ReportsToWorkerID *string `json:"reportsToWorkerId"`
}

// The Long text names ALL THREE agent-resolution refusals with their exit
// codes. It used to name only WORKER_AGENT_NOT_FOUND, and hadron-docs's
// reference/hadron-cli.md consequently published "the CLI does not map it to a
// dedicated exit code the way it does the two role-resolution refusals above."
// It does: WORKER_AGENT_NOT_INSTALLED is exit 2, via the `_NOT_INSTALLED`
// suffix rule in internal/api/errors.go, and TestTeamWorkerCastServerRefusals
// has pinned that all along. So the BEHAVIOUR was right and only this
// enumeration was short — which is the part worth naming: an incomplete
// enumeration reads as a complete one, so the reader who consulted our
// authoritative surface got a WORSE answer than one who guessed, and the docs
// inherited it by copying us faithfully.
//
// `not installed` is the entry a reader most needs stated, because its name
// argues for the wrong code: it sounds like NOT_FOUND (4) and is a usage error
// (2) — the ref resolves, the install is what is missing, and the caller fixes
// it by passing an installed ref.
// roleDefinitionExists reports whether the App has a role DEFINITION matching
// the cast's --role (case-insensitive, as the server matches names). It is
// best-effort: an unreadable or ambiguous roles branch returns true, so a read
// failure after a successful cast stays silent rather than printing a note the
// operator cannot trust. teamAgentRef is nil — `worker cast` has no
// --team-agent, and the common team App carries one roles branch.
func roleDefinitionExists(ctx context.Context, client graphql.Client, appRef, role string) bool {
	rows, err := scanTeamRoles(ctx, client, appRef, nil)
	if err != nil {
		return true
	}
	for _, r := range rows {
		if strings.EqualFold(r.Role, role) {
			return true
		}
	}
	return false
}

func newCmdWorkerCast(f *cmdutil.Factory) *cobra.Command {
	var role, name, agentRef, reportsTo, instructionRaw string
	var dryRun, noTeam bool
	cmd := &cobra.Command{
		Use:   "cast --name <n> (--role <role> | --agent <ref>) [--reports-to <worker> | --no-team] [--dry-run] [--instruction <kind>:<ref>]",
		Short: "Cast an installed agent as a named worker",
		Long: `WHO MAY CAST: an org member with CONTRIBUTOR or higher on the App's org,
a member of the App whose role is not reader, or the owner of a user-owned
App. A pure App key may not. A refusal here is that rule (exit 8, FORBIDDEN):
ask an App manager to cast it, or to raise your access. The agent must already
be INSTALLED in the App (` + "`hadron app agent list <app>`" + `).

Try it first: --dry-run (below) runs the same checks and creates nothing. After
the cast, bind the worker to start driving it:
` + "`hadron team session start --as <name> --app <app> --tool <tool>`" + `.

Casting is one server call. The server finds the agent, takes the name and
creates the worker's working memory. --agent names the agent directly, and it
must be installed in THIS App (WORKER_AGENT_NOT_INSTALLED, exit 2, not 4: the
ref resolves, the install is what is missing, so pass an installed ref).
--role instead picks the single installed agent whose persona role matches
(none: WORKER_AGENT_NOT_FOUND, exit 4; several: WORKER_AGENT_AMBIGUOUS, exit 2;
the server never guesses).

--name IS REQUIRED. A name is PERMANENT for this App
— retirement and uninstall never free it — so it is
chosen, never derived: the server will not invent a permanent identifier
nobody picked. A cast without one refuses WORKER_NAME_REQUIRED. The claim
is one attempt, and WORKER_NAME_TAKEN is the answer rather than a retry;
` + "`worker list --include-retired`" + ` shows what is already taken —
retired workers keep their names, so the default listing under-reports it.

A bare --role without --name does not cast: the server no longer picks a name
for you. --role is not checked against a list of defined roles; a role no
installed agent carries simply finds no agent (WORKER_AGENT_NOT_FOUND).

--role and --agent cannot be combined: the role
follows the agent and is never typed in beside it, so the casting's role is
the agent's persona role and a cast cannot override it. Pass --agent to name
the agent, or --role to let the server pick the one agent that carries it —
never both. The CLI refuses the pair before any call (exit 2); a server that
still sees both answers WORKER_ROLE_OVERRIDE_REFUSED (also exit 2), and its
message names the agent's role.

CASTING DOES NOT HOLD THE NAME. A name is held by whoever
WORKS AS it — the person who binds it in ` + "`session start`" + ` — not by whoever
created the row. So staffing a roster for other people to pick up is the
ordinary flow and leaves every one of those names unheld, which is the
honest state: nobody has claimed them yet. A caster-holds rule would
instead block each of your colleagues on a release they should never have
needed. It also means casting a worker does not reserve it for you: if you
intend to drive it, bind it.

On success, text also shows the server-returned worker URN when its displayed
value is not blank. JSON keeps its existing raw urn field. No extra lookup
is made for the address.

For per-worker boot customisation write boot:workers:<id>:source (role
boot-prompt) in the App install memory, then compile and approve it with
hadron team worker compile and hadron node approve.

REPORTING CHOICE. Choose deliberately: --reports-to <worker> names
the worker this one reports to (a worker name, URN or id), and --no-team
records that it has no reporting head. Give one or the other, never both. A
cast without a choice will be refused once enforcement is on; until then
leaving both out casts the worker with no choice recorded (UNSET), which is
never read as no-team and never as a guessed coordinator. Naming a head needs
the right to staff workers and to manage the App; --no-team needs only the
staffing right. The server decides; the CLI infers nothing, sends the choice
once, and never retries or substitutes another. --no-team=false is not a
choice: it is refused locally as a usage error (exit 2, nothing sent). The
result shows the recorded placement: REPORTS_TO, NO_TEAM or UNSET; "withheld"
means this caller may not see it.

Server compatibility: every worker command (cast, get, list, update, release,
retire, set-reports-to, set-boot-prompt) selects teamPlacement, even when
neither flag is named, so they require a server from 2026-10-26 or later.
An older server rejects those documents as schema skew, exit 2: upgrade that
provider first, including self-hosted or staging servers.

--dry-run (castWorkerPreview) runs the cast's EXACT resolution —
same arguments, same typed refusals — up to but not
including the writes, and shows what would be created: the name, the
agent, the composed prompt. A refusal on the dry run IS the answer that
the real cast would refuse the same way. THE PREVIEW RESERVES NOTHING:
no lease exists, so a previewed name may be gone at cast time. With
--instruction the preview is NOT write-free: an admitted instructed preview
records one claim event, as a cast does.

The team App comes from the persistent --app flag (or the configured App
context).

` + instruction.StaffingHelp("workers.staff"),
		Example: `  hadron team worker cast --app acme.com:eng-team --role backend-engineer --name Iris --reports-to Ada --dry-run
  hadron team worker cast --app acme.com:eng-team --role backend-engineer --name Iris --reports-to Ada
  hadron team worker cast --app acme.com:eng-team --agent hrn:agent:acme.com:qa --name Uma --no-team
  hadron team session start --as Iris --app acme.com:eng-team --tool claude-code`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// cli#1594: parsed first — exit 2 with nothing sent — and, with
			// the flag, the binding is snapshotted before any lookup.
			claim, instructed, err := staffingInstruction(cmd, f, instructionRaw)
			if err != nil {
				return err
			}
			appRef, err := f.App()
			if err != nil {
				return err
			}
			if appRef == "" {
				return exitcode.Newf(exitcode.Usage, "no team App — pass --app <ref> (or set a default App context)")
			}
			if role == "" && agentRef == "" {
				return exitcode.Newf(exitcode.Usage, "pass --role <role> or --agent <ref> — the server never guesses the agent to cast")
			}
			// R222 (cor:dmo:050:11): the role follows the agent. Refused here,
			// before any call — the dry-run preview included — so the caller
			// learns the rule from the flags, not from a server refusal.
			if role != "" && agentRef != "" {
				return exitcode.Newf(exitcode.Usage, "--role and --agent cannot be combined: the casting's role is the agent's persona role and a cast cannot override it — pass --agent <ref> to name the agent, or --role <role> to pick the installed agent that carries it")
			}
			// Refused HERE rather than relayed. The server's
			// WORKER_NAME_REQUIRED carries the reason but not the remedy, and
			// this is the flag whose absence used to be the NORMAL way to cast
			// — every doc, task node and muscle memory in the team says
			// `cast --role <r>` and nothing else (hadron-cli#496). Someone
			// hitting this is following instructions that were correct last
			// week, so the message has to say what to type now.
			// NORMALIZED, not just validated (PR #500 review). Checking
			// TrimSpace while sending the raw value let `--name " Iris "` past
			// the guard and cast a worker whose name literally carries the
			// spaces — and that name is PERMANENT for the App
			// (cor:agt:020:02), so there is no rename and `worker rm` only
			// helps while the worker has never been used. Treating whitespace
			// as non-semantic for the check and as semantic on the wire is the
			// worst of both: it also produces a WORKER_NAME_TAKEN nobody can
			// explain, since the roster shows the trimmed spelling.
			name = strings.TrimSpace(name)
			if name == "" {
				// --include-retired, deliberately (PR #500 review). A retired
				// worker keeps its name FOREVER, and `worker list` hides
				// retired staff by default — so the plain listing under-reports
				// what is taken, and a reader picking an apparently-free name
				// from it gets WORKER_NAME_TAKEN. A remedy that points at an
				// incomplete answer is the failure this whole message exists to
				// avoid.
				return exitcode.Newf(exitcode.Usage,
					"--name is required: a worker name is permanent for this App, so it is chosen rather than derived — pass --name <n> (`hadron team worker list --include-retired` shows the names already taken; retired workers keep theirs)")
			}
			reportsToArg, noTeamArg, err := castChoiceFlags(cmd, reportsTo, noTeam)
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			if dryRun {
				// A Query, not a dryRun flag on the mutation (#964): previewing
				// needs no mutation permission and mints no fake Worker row.
				// Same typed refusals as the cast — surfaced verbatim, because
				// a refusal here IS the dry-run's answer.
				p, claimed, perr := castPreview(cmd, client, appRef, agentRef, role, name, reportsToArg, noTeamArg, claim, instructed)
				if perr != nil {
					return perr
				}
				dto := castPreviewDTO{
					Name: p.Name, Role: p.Role, AgentID: p.AgentId, AgentName: p.AgentName,
					Prompt:            p.Prompt,
					TeamPlacement:     string(p.TeamPlacement),
					ReportsToWorkerID: p.ReportsToWorkerId,
				}
				return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
					fmt.Fprintf(w, "would cast %s%s — agent %s (%s)\n", dto.Name, roleSuffix(dto.Role), dto.AgentName, dto.AgentID)
					fmt.Fprintf(w, "%s\n", previewPlacementText(dto.TeamPlacement, dto.ReportsToWorkerID))
					if dto.Prompt != nil && *dto.Prompt != "" {
						fmt.Fprintf(w, "\n%s\n", *dto.Prompt)
					}
					fmt.Fprintf(w, "\nnothing was created, and %q is NOT reserved — it may be gone at cast time\n", dto.Name)
					if claimed {
						fmt.Fprintf(w, "the instruction went out through the worker session; the server records a claim it admits (never a host-launched session's)\n")
					}
					return nil
				})
			}
			cast, err := castWorker(cmd, client, appRef, agentRef, role, name, reportsToArg, noTeamArg, claim, instructed)
			if err != nil {
				// Thin by directive: the server's typed errors carry the
				// guidance (WORKER_AGENT_AMBIGUOUS says to pass --agent) — map
				// to exit codes, surface the message verbatim. The one
				// exception is WORKER_NAME_REQUIRED, refused above, because it
				// is the refusal a reader following last week's instructions
				// will hit.
				return castChoiceRemedy(err)
			}
			if cast == nil {
				return exitcode.Newf(exitcode.Error, "server returned no worker")
			}
			// #542: a --role cast resolves an AGENT by personaRole; it does not
			// consult the team's role DEFINITIONS, and nothing couples the two
			// but string equality — so casting a worker whose role has no
			// definition succeeds silently, leaving a role nobody documented.
			// Note it at the moment the divergence is created. Best-effort and
			// on stderr: the cast already succeeded and must not fail here, and
			// stderr keeps the --json receipt on stdout untouched (--role and
			// --agent are exclusive, so this fires exactly for a --role cast).
			if role != "" && !roleDefinitionExists(cmd.Context(), client, appRef, role) {
				fmt.Fprintf(f.IOStreams.ErrOut,
					"note: no team role definition for %q — %s (`team role list` shows the gap)\n", role, roleDefinitionHint(role, runtime.GOOS))
			}
			dto := workerDTOFromFields(*cast)
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				if _, err := fmt.Fprintf(w, "✓ cast %s%s — worker %s\n", dto.Name, roleSuffix(dto.Role), dto.ID); err != nil {
					return err
				}
				if dto.URN != nil {
					urn := output.SafeCell(*dto.URN)
					if strings.TrimSpace(urn) != "" {
						if _, err := fmt.Fprintf(w, "  urn: %s\n", urn); err != nil {
							return err
						}
					}
				}
				if _, err := fmt.Fprintf(w, "%s\n", placementText(dto.TeamPlacement, workerRefName(dto.ReportsTo))); err != nil {
					return err
				}
				if dto.Prompt != nil && *dto.Prompt != "" {
					if _, err := fmt.Fprintf(w, "\n%s\n", *dto.Prompt); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&role, "role", "", "cast by role: the single installed agent whose persona role matches (not with --agent)")
	cmd.Flags().StringVar(&agentRef, "agent", "", "cast this agent (ID or URN; must be installed in the App); its persona role is the worker's role (not with --role)")
	cmd.Flags().StringVar(&name, "name", "", "the worker's name — REQUIRED, and permanent for this App")
	cmd.Flags().StringVar(&reportsTo, "reports-to", "", "the worker this one reports to (name, URN or id); choose this or --no-team, never both")
	cmd.Flags().BoolVar(&noTeam, "no-team", false, "record that this worker has no reporting head; choose this or --reports-to, never both")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview the cast (name, agent, composed prompt) without creating anything; reserves nothing")
	cmd.Flags().StringVar(&instructionRaw, "instruction", "", instruction.StaffingFlagUsage)
	cmdutil.RetireFlags(cmd, "a worker's boot customisation is now a node: write boot:workers:<id>:source (role boot-prompt) in the App install memory (hadron node update), compile it with `hadron team worker compile <worker>`, then have the App's manager approve the compiled node with `hadron node approve <compiled-node-ref>`",
		cmdutil.RetiredFlag{Name: "prompt-override"}, cmdutil.RetiredFlag{Name: "clear-prompt-override", Bool: true})
	return cmd
}

func newCmdWorkerList(f *cmdutil.Factory) *cobra.Command {
	var includeRetired bool
	cmd := &cobra.Command{
		Use:     "list [--include-retired]",
		Aliases: []string{"ls"},
		Short:   "The team's staff — this App's workers",
		Long: `List the App's workers: the named castings of agents, who are the team's staff.
To see which agents are installed in the App (the pool workers are cast from),
use ` + "`hadron app agent list`" + `. The team App resolves from --app (or the
configured App context), falling back to the worktree binding's team memory.

That resolution is ambient, so the human output opens with the App it
landed on AND where that came from — the same bare command in two
worktrees bound to different teams lists different staff, and without the
scope line the two outputs look identical.

REPORTS TO is the persisted worker relation, including on unbound workers.
Rows group by the target worker id. "no team" is a RECORDED choice to have no
reporting head (cast --no-team); an unset relation shows -, a retired target
is marked (retired), and a masked relation shows ? (unavailable). Session ending
or quiet time never clears it.

Retired workers are hidden unless --include-retired — their names stay
bound to them forever, so the retired list is also the reserved-name list.

HELD BY and LAST RECORDED ACTIVITY answer two DIFFERENT questions,
and reading one as the other is the mistake this table exists to stop.

  HELD BY      whose name it is. A name is held by a PERSON, and only an
               explicit ` + "`worker release`" + ` frees one — no session end, idle
               window, expiry or reap does. This is what decides whether
               you may bind: a name someone else holds is not yours to
               take however idle it looks, and --force will not help.
               "nobody" means binding it holds it.

  LAST RECORDED ACTIVITY
               "live" when the server reports a live session; otherwise
               the age of the server's last recorded activity, or "never"
               for a name nobody has ever bound. A recent age does not
               imply a live session. This is not a session-end timestamp:
               normal ending may advance recorded activity to approximately
               the end time. Liveness is derived at read time, not simply
               whether a session row is open. "live" is NOT a claim that
               anyone is at the keyboard: the window is generous, and a
               worker session outlives the chat session that started it.
               A live row shows no age.

Both read "?" when this account may not see the App's working state — not
"—", which this table uses for a definite no (RETIRED). "?" is "not
available to you": never "nobody", and never "idle". An age can
under-report on a session the server reaped rather than one that was
ended deliberately: the reap overwrites the last heartbeat, so the worker
reads as MORE idle than it was, never less.`,
		Example: `  hadron team worker list --app acme.com:eng-team
  hadron team worker list --include-retired --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			b, err := readBindingOrNilWithApp(ctx, f)
			if err != nil {
				return err
			}
			scope, err := resolveTeamAppScope(ctx, f, b)
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			// The ROSTER projection, not the full WorkerFields (#459): this
			// answers "who is on staff", and the resolved briefing is a detail
			// of one worker. (Name resolution reads no list at all since
			// cli#1459: one worker(appRef:, ref:) read.)
			rows, err := scanWorkerRoster(ctx, client, scope.Ref)
			if err != nil {
				return err
			}
			workers := []workerRosterDTO{}
			for _, w := range rows {
				dto := workerRosterDTOFromFields(w)
				if dto.Retired && !includeRetired {
					continue
				}
				workers = append(workers, dto)
			}
			sort.SliceStable(workers, func(i, j int) bool {
				a, b := workers[i].ReportsTo, workers[j].ReportsTo
				if a == nil {
					return b != nil
				}
				if b == nil {
					return false
				}
				return a.ID < b.ID
			})
			return output.Write(f.IOStreams, f.JSON, workers, func(w io.Writer) error {
				// Whose staff, and why this App — the scope line runs BEFORE the
				// table and on an empty staff too, which is exactly the moment
				// "did I point this at the right team?" is worth answering.
				// Human branch only: the --json shape stays the bare array it has
				// always been, and already carries appId on every row.
				if _, err := fmt.Fprintf(w, "app: %s (%s)\n", describeApp(ctx, f, scope.Ref), scope.Source); err != nil {
					return err
				}
				// The worker URN replaces AGENT ID: it is the addressable handle
				// (the one #1008 signs with), and it is readable — the App slug is
				// in it. AGENT ID was the weakest column, an opaque id nobody acts
				// on; `worker get` still shows it.
				//
				// HELD BY and LAST RECORDED ACTIVITY sit immediately after ROLE (#487),
				// ahead of RETIRED/URN/ID: this table's reader is a coordinator
				// asking "who is on this team, and is anyone actually driving
				// them", and before now it answered neither. The two are
				// adjacent and separate on purpose — they are the two facts the
				// word "taken" used to blur, and the whole issue is that a
				// reader who has met only one of them reads the other as it.
				//
				// The caller's own id is resolved ONCE for the whole table, in
				// this callback rather than in RunE: --json does not run this
				// branch, so an agent path must not pay for a round trip it
				// never renders (the PR #504 rule, applied one command over).
				// Its three-state result is passed through rather than
				// collapsed — an unknown caller is not evidence the holder is
				// somebody else.
				client, cerr := f.GraphQLClient()
				if cerr != nil {
					return cerr
				}
				// Only the id is used here; see renderHeldBy for why the three-state
				// result collapses safely on a display cell but must not in release.
				selfID, _ := currentUserID(ctx, client)
				label := holderLabeller(func(id string) string {
					return describeHolder(ctx, client, id)
				})
				now := time.Now()
				t := output.NewTable(w, "WORKER", "ROLE", "REPORTS TO", "HELD BY", "LAST RECORDED ACTIVITY", "FAMILY", "MODEL", "TIER", "RETIRED", "URN", "ID")
				for _, wk := range workers {
					retired := "—"
					if wk.RetiredAt != nil {
						retired = *wk.RetiredAt
					}
					t.Row(output.SafeCell(wk.Name), output.SafeCell(dash(wk.Role)), output.SafeCell(reportsToCell(wk.ReportsTo, wk.ReportsToRetired, wk.ReportsTo != nil || workingStateVisible(wk.HasLiveSession), wk.TeamPlacement)),
						output.SafeCell(renderHeldBy(wk.HeldByUserID, wk.HasLiveSession, selfID, label)),
						output.SafeCell(renderLastDriven(wk.HasLiveSession, wk.LastActiveAt, now)),
						output.SafeCell(dash(wk.Family)), output.SafeCell(dash(wk.Model)), output.SafeCell(dash(wk.Tier)),
						output.SafeCell(retired), output.SafeCell(dash(wk.URN)), output.SafeCell(wk.ID))
				}
				return t.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&includeRetired, "include-retired", false, "include retired workers (their names stay reserved)")
	return cmd
}

// workerForArg resolves a worker command's positional argument: the App scope
// comes from --app / the App context / the worktree binding when available,
// and a worker id works without any of them.
func workerForArg(cmd *cobra.Command, f *cmdutil.Factory, arg string) (gen.WorkerFields, error) {
	var zero gen.WorkerFields
	ctx := cmd.Context()
	client, err := f.GraphQLClient()
	if err != nil {
		return zero, err
	}
	b, err := readBindingOrNilWithApp(ctx, f)
	if err != nil {
		b = nil
	}
	appRef, err := resolveTeamApp(ctx, f, b)
	if err != nil {
		appRef = "" // no App scope — resolveWorker still handles the id form
	}
	return resolveWorker(ctx, client, appRef, arg)
}

// workerGetDTO is the stable --json shape of `worker get`: workerDTO plus the
// two PROFILE names (cli#1355, hadron-server#1149). Only this command carries
// them — cast, update and the roster keep their wire shape. Both are present
// nullable keys and null means UNAVAILABLE (masked, an older server, or an App
// URN that predates the grammar), never evidence that no App or owner exists.
type workerGetDTO struct {
	bootpreview.Fields
	workerDTO
	AgentURN  *string `json:"agentUrn"`
	AppName   *string `json:"appName"`
	OwnerName *string `json:"ownerName"`
	// Terminal is the worker's latest terminal report (cli#1375), read in its
	// own operation. Null when never reported, masked, or an older server.
	Terminal *workerTerminalDTO `json:"terminal"`
	// ModelGroups are the server's live matching model-group names (cli#1485
	// S3; advisory, never authorization), read in their own operation. [] is a
	// real answer; null means the working-state read is denied — shown as
	// unavailable, never as "none".
	ModelGroups []string `json:"modelGroups"`
	// RenderedSignature / RenderedTrailer are the signature and trailer as the
	// server fills them (cli#1525, hadron-server#2969, cor:agt:040:04), read in
	// their own operation. NOT omitempty: null means the server withheld them
	// (the caller is not one the served prompt reaches) or predates #2969;
	// either way there is nothing to print, and the CLI never fills a template.
	RenderedSignature *string `json:"renderedSignature"`
	RenderedTrailer   *string `json:"renderedTrailer"`
	// Availability is the stored availability record (cli#1911,
	// hadron-server#3865). Always present; null means the server answered null:
	// withheld from this caller OR no record, which the CLI cannot tell apart,
	// so it never claims either.
	Availability *workerGetAvailabilityDTO `json:"availability"`
	// SignatureLint and PromptLintWarnings are the advisory lint reads
	// (cli#2007, cor:agt:040:13), each its own operation. Always present; null
	// means UNAVAILABLE, masked or nothing served, never "no warnings":
	// items: [] with total 0 is the one clean answer.
	SignatureLint      *lintwarn.Page `json:"signatureLint"`
	PromptLintWarnings *lintwarn.Page `json:"promptLintWarnings"`

	// appURN is render-only (the `app:` line); the contract adds two keys.
	appURN *string
}

// directWorkerRef reports a reference that is self-contained: a worker URN or a
// worker id (32 hex). It needs no App, so reading it must not first resolve an
// ambient App or scan a roster (cli#1355) — which a non-participant could not
// do anyway.
func directWorkerRef(arg string) bool {
	arg = strings.TrimSpace(arg)
	if strings.HasPrefix(strings.ToLower(arg), "hrn:worker:") {
		return true
	}
	if len(arg) != 32 {
		return false
	}
	for _, c := range arg {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// readWorkerProfile reads the PROFILE names in their own operation, so a server
// that predates #1149 (it rejects an unknown Worker.appName before execution)
// still serves the ordinary lookup. Only that documented capability absence
// falls back to "unavailable"; an auth, transport or server error is returned,
// never turned into an old-server-looking success.
func readWorkerProfile(ctx context.Context, client graphql.Client, id string) (name, owner, appURN, agentURN *string, err error) {
	resp, err := gen.GetWorkerProfile(ctx, client, id)
	if err != nil {
		if api.IsGraphQLValidationFor(err, "appName") || api.IsGraphQLValidationFor(err, "ownerName") || api.IsGraphQLValidationFor(err, "appUrn") {
			fallback, fallbackErr := gen.GetWorkerAgentURN(ctx, client, id)
			if fallbackErr != nil {
				return nil, nil, nil, nil, api.MapError(fallbackErr)
			}
			if fallback.Worker != nil && fallback.Worker.Agent != nil {
				agentURN = &fallback.Worker.Agent.Urn
			}
			return nil, nil, nil, agentURN, nil
		}
		return nil, nil, nil, nil, api.MapError(err)
	}
	if resp.Worker == nil {
		return nil, nil, nil, nil, nil
	}
	if resp.Worker.Agent != nil {
		agentURN = &resp.Worker.Agent.Urn
	}
	return resp.Worker.AppName, resp.Worker.OwnerName, resp.Worker.AppUrn, agentURN, nil
}

// readWorkerModelGroups reads Worker.modelGroups in its own operation (cli#1485
// S3), so the shared worker lookup keeps its wire shape. Unlike the profile and
// terminal reads it has NO tolerated failure: any error — including a server
// that predates the field — fails the command through MapError, so a lookup
// failure can never render as "unavailable" or "no groups". Only the roster
// tolerates a field error, and only its own (api.RosterGroupAdvisories).
func readWorkerModelGroups(ctx context.Context, client graphql.Client, id string) ([]string, error) {
	resp, err := gen.GetWorkerModelGroups(ctx, client, id)
	if err != nil {
		return nil, api.MapError(err)
	}
	if resp.Worker == nil {
		return nil, nil
	}
	return resp.Worker.ModelGroups, nil
}

// readWorkerRendered reads the server-rendered signature and trailer in their
// own operation (cli#1525). A server that predates hadron-server#2969 rejects
// the selection before execution; that one documented absence comes back as
// supported=false with nil values, so `worker get` still works there. It is
// recognised only when EVERY error in the envelope is that rejection: any other
// error, alone or mixed in, is returned, never turned into an
// old-server-looking null (cli#1529 LOCAL P2).
//
// session, when non-empty, is sent as the worker session the read is for: the
// server fills the lines from THAT session's recorded bind (its placement and
// variables, hadron-server#2969) rather than today's values. It applies to
// this one read only, never to the command's other calls.
func readWorkerRendered(ctx context.Context, client graphql.Client, id, session string) (signature, trailer *string, supported bool, err error) {
	resp, err := gen.GetWorkerRendered(api.WithSession(ctx, session), client, id)
	if err != nil {
		if api.IsGraphQLValidationOnlyFor(err, "renderedSignature", "renderedTrailer") {
			return nil, nil, false, nil
		}
		return nil, nil, true, api.MapError(err)
	}
	if resp.Worker == nil {
		return nil, nil, true, nil
	}
	return resp.Worker.RenderedSignature, resp.Worker.RenderedTrailer, true, nil
}

// workerGetExtras holds the independent reads `worker get` makes after the
// worker row (cli#1677). Every field is written by exactly one goroutine and
// read only after they have all finished.
type workerGetExtras struct {
	appName, ownerName, appURN, agentURN *string
	profileErr                           error
	terminal                             *workerTerminalDTO
	terminalErr                          error
	modelGroups                          []string
	groupsErr                            error
	renderedSig                          *string
	renderedTrailer                      *string
	renderedErr                          error
	availability                         *workerGetAvailabilityDTO
	availabilityErr                      error
	previewResp                          *gen.GetWorkerBootPromptServeResponse
	previewErr                           error
	previewMissingField                  bool
	// lint reads (cli#2007): both skipped when the template is masked.
	signatureLint *lintwarn.Page
	promptLint    lintwarn.PromptLint
	lintMasked    bool
}

// readWorkerGetExtras runs the profile, terminal, model-group, rendered and
// boot-preview reads concurrently and waits for all of them.
//
// masked is true when the worker row's signature is null (the caller may not see
// the worker's internals): neither lint read is sent then (cli#2007). The two
// lint reads join the others and share one advisory budget that starts now, the
// moment the worker row is in hand; they carry no session header.
func readWorkerGetExtras(ctx context.Context, client graphql.Client, id, session string, masked bool) *workerGetExtras {
	r := &workerGetExtras{lintMasked: masked}
	var wg sync.WaitGroup
	run := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}
	run(func() {
		r.appName, r.ownerName, r.appURN, r.agentURN, r.profileErr = readWorkerProfile(ctx, client, id)
	})
	run(func() { r.terminal, r.terminalErr = readWorkerTerminal(ctx, client, id) })
	run(func() { r.modelGroups, r.groupsErr = readWorkerModelGroups(ctx, client, id) })
	run(func() {
		r.renderedSig, r.renderedTrailer, _, r.renderedErr = readWorkerRendered(ctx, client, id, session)
	})
	run(func() { r.availability, r.availabilityErr = readWorkerAvailability(ctx, client, id) })
	run(func() {
		guard := &bootpreview.ValidationRead{Client: client}
		r.previewResp, r.previewErr = gen.GetWorkerBootPromptServe(ctx, guard, id)
		if r.previewErr != nil {
			r.previewMissingField = guard.MissingField(r.previewErr, "GetWorkerBootPromptServe", "Worker")
		}
	})
	if !masked {
		budget := lintwarn.NewBudget(ctx)
		defer budget.Close()
		run(func() { r.signatureLint = lintwarn.ReadSignatureLint(budget, client, id) })
		run(func() { r.promptLint = lintwarn.ReadPromptLint(budget, client, id) })
	}
	wg.Wait()
	return r
}

// ownBoundSession is the session `worker get` reads the rendered lines for
// (cli#1529 LOCAL P2): this worktree's binding, but only when it binds THIS
// worker on THIS server — so `worker get <me>` shows what `whoami --signature`
// prints. Otherwise, or when the binding cannot be read, it is "" and the read
// goes out with no session: worker get reads any worker, and an unreadable
// binding is not this command's to refuse. The raw read runs no #914 notice.
func ownBoundSession(ctx context.Context, f *cmdutil.Factory, workerID string) string {
	b, _, err := readBindingFile(ctx)
	if err != nil || b == nil || b.SessionID == "" || b.WorkerID != workerID || !bindingServerMatches(f, b) {
		return ""
	}
	return b.SessionID
}

// appLine is the `app:` row. The server's scalars name the App without a second
// lookup (and for a profile read, where the App object is never readable); when
// they are unavailable a participant keeps today's lookup, and a profile reader
// gets the bare id rather than a guess.
func appLine(ctx context.Context, f *cmdutil.Factory, dto workerGetDTO) string {
	if dto.AppName != nil && *dto.AppName != "" {
		readable := dto.AppID
		if dto.appURN != nil && *dto.appURN != "" {
			readable = *dto.appURN
		}
		return readable + " — " + *dto.AppName
	}
	if workingStateVisible(dto.HasLiveSession) {
		return describeApp(ctx, f, dto.AppID)
	}
	return dto.AppID
}

func newCmdWorkerGet(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <name-or-id>",
		Short: "Show a worker (by name within the App, or by id)",
		Long: `Show the worker and the server-derived team-channel check status.
A known check result with no lastCheckedAt means never checked; an unavailable
check result stays unavailable. No local clock or task-count inference is made.

<name-or-id>: a NAME resolves within one App — --app, the App context, or this
worktree's binding, in that order. An id or a worker URN
(hrn:worker:<root>:<app-slug>:<slug>) needs no App.

PROFILE READ: by id or worker URN any signed-in user can read a worker they do
not participate in. That read shows the name, role, App name
and URN, owner, and active/retired, and says "working state: not visible to
you": the prompt, session, holder, check, boot-pointer and reporting fields are
masked, so none is printed as empty, free or never-checked. A name needs an
App you participate in.

--json adds appName and ownerName (nullable: null means unavailable — masked,
an older server that predates them, or an App URN of the old shape — never
"no such App" or "no owner"). The masked working-state keys stay null as ever.
The agent line always shows the agent ID and adds its URN when the server serves
it. --json keeps agentId and adds agentUrn: null means the Agent was withheld
or deleted, not that the worker has no agent.

LINT (advisory): a lint warning means a template or compiled prompt has a
defect, for example a signature or trailer without the worker link. Fix the
template with "team worker update"; nothing here changes the exit code.
Recompiling can pick up changed sources for a future served prompt; it cannot
repair the compiled revision recorded for an existing served prompt. Two reads
follow the worker, 20 per request to the end,
within one 5-second budget:
  signature lint  the stored signature and trailer
  prompt lint     the compiled prompt recorded for the worker's open session
                  (that recorded revision, not the Agent's newest compile)
Text mode prints a "Lint (advisory):" block. It prints nothing when you may not
see the worker's signature (masked), says "nothing served" when the worker has
no open session or the session has no record, and prints "unavailable" plus one
line on stderr naming the failed lint fields; an unavailable read says nothing about
warnings. Run the command again to retry the advisory read. A quiet but open
session still has a record, so its warnings show.
--json always carries "signatureLint" and "promptLintWarnings":
{items, total, nextCursor} or null. items [] with total 0 is the one clean
answer; null is never "no warnings".

THE FIELDS:
  held by        the person whose name it is ("nobody": binding it holds it)
  driven         live (a session drove it recently), or when it last was
  check status   whether it reads its team chat as expected:
                   NO_SESSION  no live session; server reason: IDLE (open,
                               quiet, with age since lastActiveAt), ENDED,
                               or NEVER_BOUND
                   PENDING     not expected to (paused, dormant,
                               or no open task), with the reason
                   OK          has an open task and checked in time
                   OVERDUE     has an open task and has not checked within
                               the App's window (missed periods + 5 minutes)
  last team-channel check   the last bound team chat read
  terminal       the host's latest terminal report: status (busy, idle,
                 locked, dark), reason, its age from checkedAt, the host and
                 the prompt shape; "—" when never reported or not available to
                 you. --json adds terminal (the whole object, or null). An older
                 server without it reads as null.
  quiet age      for NO_SESSION IDLE only: time since lastActiveAt, by this
                 computer's clock, for display only; it never classifies
                 idleness or availability. It truncates (never rounds) to
                 "just now" (under a minute, or a time ahead of this clock),
                 minutes, hours, then whole days from 48h. A missing reason
                 stays bare NO_SESSION; a missing or invalid lastActiveAt has
                 no quiet age. --json preserves lastActiveAt and
                 checkStatus.noSessionReason (nullable), and carries no age.
                 Needs a server from 2026-11-01 or later.

  availability   the worker's stored availability record: its
                 state, the reason only when unavailable, an optional end, and
                 who set it and when. A lapse reads "AVAILABLE (lapsed at
                 <time>)", set by lapse; a setter whose identity the server
                 withheld says so. Nothing is printed when the server answers
                 null, which is BOTH "not visible to you" and "no record": the
                 CLI cannot tell them apart, so it never says "available" or
                 "no record" for it. --json carries availability (the record,
                 or null). An older server without it reads as null.

  model groups   the model groups the worker's model is currently in, computed
                 live by the server: live matching information,
                 never authorization. Nothing is printed for a real empty
                 answer (no reported model, or no group matches);
                 "unavailable" means the server withheld it (the working
                 state is not visible to you). --json carries modelGroups
                 (a list, or null when withheld). A failed group lookup fails
                 the command: it is never shown as "none" or "unavailable".

  boot prompt (next bind)   the server's current served source level, compiled
                 node id and revision, or typed refusal, for a NEW bind. This
                 is not the current session's prompt. Only BOOT_PROMPT_NOT_SET
                 means none; null is not visible/unknown. Approval is not
                 inferred from a pointer; no compiled content is read or URN
                 built. A matching own visible pointer may supply the URN.
                 JSON adds pointerLevel, compiledNodeId, servedRevSeq,
                 bootPromptRefusal and optional bootPromptUrn; old keys stay.
                 Only the exact initial missing-field validation uses the old
                 label. Auth, transport, mixed and partial errors fail normally.

OVERDUE CLEARS when the worker's own session reads its team chat
(` + "`team chat read`" + ` or ` + "`team chat check`" + ` from its bound worktree): that read is
the check. A worker that is OVERDUE, or has a wake due to it left
unacknowledged past the App's dark alarm window, is DARK: the platform raises
one alarm.dark-worker to its reporting line (` + "`team events --alarms`" + `; its
reason says overdue or wake unacknowledged). The alarm ends when both causes
clear. What clears a due wake depends on its cause:
  chat         the worker's session reads past the message (` + "`team chat read`" + `)
  task event   the worker acts on the task (` + "`team task start`" + `, ` + "`progress`" + `), the
               task ends or moves on, or the deliverer acknowledges it
  alarm        an owner acknowledges it (` + "`team alarm ack`" + `)
  ticker tick  only the deliverer acknowledges it: the host poller
               (` + "`team host run`" + `) after typing it in; ` + "`team host status`" + `
               shows a held, UNREPORTED delivery
` + "`team wakes due --worker <name>`" + ` lists what is due to a worker and why, and
` + "`team wakes ack <proof>`" + ` records a delivery by hand, as the worker's holder or
the App's manager.
To stop expecting checks, give it no task, or mark it unavailable
(` + "`team availability set`" + `). Availability itself shows in ` + "`team availability get`" + `,
and every worker's state in ` + "`team roster`" + `.`,
		Example: `  hadron team worker get Iris --app acme.com:eng-team
  hadron team worker get hrn:worker:acme.com:eng-team:iris --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var w gen.WorkerFields
			var err error
			if directWorkerRef(args[0]) {
				client, cerr := f.GraphQLClient()
				if cerr != nil {
					return cerr
				}
				w, err = resolveWorker(cmd.Context(), client, "", args[0])
			} else {
				w, err = workerForArg(cmd, f, args[0])
			}
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			// cli#1677: the five reads below are independent of one another
			// (each takes only the worker id), so they go out together and
			// the command pays one round trip's latency, not five. Each keeps
			// its own operation, so the per-operation old-server fallbacks are
			// untouched. Errors are then taken in the order the sequential
			// code took them, so the first failure a caller sees is unchanged.
			// w.Signature == nil is the mask signal: the column is NOT NULL, so null
			// means masked, never unset (contract, cli#2007).
			reads := readWorkerGetExtras(cmd.Context(), client, w.Id, ownBoundSession(cmd.Context(), f, w.Id), w.Signature == nil)
			if reads.profileErr != nil {
				return reads.profileErr
			}
			if reads.terminalErr != nil {
				return reads.terminalErr
			}
			if reads.groupsErr != nil {
				return reads.groupsErr
			}
			if reads.renderedErr != nil {
				return reads.renderedErr
			}
			if reads.availabilityErr != nil {
				return reads.availabilityErr
			}
			appName, ownerName, appURN := reads.appName, reads.ownerName, reads.appURN
			terminal, modelGroups := reads.terminal, reads.modelGroups
			renderedSig, renderedTrailer := reads.renderedSig, reads.renderedTrailer
			previewResp, previewErr := reads.previewResp, reads.previewErr
			var preview *bootpreview.Preview
			if previewErr != nil {
				if !reads.previewMissingField {
					return api.MapError(previewErr)
				}
			} else {
				var outcome *gen.BootPromptPreviewFields
				// Pair the optional own-pointer decoration with this decision read,
				// rather than the earlier worker lookup. No extra request.
				w.BootPromptRef = nil
				w.BootPromptTargetDeleted = nil
				if previewResp != nil && previewResp.Worker != nil {
					w.BootPromptRef = previewResp.Worker.BootPromptRef
					w.BootPromptTargetDeleted = previewResp.Worker.BootPromptTargetDeleted
				}
				if previewResp != nil && previewResp.Worker != nil && previewResp.Worker.BootPromptServe != nil {
					outcome = previewResp.Worker.BootPromptServe
				}
				p := bootpreview.Project(outcome, "WORKER", w.BootPromptRef)
				preview = &p
			}
			dto := workerGetDTO{workerDTO: workerDTOFromFields(w), AppName: appName, OwnerName: ownerName, Terminal: terminal, ModelGroups: modelGroups,
				RenderedSignature: renderedSig, RenderedTrailer: renderedTrailer, Availability: reads.availability, appURN: appURN,
				SignatureLint: reads.signatureLint, PromptLintWarnings: reads.promptLint.Page}
			dto.AgentURN = reads.agentURN
			// One fixed stderr class when a lint that should have answered did not.
			// Masked and nothing-served say nothing: no read, or nothing to lint.
			if !reads.lintMasked && (reads.signatureLint == nil || reads.promptLint.State == lintwarn.PromptUnavailable) {
				fields := []string{}
				if reads.signatureLint == nil {
					fields = append(fields, "signature lint")
				}
				if reads.promptLint.State == lintwarn.PromptUnavailable {
					fields = append(fields, "prompt lint")
				}
				lintwarn.ReportUnavailable(cmd, fields...)
			}
			if preview != nil {
				dto.Fields = preview.Fields
			}
			return output.Write(f.IOStreams, f.JSON, dto, func(out io.Writer) error {
				// The App gets its own line, named rather than spelled as the
				// UUID it was parenthesised as (#458). No source phrase here: this
				// is the WORKER's own App off the row, not an ambient scope that
				// might have been the wrong one.
				fmt.Fprintf(out, "%s%s\n  worker: %s\n  app: %s\n  agent: %s",
					dto.Name, roleSuffix(dto.Role), dto.ID, appLine(cmd.Context(), f, dto), dto.AgentID)
				if dto.AgentURN != nil {
					fmt.Fprintf(out, " (%s)", *dto.AgentURN)
				}
				fmt.Fprintln(out)
				// A PROFILE read (cor:dmo:050:11): the server withholds the working
				// state, signalled by hasLiveSession null. Say so once and omit what
				// it masks — a reporting line, check status or boot pointer printed
				// from those nulls would claim facts the server refused to give.
				profile := !workingStateVisible(dto.HasLiveSession)
				if dto.OwnerName != nil && *dto.OwnerName != "" {
					fmt.Fprintf(out, "  owner: %s\n", *dto.OwnerName)
				}
				if !profile || dto.ReportsTo != nil {
					fmt.Fprintf(out, "  reports to: %s\n", reportsToLabel(dto.ReportsTo, dto.ReportsToRetired, dto.ReportsTo != nil || workingStateVisible(dto.HasLiveSession)))
				}
				// The recorded reporting CHOICE beside the relation (cli#933):
				// without it a recorded no-team and a never-chosen worker both read
				// "reports to: -". Null is withheld, never UNSET or no team.
				fmt.Fprintf(out, "  team placement: %s\n", placementText(dto.TeamPlacement, workerRefName(dto.ReportsTo)))
				if dto.URN != nil && *dto.URN != "" {
					fmt.Fprintf(out, "  urn: %s\n", *dto.URN)
				}
				// The portal link, immediately under the urn it opens and
				// labelled `URL:` — the framing the MCP node read
				// (`hadron_get_node`) already uses, so the standing instruction
				// every role agent carries ("never hand-build a portal link —
				// copy the URL line") reads the same wherever it is met.
				// Before this, worker reads printed no such line, which is why
				// the briefings needed an explicit carve-out permitting the one
				// link a worker composes by hand: its own signature
				// (hadron-server#1008).
				//
				// NOT the CLI's own `node get`, which prints no URL line: it
				// does not select Node.portalUrl, though the server has emitted
				// it since #881. That is the same parity gap this fixes for
				// workers, one surface over — filed as #515 rather than widened
				// into here (PR #513 review, Codex P2 + Copilot).
				//
				// Printed only when the server sent one. There is deliberately
				// no else-branch: no placeholder, no dash, and above all no
				// locally-composed fallback — a link to a guessed origin fails
				// silently for whoever clicks it, which is worse than the
				// caller seeing nothing (cor:api:230:01).
				if dto.PortalURL != nil && *dto.PortalURL != "" {
					fmt.Fprintf(out, "  URL: %s\n", *dto.PortalURL)
				}
				if dto.MemoryID != nil {
					fmt.Fprintf(out, "  memory: %s\n", *dto.MemoryID)
				}
				// As the server recorded it (cli#887): unknown prints nothing,
				// and a host or tool name is never promoted to a family.
				if dto.Family != nil && *dto.Family != "" {
					fmt.Fprintf(out, "  family: %s\n", *dto.Family)
				}
				// The HOLD (cor:agt:020:09) — whose name this is, which is a
				// different question from whether a session is live. Rendered
				// only when known: heldByUserId masks to null on deny, so
				// printing "held by: —" would answer "nobody" to a caller who
				// merely cannot see, and this is the surface someone checks
				// before asking for a name.
				if dto.HeldByUserID != nil {
					// The client is acquired HERE, not in RunE: this callback
					// does not run under --json, so an agent path paid for a
					// client it never used and gained a failure point for a
					// decoration it never renders (PR #504 review, suppressed).
					client, cerr := f.GraphQLClient()
					if cerr != nil {
						return cerr
					}
					fmt.Fprintf(out, "  held by: %s", describeHolder(cmd.Context(), client, *dto.HeldByUserID))
					if dto.HeldAt != nil {
						fmt.Fprintf(out, " (since %s)", *dto.HeldAt)
					}
					fmt.Fprintln(out)
				} else if workingStateVisible(dto.HasLiveSession) {
					// #487 — sayable here for the first time. The read was
					// permitted, so this null is an absence rather than a mask,
					// and the reader gets the answer they came for instead of
					// silence they have to interpret. Without the discriminator
					// this branch could not exist: it would tell a caller who
					// merely cannot see that the name is free, which is the one
					// thing it must never do.
					fmt.Fprintln(out, "  held by: nobody — binding it holds it")
				}
				// Liveness and last-driven, on their own line and never merged
				// into the hold above: they are the two facts "taken" used to
				// blur (#487). Printed only when the working state is visible —
				// a "driven: —" line would answer a question the server refused
				// to answer, and the hold branch above stays silent for exactly
				// the same reason.
				if workingStateVisible(dto.HasLiveSession) {
					fmt.Fprintf(out, "  driven: %s\n", renderLastDriven(dto.HasLiveSession, dto.LastActiveAt, time.Now()))
				}
				if profile {
					fmt.Fprintln(out, "  working state: not visible to you (profile only)")
				}
				if !profile || dto.CheckStatus != nil {
					fmt.Fprintf(out, "  check status: %s\n", output.SafeCell(channelCheckActivityLabel(dto.CheckStatus, dto.LastActiveAt, time.Now())))
					if dto.CheckStatus != nil {
						last := "never"
						if dto.CheckStatus.LastCheckedAt != nil {
							last = *dto.CheckStatus.LastCheckedAt
						}
						fmt.Fprintf(out, "  last team-channel check: %s\n", last)
					}
				}
				// Always printed: a dash is the documented answer for never
				// reported, masked or an older server (cli#1375).
				fmt.Fprintf(out, "  terminal: %s\n", terminalDetail(dto.Terminal, time.Now()))
				// Availability provenance (cli#1911): nothing for a null, which
				// is withheld or no record — never "available", never filled
				// from `team availability get`.
				writeWorkerAvailability(out, dto.Availability)
				// Model groups (cli#1485 S3): names when there are any, nothing for a
				// real [] (no model, or no group matches), "unavailable" for null.
				// Live matching information, never authorization.
				switch {
				case dto.ModelGroups == nil:
					fmt.Fprintln(out, "  model groups: unavailable")
				case len(dto.ModelGroups) > 0:
					names := make([]string, len(dto.ModelGroups))
					for i, g := range dto.ModelGroups {
						names[i] = output.SafeCell(g)
					}
					fmt.Fprintf(out, "  model groups: %s\n", strings.Join(names, ", "))
				}
				if dto.Retired {
					fmt.Fprintf(out, "  retired: %s\n", *dto.RetiredAt)
				}
				if preview != nil {
					label := preview.Label()
					if dto.BootPromptTargetDeleted != nil && *dto.BootPromptTargetDeleted {
						label += "; own pointer: " + output.SafeCell(cmdutil.BootPromptLabel(dto.BootPromptRef, dto.BootPromptTargetDeleted))
					}
					fmt.Fprintf(out, "  boot prompt (next bind): %s\n", label)
				} else if !profile || dto.BootPromptRef != nil {
					fmt.Fprintf(out, "  boot prompt: %s\n", cmdutil.BootPromptLabel(dto.BootPromptRef, dto.BootPromptTargetDeleted))
				}
				fmt.Fprintf(out, "  created: %s\n", dto.CreatedAt)
				// The RAW override, before the composed briefing and labelled
				// separately (PR #588 review, @copilot).
				//
				// `worker update` REPLACES rather than appends, so amending an
				// existing override means reading it and passing the whole
				// amended text — and this output printed only the COMPOSED
				// briefing, from which the override cannot be separated by eye.
				// The only way to read it was --json, so the documented
				// read-modify-write left a human copying the shared template
				// back into the override, which is the exact mistake the
				// command's own help warns against.
				//
				// Printed only when set: an absent line reads as "no override",
				// which is the truth, where "Prompt override: —" invites
				// reading a dash as the value.
				writeRenderedSigning(out, dto.RenderedSignature, dto.RenderedTrailer)
				writeSigningTemplates(out, dto.Signature, dto.Trailer)
				if err := writeWorkerLint(out, reads); err != nil {
					return err
				}
				if dto.Prompt != nil && *dto.Prompt != "" {
					fmt.Fprintf(out, "\n%s\n", *dto.Prompt)
				}
				return nil
			})
		},
	}
	return cmd
}

// writeWorkerLint prints the two advisory lint sections of `worker get`
// (cli#2007). Masked prints nothing; nothing served says so; a null page is
// unavailable, never "none".
func writeWorkerLint(out io.Writer, r *workerGetExtras) error {
	if r.lintMasked {
		return nil
	}
	// A blank line and a heading, so the lines do not read as part of the
	// template body printed above them (UX seat, cli#2012).
	if _, err := fmt.Fprint(out, "\nLint (advisory):\n"); err != nil {
		return err
	}
	if err := lintwarn.WriteSection(out, "signature lint", "the signature and trailer", r.signatureLint, false); err != nil {
		return err
	}
	switch r.promptLint.State {
	case lintwarn.PromptNothingServed:
		_, err := fmt.Fprintln(out, "prompt lint: nothing served to this worker's open session")
		return err
	case lintwarn.PromptOK:
		return lintwarn.WriteSection(out, "prompt lint", lintwarn.PromptSubject("the compiled revision recorded for the open session", r.promptLint.ProvenanceRevSeq), r.promptLint.Page, true)
	}
	return lintwarn.WriteSection(out, "prompt lint", "", nil, true)
}

// writeRenderedSigning prints the server-rendered signature and trailer
// (cli#1525) — the lines to copy — ahead of the raw templates, under the same
// rules: printed as the server sent it, never filled by the CLI.
func writeRenderedSigning(out io.Writer, signature, trailer *string) {
	writeSigningBlocks(out, "Signature", "Trailer", signature, trailer)
}

// writeSigningTemplates prints the raw signature and trailer templates (cli#916
// C4).
func writeSigningTemplates(out io.Writer, signature, trailer *string) {
	writeSigningBlocks(out, "Signature template", "Trailer template", signature, trailer)
}

// writeSigningBlocks prints a labelled signature and trailer block. Null is
// WITHHELD, so it prints nothing rather than a value; an empty value is a real
// setting (D8: it delivers nothing) and prints as (empty).
func writeSigningBlocks(out io.Writer, sigLabel, trailerLabel string, signature, trailer *string) {
	for _, t := range []struct {
		label string
		value *string
	}{{sigLabel, signature}, {trailerLabel, trailer}} {
		if t.value == nil {
			continue
		}
		v := *t.value
		if v == "" {
			v = "(empty)"
		}
		fmt.Fprintf(out, "\n%s:\n%s\n", t.label, v)
	}
}

// retireResultDTO is the stable --json shape of `worker retire`.
type retireResultDTO struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	RetiredAt *string `json:"retiredAt"`
	Status    string  `json:"status"`
	// Advisory is the cli#494 handoff advisory read before the confirmation:
	// stored continuity facts only, null where unavailable to this caller.
	Advisory retireAdvisoryDTO `json:"advisory"`
}

func newCmdWorkerRetire(f *cmdutil.Factory) *cobra.Command {
	var yes bool
	var instructionRaw string
	cmd := &cobra.Command{
		Use:   "retire <name-or-id> [--instruction <kind>:<ref>]",
		Short: "Retire a worker — it stops working; its name stays reserved",
		Long: `Retire a worker: it stops authoring and takes no new sessions, and its
name stays bound to it — PR trailers and chat history reference the name,
so retiring never frees it for a new casting. Retiring is
idempotent; there is no un-retire.

This is the normal end of a worker. A casting that NEVER did anything (a
typo'd cast) can instead be removed with ` + "`worker rm`" + `, the hard-delete escape,
which frees its name for a new casting. On a worker with any history, rm is
REFUSED (exit 5) and writes nothing — it does not retire it for you; run this
command instead.

Not the same as stepping away: to stop holding the name use ` + "`worker release`" + `,
and to take a worker off new work for a while use ` + "`team availability set`" + `.

Before it asks, retire prints a handoff advisory to stderr (also with --yes
and --json), read from what the server reports for the worker: whether the
last ended stint wrote the newest handoff (CURRENT), this is the first stint,
or no handoff from the last stint is visible to you (MISSING — not proof none
was written), plus a note when an open session may still write one. It states
only what is stored: it never says a handoff is unread, unconsumed or lost,
and "unavailable to you" is not evidence that none exists. Retirement stops
new bindings and deletes no handoff nodes. The advisory is a warning only — it
adds no refusal, prompt or acknowledgement; if it cannot be read, retire says
so and continues through the same confirmation. With --json, the result gains
an advisory object (continuityStatus, hasLiveSession, handoffURN; null means
unavailable).

Who may retire: the same people who may cast (` + "`worker cast --help`" + `). A NAME
resolves within --app, the App context or the binding; an id or worker URN
needs no App. On a terminal it asks first; without one, --yes is required
(exit 2 otherwise). The App the change targets is the worker's own.

` + instruction.StaffingHelp("workers.staff"),
		Example: `  hadron team worker retire Iris --app acme.com:eng-team --yes
  hadron team worker retire Iris --app acme.com:eng-team --yes --instruction task:hrn:agenttask:hrn:app:acme.com:eng-team:AT0.12`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			claim, instructed, err := staffingInstruction(cmd, f, instructionRaw)
			if err != nil {
				return err
			}
			w, err := workerForArg(cmd, f, args[0])
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			// cli#494: one advisory read, shown on stderr BEFORE the prompt
			// (and under --yes/--json). A warning only: it never refuses,
			// adds no prompt, and a failed read degrades to "unavailable".
			advisory := readRetireAdvisory(cmd.Context(), client, &w)
			writeRetireAdvisory(f.IOStreams.ErrOut, advisory)
			if err := cmdutil.Confirm(f.IOStreams, yes,
				RetireConfirmPrompt(w.Name, w.Id)); err != nil {
				return err
			}
			retired, err := retireWorker(cmd, client, &w, claim, instructed)
			if err != nil {
				return api.MapErrorKeepingCode(err)
			}
			if retired == nil {
				return exitcode.Newf(exitcode.Error, "server returned no worker")
			}
			dto := workerDTOFromFields(*retired)
			result := retireResultDTO{ID: dto.ID, Name: dto.Name, RetiredAt: dto.RetiredAt, Status: "retired", Advisory: advisory.retireAdvisoryDTO}
			return output.Write(f.IOStreams, f.JSON, result, func(out io.Writer) error {
				_, err := fmt.Fprintf(out, "✓ retired worker %s — the name stays bound to it (`worker rm` removes a casting that never did anything and frees its name)\n", dto.Name)
				return err
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "skip the confirmation prompt")
	cmd.Flags().StringVar(&instructionRaw, "instruction", "", instruction.StaffingFlagUsage)
	return cmd
}

// removeResultDTO is the stable --json shape of `worker rm`.
type removeResultDTO struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// removePreviewDTO is the stable --json shape of `worker rm --dry-run`: a
// preview, never a deletion, so status is "preview" and never "deleted".
type removePreviewDTO struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	AttestationRequired bool   `json:"attestationRequired"`
	Status              string `json:"status"`
}

// workerRmPreviewServerFloor is the server floor, in UTC, of the delete preview
// (the dry run): hadron-server#3605, merge commit 8bbf82dd, 2026-11-06.
const workerRmPreviewServerFloor = "2026-11-06"

func newCmdWorkerRm(f *cmdutil.Factory) *cobra.Command {
	var yes bool
	var confirmNoExternalAttribution bool
	var dryRun bool
	var instructionRaw string
	cmd := &cobra.Command{
		Use:     "rm <name-or-id> [--dry-run] [--instruction <kind>:<ref>]",
		Aliases: []string{"delete"},
		Short:   "Hard-delete a NEVER-USED casting (frees its name)",
		Long: `Hard-delete a worker that never did anything — the one removal escape,
for a miscast: wrong role, typo'd name. The server refuses
with WORKER_IN_USE when it has persisted references or an unreleased stint;
a worker with history retires instead
(` + "`worker retire`" + `), keeping its name reserved. Deleting also removes the
empty working memory, and — unlike retiring — frees the name.

Database checks cannot prove the absence of signed commits, trailers, PRs,
comments, reviews or other published artifacts naming this worker. Verify
their absence yourself, then explicitly pass --confirm-no-external-attribution.
Known or uncertain external attribution means retire instead. --yes only
skips the deletion prompt; it never supplies this separate attestation.
Missing attestation is WORKER_EXTERNAL_ATTRIBUTION_UNCONFIRMED (exit 2);
WORKER_IN_USE is exit 5.

WORKER_CENSUS_INCOMPLETE (also exit 5) is the server's fail-closed refusal when
its check for references did not finish: nothing was deleted, and references
were neither found nor ruled out. It is not WORKER_IN_USE and never means the
worker is unused or the delete is safe; retry later or retire (no bypass flag
exists). Exit 5 is shared, so a script branches on the --json failure
envelope's serverCode, on the real delete and on --dry-run alike.

A refusal from an older server is never retried without the attestation. Who
may delete: the same people who may cast. The App the change targets is the
worker's own.

--dry-run (deleteWorkerPreview) asks the server whether a delete would
be accepted by the same worker reference and act gate, and deletes nothing. It
is ADVISORY, not a reservation: it never replaces the attestation (the real rm
still requires --confirm-no-external-attribution, which --dry-run refuses
with exit 2 before any request, because it would never be sent), nothing is
held for the delete, and the real rm re-checks and may still refuse. It never
prompts, never retries and never falls back to another operation. Refusals
keep their exit codes: WORKER_NOT_FOUND and WORKER_REFERENCE_NOT_FOUND 4,
WORKER_IN_USE and WORKER_CENSUS_INCOMPLETE 5, FORBIDDEN 8. A passing --dry-run is
not a promise the real delete will pass. The preview's --json is
{id, name, attestationRequired, status: "preview"}. Needs a server from ` + workerRmPreviewServerFloor + `
or later; an older server refuses the unknown field and the command stops.
With --instruction the preview is NOT write-free: it records one claim event
and bumps the fences, as an instructed cast preview does.

` + instruction.StaffingHelp("workers.staff"),
		Example: `  hadron team worker rm Irsi --yes --confirm-no-external-attribution
  hadron team worker rm Irsi --dry-run`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Refused before any request: the preview sends no attestation, so
			// accepting the flag would let a caller believe they attested.
			if dryRun && confirmNoExternalAttribution {
				return exitcode.Newf(exitcode.Usage, "--dry-run never sends --confirm-no-external-attribution: the preview does not take the attestation; drop one of them")
			}
			claim, instructed, err := staffingInstruction(cmd, f, instructionRaw)
			if err != nil {
				return err
			}
			w, err := workerForArg(cmd, f, args[0])
			if err != nil {
				return err
			}
			if dryRun {
				client, err := f.GraphQLClient()
				if err != nil {
					return err
				}
				attestationRequired, claimed, err := deleteWorkerPreview(cmd, client, &w, claim, instructed)
				if err != nil {
					return api.MapErrorKeepingCode(err)
				}
				dto := removePreviewDTO{ID: w.Id, Name: w.Name, AttestationRequired: attestationRequired, Status: "preview"}
				return output.Write(f.IOStreams, f.JSON, dto, func(out io.Writer) error {
					fmt.Fprintf(out, "preview: the server would accept a delete request for worker %s (%s)\n", w.Name, w.Id)
					fmt.Fprintf(out, "nothing was deleted, and the name is not reserved — the real rm re-checks and may still refuse\n")
					if dto.AttestationRequired {
						fmt.Fprintf(out, "the attestation is still required: rm needs --confirm-no-external-attribution once you have verified no external artifact names this worker\n")
					}
					if claimed {
						fmt.Fprintf(out, "the instruction went out through the worker session; the server records a claim it admits (never a host-launched session's) and the preview is not write-free\n")
					}
					return nil
				})
			}
			if err := cmdutil.ConfirmDeletion(f.IOStreams, yes,
				fmt.Sprintf("worker %s (%s) — this frees its name. Have you verified no signed commit, trailer, PR, comment, review or published artifact names it? Database checks cannot prove external absence; known or uncertain history means retire. The separate --confirm-no-external-attribution flag attests your check", w.Name, w.Id)); err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			var attestation *bool
			if confirmNoExternalAttribution {
				attestation = &confirmNoExternalAttribution
			}
			deleted, err := deleteWorker(cmd, client, &w, attestation, claim, instructed)
			if err != nil {
				return api.MapErrorKeepingCode(err)
			}
			if !deleted {
				return exitcode.Newf(exitcode.Error, "worker %s was not deleted", w.Name)
			}
			result := removeResultDTO{ID: w.Id, Name: w.Name, Status: "deleted"}
			return output.Write(f.IOStreams, f.JSON, result, func(out io.Writer) error {
				_, err := fmt.Fprintf(out, "✓ deleted never-used worker %s — its name is free again\n", w.Name)
				return err
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "skip the confirmation prompt")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "ask the server whether a delete would be accepted, without deleting or reserving anything (advisory; never takes the attestation)")
	cmd.Flags().BoolVar(&confirmNoExternalAttribution, "confirm-no-external-attribution", false, "attest you verified no external artifact attributes work to this worker; known or uncertain history means retire")
	cmd.Flags().StringVar(&instructionRaw, "instruction", "", instruction.StaffingFlagUsage)
	return cmd
}

// releaseResultDTO is the stable --json shape of `worker release`.
//
// `wasHeld` + `releasedFromUserId` describe the state BEFORE the call, because
// that is the only place the answer exists: the mutation returns the worker
// post-release, where the hold is null by definition. A consumer that wanted
// to know whether anything happened could not compute it from the payload
// otherwise.
type releaseResultDTO struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	URN  *string `json:"urn"`
	// WasHeld says whether this call ENDED a hold. Definite since
	// hadron-server#1073 — `releasedFrom` is non-null exactly when the write
	// released something, so `false` is now a fact rather than a guess.
	//
	// It used to be TRUE-or-NULL and never false, because the only evidence was
	// the client's own pre-read of `heldByUserId`, which masks to null on deny:
	// nil READ ON ITS OWN meant "unheld OR held and invisible to you", and
	// emitting `false` would have told a caller the name was free to bind when
	// the next `session start` would answer WORKER_HELD (PR #504 review, twice).
	//
	// The hedge is retired because the ambiguity is, not because we decided to
	// live with it: the answer now comes from inside the guarded write instead
	// of from a read that could be masked. **A consumer branching on `null`
	// here will no longer see one** — that branch detected a condition that no
	// longer exists.
	//
	// KEPT DEFINITE over @codex's P1, which asked for the documented
	// true-or-null domain back on the grounds that an agent switching on those
	// two values silently takes neither branch. Real, and outweighed here —
	// deliberately, and NOT the way the `status` literal went in the same
	// review (Holger, 2026-09-03):
	//
	//   - a RENAME leaves a consumer no way to reach the old branch; a WIDENED
	//     domain leaves `if (wasHeld)` working and only the strict `=== null`
	//     test stranded, on the one path where the answer is now knowable;
	//   - the improved evidence here is NOT reachable without re-reading this
	//     key, because `releasedFrom` and `notified` are new keys a consumer
	//     must adopt anyway — so keeping the hedge costs an update and buys
	//     nothing, where keeping the status literal cost nothing and bought
	//     compatibility;
	//   - and publishing `null` now would mean saying "I could not tell" on a
	//     path where the server just told us, which is precisely the hedge
	//     outliving its premise that this change exists to retire.
	WasHeld bool `json:"wasHeld"`
	// ReleasedFromUserID is the holder the WRITE ended, null on the idempotent
	// path. The ID, not a display label (review:entity-fields-not-display-labels)
	// — it addresses a person the caller may need to contact.
	//
	// KEPT at its old name and shape rather than folded into ReleasedFrom
	// below: agents parse this, and its meaning did not change — only its
	// PROVENANCE, from this command's pre-read to the server's answer, which is
	// strictly more correct on the retry path where the pre-read was wrong.
	// It mirrors `releasedFrom.id`.
	ReleasedFromUserID *string `json:"releasedFromUserId"`
	// ReleasedFrom is the sanitized identity of that holder (#1073) — id,
	// handle, URN, and a gated display name. Null on the idempotent path.
	//
	// A PROJECTION rather than a `User`, which is the whole point: the admin
	// path exists for a departed colleague, and `leaveApp` deletes the
	// AppMember row while the hold survives, so this is often the caller's ONLY
	// route to that person's identity. It is also why `name` may be null while
	// `handle` is not — render the handle, never a dash.
	ReleasedFrom *releasedFromDTO `json:"releasedFrom"`
	// Forced is true when the caller was NOT the prior holder — an admin
	// force-release, the one act that takes a name without its holder acting,
	// and the one that posts to the team chat.
	//
	// SERVER-COMPUTED since #1073, and that is what makes it definite. This
	// command used to classify it by comparing the holder against its own
	// identity read, and emitted NULL when that read failed — because `false`
	// would have claimed a private act and `true` an announcement, neither of
	// which it could support. The server compares the authenticated principal
	// against the hold the write ended, in the same transaction, so `false` now
	// means the holder was YOU or nothing was released — never "could not
	// tell". **The `null` a consumer used to handle can no longer occur.**
	Forced bool `json:"forced"`
	// Notified is whether the team-chat notice was posted, and it has THREE
	// states on purpose (#1073):
	//
	//   null   no notice was owed — a self-release, or nothing released
	//   true   owed and posted
	//   false  OWED AND FAILED, with the release still done
	//
	// The last one is why this is not a plain bool: an unreachable chat must
	// never block an admin recovering a departed colleague's names, so the
	// notice can fail while the act succeeds. Collapsing null and false would
	// leave a client unable to say "this may have gone unannounced" — and the
	// only honest UI for a claim you cannot make is silence, which throws the
	// field away.
	Notified *bool  `json:"notified"`
	Status   string `json:"status"`
}

// releasedFromDTO is the `releasedFrom` projection, mirrored as an explicit DTO
// so `--json` stays put across regenerations.
//
// Four fields, and no more, deliberately. The server made this a separate type
// from `User` precisely so a client cannot reach the ungated tail
// (`policy`, `identityProvider`, `externalId`, `githubId`, `roles`,
// `maxReferrals`) by selecting further — mirroring it wider here would be
// asking for that door to be reopened.
type releasedFromDTO struct {
	ID string `json:"id"`
	// Handle is what a receipt falls back to when Name is withheld — the
	// identifier that survives the #384 gate, since only `name` carries it.
	//
	// NULLABLE, and not claimed otherwise (@copilot). The schema models it as
	// `String`, and `urn` documents its own null as "a handle-less user" — so
	// surviving the GATE is what this field is good for, not existence. The
	// receipt therefore falls back again, to the id.
	Handle *string `json:"handle"`
	// URN is hrn:user:<handle>, null for a handle-less user.
	URN *string `json:"urn"`
	// Name is withheld (null) from a viewer who is not the user themselves, a
	// platform admin, or a co-member of one of their orgs — the same gate it
	// carries on `User`. An admin releasing a colleague who has LEFT the org
	// sees null here, which is the ordinary case for this command, not an edge.
	Name *string `json:"name"`
}

// releasedFromDTOFrom maps the projection, preserving absent-vs-empty.
func releasedFromDTOFrom(r *gen.ReleaseWorkerReleaseWorkerReleaseWorkerPayloadReleasedFromReleasedFromUser) *releasedFromDTO {
	if r == nil {
		return nil
	}
	return &releasedFromDTO{ID: r.Id, Handle: r.Handle, URN: r.Urn, Name: r.Name}
}

// releasedFromLabel renders the projection for a human receipt.
//
// Name first, handle second, id last — and the FALLBACK is the point rather
// than defensiveness. `name` is gated, and the population this command's admin
// path serves (a colleague who has left the org) is exactly the one for whom it
// resolves null, so "released from —" would be the ordinary output rather than
// a rare one. `@handle` is the next rung, and it is NULLABLE too (@copilot) —
// the schema says `String`, and a handle-less user would render a bare "@" —
// so there is a third: the id, which is not a good label and is not meant to
// be. It is the one that cannot be absent.
//
// It also replaces a `describeHolder` round trip per receipt line: the whole
// reason the payload carries an identity is that the caller may have no other
// route to it.
func releasedFromLabel(r *releasedFromDTO) string {
	switch {
	case r == nil:
		return "nobody"
	case r.Name != nil && *r.Name != "":
		return *r.Name
	case r.Handle != nil && *r.Handle != "":
		return "@" + *r.Handle
	default:
		return r.ID
	}
}

// currentUserID reads the caller's own user id. THREE states, not two
// (PR #504 review): the id; "" with known=true for a caller that definitively
// has no user; and known=false when the lookup itself FAILED.
//
// Collapsing the last two is the "unknown is not none" mistake
// (review:a-claim-must-not-outrun-its-evidence). A failed AuthContext read is
// not evidence that the caller is somebody else — treating it as such
// reclassifies a legitimate self-release as a force-release, refuses it
// non-interactively, and then claims a team-chat announcement the server never
// made.
//
// authContext rather than `me` on purpose: it is credential-agnostic, so an
// App-key caller resolves to a null user rather than an error. That IS an
// answer — per cor:agt:020:09 an App key holds nothing, so such a caller is
// never the holder.
func currentUserID(ctx context.Context, client graphql.Client) (id string, known bool) {
	resp, err := gen.AuthContext(ctx, client)
	if err != nil || resp.AuthContext == nil {
		return "", false
	}
	if resp.AuthContext.User == nil {
		return "", true // an App key holds nothing: definitively not the holder
	}
	return resp.AuthContext.User.Id, true
}

// describeHolder renders a prior holder for a human prompt: their name when it
// can be read, the raw id when it cannot.
//
// Decoration, never a gate — the same posture as describeApp. A caller
// entitled to release a name may not be entitled to read the holder's user
// record, and failing the release over a display label would be absurd.
func describeHolder(ctx context.Context, client graphql.Client, userID string) string {
	resp, err := gen.GetUser(ctx, client, userID)
	if err != nil || resp.User == nil {
		return userID
	}
	// Server-authored display strings: single-lined before they reach a prompt
	// or a refusal, so a control byte cannot forge a line or an escape (#1862).
	name, handle := "", ""
	if resp.User.Name != nil {
		name = output.SafeCell(*resp.User.Name)
	}
	if resp.User.Handle != nil {
		handle = output.SafeCell(*resp.User.Handle)
	}
	switch {
	case name != "" && handle != "":
		return fmt.Sprintf("%s (@%s)", name, handle)
	case handle != "":
		return "@" + handle
	case name != "":
		return fmt.Sprintf("%s (%s)", name, userID)
	default:
		return userID
	}
}

// releaseWithPrecondition sends the release with EXACTLY ONE assertion about
// the hold — the holder the caller classified against, or that there is none.
//
// Never both: the server refuses BAD_USER_INPUT for that, and the two arguments
// exist as a pair rather than as one nullable id precisely so "expect nobody"
// and "no expectation" cannot collapse into each other through key presence
// (hadron-server#1084; findings:optional-arg-meets-presence-semantics).
//
// Never NEITHER, either — that is the old unconditional behaviour, and it is
// the thing #522 removes. A nil holder means "assert unheld", not "assert
// nothing"; reading it as the latter is how the silent force-release came back.
func releaseWithPrecondition(
	ctx context.Context, client graphql.Client, workerID string, priorHolder *string,
) (*gen.ReleaseWorkerResponse, error) {
	if priorHolder != nil {
		return gen.ReleaseWorker(ctx, client, workerID, priorHolder, nil)
	}
	return gen.ReleaseWorker(ctx, client, workerID, nil, boolPtr(true))
}

// assertRetirementUnchanged re-reads the worker and refuses if its RETIREMENT
// state moved since w was read.
//
// The hold's race is closed by the precondition; this one is not, and cannot be
// from here — `releaseWorker` asserts who holds the name, not whether the
// worker is still working. Retirement decides what releasing MEANS: whether the
// working memory and handoff history pass to a next holder, or simply stay with
// the name because nobody can bind a retired one. Both the confirmation and the
// receipt say which, so a retirement landing mid-flight leaves the caller having
// been told the wrong thing.
//
// Called before EVERY release, including each retry (PR #524 review, Codex P2).
// The retry path has the longest window in the command — a refused round trip
// plus, on the interactive branch, however long someone reads a prompt — and it
// was the one path that had no re-read at all.
func assertRetirementUnchanged(ctx context.Context, client graphql.Client, w gen.WorkerFields) error {
	fresh, err := gen.GetWorker(ctx, client, w.Id)
	if err != nil {
		return api.MapError(err)
	}
	if fresh.Worker == nil {
		return exitcode.Newf(exitcode.NotFound, "no worker %q", w.Id)
	}
	if (w.RetiredAt == nil) != (fresh.Worker.RetiredAt == nil) {
		state := "retired"
		if fresh.Worker.RetiredAt == nil {
			state = "un-retired"
		}
		return exitcode.Newf(exitcode.Conflict,
			"%s was %s while this ran, which changes what releasing it means; re-run to see the current state",
			w.Name, state)
	}
	return nil
}

// informedRelease is GONE with #1073, and it is worth saying why rather than
// just deleting it. It carried `holder` and `forced` back from the retry
// because the caller had no other way to describe an act it had mis-classified
// — the pre-read that classified it was, on this path, by construction the
// thing the server had just refused. The payload now answers both from inside
// the guarded write, so the retry returns only the response and the receipt
// reads the same fields it reads on the ordinary path. ONE description of the
// outcome instead of two that had to agree.

// offerInformedRelease turns a refused assertion into a second, TRUTHFUL offer,
// and performs it at most once.
//
// The refusal carries the hold found now, which is strictly better information
// than the caller had: it comes from inside the guarded write, and it is
// visible even to a caller who cannot READ heldByUserId — the server says so
// explicitly, since reaching this resolver already required the read gate the
// masking rule applies to. So this is the one place the command can speak about
// a hold it could not otherwise see.
//
// One retry, never a loop. If the hold moves again the caller is told and the
// command stops: a loop here would be a client racing a human.
func offerInformedRelease(
	ctx context.Context, f *cmdutil.Factory, client graphql.Client,
	w gen.WorkerFields, stale api.HoldStaleDetail, me string, meKnown, yes bool,
) (*gen.ReleaseWorkerResponse, error) {
	var zero *gen.ReleaseWorkerResponse
	// The name is held by NOBODY now — so the caller asserted a holder and that
	// hold was released underneath them. There is nothing to release, and the
	// act they approved is not available to perform.
	//
	// Refused rather than reported as a success: the outcome they wanted does
	// hold (the name is free), but a "released" receipt would claim this
	// command did it, and a force-release receipt would claim a team-chat
	// notice that never happened.
	if !stale.Held {
		return zero, exitcode.Newf(exitcode.Conflict,
			"the hold on %s was released while this ran, so there is nothing left to release — "+
				"nothing was changed; re-run to see the current state", w.Name)
	}
	// Somebody holds it. Whether that is a force-release depends on WHO, and
	// the server does not say — deliberately, since it throws before comparing
	// the holder to the caller and the holder may BE the caller.
	mine := meKnown && me != "" && stale.HolderID == me
	if mine {
		// It is my own name after all — the classification was wrong, not the
		// intent. A self-release owes nobody notice and no confirmation, so
		// this proceeds without asking, exactly as it would have if the hold
		// had been readable in the first place.
		//
		// Still re-reads retirement: no prompt was shown here, but the RECEIPT
		// still describes the transfer, and a round trip has passed since the
		// only previous check.
		if err := assertRetirementUnchanged(ctx, client, w); err != nil {
			return zero, err
		}
		resp, err := gen.ReleaseWorker(ctx, client, w.Id, &stale.HolderID, nil)
		if err != nil {
			return zero, api.MapError(err)
		}
		// No holder or forced carried back: the payload states both, and the
		// `boolPtr(false)` that used to ride along here was this command
		// asserting a self-release from an identity read that had already
		// proved unreliable on this path.
		return resp, nil
	}
	// A force-release, and one the caller has NOT been asked about — either no
	// prompt was shown (the hold was invisible or absent when classified), or
	// the prompt named somebody else. Consent has to be re-taken against the
	// truth, which is the whole point of the server returning the holder.
	if !yes {
		if !f.IOStreams.IsInputTerminal() {
			// Hedged on the same condition as the prompt below, and for the
			// same reason: with meKnown false the holder may BE the caller, so
			// asserting a force-release and a chat notice describes an act that
			// may not happen. Codex flagged the prompt; this refusal had the
			// identical defect one line up, and a message that is wrong is
			// worse here than in the prompt — a refusal is what someone pastes
			// into an issue.
			act := "releasing it now would be an admin force-release and would post to the team chat"
			if !meKnown {
				act = "this CLI could not read your own identity to tell whether that is you, and if it is not, " +
					"releasing it posts to the team chat"
			}
			return zero, exitcode.Newf(exitcode.Conflict,
				"%s is held by %s, which this could not see when it started — %s, so it is refused without --yes; "+
					"nothing was changed",
				w.Name, holderPhrase(ctx, client, &stale.HolderID), act)
		}
		// releasePrompt, NOT a second prompt of its own (PR #524 review, Codex
		// P2). Two things follow from reusing it.
		//
		// It carries the UNKNOWN-IDENTITY hedge, which a hand-rolled prompt
		// here did not: when the AuthContext read failed, `mine` is false
		// because it could not be established — NOT because the holder is
		// somebody else — and the holder may well be the caller. Asserting a
		// force-release and a team-chat notice there describes a public act
		// that may not happen, which is #504's "unknown is not none" in the one
		// place it had not yet been fixed. `classified` is meKnown, so the
		// wording hedges exactly when the classification does.
		//
		// And it keeps ONE description of this act. Two prompt builders for the
		// same operation drift, and the retirement transfer clause is precisely
		// the kind of detail that would drift out of the copy.
		prompt := staleReleasePrompt(w.Name, describeHolder(ctx, client, stale.HolderID), w.RetiredAt, meKnown)
		if err := cmdutil.Confirm(f.IOStreams, false, prompt); err != nil {
			return zero, err
		}
	}
	// The retirement the PROMPT just described, re-checked before acting on the
	// consent it obtained. This is the longest window in the command — a
	// refused round trip plus however long someone reads a confirmation — and
	// the prompt's transfer clause is exactly what a retirement invalidates.
	if err := assertRetirementUnchanged(ctx, client, w); err != nil {
		return zero, err
	}
	// Asserted against the holder the caller was just shown, so the act
	// performed is the act consented to — and if the hold moves AGAIN in this
	// window, the server refuses a second time and this stops rather than
	// retrying into a race.
	resp, err := gen.ReleaseWorker(ctx, client, w.Id, &stale.HolderID, nil)
	if err != nil {
		if again, ok := api.WorkerHoldStaleDetail(err); ok {
			return zero, exitcode.Newf(exitcode.Conflict,
				"the hold on %s changed again while this ran — it is %s now; nothing was changed, re-run to see "+
					"the current state",
				w.Name, holderPhrase(ctx, client, staleHolderPtr(again)))
		}
		return zero, nameHolderOnForbidden(ctx, client, stale.HolderID, err)
	}
	// No classification carried back. This used to compute `forced` — true when
	// the identity read worked, honestly nil when it did not — and that nil was
	// the last surviving "we cannot tell" in the receipt. The payload's `forced`
	// is computed against the authenticated principal server-side, so the one
	// path where this client could never answer is the one where the server
	// always can.
	return resp, nil
}

// releaseRemedy is the sentence a refused force-release ends on: whose hold it
// is and who can lift it. Wording matches heldRefusal's ("the holder — or an
// App/org admin"); in a user-owned App the App's owner is that admin.
func releaseRemedy(holder string) string {
	return fmt.Sprintf("the worker (the ref given is not shown) is held by %s; only the holder, or an App or org admin, can release it", holder)
}

// nameHolderOnForbidden maps a release error through api.MapError and, when it
// is the server's not-authorized refusal (exit Forbidden), adds the holder and
// the remedy BEFORE the server's own sentence, which stays in the message and
// keeps its exit code. Any other error maps exactly as it did.
func nameHolderOnForbidden(ctx context.Context, client graphql.Client, holderID string, err error) error {
	mapped := api.MapError(err)
	code := exitcode.FromError(mapped)
	if code != exitcode.Forbidden {
		return mapped
	}
	return exitcode.New(code, fmt.Errorf("%s: %w", releaseRemedy(describeHolder(ctx, client, holderID)), mapped))
}

// staleHolderPtr renders a HoldStaleDetail's holder for holderPhrase, which
// takes the same nil-means-no-hold shape the Worker field uses.
func staleHolderPtr(d api.HoldStaleDetail) *string {
	if !d.Held {
		return nil
	}
	return &d.HolderID
}

func newCmdWorkerRelease(f *cmdutil.Factory) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use: "release <name-or-id>",
		// Short is rendered ALONE on `worker --help`, without the Long that
		// qualifies it — so it must not promise a next holder either
		// (PR #504 review).
		Short: "Clear the hold on a worker name",
		Long: `Release the HOLD on a worker name. A name is held by a
PERSON, and this is the ONLY thing that frees one — not ` + "`team session end`" + `, not
an idle window, not an expiry, not a reap, not closing your chat session.

RELEASING IS NOT RETIRING. The worker keeps working, keeps its name, keeps
its history; the name is not freed for a different casting (it stays
permanently allotted to this one). All that changes is who
may bind it next. To stop a worker instead, use ` + "`worker retire`" + `.

A RETIRED worker can be released — the call succeeds — but nobody can bind
it afterwards either way (` + "`session start`" + ` refuses WORKER_RETIRED whether or
not the name is held). Releasing one clears the hold and nothing else; the
receipt and the confirmation say so for the worker in front of you.

WHAT GOES WITH IT: the worker's working memory and handoff history follow
the NAME, not the holder — so releasing hands your notes to whoever takes
it next. That is the intended transfer, and the reason nothing private
belongs in a worker memory. (For a retired worker there is no next holder,
so they simply stay with the name.)

TWO ACTS, and the server decides which you may perform. Releasing YOUR OWN
name owes nobody notice. Releasing SOMEONE ELSE'S is an admin
force-release: it exists so a departed colleague's names are not held
forever, and it ANNOUNCES ITSELF IN THE TEAM CHAT, naming you and them.
This command tells you which one you are about to do, and asks first when
it is the second.

THE ACT PERFORMED IS THE ACT DESCRIBED. The release states the hold it was
classified against, and the server refuses if that is not the hold it is
about to write — so a hold taken, moved or released while you were reading
the prompt cannot turn a routine hand-back into a force-release. This is
enforced by the write itself, not by a check before it, so there is no
window between the two.

If the hold turns out to be something else, you are TOLD WHO and asked
again against the truth, rather than refused outright — including when the
hold was never visible to you in the first place. Nothing is changed
before you answer. Without a terminal, that second question is a refusal
unless --yes.

Idempotent: releasing a name nobody holds changes nothing and says so.

THE RECEIPT REPORTS WHAT THE SERVER DID, not what this command predicted.
It names the holder the WRITE ended — including one
you were never permitted to see — says whether the act was a
force-release, and says whether the team-chat notice was posted. The
notice is best-effort, so it can FAIL while the release stands: when that
happens you are told, because you are then the only person who knows the
team was not informed.

The person is named from the release itself rather than looked up, so a
holder whose user record you may not read is still named. Their display
name may be withheld — an admin releasing a colleague who has LEFT the
org is the ordinary case — and the receipt falls back to their @handle,
then to their id.`,
		Example: `  hadron team worker release Iris
  hadron team worker release hrn:worker:acme.com:eng-team:iris --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			w, err := workerForArg(cmd, f, args[0])
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			// The hold BEFORE the call. The mutation returns the worker
			// post-release, where it is null by construction, so this is the
			// only moment the prior state is knowable.
			priorHolder := w.HeldByUserId
			// NO VISIBILITY PROBE. An earlier version inferred one from
			// prompt/memoryId being readable, since heldByUserId
			// is masked alongside them. That is UNSOUND: all three are
			// legitimately nullable — an agent with no template, no per-worker
			// override, and a best-effort memory provision that failed — so a
			// real, visible, unheld worker read as "cannot see" and got hedged
			// output plus a spurious prompt. The repo's own retiredWorkerJSON
			// fixture has exactly that shape (PR #504 review).
			//
			// There is no explicit "can you read working state" signal on
			// Worker, so a nil hold is IRREDUCIBLY ambiguous: unheld, or held
			// and masked from you. The command therefore never claims which,
			// and does not prompt — prompting on every idempotent no-op would
			// spend the case #495 asked to keep quiet in exchange for a guess.
			// hadron-server#1073 asks for the prior holder in the payload,
			// which resolves this outright: the receipt could report what
			// happened rather than predict it.
			me, meKnown := currentUserID(ctx, client)
			// A THREE-state answer: yes, no, or "cannot tell". Nil only when
			// the identity lookup failed against a HELD name — the one case
			// where we genuinely do not know whether this is a public act.
			//
			// SINCE #1073 THIS PREDICTION HAS EXACTLY ONE JOB: deciding whether
			// to ASK. It no longer reaches the receipt, which reports the
			// server's own `forced` — so the honest-unknown that used to be
			// published is gone, and what remains here is a conservative guess
			// about consent, where treating "cannot tell" as force is right.
			// Predicting an act and reporting one are different jobs, and the
			// nil was only ever unavoidable in the second.
			var forced *bool
			if priorHolder != nil && meKnown {
				forced = boolPtr(*priorHolder != me)
			}

			// Only the force branch prompts. A self-release loses nothing and
			// notifies nobody, and a prompt on the ordinary end-of-work step
			// is the kind people learn to --yes past reflexively — which would
			// then also skip the prompt that matters.
			//
			// Confirm, not ConfirmDeletion: nothing is destroyed, and "This
			// cannot be undone" would be false — the next holder can release
			// it back.
			if priorHolder != nil && (forced == nil || *forced) && !yes {
				// Built only when a prompt can be shown: describeHolder costs
				// a read, and the prompt is an ARGUMENT to Confirm, so
				// composing it unconditionally would make --yes pay for a
				// string Confirm discards.
				// The KNOWN force branch states it flatly. Reusing the "if it
				// is not" hedge there — written for the unknown-identity branch
				// — made the one case we are CERTAIN about sound conditional,
				// which is backwards (PR #504 review).
				//
				// The transfer clause is instance-specific either way: nobody
				// takes a retired name, so promising a next holder there is the
				// same false promise the receipt avoids.
				// Confirm refuses outright without a TTY, so resolving the
				// holder there is a GetUser round trip — and an audit event —
				// spent on a string nobody will read. The comment above claimed
				// the prompt is built only when it can be shown; this makes it
				// true (PR #504 review).
				if !f.IOStreams.IsInputTerminal() {
					// The refusal NAMES the holder and says who can release it
					// (#1859). This is the one place the read is spent without a
					// reader of a prompt: the refusal is what an agent pastes
					// into an issue, and "refusing to proceed without --yes"
					// alone left it asking "held by whom?" (plan ruling R3,
					// reversing #504's no-GetUser pin on this path). Same exit
					// code (Usage) and the same leading phrase as before.
					holder := describeHolder(ctx, client, *priorHolder)
					return exitcode.Newf(exitcode.Usage, "%v: %s",
						cmdutil.Confirm(f.IOStreams, false, ""), releaseRemedy(holder))
				}
				prompt := releasePrompt(w.Name, describeHolder(ctx, client, *priorHolder),
					w.RetiredAt, forced != nil)
				if err := cmdutil.Confirm(f.IOStreams, false, prompt); err != nil {
					return err
				}
			}

			// RETIREMENT re-read — KEPT, and deliberately not narrowed (#522).
			//
			// The HOLD's race is closed by the precondition below, and the
			// re-read that used to guard it is gone. This half stays, because
			// the precondition says nothing about retirement: it asserts who
			// holds the name, not whether the worker is still working. A
			// retirement landing mid-flight changes what releasing MEANS —
			// whether the working memory and handoff history pass to a next
			// holder or simply stay with the name — and #504's review added
			// this guard for that.
			//
			// An earlier draft of #522 scoped it to the prompted path, on the
			// reasoning that only a shown confirmation can be invalidated. The
			// repo's own test refused that: it pins the refusal under --yes,
			// where no prompt is shown at all. Waiving the QUESTION is not
			// waiving the ACT's meaning, and #522 was asked to remove the hold
			// mitigation — not to quietly weaken a neighbouring guard while
			// nobody was looking at it.
			if err := assertRetirementUnchanged(ctx, client, w); err != nil {
				return err
			}

			// THE PRECONDITION (hadron-server#1084) — this is what #522 is for.
			//
			// The old code re-read the hold and refused on a change. That only
			// ever NARROWED the race to one round trip; it could not close it,
			// because no client can. The assertion below is enforced by the
			// guarded write itself, so between the classification and the
			// release there is no window at all.
			//
			// The assertion states exactly what the caller was told: the holder
			// the prompt named, or — when no hold was visible and so no prompt
			// was shown — that there is nobody to release. That second one is
			// the case worth having. Before this, a nil hold meant the CLI
			// asked NOTHING and released unconditionally, so a hold taken in
			// the interval, or one merely masked from this caller, was
			// force-released in silence and announced in the team chat for an
			// act nobody was asked about.
			resp, err := releaseWithPrecondition(ctx, client, w.Id, priorHolder)
			if err != nil {
				stale, isStale := api.WorkerHoldStaleDetail(err)
				if !isStale {
					// A force-release the server refuses as not-authorized names
					// the holder and who can release it; a self-release is never
					// decorated (#1859).
					if priorHolder != nil && (forced == nil || *forced) {
						return nameHolderOnForbidden(ctx, client, *priorHolder, err)
					}
					return api.MapError(err)
				}
				// The assertion was wrong. The server refused rather than
				// performing an act nobody described — now decide what the
				// caller is actually being offered, from the hold it found NOW.
				//
				// This is also the branch that keeps a legitimate operation
				// possible. A caller who cannot READ the hold classifies it as
				// nil and asserts "unheld"; without a retry they would be
				// refused forever, since re-running re-derives the same wrong
				// assertion. So the refusal is turned into an informed offer
				// exactly once.
				retry, rerr := offerInformedRelease(ctx, f, client, w, stale, me, meKnown, yes)
				if rerr != nil {
					return rerr
				}
				resp = retry
			}
			if resp.ReleaseWorker == nil || resp.ReleaseWorker.Worker == nil {
				return exitcode.Newf(exitcode.Error, "server returned no worker")
			}
			payload := resp.ReleaseWorker
			// EVERYTHING THE RECEIPT ASSERTS NOW COMES OFF THE PAYLOAD (#1073).
			//
			// This is the adoption, and it is a deletion rather than an
			// addition. The command used to derive `wasHeld` from its own
			// pre-read of a maskable field and `forced` by comparing the holder
			// against its own identity read — two client-side classifications
			// that were wrong in the same place: the retry path, where the
			// pre-read was by construction the thing the server had just
			// refused. Both now come from inside the guarded write.
			//
			// So the local `priorHolder`, `wasHeld` and `forced` keep exactly
			// one job between them — deciding what to ASK before the act. What
			// happened is the server's to report.
			releasedFrom := releasedFromDTOFrom(payload.ReleasedFrom)
			dto := workerDTOFromFields(payload.Worker.WorkerFields)
			result := releaseResultDTO{
				ID: dto.ID, Name: dto.Name, URN: dto.URN,
				WasHeld:      releasedFrom != nil,
				ReleasedFrom: releasedFrom,
				Forced:       payload.Forced,
				Notified:     payload.Notified,
				Status:       "released",
			}
			if releasedFrom != nil {
				result.ReleasedFromUserID = &releasedFrom.ID
			}
			// "no-visible-hold" — the PUBLISHED literal, kept (@codex P1).
			//
			// Its MEANING got stronger and its spelling did not, deliberately.
			// The name dates from when the only evidence was a pre-read of a
			// maskable field, so it hedged about visibility; `releasedFrom` is
			// null exactly when the write ended nothing, so this branch is now a
			// statement about the ACT. An earlier revision renamed it to match.
			//
			// That was wrong, and the argument against it is the one this repo
			// already makes about `--json`: a status is a BRANCH KEY, and an
			// agent matching the documented literal would silently fall through
			// to no branch at all — a rename is the one change that fails
			// without erroring anywhere. The improved evidence is already
			// exposed through `wasHeld`, `releasedFrom` and `notified`, which
			// are new keys nobody is matching yet, so the rename bought nothing
			// a consumer could not already read.
			//
			// The two breaks in this change are the ones that could not be
			// avoided — a `null` that can no longer occur. This one could.
			if releasedFrom == nil {
				result.Status = "no-visible-hold"
			}
			return output.Write(f.IOStreams, f.JSON, result, func(out io.Writer) error {
				// NOTHING WAS RELEASED, and that is now sayable flatly.
				//
				// This used to read "no hold was visible to you", hedged
				// because the only evidence was a pre-read of a field that
				// masks on deny — nil meant "unheld OR held and invisible to
				// you", and "was not held" would have told a caller the name
				// was free to bind when the next `session start` answers
				// WORKER_HELD. The server now says whether the write ended a
				// hold, so the ambiguity the hedge existed for is gone.
				if releasedFrom == nil {
					_, err := fmt.Fprintf(out,
						"· %s was not held — nothing to release\n", dto.Name)
					return err
				}
				who := releasedFromLabel(releasedFrom)
				switch {
				case result.Forced:
					// The notice is BEST-EFFORT server-side — an unreachable
					// chat must never block an admin recovering a departed
					// colleague's names — and #1073 finally reports which
					// happened, so this no longer has to hedge ("the server
					// posts a notice…") about an act it could not observe.
					//
					// THREE outcomes, because `notified` has three states and
					// collapsing them is what the field exists to prevent: a
					// posted notice, one that was OWED AND FAILED — which the
					// reader must be told, since they are now the only person
					// who knows the team was not informed — and, on the
					// null that should not occur for a force-release, silence
					// about delivery rather than a guess.
					line := "✓ force-released %s from %s"
					switch {
					case result.Notified == nil:
						line += " — the server reported nothing about the team-chat notice\n"
					case *result.Notified:
						line += " — a notice was posted to the team chat\n"
					default:
						line += " — the team-chat notice FAILED to post; the release stands, so tell the team yourself\n"
					}
					if _, err := fmt.Fprintf(out, line, dto.Name, who); err != nil {
						return err
					}
				default:
					// "anyone may bind it now" is FALSE for a retired worker —
					// startSession refuses one (WORKER_RETIRED) whether or not
					// its name is held, so releasing the hold frees nothing a
					// caller can use. Found by sweeping every sentence this
					// command prints and asking what proves each, after the
					// third unverifiable claim in one review (PR #504).
					//
					// And FALSE AGAIN when somebody has already re-bound it
					// (@codex P2). The payload's worker is re-read after the
					// write and before the notice, so its hold is CURRENT
					// STATE: a non-null holder there is a LATER hold, never a
					// failed release. My own query comment says exactly that,
					// and this sentence promised availability anyway — a claim
					// the response in hand contradicts.
					//
					// Only the NON-NULL direction is actionable. A nil hold
					// still means "unheld OR masked from you", so it keeps the
					// existing wording rather than gaining a second hedge.
					// THREE facts, and the availability clause needs all three
					// (@codex P2 + @copilot, independently, second round).
					//
					// A previous revision here handled only the NON-NULL
					// direction, on the reasoning that a nil hold still means
					// "unheld OR masked from you" so a hedge would cost the
					// ordinary case. That reasoning is PRE-#487: since then
					// `hasLiveSession` is the visibility signal for this whole
					// group — masked to null on deny, coalesced to false
					// otherwise — so masked and unheld ARE distinguishable, and
					// I wrote a constraint from the world before the field that
					// removes it. The same shape as this repo's
					// review:a-gate-can-outlive-its-premise, applied to a claim
					// rather than a gate.
					//
					// So: retirement decides whether anyone CAN bind; the hold
					// decides whether anyone HAS; and visibility decides which
					// of those two we are entitled to say at all. Composed
					// rather than ordered, because they are independent —
					// ordering them made the retired branch assert "no longer
					// held" while the payload said otherwise, which is how the
					// last round's fix introduced its own false promise.
					reHeld := payload.Worker.HeldByUserId != nil
					holdVisible := workingStateVisible(payload.Worker.HasLiveSession)
					var next string
					switch {
					case dto.Retired:
						// Retirement is NOT working state, so this half is
						// always sayable. The hold clause is only appended when
						// there is something provable to append.
						next = "the worker is retired, so nobody can bind it"
						switch {
						case reHeld:
							next += " — and the name is held again already"
						case holdVisible:
							next += " — the name is simply no longer held"
						}
					case reHeld:
						next = "somebody has already claimed it since — your release went through, and the name is held again"
					case holdVisible:
						next = "anyone may bind it now"
					default:
						next = "your release went through; whether the name is held again is not visible to you"
					}
					if _, err := fmt.Fprintf(out, "✓ released %s — %s\n", dto.Name, next); err != nil {
						return err
					}
				}
				_, err := fmt.Fprintf(out,
					"  its working memory and handoff history go with the name, not with you\n")
				return err
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "skip the confirmation on an admin force-release (a self-release never prompts)")
	return cmd
}

func boolPtr(b bool) *bool { return &b }

// sameHolder is GONE with the re-read it served (#522). It compared the
// pre-read hold against a fresh one; the server now compares the asserted hold
// against the row it is writing, inside the guarded write, so there is nothing
// left for a client-side comparison to do. Left as a note rather than silently
// deleted, because the mechanism is what a reader of PR #504 will come looking
// for (review:removing-a-mechanism-leaves-prose-describing-it).

// holderPhrase renders an optional holder for a changed-hold refusal.
func holderPhrase(ctx context.Context, client graphql.Client, userID *string) string {
	if userID == nil {
		return "unheld"
	}
	return "held by " + describeHolder(ctx, client, *userID)
}

// releasePrompt is the whole confirmation shown before a release that may not
// be the caller's own. Extracted for the same reason as its transfer clause:
// cmdutil.Confirm's prompt branch is unreachable without a TTY, so nothing
// could otherwise read the string it builds — and BOTH halves of it have now
// been wrong in review.
//
// classified=false is the unknown-identity branch and keeps a conditional. The
// KNOWN force branch states it flatly: reusing "if it is not" there made the
// one case we are certain about sound uncertain, which is backwards for a
// warning that a public act is about to happen (PR #504 review).
// staleReleasePrompt is the confirmation for a retry after WORKER_HOLD_STALE:
// the retry's own context, then releasePrompt's description of the act.
//
// EXTRACTED so it can be driven (#524 review). The prompt itself only renders
// on a TTY, so a command-level test cannot reach it — `Confirm` refuses first —
// and a mutation flipping `meKnown` to `true` here passed the entire suite.
// That is a guard with no constructible failing input, which is this repo's
// review:a-mutation-check-can-itself-be-a-no-op; the composition is pure, so
// the fix is to test it as such rather than to leave the branch unreachable.
//
// `meKnown` rather than a computed "forced": with the identity unreadable the
// stale holder may BE the caller, and releasePrompt already hedges for exactly
// that. Passing true here would assert a public act that may not happen.
func staleReleasePrompt(name, holder string, retiredAt *string, meKnown bool) string {
	return fmt.Sprintf("The hold on %s is not what this command classified when it started, "+
		"and nothing has been changed yet.\n%s",
		name, releasePrompt(name, holder, retiredAt, meKnown))
}

func releasePrompt(name, holder string, retiredAt *string, classified bool) string {
	if !classified {
		return fmt.Sprintf("%s is held by %s, and this CLI could not read your own identity to tell whether "+
			"that is you. If it is not, releasing it POSTS TO THE TEAM CHAT naming you and them, %s Continue?",
			name, holder, releasePromptTransferClause(retiredAt))
	}
	return fmt.Sprintf("%s is held by %s, not you. Releasing it POSTS TO THE TEAM CHAT naming you and them, "+
		"%s Continue?", name, holder, releasePromptTransferClause(retiredAt))
}

// releasePromptTransferClause is the half of the force prompt that says where
// the worker's notes go. Extracted so it is testable: cmdutil.Confirm's prompt
// branch is unreachable without a TTY, so a command-level test can never read
// the string it builds.
//
// The clause is INSTANCE-specific and must hold for THIS worker. Nobody takes a
// retired name (startSession refuses WORKER_RETIRED), so promising a next
// holder there is the same false promise the receipt avoids — caught in review
// after I fixed the receipts and not the prompt.
func releasePromptTransferClause(retiredAt *string) string {
	if retiredAt != nil {
		return "and its working memory and handoff history stay with the name — the worker is retired, " +
			"so nobody can bind it."
	}
	return "and hands that worker's working memory and handoff history to whoever takes the name next."
}

func newCmdWorkerUpdate(f *cmdutil.Factory) *cobra.Command {
	var signature, trailer, instruction string
	cmd := &cobra.Command{
		Use:   "update <name-or-id> [--signature <text>] [--trailer <text>] [--instruction <kind>:<ref>]",
		Short: "Amend a worker's signature or trailer template",
		Long: `Set the worker's signature and commit-trailer templates. Omitted fields
keep their stored value; an explicit empty string stores an empty template.
They are filled in when the worker's session is next bound (the boot briefing
the worker receives shows the filled result), not when you run this. After the
save the receipt also shows the CURRENT signature lint (a missing worker link),
read once more with the write's own session: a check made now, not a snapshot
taken at write time. "signatureLint" in --json is {items, total, nextCursor} or null;
null (unavailable, or a template you may not see) is never "no warnings". A
failed lint read never fails or undoes the edit: exit 0, one advisory stderr line.

TEMPLATE VARIABLES, written {{name}} — anything else stays literal text:
  {{worker.name}}  {{worker.role}}  {{worker.url}}  {{agent.name}}
  {{worker.reportsTo.name}}  {{session.llmModel}}
At most 2000 characters each. The defaults are:
  signature  — [{{worker.name}}, {{worker.role}}]({{worker.url}}) · {{session.llmModel}}
  trailer    Worker: {{worker.name}} ({{worker.role}}) <{{worker.url}}>
There is no reset to the default: to restore it, pass the default text.

Who may edit them: an App manager, as themselves, from a directory with no
binding. From a worktree bound to a worker the edit goes through that
worker's session, never as the person behind it: without --instruction it is
refused (exit 8); with --instruction it is admitted when the worker's holder
manages the App. A binding that is incomplete, for another server, or for an
App other than the worker's refuses before any write (exit 2).

` + instructionHelp + `

<name-or-id>: a NAME resolves within --app, the App context or the binding; an
id or worker URN needs no App. Per-worker boot instructions are a different
thing: see ` + "`team worker compile --help`" + `.`,
		Example: `  hadron team worker update Iris --app acme.com:eng-team \
      --signature '— [{{worker.name}}, {{worker.role}}]({{worker.url}})' \
      --trailer 'Worker: {{worker.name}} <{{worker.url}}>'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			setSignature := cmd.Flags().Changed("signature")
			setTrailer := cmd.Flags().Changed("trailer")
			if !setSignature && !setTrailer {
				return exitcode.Newf(exitcode.Usage, "nothing to update — pass --signature <text> or --trailer <text>")
			}
			edit := signingEdit{signature: optionalFlag(setSignature, signature), trailer: optionalFlag(setTrailer, trailer)}
			if !cmd.Flags().Changed("instruction") {
				w, err := workerForArg(cmd, f, args[0])
				if err != nil {
					return err
				}
				client, err := f.GraphQLClient()
				if err != nil {
					return err
				}
				return updateWorkerSigning(cmd, f, client, w.Id, edit)
			}
			instr, err := parseInstruction(instruction)
			if err != nil {
				return err
			}
			// Snapshot before the first lookup: a rebind during it is refused.
			snap := snapshotForInstruction(cmd.Context())
			w, err := workerForArg(cmd, f, args[0])
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			return updateWorkerSigningInstructed(cmd, f, client, snap, w, edit, instr)
		},
	}
	cmd.Flags().StringVar(&signature, "signature", "", `replace the signature template ("" stores an empty one)`)
	cmd.Flags().StringVar(&trailer, "trailer", "", `replace the commit-trailer template ("" stores an empty one)`)
	cmd.Flags().StringVar(&instruction, "instruction", "", instructionFlagUsage)
	cmdutil.RetireFlags(cmd, "a worker's boot customisation is now a node: write boot:workers:<id>:source (role boot-prompt) in the App install memory (hadron node update), compile it with `hadron team worker compile <worker>`, then have the App's manager approve the compiled node with `hadron node approve <compiled-node-ref>`",
		cmdutil.RetiredFlag{Name: "prompt-override"}, cmdutil.RetiredFlag{Name: "clear-prompt-override", Bool: true})
	return cmd
}

// castChoiceFlags turns --reports-to / --no-team into the two optional wire
// arguments (cli#933). PRESENCE is what matters, so it reads cmd.Flags().Changed
// rather than the values: the unused argument is left nil (omitted on the wire,
// never null or false), a named reportsTo sends only reportsTo, and an explicit
// --no-team sends only noTeam:true. Shape errors the CLI can see are refused
// here as usage, before any call: both flags (even --no-team=false), a blank
// --reports-to, and --no-team=false on its own, which is not a choice. Nothing
// else is decided locally — authority, an unknown or foreign head, and the
// missing-choice refusal stay the server's, surfaced verbatim.
func castChoiceFlags(cmd *cobra.Command, reportsTo string, noTeam bool) (*string, *bool, error) {
	rtSet, ntSet := cmd.Flags().Changed("reports-to"), cmd.Flags().Changed("no-team")
	if rtSet && ntSet {
		return nil, nil, exitcode.Newf(exitcode.Usage, "--reports-to and --no-team cannot be combined: supply one or the other, never both")
	}
	if rtSet {
		ref := strings.TrimSpace(reportsTo)
		if ref == "" {
			return nil, nil, exitcode.Newf(exitcode.Usage, "--reports-to needs a worker reference (a name, URN or id) — or pass --no-team to record that the worker has no reporting head")
		}
		return &ref, nil, nil
	}
	if ntSet {
		if !noTeam {
			return nil, nil, exitcode.Newf(exitcode.Usage, "--no-team=false is not a choice: pass --no-team to record no team, or --reports-to <worker>; leaving both out records no choice")
		}
		t := true
		return nil, &t, nil
	}
	return nil, nil, nil
}

// reportsToCell is the REPORTS TO table cell: the relation, except that a
// recorded NO_TEAM choice reads "no team" rather than the "-" a never-chosen
// worker shows (cli#933). Everything else is reportsToLabel unchanged.
func reportsToCell(ref *workerRefDTO, retired, known bool, placement *string) string {
	if known && ref == nil && placement != nil && *placement == "NO_TEAM" {
		return "no team"
	}
	return reportsToLabel(ref, retired, known)
}

// castChoiceRemedy maps a cast refusal and, for the missing-choice refusal
// only, appends the flags that fix it: the server's message names the wire
// arguments (reportsTo / noTeam), and this CLI's spelling is --reports-to /
// --no-team. The server's text stays verbatim and first; the code is kept for
// the --json envelope.
func castChoiceRemedy(raw error) error {
	// cli#1594 acceptance 4: the server's code rides to --json as serverCode.
	mapped := api.MapErrorKeepingCode(raw)
	if api.HasErrorCode(raw, "WORKER_TEAM_CHOICE_REQUIRED") {
		return api.WithServerCode(exitcode.Newf(exitcode.Usage, "%s\n  → pass --reports-to <worker> or --no-team", mapped.Error()), raw)
	}
	return mapped
}

// previewPlacementText is placementText for a dry run: nothing was recorded,
// so it says what the cast WOULD record, and names the head by id (a preview
// carries the id only).
func previewPlacementText(placement string, reportsToID *string) string {
	switch placement {
	case "REPORTS_TO":
		if reportsToID != nil && *reportsToID != "" {
			return "would report to worker " + *reportsToID
		}
		return "would report to a named worker"
	case "NO_TEAM":
		return "would record no team"
	case "UNSET":
		return "would record no reporting choice (UNSET)"
	}
	return "would record: " + placement
}

// placementText says what a returned teamPlacement means. NULL is WITHHELD from
// this caller (access-masked), never UNSET or NO_TEAM, and a null reportsTo
// never implies either (cli#933).
func placementText(placement *string, reportsToID *string) string {
	if placement == nil {
		return "reporting choice withheld from this caller"
	}
	switch *placement {
	case "REPORTS_TO":
		if reportsToID != nil && *reportsToID != "" {
			return "reports to " + *reportsToID
		}
		return "reports to a worker (`hadron team worker get` shows which)"
	case "NO_TEAM":
		return "no team (recorded choice)"
	case "UNSET":
		return "no reporting choice recorded (UNSET)"
	}
	return "reporting choice: " + *placement
}

// RetireConfirmPrompt is the question `worker retire` asks before it acts.
func RetireConfirmPrompt(name, id string) string {
	return fmt.Sprintf("Retire worker %s (%s)? It stops working; it keeps its name. A never-used casting can be removed with `worker rm` instead.", name, id)
}
