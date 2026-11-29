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
// app_chatbot_ai_config_1913_test); this pins the ai-config operations, whose
// variable stays $id while the ARGUMENT it feeds is now `ref`, and the old names across
// every renamed operation.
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
	newArg := regexp.MustCompile(`(?:test|update|delete)AiServiceConfig\(\s*ref:\s*\$id\b`)
	oldArg := regexp.MustCompile(`(?:test|update|delete)AiServiceConfig\(\s*id:`)
	for name, doc := range docs {
		if !newArg.MatchString(doc) {
			t.Errorf("%s must pass the config as `ref: $id`, got:\n%s", name, doc)
		}
		if oldArg.MatchString(doc) {
			t.Errorf("%s still passes the retired `id:` argument:\n%s", name, doc)
		}
	}
}
