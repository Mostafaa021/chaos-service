package recovery

import (
	"context"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage/file"
)

type verifyInjector struct{ verify error }

func (v *verifyInjector) Info() plugins.Info                  { return plugins.Info{Name: "fake.pause"} }
func (v *verifyInjector) ValidateParams(map[string]any) error { return nil }
func (v *verifyInjector) Resolve(context.Context, experiment.Target, map[string]any) ([]plugins.Target, error) {
	return nil, nil
}
func (v *verifyInjector) Inject(context.Context, string, plugins.Target, map[string]any) (plugins.Undo, error) {
	return nil, nil
}
func (v *verifyInjector) Rollback(context.Context, string, plugins.Target, plugins.Undo) error {
	return nil
}
func (v *verifyInjector) Verify(context.Context, string, plugins.Target, plugins.Undo) error {
	return v.verify
}
func (v *verifyInjector) Sweep(context.Context, string) ([]string, error) { return nil, nil }
func (v *verifyInjector) ManualSteps(string, plugins.Target, plugins.Undo) string {
	return "docker unpause inventory-1"
}

// Review finding: cleanup must check the target before it lifts a
// NeedsManualIntervention verdict and frees the lock.
func TestCleanupKeepsNMIWhileTargetStillFaulty(t *testing.T) {
	for _, tc := range []struct {
		name     string
		verify   error
		exitCode int
		clean    bool
		status   string
	}{
		{"still faulty", plugins.ErrStillFaulty, 4, false, "NeedsManualIntervention"},
		{"cannot check an NMI run", plugins.Unavailable(context.DeadlineExceeded), 4, false, "NeedsManualIntervention"},
		{"clean now", nil, 4, true, "Inconclusive"},
		{"crashed run still recovering", context.DeadlineExceeded, 0, true, "Inconclusive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st, err := file.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			rec := &rollback.Record{
				RunID: "r1", Fault: "fake.pause", Final: tc.exitCode == 4, ExitCode: tc.exitCode, CreatedAt: time.Now(),
				Items: []rollback.Item{{Seq: 1, Plugin: "fake.pause", Target: plugins.Target{Name: "inventory-1"},
					Undo: plugins.Undo{"mode": "pause"}, State: rollback.ItemRolledBack}},
			}
			if _, ok, err := st.TryLock(ctx, "docker/inventory-1", "r1", time.Hour); err != nil || !ok {
				t.Fatal(ok, err)
			}
			x := &Runner{Registry: plugins.NewRegistry(&verifyInjector{verify: tc.verify}), Store: st}
			got := x.Run(ctx, rec)
			saved, err := st.LoadRun(ctx, "r1")
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.clean || saved.Status != tc.status {
				t.Fatalf("clean %v status %s; want %v %s", got, saved.Status, tc.clean, tc.status)
			}
			_, freed, _ := st.TryLock(ctx, "docker/inventory-1", "r2", time.Hour)
			if freed != tc.clean {
				t.Fatalf("lock freed = %v, want %v", freed, tc.clean)
			}
		})
	}
}
