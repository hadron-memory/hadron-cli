// Package ticker exposes the server's named ticker schedules. It does not
// compute due wakes or enforce server authorization/cadence policy.
package ticker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
	urn "github.com/hadron-memory/urn-lib-go"
	"github.com/spf13/cobra"
)

type identityDTO struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	URN  *string `json:"urn"`
}
type channelDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type subscriptionDTO struct {
	ID          string       `json:"id"`
	Worker      *identityDTO `json:"worker"`
	CreatedBy   *identityDTO `json:"createdBy"`
	ViaGrant    bool         `json:"viaGrant"`
	CreatedAt   string       `json:"createdAt"`
	EndedAt     *string      `json:"endedAt"`
	EndedReason *string      `json:"endedReason"`
}

// exclusionDTO is the live opt-out a worker's own self-end records (cli#3613,
// cor:agt:080:20): the worker no longer receives the ticker's ticks, from
// either source, until it subscribes again.
type exclusionDTO struct {
	ID          string       `json:"id"`
	TickerID    string       `json:"tickerId"`
	Worker      *identityDTO `json:"worker"`
	CreatedAt   string       `json:"createdAt"`
	EndedAt     *string      `json:"endedAt"`
	EndedReason *string      `json:"endedReason"`
}
type tickerDTO struct {
	ID               string           `json:"id"`
	URN              *string          `json:"urn"`
	Name             string           `json:"name"`
	Slug             string           `json:"slug"`
	AppID            string           `json:"appId"`
	CadenceSeconds   int              `json:"cadenceSeconds"`
	AnchorAt         string           `json:"anchorAt"`
	QuietHours       *json.RawMessage `json:"quietHours"`
	ReadableChannels []channelDTO     `json:"readableChannels"`
	Relevance        string           `json:"relevance"`
	Reasons          []string         `json:"reasons"`
	AlarmReasons     []string         `json:"alarmReasons"`
	Enabled          bool             `json:"enabled"`
	Owner            *identityDTO     `json:"owner"`
	NextTickAt       *string          `json:"nextTickAt"`
	LastTickAt       *string          `json:"lastTickAt"`
	CreatedAt        string           `json:"createdAt"`
	UpdatedAt        *string          `json:"updatedAt"`
	// TickCode is the server's stored tick code. RegisterTaskLoc is the
	// register entry's loc as returned, unresolved; null means no entry or
	// one the caller can't read (cor:agt:080:01), never "unmapped".
	TickCode        string  `json:"tickCode"`
	RegisterTaskLoc *string `json:"registerTaskLoc"`
}
type readDTO struct {
	tickerDTO
	Subscribers []subscriptionDTO `json:"subscribers"`
}

func tickerFrom(x gen.TickerFields) tickerDTO {
	d := tickerDTO{ID: x.Id, URN: x.Urn, Name: x.Name, Slug: x.Slug, CadenceSeconds: x.CadenceSeconds, AnchorAt: x.AnchorAt, QuietHours: x.QuietHours, ReadableChannels: []channelDTO{}, Relevance: strings.ToLower(string(x.Relevance)), Reasons: []string{}, AlarmReasons: AlarmReasonsRead(x.AlarmReasons), Enabled: x.Enabled, NextTickAt: x.NextTickAt, LastTickAt: x.LastTickAt, CreatedAt: x.CreatedAt, UpdatedAt: x.UpdatedAt, TickCode: x.TickCode, RegisterTaskLoc: x.RegisterTaskLoc}
	if x.App != nil {
		d.AppID = x.App.Id
	}
	if x.Owner != nil {
		d.Owner = &identityDTO{x.Owner.Id, x.Owner.Name, x.Owner.Urn}
	}
	for _, c := range x.Channels {
		if c != nil {
			d.ReadableChannels = append(d.ReadableChannels, channelDTO{c.Id, c.Name})
		}
	}
	for _, r := range x.Reasons {
		d.Reasons = append(d.Reasons, strings.ReplaceAll(strings.ToLower(string(r)), "_", "-"))
	}
	return d
}
func subFrom(x gen.TickerSubscriptionFields) subscriptionDTO {
	d := subscriptionDTO{ID: x.Id, ViaGrant: x.ViaGrant, CreatedAt: x.CreatedAt, EndedAt: x.EndedAt}
	if x.Worker != nil {
		d.Worker = &identityDTO{x.Worker.Id, x.Worker.Name, x.Worker.Urn}
	}
	if x.CreatedBy != nil {
		d.CreatedBy = &identityDTO{x.CreatedBy.Id, x.CreatedBy.Name, x.CreatedBy.Urn}
	}
	if x.EndedReason != nil {
		v := string(*x.EndedReason)
		d.EndedReason = &v
	}
	return d
}
func writeTicker(w io.Writer, d tickerDTO) error {
	ref := d.ID
	if d.URN != nil {
		ref = *d.URN
	}
	owner := "unknown"
	if d.Owner != nil {
		owner = d.Owner.Name
		if owner == "" {
			owner = d.Owner.ID
		}
	}
	state := "disabled"
	if d.Enabled {
		state = "enabled"
	}
	channels := "none visible to you"
	if len(d.ReadableChannels) > 0 {
		channels = fmt.Sprint(len(d.ReadableChannels))
	}
	_, err := fmt.Fprintf(w, "%s · %s · every %s · %s · relevance %s · reasons %s · alarm reasons %s\n  owner %s · anchor %s\n  readable channels (reader's view): %s\n", d.Name, ref, cadenceCell(d.CadenceSeconds), state, d.Relevance, strings.Join(d.Reasons, "+"), AlarmReasonsCell(d.AlarmReasons, "+"), owner, d.AnchorAt, channels)
	if err != nil {
		return err
	}
	loc := "no register entry you can read"
	if d.RegisterTaskLoc != nil {
		loc = "register task loc " + output.SafeCell(*d.RegisterTaskLoc)
	}
	if _, err = fmt.Fprintf(w, "  code %s · %s\n", output.SafeCell(d.TickCode), loc); err != nil {
		return err
	}
	for _, channel := range d.ReadableChannels {
		if _, e := fmt.Fprintf(w, "    %s · %s\n", channel.ID, channel.Name); e != nil {
			return e
		}
	}
	quiet := "none"
	if d.QuietHours != nil {
		var q struct {
			Timezone string            `json:"timezone"`
			Windows  []json.RawMessage `json:"windows"`
		}
		if err := json.Unmarshal(*d.QuietHours, &q); err == nil && q.Timezone != "" {
			quiet = fmt.Sprintf("%s (%d windows)", q.Timezone, len(q.Windows))
		} else {
			quiet = "configured (details in --json)"
		}
	}
	_, err = fmt.Fprintf(w, "  quiet hours %s · next tick %s · last tick %s\n  created %s · updated %s\n", quiet, dateCell(d.NextTickAt), dateCell(d.LastTickAt), d.CreatedAt, dateCell(d.UpdatedAt))
	return err
}
func dateCell(s *string) string {
	if s == nil {
		return "none"
	}
	return *s
}
func writeOne(ctx context.Context, client graphql.Client, f *cmdutil.Factory, x gen.TickerFields, scope string) error {
	d := tickerFrom(x)
	return output.Write(f.IOStreams, f.JSON, d, func(w io.Writer) error {
		if scope != "" {
			if err := writeScope(ctx, client, f, w, scope); err != nil {
				return err
			}
		}
		return writeTicker(w, d)
	})
}

// writeCreated is writeOne for create: the receipt (or the JSON object) as
// before, plus the call's warnings, which never change stdout's receipt or the
// exit code (cor:agt:110:02).
func writeCreated(ctx context.Context, client graphql.Client, f *cmdutil.Factory, x gen.TickerFields, scope string, warnings []warningDTO) error {
	d := tickerFrom(x)
	if err := output.Write(f.IOStreams, f.JSON, createdDTO{tickerDTO: d, Warnings: warnings}, func(w io.Writer) error {
		if scope != "" {
			if err := writeScope(ctx, client, f, w, scope); err != nil {
				return err
			}
		}
		return writeTicker(w, d)
	}); err != nil {
		return err
	}
	if f.JSON {
		return nil
	}
	return writeWarnings(f.IOStreams.ErrOut, warnings)
}

// NewCmdTicker builds ticker CRUD and subscription commands only.
func NewCmdTicker(f *cmdutil.Factory) *cobra.Command {
	c := &cobra.Command{Use: "ticker <command>", Short: "Manage named ticker schedules and worker subscriptions", Long: `A ticker wakes the workers subscribed to it at a fixed interval (its cadence)
so they check their team chat. Each ticker belongs to one App. Create a ticker,
subscribe workers to it, and the host that runs the workers delivers the wakes;
this command only manages the tickers and their subscriptions.

A tick wakes a subscribed worker when one of the ticker's reasons holds
(read-team-channel: it has relevant unread messages; every-tick: always;
live-check: it has not checked its chat within the cadence). Create defaults
the reasons to read-team-channel, relevance to all, the anchor (the moment
counting starts) to now, and enabled to true. The server decides who may
create, edit or delete a ticker and who may read it.

  hadron ticker create --name check-in --cadence-seconds 1800
  hadron ticker list
  hadron ticker subscribe <ticker-id> --worker <worker-urn>`}
	c.AddCommand(newWrite(f, false), newWrite(f, true), newRead(f, false), newRead(f, true), newDelete(f), newSubscribe(f, false), newSubscribe(f, true), newApplyTemplates(f))
	return c
}

func qualifiedRef(value, kind string) (string, error) {
	v := strings.TrimSpace(value)
	if cmdutil.IsAppID(v) {
		return v, nil
	}
	// Ticker and worker are v2-only types: the shared v1 compatibility
	// parser deliberately rejects them. Keep this fix local to these commands.
	parsed, err := urn.ParseUrnV2(v)
	if err == nil && parsed.Type == kind && parsed.Fragment == "" {
		return urn.ComposeUrnV2(kind, parsed.Root, parsed.Segments...)
	}
	listing := "hadron ticker list"
	if kind == "worker" {
		listing = "hadron team worker list"
	}
	return "", exitcode.Newf(exitcode.Usage, "pass a %s id or fully-qualified hrn:%s: URN (names are not addresses); %s shows the refs", kind, kind, listing)
}

func subscribers(ctx context.Context, client graphql.Client, ref string) ([]subscriptionDTO, error) {
	result := []subscriptionDTO{}
	var after *string
	seen := map[string]bool{}
	for {
		r, err := gen.TickerSubscribers(ctx, client, ref, 200, after)
		if err != nil {
			return nil, api.MapError(err)
		}
		if r.Ticker == nil {
			return nil, exitcode.Newf(exitcode.NotFound, "ticker not found")
		}
		p := r.Ticker.Subscribers
		if p == nil {
			return nil, exitcode.Newf(exitcode.Error, "server returned no subscriber page")
		}
		for _, s := range p.Items {
			if s != nil {
				result = append(result, subFrom(s.TickerSubscriptionFields))
			}
		}
		if !p.HasNextPage {
			return result, nil
		}
		if p.EndCursor == nil || *p.EndCursor == "" || seen[*p.EndCursor] {
			return nil, exitcode.Newf(exitcode.Error, "server returned a non-advancing subscriber cursor")
		}
		seen[*p.EndCursor] = true
		after = p.EndCursor
	}
}
func newRead(f *cmdutil.Factory, list bool) *cobra.Command {
	use, short := "get <id-or-URN>", "Read one ticker and its live subscribers"
	if list {
		use = "list"
		short = "List the tickers returned by the server"
	}
	readLong := `Read one ticker and its live subscribers: its name, URN, cadence, whether it is
enabled, relevance, reasons, owner, quiet hours, next and last tick, and the
workers subscribed. Get the ticker id from "hadron ticker list". The channels
shown are the ones you can read, not necessarily every channel it is set to
watch.`
	if list {
		readLong = `List the tickers of the current App that you can read, one block each: name,
URN, cadence, enabled or not, relevance, reasons, owner, next and last tick, and
its subscribers. Use the URN or id with "hadron ticker get", "update",
"delete", "subscribe" and "unsubscribe". The App is the global --app, else your
App context, else the worktree's binding; the first line says which. The list is
read to the end, and fails rather than print a partial one. The channels shown
are the ones you can read, not necessarily every channel the ticker watches.`
	}
	c := &cobra.Command{Use: use, Short: short, Long: readLong, Example: readExample(list), Args: cobra.ExactArgs(1)}
	if list {
		c.Args = cobra.NoArgs
		c.Aliases = []string{"ls"}
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		var ref, app string
		var err error
		if list {
			app, err = cmdutil.ResolveAppRef(f, "")
		} else {
			ref, err = qualifiedRef(args[0], "ticker")
		}
		if err != nil {
			return err
		}
		client, err := f.GraphQLClient()
		if err != nil {
			return err
		}
		rows := []gen.TickerFields{}
		if list {
			var e error
			rows, e = listAllTickers(cmd.Context(), client, app)
			if e != nil {
				return e
			}
		} else {
			r, e := gen.GetTicker(cmd.Context(), client, ref)
			if e != nil {
				return api.MapError(e)
			}
			if r.Ticker == nil {
				return exitcode.Newf(exitcode.NotFound, "ticker not found")
			}
			rows = append(rows, r.Ticker.TickerFields)
		}
		result := []readDTO{}
		for _, x := range rows {
			s, e := subscribers(cmd.Context(), client, x.Id)
			if e != nil {
				return e
			}
			result = append(result, readDTO{tickerFrom(x), s})
		}
		var dto any = result
		if !list {
			dto = result[0]
		}
		return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
			if list {
				if err := writeScope(cmd.Context(), client, f, w, app); err != nil {
					return err
				}
			}
			if list && len(result) == 0 {
				_, err := fmt.Fprintln(w, "No tickers in this App.")
				return err
			}
			for _, d := range result {
				if e := writeTicker(w, d.tickerDTO); e != nil {
					return e
				}
				if _, e := fmt.Fprintf(w, "  live subscribers: %d\n", len(d.Subscribers)); e != nil {
					return e
				}
				for _, s := range d.Subscribers {
					label := s.ID
					if s.Worker != nil {
						label = s.Worker.ID
						if s.Worker.Name != "" {
							label = s.Worker.Name
						}
					}
					if _, e := fmt.Fprintf(w, "    %s · %s\n", s.ID, label); e != nil {
						return e
					}
				}
			}
			return nil
		})
	}
	return c
}

type writeFlags struct {
	name                               string
	cadence                            int
	anchor, quiet, relevance, reasons  string
	alarmReasons                       string
	channels                           []string
	enabled, clearQuiet, clearChannels bool
	clearAlarm                         bool
}

func newWrite(f *cmdutil.Factory, update bool) *cobra.Command {
	v := &writeFlags{}
	use, short := "create", "Create a named ticker"
	if update {
		use = "update <id-or-URN>"
		short = "Update a ticker atomically"
	}
	long := `Create a named ticker in the current App (the global --app, else your App
context). Name and cadence are required. Left out, reasons are
read-team-channel, relevance is all, the anchor is the moment of creation and
the ticker is enabled. You become its owner; the owner and the slug (permanent,
made from the name) cannot be supplied. It prints the new ticker; subscribe
workers to it with "hadron ticker subscribe".`
	if update {
		long = `Update a ticker in one step: either every change you pass is applied or none
is. Fields you leave out keep their current values, including enabled or
disabled. Pass at least one field flag. Get the id from "hadron ticker list".
Adding every-tick can be refused until the workers subscribed to it agree (it
wakes them on every tick); the refusal rejects the whole edit. The server
decides who may edit. The owner and the slug cannot be changed.`
	}
	long += `

--cadence-seconds is the time between ticks: at least the App's cadence floor
(the fastest any ticker in the App may tick; 120 seconds unless the App changed
it; "hadron team ticker settings get" shows it) and at most 86400 (one day);
the server refuses a value outside that.
--anchor-at is the moment tick counting starts (RFC3339).

--reasons names when a tick wakes a worker, at least one (any one is enough):
  read-team-channel  the worker has relevant unread messages in the ticker's
                     channels (--relevance mentions: only mentions of it)
  every-tick         always
  live-check         the worker has not checked its team chat within the
                     cadence, whatever is unread
--relevance is all or mentions and only affects read-team-channel.
--alarm-reasons names alarm kinds that also wake a subscribed worker, each
alarm:<event-type> (for example alarm:stall.no-progress): the worker is woken
once per alarm raised of that kind, at a tick. It is separate from --reasons and
left out means none. The shape is only a hint here (a value that does not match
prints a warning and is still sent): the server decides which event types exist
and refuses the rest. This contract is still proposed.
--channel-ids limits which channels count; left out, the channels each
subscribed worker watches (its WATCH or BOTH register) count. Naming a channel
gives no one access to read it.
--quiet-hours is a JSON object of weekly windows with no wakes, for example
{"timezone":"UTC","windows":[{"days":[1],"from":"09:00","to":"10:00"}]}.

If you do not know whether a write succeeded, read the ticker with "hadron
ticker get" before trying again; this command never retries.`
	c := &cobra.Command{Use: use, Short: short, Args: cobra.NoArgs, Long: long}
	if update {
		c.Args = cobra.ExactArgs(1)
		c.Long += "\n\nUpdate keeps the alarm reasons when --alarm-reasons is left out; --clear-alarm-reasons removes them all, and an empty --alarm-reasons value is refused."
		c.Example = `  # ask for a check every 15 minutes, keeping everything else
  hadron ticker update hrn:ticker:acme.com:ops:check-in --cadence-seconds 900`
	} else {
		c.Example = `  # wake subscribed workers every 30 minutes when they have unread messages
  hadron ticker create --name check-in --cadence-seconds 1800

  # wake them every hour whether or not anything is unread
  hadron ticker create --name hourly --cadence-seconds 3600 --reasons every-tick

  # also wake them when a worker has made no progress on a task
  hadron ticker create --name stalls --cadence-seconds 600 --alarm-reasons alarm:stall.no-progress`
	}
	flags := c.Flags()
	nameUsage, cadenceUsage := "Ticker name (required)", "Cadence in whole seconds (required; server validates limits)"
	anchorUsage, relevanceUsage := "Tick anchor as RFC3339", "all or mentions"
	keep := ""
	if update {
		nameUsage = "Replacement ticker name"
		cadenceUsage = "Replacement cadence in whole seconds (server validates limits)"
		keep = "; omitted keeps the current value"
	}
	flags.StringVar(&v.name, "name", "", nameUsage+keep)
	flags.IntVar(&v.cadence, "cadence-seconds", 0, cadenceUsage+keep)
	flags.StringVar(&v.anchor, "anchor-at", "", anchorUsage+keep)
	flags.StringVar(&v.quiet, "quiet-hours", "", "Quiet-hours JSON object"+keep)
	channelUsage := "Channel IDs, comma-separated/repeated; watched means WATCH/BOTH register"
	if update {
		channelUsage += keep
	} else {
		channelUsage += "; omit for watched channels"
	}
	flags.StringSliceVar(&v.channels, "channel-ids", nil, channelUsage)
	flags.StringVar(&v.relevance, "relevance", "", relevanceUsage+keep)
	flags.StringVar(&v.reasons, "reasons", "", "Nonempty comma-separated reasons: read-team-channel,every-tick,live-check"+keep)
	flags.StringVar(&v.alarmReasons, "alarm-reasons", "", "Comma-separated alarm kinds that wake subscribed workers, each alarm:<event-type> (for example alarm:stall.no-progress); the server validates them"+keep)
	// The bound bool's default is not a server default. Changed controls omission.
	flags.BoolVar(&v.enabled, "enabled", false, "Enable ticker; --enabled=false disables"+keep)
	if update {
		flags.BoolVar(&v.clearQuiet, "clear-quiet-hours", false, "Remove quiet hours")
		flags.BoolVar(&v.clearChannels, "clear-channels", false, "Remove channel selection; count watched channels")
		flags.BoolVar(&v.clearAlarm, "clear-alarm-reasons", false, "Remove all alarm reasons (sends an empty list)")
		c.MarkFlagsMutuallyExclusive("alarm-reasons", "clear-alarm-reasons")
		c.MarkFlagsMutuallyExclusive("quiet-hours", "clear-quiet-hours")
		c.MarkFlagsMutuallyExclusive("channel-ids", "clear-channels")
	} else {
		_ = c.MarkFlagRequired("name")
		_ = c.MarkFlagRequired("cadence-seconds")
	}
	if update {
		addInstruction(c)
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		var inst instructed
		if update {
			var ierr error
			if inst, ierr = readInstruction(cmd, f); ierr != nil {
				return ierr
			}
			changed := false
			for _, name := range []string{"name", "cadence-seconds", "anchor-at", "quiet-hours", "channel-ids", "relevance", "reasons", "enabled", "clear-quiet-hours", "clear-channels", "alarm-reasons", "clear-alarm-reasons"} {
				changed = changed || cmd.Flags().Changed(name)
			}
			if !changed {
				return exitcode.Newf(exitcode.Usage, "nothing to update — pass at least one field flag")
			}
		}
		p, err := v.patch(cmd, f.IOStreams.ErrOut)
		if err != nil {
			return err
		}
		var ref, app string
		if update {
			ref, err = qualifiedRef(args[0], "ticker")
		} else {
			app, err = cmdutil.ResolveAppRef(f, "")
		}
		if err != nil {
			return err
		}
		client, err := f.GraphQLClient()
		if err != nil {
			return err
		}
		if update {
			mctx, e := inst.context(cmd.Context())
			if e != nil {
				return e
			}
			tf, e := inst.updateTicker(mctx, client, ref, p)
			if e != nil {
				return api.MapError(e)
			}
			if tf == nil {
				return exitcode.Newf(exitcode.Error, "server returned no ticker")
			}
			return writeOne(cmd.Context(), client, f, *tf, "")
		}
		in := &gen.TickerInput{Name: v.name, CadenceSeconds: v.cadence, AnchorAt: p.AnchorAt, QuietHours: p.QuietHours, ChannelRefs: p.ChannelRefs, Relevance: p.Relevance, Reasons: p.Reasons, AlarmReasons: p.AlarmReasons, Enabled: p.Enabled}
		mctx, sink := api.WithWarningSinkForFields(cmd.Context(), "createTicker")
		r, e := gen.CreateTicker(mctx, client, app, in)
		if e != nil {
			return api.MapError(e)
		}
		if r.CreateTicker == nil {
			return exitcode.Newf(exitcode.Error, "server returned no ticker")
		}
		return writeCreated(cmd.Context(), client, f, r.CreateTicker.TickerFields, app, warningsFor(sink, "createTicker"))
	}
	return c
}
func (v *writeFlags) patch(c *cobra.Command, warn io.Writer) (*gen.TickerPatch, error) {
	p := &gen.TickerPatch{}
	changed := c.Flags().Changed
	if changed("name") {
		if strings.TrimSpace(v.name) == "" {
			return nil, exitcode.Newf(exitcode.Usage, "--name must not be empty")
		}
		p.Name = &v.name
	}
	if changed("cadence-seconds") {
		p.CadenceSeconds = &v.cadence
	}
	if changed("anchor-at") {
		if _, err := time.Parse(time.RFC3339, v.anchor); err != nil {
			return nil, exitcode.Newf(exitcode.Usage, "--anchor-at takes an RFC3339 timestamp")
		}
		p.AnchorAt = &v.anchor
	}
	if changed("quiet-hours") {
		var err error
		p.QuietHours, err = ParseQuietHours(v.quiet)
		if err != nil {
			return nil, err
		}
	}
	if changed("channel-ids") {
		if len(v.channels) == 0 {
			return nil, exitcode.Newf(exitcode.Usage, "--channel-ids must not be empty; use --clear-channels on update")
		}
		for _, id := range v.channels {
			if strings.TrimSpace(id) == "" {
				return nil, exitcode.Newf(exitcode.Usage, "--channel-ids contains an empty ID")
			}
		}
		p.ChannelRefs = v.channels
	}
	if changed("enabled") {
		p.Enabled = &v.enabled
	}
	if changed("clear-quiet-hours") {
		p.ClearQuietHours = &v.clearQuiet
	}
	if changed("clear-channels") {
		p.ClearChannels = &v.clearChannels
	}
	if changed("relevance") {
		r, err := ParseRelevance(v.relevance)
		if err != nil {
			return nil, err
		}
		p.Relevance = &r
	}
	if changed("reasons") {
		var err error
		p.Reasons, err = ParseReasons(v.reasons)
		if err != nil {
			return nil, err
		}
	}
	var err error
	if p.AlarmReasons, err = AlarmReasonsFlag(changed("alarm-reasons"), v.alarmReasons, changed("clear-alarm-reasons"), v.clearAlarm, warn); err != nil {
		return nil, err
	}
	return p, nil
}
func newDelete(f *cmdutil.Factory) *cobra.Command {
	var yes bool
	c := &cobra.Command{Use: "delete <id-or-URN>", Short: "Permanently delete a ticker and end its subscriptions", Long: `Delete a ticker. There is no restore. Recreating its name gives a new slug
and URN; existing subscriptions do not transfer to the replacement.`, Args: cobra.ExactArgs(1)}
	c.Flags().BoolVar(&yes, "yes", false, "Confirm permanent deletion without prompting")
	addInstruction(c)
	c.RunE = func(cmd *cobra.Command, args []string) error {
		inst, err := readInstruction(cmd, f)
		if err != nil {
			return err
		}
		ref, err := qualifiedRef(args[0], "ticker")
		if err != nil {
			return err
		}
		if err = cmdutil.ConfirmDeletion(f.IOStreams, yes, "ticker "+ref+" (ending its live subscriptions)"); err != nil {
			return err
		}
		client, err := f.GraphQLClient()
		if err != nil {
			return err
		}
		mctx, err := inst.context(cmd.Context())
		if err != nil {
			return err
		}
		deleted, err := inst.deleteTicker(mctx, client, ref)
		if err != nil {
			return api.MapError(err)
		}
		if !deleted {
			return exitcode.Newf(exitcode.Error, "server did not delete ticker; verify the current state before retrying")
		}
		d := struct {
			Ref     string `json:"ref"`
			Deleted bool   `json:"deleted"`
		}{ref, deleted}
		return output.Write(f.IOStreams, f.JSON, d, func(w io.Writer) error {
			_, e := fmt.Fprintf(w, "ticker %s · deleted %t\n", d.Ref, d.Deleted)
			return e
		})
	}
	return c
}
func newSubscribe(f *cmdutil.Factory, unsubscribe bool) *cobra.Command {
	worker := ""
	verb := "subscribe"
	if unsubscribe {
		verb = "unsubscribe"
	}
	c := &cobra.Command{Use: verb + " <ticker-id-or-URN> --worker <id-or-URN>", Short: strings.ToUpper(verb[:1]) + verb[1:] + " a worker to a ticker", Args: cobra.ExactArgs(1), Long: `Subscribe a worker to a ticker: from now on, a tick of that ticker wakes the
worker whenever one of the ticker's reasons holds (see "hadron ticker create").
Get the ticker id from "hadron ticker list". The worker is named by id or by its
URN (hrn:worker:<root>:<app>:<name>). Who may do this: the worker's holder (the
person whose terminal runs it), or someone who manages the App; the server
refuses anyone else. A worker may also subscribe itself to any ticker of its own
App, at any cadence. Needs server 2026-12-03 or later: an older one
lacks the answer's opt-out field, and the command refuses with an error that
says the server is too old and names that minimum (exit 2). A worker that ended its own subscription to a
role Agent's list ticker opted out of it; subscribing again clears that opt-out
(see "hadron ticker unsubscribe"). A worker that is short-lived (started per task
and ended when it finishes, rather than kept running) is woken by its tasks,
not by tickers, so subscribing one is refused with TICKER_ON_SHORT_LIVED
(exit 5).

If the server tells the worker about the change and that notice fails, the
subscription still stands; this command never retries.`,
		Example: `  hadron ticker subscribe hrn:ticker:acme.com:ops:check-in --worker hrn:worker:acme.com:ops:iris`}
	if unsubscribe {
		c.Short = "Unsubscribe a worker from a ticker"
		c.Long = `Unsubscribe a worker from a ticker: its ticks stop waking the worker, unless its
role Agent's list still names the ticker (see below). Get the ticker id from
"hadron ticker list" and name the worker by id or URN
(hrn:worker:<root>:<app>:<name>). The worker's holder or someone who manages the
App may do this; a worker may always unsubscribe itself, at any cadence.

A worker ending its own subscription stops being woken by the ticker, including
one it gets only through its role Agent's list: that opts it out, from both
sources, until it subscribes again. The command prints "opted out ... since
<time>" (--json: an "exclusion" object, else null; the "subscription" is null
when the worker had no row of its own). When a holder, a manager or a grant ends
the subscription instead, only that individual subscription ends and no opt-out
is made, so the role Agent's list can still wake the worker. It works on any
worker, including a short-lived one. Needs server 2026-12-03 or later: an
older one gets the same refusal naming that minimum (exit 2). If the server
tells the worker about the change and
that notice fails, the change still stands; this command never retries.`
		c.Example = `  hadron ticker unsubscribe hrn:ticker:acme.com:ops:check-in --worker hrn:worker:acme.com:ops:iris`
	}
	c.Flags().StringVar(&worker, "worker", "", "Worker ID or fully-qualified worker URN (required)")
	_ = c.MarkFlagRequired("worker")
	addInstruction(c)
	c.RunE = func(cmd *cobra.Command, args []string) error {
		inst, err := readInstruction(cmd, f)
		if err != nil {
			return err
		}
		ref, err := qualifiedRef(args[0], "ticker")
		if err != nil {
			return err
		}
		wref, err := qualifiedRef(worker, "worker")
		if err != nil {
			return err
		}
		client, err := f.GraphQLClient()
		if err != nil {
			return err
		}
		mctx, err := inst.context(cmd.Context())
		if err != nil {
			return err
		}
		// cli#3723: a server older than the command needs gets a refusal that
		// names the minimum, not the direction-neutral skew line.
		sctx, shape := api.WithGraphQLErrorShape(mctx)
		got, e := inst.subscribe(sctx, client, ref, wref, unsubscribe)
		if e != nil {
			return api.MapTickerSubscribeError(e, shape, verb)
		}
		// A role-list-only self-end answers a null subscription with the opt-out it
		// recorded (cli#3613): that is a success. Null on both recorded nothing.
		if got.fields == nil && got.exclusion == nil {
			return exitcode.Newf(exitcode.Error, "server returned no subscription")
		}
		announcement := got.announcement
		var a *string
		if announcement != nil {
			s := string(*announcement)
			a = &s
		}
		d := struct {
			Subscription *subscriptionDTO `json:"subscription"`
			Exclusion    *exclusionDTO    `json:"exclusion"`
			Announcement *string          `json:"announcement"`
		}{nil, nil, a}
		if got.fields != nil {
			sub := subFrom(*got.fields)
			d.Subscription = &sub
		}
		if x := got.exclusion; x != nil {
			// An exclusion without its ticker or worker is an incomplete answer
			// (the schema makes both non-null): refuse it, never dereference nil.
			if x.Ticker == nil || x.Worker == nil {
				return exitcode.Newf(exitcode.Error, "server returned an incomplete opt-out")
			}
			d.Exclusion = &exclusionDTO{ID: x.Id, TickerID: x.Ticker.Id, Worker: &identityDTO{x.Worker.Id, x.Worker.Name, x.Worker.Urn}, CreatedAt: x.CreatedAt, EndedAt: x.EndedAt, EndedReason: x.EndedReason}
		}
		if a != nil && *a == "FAILED" {
			if _, e := fmt.Fprintln(f.IOStreams.ErrOut, "Subscription change stands, but the grant announcement failed. Tell the worker's holder; do not rerun to retry the announcement."); e != nil {
				return e
			}
		}
		return output.Write(f.IOStreams, f.JSON, d, func(w io.Writer) error {
			var e error
			if d.Subscription != nil {
				label := wref
				if d.Subscription.Worker != nil {
					label = d.Subscription.Worker.ID
					if d.Subscription.Worker.Name != "" {
						label = d.Subscription.Worker.Name + " (" + d.Subscription.Worker.ID + ")"
					}
				}
				preposition := "to"
				if unsubscribe {
					preposition = "from"
				}
				_, e = fmt.Fprintf(w, "%s worker %s %s ticker %s · subscription %s\n", verb, label, preposition, ref, d.Subscription.ID)
			}
			if e == nil && d.Exclusion != nil {
				label := wref
				if d.Exclusion.Worker != nil {
					label = d.Exclusion.Worker.ID
					if d.Exclusion.Worker.Name != "" {
						label = d.Exclusion.Worker.Name + " (" + d.Exclusion.Worker.ID + ")"
					}
				}
				_, e = fmt.Fprintf(w, "worker %s opted out of ticker %s since %s\n", output.SafeCell(label), ref, d.Exclusion.CreatedAt)
			}
			if e == nil && a != nil && *a == "POSTED" {
				_, e = fmt.Fprintln(w, "Grant use announced to the team chat.")
			}
			return e
		})
	}
	return c
}

// Scope decoration is best-effort, human-only and never a new gate.
func writeScope(ctx context.Context, client graphql.Client, f *cmdutil.Factory, w io.Writer, ref string) error {
	label := ref
	if r, err := gen.TeamAppIdentity(ctx, client, ref); err == nil && r.App != nil && r.App.Urn != "" {
		label = r.App.Urn
		if r.App.Name != "" {
			label += " — " + r.App.Name
		}
	}
	source := "the App context"
	if f.AppFlag != "" {
		source = "--app"
	}
	_, err := fmt.Fprintf(w, "app: %s (from %s)\n", label, source)
	return err
}

func cadenceCell(seconds int) string {
	if seconds%3600 == 0 {
		return fmt.Sprintf("%dh", seconds/3600)
	}
	if seconds%60 == 0 {
		return fmt.Sprintf("%dm", seconds/60)
	}
	return (time.Duration(seconds) * time.Second).String()
}

const tickerPageSize = 200

// tickerScanRestarts bounds how often a list that fell short of the total
// starts over from offset 0 (cli#2030, the twin of the session scan).
const tickerScanRestarts = 3

// listAllTickers pages tickersPage to exhaustion (cli#1339): the contract of
// `ticker list` is the whole set. The page's total is the proof of the end; a
// page that is empty before the total is reached, or that repeats an id, means
// the list is not advancing and fails the command instead of returning a
// partial census.
func listAllTickers(ctx context.Context, client graphql.Client, app string) ([]gen.TickerFields, error) {
	rows := []gen.TickerFields{}
	seen := map[string]bool{}
	limit := tickerPageSize
	restarts, readAtRestart := 0, -1
	for offset := 0; ; {
		off := offset
		r, err := gen.ListTickersPage(ctx, client, app, &limit, &off)
		if err != nil {
			return nil, api.MapError(err)
		}
		page := r.TickersPage
		fresh := 0
		for _, x := range page.Items {
			if x == nil || seen[x.Id] {
				continue
			}
			seen[x.Id] = true
			fresh++
			rows = append(rows, x.TickerFields)
		}
		offset += len(page.Items)
		// The end is proven by UNIQUE rows reaching the server's total, never by
		// the offset: a server that ignores the offset repeats rows, which would
		// otherwise count toward the total and end the read on a partial list.
		if !page.HasMore && len(rows) >= page.Total {
			return rows, nil
		}
		if fresh == 0 && len(rows) >= page.Total && len(page.Items) > 0 && offset < page.Total {
			// A restarted pass re-walking pages already read; see scanSessions.
			continue
		}
		if fresh == 0 {
			// Nothing new while the total is still unmet is a partial list, whatever
			// hasMore says. A concurrent insert shifts offset pages (cor:api:120:05):
			// start over, bounded, rather than print a partial census; out of
			// restarts, fail (cor:api:120:04).
			//
			// A restarted pass that reads nothing new means a stuck server, not
			// churn (see scanSessionsFiltered): retrying cannot help it.
			if len(rows) == readAtRestart {
				return nil, exitcode.Newf(exitcode.Unavailable, "the server's ticker list is not advancing: %d of %d read, offset %d", len(rows), page.Total, offset)
			}
			if restarts < tickerScanRestarts {
				restarts++
				readAtRestart = len(rows)
				offset = 0
				continue
			}
			return nil, exitcode.Newf(exitcode.Unavailable, "the ticker list changed while it was being read (%d of %d tickers read after %d restarts); retry the command", len(rows), page.Total, restarts)
		}
	}
}

// readExample is the one worked example `ticker get` and `ticker list` carry.
func readExample(list bool) string {
	if list {
		return "  hadron ticker list\n  hadron ticker list --json"
	}
	return "  hadron ticker get hrn:ticker:acme.com:ops:check-in"
}
