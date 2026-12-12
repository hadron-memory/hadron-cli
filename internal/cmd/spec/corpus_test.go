package spec

import (
	"context"
	"strings"
	"testing"

	"github.com/Khan/genqlient/graphql"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

type corpusReadClient func(*graphql.Request, *graphql.Response) error

func (f corpusReadClient) MakeRequest(_ context.Context, req *graphql.Request, resp *graphql.Response) error {
	return f(req, resp)
}

func TestDraftReadsFallBackAcrossServerSlices(t *testing.T) {
	var ops []string
	client := corpusReadClient(func(req *graphql.Request, resp *graphql.Response) error {
		ops = append(ops, req.OpName)
		switch req.OpName {
		case "SpecMemory":
			resp.Data.(*gen.SpecMemoryResponse).Memory = &gen.SpecMemoryMemory{Id: "mem1"}
			return nil
		case "SpecPlaceholderScan":
			return gqlerror.List{{Message: `Cannot query field "isPlaceholder" on type "Node".`, Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"}}}
		default:
			t.Fatalf("unexpected operation %s", req.OpName)
			return nil
		}
	})
	info, err := loadCorpusInfo(context.Background(), client, "hrn:mem:example:specs", "")
	if err != nil || info.ScansPlaceholders || len(info.Placeholders) != 0 {
		t.Fatalf("a pre-#1452 server should use generic reads: info=%+v err=%v", info, err)
	}
	if len(ops) != 2 || ops[0] != "SpecMemory" || ops[1] != "SpecPlaceholderScan" {
		t.Fatalf("unexpected draft-read operations: %v", ops)
	}
}

// cli#1766: a server that reports a DRAFT and serves placeholders but lacks
// the unresolved page field gets no ordinary-rules-only fallback: the report is
// schema skew (exit 2), from one request.
func TestUnresolvedFindingsSkewIsExit2(t *testing.T) {
	var ops []string
	client := corpusReadClient(func(req *graphql.Request, resp *graphql.Response) error {
		ops = append(ops, req.OpName)
		if req.OpName == "SpecUnresolvedReferencesPage" {
			return gqlerror.List{{Message: `Cannot query field "specUnresolvedReferencesPage" on type "Query".`, Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"}}}
		}
		t.Fatalf("unexpected operation %s", req.OpName)
		return nil
	})
	findings, err := unresolvedFindings(context.Background(), client, "hrn:mem:example:specs", map[string]bool{"pas:010": true})
	if exitcode.FromError(err) != exitcode.Usage || findings != nil {
		t.Fatalf("a draft without the page field must fail as schema skew: findings=%v err=%v", findings, err)
	}
	if len(ops) != 1 || ops[0] != "SpecUnresolvedReferencesPage" {
		t.Fatalf("unexpected reference operations: %v", ops)
	}
}

func TestDraftReadsDoNotHideOtherErrors(t *testing.T) {
	refusal := gqlerror.List{{Message: `Cannot query field "isPlaceholder" on type "Node".`, Extensions: map[string]any{"code": "FORBIDDEN"}}}
	client := corpusReadClient(func(req *graphql.Request, resp *graphql.Response) error {
		if req.OpName == "SpecMemory" {
			resp.Data.(*gen.SpecMemoryResponse).Memory = &gen.SpecMemoryMemory{Id: "mem1"}
			return nil
		}
		return refusal
	})
	if _, err := loadCorpusInfo(context.Background(), client, "hrn:mem:example:specs", ""); err == nil {
		t.Fatal("placeholder scan refusal must propagate")
	}
	if _, err := unresolvedFindings(context.Background(), client, "hrn:mem:example:specs", nil); err == nil {
		t.Fatal("unresolved-reference refusal must propagate")
	}
}

// A placeholder's detail carries the marker and ONE lint finding — the rules
// an empty body would trip are not run on an unwritten spec.
func TestSpecDetailOfAPlaceholder(t *testing.T) {
	n := &gen.GetNodeNode{Loc: "pas:010:04", Name: "pas:010:04", NodeType: "info"}
	d := specDetailFromNode(n, true, nil, "", corpusInfo{ScansPlaceholders: true, Placeholders: map[string]bool{"pas:010:04": true}})
	if !d.Placeholder || len(d.Lint) != 1 || d.Lint[0].Rule != "placeholder" {
		t.Errorf("want the placeholder marker and exactly the placeholder finding, got %+v", d)
	}
	d = specDetailFromNode(n, true, nil, "", corpusInfo{})
	if d.Placeholder {
		t.Errorf("without the scan nothing is a placeholder: %+v", d)
	}
}

func TestDraftLintKeepsUnreadablePlaceholderAsError(t *testing.T) {
	loc := "pas:010:04"
	nodes, placeholders, inScope := partitionLintNodes(
		[]specNode{{Loc: loc, Unavailable: true}},
		corpusInfo{ScansPlaceholders: true, Placeholders: map[string]bool{loc: true}},
	)
	if !inScope[loc] || len(placeholders) != 0 || len(nodes) != 1 {
		t.Fatalf("unreadable placeholder was dropped: nodes=%v, placeholders=%v, inScope=%v", nodes, placeholders, inScope)
	}
	findings := lintCorpus(nodes, "")
	if len(findings) != 1 || findings[0].Rule != "unavailable" || findings[0].Severity != sevError {
		t.Fatalf("want the unavailable error, got %v", findings)
	}

	// A readable placeholder still gets its single warning instead of the
	// content rules for an unwritten spec.
	nodes, placeholders, _ = partitionLintNodes(
		[]specNode{{Loc: loc}},
		corpusInfo{ScansPlaceholders: true, Placeholders: map[string]bool{loc: true}},
	)
	if len(nodes) != 0 || len(placeholders) != 1 || placeholders[0].Rule != "placeholder" {
		t.Fatalf("readable placeholder classification changed: nodes=%v, placeholders=%v", nodes, placeholders)
	}
}

// A split is available (spec renumber), so the index advice must not claim it
// is impossible, and the rule-tier advice names the way to split.
func TestSplitAdviceNamesRenumber(t *testing.T) {
	c, err := ParseCitation("msg:010")
	if err != nil {
		t.Fatal(err)
	}
	if got := indexRemedy(c); strings.Contains(got, "never renumbered") || !strings.Contains(got, "spec renumber") {
		t.Errorf("index advice: %q", got)
	}
	rule, _ := ParseCitation("msg:010:02")
	if msg := nearCapMessage(abstractHardMax-10, "T", rule, true); !strings.Contains(msg, "spec reserve") || !strings.Contains(msg, "spec renumber") {
		t.Errorf("split advice: %q", msg)
	}
}
