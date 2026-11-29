package api

import (
	"errors"
	"testing"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// hadron-cli#3352: IsConcealedVariableInput recognises the server's concealed
// variable-coercion answer (#2087) and nothing broader.
func TestIsConcealedVariableInput3352(t *testing.T) {
	concealed := func() *gqlerror.Error {
		return &gqlerror.Error{Message: "Invalid GraphQL variable input.", Extensions: map[string]any{"code": "BAD_USER_INPUT"}}
	}
	yes := map[string]error{
		"one error":   gqlerror.List{concealed()},
		"single":      concealed(),
		"two of them": gqlerror.List{concealed(), concealed()},
	}
	for name, err := range yes {
		if !IsConcealedVariableInput(err) {
			t.Errorf("%s: the concealed answer must be recognised", name)
		}
	}
	withPath := concealed()
	withPath.Path = ast.Path{ast.PathName("assignHostWorker")}
	otherCode := concealed()
	otherCode.Extensions = map[string]any{"code": "FORBIDDEN"}
	noCode := concealed()
	noCode.Extensions = nil
	other := concealed()
	other.Message = "Invalid GraphQL variable input. (extra)"
	raw := &gqlerror.Error{Message: `Variable "$input" got invalid value; Field "effort" is not defined by type "AssignHostWorkerInput".`, Extensions: map[string]any{"code": "BAD_USER_INPUT"}}
	no := map[string]error{
		"nil":            nil,
		"transport":      errors.New("Invalid GraphQL variable input."),
		"empty list":     gqlerror.List{},
		"with a path":    gqlerror.List{withPath},
		"another code":   gqlerror.List{otherCode},
		"no code":        gqlerror.List{noCode},
		"another text":   gqlerror.List{other},
		"graphql-js raw": gqlerror.List{raw},
		"mixed":          gqlerror.List{concealed(), otherCode},
	}
	for name, err := range no {
		if IsConcealedVariableInput(err) {
			t.Errorf("%s: must not be taken for the concealed answer", name)
		}
	}
}
