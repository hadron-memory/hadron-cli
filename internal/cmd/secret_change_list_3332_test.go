package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3332 (the CLI half of hadron-server#5611, cor:sec:070:02): `hadron secret change list`
// reads the caller's own OPEN change requests, so a request id lost after staging can be found
// and withdrawn. Fake HTTP only; the surface is Query.secretChangeRequests at hadron-server#5620
// 05d7048de.

func listRow3332(id, op string) string {
	return `{"id":"` + id + `","state":"open","operation":"` + op + `","createdAt":"2026-11-30T01:00:00Z","expiresAt":"2026-11-30T02:00:00Z","stagedValue":"` + value2738 + `","ceremonyUrl":"{{BASE}}` + ceremonyPath2738 + `"}`
}

func listBody3332(rows ...string) string {
	return `{"data":{"secretChangeRequests":[` + strings.Join(rows, ",") + `]}}`
}

// One row per open request with the five fields the single read prints, in the server's order,
// and no ceremony URL anywhere: the document never selects one (Vera's FIT, condition 1).
func TestChangeListShowsEachOpenRequest3332(t *testing.T) {
	srv, calls := fake2738(t, only2738(200, listBody3332(listRow3332("req-new", "update"), listRow3332("req-old", "delete"))))
	stdout, stderr, code := run2738(t, srv.URL, "change", "list", "--json")
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("--json is not an array: %v\n%s", err, stdout)
	}
	if len(got) != 2 || got[0]["id"] != "req-new" || got[1]["id"] != "req-old" {
		t.Fatalf("want two rows in the server's order: %v", got)
	}
	for _, k := range []string{"id", "state", "operation", "createdAt", "expiresAt"} {
		if _, ok := got[0][k]; !ok {
			t.Errorf("row lacks %q: %v", k, got[0])
		}
	}
	if strings.Contains(stdout, value2738) || strings.Contains(strings.ToLower(stdout), "ceremony") {
		t.Errorf("a staged value or ceremony URL the server sent must not surface:\n%s", stdout)
	}
	if len(got[0]) != 5 {
		t.Errorf("a row carries exactly the five fields of the single read: %v", got[0])
	}
	if ops := ops2738(calls); len(ops) != 1 || ops[0] != "SecretChangeRequests" {
		t.Errorf("one SecretChangeRequests read, got %v", ops)
	}
	for _, c := range *calls {
		if strings.Contains(strings.ToLower(c.Query), "ceremony") || strings.Contains(c.Query, "staged") {
			t.Errorf("the document must select no ceremony URL or staged value: %s", c.Query)
		}
	}
	noCeremonyRequest2738(t, calls)

	text, _, code := run2738(t, srv.URL, "change", "list")
	if code != 0 {
		t.Fatalf("text exit %d", code)
	}
	for _, want := range []string{"req-new", "req-old", "update", "delete", "2026-11-30T01:00:00Z", "2026-11-30T02:00:00Z"} {
		if !strings.Contains(text, want) {
			t.Errorf("text output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(strings.ToLower(text), "http") || strings.Contains(text, value2738) {
		t.Errorf("no URL in the list:\n%s", text)
	}
}

// A person with none, a worker and an App key all get the server's empty list: success, `[]`,
// never a different exit that tells them apart (Vera's no-oracle condition).
func TestChangeListEmptyIsASuccessForEveryCaller3332(t *testing.T) {
	srv, _ := fake2738(t, only2738(200, listBody3332()))
	stdout, stderr, code := run2738(t, srv.URL, "change", "list", "--json")
	if code != 0 || strings.TrimSpace(stdout) != "[]" {
		t.Fatalf("want exit 0 and [] , got %d %q %q", code, stdout, stderr)
	}
	text, stderr, code := run2738(t, srv.URL, "change", "list")
	if code != 0 || stderr != "" || !strings.Contains(text, "no open change requests") {
		t.Fatalf("text: exit %d %q %q", code, text, stderr)
	}
}

// A server without signing lacks the field: the same exit 2 sentence as get and withdraw.
func TestChangeListOnAServerWithoutSigning3332(t *testing.T) {
	body := `{"errors":[{"message":"Cannot query field \"secretChangeRequests\" on type \"Query\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	srv, calls := fake2738(t, only2738(400, body))
	_, stderr, code := run2738(t, srv.URL, "change", "list")
	if code != exitcode.Usage || !strings.Contains(stderr, "this server does not offer protected-secret changes") {
		t.Fatalf("exit %d %q", code, stderr)
	}
	if len(*calls) != 1 {
		t.Errorf("one request, not retried: %d", len(*calls))
	}
}

// The command takes no argument, and its help says what the list is and is not.
func TestChangeListHelpAndArguments3332(t *testing.T) {
	srv, calls := fake2738(t, only2738(200, listBody3332()))
	_, _, code := run2738(t, srv.URL, "change", "list", "some-id")
	if code != exitcode.Usage || len(*calls) != 0 {
		t.Fatalf("an argument is a usage error before any request: exit %d, %d calls", code, len(*calls))
	}
	help, _, _ := run2738(t, srv.URL, "change", "list", "--help")
	help = strings.Join(strings.Fields(help), " ")
	for _, want := range []string{"OPEN", "hadron secret change get <request-id>", "never shows a value", "own"} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q:\n%s", want, help)
		}
	}
	for _, bad := range []string{"pending", "saved"} {
		if strings.Contains(strings.ToLower(help), bad) {
			t.Errorf("help must not say %q:\n%s", bad, help)
		}
	}
}

// The schema forbids a null row, but the generated slice holds pointers: a server that breaks
// the contract must be a loud refusal, not a nil dereference and not a silently shorter list
// (blind P2-2 at 45933cb7).
func TestChangeListRefusesANullRow3332(t *testing.T) {
	srv, _ := fake2738(t, only2738(200, listBody3332(listRow3332("req-1", "update"), "null")))
	stdout, stderr, code := run2738(t, srv.URL, "change", "list", "--json")
	if code != exitcode.Unavailable || !strings.Contains(stdout+stderr, "malformed") {
		t.Fatalf("want exit 7 naming a malformed answer, got %d %q %q", code, stdout, stderr)
	}
	if strings.Contains(stdout, "req-1") {
		t.Errorf("no row is printed for a malformed list: %q", stdout)
	}
}

// A transport failure is the sibling mapping: a 502 is unavailable, never an empty list.
func TestChangeListTransportFailureIsNotAnEmptyList3332(t *testing.T) {
	srv, _ := fake2738(t, only2738(502, "bad gateway"))
	stdout, _, code := run2738(t, srv.URL, "change", "list", "--json")
	if code != exitcode.Unavailable || strings.TrimSpace(stdout) == "[]" {
		t.Fatalf("a failed read must be exit 7 and never look like an empty list: exit %d %q", code, stdout)
	}
}

// The list's cells go through the same terminal-safe cell as the single read: a server string
// with an escape sequence never reaches the terminal (SEC10 P3 at 45933cb7). --json keeps the
// text as sent, where the JSON encoder already makes the control inert.
func TestChangeListTextNeutralisesControlCharacters3332(t *testing.T) {
	row := `{"id":"r\u001b[2Jz","state":"op\u001b[31men","operation":"up\u001b]0;pwn\u0007date","createdAt":"t\u001b[1m","expiresAt":"e\u202e"}`
	srv, _ := fake2738(t, only2738(200, listBody3332(row)))
	stdout, _, code := run2738(t, srv.URL, "change", "list")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, bad := range []rune{0x1b, 0x07, 0x202e} {
		if strings.ContainsRune(stdout, bad) {
			t.Errorf("text output carries %U:\n%q", bad, stdout)
		}
	}
	if !strings.Contains(stdout, "[31men") {
		t.Errorf("the row is still shown:\n%q", stdout)
	}
}
