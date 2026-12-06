package node

import (
	"fmt"
	"io"
	"strings"

	"github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// batchNode aliases the deeply-nested generated type, per the repo convention.
type batchNode = gen.NodeBatchNodeBatchNodeBatchResultNodesNode

// nodeBatchDTO is the stable --json shape when `node get` reads MORE than one
// node. A single ref keeps returning the bare node object, so the existing
// contract is untouched; the envelope only appears when the caller asked for a
// set, which it always knows it did.
//
// Unavailable is load-bearing, not decoration: the server reports a denied and
// a missing node identically, and a node can be listed yet be unreadable. A
// fan-out that silently returned fewer nodes than asked for would hide that.
type nodeBatchDTO struct {
	Nodes       []nodeDetailDTO `json:"nodes"`
	Unavailable []string        `json:"unavailable"`
}

// fetchNodeBatch reads many nodes in ONE call — whether the caller named a
// subtree with locPrefix or an explicit set of refs. Since hadron-server#813
// nodeBatch(refs:) takes a PK or a fully-qualified URN, so the refs go straight
// out; before that they were matched on the primary key alone and every URN
// needed its own resolve first, which made an N-node read cost N+1 round trips.
func fetchNodeBatch(
	cmd *cobra.Command, client graphql.Client, memory, locPrefix string, refs []string, prefixMode bool,
) ([]*batchNode, []string, error) {
	fetch := func(chunk []string) (*gen.NodeBatchNodeBatchNodeBatchResult, error) {
		resp, err := api.ReadNodeBatch(cmd.Context(), client, chunk, nil, nil)
		if err != nil {
			return nil, api.MapError(err)
		}
		return resp.NodeBatch, nil
	}

	if prefixMode {
		memRef := cmdutil.CanonicalMemoryRef(memory)
		resp, err := api.ReadNodeBatch(cmd.Context(), client, nil, &memRef, &locPrefix)
		if err != nil {
			return nil, nil, api.MapError(err)
		}
		if resp.NodeBatch == nil {
			return nil, nil, exitcode.Newf(exitcode.Error, "nodeBatch returned no result")
		}
		// The subtree form has no truncation loop to run: the server caps the
		// node COUNT with a loud error, and byte-cap spillover re-queues by id.
		nodes := resp.NodeBatch.Nodes
		unavailable := resp.NodeBatch.Unavailable
		if resp.NodeBatch.Truncated {
			more, un, err := api.CollectNodeBatch(resp.NodeBatch.Omitted, fetch)
			if err != nil {
				return nil, nil, err
			}
			nodes = append(nodes, more...)
			unavailable = append(unavailable, un...)
		}
		return nodes, unavailable, nil
	}

	// Explicit set — canonicalized locally, then sent in one batched read.
	//
	// A ref whose SHAPE is wrong fails the WHOLE call rather than being filed
	// under unavailable. That mirrors the server's own rule for
	// nodeBatch(refs:): the split is by kind, not by luck — an unqualified or
	// wrong-entity ref errors, while a well-formed ref naming nothing the
	// caller may read comes back in unavailable. Reporting a typo as
	// "not found, or not readable by you" would hide a caller mistake among
	// denials, which is exactly the conflation that contract prevents.
	sendable, err := batchRefs(memory, refs)
	if err != nil {
		return nil, nil, err
	}
	nodes, unavailable, err := api.CollectNodeBatch(sendable, fetch)
	if err != nil {
		return nil, nil, err
	}
	// The server echoes the refs as sent, so nothing has to be translated back
	// — what the caller sees named is what the caller typed (modulo the
	// canonical hrn:node: prefix). Every entry here is a real absence or
	// denial; a malformed ref never got this far.
	return nodes, unavailable, nil
}

// resolveEventCodeRefs swaps each event code URN in refs for the id of the register
// node it names, leaving every other ref untouched and in place. A ref the
// server resolves to nothing (foreign, missing or malformed alike — it answers
// null for all three) is returned in absent under the caller's own spelling.
// A malformed event code URN is deliberately not rejected here: parsing it locally
// would hand back a different answer from the one a missing entry gets.
//
// Every other ref is checked locally first (cli#3716 BLIND F1): a ref the batch
// would refuse (a retired hrn:action, any non-node kind) exits 2 before any
// event code is resolved, so no request is sent and no server error can
// outrank the local refusal.
func resolveEventCodeRefs(cmd *cobra.Command, client graphql.Client, memory string, refs []string) (resolved, absent []string, err error) {
	for _, ref := range refs {
		if cmdutil.IsEventCodeRef(ref) {
			continue
		}
		if _, err := cmdutil.BatchNodeRef(memory, ref); err != nil {
			return nil, nil, err
		}
	}
	resolved = make([]string, 0, len(refs))
	for _, ref := range refs {
		if !cmdutil.IsEventCodeRef(ref) {
			resolved = append(resolved, ref)
			continue
		}
		resp, err := gen.ResolveUrn(cmd.Context(), client, strings.TrimSpace(ref))
		if err != nil {
			return nil, nil, api.MapError(err)
		}
		if resp.ResolveUrn == nil {
			absent = append(absent, ref)
			continue
		}
		resolved = append(resolved, resp.ResolveUrn.Id)
	}
	return resolved, absent, nil
}

// batchRefs canonicalizes explicit refs for nodeBatch, dropping repeats.
// Shared by the content read and the revision read that brackets it, so both
// name exactly the same nodes.
func batchRefs(memory string, refs []string) ([]string, error) {
	sendable := make([]string, 0, len(refs))
	seen := map[string]bool{}
	for _, ref := range refs {
		out, err := cmdutil.BatchNodeRef(memory, ref)
		if err != nil {
			return nil, err
		}
		if seen[out] {
			continue // a repeated ref must not yield the node twice
		}
		seen[out] = true
		sendable = append(sendable, out)
	}
	return sendable, nil
}

// batchRevisionSelector names, for the revision read, the nodes the batch
// content read names.
func batchRevisionSelector(memory, locPrefix string, refs []string, prefixMode bool) (revisionSelector, error) {
	if prefixMode {
		memRef := cmdutil.CanonicalMemoryRef(memory)
		prefix := locPrefix
		return revisionSelector{memory: &memRef, prefix: &prefix}, nil
	}
	sendable, err := batchRefs(memory, refs)
	if err != nil {
		return revisionSelector{}, err
	}
	return revisionSelector{refs: sendable}, nil
}

// batchDetailDTO maps the batch projection onto the same per-node shape the
// single read emits, so the FIELDS match `node get <one-ref>` exactly.
//
// One value does differ, by server design: nodeBatch returns content RAW —
// Mustache templates are not compiled — whereas the single node(ref:) read
// compiles them, because the batch is meant as a bulk source read for
// lint/audit/migration and compiling per node would reintroduce the N+1 it
// exists to remove. For a node without templates the two are identical; for a
// template node the batch yields the source. The command help says so.
func batchDetailDTO(n *batchNode) nodeDetailDTO {
	dto := nodeDetailDTO{
		nodeDTO: nodeDTO{
			ID:           n.Id,
			URN:          n.Urn,
			EventCodeURN: strVal(n.EventCodeUrn),
			ActionURN:    strVal(n.EventCodeUrn),
			PortalURL:    strVal(n.PortalUrl),
			MemoryID:     n.MemoryId,
			Loc:          n.Loc,
			Name:         n.Name,
			NodeType:     n.NodeType,
			Tags:         n.Tags,
			IsRunnable:   boolVal(n.IsRunnable),
			Role:         n.Role,
			UpdatedAt:    n.UpdatedAt,
		},
		ObjectType:  n.ObjectType,
		Description: n.Description,
		Abstract:    n.Abstract,
		// Both read paths or neither (#306). `NodeBatch` selects this field
		// exactly as `GetNode` does, and a batch read that emitted a
		// permanently-null key would rebuild the ambiguity the single read just
		// lost — worse here, because `--prefix` is how someone surveys a whole
		// branch for stale abstracts.
		AbstractOriginHash: n.AbstractOriginHash,
		Content:            n.Content,
		Data:               n.Data,
		Properties:         n.Properties,
		Seq:                n.Seq,
		CreatedAt:          n.CreatedAt,
		OutgoingEdges:      []edgeRefDTO{},
		IncomingEdges:      []edgeRefDTO{},
	}
	for _, e := range n.OutgoingEdges {
		// #781: the far endpoint is null when its memory is unreadable.
		tid, tloc, tmem := "", "", ""
		if e.Target != nil {
			tid, tloc, tmem = e.Target.Id, e.Target.Loc, e.Target.MemoryId
		}
		dto.OutgoingEdges = append(dto.OutgoingEdges,
			edgeRefOf(e.Id, e.Name, e.Loc, e.IsRunnable, e.Priority, e.Data, tid, tloc, tmem))
	}
	for _, e := range n.IncomingEdges {
		sid, sloc, smem := "", "", ""
		if e.Source != nil {
			sid, sloc, smem = e.Source.Id, e.Source.Loc, e.Source.MemoryId
		}
		dto.IncomingEdges = append(dto.IncomingEdges,
			edgeRefOf(e.Id, e.Name, e.Loc, e.IsRunnable, e.Priority, e.Data, sid, sloc, smem))
	}
	// Same rule as detailDTO (hadron-cli#1513): the provider's object or null.
	if u := n.CreatedByUser; u != nil {
		dto.CreatedByUser = cmdutil.NewAttribution(u.Handle, u.Urn)
	}
	if u := n.CreatedByWorker; u != nil {
		dto.CreatedByWorker = &workerRefDTO{Name: u.Name, URN: u.Urn}
	}
	if u := n.UpdatedByWorker; u != nil {
		dto.UpdatedByWorker = &workerRefDTO{Name: u.Name, URN: u.Urn}
	}
	if m := n.IndexTruncated; m != nil {
		dto.IndexTruncated = &indexTruncatedDTO{OmittedChunks: m.OmittedChunks}
	}
	return dto
}

// renderNodeBatch prints the human form: each node in the same layout the
// single read uses, separated by a rule, then the unavailable refs.
func renderNodeBatch(w io.Writer, dto nodeBatchDTO) error {
	for i, n := range dto.Nodes {
		if i > 0 {
			fmt.Fprintln(w, "\n———")
		}
		if err := renderNodeDetail(w, n); err != nil {
			return err
		}
	}
	if len(dto.Unavailable) > 0 {
		if len(dto.Nodes) > 0 {
			fmt.Fprintln(w)
		}
		// Say why it's ambiguous: the server refuses to distinguish denied
		// from missing, so neither the CLI nor the caller can.
		fmt.Fprintf(w, "unavailable (%d) — not found, or not readable by you:\n", len(dto.Unavailable))
		for _, ref := range dto.Unavailable {
			fmt.Fprintf(w, "  %s\n", ref)
		}
	}
	return nil
}

// emitNodeBatch writes the multi-node result. It exits non-zero when any ref
// was unavailable: a caller that asked for five nodes and got three must not
// read exit 0 as "all five are here" (the same reasoning as the partial-write
// contract).
func emitNodeBatch(f *cmdutil.Factory, dto nodeBatchDTO) error {
	if err := output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
		return renderNodeBatch(w, dto)
	}); err != nil {
		return err
	}
	if len(dto.Unavailable) > 0 {
		return exitcode.Silent(exitcode.NotFound)
	}
	return nil
}
