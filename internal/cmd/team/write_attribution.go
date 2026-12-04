package team

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/Khan/genqlient/graphql"
	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

// AuthoredWriteContext is command-local, never a default session on the
// transport. Snapshot before the first lookup, then verify the binding again
// for every authored mutation. Other requests retain their existing context.
func AuthoredWriteContext(f *cmdutil.Factory) func(context.Context, *graphql.Request) context.Context {
	var first sync.Once
	var diagnostic sync.Once
	var initial *binding
	var initialErr error
	note := func(err error) {
		diagnostic.Do(func() {
			fmt.Fprintf(f.IOStreams.ErrOut, "note: worker attribution unavailable (%v); this write carries no worktree session\n", err)
		})
	}
	// The no-worktree case has its own line (cli#1855): the cwd is not a git
	// worktree at all, so the write is sent as the signed-in person. A note,
	// never a refusal; it does not say the write failed.
	noWorktreeNote := func(err error) {
		diagnostic.Do(func() {
			fmt.Fprintf(f.IOStreams.ErrOut, "note: no worktree session bound; this team write is being sent as you (%v)\n", err)
		})
	}
	return func(ctx context.Context, req *graphql.Request) context.Context {
		first.Do(func() { initial, _, initialErr = readBindingFile(ctx) })
		if !authoredWriteRequest(req) || asPerson(ctx) {
			return ctx
		}
		if initialErr != nil {
			// errNoWorktree used to be silent (cli#1855), so a refusal
			// downstream named the wrong cause. Note only: person-mode writes
			// from any cwd are legitimate.
			if errors.Is(initialErr, errNoWorktree) {
				noWorktreeNote(initialErr)
			} else {
				note(initialErr)
			}
			return ctx
		}
		if initial == nil || initial.SessionID == "" || initial.WorkerID == "" || initial.AppID == "" || initial.Server == "" {
			return ctx
		}
		current, _, err := readBindingFile(ctx)
		if err != nil {
			note(err)
			return ctx
		}
		if current == nil || current.SessionID != initial.SessionID || current.WorkerID != initial.WorkerID || current.AppID != initial.AppID || current.Server != initial.Server {
			return ctx
		}
		server, err := f.Server()
		if err != nil {
			note(err)
			return ctx
		}
		if server == "" || server != current.Server {
			return ctx
		}
		app, err := f.App()
		if err != nil {
			note(err)
			return ctx
		}
		if app != "" {
			same, err := bindingsAppIdentity(ctx, f, app, current.AppID)
			if err != nil {
				note(err)
				return ctx
			}
			if !same {
				return ctx
			}
			// The ambiguous App lookup is a round trip: never use the pre-lookup
			// snapshot if that lookup raced a rebind.
			fresh, _, err := readBindingFile(ctx)
			if err != nil {
				note(err)
				return ctx
			}
			if !sameWriteBinding(fresh, current) {
				return ctx
			}
		}
		// The write goes out through the binding: the #914 notice, once.
		noteEndedBinding(ctx, current)
		// The notice can be a round trip, and a rebind may land during it
		// (Xavier, #915 local P2): the same re-read as after the App lookup
		// above, raw so it never triggers another notice and holds no lock.
		// A changed or unreadable binding attaches nothing.
		after, _, err := readBindingFile(ctx)
		if err != nil {
			note(err)
			return ctx
		}
		if !sameWriteBinding(after, current) {
			return ctx
		}
		return api.WithSession(ctx, current.SessionID)
	}
}

type asPersonKey struct{}

// withAsPerson marks a command's calls as the person's even in a bound
// worktree: no authored write made under ctx carries the worker session. For a
// write the server lets either party make with different rules, where the
// caller must say which (`team host issue --as-person`, #871).
func withAsPerson(ctx context.Context) context.Context {
	return context.WithValue(ctx, asPersonKey{}, true)
}

func asPerson(ctx context.Context) bool {
	v, _ := ctx.Value(asPersonKey{}).(bool)
	return v
}

// parseQuery parses a request's document for the write guards. A seam so a test
// can count parses (cli#3135).
var parseQuery = parser.ParseQuery

// SetQueryParser wraps the guards' query parser for a test. Tests only, and never
// in a parallel test: it is package state.
func SetQueryParser(wrap func(func(*ast.Source) (*ast.QueryDocument, error)) func(*ast.Source) (*ast.QueryDocument, error)) (restore func()) {
	prev := parseQuery
	parseQuery = wrap(prev)
	return func() { parseQuery = prev }
}

// Inspect the selected mutation structurally, not its operation label or
// arbitrary input text. #1606's published fields support #807 regardless of
// its generated operation names. Every root field must be authored; mixed
// maintenance requests and unresolved/cyclic fragments fail closed.
func authoredWriteRequest(req *graphql.Request) bool {
	doc, mutation := parseMutation(req)
	return mutation != nil && authoredMutation(doc, mutation)
}

// parseMutation parses the request once and returns the mutation it selects,
// or nil when it selects none (a read, or a document that does not parse).
func parseMutation(req *graphql.Request) (*ast.QueryDocument, *ast.OperationDefinition) {
	if req == nil {
		return nil, nil
	}
	doc, err := parseQuery(&ast.Source{Input: req.Query})
	if err != nil {
		return nil, nil
	}
	op := doc.Operations.ForName(req.OpName)
	if op == nil && req.OpName == "" && len(doc.Operations) == 1 {
		op = doc.Operations[0]
	}
	if op == nil || op.Operation != ast.Mutation {
		return nil, nil
	}
	return doc, op
}

func authoredMutation(doc *ast.QueryDocument, mutation *ast.OperationDefinition) bool {
	return authoredSelections(doc, mutation.SelectionSet, map[string]bool{})
}

func authoredSelections(doc *ast.QueryDocument, selections ast.SelectionSet, visiting map[string]bool) bool {
	if len(selections) == 0 {
		return false
	}
	for _, selection := range selections {
		switch s := selection.(type) {
		case *ast.Field:
			if !authoredWriteField(s.Name) {
				return false
			}
		case *ast.InlineFragment:
			if s.TypeCondition != "" && s.TypeCondition != "Mutation" {
				return false
			}
			if !authoredSelections(doc, s.SelectionSet, visiting) {
				return false
			}
		case *ast.FragmentSpread:
			f := doc.Fragments.ForName(s.Name)
			if f == nil || f.TypeCondition != "Mutation" || visiting[s.Name] {
				return false
			}
			visiting[s.Name] = true
			ok := authoredSelections(doc, f.SelectionSet, visiting)
			delete(visiting, s.Name)
			if !ok {
				return false
			}
		default:
			return false
		}
	}
	return true
}
func authoredWriteField(field string) bool {
	switch field {
	case "createNode", "createSpecNode", "createTaskNode", "createReviewNode",
		"updateNode", "updateSpecNode", "updateTaskNode", "updateReviewNode",
		"deleteNode", "importNode", "moveNode", "cloneNode", "mergeNodes", "updateNodeData",
		"createEdge", "updateEdge", "deleteEdge", "searchReplaceInNodes", "searchReplaceInSpecNodes",
		"createObject", "updateObject", "deleteObject", "restoreNodeRevision",
		"createAssetReferenceNode", "extractParentNodeToMemory",
		"createComment", "replyToComment", "editComment", "deleteComment",
		"resolveCommentThread", "reopenCommentThread", "deleteCommentThread", "setWorkerReportsTo",
		// The agent-task surface (hadron-cli#830 over server #1705/#1706):
		// these mutations carry no sessionRef argument, so the bound
		// worktree's session rides the X-Hadron-Session header — the worker
		// is the actor when one is bound, the person otherwise.
		"createAgentTask", "assignAgentTask", "reassignAgentTask",
		// #1585: worker assigners/creators are admitted by these server gates too.
		"disposeAgentTaskFinding", "cloneAgentTask", "createAgentTasks", "updateAgentTask",
		"startAgentTask", "recordAgentTaskProgress", "finishAgentTask", "handBackAgentTask",
		"cancelAgentTask", "parkAgentTask", "makeAgentTaskReady",
		// cli#1962: release is a cancel-grade act (cor:agt:050:09, V87).
		"releaseAgentTaskExternalId",
		"setAgentTaskPriority", "addAgentTaskBlocker", "removeAgentTaskBlocker",
		"acknowledgeAlarm",
		// #1664: owner-chain and assignee gates admit bound workers.
		"setReviewSchedule", "freezePullRequestHead", "assignReviewSeat",
		// cli#2189: a qa-engineer or coordinator worker links through its session.
		"linkDefectToPullRequest",
		"recordReviewVerdict", "recordReadyCall",
		// cli#3653: the ask is the one question write that records its actor
		// (Question.askedBy names the worker behind it); answer and retract
		// stay without a session, as the server's decider gates admit people.
		"askQuestion",
		// setModelFamilyAvailability is deliberately absent for no-flag calls
		// (#868), like setAgentTaskStallSchedule (#866). Explicit availability
		// instructions attach their verified session in the command (#2450),
		// not through this automatic middleware. A worker's OWN record stays
		// authored without the flag — the worker
		// may mark itself unavailable (cor:agt:060:08).
		"setWorkerAvailability",
		// #871 over server #1876 (cor:agt:070:05): a bound worker issues as
		// itself (the worker its target reports to); `--as-person` sends
		// none, for the target's holder or the App's manager.
		"issueHostOperation":
		return true
	default:
		return false
	}
}

func sameWriteBinding(a, b *binding) bool {
	return a != nil && b != nil && a.SessionID == b.SessionID && a.WorkerID == b.WorkerID && a.AppID == b.AppID && a.Server == b.Server
}
