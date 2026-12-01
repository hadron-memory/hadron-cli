package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func runObjectNotice3491(t *testing.T, response func(string, json.RawMessage) string, asJSON bool) (string, string, []json.RawMessage, error) {
	t.Helper()
	var requests []json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string          `json:"query"`
			Variables json.RawMessage `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		requests = append(requests, append(json.RawMessage(nil), req.Variables...))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, response(req.Query, req.Variables))
	}))
	t.Cleanup(srv.Close)
	f, out := testFactory(t)
	stderr := &strings.Builder{}
	f.IOStreams.ErrOut = stderr
	args := []string{"object", "find", "-m", "acme.com::market", "--type", "thing", "--where", `{"path":["x"],"eq":1}`, "--match", `{"kind":"demo"}`, "--sort", `{"name":"asc"}`, "--limit", "3", "--offset", "2", "--server", srv.URL}
	if asJSON {
		args = append(args, "--json")
	}
	root := NewRootCmd(f)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), stderr.String(), requests, err
}

func TestObjectFindNotice3491(t *testing.T) {
	for _, tc := range []struct{ name, fields, want string }{
		{"both", `,"degraded":"encrypted_data_left_out","encryptedLeftOut":["hrn:mem:a:x","hrn:mem:a:y"]`, "note: object find degraded: encrypted_data_left_out (left out: hrn:mem:a:x, hrn:mem:a:y)\n"},
		{"code", `,"degraded":"future_code","encryptedLeftOut":[]`, "note: object find degraded: future_code\n"},
		{"urns", `,"degraded":"","encryptedLeftOut":["hrn:mem:a:x"]`, "note: object find degraded (left out: hrn:mem:a:x)\n"},
		{"controls", `,"degraded":"bad\ncode","encryptedLeftOut":["hrn:mem:a:\u001bx"]`, "note: object find degraded: bad code (left out: hrn:mem:a: x)\n"},
		{"none", `,"degraded":null,"encryptedLeftOut":null`, ""},
		{"absent", ``, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := func(query string, _ json.RawMessage) string {
				if !strings.Contains(query, "degraded") || !strings.Contains(query, "encryptedLeftOut") {
					t.Errorf("notice query omits fields: %s", query)
				}
				return `{"data":{"findObjects":{"objects":[],"total":0` + tc.fields + `}}}`
			}
			out, stderr, _, err := runObjectNotice3491(t, reply, false)
			if err != nil {
				t.Fatal(err)
			}
			if out != "\n0 shown, 0 total\n" || stderr != tc.want {
				t.Errorf("stdout %q stderr %q; want note %q", out, stderr, tc.want)
			}
		})
	}
}

func TestObjectFindNoticeJSON3491(t *testing.T) {
	reply := func(_ string, _ json.RawMessage) string {
		return `{"data":{"findObjects":{"objects":[],"total":0,"degraded":"encrypted_data_left_out","encryptedLeftOut":["hrn:mem:a:x"]}}}`
	}
	out, stderr, _, err := runObjectNotice3491(t, reply, true)
	if err != nil {
		t.Fatal(err)
	}
	var dto map[string]any
	if err = json.Unmarshal([]byte(out), &dto); err != nil {
		t.Fatal(err)
	}
	if dto["degraded"] != "encrypted_data_left_out" || !reflect.DeepEqual(dto["encryptedLeftOut"], []any{"hrn:mem:a:x"}) || stderr != "" {
		t.Fatalf("output %q stderr %q", out, stderr)
	}
	for _, field := range []string{`"degraded"`, `"encryptedLeftOut"`} {
		no, e, _, err := runObjectNotice3491(t, func(_ string, _ json.RawMessage) string { return `{"data":{"findObjects":{"objects":[],"total":0}}}` }, true)
		if err != nil || e != "" || strings.Contains(no, field) {
			t.Fatalf("no notice: %q %q %v", no, e, err)
		}
	}
}

func TestObjectFindOldServer3491(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "fallback", true: "mixed"}[mixed], func(t *testing.T) {
			response := func(query string, _ json.RawMessage) string {
				if strings.Contains(query, "encryptedLeftOut") || strings.Contains(query, "degraded") {
					extra := ""
					if mixed {
						extra = `,{"message":"denied","extensions":{"code":"FORBIDDEN"}}`
					}
					return `{"errors":[{"message":"Cannot query field \"degraded\" on type \"ObjectList\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}` + extra + `]}`
				}
				return `{"data":{"findObjects":{"objects":[{"id":"obj-1"}],"total":1}}}`
			}
			out, stderr, req, err := runObjectNotice3491(t, response, false)
			if mixed {
				if err == nil || len(req) != 1 {
					t.Fatalf("mixed: err=%v requests=%d", err, len(req))
				}
				return
			}
			if err != nil || out != "{\"id\":\"obj-1\"}\n\n1 shown, 1 total\n" || stderr != "" {
				t.Fatalf("fallback output %q stderr %q err %v", out, stderr, err)
			}
			if len(req) != 2 {
				t.Fatalf("requests=%d, want initial selection plus one retry", len(req))
			}
			if !reflect.DeepEqual(req[0], req[1]) {
				t.Fatalf("fallback variables differ: %s vs %s", req[0], req[1])
			}
			var vars map[string]json.RawMessage
			if err := json.Unmarshal(req[1], &vars); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"memoryRef", "objectType", "where", "match", "sort", "limit", "offset"} {
				if len(vars[key]) == 0 {
					t.Errorf("fallback omitted %s: %s", key, req[1])
				}
			}
		})
	}
}
