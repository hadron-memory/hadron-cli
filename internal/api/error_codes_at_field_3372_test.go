package api

import (
	"testing"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

func TestOnlyErrorCodesAtField3372(t *testing.T) {
	at := func(code string, path ...any) *gqlerror.Error {
		p := ast.Path{}
		for _, s := range path {
			if name, ok := s.(string); ok {
				p = append(p, ast.PathName(name))
			}
		}
		return &gqlerror.Error{Message: "m", Path: p, Extensions: map[string]any{"code": code}}
	}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"one error at the field", gqlerror.List{at("BAD_USER_INPUT", "f")}, true},
		{"deeper path still starts at the field", gqlerror.List{at("BAD_USER_INPUT", "f", "x")}, true},
		{"another field", gqlerror.List{at("BAD_USER_INPUT", "g")}, false},
		{"no path", gqlerror.List{at("BAD_USER_INPUT")}, false},
		{"another code", gqlerror.List{at("FORBIDDEN", "f")}, false},
		{"beside a real failure", gqlerror.List{at("BAD_USER_INPUT", "f"), at("INTERNAL_SERVER_ERROR", "f")}, false},
		{"no GraphQL error", errTest3372{}, false},
	}
	for _, c := range cases {
		if got := OnlyErrorCodesAtField(c.err, "f", "BAD_USER_INPUT"); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

type errTest3372 struct{}

func (errTest3372) Error() string { return "plain" }
