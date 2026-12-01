package cmd

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
)

const app1338 = `{"id":"a1","urn":"hrn:app:acme.com:team","name":"Team","appType":"TEAM","description":null}`

type surfaceCase1338 struct {
	name, op, response string
	args               []string
	vars               map[string]any
	absent             []string
}

func surfaceCases1338() []surfaceCase1338 {
	return []surfaceCase1338{
		{"latest", "LatestAppRun", `{"latestAppRun":` + appRunJSON + `}`, []string{"run", "latest", "acme.com:team"}, map[string]any{"appRef": "hrn:app:acme.com:team"}, []string{"previous"}},
		{"previous", "LatestAppRun", `{"latestAppRun":` + appRunJSON + `}`, []string{"run", "latest", "acme.com:team", "--previous"}, map[string]any{"appRef": "hrn:app:acme.com:team", "previous": true}, nil},
		{"previous false", "LatestAppRun", `{"latestAppRun":` + appRunJSON + `}`, []string{"run", "latest", "acme.com:team", "--previous=false"}, map[string]any{"appRef": "hrn:app:acme.com:team", "previous": false}, nil},
		{"whoami", "MyApp", `{"myApp":` + app1338 + `}`, []string{"app", "whoami"}, map[string]any{}, nil},
		{"enable", "SetAgentAssetUploadEnabled", `{"setAgentAssetUploadEnabled":{"id":"a1","urn":"hrn:app:acme.com:team","agentTools":["asset:upload"]}}`, []string{"app", "asset-upload", "enable", "hrn:agent:acme.com:bot", "--yes"}, map[string]any{"input": map[string]any{"agentRef": "hrn:agent:acme.com:bot", "enabled": true}}, nil},
		{"disable", "SetAgentAssetUploadEnabled", `{"setAgentAssetUploadEnabled":{"id":"a1","urn":"hrn:app:acme.com:team","agentTools":[]}}`, []string{"app", "asset-upload", "disable", "hrn:agent:acme.com:bot", "--yes"}, map[string]any{"input": map[string]any{"agentRef": "hrn:agent:acme.com:bot", "enabled": false}}, nil},
	}
}

func TestAppRunSurfaces1338WireAndDTO(t *testing.T) {
	for _, tc := range surfaceCases1338() {
		t.Run(tc.name, func(t *testing.T) {
			srv, captured := captureGraphQL(t, map[string]string{tc.op: `{"data":` + tc.response + `}`})
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(append([]string{}, tc.args...), "--json", "--server", srv.URL))
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			raw, ok := captured[tc.op]
			if !ok {
				t.Fatalf("missing %s", tc.op)
			}
			vars := map[string]any{}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &vars); err != nil {
					t.Fatal(err)
				}
			}
			for k, want := range tc.vars {
				if !reflect.DeepEqual(vars[k], want) {
					t.Errorf("%s=%v want%v", k, vars[k], want)
				}
			}
			for _, k := range append(tc.absent, "session", "sessionId") {
				if _, ok := vars[k]; ok {
					t.Errorf("unexpected %s: %s", k, raw)
				}
			}
			var value any
			if err := json.Unmarshal([]byte(out.String()), &value); err != nil {
				t.Fatal(err)
			}
			switch tc.op {
			case "MyApp":
				if value.(map[string]any)["app"].(map[string]any)["id"] != "a1" {
					t.Fatal(value)
				}
			case "LatestAppRun":
				if value.(map[string]any)["id"] != "run1" {
					t.Fatal(value)
				}
			case "SetAgentAssetUploadEnabled":
				d := value.(map[string]any)
				if d["appId"] != "a1" || d["enabled"] != (tc.name == "enable") {
					t.Fatal(value)
				}
			}
		})
	}
}

func TestAppRunSurfaces1338NullAndRefusal(t *testing.T) {
	for _, tc := range surfaceCases1338() {
		t.Run(tc.name, func(t *testing.T) {
			for _, refusal := range []struct {
				code string
				exit int
			}{{"FORBIDDEN", 8}, {"UNAUTHENTICATED", 3}, {"AVAILABILITY_NOT_PERMITTED", 8}, {"PERMISSION_DENIED", 8}, {"NOT_FOUND", 4}, {"BAD_USER_INPUT", 2}} {
				calls, out, err := runTeamTask(t, map[string]string{tc.op: `{"errors":[{"message":"refused","extensions":{"code":"` + refusal.code + `"}}]}`}, append(tc.args, "--json")...)
				var coded interface{ ServerCode() string }
				wantExit := refusal.exit
				if exitCodeFor(err) != wantExit || !errors.As(err, &coded) || coded.ServerCode() != refusal.code || out != "" || len(*calls) != 1 || (*calls)[0].Op != tc.op {
					t.Fatalf("code=%s err=%v out=%s calls=%v", refusal.code, err, out, *calls)
				}
			}
		})
	}
	calls, out, err := runTeamTask(t, map[string]string{"MyApp": `{"data":{"myApp":null}}`}, "app", "whoami", "--json", "--app", "acme.com:other")
	if err != nil || strings.TrimSpace(out) != `{"app":null}` && strings.Join(strings.Fields(out), "") != `{"app":null}` || len(*calls) != 1 {
		t.Fatalf("null must not fall back: %v %s %v", err, out, *calls)
	}
	_, out, err = runTeamTask(t, map[string]string{"LatestAppRun": `{"data":{"latestAppRun":null}}`}, "run", "latest", "acme.com:team", "--json")
	if exitCodeFor(err) != 4 || out != "" {
		t.Fatalf("latest null: %v %s", err, out)
	}
}

func TestAppRunSurfaces1338UsageAndConfirmation(t *testing.T) {
	for _, args := range [][]string{
		{"app", "asset-upload", "enable", "hrn:agent:acme.com:bot"},
		{"app", "asset-upload", "disable", "hrn:agent:acme.com:bot"},
		{"app", "asset-upload", "enable", "", "--yes"},
	} {
		calls, _, err := runTeamTask(t, nil, args...)
		if exitCodeFor(err) != 2 || len(*calls) != 0 {
			t.Fatalf("args=%v err=%v calls=%v", args, err, *calls)
		}
	}
}

func TestAppRunSurfaces1338MalformedAndNullableResults(t *testing.T) {
	cases := surfaceCases1338()
	for _, tc := range cases {
		if tc.name != "enable" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			var original map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.response), &original); err != nil {
				t.Fatal(err)
			}
			for key := range original {
				original[key] = json.RawMessage(`null`)
			}
			response, err := json.Marshal(original)
			if err != nil {
				t.Fatal(err)
			}
			calls, out, err := runTeamTask(t, map[string]string{tc.op: `{"data":` + string(response) + `}`}, append(tc.args, "--json")...)
			if exitCodeFor(err) != 1 || out != "" || len(*calls) != 1 {
				t.Fatalf("malformed accepted: %v %s %v", err, out, *calls)
			}
		})
	}
	for _, enabled := range []bool{false, true} {
		tools := `[]`
		verb := "enable"
		if enabled {
			tools = `["asset:upload"]`
			verb = "disable"
		}
		_, out, err := runTeamTask(t, map[string]string{"SetAgentAssetUploadEnabled": `{"data":{"setAgentAssetUploadEnabled":{"id":"a1","urn":"hrn:app:acme.com:team","agentTools":` + tools + `}}}`}, "app", "asset-upload", verb, "hrn:agent:acme.com:bot", "--yes", "--json")
		if exitCodeFor(err) != 1 || out != "" {
			t.Fatalf("setting mismatch forged success: %v %s", err, out)
		}
	}
}

func TestAppRunSurfaces1338AvailabilitySendsOnce(t *testing.T) {
	for _, tc := range surfaceCases1338() {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct {
					OperationName string `json:"operationName"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body.OperationName != tc.op {
					t.Errorf("unexpected fallback %s", body.OperationName)
				}
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
			}))
			defer srv.Close()
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(append([]string{}, tc.args...), "--json", "--server", srv.URL))
			err := root.Execute()
			if exitCodeFor(err) != 7 || calls.Load() != 1 || out.Len() != 0 {
				t.Fatalf("err=%v calls=%d out=%s", err, calls.Load(), out.String())
			}
		})
	}
}

func TestAppRunSurfaces1338IdentitySelection(t *testing.T) {
	// Inspect the generated document actually sent, not captured variables.
	fields := []string{}
	for _, line := range strings.Split(gen.MyApp_Operation, "\n") {
		field := strings.TrimSpace(line)
		if field == "" || strings.ContainsAny(field, "{}") {
			continue
		}
		fields = append(fields, field)
	}
	if !reflect.DeepEqual(fields, []string{"id", "urn", "name", "appType", "description"}) {
		t.Fatalf("identity selection widened: %v", fields)
	}
}

// Lookup outages still arrive as INTERNAL_SERVER_ERROR after server#2979
// made permission/not-found refusals typed. Keep requestId and exit1.
func TestAppRunSurfaces1338AssetFaultEnvelope(t *testing.T) {
	const fault = `{"errors":[{"message":"Internal server error.","extensions":{"code":"INTERNAL_SERVER_ERROR","requestId":"req-1338"}}]}`
	for _, verb := range []string{"enable", "disable"} {
		for _, status := range []int{200, 500} {
			t.Run(verb+http.StatusText(status), func(t *testing.T) {
				var calls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					_, _ = w.Write([]byte(fault))
				}))
				defer srv.Close()
				f, out := testFactory(t)
				root := NewRootCmd(f)
				root.SetArgs([]string{"app", "asset-upload", verb, "hrn:agent:acme.com:bot", "--yes", "--json", "--server", srv.URL})
				err := root.Execute()
				if exitCodeFor(err) != 1 || calls.Load() != 1 || out.Len() != 0 {
					t.Fatalf("err=%v calls=%d out=%s", err, calls.Load(), out.String())
				}
				if code := renderError(f, err); code != 1 {
					t.Fatalf("rendered exit=%d", code)
				}
				var envelope struct {
					Error struct {
						Code       int    `json:"code"`
						ServerCode string `json:"serverCode"`
						RequestID  string `json:"requestId"`
						Message    string `json:"message"`
					} `json:"error"`
				}
				if err := json.Unmarshal([]byte(out.String()), &envelope); err != nil {
					t.Fatal(err, out.String())
				}
				if envelope.Error.Code != 1 || envelope.Error.ServerCode != "INTERNAL_SERVER_ERROR" || envelope.Error.RequestID != "req-1338" || !strings.Contains(envelope.Error.Message, "req-1338") {
					t.Fatalf("fault contract: %s", out.String())
				}
			})
		}
	}
}
