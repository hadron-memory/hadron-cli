package cmd

import (
	"fmt"
	"strings"
)

// Shared by reference-wire and existing compatibility fixtures.
func absentReferenceField1554(field string) string {
	return fmt.Sprintf(`{"errors":[{"message":%q,"extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, `Cannot query field "`+field+`" on type "Query".`)
}

// referencePage1766 is one complete page of the given item objects: total is
// their count and hasMore is false.
func referencePage1766(field string, items ...string) string {
	return fmt.Sprintf(`{"data":{%q:{"items":[%s],"total":%d,"hasMore":false}}}`, field, strings.Join(items, ","), len(items))
}
