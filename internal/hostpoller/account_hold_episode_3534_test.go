package hostpoller

import (
	"context"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/delivery"
	"github.com/hadron-memory/hadron-cli/internal/hostfacts"
)

const heldDetail3534 = "Delivery held: the assigned account tool is unavailable; fix the local accounts file or assignment."

// episodeFixture3534 is a platform host with Iris and Ada, each naming an account the accounts file lacks,
// and a due wake plus a due batch, every poll, for each of them and for a worker this host does not register.
func episodeFixture3534(t *testing.T) (*platformFixture3237, *fakeDeliverer, *fakeWakeDeliverer) {
	t.Helper()
	ada := Assignment{WorkerID: "w-ada", WorkerName: "Ada", Workdir: "hadron-server/ada", Family: "claude", Account: "other"}
	fx := newPlatform3237(t, iris3237(), ada)
	fx.tree("r1", "/orca/hadron-cli/iris")
	fx.tree("r2", "/orca/hadron-server/ada")
	src := &fakeBatches{}
	for i := 0; i < 64; i++ {
		src.queue = append(src.queue, []delivery.Batch{batchFor("id-w-iris", i%20), batchFor("id-w-ada", i%20), batchFor("id-ghost", i%20)})
	}
	d, wd := &fakeDeliverer{}, &fakeWakeDeliverer{}
	fx.p.EnableDelivery(src, d)
	fx.p.EnableWakes(&fakeWakes{page: WakePage{Wakes: []delivery.Wake{wakeFor("id-w-iris"), wakeFor("id-w-ada"), wakeFor("id-ghost")}}}, wd)
	return fx, d, wd
}

func (fx *platformFixture3237) events3534(kind string) []Event {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	var out []Event
	for _, e := range fx.logs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func heldFor3534(fx *platformFixture3237, worker string) int {
	n := 0
	for _, e := range fx.events3534("delivery-account-unavailable") {
		if e.WorkerID == worker {
			n++
		}
	}
	return n
}

func toWorker3534(d *fakeDeliverer, wd *fakeWakeDeliverer, worker string) int {
	n := 0
	for _, x := range d.deliveries() {
		if x.batch.WorkerID == worker {
			n++
		}
	}
	for _, x := range wd.deliveries() {
		if x.wake.WorkerID == worker {
			n++
		}
	}
	return n
}

// cli#3534: repeated wakes and batches for one held worker yield exactly one delivery-account-unavailable,
// with the worker ID and the fixed detail; a second held worker gets its own; an unregistered worker still
// gets delivery-skipped; nothing for a held worker is delivered.
func TestOneHeldEventPerWorkerPerEpisode3534(t *testing.T) {
	fx, d, wd := episodeFixture3534(t)
	for i := 0; i < 3; i++ {
		step(t, fx.p)
	}
	for _, w := range []string{"id-w-iris", "id-w-ada"} {
		if n := heldFor3534(fx, w); n != 1 {
			t.Fatalf("%s: %d delivery-account-unavailable events over 3 polls, want 1: %+v", w, n, fx.events3534("delivery-account-unavailable"))
		}
		if n := toWorker3534(d, wd, w); n != 0 {
			t.Fatalf("%s: %d deliveries while held, want none", w, n)
		}
	}
	for _, e := range fx.events3534("delivery-account-unavailable") {
		if e.Detail != heldDetail3534 {
			t.Fatalf("detail %q, want the fixed %q", e.Detail, heldDetail3534)
		}
	}
	skipped := fx.events3534("delivery-skipped")
	if len(skipped) == 0 {
		t.Fatal("an unregistered worker's wakes and batches still log delivery-skipped")
	}
	for _, e := range skipped {
		if strings.Contains(e.Detail, "account") {
			t.Fatalf("delivery-skipped is for unregistered workers only now: %q", e.Detail)
		}
	}
}

// Recovery delivers normally and ends the episode; a later failure starts a new one, which is said again.
func TestHeldEpisodeEndsAtRecoveryAndRestartsAtRefailure3534(t *testing.T) {
	fx, d, wd := episodeFixture3534(t)
	step(t, fx.p)
	step(t, fx.p)
	fx.mu.Lock()
	fx.accts.Entries["work"] = hostfacts.Entry{Family: "claude", AgentTool: "codex"}
	fx.mu.Unlock()
	step(t, fx.p)
	if toWorker3534(d, wd, "id-w-iris") == 0 {
		t.Fatal("a resolvable account delivers again")
	}
	for _, x := range d.deliveries() {
		if x.batch.WorkerID == "id-w-iris" && x.to.TUI != "codex" {
			t.Fatalf("recovered delivery used tool %q, want codex", x.to.TUI)
		}
	}
	if n := heldFor3534(fx, "id-w-iris"); n != 1 {
		t.Fatalf("recovery says nothing new; got %d events", n)
	}
	fx.mu.Lock()
	delete(fx.accts.Entries, "work")
	fx.mu.Unlock()
	step(t, fx.p)
	step(t, fx.p)
	if n := heldFor3534(fx, "id-w-iris"); n != 2 {
		t.Fatalf("a re-failure after recovery is a new episode: want 2 events, got %d", n)
	}
	if n := heldFor3534(fx, "id-w-ada"); n != 1 {
		t.Fatalf("Ada's unbroken episode is said once; got %d", n)
	}
}

// A worker removed from the assignments loses its episode: placed again and still unresolved, it is said again.
func TestRemovedWorkerForgetsItsEpisode3534(t *testing.T) {
	fx, _, _ := episodeFixture3534(t)
	step(t, fx.p)
	fx.mu.Lock()
	all := fx.assign
	fx.assign = []Assignment{all[0]}
	fx.mu.Unlock()
	step(t, fx.p)
	fx.mu.Lock()
	fx.assign = all
	fx.mu.Unlock()
	step(t, fx.p)
	if n := heldFor3534(fx, "id-w-ada"); n != 2 {
		t.Fatalf("Ada removed and placed again: want 2 events, got %d", n)
	}
	if n := heldFor3534(fx, "id-w-iris"); n != 1 {
		t.Fatalf("Iris stayed held throughout: want 1 event, got %d", n)
	}
}

// The recorded running tool still overrides the hold, so that worker is delivered to and not held.
func TestKnownRunningToolStillDelivers3534(t *testing.T) {
	fx, d, wd := episodeFixture3534(t)
	if err := fx.p.state.recordAgent("id-w-ada", "hadron-server/ada", 7, "", "codex"); err != nil {
		t.Fatal(err)
	}
	step(t, fx.p)
	step(t, fx.p)
	if toWorker3534(d, wd, "id-w-ada") == 0 || heldFor3534(fx, "id-w-ada") != 0 {
		t.Fatalf("a known running tool delivers: deliveries %d, held events %d", toWorker3534(d, wd, "id-w-ada"), heldFor3534(fx, "id-w-ada"))
	}
	if heldFor3534(fx, "id-w-iris") != 1 {
		t.Fatal("Iris, with no recorded tool, is still held once")
	}
}

// BLIND F3: a worker that resolves while delivery is off ends its episode then, so a later hold is said again.
func TestEpisodeEndsWhileDeliveryIsOff3534(t *testing.T) {
	fx, _, _ := episodeFixture3534(t)
	step(t, fx.p)
	off, on := false, true
	fx.mu.Lock()
	fx.set.DeliveryEnabled = &off
	fx.accts.Entries["work"] = hostfacts.Entry{Family: "claude", AgentTool: "codex"}
	fx.mu.Unlock()
	step(t, fx.p)
	fx.mu.Lock()
	delete(fx.accts.Entries, "work")
	fx.set.DeliveryEnabled = &on
	fx.mu.Unlock()
	step(t, fx.p)
	if n := heldFor3534(fx, "id-w-iris"); n != 2 {
		t.Fatalf("resolved while delivery was off, then held again: want 2 events, got %d", n)
	}
}

// omittingServer3534 registers like fakeServer but leaves out the worker named in omit while it is set.
type omittingServer3534 struct {
	*fakeServer
	omit *string
}

func (s omittingServer3534) Register(ctx context.Context, r Registration) (RegisteredHost, error) {
	ans, err := s.fakeServer.Register(ctx, r)
	kept := ans.Workers[:0]
	for _, w := range ans.Workers {
		if w.Name != *s.omit {
			kept = append(kept, w)
		}
	}
	ans.Workers = kept
	return ans, err
}

// LOCAL F1: a registration that leaves a still-assigned, still-unresolved worker out for a poll does not
// end its episode, so its return is not said again.
func TestRegistrationOmissionKeepsTheEpisode3534(t *testing.T) {
	fx, _, _ := episodeFixture3534(t)
	omit := ""
	fx.p.server = omittingServer3534{fakeServer: fx.srv, omit: &omit}
	step(t, fx.p)
	omit = "w-ada"
	step(t, fx.p)
	omit = ""
	step(t, fx.p)
	if n := heldFor3534(fx, "id-w-ada"); n != 1 {
		t.Fatalf("Ada left out of one registration, still assigned and unresolved: want 1 event, got %d", n)
	}
}

// QA P3: the wake path says the hold on its own, with no batch due; it never logs delivery-skipped for a
// registered worker held for its account tool.
func TestWakeOnlyHoldIsSaid3534(t *testing.T) {
	fx := newPlatform3237(t, iris3237())
	fx.tree("r1", "/orca/hadron-cli/iris")
	wd := &fakeWakeDeliverer{}
	fx.p.EnableDelivery(&fakeBatches{}, &fakeDeliverer{})
	fx.p.EnableWakes(&fakeWakes{page: WakePage{Wakes: []delivery.Wake{wakeFor("id-w-iris")}}}, wd)
	for i := 0; i < 3; i++ {
		step(t, fx.p)
	}
	if n := heldFor3534(fx, "id-w-iris"); n != 1 {
		t.Fatalf("wakes only: want 1 held event, got %d", n)
	}
	if n := len(fx.events3534("delivery-skipped")); n != 0 || len(wd.deliveries()) != 0 {
		t.Fatalf("a held wake is neither skipped as unregistered (%d) nor delivered (%d)", n, len(wd.deliveries()))
	}
}

// cli#3566: the batch path says the hold on its own, with no wake due; it never logs delivery-skipped for a
// registered worker held for its account tool, and delivers nothing to it. Batch-only twin of
// TestWakeOnlyHoldIsSaid3534: replacing the batch loop's `miss == missAccountTool` with false sends that
// recipient to delivery-skipped, which only this test notices.
func TestBatchOnlyHoldIsSaid3566(t *testing.T) {
	fx := newPlatform3237(t, iris3237())
	fx.tree("r1", "/orca/hadron-cli/iris")
	src, d := &fakeBatches{}, &fakeDeliverer{}
	for i := 0; i < 3; i++ {
		src.queue = append(src.queue, []delivery.Batch{batchFor("id-w-iris", i)})
	}
	fx.p.EnableDelivery(src, d)
	fx.p.EnableWakes(&fakeWakes{}, &fakeWakeDeliverer{})
	for i := 0; i < 3; i++ {
		step(t, fx.p)
	}
	if n := heldFor3534(fx, "id-w-iris"); n != 1 {
		t.Fatalf("batches only: want 1 held event, got %d", n)
	}
	if n := len(fx.events3534("delivery-skipped")); n != 0 || len(d.deliveries()) != 0 {
		t.Fatalf("a held batch is neither skipped as unregistered (%d) nor delivered (%d)", n, len(d.deliveries()))
	}
}
