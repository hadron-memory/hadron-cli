package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type searchRequest3495 struct {
	Query     string          `json:"query"`
	Variables json.RawMessage `json:"variables"`
}

const validation3495 = `{"message":"Cannot query field \"encryptedLeftOut\" on type \"FindNodesResult\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`

func runSearch3495(t *testing.T, data string, old, mixed bool, args ...string) (string, string, []searchRequest3495, error) {
	t.Helper()
	var calls []searchRequest3495
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"capabilities":[]}`))
			return
		}
		var req searchRequest3495
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		calls = append(calls, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(req.Query, "encryptedLeftOut") && (old || mixed) {
			if mixed && data == "null-error-entry" {
				fmt.Fprintf(w, `{"errors":[%s,null]}`, validation3495)
			} else if mixed {
				fmt.Fprintf(w, `{"errors":[%s,{"message":"other","extensions":{"code":"FORBIDDEN"}}]}`, validation3495)
			} else {
				fmt.Fprintf(w, `{"errors":[%s]}`, validation3495)
			}
			return
		}
		_, _ = w.Write([]byte(data))
	}))
	defer srv.Close()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs(append(append([]string{"search", "example", "--server", srv.URL}, args...), "--mode", "keyword"))
	err := root.Execute()
	mu.Lock()
	defer mu.Unlock()
	return out.String(), f.IOStreams.ErrOut.(*strings.Builder).String(), append([]searchRequest3495(nil), calls...), err
}

func TestSearchEncryptedLeftOut3495(t *testing.T) {
	base := `{"data":{"findNodes":{"total":0,"degraded":"encrypted_data_left_out","reason":null,"hits":[]}}}`
	with := `{"data":{"findNodes":{"total":0,"degraded":"encrypted_data_left_out","reason":null,"encryptedLeftOut":["org:one","org:two\u001b[31m"],"hits":[]}}}`
	baseOut, baseErr, _, err := runSearch3495(t, base, false, false)
	if err != nil {
		t.Fatal(err)
	}
	out, stderr, calls, err := runSearch3495(t, with, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if out != baseOut {
		t.Fatalf("stdout changed: %q vs %q", out, baseOut)
	}
	want := baseErr + "note: search left out: org:one, org:two [31m\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if len(calls) != 1 || !strings.Contains(calls[0].Query, "encryptedLeftOut") {
		t.Errorf("field not selected: %+v", calls)
	}
	out, stderr, _, err = runSearch3495(t, with, false, false, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	var list []string
	if err = json.Unmarshal(got["encryptedLeftOut"], &list); err != nil {
		t.Fatalf("missing list: %s (%v)", out, err)
	}
	if !reflect.DeepEqual(list, []string{"org:one", "org:two\x1b[31m"}) {
		t.Errorf("list = %#v", list)
	}
	if stderr != "" {
		t.Errorf("json stderr = %q", stderr)
	}
}

func TestSearchEncryptedAbsent3495(t *testing.T) {
	baseline := `{"data":{"findNodes":{"total":0,"degraded":null,"reason":null,"hits":[]}}}`
	for _, jsonMode := range []bool{false, true} {
		args := []string{}
		if jsonMode {
			args = append(args, "--json")
		}
		out0, err0, _, e := runSearch3495(t, baseline, false, false, args...)
		if e != nil {
			t.Fatal(e)
		}
		for _, val := range []string{"null", "[]"} {
			data := strings.Replace(baseline, `"hits":[]`, `"encryptedLeftOut":`+val+`,"hits":[]`, 1)
			out, stderr, _, e := runSearch3495(t, data, false, false, args...)
			if e != nil {
				t.Fatal(e)
			}
			if out != out0 || stderr != err0 || (jsonMode && strings.Contains(out, `"encryptedLeftOut"`)) {
				t.Errorf("%s: %q %q", val, out, stderr)
			}
		}
	}
}
func TestSearchEncryptedFallback3495(t *testing.T) {
	data := `{"data":{"findNodes":{"total":0,"degraded":"encrypted_data_left_out","reason":null,"hits":[]}}}`
	wantOut, wantErr, _, e := runSearch3495(t, data, false, false, "--limit", "4")
	if e != nil {
		t.Fatal(e)
	}
	out, stderr, calls, e := runSearch3495(t, data, true, false, "--limit", "4")
	if e != nil {
		t.Fatal(e)
	}
	if out != wantOut || stderr != wantErr {
		t.Errorf("fallback output: %q %q", out, stderr)
	}
	if len(calls) != 2 {
		t.Fatalf("requests = %d, want 2", len(calls))
	}
	if !strings.Contains(calls[0].Query, "encryptedLeftOut") || strings.Contains(calls[1].Query, "encryptedLeftOut") || strings.Replace(calls[0].Query, "\n\t\tencryptedLeftOut", "", 1) != calls[1].Query || !reflect.DeepEqual(calls[0].Variables, calls[1].Variables) {
		t.Errorf("bad fallback requests: %+v", calls)
	}
	_, _, calls, e = runSearch3495(t, data, false, true)
	if e == nil || len(calls) != 1 {
		t.Errorf("mixed errors: err=%v requests=%d", e, len(calls))
	}
}

func TestSearchEncryptedWithoutDegraded3495(t *testing.T) {
	data := `{"data":{"findNodes":{"total":0,"degraded":null,"reason":null,"encryptedLeftOut":["stored:memory"],"hits":[]}}}`
	_, stderr, _, err := runSearch3495(t, data, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if stderr != "note: search left out: stored:memory\n" {
		t.Fatalf("stderr = %q", stderr)
	}
	out, stderr, _, err := runSearch3495(t, data, false, false, "--json")
	if err != nil || stderr != "" || !strings.Contains(out, `"encryptedLeftOut"`) {
		t.Fatalf("json: %q, stderr %q, err %v", out, stderr, err)
	}
}

func TestSearchEncryptedFallbackJSON3495(t *testing.T) {
	data := `{"data":{"findNodes":{"total":0,"degraded":"encrypted_data_left_out","reason":null,"hits":[]}}}`
	out, stderr, calls, err := runSearch3495(t, data, true, false, "--json")
	if err != nil || len(calls) != 2 || stderr != "" || strings.Contains(out, `"encryptedLeftOut"`) || !strings.Contains(out, `"degraded": "encrypted_data_left_out"`) {
		t.Fatalf("out=%q stderr=%q err=%v requests=%d", out, stderr, err, len(calls))
	}
}

func TestSearchEncryptedNullErrorEntry3495(t *testing.T) {
	_, _, calls, err := runSearch3495(t, "null-error-entry", false, true)
	if err == nil || len(calls) != 1 {
		t.Fatalf("null mixed error: err=%v requests=%d", err, len(calls))
	}
}
