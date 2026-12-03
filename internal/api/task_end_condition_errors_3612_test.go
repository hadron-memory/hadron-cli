package api

import (
	"reflect"
	"testing"

	"github.com/vektah/gqlparser/v2/gqlerror"
)

func unmetErr3612(conditions any) error {
	ext := map[string]any{"code": TaskEndConditionUnmet}
	if conditions != nil {
		ext["conditions"] = conditions
	}
	return gqlerror.List{&gqlerror.Error{Message: "no", Extensions: ext}}
}

func TestUnmetEndConditions3612(t *testing.T) {
	for name, tc := range map[string]struct {
		in   any
		want []string
	}{
		"both":                {[]any{"SEATS_STARTED", "PR_FROZEN"}, []string{"SEATS_STARTED", "PR_FROZEN"}},
		"absent":              {nil, []string{}},
		"not a list":          {"PR_FROZEN", []string{}},
		"drops non-names":     {[]any{"PR_FROZEN", 3, "free text with spaces", "evil\x1b[31m", "lower", ""}, []string{"PR_FROZEN"}},
		"a future enum value": {[]any{"NEW_CONDITION"}, []string{"NEW_CONDITION"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := UnmetEndConditions(unmetErr3612(tc.in))
			if !ok || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v ok=%v, want %#v", got, ok, tc.want)
			}
		})
	}
	other := gqlerror.List{&gqlerror.Error{Message: "x", Extensions: map[string]any{"code": "TASK_ENDED", "conditions": []any{"PR_FROZEN"}}}}
	if got, ok := UnmetEndConditions(other); ok || got != nil {
		t.Fatalf("another code is not this refusal: %v %v", got, ok)
	}
	if d := EndConditionDetails(other); d != nil {
		t.Fatalf("details for another code: %v", d)
	}
	d := EndConditionDetails(unmetErr3612([]any{"PR_FROZEN"}))
	if d["code"] != TaskEndConditionUnmet || !reflect.DeepEqual(d["conditions"], []string{"PR_FROZEN"}) || len(d) != 2 {
		t.Fatalf("details %v", d)
	}
}
