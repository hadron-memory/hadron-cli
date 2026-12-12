package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/auth/store"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/config"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// fakeGraphQL routes by operationName and asserts the Bearer header.
func fakeGraphQL(t *testing.T, responses map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GET /capabilities (cli#878 part 3's gate, hadron-server#1925) is
		// unauthenticated REST beside the GraphQL surface: answer it as a
		// server with every switch OFF, so command fakes behave like the
		// honest default (and older servers' 404 reads the same).
		if r.Method == http.MethodGet && r.URL.Path == "/capabilities" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"capabilities":[]}`))
			return
		}
		if got := r.Header.Get("Authorization"); !strings.HasPrefix(got, "Bearer ") {
			t.Errorf("missing Bearer auth header, got %q", got)
		}
		var body struct {
			OperationName string          `json:"operationName"`
			Variables     json.RawMessage `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		body.OperationName = legacyChatReadOperation(body.OperationName)
		var reshape func(string) string
		body.OperationName, reshape = grantReportAsLegacy(body.OperationName, func(op string) bool { _, ok := responses[op]; return ok })
		resp, ok := responses[body.OperationName]
		if !ok && body.OperationName == "NodeBatchContent" {
			resp, ok = responses["NodeBatch"]
		}
		if !ok {
			resp, ok = workerFromStaff(responses, body.OperationName, body.Variables)
		}
		if !ok {
			if body.OperationName == "TeamChatReadHead" || body.OperationName == "TeamChatReadMetadata" {
				resp, ok = teamReadHeadFixture(responses["TeamChatMessages"]), true
			} else {
				resp, ok = unstubbedDefault(body.OperationName)
			}
		}
		if !ok {
			t.Errorf("unexpected operation %q", body.OperationName)
			resp = `{"errors":[{"message":"unexpected operation"}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reshape(translateFindNodes(body.OperationName, pageBeyondFirst(body.OperationName, body.Variables, resp)))))
	}))
	t.Cleanup(server.Close)
	return server
}

// workerFromStaff answers an UNSTUBBED single-worker read from the test's own
// Workers fixture, the way a real server serves one worker the list shows:
// GetWorker by id; GetWorkerInApp / GetWorkerIdInApp (worker(appRef:, ref:),
// cli#1459) by id or by NAME, case-insensitively, refusing WORKER_NOT_FOUND
// for a name the fixture does not list, as the server's name form does.
//
// Name resolution reads ONE worker this way instead of paging the staff. A
// test that stubs only the staff list describes that worker already; without
// this every such fixture would need a hand-kept copy of it. An explicit stub
// of the read still wins, and GetWorker for an id the fixture does not list
// stays unanswered (the caller's not-found path).
func workerFromStaff(responses map[string]string, op string, vars json.RawMessage) (string, bool) {
	staff, ok := responses["Workers"]
	byName := op == "GetWorkerInApp" || op == "GetWorkerIdInApp"
	if !ok || (op != "GetWorker" && !byName) {
		return "", false
	}
	var v struct {
		Ref string `json:"ref"`
	}
	var list struct {
		Data struct {
			Workers struct {
				Items []json.RawMessage `json:"items"`
			} `json:"workers"`
		} `json:"data"`
	}
	if json.Unmarshal(vars, &v) != nil || json.Unmarshal([]byte(staff), &list) != nil {
		return "", false
	}
	for _, item := range list.Data.Workers.Items {
		var w struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if json.Unmarshal(item, &w) != nil {
			continue
		}
		if w.ID == v.Ref || (byName && strings.EqualFold(w.Name, strings.TrimSpace(v.Ref))) {
			return `{"data":{"worker":` + string(item) + `}}`, true
		}
	}
	if byName {
		return `{"errors":[{"message":"Worker not found.","extensions":{"code":"WORKER_NOT_FOUND"}}]}`, true
	}
	return "", false
}

// pageBeyondFirst models a real server for a STATIC list fixture: the fixture is
// the whole list, so any request past offset 0 is an empty page. Without it a
// fixture returned for every offset looks like a server that ignores the offset,
// which the drains (rightly) refuse as a non-advancing list (cli#967).
func pageBeyondFirst(op string, vars json.RawMessage, resp string) string {
	switch op {
	case "FindNodes", "ChatMessages", "SpecPlaceholderScan":
	default:
		return resp
	}
	var v struct {
		Offset *int `json:"offset"`
	}
	if json.Unmarshal(vars, &v) != nil || v.Offset == nil || *v.Offset <= 0 {
		return resp
	}
	return `{"data":{"findNodes":{"total":null,"degraded":null,"reason":null,"hits":[]}}}`
}

// unstubbedDefault answers the few operations a command sends only as an
// OPTIONAL read, when a test did not stub them: with exactly what a server
// that predates the field returns. So a test that does not care about the
// optional read models an older server (and keeps the compatibility path
// exercised everywhere), while a test that does care stubs the modern answer.
// Anything else unstubbed is still an error.
func unstubbedDefault(op string) (string, bool) {
	switch op {
	case "GetAppSelfJoin":
		return `{"data":{"app":{"selfJoin":null}}}`, true
	// C9 optional side read: an unstubbed legacy server has no S3 lifecycle.
	// Modern lifecycle tests supply their explicit response.
	case "GetAgentLifecycle":
		return missingFieldJSON("lifecycle"), true
	// #3127: `spec lint` asks the server for its two content checks. Unstubbed,
	// the stub returns an empty batch (a simplification: a real server returns
	// every ref in nodes or unavailable), so the existing lint tests keep their
	// reports; the tests of those checks stub SpecLintBatch themselves.
	case "SpecLintBatch":
		return `{"data":{"nodeBatch":{"truncated":false,"omitted":[],"unavailable":[],"nodes":[]}}}`, true
	// #2162: an unstubbed legacy server has no Agent.contextCap (#4258).
	case "GetAgentContextCap":
		return missingFieldJSON("contextCap"), true
	// #3564: an unstubbed legacy server has no Agent.openTaskLimit (#5769).
	case "GetAgentOpenTaskLimit":
		return missingFieldJSON("openTaskLimit"), true
	// cli#1655 defaults model ONLY the synthetic exact missing-capability
	// policy. They are not a stock pre-2708 provider (its missing
	// installMethod/importer produce mixed errors). Modern preview/provenance
	// tests must explicitly stub the modern operations.
	case "AppAgentEffectiveRoster":
		return `{"errors":[{"message":"Cannot query field \"bootPromptServe\" on type \"AppAgent\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "GetWorkerBootPromptServe":
		return `{"errors":[{"message":"Cannot query field \"bootPromptServe\" on type \"Worker\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	// #914's ended-binding notice: every call through a session binding
	// asks once whether the session ended. Answered as OPEN, so existing
	// tests see no notice; the notice's own tests stub an ended session.
	// cli#1912: a spec dry run asks who the caller is before it consults
	// effectiveAccess. Answered as a credential that resolves to no user, for
	// which the check is skipped, so existing dry-run tests are unchanged; the
	// write-access tests stub both operations.
	case "AuthContext":
		return `{"data":{"authContext":null}}`, true
	case "GetBoundSessionEnd":
		return `{"data":{"session":{"id":"s-new","endedAt":null,"endReason":null}}}`, true
	case "NodeCommentSummaries":
		return missingFieldJSON("commentSummary"), true
	// cli#1720: `session end --handoff` reads the saved handoff's URN back.
	// Answered as a server without Worker.continuity, which is today's output,
	// so existing end tests are unchanged; the read-back's own tests stub it.
	case "GetWorkerHandoffReadBack":
		return missingFieldJSON("continuity"), true
	// `team chat read`'s best-effort server-side mark after delivery (#1353):
	// answered as a server OUTSIDE the team-attention pilot, where the mark
	// is refused and silently skipped. Tests of the mark stub both.
	case "ChannelReadState":
		return `{"data":{"channelReadState":null}}`, true
	case "TeamDefaultChannel":
		return `{"data":{"app":{"id":"capp100000000000000000000","defaultChannel":{"id":"ch1"}}}}`, true
	// cli#2858: `session log`'s unread advisory reads the bound worker's server read
	// cursor. Answered as a worker with no cursor row, which the advisory reports as
	// "cannot read your position" (stderr only), so every other session-log test is
	// unchanged; the advisory's own tests stub the cursor.
	case "CheckChatCursor":
		return `{"data":{"channelReadState":null}}`, true
	case "MarkOwnTeamChatRead":
		return `{"errors":[{"message":"Team attention is not enabled for this operator and App.","extensions":{"code":"FEATURE_NOT_AVAILABLE"}}]}`, true
	case "NodeLiveRevisions":
		// `node get`'s Node.revision read (#715, hadron-server#1339).
		return `{"errors":[{"message":"Cannot query field \"revision\" on type \"Node\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "SpecMemory":
		// The spec reads' memory-exists probe (#799).
		return memoryExistsJSON, true
	case "SpecPlaceholderScan":
		// Answered as a server that predates the placeholder marker, so tests
		// that are not about placeholders see no marks and no reference report.
		// Tests of either stub it.
		return `{"errors":[{"message":"Cannot query field \"isPlaceholder\" on type \"Node\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "SearchReplaceInSpecNodes":
		// Likewise a server without the spec replace door.
		return `{"errors":[{"message":"Cannot query field \"searchReplaceInSpecNodes\" on type \"Mutation\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "GetWorkerRetireAdvisory":
		// `team worker retire`'s advisory read (cli#494), answered as a server
		// that predates Worker.continuity: the advisory degrades to
		// "unavailable" and the retirement proceeds, so every existing retire
		// test keeps its meaning. The advisory's own tests stub the modern answer.
		return `{"errors":[{"message":"Cannot query field \"continuity\" on type \"Worker\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "GetWorkerProfile":
		// Default to a modern server withholding the profile values. The explicit
		// compatibility tests exercise the older-server fallback.
		return `{"data":{"worker":{"appName":null,"ownerName":null,"appUrn":null,"agent":null}}}`, true
	case "GetWorkerTerminal":
		// `team worker get`'s separate terminal-report read (#1375). An older
		// server does not know Worker.terminal; the ordinary lookup must work.
		return `{"errors":[{"message":"Cannot query field \"terminal\" on type \"Worker\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "GetWorkerAvailability":
		// `team worker get`'s separate availability-provenance read (cli#1911).
		// An older server does not know Worker.availability; the ordinary lookup
		// must work and shows no availability line.
		return `{"errors":[{"message":"Cannot query field \"availability\" on type \"Worker\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "GetWorkerRendered":
		// `team worker get`'s separate rendered signature/trailer read
		// (cli#1525). An older server does not know Worker.renderedSignature;
		// the ordinary lookup must work and shows no rendered lines.
		return `{"errors":[{"message":"Cannot query field \"renderedSignature\" on type \"Worker\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "GetWorkerSignatureLint", "GetWorkerPromptLint", "WorkerServedPromptLint", "RunServedPromptLint", "SessionServedPromptsLint", "SessionServedPromptLintAt", "ChatServedPromptsLint", "ChatServedPromptLintAt":
		// `team worker get`'s advisory lint reads (cli#2007), answered as a server
		// that predates Worker.signatureLint / promptLintWarnings: the lint is
		// unavailable and the ordinary read is unaffected. Their own tests stub
		// the modern answers.
		return `{"errors":[{"message":"Cannot query field \"signatureLint\" on type \"Worker\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "GetWorkerModelGroups":
		// `team worker get`'s separate model-group read (cli#1485 S3): answered
		// as a real [] so existing worker-get tests see no group line. It has no
		// old-server fallback, so a default error here would fail every one.
		return `{"data":{"worker":{"modelGroups":[]}}}`, true
	case "GetWorkerContinuity":
		// `session start`'s separate handoff read (#790). An older server
		// does not know Worker.continuity; ordinary binds must still work.
		return `{"errors":[{"message":"Cannot query field \"continuity\" on type \"Worker\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "GetBoundSessionLiveness":
		// The optional #791 read against a server predating Session.isLive.
		return `{"errors":[{"message":"Cannot query field \"isLive\" on type \"Session\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "NodeLiveRevisionsStamped", "NodeRevisionsStamped", "NodeRevisionsStampedPage", "NodeRevisionStamped":
		// cli#752's stamped reads, answered as a server that predates the
		// stamps (hadron-server#1326): each falls back to its plain read, so
		// every test that doesn't stub them exercises the fallback.
		return `{"errors":[{"message":"Cannot query field \"authorship\" on type \"Node\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "NodeLiveRevisionsApproved":
		// cli#802's optional status probe against a server that predates
		// hadron-server#1591. The revision and stamp fallbacks still run.
		return `{"errors":[{"message":"Cannot query field \"approvalStatus\" on type \"Node\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "NodeLiveRevisionsContentChecked":
		return `{"errors":[{"message":"Cannot query field \"authorCheck\" on type \"NodeContentValidationReport\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "NodeLiveRevisionsMinted":
		return `{"errors":[{"message":"Cannot query field \"mintStatus\" on type \"Node\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	case "MintMemoryNodes":
		return `{"errors":[{"message":"Cannot query field \"mintMemoryNodes\" on type \"Mutation\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`, true
	}
	return "", false
}

// translateFindNodes lets the many spec/node fakes keep their readable legacy
// `{"data":{"nodes":[...]}}` (and `{"data":{"nodeSearch":{…}}}`) response
// literals now that the CLI queries the unified `findNodes` field: it rewraps a
// legacy body into the findNodes hit envelope (each node under `hits[].node`,
// plus total/degraded/reason) that the client decodes. A body already in
// findNodes shape, an error body, or any non-FindNodes op passes through
// untouched.
func translateFindNodes(op, resp string) string {
	if op != "FindNodes" {
		return resp
	}
	// Decide by JSON structure, not a substring probe: a node field could
	// legitimately contain the text "findNodes", which would fool a naive
	// contains-check into skipping translation.
	var parsed struct {
		Errors json.RawMessage `json:"errors"`
		Data   struct {
			FindNodes  json.RawMessage   `json:"findNodes"`
			Nodes      []json.RawMessage `json:"nodes"`
			NodeSearch *struct {
				Degraded json.RawMessage   `json:"degraded"`
				Reason   json.RawMessage   `json:"reason"`
				Nodes    []json.RawMessage `json:"nodes"`
			} `json:"nodeSearch"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(resp), &parsed); err != nil {
		return resp
	}
	// Already a findNodes envelope, or an error body — pass through untouched.
	if len(parsed.Errors) > 0 || len(parsed.Data.FindNodes) > 0 {
		return resp
	}
	nodes := parsed.Data.Nodes
	degraded, reason := "null", "null"
	if ns := parsed.Data.NodeSearch; ns != nil {
		nodes = ns.Nodes
		if len(ns.Degraded) > 0 {
			degraded = string(ns.Degraded)
		}
		if len(ns.Reason) > 0 {
			reason = string(ns.Reason)
		}
	}
	hits := make([]string, len(nodes))
	for i, n := range nodes {
		hits[i] = `{"score":null,"node":` + string(n) + `}`
	}
	return fmt.Sprintf(`{"data":{"findNodes":{"total":%d,"degraded":%s,"reason":%s,"hits":[%s]}}}`,
		len(hits), degraded, reason, strings.Join(hits, ","))
}

type memStore map[string]string

func (memStore) Name() string { return "memory" }
func (m memStore) Get(host string) (string, error) {
	token, ok := m[host]
	if !ok {
		return "", store.ErrNotFound
	}
	return token, nil
}
func (m memStore) Set(host, token string) error { m[host] = token; return nil }
func (m memStore) Delete(host string) error     { delete(m, host); return nil }

// testConfigHomes records the config home testFactory chose for each test (hadron-cli#3321 F9), so a test that
// needs it asks for it instead of reading the environment and guessing whether the factory set it.
var testConfigHomes sync.Map // *testing.T -> string

// testConfigHome is the XDG_CONFIG_HOME testFactory(t) isolated for t; it fails t when testFactory was not used.
func testConfigHome(t *testing.T) string {
	t.Helper()
	home, ok := testConfigHomes.Load(t)
	if !ok {
		t.Fatalf("testConfigHome: testFactory(t) was not called for this test")
	}
	return home.(string)
}

func testFactory(t *testing.T) (*cmdutil.Factory, *strings.Builder) {
	t.Helper()
	home := t.TempDir()
	testConfigHomes.Store(t, home)
	t.Cleanup(func() { testConfigHomes.Delete(t) })
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("HADRON_TOKEN", "hdr_user_test")
	t.Setenv("HADRON_SERVER", "")
	// The spec commands read this env var ahead of the (temp-dir) config, so a
	// developer with it exported would silently scope the unscoped-path tests.
	t.Setenv("HADRON_SPEC_MEMORY", "")
	pinLauncherEnv3091(t)
	io, _, _ := output.Test()
	out := &strings.Builder{}
	errOut := &strings.Builder{}
	// Tracked, like the real streams (#334): renderError asks stdout whether a
	// payload has already been written before choosing where the error envelope
	// goes. An untracked stream always answers "clean", so a bare builder here
	// would make every command test measure a stream the binary does not have —
	// review:a-test-double-must-satisfy-the-real-access-pattern.
	io.Out = output.Tracked(out)
	io.ErrOut = errOut
	f := &cmdutil.Factory{
		IOStreams:    io,
		HTTPClient:   loopbackOnlyClient(func(d string) { t.Errorf("a command test tried to reach %s: pass --server <fake> (cli#2144)", d) }, nil),
		ConfigFn:     config.Load,
		TokenStoreFn: func() store.Store { return memStore{} },
	}
	// The server URL must be passed as --server in test args: cobra's
	// flag binding resets f.ServerFlag to its default at parse time.
	return f, out
}

// testFactoryTTY is testFactory with an ANSWERABLE stdin, so a test can reach
// the prompt branch of cmdutil.Confirm / ConfirmDeletion (#525) instead of its
// non-interactive refusal. `answers` is what a person would type, one line per
// prompt — "y\n" to consent, "n\n" to decline.
//
// It returns STDERR as well as stdout, which testFactory does not, because that
// is where a prompt renders: asserting on stdout alone would find an empty
// string and read as "no prompt shown".
func testFactoryTTY(t *testing.T, answers string) (*cmdutil.Factory, *strings.Builder, *strings.Builder) {
	t.Helper()
	f, out := testFactory(t)
	errOut := &strings.Builder{}
	tty, _, _ := output.TestTTY(answers)
	// Tracked here too (PR #585 review, @copilot). Setting the raw builder
	// would undo what testFactory just arranged, leaving every TTY-based
	// command test reporting Wrote()==false after a payload — so a JSON error
	// following a write would route to stdout in the test and to stderr in the
	// binary. The same defect as the one testFactory had, in the helper that
	// wraps it.
	tty.Out, tty.ErrOut = output.Tracked(out), errOut
	f.IOStreams = tty
	return f, out, errOut
}

func TestMemoryLsJSON(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"Memories": `{"data":{"memories":{"total":1,"items":[
			{"id":"m1","urn":"acme.com::kb","name":"KB","shortDescription":null,
			 "class":"knowledge","visibility":"ORGANIZATION","organizationId":"o1",
			 "isEncrypted":false,"maxRevCount":10,"updatedAt":"2026-06-11T00:00:00Z"}]}}}`,
	})
	f, out := testFactory(t)

	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "ls", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	var got []map[string]any
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out.String())
	}
	if len(got) != 1 || got[0]["urn"] != "acme.com::kb" || got[0]["class"] != "knowledge" {
		t.Errorf("unexpected output: %s", out.String())
	}
	// The shared memoryDTO carries maxRevCount; ls selects it, so --json must
	// report the real value, not a bogus 0 (the shared-DTO gap the bots caught).
	if got[0]["maxRevCount"] != float64(10) {
		t.Errorf("memory ls --json should surface maxRevCount=10, got %v", got[0]["maxRevCount"])
	}
}

func TestMemoryLsTable(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"Memories": `{"data":{"memories":{"total":1,"items":[
			{"id":"m1","urn":"acme.com::kb","name":"KB","shortDescription":null,
			 "class":"knowledge","visibility":null,"organizationId":"o1",
			 "isEncrypted":false,"updatedAt":"2026-06-11T00:00:00Z"}]}}}`,
	})
	f, out := testFactory(t)

	root := NewRootCmd(f)
	root.SetArgs([]string{"memory", "ls", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "URN") || !strings.Contains(text, "acme.com::kb") {
		t.Errorf("unexpected table output:\n%s", text)
	}
}

func TestWhoami(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"AuthContext": `{"data":{"authContext":{"principalType":"USER","appId":null,"agentId":null,
			"user":{"id":"u1","name":"Holger","email":"h@example.com","handle":null,"githubUsername":null,"roles":[]},
			"apiKey":null}}}`,
	})
	f, out := testFactory(t)

	root := NewRootCmd(f)
	root.SetArgs([]string{"auth", "whoami", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.String(), "Holger") {
		t.Errorf("unexpected output: %s", out.String())
	}
}

// #1726 replaces the detailed status report with the ruled answer-only DTO.
func TestAuthStatus(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{"CheckAuthenticationStatus": `{"data":{"authenticationStatus":"AUTHENTICATED"}}`})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"auth", "status", "--json", "--server", gql.URL})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var dto map[string]any
	if err := json.Unmarshal([]byte(out.String()), &dto); err != nil {
		t.Fatal(err)
	}
	if len(dto) != 1 || dto["status"] != "AUTHENTICATED" {
		t.Fatalf("answer-only DTO: %s", out)
	}
}

// isUsageError classifies cobra's flag/arg validation failures so they exit 2
// (usage), not 1 (generic). A missing required flag — cobra's MarkFlagRequired
// message — must be among them, so a command that marks a flag required exits 2.
func TestIsUsageErrorClassifiesRequiredFlag(t *testing.T) {
	usage := []string{
		`required flag(s) "into" not set`,
		"unknown command \"x\" for \"hadron\"",
		"unknown flag: --bogus",
		"accepts 1 arg(s), received 0",
		"requires at least 1 arg(s), only received 0",
		// cobra's flag-group failures (MarkFlagsMutuallyExclusive /
		// MarkFlagsOneRequired), verbatim as cobra phrases them.
		"if any flags in the group [shared-with-me include-agent-system] are set none of the others can be; [include-agent-system shared-with-me] were all set",
		"at least one of the flags in the group [body body-file] is required",
	}
	for _, m := range usage {
		if !isUsageError(errors.New(m)) {
			t.Errorf("isUsageError(%q) = false, want true", m)
		}
	}
	if isUsageError(errors.New("some unrelated runtime failure")) {
		t.Error("isUsageError misclassified a non-usage error")
	}
}

// Against an older/self-hosted server without authenticationStatus, status must surface
// the schema-skew error (exit 2), not masquerade it as a rejected token (Codex).
func TestAuthStatusSurfacesSchemaSkew(t *testing.T) {
	gql := fakeGraphQL(t, map[string]string{
		"CheckAuthenticationStatus": `{"errors":[{"message":"Cannot query field \"authenticationStatus\" on type \"Query\"","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`,
	})
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"auth", "status", "--server", gql.URL})
	err := root.Execute()
	if code := exitCodeFor(err); code != exitcode.Usage {
		t.Fatalf("schema skew should exit %d (usage), got %d (err=%v)", exitcode.Usage, code, err)
	}
	if strings.Contains(out.String(), "rejected") {
		t.Errorf("skew must not be reported as a rejected token: %s", out.String())
	}
}

func TestAgenticUsagePrintsDoc(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"agentic-usage"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(out.String(), "Exit codes") {
		t.Error("agentic-usage doc missing exit codes section")
	}
}

// translateFindNodesAt is translateFindNodes for a handler that decoded the
// request's offset: a static list fixture is the whole list, so any page past
// offset 0 is empty (cli#967 — see pageBeyondFirst).
func translateFindNodesAt(offset *int, op, resp string) string {
	if offset != nil && *offset > 0 {
		return `{"data":{"findNodes":{"total":null,"degraded":null,"reason":null,"hits":[]}}}`
	}
	return translateFindNodes(op, resp)
}

// offsetOfVars reads the request's offset out of raw variables, for handlers
// that kept them as json.RawMessage.
func offsetOfVars(vars json.RawMessage) *int {
	var v struct {
		Offset *int `json:"offset"`
	}
	_ = json.Unmarshal(vars, &v)
	return v.Offset
}

// cli#3645: the four commands that show a grant-request report now call a
// <op>WithGrantReport successor. The fixtures of their older tests are keyed by
// the LEGACY operation and answer the legacy shape, and those tests are about
// everything except the report (refs, wire variables, refusals, one call). So
// the shared fakes answer a successor with the legacy fixture, reshaped into
// the successor's payload with an empty report, and record the call under the
// legacy name the test keys by. A test of the successor itself stubs the
// successor's own name, which this does not touch; a test of the fallback
// stubs the framework's unknown-field refusal for it.
var grantReportSuccessors = map[string]struct{ legacyOp, legacyField, field, entity string }{
	"CreateAppWithGrantReport":               {"CreateApp", "createApp", "createAppWithGrantReport", "app"},
	"CreateAppSettingsWithGrantReport":       {"CreateAppSettings", "createApp", "createAppWithGrantReport", "app"},
	"CreateAppSettingsPolicyWithGrantReport": {"CreateAppSettingsPolicy", "createApp", "createAppWithGrantReport", "app"},
	"CloneAgentWithGrantReport":              {"CloneAgent", "cloneAgent", "cloneAgentWithGrantReport", "agent"},
	"PublishAgentImportWithGrantReport":      {"PublishAgentImport", "publishAgentImport", "publishAgentImportWithGrantReport", "agentImport"},
	"SubscribeOrgToAgentWithGrantReport":     {"SubscribeOrgToAgent", "createAgentOrgGrant", "createAgentOrgGrantWithGrantReport", "agentOrgGrant"},
}

// grantReportAsLegacy returns the operation name a fixture is keyed by and the
// reshaping of its answer. has reports whether the test stubbed op itself.
func grantReportAsLegacy(op string, has func(string) bool) (string, func(string) string) {
	m, ok := grantReportSuccessors[op]
	if !ok || (has != nil && has(op)) {
		return op, func(r string) string { return r }
	}
	return m.legacyOp, func(r string) string {
		var env map[string]json.RawMessage
		if json.Unmarshal([]byte(r), &env) != nil {
			return r
		}
		var data map[string]json.RawMessage
		if json.Unmarshal(env["data"], &data) != nil {
			return r
		}
		entity, present := data[m.legacyField]
		if !present {
			return r
		}
		delete(data, m.legacyField)
		if string(entity) == "null" {
			data[m.field] = entity
		} else {
			data[m.field], _ = json.Marshal(map[string]json.RawMessage{
				m.entity:        entity,
				"grantRequests": json.RawMessage(`{"written":[],"alreadyPending":[],"skipped":[]}`),
			})
		}
		env["data"], _ = json.Marshal(data)
		out, _ := json.Marshal(env)
		return string(out)
	}
}
