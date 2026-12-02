package gqltypes

import "encoding/json"

// AlarmReasons is the `alarmReasons` input of the ticker and Agent ticker-template
// writes (hadron-cli#3582 over hadron-server#5794). It is bound in the queries as
// *AlarmReasons with omitempty, because the field is tri-state on the wire: an
// omitted field keeps the stored value (update) or leaves none (create), a
// non-empty list sets it, and an EMPTY list clears it. A plain []string with
// omitempty drops the empty list, which would make a clear impossible; a pointer
// to this type is omitted only when nil, and always marshals a list, never null.
type AlarmReasons []string

func (a AlarmReasons) MarshalJSON() ([]byte, error) {
	if len(a) == 0 {
		return []byte("null"), nil
	}
	return json.Marshal([]string(a))
}
