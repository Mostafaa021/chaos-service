// Package storagetest is the conformance suite every storage provider must
// pass. A new provider (PostgreSQL, MongoDB, Neo4j, ...) is done when
//
//	func TestConformance(t *testing.T) { storagetest.Run(t, openMyStore) }
//
// passes. Give it a store of its own: the tests of Prune remove every run that
// has ended. What earlier test runs left there does not disturb it.
package storagetest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

var seq atomic.Int64

// id returns an ID unique to this process and test run.
func id(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano()%1e9, seq.Add(1))
}

// Run runs every conformance test against stores returned by open.
func Run(t *testing.T, open func(t *testing.T) storage.Store) {
	tests := []struct {
		name string
		fn   func(*testing.T, storage.Store)
	}{
		{"RunRoundTrip", runRoundTrip},
		{"SaveReplacesItems", saveReplacesItems},
		{"SaveSetsHeartbeat", saveSetsHeartbeat},
		{"LoadMissingIsNotFound", loadMissing},
		{"ListNewestFirst", listNewestFirst},
		{"ListPageByPage", listPages},
		{"ListWhatNeedsCleanup", listNeedsCleanup},
		{"PruneRemovesWhatEndedBefore", prune},
		{"PruneKeepsWhatMayStillBeBroken", pruneKeeps},
		{"FindByKey", findByKey},
		{"Reports", reports},
		{"LockLifecycle", lockLifecycle},
		{"TakeOverIsCompareAndSwap", takeOverCAS},
		{"ConcurrentTryLockHasOneWinner", concurrentTryLock},
		{"ConcurrentTakeOverHasOneWinner", concurrentTakeOver},
		{"ReleaseLocksHeldBy", releaseHeldBy},
		{"ConcurrentSavesOfOneRun", concurrentSaves},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := open(t)
			t.Cleanup(func() { _ = s.Close() })
			tc.fn(t, s)
		})
	}
}

var ctx = context.Background()

func sampleRecord(runID string) *rollback.Record {
	r := &rollback.Record{
		RunID: runID, IdempotencyKey: "job:" + runID, Experiment: "exp", Version: "abc123",
		Environment: "staging", Fault: "kubernetes.pod-kill",
		Params:      map[string]any{"gracePeriodSeconds": float64(0), "nested": map[string]any{"a": "b"}},
		Target:      experiment.Target{Kind: "kubernetes", Namespace: "payments", Selector: map[string]string{"app": "pay"}},
		KubeContext: "staging", Status: "Injecting", PID: 4242,
		CreatedAt: time.Now().UTC().Truncate(time.Millisecond),
	}
	for _, n := range []string{"pod-a", "pod-b"} {
		i := r.AddIntent("kubernetes.pod-kill", plugins.Target{
			Kind: "kubernetes", ID: "payments/" + n, Name: n, Ready: true, OptedIn: true,
			Meta: map[string]string{"uid": "u-" + n},
		})
		r.Items[i].Undo = plugins.Undo{"pod": n}
		r.Items[i].State = rollback.ItemApplied
	}
	r.Items[1].Attempts, r.Items[1].LastError = 2, "transient"
	return r
}

func sameTime(a, b time.Time) bool { return a.Sub(b).Abs() < time.Millisecond }

func runRoundTrip(t *testing.T, s storage.Store) {
	want := sampleRecord(id("rt"))
	if err := s.SaveRun(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadRun(ctx, want.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if !sameTime(got.CreatedAt, want.CreatedAt) || !sameTime(got.UpdatedAt, want.UpdatedAt) {
		t.Fatalf("times: got %v/%v want %v/%v", got.CreatedAt, got.UpdatedAt, want.CreatedAt, want.UpdatedAt)
	}
	got.CreatedAt, got.UpdatedAt = want.CreatedAt, want.UpdatedAt
	for i := range got.Items {
		if !sameTime(got.Items[i].UpdatedAt, want.Items[i].UpdatedAt) {
			t.Fatalf("item %d time differs", i)
		}
		got.Items[i].UpdatedAt = want.Items[i].UpdatedAt
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip differs\n got: %+v\nwant: %+v", got, want)
	}
}

func saveReplacesItems(t *testing.T, s storage.Store) {
	r := sampleRecord(id("rep"))
	must(t, s.SaveRun(ctx, r))
	r.Items = r.Items[:1]
	r.Items[0].State = rollback.ItemRolledBack
	r.Status, r.Final, r.ExitCode, r.Reason = "Passed", true, 0, "ok"
	must(t, s.SaveRun(ctx, r))
	got, err := s.LoadRun(ctx, r.RunID)
	must(t, err)
	if len(got.Items) != 1 || got.Items[0].State != rollback.ItemRolledBack || !got.Final || got.Status != "Passed" {
		t.Fatalf("second save did not replace the first: %+v", got)
	}
}

func saveSetsHeartbeat(t *testing.T, s storage.Store) {
	r := sampleRecord(id("hb"))
	r.UpdatedAt = time.Time{}
	must(t, s.SaveRun(ctx, r))
	now, err := s.Now(context.Background())
	must(t, err)
	if now.Sub(r.UpdatedAt).Abs() > 5*time.Second {
		t.Fatalf("SaveRun must set UpdatedAt to now, got %v", r.UpdatedAt)
	}
	got, err := s.LoadRun(ctx, r.RunID)
	must(t, err)
	if !got.Alive(now) {
		t.Fatal("a just-saved, non-final record must look alive")
	}
}

func loadMissing(t *testing.T, s storage.Store) {
	if _, err := s.LoadRun(ctx, id("missing")); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func listNewestFirst(t *testing.T, s storage.Store) {
	prefix := id("list")
	base := time.Now().UTC().Truncate(time.Millisecond)
	for i, age := range []time.Duration{2 * time.Hour, 0, time.Hour} {
		r := sampleRecord(fmt.Sprintf("%s-%d", prefix, i))
		r.CreatedAt = base.Add(-age)
		must(t, s.SaveRun(ctx, r))
	}
	all, err := s.ListRuns(ctx, storage.RunFilter{})
	must(t, err)
	want := []string{prefix + "-1", prefix + "-2", prefix + "-0"}
	if got := idsOf(all, prefix); !reflect.DeepEqual(got, want) {
		t.Fatalf("order %v, want newest first %v", got, want)
	}
}

// idsOf returns those with the prefix: other tests use the same store.
func idsOf(rs []*rollback.Record, prefix string) (ids []string) {
	for _, r := range rs {
		if strings.HasPrefix(r.RunID, prefix) {
			ids = append(ids, r.RunID)
		}
	}
	return ids
}

func listPages(t *testing.T, s storage.Store) {
	prefix := id("page")
	at := time.Now().UTC().Add(time.Hour).Truncate(time.Millisecond) // newer than what other tests left
	var want []string
	for i := range 5 {
		r := sampleRecord(fmt.Sprintf("%s-%d", prefix, i))
		r.CreatedAt = at.Add(-time.Duration(i/2) * time.Minute) // two of them at the same moment
		must(t, s.SaveRun(ctx, r))
		want = append(want, r.RunID)
	}
	var got []string
	f := storage.RunFilter{Limit: 2}
	for len(got) < 5 {
		page, err := s.ListRuns(ctx, f)
		must(t, err)
		if len(page) == 0 || len(page) > 2 || len(page[0].Items) != 2 {
			t.Fatalf("page of %d after %v", len(page), got)
		}
		got = append(got, idsOf(page, prefix)...)
		f.Before = page[len(page)-1].RunID
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want each once: %v", got, want)
	}
	if _, err := s.ListRuns(ctx, storage.RunFilter{Before: id("nobody")}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("before a run that doesn't exist: %v", err)
	}
}

// inStates saves one run for each way in which a run can end, or not end.
func inStates(t *testing.T, s storage.Store, prefix string) (clean, open []string) {
	t.Helper()
	for name, change := range map[string]func(*rollback.Record){
		"clean":      func(r *rollback.Record) { r.Final = true },
		"nothing":    func(r *rollback.Record) { r.Final, r.ExitCode, r.Items = true, 2, nil },
		"unfinished": func(*rollback.Record) {},
		"manual":     func(r *rollback.Record) { r.Final, r.ExitCode = true, 4 },
		"intent":     func(r *rollback.Record) { r.Final, r.Items[1].State = true, rollback.ItemIntent },
		"applied":    func(r *rollback.Record) { r.Final, r.Items[1].State = true, rollback.ItemApplied },
		"failed":     func(r *rollback.Record) { r.Final, r.Items[1].State = true, rollback.ItemFailed },
	} {
		r := sampleRecord(prefix + "-" + name)
		for i := range r.Items {
			r.Items[i].State = rollback.ItemRolledBack
		}
		change(r)
		must(t, s.SaveRun(ctx, r))
		must(t, s.SaveReport(ctx, r.RunID, []byte(`{}`)))
		if name == "clean" || name == "nothing" {
			clean = append(clean, r.RunID)
		} else {
			open = append(open, r.RunID)
		}
	}
	slices.Sort(open)
	return clean, open
}

func listNeedsCleanup(t *testing.T, s storage.Store) {
	prefix := id("open")
	_, want := inStates(t, s, prefix)
	rs, err := s.ListRuns(ctx, storage.RunFilter{NeedsCleanup: true})
	must(t, err)
	got := idsOf(rs, prefix)
	slices.Sort(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func hasRun(t *testing.T, s storage.Store, runID string) (record, report bool) {
	t.Helper()
	_, err := s.LoadRun(ctx, runID)
	_, err2 := s.LoadReport(ctx, runID)
	for _, e := range []error{err, err2} {
		if e != nil && !errors.Is(e, storage.ErrNotFound) {
			t.Fatal(e)
		}
	}
	return err == nil, err2 == nil
}

func prune(t *testing.T, s storage.Store) {
	ended := func(r *rollback.Record) string {
		r.Items, r.Final = nil, true
		must(t, s.SaveRun(ctx, r))
		must(t, s.SaveReport(ctx, r.RunID, []byte(`{}`)))
		return r.RunID
	}
	old, refused := ended(sampleRecord(id("old"))), id("refused")
	must(t, s.SaveReport(ctx, refused, []byte(`{}`))) // refused: a report, and no record
	time.Sleep(50 * time.Millisecond)
	before, err := s.Now(ctx)
	must(t, err)
	time.Sleep(50 * time.Millisecond)
	long := sampleRecord(id("long"))
	long.CreatedAt = before.Add(-240 * time.Hour) // began long ago, ended just now
	newer := ended(long)

	want, err := s.Prune(ctx, before, true)
	must(t, err)
	if record, report := hasRun(t, s, old); want < 2 || !record || !report {
		t.Fatalf("a dry run says %d; record %v, report %v", want, record, report)
	}
	n, err := s.Prune(ctx, before, false)
	must(t, err)
	if n != want {
		t.Fatalf("removed %d, the dry run said %d", n, want)
	}
	for runID, stays := range map[string]bool{old: false, refused: false, newer: true} {
		if record, report := hasRun(t, s, runID); record != stays || report != stays {
			t.Errorf("%s: record %v, report %v", runID, record, report)
		}
	}
	if n, err := s.Prune(ctx, before, false); n != 0 || err != nil {
		t.Fatalf("the second time: %d, %v", n, err)
	}
}

func pruneKeeps(t *testing.T, s storage.Store) {
	clean, open := inStates(t, s, id("keep"))
	now, err := s.Now(ctx)
	must(t, err)
	_, err = s.Prune(ctx, now.Add(time.Hour), false) // everything is old
	must(t, err)
	for _, runID := range clean {
		if record, report := hasRun(t, s, runID); record || report {
			t.Errorf("%s is still there", runID)
		}
	}
	for _, runID := range open {
		if record, report := hasRun(t, s, runID); !record || !report {
			t.Errorf("%s: record %v, report %v", runID, record, report)
		}
	}
}

func findByKey(t *testing.T, s storage.Store) {
	key := id("key")
	old, newer := sampleRecord(id("fk")), sampleRecord(id("fk"))
	old.IdempotencyKey, newer.IdempotencyKey = key, key
	old.CreatedAt = newer.CreatedAt.Add(-time.Hour)
	must(t, s.SaveRun(ctx, old))
	must(t, s.SaveRun(ctx, newer))
	got, err := s.FindRunByKey(ctx, key)
	must(t, err)
	if got == nil || got.RunID != newer.RunID {
		t.Fatalf("want newest run %s, got %+v", newer.RunID, got)
	}
	if r, err := s.FindRunByKey(ctx, id("nokey")); r != nil || err != nil {
		t.Fatalf("unknown key: %v %v", r, err)
	}
	if r, err := s.FindRunByKey(ctx, ""); r != nil || err != nil {
		t.Fatalf("empty key must match nothing: %v %v", r, err)
	}
}

func reports(t *testing.T, s storage.Store) {
	rid := id("rp")
	if _, err := s.LoadReport(ctx, rid); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	big := `{"runId":"` + rid + `","events":"` + strings.Repeat("x", 200_000) + `"}`
	must(t, s.SaveReport(ctx, rid, []byte(`{"v":1}`)))
	must(t, s.SaveReport(ctx, rid, []byte(big)))
	got, err := s.LoadReport(ctx, rid)
	must(t, err)
	if string(got) != big {
		t.Fatalf("report not replaced or truncated (%d bytes, want %d)", len(got), len(big))
	}
}

func lockLifecycle(t *testing.T, s storage.Store) {
	key, a, b := id("lk"), id("runA"), id("runB")
	l, ok, err := s.TryLock(ctx, key, a, time.Minute)
	must(t, err)
	if !ok || l.RunID != a || l.Key != key {
		t.Fatalf("first TryLock: %+v %v", l, ok)
	}
	if d := l.ExpiresAt.Sub(l.AcquiredAt); d < 59*time.Second || d > 61*time.Second {
		t.Fatalf("ExpiresAt - AcquiredAt = %v, want the TTL (1m)", d)
	}
	if l.Expired(clock(t, s)) {
		t.Fatal("fresh lock reported expired")
	}
	l, ok, err = s.TryLock(ctx, key, b, time.Minute)
	must(t, err)
	if ok || l.RunID != a {
		t.Fatalf("second run must see holder %s, got %+v ok=%v", a, l, ok)
	}
	if _, ok, _ := s.TryLock(ctx, key, a, time.Minute); !ok {
		t.Fatal("the holder re-locking must succeed")
	}
	must(t, s.ReleaseLock(ctx, key, b)) // not the holder: no-op
	if l, ok, _ := s.TryLock(ctx, key, b, time.Minute); ok || l.RunID != a {
		t.Fatal("release by a non-holder removed the lock")
	}
	must(t, s.ReleaseLock(ctx, key, a))
	must(t, s.ReleaseLock(ctx, key, a)) // idempotent
	if _, ok, _ := s.TryLock(ctx, key, b, time.Minute); !ok {
		t.Fatal("lock not free after release")
	}
	must(t, s.ReleaseLock(ctx, key, b))
}

// clock is the one that locks are written and judged by. The clock of this
// machine may be some milliseconds behind the one of a database.
func clock(t *testing.T, s storage.Store) time.Time {
	t.Helper()
	now, err := s.Now(ctx)
	must(t, err)
	return now
}

func takeOverCAS(t *testing.T, s storage.Store) {
	key, a, b, c := id("to"), id("runA"), id("runB"), id("runC")
	_, ok, err := s.TryLock(ctx, key, a, time.Millisecond)
	must(t, err)
	if !ok {
		t.Fatal("TryLock")
	}
	time.Sleep(5 * time.Millisecond)
	l, ok, err := s.TryLock(ctx, key, b, time.Minute)
	must(t, err)
	if ok || !l.Expired(clock(t, s)) {
		t.Fatalf("TryLock must never take over, even an expired lock: %+v ok=%v", l, ok)
	}
	if ok, err := s.TakeOverLock(ctx, key, c, b, time.Minute); err != nil || ok {
		t.Fatalf("takeover from a run that does not hold the lock must fail: %v %v", ok, err)
	}
	if ok, err := s.TakeOverLock(ctx, key, a, b, time.Minute); err != nil || !ok {
		t.Fatalf("takeover from the holder: %v %v", ok, err)
	}
	l, ok, _ = s.TryLock(ctx, key, c, time.Minute)
	if ok || l.RunID != b || l.Expired(clock(t, s)) {
		t.Fatalf("after takeover the holder is %s with a fresh TTL, got %+v", b, l)
	}
	if ok, _ := s.TakeOverLock(ctx, id("nolock"), a, b, time.Minute); ok {
		t.Fatal("takeover of a missing lock must fail")
	}
	must(t, s.ReleaseLock(ctx, key, b))
}

func concurrentTryLock(t *testing.T, s storage.Store) {
	key := id("ctl")
	var wins atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := range 10 {
		wg.Go(func() {
			if _, ok, err := s.TryLock(ctx, key, fmt.Sprintf("run-%d", i), time.Minute); err != nil {
				errs <- err
			} else if ok {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if wins.Load() != 1 {
		t.Fatalf("%d runs got the lock, want exactly 1", wins.Load())
	}
}

func concurrentTakeOver(t *testing.T, s storage.Store) {
	key, old := id("cto"), id("old")
	_, _, err := s.TryLock(ctx, key, old, time.Millisecond)
	must(t, err)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			if ok, err := s.TakeOverLock(ctx, key, old, fmt.Sprintf("new-%d", i), time.Minute); err == nil && ok {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d takeovers succeeded, want exactly 1", wins.Load())
	}
}

func releaseHeldBy(t *testing.T, s storage.Store) {
	a, b := id("runA"), id("runB")
	k1, k2, k3 := id("k1"), id("k2"), id("k3")
	for _, x := range []struct{ k, r string }{{k1, a}, {k2, a}, {k3, b}} {
		if _, ok, err := s.TryLock(ctx, x.k, x.r, time.Minute); err != nil || !ok {
			t.Fatalf("lock %s: %v", x.k, err)
		}
	}
	got, err := s.ReleaseLocksHeldBy(ctx, a)
	must(t, err)
	if len(got) != 2 || !contains(got, k1) || !contains(got, k2) {
		t.Fatalf("released %v, want %s and %s", got, k1, k2)
	}
	if l, ok, _ := s.TryLock(ctx, k3, a, time.Minute); ok || l.RunID != b {
		t.Fatal("another run's lock was released")
	}
	if got, err := s.ReleaseLocksHeldBy(ctx, id("nobody")); err != nil || len(got) != 0 {
		t.Fatalf("unknown run: %v %v", got, err)
	}
	must(t, s.ReleaseLock(ctx, k3, b))
}

// concurrentSaves: the runner and a heartbeat may save the same run at once;
// the record must stay loadable and whole.
func concurrentSaves(t *testing.T, s storage.Store) {
	base := sampleRecord(id("cs"))
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			r := *base
			r.Items = append([]rollback.Item(nil), base.Items...)
			r.Status = fmt.Sprintf("s%d", i)
			if err := s.SaveRun(ctx, &r); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := s.LoadRun(ctx, base.RunID)
	must(t, err)
	if len(got.Items) != 2 || !strings.HasPrefix(got.Status, "s") {
		t.Fatalf("record mixed or truncated after concurrent saves: %+v", got)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
