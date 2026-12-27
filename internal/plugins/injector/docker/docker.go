// Package docker stops or pauses containers selected by label. Opt-in is the
// container label chaos.company/enabled=true. Rollback starts / unpauses the
// container and is idempotent (it acts on the container's current state).
//
// Containers cannot be labelled after they are created, so the run ID of an
// injection is kept in a marker: an empty Docker volume named
// chaos-<runID>-<container>, labelled with the run and the container. It is
// created BEFORE the container is touched and removed after rollback, so:
//   - Sweep(runID) finds every container a run touched, even with no rollback
//     record (the same guarantee Toxiproxy toxics give by their name);
//   - Verify can tell "our fault is still there" (marker present) from "we
//     restarted it and the service crashed again" (marker gone);
//   - the watchdog can tell from the marker alone when nobody needs the fault
//     any more (label chaos.company/until).
package docker

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

const FaultContainerStop = "docker.container-stop"

// Container is the subset of container state the plugin needs.
type Container struct {
	ID     string
	Name   string
	Labels map[string]string
	State  string // running, paused, exited, ...
	Health string // "", starting, healthy, unhealthy
}

// ErrNoSuchContainer is returned by API.Inspect when the container is gone.
// Any other Inspect error means the daemon could not be asked.
var ErrNoSuchContainer = errors.New("no such container")

// reach classifies a Docker error for Verify/CheckActive: a missing container
// is a fact about the target; anything else means the daemon is unreachable.
func reach(err error) error {
	if err == nil || errors.Is(err, ErrNoSuchContainer) {
		return err
	}
	return plugins.Unavailable(err)
}

// API is the subset of the Docker Engine API used. Implemented by engine.go
// (real Docker) and by fakes in tests.
type API interface {
	List(ctx context.Context, labels map[string]string) ([]Container, error)
	Inspect(ctx context.Context, id string) (Container, error)
	Stop(ctx context.Context, id string, timeoutSec int) error
	Start(ctx context.Context, id string) error
	Pause(ctx context.Context, id string) error
	Unpause(ctx context.Context, id string) error

	CreateMarker(ctx context.Context, name string, labels map[string]string) error
	ListMarkers(ctx context.Context, labels map[string]string) ([]Marker, error)
	RemoveMarker(ctx context.Context, name string) error // not found = success
}

// Marker is the run-ID tag of one injection (an empty, labelled volume).
type Marker struct {
	Name   string
	Labels map[string]string
}

// Marker labels.
const (
	MarkerLabel       = "chaos.company/marker" // = the fault type
	markerContainer   = "chaos.company/container"
	markerContainerNm = "chaos.company/container-name"
	markerMode        = "chaos.company/mode"
	markerUntil       = "chaos.company/until" // unix seconds
)

func markerName(runID, containerID string) string {
	if len(containerID) > 12 {
		containerID = containerID[:12]
	}
	return "chaos-" + runID + "-" + containerID
}

func (c *ContainerStop) markersOf(ctx context.Context, api API, runID, containerID string) ([]Marker, error) {
	sel := map[string]string{MarkerLabel: FaultContainerStop, plugins.RunIDLabel: runID}
	if containerID != "" {
		sel[markerContainer] = containerID
	}
	return api.ListMarkers(ctx, sel)
}

// markersOn returns this run's markers on a container and, if there is one, the
// ID of another run that has a marker on it.
func (c *ContainerStop) markersOn(ctx context.Context, api API, runID, containerID string) (own []Marker, other string, err error) {
	all, err := api.ListMarkers(ctx, map[string]string{MarkerLabel: FaultContainerStop, markerContainer: containerID})
	if err != nil {
		return nil, "", err
	}
	for _, m := range all {
		if id := m.Labels[plugins.RunIDLabel]; id == runID {
			own = append(own, m)
		} else {
			other = id
		}
	}
	return own, other, nil
}

type ContainerStop struct {
	api   func() (API, error) // lazy: no Docker connection unless the fault is used
	until time.Time           // end time of the next injections; zero = none
}

func New(api func() (API, error)) *ContainerStop { return &ContainerStop{api: api} }

type params struct {
	Mode           string `yaml:"mode"`           // stop | pause
	StopTimeoutSec int    `yaml:"stopTimeoutSec"` // grace period before SIGKILL
}

func decode(p map[string]any) (params, error) {
	var v params
	if err := plugins.DecodeParams(p, &v); err != nil {
		return v, err
	}
	if v.Mode == "" {
		v.Mode = "stop"
	}
	return v, nil
}

func (c *ContainerStop) Info() plugins.Info {
	return plugins.Info{
		Name: FaultContainerStop, TargetKind: "docker", UsesBlastRadius: true,
		Description: "Stops (or pauses) containers matching target.selector labels; starts them again on rollback.",
		Params: []plugins.ParamDoc{
			{Name: "mode", Type: "string", Default: "stop", Description: "stop (process exits) or pause (process frozen, connections hang)", Options: []string{"stop", "pause"}},
			{Name: "stopTimeoutSec", Type: "int", Default: "0", Description: "Grace period before SIGKILL when mode=stop", Min: plugins.Limit(0), Max: plugins.Limit(300)},
		},
	}
}

func (c *ContainerStop) ValidateParams(p map[string]any) error {
	v, err := decode(p)
	if err != nil {
		return err
	}
	if v.Mode != "stop" && v.Mode != "pause" {
		return fmt.Errorf("%s params: mode must be stop or pause", FaultContainerStop)
	}
	if v.StopTimeoutSec < 0 || v.StopTimeoutSec > 300 {
		return fmt.Errorf("%s params: stopTimeoutSec must be 0..300", FaultContainerStop)
	}
	return nil
}

func (c *ContainerStop) Resolve(ctx context.Context, t experiment.Target, _ map[string]any) ([]plugins.Target, error) {
	api, err := c.api()
	if err != nil {
		return nil, err
	}
	list, err := api.List(ctx, t.Selector)
	if err != nil {
		return nil, fmt.Errorf("docker: list containers: %w", err)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	out := make([]plugins.Target, 0, len(list))
	for _, ct := range list {
		tg := plugins.Target{
			Kind: "docker", ID: ct.ID, Name: ct.Name,
			Ready:   ct.State == "running" && (ct.Health == "" || ct.Health == "healthy"),
			OptedIn: ct.Labels[plugins.OptInLabel] == "true",
			Meta:    map[string]string{"stateBefore": ct.State},
		}
		switch {
		case !tg.OptedIn:
			tg.Reason = "container not labelled " + plugins.OptInLabel + "=true"
		case !tg.Ready:
			tg.Reason = "container " + ct.State + healthSuffix(ct.Health)
		}
		out = append(out, tg)
	}
	return out, nil
}

func healthSuffix(h string) string {
	if h == "" {
		return ""
	}
	return " (" + h + ")"
}

func (c *ContainerStop) Inject(ctx context.Context, runID string, t plugins.Target, p map[string]any) (plugins.Undo, error) {
	v, err := decode(p)
	if err != nil {
		return nil, err
	}
	api, err := c.api()
	if err != nil {
		return nil, err
	}
	undo := plugins.Undo{"container": t.ID, "name": t.Name, "mode": v.Mode, "marker": markerName(runID, t.ID)}
	// Marker first: if we crash right after stopping, the run ID is already on the daemon.
	labels := map[string]string{
		MarkerLabel: FaultContainerStop, plugins.RunIDLabel: runID,
		markerContainer: t.ID, markerContainerNm: t.Name, markerMode: v.Mode,
	}
	if !c.until.IsZero() {
		labels[markerUntil] = strconv.FormatInt(c.until.Unix(), 10)
	}
	if err := api.CreateMarker(ctx, undo["marker"], labels); err != nil {
		return nil, fmt.Errorf("create run marker for %s: %w", t.Name, err)
	}
	if v.Mode == "pause" {
		return undo, api.Pause(ctx, t.ID)
	}
	return undo, api.Stop(ctx, t.ID, v.StopTimeoutSec)
}

// Rollback brings the container back to running, whatever state it is in now,
// then removes the run's marker for it.
func (c *ContainerStop) Rollback(ctx context.Context, runID string, t plugins.Target, _ plugins.Undo) error {
	api, err := c.api()
	if err != nil {
		return err
	}
	ms, other, err := c.markersOn(ctx, api, runID, t.ID)
	if err != nil {
		return fmt.Errorf("list run markers: %w", err)
	}
	if len(ms) == 0 && other != "" {
		// Our fault is already undone and another run now holds the container.
		// Starting it would silently end that run's fault (a late agent whose
		// run was recovered by someone else gets here).
		return nil
	}
	if err := restore(ctx, api, t.ID, t.Name); err != nil {
		return err
	}
	for _, m := range ms {
		if err := api.RemoveMarker(ctx, m.Name); err != nil {
			return fmt.Errorf("remove run marker %s: %w", m.Name, err)
		}
	}
	return nil
}

func restore(ctx context.Context, api API, id, name string) error {
	ct, err := api.Inspect(ctx, id)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", name, err)
	}
	switch ct.State {
	case "running":
		return nil
	case "paused":
		return api.Unpause(ctx, id)
	default:
		return api.Start(ctx, id)
	}
}

// CheckActive reports ErrFaultLost if the container is no longer stopped (or
// paused): someone started it, or it was removed. Restart policies don't undo
// a manual stop, so this means a person or another tool stepped in.
func (c *ContainerStop) CheckActive(ctx context.Context, _ string, t plugins.Target, undo plugins.Undo) error {
	api, err := c.api()
	if err != nil {
		return reach(err)
	}
	ct, err := api.Inspect(ctx, t.ID)
	if errors.Is(err, ErrNoSuchContainer) {
		return fmt.Errorf("%w: container %s was removed", plugins.ErrFaultLost, t.Name)
	}
	if err != nil {
		return reach(err)
	}
	mode := "stop"
	if undo != nil && undo["mode"] != "" {
		mode = undo["mode"]
	}
	switch {
	case mode == "pause" && ct.State != "paused":
		return fmt.Errorf("%w: container %s is %s, no longer paused", plugins.ErrFaultLost, t.Name, ct.State)
	case mode == "stop" && (ct.State == "running" || ct.State == "restarting" || ct.State == "paused"):
		return fmt.Errorf("%w: container %s is %s again (someone started it)", plugins.ErrFaultLost, t.Name, ct.State)
	}
	return nil
}

// Verify: paused, or down while our marker is still there, means our fault is
// still active (→ NeedsManualIntervention). Down after rollback removed the
// marker means rollback restarted it and the service crashed again: that is
// the service failing to recover (→ keep waiting, then Failed), not our fault.
func (c *ContainerStop) Verify(ctx context.Context, runID string, t plugins.Target, _ plugins.Undo) error {
	api, err := c.api()
	if err != nil {
		return reach(err)
	}
	ct, err := api.Inspect(ctx, t.ID)
	if err != nil {
		return reach(err)
	}
	if ct.State != "running" {
		own, other, err := c.markersOn(ctx, api, runID, t.ID)
		if err != nil {
			return reach(err)
		}
		if len(own) == 0 && other != "" {
			return fmt.Errorf("container %s is %s because of another run (%s)", t.Name, ct.State, other)
		}
	}
	down := ct.State == "exited" || ct.State == "created" || ct.State == "dead"
	if down {
		ms, err := c.markersOf(ctx, api, runID, t.ID)
		if err != nil {
			return reach(err)
		}
		if len(ms) > 0 {
			return fmt.Errorf("%w: container %s is %s and was not restored", plugins.ErrStillFaulty, t.Name, ct.State)
		}
		return fmt.Errorf("container %s is %s again after rollback restarted it (the service crashed)", t.Name, ct.State)
	}
	switch {
	case ct.State == "paused":
		return fmt.Errorf("%w: container %s is paused", plugins.ErrStillFaulty, t.Name)
	case ct.State != "running":
		return fmt.Errorf("container %s is %s", t.Name, ct.State)
	case ct.Health != "" && ct.Health != "healthy":
		return fmt.Errorf("container %s is %s", t.Name, ct.Health)
	}
	return nil
}

// Sweep restores every container this run marked and removes the markers.
// It needs only the run ID: the rollback record may be lost.
func (c *ContainerStop) Sweep(ctx context.Context, runID string) ([]string, error) {
	api, err := c.api()
	if err != nil {
		return nil, err
	}
	ms, err := c.markersOf(ctx, api, runID, "")
	if err != nil {
		return nil, fmt.Errorf("list run markers: %w", err)
	}
	var done []string
	for _, m := range ms {
		id, name := m.Labels[markerContainer], m.Labels[markerContainerNm]
		if err := restore(ctx, api, id, name); err != nil {
			return done, fmt.Errorf("restore %s: %w", name, err)
		}
		if err := api.RemoveMarker(ctx, m.Name); err != nil {
			return done, fmt.Errorf("remove run marker %s: %w", m.Name, err)
		}
		done = append(done, "container "+name)
	}
	return done, nil
}

// ExpireAt implements plugins.Expirer.
func (c *ContainerStop) ExpireAt(t time.Time) { c.until = t }

// SweepExpired implements plugins.Expirer.
func (c *ContainerStop) SweepExpired(ctx context.Context, now time.Time) (removed, undated []plugins.Leftover, err error) {
	api, err := c.api()
	if err != nil {
		return nil, nil, err
	}
	ms, err := api.ListMarkers(ctx, map[string]string{MarkerLabel: FaultContainerStop})
	if err != nil {
		return nil, nil, fmt.Errorf("list run markers: %w", err)
	}
	var failed []error
	for _, m := range ms {
		name := m.Labels[markerContainerNm]
		found := plugins.Leftover{RunID: m.Labels[plugins.RunIDLabel], What: "container " + name}
		s, err := strconv.ParseInt(m.Labels[markerUntil], 10, 64)
		if err != nil {
			undated = append(undated, found)
			continue
		}
		if found.Until = time.Unix(s, 0); !now.After(found.Until) {
			continue
		}
		ended, err := c.expire(ctx, api, m)
		if err != nil {
			failed = append(failed, fmt.Errorf("restore %s: %w", name, err))
		} else if ended {
			removed = append(removed, found)
		}
	}
	return removed, undated, errors.Join(failed...)
}

// expire ends one fault, unless its own run did so since the markers were
// listed. If another run holds the container by now, starting it would end that
// run's fault, so only the old marker goes.
func (c *ContainerStop) expire(ctx context.Context, api API, m Marker) (ended bool, err error) {
	id := m.Labels[markerContainer]
	own, other, err := c.markersOn(ctx, api, m.Labels[plugins.RunIDLabel], id)
	if err != nil || len(own) == 0 {
		return false, err
	}
	if other == "" {
		err := restore(ctx, api, id, m.Labels[markerContainerNm])
		if err != nil && !errors.Is(err, ErrNoSuchContainer) { // removed meanwhile: nothing to restore
			return false, err
		}
	}
	if err := api.RemoveMarker(ctx, m.Name); err != nil {
		return false, err
	}
	return true, nil
}

func (c *ContainerStop) ManualSteps(runID string, t plugins.Target, undo plugins.Undo) string {
	cmd := "docker start " + t.Name
	if undo != nil && undo["mode"] == "pause" {
		cmd = "docker unpause " + t.Name
	}
	return cmd + " && docker volume rm " + markerName(runID, t.ID)
}
