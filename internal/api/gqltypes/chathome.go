package gqltypes

import (
	"encoding/json"
	"fmt"
)

// ChatHomeInput is bound rather than generated (cli#3335) because
// updateAgent's defaultChatHome has THREE wire states and genqlient's optional
// pointer has two: omitted preserves, an enum value sets, and an explicit null
// clears (hadron-server schema: "Omitted leaves it; null clears it").
//
// The variable is a *ChatHomeInput with omitempty: a nil pointer is dropped from
// the wire; a non-nil pointer is always sent, and this type decides WHAT: Clear
// marshals as the 4-byte `null`, anything else as the quoted value.
type ChatHomeInput struct {
	// Value is APP_SHARED, PERSONAL or PRIVATE, sent when Clear is false. The CLI
	// validates it before any request; the server stays the judge.
	Value string
	// Clear sends an explicit null (the Agent has no default home).
	Clear bool
}

// MarshalJSON implements the wire form described above.
func (c ChatHomeInput) MarshalJSON() ([]byte, error) {
	if c.Clear {
		return []byte("null"), nil
	}
	switch c.Value {
	case "APP_SHARED", "PERSONAL", "PRIVATE":
		return json.Marshal(c.Value)
	}
	// The zero value is neither a home nor a clear: refuse it rather than send "".
	return nil, fmt.Errorf("ChatHomeInput: %q is not APP_SHARED, PERSONAL or PRIVATE, and Clear is not set", c.Value)
}
