package file_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/rollback"

	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/file"
	"github.com/Mostafaa021/chaos-service/internal/storage/storagetest"
)

func TestConformance(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store {
		s, err := file.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}

// Review finding: one corrupt record must not break listing, cleanup --all
// or idempotency lookups for every other run.
func TestCorruptRecordIsSkipped(t *testing.T) {
	dir := t.TempDir()
	s, err := file.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var warned []string
	s.Warnf = func(f string, a ...any) { warned = append(warned, fmt.Sprintf(f, a...)) }
	ctx := context.Background()
	if err := s.SaveRun(ctx, &rollback.Record{RunID: "good", IdempotencyKey: "k1", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "runs", "bad.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListRuns(ctx, storage.RunFilter{})
	if err != nil || len(all) != 1 || all[0].RunID != "good" {
		t.Fatalf("ListRuns = %v, %v; want only the good record", all, err)
	}
	if r, err := s.FindRunByKey(ctx, "k1"); err != nil || r == nil {
		t.Fatalf("FindRunByKey = %v, %v", r, err)
	}
	if len(warned) == 0 || !strings.Contains(warned[0], "bad.json") {
		t.Fatalf("warnings %q", warned)
	}
}

// Review finding: a takeover that crashed while holding the takeover mutex
// must not block the target forever, and must never move a lock it does not own.
func TestTakeOverNeverMovesForeignLockAndRecoversFromCrash(t *testing.T) {
	dir := t.TempDir()
	s, err := file.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, ok, err := s.TryLock(ctx, "t", "y", time.Minute); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := s.TakeOverLock(ctx, "t", "x", "a", time.Minute); err != nil || ok {
		t.Fatalf("takeover from the wrong holder: %v %v", ok, err)
	}
	if held, ok, _ := s.TryLock(ctx, "t", "b", time.Minute); ok || held.RunID != "y" {
		t.Fatalf("y's lock must be untouched, held by %q", held.RunID)
	}
	// A crashed takeover left its mutex behind, already expired.
	mu := filepath.Join(dir, "locks", "t.lock.takeover")
	old, _ := json.Marshal(storage.Lock{Key: "t", RunID: "dead", ExpiresAt: time.Now().Add(-time.Minute)})
	if err := os.WriteFile(mu, old, 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.TakeOverLock(ctx, "t", "y", "a", time.Minute); ok {
		t.Fatal("first attempt should lose to the leftover mutex")
	}
	if ok, err := s.TakeOverLock(ctx, "t", "y", "a", time.Minute); err != nil || !ok {
		t.Fatalf("second attempt should take over: %v %v", ok, err)
	}
}

// Nobody knows what a run left behind whose record can't be read.
func TestPruneKeepsTheReportOfADamagedRecord(t *testing.T) {
	dir := t.TempDir()
	s, err := file.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Warnf = nil
	ctx := context.Background()
	for _, id := range []string{"bad", "refused"} {
		if err := s.SaveReport(ctx, id, []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "runs", "bad.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Prune(ctx, time.Now().Add(time.Hour), false); n != 1 || err != nil {
		t.Fatalf("removed %d, %v; want only the refused one", n, err)
	}
	if _, err := s.LoadReport(ctx, "bad"); err != nil {
		t.Fatal(err)
	}
}
