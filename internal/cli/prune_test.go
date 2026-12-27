package cli

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/memory"
)

func TestAgeInDays(t *testing.T) {
	for in, want := range map[string]time.Duration{"90d": 90 * 24 * time.Hour, "1d": 24 * time.Hour, "36h": 36 * time.Hour, "999999d": 36500 * 24 * time.Hour} {
		if got, err := parseAge(in); got != want || err != nil {
			t.Errorf("%s: %s, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "d", "90", "0d", "-90d", "-200000d", "23h", "1.5d", "3 months"} {
		if got, err := parseAge(in); err == nil {
			t.Errorf("%q is accepted: %s", in, got)
		}
	}
}

// endedAndDead saves a run that is over, and one that never ended.
func endedAndDead(t *testing.T, s *memory.Store, name string) {
	t.Helper()
	for id, final := range map[string]bool{name: true, name + "-dead": false} {
		if err := s.SaveRun(context.Background(), &rollback.Record{RunID: id, Final: final, Status: "Observing", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPruneSaysWhatWentAndWhatStays(t *testing.T) {
	ctx, s := context.Background(), memory.New()
	endedAndDead(t, s, "old")
	s.Advance(100 * 24 * time.Hour)
	endedAndDead(t, s, "new")
	do := func(dryRun bool) string {
		var out bytes.Buffer
		if err := prune(ctx, &out, s, 90*24*time.Hour, dryRun); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	stays := func() string {
		rs, err := s.ListRuns(ctx, storage.RunFilter{})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(len(rs))
	}
	audited := func() []storage.AuditEntry {
		log, err := s.ListAudit(ctx, storage.AuditFilter{})
		if err != nil {
			t.Fatal(err)
		}
		return log
	}

	if out := do(true); !strings.Contains(out, "would remove 1 run(s)") || !strings.Contains(out, "kept 1 older run(s) that never ended or whose fault may still be active: old-dead\n") {
		t.Errorf("dry run:\n%s", out)
	}
	if n := stays(); n != "4" || len(audited()) != 0 {
		t.Errorf("a dry run left %s runs and wrote %v", n, audited())
	}
	if out := do(false); !strings.Contains(out, "removed 1 run(s)") || !strings.Contains(out, "old-dead") || strings.Contains(out, "new") {
		t.Errorf("%s", out)
	}
	if n, log := stays(), audited(); n != "3" || len(log) != 1 || log[0].Action != "runs.prune" || !strings.HasPrefix(log[0].Detail, "1 that ended before 2") {
		t.Errorf("%s runs stay, audit log %+v", n, log)
	}
	if out := do(false); !strings.Contains(out, "removed 0 run(s)") || len(audited()) != 1 {
		t.Errorf("the second time:\n%s", out)
	}
}

// stopped is a store in which somebody presses Ctrl+C after 100 runs are gone.
type stopped struct {
	*memory.Store
	stop func()
}

func (s stopped) Prune(ctx context.Context, _ time.Time, _ bool) (int, error) {
	s.stop()
	return 100, ctx.Err()
}

func (s stopped) Audit(ctx context.Context, e storage.AuditEntry) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.Store.Audit(ctx, e)
}

func TestAStoppedPruneIsInTheAuditLog(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := stopped{memory.New(), cancel}
	var out bytes.Buffer
	if err := prune(ctx, &out, s, 90*24*time.Hour, false); err == nil || !strings.Contains(out.String(), "removed 100 run(s)") {
		t.Errorf("%v\n%s", err, out.String())
	}
	log, err := s.ListAudit(context.Background(), storage.AuditFilter{})
	if err != nil || len(log) != 1 || !strings.HasPrefix(log[0].Detail, "100 that ended before") {
		t.Errorf("audit log %+v, %v", log, err)
	}
}

func TestRunsShowsPagesAndHidesNothingUrgent(t *testing.T) {
	ctx, s := context.Background(), memory.New()
	save := func(id string, age time.Duration, final bool) {
		if err := s.SaveRun(ctx, &rollback.Record{RunID: id, Final: final, Status: "Observing", CreatedAt: time.Now().Add(-age)}); err != nil {
			t.Fatal(err)
		}
	}
	save("dead", 9*time.Hour, false)
	s.Advance(2 * rollback.StaleAfter)
	save("goes-on", 8*time.Hour, false) // began long ago, and its runner is alive
	for i := range 4 {
		save(fmt.Sprintf("r%d", i), time.Duration(i)*time.Hour, true)
	}
	page := func(f storage.RunFilter) string {
		var out bytes.Buffer
		if err := printRuns(ctx, &out, s, f); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	first := page(storage.RunFilter{Limit: 2})
	if !strings.Contains(first, "r0") || !strings.Contains(first, "r1") || strings.Contains(first, "r2") || !strings.Contains(first, "older runs: chaosctl runs --before r1\n") {
		t.Errorf("first page:\n%s", first)
	}
	if !strings.Contains(first, "1 run(s) never ended or may still have an active fault: dead\n") {
		t.Errorf("the dead run is not mentioned, or one that goes on is:\n%s", first)
	}
	last := page(storage.RunFilter{Limit: 4, Before: "r1"})
	if strings.Contains(last, "r1") || !strings.Contains(last, "r2") || !strings.Contains(last, "DEAD") || strings.Contains(last, "older runs") || strings.Contains(last, "not in this list") {
		t.Errorf("last page:\n%s", last)
	}
	if all := page(storage.RunFilter{}); strings.Count(all, "\n") != 7 {
		t.Errorf("all:\n%s", all)
	}
}
