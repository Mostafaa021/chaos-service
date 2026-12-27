package docker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

type fakeAPI struct {
	cs      map[string]*Container
	markers map[string]map[string]string
}

func (f *fakeAPI) CreateMarker(_ context.Context, name string, labels map[string]string) error {
	if f.markers == nil {
		f.markers = map[string]map[string]string{}
	}
	f.markers[name] = labels
	return nil
}
func (f *fakeAPI) ListMarkers(_ context.Context, sel map[string]string) ([]Marker, error) {
	var out []Marker
	for n, l := range f.markers {
		ok := true
		for k, v := range sel {
			if l[k] != v {
				ok = false
			}
		}
		if ok {
			out = append(out, Marker{Name: n, Labels: l})
		}
	}
	return out, nil
}
func (f *fakeAPI) RemoveMarker(_ context.Context, name string) error {
	delete(f.markers, name)
	return nil
}

func (f *fakeAPI) List(_ context.Context, labels map[string]string) ([]Container, error) {
	var out []Container
	for _, c := range f.cs {
		match := true
		for k, v := range labels {
			if c.Labels[k] != v {
				match = false
			}
		}
		if match {
			out = append(out, *c)
		}
	}
	return out, nil
}
func (f *fakeAPI) Inspect(_ context.Context, id string) (Container, error) {
	c, ok := f.cs[id]
	if !ok {
		return Container{}, ErrNoSuchContainer
	}
	return *c, nil
}
func (f *fakeAPI) Stop(_ context.Context, id string, _ int) error {
	f.cs[id].State = "exited"
	return nil
}
func (f *fakeAPI) Start(_ context.Context, id string) error   { f.cs[id].State = "running"; return nil }
func (f *fakeAPI) Pause(_ context.Context, id string) error   { f.cs[id].State = "paused"; return nil }
func (f *fakeAPI) Unpause(_ context.Context, id string) error { f.cs[id].State = "running"; return nil }

func fixture() *fakeAPI {
	opt := map[string]string{"svc": "inventory", plugins.OptInLabel: "true"}
	return &fakeAPI{cs: map[string]*Container{
		"a": {ID: "a", Name: "inventory-1", Labels: opt, State: "running", Health: "healthy"},
		"b": {ID: "b", Name: "inventory-2", Labels: opt, State: "running", Health: "starting"},
		"c": {ID: "c", Name: "inventory-3", Labels: map[string]string{"svc": "inventory"}, State: "running"},
	}}
}

func TestResolveEligibility(t *testing.T) {
	api := fixture()
	p := New(func() (API, error) { return api, nil })
	ts, err := p.Resolve(context.Background(), experiment.Target{Kind: "docker", Selector: map[string]string{"svc": "inventory"}}, nil)
	if err != nil || len(ts) != 3 {
		t.Fatalf("%v %v", ts, err)
	}
	got := map[string]bool{}
	for _, tg := range ts {
		got[tg.Name] = tg.Eligible()
	}
	if !got["inventory-1"] || got["inventory-2"] || got["inventory-3"] {
		t.Fatalf("eligibility wrong: %v (want only healthy + opted-in)", got)
	}
}

func TestStopAndPauseRollback(t *testing.T) {
	for _, mode := range []string{"stop", "pause"} {
		t.Run(mode, func(t *testing.T) {
			api := fixture()
			p := New(func() (API, error) { return api, nil })
			tg := plugins.Target{ID: "a", Name: "inventory-1"}
			params := map[string]any{"mode": mode}
			undo, err := p.Inject(context.Background(), "r1", tg, params)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.Verify(context.Background(), "r1", tg, undo); !errors.Is(err, plugins.ErrStillFaulty) {
				t.Fatalf("verify during fault = %v, want ErrStillFaulty", err)
			}
			for i := 0; i < 2; i++ {
				if err := p.Rollback(context.Background(), "r1", tg, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.Verify(context.Background(), "r1", tg, undo); err != nil {
				t.Fatalf("verify after rollback: %v", err)
			}
		})
	}
}

// The rollback record is lost (crash + ephemeral workspace): Sweep, given only
// the run ID, still finds and restores every container the run touched.
func TestSweepRestoresFromRunIDAlone(t *testing.T) {
	api := fixture()
	p := New(func() (API, error) { return api, nil })
	ctx := context.Background()
	for _, id := range []string{"a", "c"} {
		if _, err := p.Inject(ctx, "r1", plugins.Target{ID: id, Name: api.cs[id].Name}, map[string]any{"mode": "stop"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Inject(ctx, "r2", plugins.Target{ID: "b", Name: "inventory-2"}, map[string]any{"mode": "pause"}); err != nil {
		t.Fatal(err)
	}
	got, err := p.Sweep(ctx, "r1")
	if err != nil || len(got) != 2 {
		t.Fatalf("sweep r1: %v %v", got, err)
	}
	if api.cs["a"].State != "running" || api.cs["c"].State != "running" {
		t.Fatal("swept containers not restarted")
	}
	if api.cs["b"].State != "paused" || len(api.markers) != 1 {
		t.Fatal("sweep of r1 touched run r2")
	}
	if again, _ := p.Sweep(ctx, "r1"); len(again) != 0 {
		t.Fatalf("second sweep found %v, want nothing (idempotent)", again)
	}
}

// After rollback restarted the container, a crash is the service failing to
// recover (Failed), not our fault still being active (NeedsManualIntervention).
func TestCrashAfterRestartIsNotStillFaulty(t *testing.T) {
	api := fixture()
	p := New(func() (API, error) { return api, nil })
	ctx := context.Background()
	tg := plugins.Target{ID: "a", Name: "inventory-1"}
	undo, err := p.Inject(ctx, "r1", tg, map[string]any{"mode": "stop"})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Rollback(ctx, "r1", tg, undo); err != nil {
		t.Fatal(err)
	}
	api.cs["a"].State = "exited" // the service crashes on start
	err = p.Verify(ctx, "r1", tg, undo)
	if err == nil || errors.Is(err, plugins.ErrStillFaulty) {
		t.Fatalf("verify = %v, want a plain 'not recovered' error", err)
	}
}

func TestValidateParams(t *testing.T) {
	p := New(nil)
	if err := p.ValidateParams(map[string]any{"mode": "kill"}); err == nil {
		t.Fatal("mode kill should be rejected")
	}
	if err := p.ValidateParams(nil); err != nil {
		t.Fatal(err)
	}
}

// Gap G3: an unreachable daemon is ErrPlatformUnavailable; a removed container is not.
func TestVerifyTellsUnreachableFromGone(t *testing.T) {
	down := New(func() (API, error) { return nil, errors.New("cannot connect to the Docker daemon") })
	if err := down.Verify(context.Background(), "r1", plugins.Target{ID: "a"}, nil); !errors.Is(err, plugins.ErrPlatformUnavailable) {
		t.Fatalf("daemon down: got %v, want ErrPlatformUnavailable", err)
	}
	api := fixture()
	p := New(func() (API, error) { return api, nil })
	err := p.Verify(context.Background(), "r1", plugins.Target{ID: "gone", Name: "gone"}, nil)
	if err == nil || errors.Is(err, plugins.ErrPlatformUnavailable) {
		t.Fatalf("removed container: got %v, want a plain error", err)
	}
}

// Gap G4: a container started (or removed) by someone else mid-run is a lost fault.
func TestCheckActiveNoticesRestartedContainer(t *testing.T) {
	for _, mode := range []string{"stop", "pause"} {
		api := fixture()
		p := New(func() (API, error) { return api, nil })
		ctx := context.Background()
		tg := plugins.Target{ID: "a", Name: "inventory-1"}
		undo, err := p.Inject(ctx, "r1", tg, map[string]any{"mode": mode})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.CheckActive(ctx, "r1", tg, undo); err != nil {
			t.Fatalf("%s: fault in place: %v", mode, err)
		}
		api.cs["a"].State = "running"
		if err := p.CheckActive(ctx, "r1", tg, undo); !errors.Is(err, plugins.ErrFaultLost) {
			t.Fatalf("%s: started by someone: got %v, want ErrFaultLost", mode, err)
		}
		delete(api.cs, "a")
		if err := p.CheckActive(ctx, "r1", tg, undo); !errors.Is(err, plugins.ErrFaultLost) {
			t.Fatalf("%s: removed: got %v, want ErrFaultLost", mode, err)
		}
	}
}

// Phase 2: an agent that lost its lease may roll back late, when the run was
// already recovered and another run holds the same container. It must not end
// the other run's fault, and must not report it as its own.
func TestLateRollbackLeavesAnotherRunsFaultAlone(t *testing.T) {
	for _, mode := range []string{"stop", "pause"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			api := fixture()
			p := New(func() (API, error) { return api, nil })
			tg := plugins.Target{ID: "a", Name: "inventory-1"}
			params := map[string]any{"mode": mode}
			undo1, err := p.Inject(ctx, "r1", tg, params)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.Rollback(ctx, "r1", tg, undo1); err != nil { // recovered by someone else
				t.Fatal(err)
			}
			if _, err := p.Inject(ctx, "r2", tg, params); err != nil {
				t.Fatal(err)
			}
			state := api.cs["a"].State
			if err := p.Rollback(ctx, "r1", tg, undo1); err != nil {
				t.Fatal(err)
			}
			if swept, err := p.Sweep(ctx, "r1"); err != nil || len(swept) != 0 {
				t.Fatalf("sweep of r1 touched %v (%v)", swept, err)
			}
			if api.cs["a"].State != state || len(api.markers) != 1 {
				t.Fatalf("late rollback of r1 ended r2's fault: %s, markers %v", api.cs["a"].State, api.markers)
			}
			if err := p.Verify(ctx, "r1", tg, undo1); err == nil || errors.Is(err, plugins.ErrStillFaulty) {
				t.Fatalf("r2's fault must not count as r1's: %v", err)
			}
		})
	}
}

// expiring injects like a run whose fault ends at until.
func expiring(t *testing.T, api *fakeAPI, runID, id, mode string, until time.Time) {
	t.Helper()
	p := New(func() (API, error) { return api, nil })
	if !until.IsZero() {
		p.ExpireAt(until)
	}
	if _, err := p.Inject(context.Background(), runID, plugins.Target{ID: id, Name: id}, map[string]any{"mode": mode}); err != nil {
		t.Fatal(err)
	}
}

func TestSweepExpiredRestoresOnlyWhatIsPastItsEndTime(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, mode := range []string{"stop", "pause"} {
		for name, tc := range map[string]struct {
			until            time.Time
			removed, undated int
		}{
			"past":        {now.Add(-time.Second), 1, 0},
			"not yet":     {now.Add(time.Second), 0, 0},
			"no end time": {time.Time{}, 0, 1},
		} {
			t.Run(mode+" "+name, func(t *testing.T) {
				api := fixture()
				expiring(t, api, "r1", "a", mode, tc.until)
				removed, undated, err := New(func() (API, error) { return api, nil }).SweepExpired(context.Background(), now)
				if err != nil || len(removed) != tc.removed || len(undated) != tc.undated {
					t.Fatalf("%v %v %v", removed, undated, err)
				}
				if back := api.cs["a"].State == "running"; back != (tc.removed == 1) || len(api.markers) != 1-tc.removed {
					t.Fatalf("container %s, markers %v", api.cs["a"].State, api.markers)
				}
			})
		}
	}
}

func TestSweepExpiredLeavesAContainerToItsNewerRun(t *testing.T) {
	now := time.Now()
	api := fixture()
	expiring(t, api, "old", "a", "stop", now.Add(-time.Minute))
	expiring(t, api, "new", "a", "stop", now.Add(time.Minute))
	p := New(func() (API, error) { return api, nil })
	if _, _, err := p.SweepExpired(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if api.cs["a"].State == "running" || len(api.markers) != 1 {
		t.Fatalf("the newer run lost its fault: %s, %v", api.cs["a"].State, api.markers)
	}
	if removed, _, _ := p.SweepExpired(context.Background(), now.Add(2*time.Minute)); len(removed) != 1 || api.cs["a"].State != "running" {
		t.Fatalf("%v, %s", removed, api.cs["a"].State)
	}
}

// failingStart can't start one container.
type failingStart struct {
	*fakeAPI
	id string
}

func (f failingStart) Start(ctx context.Context, id string) error {
	if id == f.id {
		return errors.New("no space left")
	}
	return f.fakeAPI.Start(ctx, id)
}

func TestSweepExpiredGoesOnAfterAFailureAndForgetsRemovedContainers(t *testing.T) {
	now := time.Now()
	api := fixture()
	api.cs["x"] = &Container{ID: "x", Name: "x", State: "running"}
	api.cs["y"] = &Container{ID: "y", Name: "y", State: "running"}
	for _, id := range []string{"a", "x", "y"} {
		expiring(t, api, "r-"+id, id, "stop", now.Add(-time.Minute))
	}
	delete(api.cs, "y") // somebody removed it
	p := New(func() (API, error) { return failingStart{api, "a"}, nil })
	removed, _, err := p.SweepExpired(context.Background(), now)
	if err == nil || !strings.Contains(err.Error(), "no space left") || len(removed) != 2 || api.cs["x"].State != "running" {
		t.Fatalf("%v %v", removed, err)
	}
	if len(api.markers) != 1 {
		t.Fatalf("the marker of the failed one must stay for the next look: %v", api.markers)
	}
}

// undoneMeanwhile is a daemon where the run of a fault undoes it, and a person
// then stops the container, right after the watchdog listed the markers.
type undoneMeanwhile struct {
	*fakeAPI
	lists int
}

func (u *undoneMeanwhile) ListMarkers(ctx context.Context, sel map[string]string) ([]Marker, error) {
	ms, err := u.fakeAPI.ListMarkers(ctx, sel)
	if u.lists++; u.lists == 1 {
		u.markers = nil
	}
	return ms, err
}

func TestSweepExpiredSkipsAFaultItsOwnRunJustUndid(t *testing.T) {
	now := time.Now()
	api := fixture()
	expiring(t, api, "r1", "a", "stop", now.Add(-time.Minute))
	state := api.cs["a"].State
	p := New(func() (API, error) { return &undoneMeanwhile{fakeAPI: api}, nil })
	removed, _, err := p.SweepExpired(context.Background(), now)
	if err != nil || len(removed) != 0 || api.cs["a"].State != state {
		t.Fatalf("%v %v, container %s", removed, err, api.cs["a"].State)
	}
}
