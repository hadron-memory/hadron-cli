package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// hadron-cli#3418, the same class as #3400: every refusal on `memory set`'s remaining failure sites keeps the
// server's extensions.code as serverCode in the --json envelope, as the update refusal (#3400) and the App-scoped
// agent create (#3184) already do. Exit codes and messages are unchanged. One pin per site.

func refusal3418(code, msg string) string {
	return `{"errors":[{"message":"` + msg + `","extensions":{"code":"` + code + `"}}],"data":null}`
}

// run3418 runs `memory set` against a fake whose replies are given, and returns the exit code and the rendered
// text .
func run3418(t *testing.T, replies map[string]string, args ...string) (int, string) {
	t.Helper()
	gql, _ := captureGraphQL(t, replies)
	f, out := testFactory(t)
	var stderr strings.Builder
	f.IOStreams.ErrOut = &stderr
	root := NewRootCmd(f)
	full := append(append([]string{"memory", "set"}, args...), "--json", "--server", gql.URL)
	root.SetArgs(full)
	err := root.Execute()
	if err == nil {
		t.Fatal("the refusal must fail the command")
	}
	code := renderFailure(f, full, err)
	// A partial write prints the created memory on stdout; the error envelope is the one stream that holds one.
	if strings.Contains(stderr.String(), `"error"`) {
		return code, stderr.String()
	}
	return code, out.String()
}

// envelope3418 decodes the one --json error envelope and returns its error object.
func envelope3418(t *testing.T, seen string) map[string]any {
	t.Helper()
	var env struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(seen)), &env); err != nil || env.Error == nil {
		t.Fatalf("not one JSON error envelope: %v\n%s", err, seen)
	}
	return env.Error
}

func TestMemorySetRefusalsKeepServerCode3418(t *testing.T) {
	schema := filepath.Join(t.TempDir(), "schema.json")
	if err := os.WriteFile(schema, []byte(`{"type":"object"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		replies map[string]string
		args    []string
		exit    int
		want    map[string]any
		message string // asserted as a substring of the message
	}{
		{
			name:    "an org create (createMemory)",
			replies: map[string]string{"CreateMemory": refusal3418("FORBIDDEN", "not allowed")},
			args:    []string{"--org", "acme.com", "--name", "KB"},
			exit:    exitcode.Forbidden,
			want:    map[string]any{"code": float64(exitcode.Forbidden), "serverCode": "FORBIDDEN"},
			message: "not allowed",
		},
		{
			name:    "an org create with a slug (createMemoryWithSlug)",
			replies: map[string]string{"CreateMemoryWithSlug": refusal3418("CONFLICT", "slug taken")},
			args:    []string{"--org", "acme.com", "--name", "KB", "--slug", "kb"},
			exit:    exitcode.Conflict,
			want:    map[string]any{"code": float64(exitcode.Conflict), "serverCode": "CONFLICT"},
			message: "slug taken",
		},
		{
			name:    "an --app create without --agent (createAppMemory)",
			replies: map[string]string{"CreateAppMemory": refusal3418("FORBIDDEN", "not allowed")},
			args:    []string{"--app", "acme.com::coach", "--class", "app", "--name", "Runbook"},
			exit:    exitcode.Forbidden,
			want:    map[string]any{"code": float64(exitcode.Forbidden), "serverCode": "FORBIDDEN"},
			message: "not allowed",
		},
		{
			name:    "the memory lookup of an update (resolveMemoryID)",
			replies: map[string]string{"GetMemory": refusal3418("FORBIDDEN", "not allowed")},
			args:    []string{"acme.com::kb", "--name", "Renamed"},
			exit:    exitcode.Forbidden,
			want:    map[string]any{"code": float64(exitcode.Forbidden), "serverCode": "FORBIDDEN"},
			message: "not allowed",
		},
		{
			// The memory exists, the follow-up schema update is refused: the partial-write report keeps its own
			// wording and exit class, and now carries the code of the refusal behind it.
			name: "the post-create schema update (partial write)",
			replies: map[string]string{
				"CreateMemory": `{"data":{"createMemory":` + memoryJSON + `}}`,
				"UpdateMemory": refusal3418("FORBIDDEN", "not allowed"),
			},
			args:    []string{"--org", "acme.com", "--name", "KB", "--schema-file", schema},
			exit:    exitcode.Error,
			want:    map[string]any{"code": float64(exitcode.Error), "serverCode": "FORBIDDEN"},
			message: "memory created as acme.com::kb, but applying schema failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, seen := run3418(t, tc.replies, tc.args...)
			if code != tc.exit {
				t.Errorf("exit %d, want %d\n%s", code, tc.exit, seen)
			}
			obj := envelope3418(t, seen)
			message, _ := obj["message"].(string)
			if !strings.Contains(message, tc.message) {
				t.Errorf("message %q, want it to contain %q\n%s", message, tc.message, seen)
			}
			delete(obj, "message")
			if !reflect.DeepEqual(obj, tc.want) {
				t.Errorf("envelope %v, want %v\n%s", obj, tc.want, seen)
			}
		})
	}
}
