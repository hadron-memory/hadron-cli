package api

import (
	"context"
	"strings"
	"testing"

	"github.com/Khan/genqlient/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// cli#3723: the guards around the older-server diagnosis. Each case must map
// exactly as MapError does and never blame the server's age.
func TestMapTickerSubscribeErrorGuards3723(t *testing.T) {
	refusal := runFieldRejectionOn("exclusion", "SubscribeResult")
	withSuggestion := runFieldRejectionOn("exclusion", "SubscribeResult")
	withSuggestion.Message += ` Did you mean "subscription"?`
	if got := MapTickerSubscribeError(gqlerror.List{withSuggestion}, nil, "subscribe"); !strings.Contains(got.Error(), "hadron-server#5899") {
		t.Fatalf("the validator's appended suggestion must still be diagnosed: %v", got)
	}
	pathed := runFieldRejectionOn("exclusion", "SubscribeResult")
	pathed.Path = ast.Path{ast.PathName("subscribeWorker")}
	cases := map[string]error{
		"5xx gateway": &graphql.HTTPError{StatusCode: 502, Response: graphql.Response{Errors: gqlerror.List{refusal}}},
		"with a path": gqlerror.List{pathed},
		"other code":  gqlerror.List{{Message: refusal.Message, Extensions: map[string]any{"code": "FORBIDDEN"}}},
		"prefix only": gqlerror.List{runFieldRejectionOn("exclusionX", "SubscribeResult")},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			got := MapTickerSubscribeError(in, nil, "subscribe")
			if strings.Contains(got.Error(), "hadron-server#5899") || got.Error() != MapError(in).Error() {
				t.Fatalf("got %v, want MapError's %v", got, MapError(in))
			}
		})
	}
	ctx, shape := WithGraphQLErrorShape(context.Background())
	recordGraphQLErrorShape(ctx, gqlerror.List{nil, refusal})
	if got := MapTickerSubscribeError(gqlerror.List{refusal}, shape, "subscribe"); strings.Contains(got.Error(), "hadron-server#5899") {
		t.Fatalf("a null-carrying envelope must not be diagnosed as an old server: %v", got)
	}
	if MapTickerSubscribeError(nil, nil, "subscribe") != nil {
		t.Fatal("nil stays nil")
	}
}
