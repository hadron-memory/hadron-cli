package cmd

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
)

// hadron-cli#3564 (hadron-server#5769, cor:agt:060:05): agent create and update
// set Agent.openTaskLimit and agent get shows it. The field is selected and sent
// ONLY by documents of its own (the split-selection rule), so a server older than
// #5769 keeps every other agent call working. The CLI adds no range check: the
// server's BAD_USER_INPUT is the refusal.

func agentWithLimit3564(limit string) string {
	return strings.Replace(agentJSON, `"usesTasks":true,`, `"usesTasks":true,"openTaskLimit":`+limit+`,`, 1)
}

// Kills: flag dropped on create, flag dropped on update.
func TestAgentCreateUpdateSetTheOpenTaskLimit3564(t *testing.T) {
	for name, tc := range map[string]struct {
		op, field string
		argv      []string
	}{
		"create": {"CreateAgentWithOpenTaskLimit", "createAgent", []string{"agent", "create", "--name", "Engineer", "--open-task-limit", "3"}},
		"update": {"UpdateAgentWithOpenTaskLimit", "updateAgent", []string{"agent", "update", "agt1", "--open-task-limit", "3"}},
	} {
		t.Run(name, func(t *testing.T) {
			calls, out, err := runTeamTask(t, map[string]string{tc.op: `{"data":{"` + tc.field + `":` + agentWithLimit3564("3") + `}}`}, tc.argv...)
			if err != nil {
				t.Fatal(err)
			}
			c := findCall(t, calls, tc.op)
			if c.Vars["openTaskLimit"] != float64(3) {
				t.Fatalf("openTaskLimit on the wire: %s", c.RawVars)
			}
			if !strings.Contains(out, "  open task limit: 3\n") {
				t.Fatalf("the receipt must show the returned limit:\n%s", out)
			}
			_, jout, err := runTeamTask(t, map[string]string{tc.op: `{"data":{"` + tc.field + `":` + agentWithLimit3564("3") + `}}`}, append(tc.argv, "--json")...)
			if err != nil || !strings.Contains(jout, `"openTaskLimit": 3`) {
				t.Fatalf("--json receipt: %v\n%s", err, jout)
			}
		})
	}
}

// Kills: default sent on omit. A write without the flag is the old document and
// carries no openTaskLimit variable; an explicit 0 is sent as 0, never dropped.
func TestAgentWritesWithoutTheLimitFlagSendNoLimit3564(t *testing.T) {
	for name, tc := range map[string]struct {
		op, field string
		argv      []string
	}{
		"create": {"CreateAgent", "createAgent", []string{"agent", "create", "--name", "Engineer"}},
		"update": {"UpdateAgent", "updateAgent", []string{"agent", "update", "agt1", "--name", "Renamed"}},
	} {
		t.Run(name, func(t *testing.T) {
			calls, out, err := runTeamTask(t, map[string]string{tc.op: `{"data":{"` + tc.field + `":` + agentJSON + `}}`}, tc.argv...)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(findCall(t, calls, tc.op).RawVars), "openTaskLimit") || strings.Contains(out, "open task limit") {
				t.Fatalf("no limit flag: nothing about the limit:\n%s", out)
			}
		})
	}
}

func TestAgentExplicitZeroLimitIsSentAndTheServerRefuses3564(t *testing.T) {
	for name, argv := range map[string][]string{
		"create": {"agent", "create", "--name", "Engineer", "--open-task-limit", "0"},
		"update": {"agent", "update", "agt1", "--open-task-limit", "0"},
	} {
		t.Run(name, func(t *testing.T) {
			op := map[string]string{"create": "CreateAgentWithOpenTaskLimit", "update": "UpdateAgentWithOpenTaskLimit"}[name]
			calls, _, err := runTeamTask(t, map[string]string{op: `{"errors":[{"message":"openTaskLimit must be a whole number from 1 to 100","extensions":{"code":"BAD_USER_INPUT"}}]}`}, argv...)
			if err == nil || !strings.Contains(err.Error(), "openTaskLimit must be a whole number from 1 to 100") {
				t.Fatalf("the server's refusal text must reach the user: %v", err)
			}
			if v, ok := findCall(t, calls, op).Vars["openTaskLimit"]; !ok || v != float64(0) {
				t.Fatalf("0 must be sent as 0, not dropped as unset: %v", v)
			}
		})
	}
}

// The limit rides with the other optional fields in the same document.
func TestAgentOpenTaskLimitCombinesWithTheOtherOptionalFields3564(t *testing.T) {
	body := strings.Replace(agentWithLimit3564("7"), `"usesTasks":true,`, `"usesTasks":true,"lifecycle":"LONG_LIVED","contextCap":9000,`, 1)
	calls, out, err := runTeamTask(t, map[string]string{"UpdateAgentWithOpenTaskLimit": `{"data":{"updateAgent":` + body + `}}`},
		"agent", "update", "agt1", "--open-task-limit", "7", "--lifecycle", "LONG_LIVED", "--context-cap", "9000")
	if err != nil {
		t.Fatal(err)
	}
	c := findCall(t, calls, "UpdateAgentWithOpenTaskLimit")
	if c.Vars["openTaskLimit"] != float64(7) || c.Vars["lifecycle"] != "LONG_LIVED" || c.Vars["contextCap"] != float64(9000) {
		t.Fatalf("all three must be sent: %s", c.RawVars)
	}
	if !strings.Contains(out, "  open task limit: 7\n") || !strings.Contains(out, "  lifecycle: LONG_LIVED\n") || !strings.Contains(out, "  context cap: 9000 tokens\n") {
		t.Fatalf("receipt:\n%s", out)
	}
	calls, _, err = runTeamTask(t, map[string]string{"CreateAgentWithOpenTaskLimit": `{"data":{"createAgent":` + agentWithLimit3564("7") + `}}`},
		"agent", "create", "--name", "Engineer", "--slug", "eng", "--open-task-limit", "7")
	if err != nil {
		t.Fatal(err)
	}
	if c := findCall(t, calls, "CreateAgentWithOpenTaskLimit"); c.Vars["slug"] != "eng" || c.Vars["openTaskLimit"] != float64(7) {
		t.Fatalf("slug and limit together: %s", c.RawVars)
	}
}

// Kills: field missing from get (text and --json); an older server keeps get working.
func TestAgentGetShowsTheOpenTaskLimit3564(t *testing.T) {
	for name, tc := range map[string]struct {
		resp, text, json string
	}{
		"set": {`{"data":{"agent":{"id":"agt1","openTaskLimit":4}}}`, "  open task limit: 4\n", `"openTaskLimit": 4`},
		"old server": {`{"errors":[{"message":"Cannot query field \"openTaskLimit\" on type \"Agent\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`,
			"  open task limit: unknown (server before #5769)\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := map[string]string{"GetAgent": `{"data":{"agent":` + agentJSON + `}}`, "GetAgentLifecycle": `{"data":{"agent":{"id":"agt1","lifecycle":"LONG_LIVED"}}}`,
				"GetAgentContextCap": `{"data":{"agent":{"id":"agt1","contextCap":null}}}`, "GetAgentOpenTaskLimit": tc.resp}
			_, out, err := runTeamTask(t, r, "agent", "get", "agt1")
			if err != nil || !strings.Contains(out, tc.text) {
				t.Fatalf("%v\n%s", err, out)
			}
			_, out, err = runTeamTask(t, r, "agent", "get", "agt1", "--json")
			if err != nil {
				t.Fatal(err)
			}
			if tc.json == "" {
				if strings.Contains(out, "openTaskLimit") {
					t.Fatalf("an older server's get carries no openTaskLimit key:\n%s", out)
				}
			} else if !strings.Contains(out, tc.json) {
				t.Fatalf("--json:\n%s", out)
			}
		})
	}
}

func TestAgentGetOpenTaskLimitOtherRefusalsSurface3564(t *testing.T) {
	r := map[string]string{"GetAgent": `{"data":{"agent":` + agentJSON + `}}`, "GetAgentLifecycle": `{"data":{"agent":{"id":"agt1","lifecycle":"LONG_LIVED"}}}`,
		"GetAgentContextCap":    `{"data":{"agent":{"id":"agt1","contextCap":null}}}`,
		"GetAgentOpenTaskLimit": `{"errors":[{"message":"no.","extensions":{"code":"FORBIDDEN"}}]}`}
	if _, _, err := runTeamTask(t, r, "agent", "get", "agt1"); err == nil {
		t.Fatal("a refusal other than the unknown field must surface")
	}
}

// Split selection: no document an older server must keep answering selects the field.
func TestNoSharedAgentDocumentSelectsTheOpenTaskLimit3564(t *testing.T) {
	for name, q := range map[string]string{
		"GetAgent":                  gen.GetAgent_Operation,
		"CreateAgent":               gen.CreateAgent_Operation,
		"UpdateAgent":               gen.UpdateAgent_Operation,
		"CreateAgentWithLifecycle":  gen.CreateAgentWithLifecycle_Operation,
		"UpdateAgentWithLifecycle":  gen.UpdateAgentWithLifecycle_Operation,
		"CreateAgentWithContextCap": gen.CreateAgentWithContextCap_Operation,
		"UpdateAgentWithContextCap": gen.UpdateAgentWithContextCap_Operation,
		"CreateAgentSlug":           gen.CreateAgentSlug_Operation,
		"GetAgentLifecycle":         gen.GetAgentLifecycle_Operation,
	} {
		if strings.Contains(q, "openTaskLimit") {
			t.Errorf("%s mentions openTaskLimit; a server older than #5769 would reject it", name)
		}
	}
}
