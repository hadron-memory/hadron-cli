package cmd

import (
	"regexp"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
)

// cli#3388 (hadron-server#5280, SDL 0.68.0, no alias): the server renamed the id-shaped
// arguments to ref-shaped ones. Every document this CLI sends must use the new argument
// names, or it fails validation against a 0.68.0 server. The variable names of the
// question, recovery and chatbot operations mirror their arguments and are pinned by the
// command tests next door (question_cmd_test, node_recovery_graph_edge_1238_test,
// app_chatbot_ai_config_1913_test), which assert the variable names on the wire. THIS test
// pins only the seven ai-config operations, whose variable stays $id (the Go parameter is
// still id) while the ARGUMENT it feeds is now `ref`: a permanent, deliberate mismatch that
// keeps every caller and test unchanged. The guarantee that EVERY operation validates
// against the snapshot is not a Go test: genqlient checks each document against
// schema/schema.graphql at `make generate`, and CI fails when generated.go drifts.
func TestOperationsUseTheRenamedRefArguments3388(t *testing.T) {
	docs := map[string]string{
		"TestAiServiceConfig":               gen.TestAiServiceConfig_Operation,
		"TestAiServiceConfigWithChatProbe":  gen.TestAiServiceConfigWithChatProbe_Operation,
		"UpdateAiServiceConfig":             gen.UpdateAiServiceConfig_Operation,
		"UpdateAiServiceConfigWithApiStyle": gen.UpdateAiServiceConfigWithApiStyle_Operation,
		"ClearAiServiceConfigApiStyle":      gen.ClearAiServiceConfigApiStyle_Operation,
		"UpdateAiServiceConfigWithEndpoint": gen.UpdateAiServiceConfigWithEndpoint_Operation,
		"DeleteAiServiceConfig":             gen.DeleteAiServiceConfig_Operation,
	}
	// The argument list is read whole, so the order of the arguments does not matter.
	call := regexp.MustCompile(`(?:test|update|delete)AiServiceConfig\(([^)]*)\)`)
	newArg := regexp.MustCompile(`(?:^|[\s,])ref:\s*\$id\b`)
	oldArg := regexp.MustCompile(`(?:^|[\s,])id:`)
	for name, doc := range docs {
		m := call.FindStringSubmatch(doc)
		if m == nil {
			t.Errorf("%s: no test/update/delete AiServiceConfig call found in:\n%s", name, doc)
			continue
		}
		if !newArg.MatchString(m[1]) {
			t.Errorf("%s must pass the config as `ref: $id`, got arguments %q", name, m[1])
		}
		if oldArg.MatchString(m[1]) {
			t.Errorf("%s still passes the retired `id:` argument: %q", name, m[1])
		}
	}
}
