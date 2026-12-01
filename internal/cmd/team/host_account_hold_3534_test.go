package team

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/hostcred"
	"github.com/hadron-memory/hadron-cli/internal/hostfacts"
	"github.com/hadron-memory/hadron-cli/internal/hostpoller"
	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
)

const (
	accountsUnavailable3534 = "The accounts file is unavailable or refused; run hadron team host doctor on this host to see and fix the local cause. Delivery without a known running tool remains held."
	secret3534              = "sk-SYNTHETIC-SECRET-3534"
	goodAccounts3534        = "accounts:\n  work:\n    family: claude\n    tool: codex\n"
)

// accountsHome3534 points XDG_CONFIG_HOME at a fresh directory under a sticky /tmp (so the loader's
// ancestor trust check accepts it) and returns the accounts file path inside it.
func accountsHome3534(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(settingsTempRoot3227(), "xdg-3534-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_CONFIG_HOME", dir)
	path, err := hostfacts.AccountsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func platformResponse3534(t *testing.T, answer string) *gen.HostRunPlatformResponse {
	t.Helper()
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(answer), &envelope); err != nil {
		t.Fatal(err)
	}
	var r gen.HostRunPlatformResponse
	if err := json.Unmarshal(envelope.Data, &r); err != nil {
		t.Fatal(err)
	}
	return &r
}

// cli#3534: a refused or unreadable accounts file is said in one fixed, actionable line that carries no
// path, content, account name or raw error; once per unchanged error, and again after a recovery.
func TestAccountsUnavailableLineIsFixedAndActionable3534(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		mode  os.FileMode
		wants int
	}{
		{"malformed", "accounts:\n  secretacct:\n    family: claude\n    configDir: " + secret3534 + "\n  [broken", 0600, 1},
		{"mode refused", "accounts:\n  secretacct:\n    family: claude\n    configDir: /x/" + secret3534 + "\n", 0644, 1},
		{"absent", "", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := accountsHome3534(t)
			write := func() {
				if tc.body == "" {
					return
				}
				if err := os.WriteFile(path, []byte(tc.body), tc.mode); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			write()
			resp := platformResponse3534(t, platformAnswer3237("app-1", "host-1", "SERVER"))
			facts, last := facts3237(t), &lastFacts{}
			var events []hostpoller.Event
			build := func() {
				platformConfig(context.Background(), resp, hostcred.Entry{AppID: "app-1", HostID: "host-1"}, facts, "/opt/orca/bin/orca", t.TempDir(),
					func(e hostpoller.Event) { events = append(events, e) }, last)
			}
			said := func() []hostpoller.Event {
				var out []hostpoller.Event
				for _, e := range events {
					if e.Kind == "accounts-unavailable" {
						out = append(out, e)
					}
				}
				return out
			}
			build()
			build()
			if got := len(said()); got != tc.wants {
				t.Fatalf("%d accounts-unavailable events over two unchanged polls, want %d: %+v", got, tc.wants, events)
			}
			for _, e := range said() {
				if e.Detail != accountsUnavailable3534 {
					t.Fatalf("detail %q, want the fixed %q", e.Detail, accountsUnavailable3534)
				}
			}
			for _, e := range events {
				for _, leak := range []string{secret3534, "secretacct", path, filepath.Dir(path), "chmod", "yaml"} {
					if strings.Contains(e.Detail, leak) || strings.Contains(e.Reason, leak) {
						t.Fatalf("event %s leaks %q: %+v", e.Kind, leak, e)
					}
				}
			}
			if tc.wants == 0 {
				return
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			build()
			write()
			build()
			if got := len(said()); got != 2 {
				t.Fatalf("a failure after a recovery is said again: %d events, want 2", got)
			}
		})
	}
}

// accountsHoldHost3534 is one platform host as `team host run` wires it, with Judy assigned the account
// "work": the accounts file at path is read by the real loader on every poll, Orca is faked with one Codex
// terminal in Judy's worktree, and the server answers with bodies.
type accountsHoldHost3534 struct {
	p      *hostpoller.Poller
	orca   *fakeOrcaRunner
	calls  func() []deliveryCall
	events func() []hostpoller.Event
}

func newAccountsHoldHost3534(t *testing.T, bodies map[string][]string) *accountsHoldHost3534 {
	t.Helper()
	root := t.TempDir()
	tree := filepath.Join(root, "ws", "hadron-cli", "judy")
	if err := os.MkdirAll(filepath.Join(tree, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, ".git", "hadron-team-session.json"), []byte(`{"workerId":"wkr-judy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	repos := fmt.Sprintf(`{"ok":true,"result":{"repos":[{"id":"repo-cli","path":%q,"displayName":"hadron-cli","kind":"git","executionHostId":"local"}]}}`, filepath.Join(root, "src", "hadron-cli"))
	trees := fmt.Sprintf(`{"ok":true,"result":{"worktrees":[{"id":"wt-1","repoId":"repo-cli","path":%q,"branch":"refs/heads/judy/x","isMainWorktree":false,"isArchived":false,"displayName":"Judy"}],"totalCount":1,"truncated":false}}`, tree)
	facts := hostfacts.New(func(_ context.Context, argv []string) orcaterm.Result {
		switch strings.Join(argv, " ") {
		case "repo list --json":
			return orcaterm.Result{Stdout: repos}
		case "worktree list --json --limit 5000":
			return orcaterm.Result{Stdout: trees}
		}
		return orcaterm.Result{Code: 3}
	})
	facts.LookPath = func(string) (string, error) { return "/opt/orca/bin/orca", nil }

	orca := &fakeOrcaRunner{tree: tree, agent: "codex", screen: []string{"  Worked for 33s • 16:32", "› Ask Codex to do anything", "  GPT-6-Sol high · ~/w · y", "  ? for shortcuts"}}
	prev := orcaRunner
	orcaRunner = func(string) orcaterm.Runner { return orca.run }
	t.Cleanup(func() { orcaRunner = prev })

	resp := platformResponse3534(t, `{"data":{"myApp":{"id":"app-1"},
		"agentTeamHost":{"hostId":"host-1","label":"box","pollIntervalSeconds":30,"deliveryEnabled":true},
		"hostSetup":{"source":"SERVER","assignments":[
			{"hostId":"host-1","workerId":"wkr-judy","worker":{"name":"Judy"},"workdir":"hadron-cli/judy","family":"claude","model":null,"effort":null,"accountProfile":"work"}]}}}`)
	var events []hostpoller.Event
	emit := func(e hostpoller.Event) { events = append(events, e) }
	hostDir, last := t.TempDir(), &lastFacts{}
	refresh := func(ctx context.Context) (*hostpoller.Config, error) {
		return platformConfig(ctx, resp, hostcred.Entry{AppID: "app-1", HostID: "host-1"}, facts, "/opt/orca/bin/orca", hostDir, emit, last), nil
	}
	cfg, _ := refresh(context.Background())
	srv, calls := deliveryFake(t, bodies)
	srv.now = time.Now // a batch's proof life counts from its read; the fixture's fixed clock is long past
	p := hostpoller.New(cfg, stepRegistrar{workerID: "wkr-judy"}, nil, hostpoller.EmptyState(), "", emit)
	p.SetPlatformRefresh(refresh)
	wireDelivery(p, cfg, srv, emit)
	return &accountsHoldHost3534{p: p, orca: orca, calls: calls, events: func() []hostpoller.Event { return append([]hostpoller.Event{}, events...) }}
}

func (h *accountsHoldHost3534) poll(t *testing.T) {
	t.Helper()
	if err := h.p.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.p.Wait()
}

func (h *accountsHoldHost3534) count(kind string) int {
	n := 0
	for _, e := range h.events() {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func (h *accountsHoldHost3534) acks() int {
	n := 0
	for _, c := range h.calls() {
		if c.op == "AcknowledgeWakes" || c.op == "AcknowledgeDeliveryBatches" {
			n++
		}
	}
	return n
}

const batch3534 = `{"data":{"deliveryBatches":{"batches":[{"id":"PROOF-3534-SECRET","worker":{"id":"wkr-judy"},
 "text":"[hadron chat #5] Ada: hi","deliverAfter":"2026-10-19T11:58:00Z","busyDeadline":"2026-10-19T12:08:00Z",
 "interrupt":false,"overflow":0,"ranges":[{"channel":{"id":"ch1"},"incarnation":2,"fromSeq":4,"throughSeq":5,"seqs":[5]}]}],
 "pageInfo":{"hasNextPage":false,"endCursor":"c1"}}}}`

// cli#3534, end to end: the real accounts loader, the platform refresh and the poller's wake and batch
// delivery. A valid `tool: codex` account delivers into Codex; a corrupted file holds every wake and batch,
// types and acknowledges nothing, and says one held event across repeated polls; restored, delivery resumes
// with codex.
func TestAccountReadFailureHoldsDeliveryEndToEnd3534(t *testing.T) {
	path := accountsHome3534(t)
	if err := os.WriteFile(path, []byte(goodAccounts3534), 0600); err != nil {
		t.Fatal(err)
	}
	wake := strings.ReplaceAll(stepWakePage(time.Now().UTC()), `"wkr1"`, `"wkr-judy"`)
	h := newAccountsHoldHost3534(t, map[string][]string{
		// poll 1 valid: a batch; polls 2-4 corrupt: a batch and a wake each; poll 5 restored: a wake.
		"DeliveryBatches":            {batch3534, batch3534, batch3534, batch3534, stepNoBatches},
		"DueWakes":                   {stepNoWakes, wake, wake, wake, wake},
		"AcknowledgeDeliveryBatches": {`{"data":{"acknowledgeDeliveryBatches":{"acknowledged":1,"unchanged":0}}}`},
		"AcknowledgeWakes":           {stepAcked},
	})

	h.poll(t)
	if sent := h.orca.sends(); len(sent) != 1 || sent[0] != "[hadron chat #5] Ada: hi" {
		t.Fatalf("a valid codex account delivers the batch; sent %q, events %+v", sent, h.events())
	}
	if h.acks() != 1 {
		t.Fatalf("the typed batch is acknowledged once; acks %d", h.acks())
	}

	if err := os.WriteFile(path, []byte("accounts: [broken "+secret3534), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		h.poll(t)
	}
	if sent := h.orca.sends(); len(sent) != 1 {
		t.Fatalf("nothing is typed while the account is unavailable; sent %q", sent)
	}
	if h.acks() != 1 {
		t.Fatalf("nothing held is acknowledged; acks %d", h.acks())
	}
	if n := h.count("delivery-account-unavailable"); n != 1 {
		t.Fatalf("one held event across three polls of wakes and batches, got %d: %+v", n, h.events())
	}
	if n := h.count("accounts-unavailable"); n != 1 {
		t.Fatalf("one accounts-file event for the unchanged failure, got %d", n)
	}
	for _, e := range h.events() {
		if strings.Contains(e.Detail, secret3534) || strings.Contains(e.Detail, path) {
			t.Fatalf("event %s leaks the file: %+v", e.Kind, e)
		}
	}

	if err := os.WriteFile(path, []byte(goodAccounts3534), 0600); err != nil {
		t.Fatal(err)
	}
	h.poll(t)
	sent := h.orca.sends()
	if len(sent) != 2 || !strings.HasPrefix(sent[1], "[hadron tick]") {
		t.Fatalf("restored, the held wake is delivered into Codex; sent %q", sent)
	}
	if h.acks() != 2 {
		t.Fatalf("the delivered wake is acknowledged; acks %d", h.acks())
	}
}
