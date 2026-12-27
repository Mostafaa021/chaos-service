package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/notify"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/memory"
)

type fakeSender struct {
	mu   sync.Mutex
	sent []string // "team|title"
	last notify.Notice
	fail func(team string) error
}

func (f *fakeSender) Send(_ context.Context, team string, n notify.Notice) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		if err := f.fail(team); err != nil {
			return err
		}
	}
	f.sent, f.last = append(f.sent, team+"|"+n.Title), n
	return nil
}

func (f *fakeSender) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

type newsroom struct {
	*testing.T
	store *memory.Store
	send  *fakeSender
	a     *Announcer
}

func newNewsroom(t *testing.T) *newsroom {
	r := &newsroom{T: t, store: memory.New(), send: &fakeSender{}}
	r.a = r.announcer()
	return r
}

func (r *newsroom) announcer() *Announcer {
	svc := &Service{Store: r.store, Timings: DefaultTimings(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return &Announcer{Service: svc, Sender: r.send, PublicURL: "https://chaos.test/", Retry: time.Minute, Pace: time.Nanosecond}
}

func (r *newsroom) look(want ...string) {
	r.Helper()
	if err := r.a.look(context.Background()); err != nil {
		r.Fatal(err)
	}
	if got := r.send.take(); !slices.Equal(got, want) {
		r.Fatalf("sent %q, want %q", got, want)
	}
}

func (r *newsroom) enqueue(id string, teams ...string) {
	r.Helper()
	j := storage.Job{RunID: id, Kind: storage.JobRun, Name: "slow " + id, Environment: "mesh", Fault: "toxiproxy.latency", TargetKey: id, RequestedBy: "sara"}
	for _, t := range teams {
		j.Approvals = append(j.Approvals, storage.Approval{Team: t})
	}
	if _, _, err := r.store.Enqueue(context.Background(), j); err != nil {
		r.Fatal(err)
	}
}

func (r *newsroom) finish(status string, exit int) {
	r.Helper()
	ctx := context.Background()
	j, err := r.store.Claim(ctx, storage.ClaimRequest{Environment: "mesh", Owner: "a1", Kind: storage.JobRun, Lease: time.Minute, MaxConcurrent: 9})
	if err != nil || j == nil {
		r.Fatal(j, err)
	}
	if err := r.store.Finish(ctx, j.RunID, j.Token, storage.JobResult{Status: status, Reason: "error rate 0.2", ExitCode: exit}); err != nil {
		r.Fatal(err)
	}
}

func TestEveryAskedTeamGetsOneMessage(t *testing.T) {
	r := newNewsroom(t)
	r.enqueue("r1", "Shop", "Pay", "")
	r.look("Shop|Approval needed: slow r1", "Pay|Approval needed: slow r1", "|Approval needed: slow r1")
	n := r.send.last
	if !strings.Contains(n.Text, "sara wants") || !strings.Contains(n.Text, "until an administrator has approved it, for 24 hours") || n.Link != "https://chaos.test/runs/r1" || n.Level != notify.Action {
		t.Fatalf("%+v", n)
	}
	r.look() // once only
	r.a = r.announcer()
	r.look() // also after a restart, and from another server
}

func TestATeamThatAnsweredIsNotAsked(t *testing.T) {
	r := newNewsroom(t)
	r.enqueue("r1", "Shop", "Pay")
	if _, err := r.store.Decide(context.Background(), "r1", storage.Approval{Team: "Shop", By: "kim", Approved: true}); err != nil {
		t.Fatal(err)
	}
	r.look("Pay|Approval needed: slow r1")
}

func TestOnlyBadEndsAreAnnounced(t *testing.T) {
	for _, tc := range []struct {
		status string
		exit   int
		want   string
	}{
		{"Passed", 0, ""}, {"Measured", 0, ""}, {"Inconclusive", 2, ""}, {"Rejected", 2, ""}, {"Error", 3, ""},
		{"Failed", 1, "|Weakness found: slow r1"},
		{"NeedsManualIntervention", 4, "|Needs attention: slow r1"},
	} {
		r := newNewsroom(t)
		r.enqueue("r1")
		r.look() // a waiting run is no news
		r.finish(tc.status, tc.exit)
		if tc.want == "" {
			r.look()
			continue
		}
		r.look(tc.want)
		if f := r.send.last.Facts; f[len(f)-1] != (notify.Fact{Name: "Reason", Value: "error rate 0.2"}) {
			t.Fatalf("%+v", f)
		}
		r.look()
	}
}

func TestAnotherFailedRollbackIsAnnouncedAgain(t *testing.T) {
	r := newNewsroom(t)
	r.enqueue("r1")
	r.finish("NeedsManualIntervention", 4)
	r.look("|Needs attention: slow r1")
	if _, err := r.store.RequestRecovery(context.Background(), "r1"); err != nil {
		t.Fatal(err)
	}
	r.look()
	r.store.Advance(time.Second)
	r.finish("NeedsManualIntervention", 4)
	r.look("|Needs attention: slow r1")
}

func TestStopEverythingIsAnnouncedOnceEachTime(t *testing.T) {
	r := newNewsroom(t)
	ctx := context.Background()
	for range 2 {
		if _, err := r.store.ActivateKillSwitch(ctx, "kim", "wrong database"); err != nil {
			t.Fatal(err)
		}
		r.look("|Everything was stopped")
		r.look()
		if err := r.store.ResetKillSwitch(ctx); err != nil {
			t.Fatal(err)
		}
		r.store.Advance(time.Second)
	}
	if n := r.send.last; !strings.Contains(n.Text, "kim pressed") || n.Facts[0].Value != "wrong database" {
		t.Fatalf("%+v", n)
	}
}

func TestOldNewsIsNotSent(t *testing.T) { // messages were switched on later, or Teams was away for too long
	r := newNewsroom(t)
	r.enqueue("r1", "Shop")
	r.enqueue("r2")
	r.finish("Failed", 1)
	if _, err := r.store.ActivateKillSwitch(context.Background(), "kim", "x"); err != nil {
		t.Fatal(err)
	}
	r.store.Advance(newsFor + time.Second)
	r.look()
}

func TestAFailedMessageIsTriedAgainAndHoldsNothingBack(t *testing.T) {
	r := newNewsroom(t)
	r.send.fail = func(team string) error {
		if team == "Shop" {
			return errors.New("Teams answered 500")
		}
		return nil
	}
	r.enqueue("r1", "Shop")
	r.enqueue("r2", "Pay")
	r.look("Pay|Approval needed: slow r2")
	r.send.fail = nil
	r.look() // not yet
	r.store.Advance(r.a.Retry)
	r.look("Shop|Approval needed: slow r1")
}

func TestManyServersSendEachMessageOnce(t *testing.T) {
	r := newNewsroom(t)
	for i := range 10 {
		r.enqueue(fmt.Sprintf("r%d", i), "Shop")
	}
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for range 4 {
		a := r.announcer()
		a.Every = time.Millisecond
		wg.Go(func() { a.Run(ctx) })
	}
	for range 500 {
		r.send.mu.Lock()
		n := len(r.send.sent)
		r.send.mu.Unlock()
		if n >= 10 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	stop()
	wg.Wait()
	got := r.send.take()
	slices.Sort(got)
	if len(got) != 10 || len(slices.Compact(got)) != 10 {
		t.Fatalf("%q", got)
	}
}

func TestATrafficSearchIsNotCalledAFault(t *testing.T) {
	r := newNewsroom(t)
	r.a.PublicURL = ""
	now := time.Now()
	got := r.a.newsOf(storage.Job{RunID: "r1", State: storage.JobDone, Status: "Failed", ExitCode: 1, FinishedAt: &now}, now)
	if len(got) != 1 || !strings.Contains(got[0].Text, "less extra traffic") || got[0].Link != "" {
		t.Fatalf("%+v", got)
	}
}
