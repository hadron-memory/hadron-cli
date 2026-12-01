package spec

import (
	"context"

	"github.com/Khan/genqlient/graphql"
	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

type referencePage struct {
	items []referenceDTO
	total *int
	more  *bool
}

// drainReferences preserves order and multiplicity: repeated rows are legal.
// No output escapes until hasMore and total agree on a complete traversal.
func drainReferences(fetch func(limit, offset int) (*referencePage, error)) ([]referenceDTO, error) {
	out := []referenceDTO{}
	total := -1
	for {
		page, err := fetch(20, len(out))
		if err != nil {
			return nil, err
		}
		if page == nil || page.items == nil || page.total == nil || page.more == nil {
			return nil, invalidReferencePage("missing page, items or metadata")
		}
		if *page.total < 0 || (total >= 0 && *page.total != total) {
			return nil, invalidReferencePage("negative or changing total")
		}
		total = *page.total
		// Subtraction avoids overflow in the consumed count.
		if len(out) > total || len(page.items) > total-len(out) {
			return nil, invalidReferencePage("items exceed total")
		}
		out = append(out, page.items...)
		if *page.more {
			if len(page.items) == 0 || len(out) >= total {
				return nil, invalidReferencePage("hasMore without remaining progress")
			}
		} else {
			if len(out) != total {
				return nil, invalidReferencePage("terminal count disagrees with total")
			}
			return out, nil
		}
	}
}

func invalidReferencePage(why string) error {
	return exitcode.Newf(exitcode.Error, "server returned an invalid spec-reference page: %s", why)
}

// The caller selects an operation explicitly; an empty citation is not a mode.
type referenceOperation uint8

const (
	referenceBacklinks referenceOperation = iota
	referenceUnresolved
)

// readReferences drains a page field. There is no full-list fallback: a
// server without the page field (one that predates hadron-server#3226) is
// schema skew, which the caller's api.MapError reports as exit 2 (cli#1766;
// the unbounded fields are removed by hadron-server#5711, R1 = A).
func readReferences(ctx context.Context, client graphql.Client, memory string, operation referenceOperation, loc string) ([]referenceDTO, error) {
	ctx, shape := api.WithGraphQLErrorShape(ctx)
	switch operation {
	case referenceBacklinks, referenceUnresolved:
	default:
		return nil, invalidReferencePage("unknown reference operation")
	}
	return drainReferences(func(limit, offset int) (*referencePage, error) {
		var p *referencePage
		var err error
		if operation == referenceBacklinks {
			r, e := gen.SpecBacklinksPage(ctx, client, memory, loc, limit, offset)
			err = e
			// Preserve a server error before interpreting any partial payload.
			if err != nil {
				if r != nil && r.SpecBacklinksPage != nil {
					p = &referencePage{}
				}
			} else if r != nil && r.SpecBacklinksPage != nil {
				v := r.SpecBacklinksPage
				p = &referencePage{total: v.Total, more: v.HasMore}
				if v.Items != nil {
					p.items = []referenceDTO{}
					for _, it := range v.Items {
						if it == nil {
							return nil, invalidReferencePage("null item")
						}
						item, e := referenceFrom(it, nil)
						if e != nil {
							return nil, e
						}
						p.items = append(p.items, item)
					}
				}
			}
		} else {
			r, e := gen.SpecUnresolvedReferencesPage(ctx, client, memory, limit, offset)
			err = e
			// Preserve a server error before interpreting any partial payload.
			if err != nil {
				if r != nil && r.SpecUnresolvedReferencesPage != nil {
					p = &referencePage{}
				}
			} else if r != nil && r.SpecUnresolvedReferencesPage != nil {
				v := r.SpecUnresolvedReferencesPage
				p = &referencePage{total: v.Total, more: v.HasMore}
				if v.Items != nil {
					p.items = []referenceDTO{}
					for _, it := range v.Items {
						if it == nil {
							return nil, invalidReferencePage("null item")
						}
						item, e := referenceFrom(it, it.Reason)
						if e != nil {
							return nil, e
						}
						p.items = append(p.items, item)
					}
				}
			}
		}
		if shape.HadNullEntry() {
			return nil, invalidReferencePage("null error entry")
		}
		return p, err
	})
}
