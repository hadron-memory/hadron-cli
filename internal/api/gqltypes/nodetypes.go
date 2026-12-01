package gqltypes

// NodeTypeList preserves omission versus an explicitly empty list. A nil
// pointer is omitted; a pointer to [] sends [], leaving validation to the
// server. genqlient's default []string with omitempty drops both (cli#1528).
type NodeTypeList = *[]string

// LocList is NodeFilter.locs with the same presence rule: nil is omitted, and a
// pointer to [] sends [] for the server to refuse. A null would mean "no
// filter" and list everything (cli#3542).
type LocList = *[]string
