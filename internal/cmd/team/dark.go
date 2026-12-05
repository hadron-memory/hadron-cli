package team

// `team dark` — whether the App's team is dark (cli#3093 over hadron-server#5038,
// Refs #4531). The rule is hrn:node:hadronmemory.com:specs:cor:agt:050:34
// (Proposed): the server detects, decides and records; the CLI renders the
// teamHealth answer and derives nothing but the display-only episode duration.

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// teamDarkVersion is the --json contract version of `team dark`. It moves only
// when a key is removed, renamed or changes meaning; an added key keeps it.
const teamDarkVersion = 1

// teamDarkDTO is the --json shape of `team dark`. episodeStart passes through
// as the server sent it (null while the team is not dark). workerNamesError is
// null when the names were read, else the server's code for the refused or
// failed roster read (the names are then null and the ids stand alone).
type teamDarkDTO struct {
	Version          int                 `json:"version"`
	AppID            string              `json:"appId"`
	Dark             bool                `json:"dark"`
	EpisodeStart     *string             `json:"episodeStart"`
	WindowSeconds    int                 `json:"windowSeconds"`
	Workers          []teamDarkWorkerDTO `json:"workers"`
	WorkerNamesError *string             `json:"workerNamesError"`
}

type teamDarkWorkerDTO struct {
	WorkerID             string  `json:"workerId"`
	Name                 *string `json:"name"`
	Role                 *string `json:"role"`
	OldestWakeAgeSeconds *int    `json:"oldestWakeAgeSeconds"`
}

func newCmdTeamDark(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "dark",
		Short: "Whether the App's team is dark",
		Long: `Show whether the App's team is dark: the server's teamHealth answer, rendered
as returned. The App comes from --app, the App context or the worktree binding.
A team is dark (rule cor:agt:050:34, Proposed) when, for longer than the
window, a worker due a wake has left it unacknowledged, or work is waiting while
no worker has been driven. The server detects it, opens and closes the
episode and records the team.dark alarm (see "team events"); this command only
reads that state.

It prints dark (yes or no); for an open episode its start, as the server sent
it, and how long it has lasted; the window in seconds; and one line per worker,
in the server's order: name, role, and the age in seconds of its oldest wake
that is due and unacknowledged ("-" when it has none, or for no role). The
duration uses this computer's clock, for display only. The answer carries
counts and ages, never message text.

Worker names come from the roster, as "team roster" shows them. They are for
display only: if that read is refused or fails (an App key may read this state
but not the roster), the lines show worker ids, stderr says so, and --json
gives each name null and the server's code in workerNamesError.

Who may read this state is decided by the server: whoever may read the App's
tasks and events. Anyone else gets the same answer as for an App that does not
exist (exit 4), shown unchanged; nothing else is sent. A busy read
(TEAM_READ_BUSY, safe to retry) exits 1, as the other team reads do today.

--json prints {version, appId, dark, episodeStart, windowSeconds, workers:
[{workerId, name, role, oldestWakeAgeSeconds}], workerNamesError}; version is 1
and moves only on a breaking change. This is not "team health", which manages
this host's terminal-health sweep.`,
		Example: "  hadron team dark\n  hadron team dark --app acme.com:eng --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			scope, client, err := controlsClient(cmd, f)
			if err != nil {
				return err
			}
			resp, err := gen.TeamDark(ctx, client, scope.Ref)
			if err != nil {
				return api.MapError(err)
			}
			if resp == nil || resp.TeamHealth == nil {
				return exitcode.Newf(exitcode.Error, "server returned no team health")
			}
			h := resp.TeamHealth
			dto := teamDarkDTO{
				Version:       teamDarkVersion,
				AppID:         h.AppId,
				Dark:          h.Dark,
				EpisodeStart:  h.EpisodeStart,
				WindowSeconds: h.WindowSeconds,
				Workers:       []teamDarkWorkerDTO{},
			}
			for _, w := range h.Workers {
				if w == nil {
					return exitcode.Newf(exitcode.Error, "server returned a team health with a missing worker line")
				}
				dto.Workers = append(dto.Workers, teamDarkWorkerDTO{WorkerID: w.WorkerId, Role: w.Role, OldestWakeAgeSeconds: w.OldestWakeAgeSeconds})
			}
			if len(dto.Workers) > 0 {
				names, nerr := gen.TeamDarkWorkerNames(ctx, client, scope.Ref)
				if nerr != nil || names == nil || names.TeamRoster == nil {
					code := "UNKNOWN"
					if c := api.ServerCodeOf(nerr); c != "" {
						code = c
					}
					dto.WorkerNamesError = &code
					_, _ = fmt.Fprintf(f.IOStreams.ErrOut, "note: worker names unavailable (%s); showing worker ids\n", code)
				} else {
					byID := map[string]*string{}
					for _, r := range names.TeamRoster.Workers {
						if r != nil && r.Worker != nil {
							byID[r.Worker.Id] = r.Worker.Name
						}
					}
					for i := range dto.Workers {
						dto.Workers[i].Name = byID[dto.Workers[i].WorkerID]
					}
				}
			}
			label := lazyAppLabel(ctx, f, scope)
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				return renderTeamDark(w, label(), dto, time.Now())
			})
		},
	}
}

func renderTeamDark(w io.Writer, appLabel string, d teamDarkDTO, now time.Time) error {
	state := "dark: no"
	if d.Dark {
		state = "dark: yes"
		if d.EpisodeStart != nil {
			state += ", since " + output.SafeCell(*d.EpisodeStart)
			if at, err := time.Parse(time.RFC3339Nano, *d.EpisodeStart); err == nil {
				state += " (lasted " + episodeDuration(now.Sub(at)) + ")"
			}
		}
	}
	if _, err := fmt.Fprintf(w, "app: %s\n%s\nwindow: %ds\n", appLabel, state, d.WindowSeconds); err != nil {
		return err
	}
	if len(d.Workers) == 0 {
		_, err := fmt.Fprintln(w, "workers: none")
		return err
	}
	t := output.NewTable(w, "WORKER", "ROLE", "OLDEST WAKE")
	for _, wk := range d.Workers {
		name := wk.WorkerID
		if wk.Name != nil && *wk.Name != "" {
			name = *wk.Name
		}
		role, age := "-", "-"
		if wk.Role != nil && *wk.Role != "" {
			role = *wk.Role
		}
		if wk.OldestWakeAgeSeconds != nil {
			age = fmt.Sprintf("%ds", *wk.OldestWakeAgeSeconds)
		}
		t.Row(output.SafeCell(name), output.SafeCell(role), age)
	}
	return t.Flush()
}

// episodeDuration renders how long an open episode has lasted, for display
// only: whole hours and minutes, truncated; under a minute (or a start ahead
// of the local clock) reads "under a minute".
func episodeDuration(d time.Duration) string {
	if d < time.Minute {
		return "under a minute"
	}
	h, m := int64(d/time.Hour), int64(d%time.Hour/time.Minute)
	if h == 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh%dm", h, m)
}
