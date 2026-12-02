package node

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

// cli#3496 — the CLI reach for Query.checkNodeSchema (hadron-server#5736,
// cor:api:280:01): whether ONE node conforms to its memory's declared schema.
// The answer is a status, never an error: a client gates on `status`, and
// NOT_APPLICABLE (the check did not run) is never worded as conformance.

type checkSchemaDTO struct {
	NodeID              string  `json:"nodeId"`
	NodeLoc             string  `json:"nodeLoc"`
	NodeURN             *string `json:"nodeUrn"`
	Status              string  `json:"status"`
	Violation           *string `json:"violation"`
	NotApplicableReason *string `json:"notApplicableReason"`
}

func newCmdCheckSchema(f *cmdutil.Factory) *cobra.Command {
	var memory string
	var failOnViolation bool
	cmd := &cobra.Command{
		Use:   "check-schema <node> [-m <memory>] [--fail-on-violation]",
		Short: "Check whether one node conforms to its memory's declared schema",
		Long: `Ask the server whether one node conforms to the schema its memory declares,
without scanning the whole memory (memory validate lists findings only up to
a cap, so a node's own violation can be cut off there). Name the node by its
URN or id, or by its loc with -m/--memory.

The answer is one of three statuses:
  CONFORMS        the node conforms
  VIOLATES        the node does not: the server's sentence says why
  NOT_APPLICABLE  the check did not run, and the node is NOT shown to conform:
                  NO_MEMORY_SCHEMA (the memory declares no schema) or
                  NO_OBJECT_TYPE (the node has no object type)

Exit codes: 0 for any status; with --fail-on-violation, 5 on VIOLATES only
(NOT_APPLICABLE stays 0: nothing was found wrong, and nothing was checked); with
the flag, a status this CLI does not know exits 1 rather than passing;
4 when the node is missing or you cannot read it (the server does not say
which); 2 when the server does not know this check (the CLI and server are out
of sync). There is no fallback to a whole-memory scan.

--json prints {nodeId, nodeLoc, nodeUrn, status, violation,
notApplicableReason}. Gate on status. A status this CLI does not recognise is
printed as the server sent it and never as conforming.`,
		Example: `  hadron node check-schema hrn:node:acme.com:kb:specs:x
  hadron node check-schema specs:x -m hrn:mem:acme.com:kb --fail-on-violation
  hadron node check-schema hrn:node:acme.com:kb:specs:x --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			id, err := cmdutil.ResolveNodeRef(cmd, client, memory, args[0])
			if err != nil {
				return err
			}
			resp, err := gen.NodeCheckSchema(cmd.Context(), client, id)
			if err != nil {
				return api.MapError(err)
			}
			c := resp.CheckNodeSchema
			if c == nil {
				// The field is non-null, so no verdict and no error is a broken
				// answer, not a pass and not a missing node.
				return exitcode.Newf(exitcode.Error, "the server answered with no schema-check verdict for this node; nothing was checked")
			}
			dto := checkSchemaDTO{NodeID: c.NodeId, NodeLoc: c.NodeLoc, NodeURN: c.NodeUrn, Status: string(c.Status), Violation: c.Violation}
			if c.NotApplicableReason != nil {
				r := string(*c.NotApplicableReason)
				dto.NotApplicableReason = &r
			}
			if err := output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error { return renderCheckSchema(w, dto) }); err != nil {
				return err
			}
			if failOnViolation {
				switch c.Status {
				case gen.NodeSchemaCheckStatusViolates:
					return exitcode.Silent(exitcode.Conflict)
				case gen.NodeSchemaCheckStatusConforms, gen.NodeSchemaCheckStatusNotApplicable:
				default:
					// Fail closed: a gate must not pass on a status it cannot read.
					return exitcode.Newf(exitcode.Error, "--fail-on-violation cannot judge the status %q (not one this CLI knows); update the CLI", output.SafeLine(string(c.Status), 64))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "memory (hrn:mem:<root>:<slug>) to resolve a bare <loc> against")
	cmd.Flags().BoolVar(&failOnViolation, "fail-on-violation", false, "exit 5 when the node VIOLATES its schema (NOT_APPLICABLE and CONFORMS exit 0) — for CI gating")
	return cmd
}

// renderCheckSchema prints the verdict. Server text is neutralised for the
// terminal. Only CONFORMS says the node conforms; NOT_APPLICABLE says the check
// did not run, and an unrecognised status is shown as sent, never as a pass.
func renderCheckSchema(w io.Writer, d checkSchemaDTO) error {
	name := output.SafeLine(d.NodeLoc, 512)
	switch gen.NodeSchemaCheckStatus(d.Status) {
	case gen.NodeSchemaCheckStatusConforms:
		_, err := fmt.Fprintf(w, "CONFORMS: %s conforms to its memory's declared schema.\n", name)
		return err
	case gen.NodeSchemaCheckStatusViolates:
		if _, err := fmt.Fprintf(w, "VIOLATES: %s does not conform to its memory's declared schema.\n", name); err != nil {
			return err
		}
		if d.Violation != nil {
			_, err := fmt.Fprintf(w, "  %s\n", output.SafeLine(*d.Violation, 2048))
			return err
		}
		return nil
	case gen.NodeSchemaCheckStatusNotApplicable:
		why := "the server gave no reason"
		if d.NotApplicableReason != nil {
			switch gen.NodeSchemaNotApplicableReason(*d.NotApplicableReason) {
			case gen.NodeSchemaNotApplicableReasonNoMemorySchema:
				why = "its memory declares no schema (NO_MEMORY_SCHEMA)"
			case gen.NodeSchemaNotApplicableReasonNoObjectType:
				why = "the node has no object type (NO_OBJECT_TYPE)"
			default:
				why = output.SafeLine(*d.NotApplicableReason, 128)
			}
		}
		_, err := fmt.Fprintf(w, "NOT_APPLICABLE: the check did not run for %s, because %s. This is not a pass: nothing was checked.\n", name, why)
		return err
	default:
		_, err := fmt.Fprintf(w, "UNKNOWN STATUS %s for %s: the check's answer is not one this CLI knows, so it is not shown as conforming.\n", output.SafeLine(d.Status, 64), name)
		return err
	}
}
