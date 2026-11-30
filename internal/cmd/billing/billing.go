// Package billing is the metering surface (cli#215): provider rate rows and an
// org's credit balance, ledger and AI spend (reads), and the writes that add a
// rate row, grant credit or adjust it (billing_write.go). The rules for credit are
// cor:dmo:170.
//
// Every money field is a base-10 integer string of micro-cents (1e-8 USD) on
// the wire, and this package never parses one: a ledger amount is signed and
// unbounded, so a float64 loses digits past 2^53 and an int64 can overflow.
// The strings go into the DTOs and out to --json and the table byte for byte.
package billing

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// NewCmdBilling builds the `billing` command group.
func NewCmdBilling(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "billing <command>",
		Short: "Read AI-credit rates, balances, spend and owner limits; set rates and limits, grant and adjust credit, correct costs",
		Long: `See an organization's or a person's AI credit: what the models cost
("prices"), how much credit is left ("balance"), what AI use cost and was charged
("spend") and every grant, charge and adjustment ("ledger"), and the limits on
what an owner may hold ("limits"). Balance, spend, ledger, grant, adjust and
limits name exactly one owner: an organization as the argument, a person with
--user, or yourself with --owner-me.

Money is shown in micro-cents, never converted to dollars: 100000000
micro-cents = 1 USD, so 5000000 is 5 cents and 1000000 is 1 cent.

prices, balance, spend, ledger and limits are reads. "prices set", "grant",
"adjust", "correct-costs", "limits set" and "limits clear" change records and ask
before they send (--yes to skip). "prices set" and "correct-costs" (which
corrects usage priced from a wrong rate row) are for platform admins; the others
also for the billing role.

Details:
  Amounts are base-10 integers exactly as the server keeps them, signed on the
  ledger, never rounded.`,
		Example: `  hadron billing prices --provider anthropic
  hadron billing prices get <id>
  hadron billing balance hrn:org:acme.com
  hadron billing spend hrn:org:acme.com --from 2026-11-01 --to 2026-12-01 --group-by day
  hadron billing ledger hrn:org:acme.com --limit 20
  hadron billing balance --user @ann
  hadron billing limits hrn:org:acme.com
  hadron billing prices set --provider anthropic --model claude-opus-5-5 --input 1500000000 --output 7500000000 --yes
  hadron billing grant hrn:org:acme.com --amount 500000000 --source-type trial --source-id t-1 --yes
  hadron billing adjust hrn:org:acme.com --amount -300 --source-type refund --source-id r-1 --note "refund r-1" --yes
  hadron billing correct-costs --wrong <price-row-id> --corrected <price-row-id> --reason "mistyped input rate" --yes`,
	}
	cmd.AddCommand(newCmdPrices(f))
	cmd.AddCommand(newCmdBalance(f))
	cmd.AddCommand(newCmdLedger(f))
	cmd.AddCommand(newCmdSpend(f))
	cmd.AddCommand(newCmdGrant(f))
	cmd.AddCommand(newCmdAdjust(f))
	cmd.AddCommand(newCmdCorrectCosts(f))
	cmd.AddCommand(newCmdLimits(f))
	return cmd
}

type priceDTO struct {
	ID                      string  `json:"id"`
	Provider                string  `json:"provider"`
	Model                   string  `json:"model"`
	Tier                    int     `json:"tier"`
	InputMicroCentsPerMTok  string  `json:"inputMicroCentsPerMTok"`
	OutputMicroCentsPerMTok string  `json:"outputMicroCentsPerMTok"`
	MarkupBasisPoints       *int    `json:"markupBasisPoints"`
	EffectiveAt             string  `json:"effectiveAt"`
	CreatedAt               string  `json:"createdAt"`
	CreatedBy               *string `json:"createdBy"`
}

// balanceDTO names its owner with both keys always present: an organization's has
// ownerUserId null, a person's has organizationId null (cli#3072).
type balanceDTO struct {
	OrganizationID    *string       `json:"organizationId"`
	OwnerUserID       *string       `json:"ownerUserId"`
	BalanceMicroCents string        `json:"balanceMicroCents"`
	Expiring          []expiringDTO `json:"expiring"`
}

// expiringDTO is what is left of one unexpired grant that expires.
type expiringDTO struct {
	AmountMicroCents string `json:"amountMicroCents"`
	ExpiresAt        string `json:"expiresAt"`
}

type ledgerEntryDTO struct {
	ID               string  `json:"id"`
	OrganizationID   *string `json:"organizationId"`
	OwnerUserID      *string `json:"ownerUserId"`
	Kind             string  `json:"kind"`
	AmountMicroCents string  `json:"amountMicroCents"`
	ExpiresAt        *string `json:"expiresAt"`
	SourceType       *string `json:"sourceType"`
	SourceID         *string `json:"sourceId"`
	Note             *string `json:"note"`
	CreatedAt        string  `json:"createdAt"`
	CreatedBy        *string `json:"createdBy"`
}

// pageFlags is --limit/--offset: unset lists everything, an explicit flag is
// one deliberate page (cli#967).
type pageFlags struct{ limit, offset int }

func (p *pageFlags) register(cmd *cobra.Command) {
	cmd.Flags().IntVar(&p.limit, "limit", 0, "max results (one page of that size); unset lists everything")
	cmd.Flags().IntVar(&p.offset, "offset", 0, "results to skip")
}

// pointers validates the flags and returns them as request variables, nil
// when unset.
func (p *pageFlags) pointers(cmd *cobra.Command) (lim, off *int, err error) {
	if p.limit < 0 || p.offset < 0 {
		return nil, nil, exitcode.Newf(exitcode.Usage, "--limit and --offset must be non-negative")
	}
	if cmd.Flags().Changed("limit") {
		lim = &p.limit
	}
	if cmd.Flags().Changed("offset") {
		off = &p.offset
	}
	return lim, off, nil
}

// collect runs one page when --limit/--offset was given, else drains the list.
func collect[T any](lim, off *int, fetch func(limit, offset *int) ([]T, int, error)) ([]T, error) {
	if lim != nil || off != nil {
		rows, _, err := fetch(lim, off)
		return rows, err
	}
	return api.CollectAll(func(l, o int) ([]T, int, error) { return fetch(&l, &o) })
}

func newCmdPrices(f *cmdutil.Factory) *cobra.Command {
	var provider, model string
	var tier int
	var page pageFlags
	cmd := &cobra.Command{
		Use:   "prices [--provider <p>] [--model <m>] [--tier <n>]",
		Short: "List provider rate rows",
		Long: `List what each AI model costs: one row per provider, model and tier, newest
effective date first. Any signed-in caller can read them. Narrow with
--provider, --model or --tier (the tier is the number in each row's tier
column; it separates rate rows for the same model). Only tier 1 rows are
applied to charges today; a row at another tier is stored but unused.

Rates are micro-cents per million tokens, for input and for output
separately: a rate of 300000000 micro-cents per million tokens is 3 USD per
million tokens (100000000 micro-cents = 1 USD). markupBasisPoints is a
markup added on top of the rate, in hundredths of a percent (100 = 1%); when it
is null this row sets no markup of its own and the server's default markup
applies (the default's value is not shown here).

The first column is each row's id; "hadron billing prices get <id>" reads
that one row.`,
		Example: `  hadron billing prices
  hadron billing prices --provider anthropic --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			lim, off, err := page.pointers(cmd)
			if err != nil {
				return err
			}
			// The server reads "" as no filter, so an empty value would widen
			// the list instead of narrowing it
			// (review:an-empty-flag-is-not-an-absent-flag).
			var providerPtr, modelPtr *string
			for _, fl := range []struct {
				name string
				val  *string
				dst  **string
			}{{"provider", &provider, &providerPtr}, {"model", &model, &modelPtr}} {
				if !cmd.Flags().Changed(fl.name) {
					continue
				}
				if *fl.val == "" {
					return exitcode.Newf(exitcode.Usage, "--%s is empty; omit it to list every %s", fl.name, fl.name)
				}
				*fl.dst = fl.val
			}
			var tierPtr *int
			if cmd.Flags().Changed("tier") {
				tierPtr = &tier
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			items, err := collect(lim, off, func(l, o *int) ([]*gen.AiModelPriceFields, int, error) {
				resp, err := gen.AiModelPrices(cmd.Context(), client, providerPtr, modelPtr, tierPtr, l, o)
				if err != nil || resp.AiModelPrices == nil {
					return nil, 0, err
				}
				out := make([]*gen.AiModelPriceFields, 0, len(resp.AiModelPrices.Items))
				for _, p := range resp.AiModelPrices.Items {
					if p != nil {
						out = append(out, &p.AiModelPriceFields)
					}
				}
				return out, resp.AiModelPrices.Total, nil
			})
			if err != nil {
				return api.MapError(err)
			}
			prices := make([]priceDTO, 0, len(items))
			for _, p := range items {
				prices = append(prices, priceFrom(p))
			}
			return output.Write(f.IOStreams, f.JSON, prices, func(w io.Writer) error {
				t := output.NewTable(w, "ID", "PROVIDER", "MODEL", "TIER", "INPUT MICROCENTS/MTOK", "OUTPUT MICROCENTS/MTOK", "MARKUP BP", "EFFECTIVE")
				for _, p := range prices {
					t.Row(output.SafeCell(p.ID), output.SafeCell(p.Provider), output.SafeCell(p.Model), fmt.Sprint(p.Tier), output.SafeCell(p.InputMicroCentsPerMTok), output.SafeCell(p.OutputMicroCentsPerMTok), output.SafeCell(p.markup()), output.SafeCell(p.EffectiveAt))
				}
				return t.Flush()
			})
		},
	}
	cmd.Flags().StringVar(&provider, "provider", "", "only this provider's rows")
	cmd.Flags().StringVar(&model, "model", "", "only this model's rows")
	cmd.Flags().IntVar(&tier, "tier", 0, "only this pricing tier's rows")
	page.register(cmd)
	cmd.AddCommand(newCmdPricesGet(f))
	cmd.AddCommand(newCmdPricesSet(f))
	return cmd
}

// priceFrom copies a rate row into its stable DTO; money stays the server's
// string.
func priceFrom(p *gen.AiModelPriceFields) priceDTO {
	return priceDTO{
		ID:                      p.Id,
		Provider:                p.Provider,
		Model:                   p.Model,
		Tier:                    p.Tier,
		InputMicroCentsPerMTok:  p.InputMicroCentsPerMTok,
		OutputMicroCentsPerMTok: p.OutputMicroCentsPerMTok,
		MarkupBasisPoints:       p.MarkupBasisPoints,
		EffectiveAt:             p.EffectiveAt,
		CreatedAt:               p.CreatedAt,
		CreatedBy:               p.CreatedBy,
	}
}

// markup renders the row's own markup, or "default" when it sets none.
func (p priceDTO) markup() string {
	if p.MarkupBasisPoints == nil {
		return "default"
	}
	return fmt.Sprint(*p.MarkupBasisPoints)
}

func newCmdPricesGet(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "Show one provider rate row",
		Long: `Show one rate row by its id, the ID column of "hadron billing prices" (the
"id" field with --json).
Any signed-in caller can read rates.

It shows the columns of the "hadron billing prices" table, plus who created
the row and when. Rates are micro-cents per million tokens
(100000000 micro-cents = 1 USD); a markup of "default" means the row sets none of its
own and the server's default applies.

If the server returns no row, the command exits 4 with "not found or not
visible": the server answers the same way for an id that does not exist and
one you cannot see, so the CLI cannot tell them apart. Check the id against
"hadron billing prices".`,
		Example: `  # <id> is the ID column of "hadron billing prices"
  hadron billing prices get <id>
  hadron billing prices get <id> --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] == "" {
				return exitcode.Newf(exitcode.Usage, "the rate row id is empty")
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			resp, err := gen.AiModelPrice(cmd.Context(), client, args[0])
			if err != nil {
				return api.MapError(err)
			}
			if resp.AiModelPrice == nil {
				return exitcode.Newf(exitcode.NotFound, "rate row not found or not visible (the id given is not shown)")
			}
			dto := priceFrom(&resp.AiModelPrice.AiModelPriceFields)
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				t := output.NewTable(w, "FIELD", "VALUE")
				t.Row("id", output.SafeCell(dto.ID))
				t.Row("provider", output.SafeCell(dto.Provider))
				t.Row("model", output.SafeCell(dto.Model))
				t.Row("tier", fmt.Sprint(dto.Tier))
				t.Row("input microcents/mtok", output.SafeCell(dto.InputMicroCentsPerMTok))
				t.Row("output microcents/mtok", output.SafeCell(dto.OutputMicroCentsPerMTok))
				t.Row("markup bp", output.SafeCell(dto.markup()))
				t.Row("effective", output.SafeCell(dto.EffectiveAt))
				t.Row("created", output.SafeCell(dto.CreatedAt))
				t.Row("created by", output.SafeCell(output.Dash(dto.CreatedBy)))
				return t.Flush()
			})
		},
	}
}

func newCmdBalance(f *cmdutil.Factory) *cobra.Command {
	var who ownerFlags
	cmd := &cobra.Command{
		Use:   "balance (<org> | --user <person> | --owner-me)",
		Short: "Show an organization's or a person's credit balance",
		Long: `Show how much AI credit an organization or a person has left, in micro-cents
(1 USD = 100,000,000 micro-cents), and what is left of each grant that expires.
Name exactly one owner. Reading an organization requires org ADMIN; the server
decides who may read a person's.

<org> is an organization ID or its URN, hrn:org:<root> (for example
hrn:org:acme.com). --user names a person by id, @handle, hrn:user: URN or
email, matched exactly; --owner-me is your own. The first line is the balance,
for example "250000000 micro-cents (organization <id>)" or "(user <id>)", which is 2.50 USD. Then
comes one line per expiring grant with something left, soonest first. These are
part of the balance, not added to it. Credit that has expired is never in the
balance. To see what made up the number, run "hadron billing ledger".

Reading the balance can make the server write the ledger entries that settle
grants which have already expired.`,
		Example: `  hadron billing balance hrn:org:acme.com
  hadron billing balance hrn:org:acme.com --json
  hadron billing balance --user @ann
  hadron billing balance --owner-me`,
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := who.check(cmd, args); err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			o, err := who.resolve(cmd, f, args)
			if err != nil {
				return err
			}
			resp, err := gen.CreditBalance(cmd.Context(), client, o.orgRef, o.userRef)
			if err != nil {
				return api.MapError(err)
			}
			if resp.CreditBalance == nil {
				return exitcode.Newf(exitcode.Error, "the server returned no balance for the owner (the owner given is not shown)")
			}
			dto := balanceDTO{
				OrganizationID:    resp.CreditBalance.OrganizationId,
				OwnerUserID:       resp.CreditBalance.OwnerUserId,
				BalanceMicroCents: resp.CreditBalance.BalanceMicroCents,
				Expiring:          []expiringDTO{},
			}
			for _, e := range resp.CreditBalance.Expiring {
				if e == nil {
					return exitcode.Newf(exitcode.Error, "the server returned a null expiring part, which the schema forbids; no result is shown")
				}
				dto.Expiring = append(dto.Expiring, expiringDTO{AmountMicroCents: e.AmountMicroCents, ExpiresAt: e.ExpiresAt})
			}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				if _, err := fmt.Fprintf(w, "%s micro-cents (%s)\n", output.SafeCell(dto.BalanceMicroCents), output.SafeCell(ownerText(dto.OrganizationID, dto.OwnerUserID))); err != nil {
					return err
				}
				for _, e := range dto.Expiring {
					if _, err := fmt.Fprintf(w, "  %s micro-cents expires %s\n", output.SafeCell(e.AmountMicroCents), output.SafeCell(e.ExpiresAt)); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	who.register(cmd)
	return cmd
}

func newCmdLedger(f *cmdutil.Factory) *cobra.Command {
	var page pageFlags
	var who ownerFlags
	cmd := &cobra.Command{
		Use:   "ledger (<org> | --user <person> | --owner-me)",
		Short: "List an organization's or a person's credit ledger",
		Long: `List every credit grant, charge and adjustment for an organization or a
person, newest first, so you can see what produced the balance. Name exactly one
owner (<org>, --user or --owner-me). Grants are positive, charges
negative and adjustments either, in micro-cents (1 USD = 100,000,000
micro-cents; a charge of -1500000 is 1.5 cents). Reading an organization requires
org ADMIN; the server decides who may read a person's. Without
--limit the whole ledger is listed; --limit and --offset ask for one page.

<org> is an organization ID or its URN, hrn:org:<root> (for example
hrn:org:acme.com). --user names a person by id, @handle, hrn:user: URN or
email, matched exactly; --owner-me is your own.`,
		Example: `  hadron billing ledger hrn:org:acme.com --limit 20
  hadron billing ledger hrn:org:acme.com --limit 20 --offset 20
  hadron billing ledger --user @ann --json`,
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := who.check(cmd, args); err != nil {
				return err
			}
			lim, off, err := page.pointers(cmd)
			if err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			own, err := who.resolve(cmd, f, args)
			if err != nil {
				return err
			}
			items, err := collect(lim, off, func(l, o *int) ([]*gen.CreditLedgerEntryFields, int, error) {
				resp, err := gen.CreditLedgerEntries(cmd.Context(), client, own.orgRef, own.userRef, l, o)
				if err != nil || resp.CreditLedgerEntries == nil {
					return nil, 0, err
				}
				out := make([]*gen.CreditLedgerEntryFields, 0, len(resp.CreditLedgerEntries.Items))
				for _, e := range resp.CreditLedgerEntries.Items {
					if e != nil {
						out = append(out, &e.CreditLedgerEntryFields)
					}
				}
				return out, resp.CreditLedgerEntries.Total, nil
			})
			if err != nil {
				return api.MapError(err)
			}
			entries := make([]ledgerEntryDTO, 0, len(items))
			for _, e := range items {
				entries = append(entries, ledgerEntryFrom(e))
			}
			return output.Write(f.IOStreams, f.JSON, entries, func(w io.Writer) error {
				t := output.NewTable(w, "ID", "KIND", "AMOUNT MICROCENTS", "CREATED", "EXPIRES", "NOTE")
				for _, e := range entries {
					t.Row(output.SafeCell(e.ID), output.SafeCell(e.Kind), output.SafeCell(e.AmountMicroCents), output.SafeCell(e.CreatedAt), output.SafeCell(output.Dash(e.ExpiresAt)), output.SafeCell(output.Dash(e.Note)))
				}
				return t.Flush()
			})
		},
	}
	page.register(cmd)
	who.register(cmd)
	return cmd
}
