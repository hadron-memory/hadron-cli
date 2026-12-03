package output

import "strconv"

// Withheld is what text output prints for an App field the server answered
// null: the field is outside the member projection, so it is withheld from
// this caller (hadron-server#5661, #5952; cor:dmo:050:02). It is never a
// default (0, "", false, [], OFF). --json carries null for the same field.
const Withheld = "withheld"

// OrWithheld renders *p, or Withheld for a nil pointer.
func OrWithheld[T any](p *T, render func(T) string) string {
	if p == nil {
		return Withheld
	}
	return render(*p)
}

// StringOrWithheld renders a nullable string.
func StringOrWithheld(p *string) string {
	return OrWithheld(p, func(s string) string { return s })
}

// IntOrWithheld renders a nullable int.
func IntOrWithheld(p *int) string {
	return OrWithheld(p, strconv.Itoa)
}
