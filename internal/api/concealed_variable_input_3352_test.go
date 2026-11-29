package api

import (
	"errors"
	"fmt"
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

// hadron-cli#3364: whitespace around the server's message is tolerated, and
// nothing else about the match loosens with it.
func TestIsConcealedVariableInputTrimsWhitespace3364(t *testing.T) {
	envelope := func(message, code string) gqlerror.List {
		return gqlerror.List{{Message: message, Extensions: map[string]any{"code": code}}}
	}
	for name, message := range map[string]string{
		"leading":  " \t\nInvalid GraphQL variable input.",
		"trailing": "Invalid GraphQL variable input.\r\n ",
		"both":     " \t\nInvalid GraphQL variable input.\r\n ",
	} {
		if !IsConcealedVariableInput(envelope(message, "BAD_USER_INPUT")) {
			t.Errorf("%s: a concealed message with surrounding whitespace must be recognised", name)
		}
	}
	for name, err := range map[string]error{
		"doubled inner space":  envelope("Invalid GraphQL  variable input.", "BAD_USER_INPUT"),
		"padded, another code": envelope(" Invalid GraphQL variable input. ", "FORBIDDEN"),
	} {
		if IsConcealedVariableInput(err) {
			t.Errorf("%s: must not be taken for the concealed answer", name)
		}
	}
}

// hadron-cli#3364: the envelope is read through the %w chain, and a wrapped
// list is still judged as a whole.
func TestIsConcealedVariableInputUnwraps3364(t *testing.T) {
	concealed := &gqlerror.Error{Message: "Invalid GraphQL variable input.", Extensions: map[string]any{"code": "BAD_USER_INPUT"}}
	forbidden := &gqlerror.Error{Message: "Forbidden.", Extensions: map[string]any{"code": "FORBIDDEN"}}
	wrap := func(err error) error { return fmt.Errorf("assign worker: %w", err) }
	for name, err := range map[string]error{
		"wrapped list":   wrap(gqlerror.List{concealed}),
		"wrapped single": wrap(concealed),
	} {
		if !IsConcealedVariableInput(err) {
			t.Errorf("%s: the concealed answer must be recognised", name)
		}
	}
	for name, err := range map[string]error{
		"wrapped other single":        wrap(forbidden),
		"wrapped list, other second":  wrap(gqlerror.List{concealed, forbidden}),
		"wrapped list, other first":   wrap(gqlerror.List{forbidden, concealed}),
		"wrapped list, other between": wrap(gqlerror.List{concealed, forbidden, concealed}),
	} {
		if IsConcealedVariableInput(err) {
			t.Errorf("%s: every error must be judged; this is not the concealed answer", name)
		}
	}
}
