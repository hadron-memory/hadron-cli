package cmdutil

import (
	"errors"
	"testing"

	"github.com/Khan/genqlient/graphql"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// cli#3659: the legacy mutation is a second write, so a 5xx answer to the
// successor (which may have committed) must never trigger it.
func TestGrantReportFallbackSendsNoSecondWriteOn5xx3659(t *testing.T) {
	for _, tc := range []struct {
		status     int
		wantLegacy int
	}{{200, 1}, {500, 0}, {502, 0}} {
		envelope := &graphql.HTTPError{StatusCode: tc.status, Response: graphql.Response{Errors: gqlerror.List{{
			Message:    `Cannot query field "newField" on type "Mutation".`,
			Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"},
		}}}}
		legacy := 0
		_, fellBack, err := WithGrantReportFallback("newField",
			func() (int, error) { return 0, envelope },
			func() (int, error) { legacy++; return 1, nil })
		if legacy != tc.wantLegacy || fellBack != (tc.wantLegacy == 1) {
			t.Errorf("status %d: legacy sent %d times (fellBack %v), want %d", tc.status, legacy, fellBack, tc.wantLegacy)
		}
		if tc.wantLegacy == 0 && !errors.Is(err, envelope) {
			t.Errorf("status %d: the successor's own error must come back, got %v", tc.status, err)
		}
	}
}
