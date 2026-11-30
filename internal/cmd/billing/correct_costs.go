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

// correctCostsDTO is the stable --json shape of `billing correct-costs`
// (cli#3073 ruling 3): one object for the whole run. Corrected is the total over
// every call; Remaining is the last answer's, 0 on success.
type correctCostsDTO struct {
	WrongPriceRowID     string `json:"wrongPriceRowId"`
	CorrectedPriceRowID string `json:"correctedPriceRowId"`
	Corrected           int    `json:"corrected"`
	Remaining           int    `json:"remaining"`
	Calls               int    `json:"calls"`
}

// nothingCorrectedNote is said on a first answer of zero (cli#3073 ruling 5):
// the server's {0, 0} does not tell the two cases apart.
const nothingCorrectedNote = "note: no unit was corrected: either no unit is priced from the wrong row now (none used it, or all are already corrected), " +
	"or the units that used it were recorded before price rows were recorded on units, which cannot be corrected"

func newCmdCorrectCosts(f *cmdutil.Factory) *cobra.Command {
	var wrong, corrected, reason string
	var batch int
	var yes bool
	cmd := &cobra.Command{
		Use:   "correct-costs --wrong <price-row-id> --corrected <price-row-id> --reason <text> [--batch <n>]",
		Short: "Correct the usage priced from a wrong rate row (platform admin)",
		Long: `Correct the cost of AI usage that was priced from a wrong rate row, for example
a mistyped rate. Platform admin only: the billing role is refused. It really
changes money records: use it deliberately.

--wrong is the rate row the usage was priced from, --corrected the row whose
prices it should have had. Both are row ids: the ID column of "hadron billing
prices". If the right row does not exist yet, add it with "hadron billing prices
set". The server requires two different rows for the same provider, model and
tier.

Each unit gets a correction record beside its original cost, which is never
changed. A unit that was charged also gets a ledger adjustment of any
difference on the account that paid, unless that account was deleted. Usage
recorded before price rows were recorded on units cannot be corrected.
"hadron billing spend", "hadron usage events" and "hadron run" show the
corrections.

--reason says why. It is kept for good, so it must not hold personal data: use
codes and ids. The server limits its length and says so if it refuses.

Usage keeps being priced from the wrong row for as long as that row is the one in
effect, and a row added with "prices set" applies only from its effective time.
Run this command once the wrong row is no longer in effect, or run it again
afterwards.

The server corrects a bounded batch per call, and the command calls it again
until nothing remains, reporting each call on stderr. --batch sets the most units
per call; leave it off for the server's default. The server decides the allowed
range. The command sets no limit on the number of calls; Ctrl-C ends it.

A call that outlasts the 30 second request timeout counts as a lost answer (exit
7), although the server may still apply it. Run the command again, with a smaller
--batch if that keeps happening.

The command never retries a failed call. It stops, prints on stderr what was
confirmed corrected so far, and exits with the failure's code. A call whose
answer was lost may still have been applied. Run the same command again to
finish: a unit already moved to the corrected row is no longer selected. It also
stops, with exit 1, if a call corrects nothing while units remain.

It asks once before the first call (or pass --yes; without a terminal --yes is
required).`,
		Example: `  hadron billing prices --provider anthropic
  hadron billing correct-costs --wrong <price-row-id> --corrected <price-row-id> --reason "mistyped input rate"
  hadron billing correct-costs --wrong <price-row-id> --corrected <price-row-id> --reason "ticket c-7" --batch 200 --yes --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			for _, r := range []struct{ name, val string }{{"wrong", wrong}, {"corrected", corrected}, {"reason", reason}} {
				if err := requireFlag(cmd, r.name, r.val); err != nil {
					return err
				}
			}
			in := gen.CorrectUsageCostsInput{WrongPriceRowId: wrong, CorrectedPriceRowId: corrected, Reason: reason}
			if cmd.Flags().Changed("batch") {
				in.Limit = &batch
			}
			if err := cmdutil.Confirm(f.IOStreams, yes, fmt.Sprintf("Correct every usage unit priced from rate row %s to the prices of row %s, adjusting what was charged (reason %s; kept for good)?",
				promptValue(wrong), promptValue(corrected), promptValue(reason))); err != nil {
				return err
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			dto := correctCostsDTO{WrongPriceRowID: wrong, CorrectedPriceRowID: corrected}
			// stopped reports the totals reached, for a run that ends early.
			stopped := func() {
				last := ""
				if dto.Calls > 0 {
					last = fmt.Sprintf(", %d remaining at the last answer", dto.Remaining)
				}
				_, _ = fmt.Fprintf(f.IOStreams.ErrOut, "stopped: %d units confirmed corrected in %d answered call(s)%s\n", dto.Corrected, dto.Calls, last)
			}
			for {
				resp, err := gen.CorrectUsageCosts(cmd.Context(), client, &in)
				if err != nil {
					stopped()
					return api.MapError(err)
				}
				r := resp.CorrectUsageCosts
				if r == nil {
					stopped()
					return exitcode.Newf(exitcode.Error, "the server returned no correction result; whether that call was applied is unknown")
				}
				dto.Calls++
				dto.Corrected += r.Corrected
				dto.Remaining = r.Remaining
				_, _ = fmt.Fprintf(f.IOStreams.ErrOut, "call %d: %d corrected, %d remaining\n", dto.Calls, r.Corrected, r.Remaining)
				if r.Remaining == 0 {
					break
				}
				// No progress: another identical call would loop.
				if r.Corrected <= 0 {
					stopped()
					return exitcode.Newf(exitcode.Error, "the last call corrected nothing while %d units remain; no further call was sent", r.Remaining)
				}
			}
			if dto.Calls == 1 && dto.Corrected == 0 {
				_, _ = fmt.Fprintln(f.IOStreams.ErrOut, nothingCorrectedNote)
			}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "Corrected %d usage units from price row %s to %s in %d call(s); %d remaining\n",
					dto.Corrected, output.SafeCell(dto.WrongPriceRowID), output.SafeCell(dto.CorrectedPriceRowID), dto.Calls, dto.Remaining)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&wrong, "wrong", "", "id of the rate row the usage was priced from (required)")
	cmd.Flags().StringVar(&corrected, "corrected", "", "id of the rate row with the right prices (required)")
	cmd.Flags().StringVar(&reason, "reason", "", "why (required); kept for good, must not hold personal data")
	cmd.Flags().IntVar(&batch, "batch", 0, "most units one call corrects; leave it off for the server default")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	return cmd
}
