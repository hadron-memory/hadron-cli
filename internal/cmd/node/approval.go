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

// approvalDTO is the latest server-recorded approval. It is deliberately
// separate from a content-validation stamp. Revision is where the approval was
// RECORDED; the approval keeps covering the node until its title, abstract or
// content changes, so a metadata-only revision leaves it valid and Revision can
// be older than the node's current one (hadron-server#1611).
type approvalDTO struct {
	Revision       int                `json:"revision"`
	ApprovedAt     string             `json:"approvedAt"`
	ApprovedBy     *revisionEditorDTO `json:"approvedBy"`
	ApprovedByInfo *string            `json:"approvedByInfo"`
	Hash           string             `json:"hash"`
}

type approvalStatusDTO struct {
	State    string       `json:"state"`
	Approval *approvalDTO `json:"approval"`
}

type mintStatusDTO struct {
	Minted       bool               `json:"minted"`
	MintedAt     *string            `json:"mintedAt"`
	MintedBy     *revisionEditorDTO `json:"mintedBy"`
	MintedByInfo *string            `json:"mintedByInfo"`
	Revision     *int               `json:"revision"`
	Hash         *string            `json:"hash"`
}

func mintStatusFrom(s *gen.NodeMintStatusFields) *mintStatusDTO {
	if s == nil {
		return nil
	}
	d := &mintStatusDTO{Minted: s.Minted, MintedAt: s.MintedAt, MintedByInfo: s.MintedByInfo, Revision: s.Revision, Hash: s.Hash}
	if s.MintedBy != nil {
		d.MintedBy = &revisionEditorDTO{Handle: s.MintedBy.Handle, URN: s.MintedBy.Urn}
	}
	return d
}

func renderMintStatus(w io.Writer, indent string, s *mintStatusDTO) {
	if s == nil {
		fmt.Fprintf(w, "%smint: unknown (server predates per-node minting)\n", indent)
		return
	}
	if !s.Minted {
		fmt.Fprintf(w, "%smint: unminted\n", indent)
		return
	}
	if s.Revision == nil {
		fmt.Fprintf(w, "%smint: minted (backfilled; revision unknown)\n", indent)
		return
	}
	fmt.Fprintf(w, "%smint: minted revision %d\n", indent, *s.Revision)
}

type approvalReceiptDTO struct {
	LintWarnings **lintWarningPageDTO `json:"lintWarnings,omitempty"`
	NodeID       string               `json:"nodeId"`
	URN          string               `json:"urn"`
	Loc          string               `json:"loc"`
	Approval     approvalDTO          `json:"approval"`
}

type integrityDTO struct {
	NodeID           string  `json:"nodeId"`
	URN              string  `json:"urn"`
	Loc              string  `json:"loc"`
	State            string  `json:"state"`
	Revision         int     `json:"revision"`
	ApprovedRevision *int    `json:"approvedRevision"`
	ExpectedHash     *string `json:"expectedHash"`
	ActualHash       string  `json:"actualHash"`
}

func approvalFrom(a *gen.NodeApprovalFields) *approvalDTO {
	if a == nil {
		return nil
	}
	d := &approvalDTO{
		Revision: a.Revision, ApprovedAt: a.ApprovedAt,
		ApprovedByInfo: a.ApprovedByInfo, Hash: a.Hash,
	}
	if a.ApprovedBy != nil {
		d.ApprovedBy = &revisionEditorDTO{Handle: a.ApprovedBy.Handle, URN: a.ApprovedBy.Urn}
	}
	return d
}

func approvalStatusFrom(s *gen.NodeApprovalStatusFields) *approvalStatusDTO {
	if s == nil {
		return nil
	}
	d := &approvalStatusDTO{State: string(s.State)}
	if s.Approval != nil {
		d.Approval = approvalFrom(&s.Approval.NodeApprovalFields)
	}
	return d
}

func newCmdApprove(f *cmdutil.Factory) *cobra.Command {
	var memory string
	var revision int
	var asWorker bool
	cmd := &cobra.Command{
		Use:   "approve <node-ref>",
		Short: "Approve a node's current revision",
		Long: `Record that you approved the node's current version: that you reviewed this
exact text and accept it. node verify later checks whether the content still
matches what was approved, and node mint (spec memories) needs it. The server
records the approver, the time and a hash (SHA-256) of the title, abstract
and content. A later change to the title, abstract or content supersedes the
approval; a metadata-only change (tags, properties, role, description,
alias, loc, edges) leaves it valid.

Pass --revision from a prior node read to refuse if the node changed since
you saw it. Without that flag, the server approves the revision current when
it acquires the node lock. Repeating approval of the same revision leaves the
existing approval unchanged.

Acts as you by default and sends no worker-session header; from a worktree
bound to a worker session it says so once on stderr. With --as-worker it
sends this worktree's bound worker session: the server then admits the approval
only for a compiled boot prompt that a signed bootprompt.compile.approve grant
names, and records the approver as the worker under the batch grant. The CLI
does not check the grant; a refusal prints with its code (exit 8).
--as-worker never falls back to you: without a usable binding for this server
and App it refuses (exit 2) and sends no approval. The grant does not cover
signing: where an organisation has switched on signing of compiled boot
prompts (its own setting, not the passkey switch), a person still signs each
compiled prompt.`,
		Example: `  hadron node approve hrn:node:hadronmemory.com:dev:instructions --revision 14
  hadron node approve instructions -m hrn:mem:hadronmemory.com:dev --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("revision") && revision < 1 {
				return exitcode.Newf(exitcode.Usage, "--revision must be a positive node revision")
			}
			// --as-worker resolves its session before any request (cli#1872).
			var mutCtx cmdutil.WorkerWriteContext
			if asWorker {
				m, err := f.ResolveWorkerWrite(cmd.Context())
				if err != nil {
					return err
				}
				mutCtx = m
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			id, err := cmdutil.ResolveNodeRef(cmd, client, memory, args[0])
			if err != nil {
				return err
			}
			var expected *int
			if cmd.Flags().Changed("revision") {
				expected = &revision
			}
			// Only the approval mutation carries the session; the resolution
			// and the lint read keep the person's context.
			sendCtx := cmd.Context()
			if mutCtx == nil {
				f.NoteApproval(cmd.Context(), true)
			}
			if mutCtx != nil {
				c, err := mutCtx(cmd.Context())
				if err != nil {
					return err
				}
				sendCtx = c
			}
			resp, err := gen.ApproveNode(sendCtx, client, id, expected)
			if err != nil {
				return api.MapError(err)
			}
			if resp.ApproveNode == nil || resp.ApproveNode.Approval == nil {
				return exitcode.Newf(exitcode.Error, "server returned no node approval")
			}
			r := resp.ApproveNode
			dto := approvalReceiptDTO{NodeID: r.NodeId, URN: r.Urn, Loc: r.Loc, Approval: *approvalFrom(&r.Approval.NodeApprovalFields)}
			dto.LintWarnings = loadLintWarnings(cmd, client, dto.NodeID)
			return writeWithLint(f, dto, dto.LintWarnings, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "approved %s revision %d by %s at %s\n  hash: %s\n",
					dto.URN, dto.Approval.Revision, approverLabel(dto.Approval), dto.Approval.ApprovedAt, dto.Approval.Hash)
				return err
			})
		},
	}
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "memory to resolve a bare node loc against")
	cmd.Flags().IntVar(&revision, "revision", 0, "approve only this previously read node revision")
	cmd.Flags().BoolVar(&asWorker, "as-worker", false, cmdutil.AsWorkerFlagUsage)
	enableLintWarnings(cmd)
	return cmd
}

func newCmdVerify(f *cmdutil.Factory) *cobra.Command {
	var memory string
	cmd := &cobra.Command{
		Use:   "verify <node-ref>",
		Short: "Check a node's current content against its recorded approval",
		Long: `Check whether a node's approval (recorded by node approve) still covers its
current text. It recomputes the server's approval hash over the current title,
abstract and content. INTACT means the approval still covers the current text, even when
it was recorded at an older revision (a metadata-only revision keeps it).
TAMPERED means approved content changed outside revisioned editing;
SUPERSEDED means a legitimate edit changed the title, abstract or content
after approval.
NOT_APPROVED means no approval exists. The command exits 5 for every state
other than INTACT, after printing the result.`,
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
			resp, err := gen.VerifyNode(cmd.Context(), client, id)
			if err != nil {
				return api.MapError(err)
			}
			if resp.VerifyNode == nil {
				return exitcode.Newf(exitcode.Error, "server returned no node integrity check")
			}
			r := resp.VerifyNode
			dto := integrityDTO{
				NodeID: r.NodeId, URN: r.Urn, Loc: r.Loc, State: string(r.State),
				Revision: r.Revision, ApprovedRevision: r.ApprovedRevision,
				ExpectedHash: r.ExpectedHash, ActualHash: r.ActualHash,
			}
			if err := output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				if _, err := fmt.Fprintf(w, "%s: %s (revision %d)\n", dto.URN, dto.State, dto.Revision); err != nil {
					return err
				}
				if dto.ApprovedRevision != nil {
					fmt.Fprintf(w, "  approval recorded at revision: %d\n", *dto.ApprovedRevision)
				}
				if dto.ExpectedHash != nil {
					fmt.Fprintf(w, "  approved hash: %s\n", *dto.ExpectedHash)
				}
				_, err := fmt.Fprintf(w, "  current hash:  %s\n", dto.ActualHash)
				return err
			}); err != nil {
				return err
			}
			if r.State != gen.NodeIntegrityStateIntact {
				return exitcode.Silent(exitcode.Conflict)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "memory to resolve a bare node loc against")
	return cmd
}

func approverLabel(a approvalDTO) string {
	if a.ApprovedBy != nil {
		if a.ApprovedBy.Handle != nil && *a.ApprovedBy.Handle != "" {
			return "@" + *a.ApprovedBy.Handle
		}
		if a.ApprovedBy.URN != nil && *a.ApprovedBy.URN != "" {
			return *a.ApprovedBy.URN
		}
	}
	if a.ApprovedByInfo != nil && *a.ApprovedByInfo != "" {
		return *a.ApprovedByInfo
	}
	return "an unidentified principal"
}

func renderApprovalStatus(w io.Writer, indent string, s *approvalStatusDTO) {
	if s == nil {
		fmt.Fprintf(w, "%sapproval: unknown (the server predates node approvals)\n", indent)
		return
	}
	switch s.State {
	case string(gen.NodeApprovalStateNotApplicable):
		fmt.Fprintf(w, "%sapproval: not applicable (encrypted memory)\n", indent)
		return
	case string(gen.NodeApprovalStateApproved):
		if s.Approval != nil {
			fmt.Fprintf(w, "%sapproval: APPROVED (approval recorded at revision %d by %s at %s)\n", indent,
				s.Approval.Revision, approverLabel(*s.Approval), s.Approval.ApprovedAt)
			return
		}
	case string(gen.NodeApprovalStateSuperseded):
		if s.Approval != nil {
			fmt.Fprintf(w, "%sapproval: SUPERSEDED (title, abstract or content changed since the approval recorded at revision %d by %s at %s)\n", indent,
				s.Approval.Revision, approverLabel(*s.Approval), s.Approval.ApprovedAt)
			return
		}
	}
	fmt.Fprintf(w, "%sapproval: %s\n", indent, s.State)
}
