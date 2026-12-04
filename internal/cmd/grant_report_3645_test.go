package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// hadron-cli#3645 (hadron-server#5525 / #6037, cor:acl:140:01): the other
// install doors call their <op>WithGrantReport successor and show its report.
// Pins from Victor's FIT: the successor is used when present; the legacy
// mutation runs ONLY after the framework's unknown-field refusal of the
// successor; an execution error is never retried and never falls back (it
// would double-create); wording never claims "no requests"; skipped reasons
// are rendered (the report is the only copy).

type grantDoor3645 struct {
	name      string
	args      []string
	successor string // operation name
	legacy    string
	field     string // successor mutation field
	ok        string // a successful successor answer, report left as %s
}

const grantReportBody3645 = `{"written":[{"grantId":"g1","requestNodeId":"n1","appId":"app1"}],` +
	`"alreadyPending":[{"grantId":"g2","requestNodeId":"n2","appId":"app1"}],` +
	`"skipped":[{"reason":"ACTION_NOT_REGISTERED","requestNodeId":"n3","appId":"app1"},{"reason":"TERMS_INVALID","requestNodeId":"n4","appId":"app2"}]}`

const emptyGrantReport3645 = `{"written":[],"alreadyPending":[],"skipped":[]}`

func grantDoors3645() []grantDoor3645 {
	app := `{"id":"capp1","urn":"hrn:app:acme.com:support","name":"Support","appType":"AGENT","agentId":"a1","memberCount":1,"createdAt":"2026-01-01T00:00:00Z"}`
	return []grantDoor3645{
		{"app install", []string{"app", "install", "--org", "acme.com", "--agent", "a1", "--name", "Support"},
			"CreateAppWithGrantReport", "CreateApp", "createAppWithGrantReport", `{"app":` + app + `,"grantRequests":%s}`},
		{"agent clone", []string{"agent", "clone", "source", "--to", "org"},
			"CloneAgentWithGrantReport", "CloneAgent", "cloneAgentWithGrantReport", `{"agent":` + agentJSON + `,"grantRequests":%s}`},
		{"agent import publish", []string{"agent", "import", "publish", "parent", "child", "--position", "1"},
			"PublishAgentImportWithGrantReport", "PublishAgentImport", "publishAgentImportWithGrantReport",
			`{"agentImport":{"parentAgentId":"p","importedAgentId":"c","position":1,"required":true,"createdAt":"2026-01-01T00:00:00Z"},"grantRequests":%s}`},
		{"agent subscription add", []string{"agent", "subscription", "add", "--org", "o", "--agent", "a"},
			"SubscribeOrgToAgentWithGrantReport", "SubscribeOrgToAgent", "createAgentOrgGrantWithGrantReport",
			`{"agentOrgGrant":{"agentId":"ag1","orgId":"org1","isActive":true,"createdAt":"2026-01-01T00:00:00Z","activatedAt":null,"expiresAt":null,"revokedAt":null},"grantRequests":%s}`},
	}
}

// legacyBody3645 answers the door's legacy mutation with a valid entity.
func (d grantDoor3645) legacyBody() string {
	body := strings.Replace(d.ok, `,"grantRequests":%s`, "", 1)
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		panic(err)
	}
	for _, v := range m { // the one entity key
		legacyField := map[string]string{
			"CreateApp": "createApp", "CloneAgent": "cloneAgent", "PublishAgentImport": "publishAgentImport", "SubscribeOrgToAgent": "createAgentOrgGrant",
		}[d.legacy]
		return `{"data":{"` + legacyField + `":` + string(v) + `}}`
	}
	panic("no entity")
}

func (d grantDoor3645) successorBody(report string) string {
	return `{"data":{"` + d.field + `":` + strings.Replace(d.ok, "%s", report, 1) + `}}`
}

// run3645 runs the door against a server answering by operation name and
// returns stdout, the exit error, and the operations seen in order.
func (d grantDoor3645) run(t *testing.T, answers map[string]string, jsonOut bool) (string, []string, error) {
	t.Helper()
	var mu sync.Mutex
	var ops []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/capabilities" {
			_, _ = w.Write([]byte(`{"capabilities":[]}`))
			return
		}
		var body struct {
			OperationName string `json:"operationName"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		ops = append(ops, body.OperationName)
		mu.Unlock()
		resp, ok := answers[body.OperationName]
		if !ok {
			t.Errorf("%s: unexpected operation %q", d.name, body.OperationName)
			resp = `{"errors":[{"message":"unexpected"}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	f, out := testFactory(t)
	root := NewRootCmd(f)
	args := append(append([]string{}, d.args...), "--server", srv.URL)
	if jsonOut {
		args = append(args, "--json")
	}
	root.SetArgs(args)
	err := root.Execute()
	mu.Lock()
	defer mu.Unlock()
	return out.String(), append([]string(nil), ops...), err
}

func unknownField3645(field string) string {
	return `{"errors":[{"message":"Cannot query field \"` + field + `\" on type \"Mutation\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
}

// The successor is used when the server has it: one call, the report is
// rendered with every bucket, appId and each skipped reason, in text and --json.
func TestGrantReportSuccessorUsedAndRendered3645(t *testing.T) {
	for _, d := range grantDoors3645() {
		t.Run(d.name, func(t *testing.T) {
			answers := map[string]string{d.successor: d.successorBody(grantReportBody3645)}
			text, ops, err := d.run(t, answers, false)
			if err != nil || len(ops) != 1 || ops[0] != d.successor {
				t.Fatalf("err=%v ops=%v out=%q", err, ops, text)
			}
			for _, want := range []string{
				"grant requests: 1 written, 1 already pending, 2 skipped",
				"written (pending, allows nothing until a person signs it): grant g1 from request node n1 in App app1",
				"already pending: grant g2 from request node n2 in App app1",
				"skipped: ACTION_NOT_REGISTERED", "skipped: TERMS_INVALID", "request node n4",
				"only the Apps you manage",
			} {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in:\n%s", want, text)
				}
			}
			js, _, err := d.run(t, answers, true)
			if err != nil {
				t.Fatal(err)
			}
			var dto map[string]any
			if e := json.Unmarshal([]byte(js), &dto); e != nil {
				t.Fatal(e, js)
			}
			rep, _ := dto["grantRequests"].(map[string]any)
			skipped, _ := rep["skipped"].([]any)
			if dto["grantRequestsStatus"] != "reported" || len(skipped) != 2 {
				t.Fatalf("json = %v", dto)
			}
			first, _ := skipped[0].(map[string]any)
			if first["reason"] != "ACTION_NOT_REGISTERED" || first["requestNodeId"] != "n3" || first["appId"] != "app1" {
				t.Errorf("skipped[0] = %v", first)
			}
		})
	}
}

// An empty report is never worded as "no requests": it covers only the Apps
// the caller manages, so it says what it covers and that it proves nothing.
func TestGrantReportEmptyNeverClaimsNoRequests3645(t *testing.T) {
	for _, d := range grantDoors3645() {
		t.Run(d.name, func(t *testing.T) {
			text, _, err := d.run(t, map[string]string{d.successor: d.successorBody(emptyGrantReport3645)}, false)
			if err != nil {
				t.Fatal(err)
			}
			low := strings.ToLower(text)
			if !strings.Contains(low, "does not mean nothing was written") {
				t.Errorf("an empty report must say it proves nothing:\n%s", text)
			}
			for _, bad := range []string{"no grant requests", "had no", "no requests", "none — "} {
				if strings.Contains(low, bad) {
					t.Errorf("empty report reads as %q:\n%s", bad, text)
				}
			}
		})
	}
}

// The legacy mutation runs only after the framework's unknown-field refusal
// of the successor, and says so: one line in text, a status in --json.
func TestGrantReportFallbackOnUnknownOperationOnly3645(t *testing.T) {
	for _, d := range grantDoors3645() {
		t.Run(d.name, func(t *testing.T) {
			answers := map[string]string{d.successor: unknownField3645(d.field), d.legacy: d.legacyBody()}
			text, ops, err := d.run(t, answers, false)
			if err != nil || strings.Join(ops, ",") != d.successor+","+d.legacy {
				t.Fatalf("err=%v ops=%v out=%q", err, ops, text)
			}
			if !strings.Contains(text, "grant requests: no report from this server") || strings.Contains(strings.ToLower(text), "no grant requests") {
				t.Errorf("fallback wording:\n%s", text)
			}
			js, _, err := d.run(t, answers, true)
			if err != nil {
				t.Fatal(err)
			}
			var dto map[string]any
			_ = json.Unmarshal([]byte(js), &dto)
			if _, has := dto["grantRequests"]; has || dto["grantRequestsStatus"] != "unavailable" {
				t.Errorf("json = %v", dto)
			}
		})
	}
}

// A server older than the successor often lacks the report's newer pieces too
// (appId, the report types), and the framework answers the whole document in one
// validation envelope: that is still the one unknown-field refusal, so the
// legacy mutation runs (blind F1 at 67f0cce1). The successor field must be among
// the rejections; appId alone, or an unlisted field beside it, is not that.
func TestGrantReportFallbackOnMultiErrorValidationEnvelope3645(t *testing.T) {
	for _, d := range grantDoors3645() {
		field := `{"message":"Cannot query field \"` + d.field + `\" on type \"Mutation\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`
		appID := `{"message":"Cannot query field \"appId\" on type \"InstallGrantWritten\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`
		typ := `{"message":"Unknown type \"InstallGrantRequestsReport\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`
		other := `{"message":"Cannot query field \"somethingElse\" on type \"Mutation\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`
		wrap := func(errs ...string) string { return `{"errors":[` + strings.Join(errs, ",") + `]}` }
		for name, tc := range map[string]struct {
			resp     string
			fallback bool
		}{
			"field and appId":          {wrap(field, appID, appID), true},
			"field, appId and type":    {wrap(typ, field, appID), true},
			"appId without the field":  {wrap(appID), false},
			"unlisted field beside it": {wrap(field, other), false},
		} {
			t.Run(d.name+"/"+name, func(t *testing.T) {
				_, ops, err := d.run(t, map[string]string{d.successor: tc.resp, d.legacy: d.legacyBody()}, false)
				if tc.fallback {
					if err != nil || strings.Join(ops, ",") != d.successor+","+d.legacy {
						t.Fatalf("err=%v ops=%v", err, ops)
					}
					return
				}
				if err == nil || len(ops) != 1 {
					t.Fatalf("err=%v ops=%v, want the failure and one call", err, ops)
				}
			})
		}
	}
}

// After any other failure of the successor there is NO fallback and no retry:
// the write may have committed, so a second one would duplicate it. The mutant
// that retries (or falls back on a quoted name, a mixed envelope or a typed
// refusal) fails here: exactly one call, the legacy operation never reached.
func TestGrantReportNoFallbackAfterExecutionError3645(t *testing.T) {
	for _, d := range grantDoors3645() {
		cases := map[string]string{
			"typed refusal":                      `{"errors":[{"message":"refused","extensions":{"code":"FORBIDDEN"}}],"data":null}`,
			"internal error":                     `{"errors":[{"message":"boom","path":["` + d.field + `"],"extensions":{"code":"INTERNAL_SERVER_ERROR"}}],"data":null}`,
			"name only quoted":                   `{"errors":[{"message":"Cannot query field \"other\" on type \"Mutation\". Did you mean \"` + d.field + `\"?","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`,
			"mixed envelope":                     `{"errors":[{"message":"Cannot query field \"` + d.field + `\" on type \"Mutation\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},{"message":"refused","extensions":{"code":"FORBIDDEN"}}]}`,
			"validation-coded error with a path": `{"errors":[{"message":"Cannot query field \"` + d.field + `\" on type \"Mutation\".","path":["` + d.field + `"],"extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`,
			"no code":                            `{"errors":[{"message":"Cannot query field \"` + d.field + `\" on type \"Mutation\"."}]}`,
		}
		for name, resp := range cases {
			t.Run(d.name+"/"+name, func(t *testing.T) {
				answers := map[string]string{d.successor: resp, d.legacy: d.legacyBody()}
				_, ops, err := d.run(t, answers, false)
				if err == nil {
					t.Fatal("the failure must be returned")
				}
				if len(ops) != 1 || ops[0] != d.successor {
					t.Fatalf("ops = %v, want the successor once and nothing else", ops)
				}
			})
		}
	}
}

// A successor that answers without its non-null report is a contract break,
// not an empty report: the committed write is still shown, flagged.
func TestGrantReportMissingReportIsFlagged3645(t *testing.T) {
	for _, d := range grantDoors3645() {
		t.Run(d.name, func(t *testing.T) {
			resp := `{"data":{"` + d.field + `":` + strings.Replace(d.ok, `"grantRequests":%s`, `"grantRequests":null`, 1) + `}}`
			text, ops, err := d.run(t, map[string]string{d.successor: resp}, false)
			if err != nil || len(ops) != 1 || !strings.Contains(text, "sent no report") {
				t.Fatalf("err=%v ops=%v out=%q", err, ops, text)
			}
		})
	}
}

// A skip reason this CLI does not know (a newer server) still renders, passed
// through and flagged: the write already committed, so it must not turn into a
// failed exit that invites a duplicating retry.
func TestGrantReportUnknownSkipReasonRendersAfterCommit3645(t *testing.T) {
	d := grantDoors3645()[0]
	report := `{"written":[],"alreadyPending":[],"skipped":[{"reason":"FUTURE_REASON","requestNodeId":"n9","appId":"app1"}]}`
	text, _, err := d.run(t, map[string]string{d.successor: d.successorBody(report)}, false)
	if err != nil || !strings.Contains(text, "skipped: FUTURE_REASON") || !strings.Contains(text, "does not know") {
		t.Fatalf("err=%v out=%q", err, text)
	}
}
