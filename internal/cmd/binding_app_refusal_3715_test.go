package cmd

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3715: the refusal for a failed binding-App lookup follows the TeamAppIdentity query, so it
// may only say that no mutation was sent. Each arm reaches one of the three lookup sites in the
// worker-write resolver: --app, an App the command names, and a target resolved just before the write.
func TestBindingAppLookupFailureSaysNoMutationWasSent3715(t *testing.T) {
	callers := lookupCallers2239()
	for _, c := range []lookupCaller2239{callers[0], callers[1], callers[3]} {
		for _, jsonMode := range []bool{false, true} {
			t.Run(c.name+map[bool]string{false: "/text", true: "/json"}[jsonMode], func(t *testing.T) {
				r := runLookup2239(t, c, lookupInternal2239, jsonMode)
				all := r.stdout + r.stderr
				if r.exit != exitcode.Error || !strings.Contains(all, "cannot confirm the binding's App (") ||
					!strings.Contains(all, "); no mutation was sent") || strings.Contains(all, "nothing was sent") {
					t.Fatalf("want exit 1 saying no mutation was sent: %+v", r)
				}
				assertNoWrite1896(t, r)
				lookups := 0
				for _, call := range r.calls {
					if call.Op == "TeamAppIdentity" {
						lookups++
					}
				}
				if lookups != 1 {
					t.Fatalf("want the one identity query that makes \"nothing\" false, got %+v", r.calls)
				}
			})
		}
	}
}
