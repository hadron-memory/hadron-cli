package spec

import (
	"context"
	"fmt"
	"io"

	"github.com/Khan/genqlient/graphql"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// A separate status read leaves all established spec reads usable on servers
// predating hadron-server#1591. A nil status means the server could not say;
// NOT_APPROVED is a positive answer from an approval-aware server.
type specApprovalDTO struct {
	State    string                 `json:"state"`
	Approval *specApprovalRecordDTO `json:"approval"`
}

type specApprovalRecordDTO struct {
	Revision       int                   `json:"revision"`
	ApprovedAt     string                `json:"approvedAt"`
	ApprovedBy     *specApprovalActorDTO `json:"approvedBy"`
	ApprovedByInfo *string               `json:"approvedByInfo"`
	Hash           string                `json:"hash"`
}

type specApprovalActorDTO struct {
	Handle *string `json:"handle"`
	URN    *string `json:"urn"`
}

// specStatuses uses one status probe per batch. It falls back to no status on
// older servers, without dropping the underlying spec read. The nodeBatch cap
// and spillover apply; other GraphQL and transport failures remain errors.
func specStatuses(ctx context.Context, client graphql.Client, ids []string) (map[string]*specApprovalDTO, bool, error) {
	approvals := make(map[string]*specApprovalDTO, len(ids))
	pending := append([]string(nil), ids...)
	for len(pending) > 0 {
		end := min(len(pending), api.NodeBatchCap)
		batch := pending[:end]
		pending = pending[end:]
		resp, err := gen.NodeLiveRevisionsApproved(ctx, client, batch, nil, nil)
		if err != nil {
			if api.IsGraphQLValidationFor(err, "approvalStatus") || api.IsGraphQLValidationFor(err, "NodeApprovalStatus") || oldNodeStatusField(err) {
				return map[string]*specApprovalDTO{}, false, nil
			}
			return nil, false, api.MapError(err)
		}
		if resp.NodeBatch == nil {
			return nil, false, exitcode.Newf(exitcode.Error, "server returned no node approval batch")
		}
		for _, n := range resp.NodeBatch.Nodes {
			if n != nil && n.ApprovalStatus != nil {
				approvals[n.Id] = specApprovalFrom(&n.ApprovalStatus.NodeApprovalStatusFields)
			}
		}
		if resp.NodeBatch.Truncated {
			if len(resp.NodeBatch.Omitted) == 0 || len(resp.NodeBatch.Omitted) == len(batch) {
				return nil, false, exitcode.Newf(exitcode.Error, "node approval batch was truncated without progress")
			}
			pending = append(pending, resp.NodeBatch.Omitted...)
		}
	}
	return approvals, true, nil
}

func oldNodeStatusField(err error) bool {
	for _, field := range []string{"authorship", "contentValidation", "NodeAuthorship", "NodeContentValidationStatus", "revision", "nodeBatch"} {
		if api.IsGraphQLValidationFor(err, field) {
			return true
		}
	}
	return false
}

func specApprovalFrom(s *gen.NodeApprovalStatusFields) *specApprovalDTO {
	if s == nil {
		return nil
	}
	d := &specApprovalDTO{State: string(s.State)}
	if s.Approval != nil {
		a := s.Approval.NodeApprovalFields
		r := &specApprovalRecordDTO{
			Revision: a.Revision, ApprovedAt: a.ApprovedAt,
			ApprovedByInfo: a.ApprovedByInfo, Hash: a.Hash,
		}
		if a.ApprovedBy != nil {
			r.ApprovedBy = &specApprovalActorDTO{Handle: a.ApprovedBy.Handle, URN: a.ApprovedBy.Urn}
		}
		d.Approval = r
	}
	return d
}

func renderSpecApproval(w io.Writer, s *specApprovalDTO) {
	if s == nil {
		fmt.Fprintln(w, "Approval: unknown (the server predates node approvals)")
		return
	}
	switch s.State {
	case string(gen.NodeApprovalStateNotApplicable):
		fmt.Fprintln(w, "Approval: not applicable (encrypted memory)")
		return
	case string(gen.NodeApprovalStateApproved):
		if s.Approval != nil {
			fmt.Fprintf(w, "Approval: APPROVED (approval recorded at revision %d by %s at %s)\n", s.Approval.Revision, specApprover(*s.Approval), s.Approval.ApprovedAt)
			return
		}
	case string(gen.NodeApprovalStateSuperseded):
		if s.Approval != nil {
			fmt.Fprintf(w, "Approval: SUPERSEDED (title, abstract or content changed since the approval recorded at revision %d by %s at %s)\n", s.Approval.Revision, specApprover(*s.Approval), s.Approval.ApprovedAt)
			// cli#1906 item 4: the value is the server's and stays; this says what
			// it is, because it reads like "replaced" and is not.
			fmt.Fprintln(w, "  SUPERSEDED here is the approval state of the current text. It does not mean the spec was replaced or retired.")
			return
		}
	}
	fmt.Fprintf(w, "Approval: %s\n", s.State)
}

func specApprover(a specApprovalRecordDTO) string {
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
