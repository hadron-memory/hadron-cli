package cmd

import (
	"fmt"
	"strings"
)

// Shared by reference-wire and existing compatibility fixtures.
func absentReferenceField1554(field string) string {
	return fmt.Sprintf(`{"errors":[{"message":%q,"extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, `Cannot query field "`+field+`" on type "Query".`)
}

// referencePage1766 is one complete page: rows is a comma-separated list of
// item objects (empty for none), total is their count and hasMore is false.
func referencePage1766(field, rows string) string {
	n := 0
	if rows != "" {
		n = strings.Count(rows, `"kind":`)
	}
	return fmt.Sprintf(`{"data":{%q:{"items":[%s],"total":%d,"hasMore":false}}}`, field, rows, n)
}
