package api

import (
	"testing"

	"github.com/Khan/genqlient/graphql"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// cli#3659: a validation-shaped envelope inside a 5xx is not proof the server
// refused the document (a gateway can answer 502/504 with an errors body after
// the write committed, cli#1495), so it is not "the successor field is unknown".
func TestRejectingSuccessorRefuses5xxEnvelope3659(t *testing.T) {
	envelope := func(status int) error {
		return &graphql.HTTPError{StatusCode: status, Response: graphql.Response{Errors: gqlerror.List{{
			Message:    `Cannot query field "newField" on type "Mutation".`,
			Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"},
		}}}}
	}
	for _, tc := range []struct {
		status int
		want   bool
	}{{200, true}, {400, true}, {500, false}, {502, false}, {504, false}} {
		if got := IsFrameworkValidationRejectingSuccessor(envelope(tc.status), "newField", nil, nil); got != tc.want {
			t.Errorf("status %d: accepted = %v, want %v", tc.status, got, tc.want)
		}
	}
}
