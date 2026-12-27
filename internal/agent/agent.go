// Package agent runs queued experiments next to their targets (design §12). It
// asks the server for work, drives internal/runner exactly like the CLI does,
// and reports back. It never opens the database.
//
// Three things can end its right to a run, and all three end in a rollback:
//   - someone aborts the run or presses the kill switch (told by a heartbeat);
//   - the server can't be reached for Settings.SelfAbortMs, which is shorter
//     than the lease, so this agent has let go before another one takes over;
//   - the server says the lease is gone (409). Another agent already recovers
//     the run. This one still undoes what it injected itself: a fault it put in
//     place in the last moment would otherwise be nobody's. Rollback and sweep
//     only touch things tagged with this run ID, so it can't disturb others.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/agentproto"
	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/recovery"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/runner"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// Platform is how the agent reaches the targets of its environment. The caller
// builds it (internal/wiring), so this package imports no adapter.
type Platform struct {
	Registry func(env safety.Environment, kubeContext string) *plugins.Registry
	Metrics  func(env safety.Environment) plugins.MetricSource
	// KubeContext resolves the context a run would use ("" = none needed).
	KubeContext func(env safety.Environment) (string, error)
	// Cluster is the ID of the cluster that Kubernetes experiments would run in.
	Cluster func(ctx context.Context, env safety.Environment) (string, error)
	Load    plugins.LoadGenerator // extra traffic; nil = none possible
}

type Agent struct {
	Server, Token string
	Name, Version string
	Config        *safety.Config
	Platform      Platform
	Log           *slog.Logger

	Poll            time.Duration         // between two questions for work (default 2s)
	Retry           time.Duration         // between two tries to reach the server (default 2s)
	Seen            time.Duration         // between two signs of life (default 10s)
	Tune            func(*runner.Options) // tests shrink the runner's timings
	RecoveryBackoff time.Duration         // see recovery.Runner.Backoff
	client          *client
	set             agentproto.Settings
	env             safety.Environment
	cluster         atomic.Pointer[string] // shown to the server, if it asks
}

// errSetup is a mistake in how this agent was installed. Waiting doesn't help.
var errSetup = errors.New("this agent can't work here")

// Run works until ctx ends, then rolls back what is still running and returns
// once every run was reported (or the server stayed away too long).
func (a *Agent) Run(ctx context.Context) error {
	if a.Poll == 0 {
		a.Poll = 2 * time.Second
	}
	if a.Retry == 0 {
		a.Retry = 2 * time.Second
	}
	if a.Seen == 0 {
		a.Seen = 10 * time.Second
	}
	a.client = newClient(a.Server, a.Token)
	for {
		var err error
		if a.set, a.env, err = a.join(ctx); err == nil {
			break
		}
		if errors.Is(err, errRefused) || errors.Is(err, errSetup) {
			return fmt.Errorf("register at %s: %w", a.Server, err)
		}
		a.Log.Warn("can't start yet, trying again", "server", a.Server, "err", err)
		if !sleep(ctx, a.Retry) {
			return nil
		}
	}
	a.Log.Info("agent ready", "name", a.Name, "environment", a.set.Environment, "server", a.Server)

	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var wg sync.WaitGroup
	wg.Go(func() { a.stayRegistered(ctx, stop) })
	for _, kind := range []storage.JobKind{storage.JobRun, storage.JobDryRun} {
		wg.Go(func() { a.work(ctx, &wg, kind) })
	}
	wg.Wait()
	if err := context.Cause(ctx); errors.Is(err, errSetup) {
		return err
	}
	return nil
}

// join registers. If the environment belongs to one cluster, the agent first makes
// sure that it runs there. With the token of another cluster's environment it would
// break the wrong services, and report faults as undone that it can't see.
func (a *Agent) join(ctx context.Context) (set agentproto.Settings, env safety.Environment, err error) {
	me := agentproto.Register{Name: a.Name, Version: a.Version}
	if set, err = a.client.register(ctx, me); err != nil {
		return set, env, err
	}
	env, ok := a.Config.Env(set.Environment)
	if !ok {
		return set, env, fmt.Errorf("%w: the token is for environment %q, which is not in this agent's config", errSetup, set.Environment)
	}
	if set.Cluster != "" || env.Kubernetes.ClusterID != "" {
		id, err := a.Platform.Cluster(ctx, env)
		if err != nil {
			return set, env, err
		}
		for _, want := range []string{set.Cluster, env.Kubernetes.ClusterID} { // the server's settings and its own
			if want != "" && want != id {
				return set, env, fmt.Errorf("%w: it runs in the cluster %s, but environment %q belongs to the cluster %s: check its token and clusterId", errSetup, id, set.Environment, want)
			}
		}
	}
	if set.Cluster != "" {
		me.Cluster = set.Cluster
		if set, err = a.client.register(ctx, me); err != nil {
			return set, env, err
		}
	}
	a.cluster.Store(&me.Cluster)
	return set, env, nil
}

// stayRegistered shows people that this agent is there, also while it is busy.
func (a *Agent) stayRegistered(ctx context.Context, stop context.CancelCauseFunc) {
	for sleep(ctx, a.Seen) {
		me := *a.cluster.Load()
		set, err := a.client.register(ctx, agentproto.Register{Name: a.Name, Version: a.Version, Cluster: me})
		// The server may expect another cluster than when this agent started: in an
		// update, a new agent can meet the old server first. So look again.
		if err == nil && set.Cluster != me || errors.Is(err, errRefused) {
			_, _, err = a.join(ctx)
		}
		if errors.Is(err, errSetup) {
			stop(err)
			return
		}
		if err != nil && ctx.Err() == nil {
			a.Log.Warn("register", "err", err)
		}
	}
}

// work takes jobs of one kind as long as the server gives any. How many run at
// once is the server's decision, so a recovery never waits for a free slot here.
func (a *Agent) work(ctx context.Context, wg *sync.WaitGroup, kind storage.JobKind) {
	for ctx.Err() == nil {
		as, err := a.client.claim(ctx, agentproto.Claim{Name: a.Name, Kind: kind, Cluster: *a.cluster.Load()})
		if err != nil && ctx.Err() == nil {
			a.Log.Warn("ask for work", "err", err)
		}
		if as != nil {
			wg.Go(func() { a.handle(ctx, as) })
			continue
		}
		sleep(ctx, a.Poll)
	}
}

// errStopped is what people read when an update of the tool ended their run.
var errStopped = errors.New("the agent was stopped, for example for an update")

func (a *Agent) handle(ctx context.Context, as *agentproto.Assignment) {
	log := a.Log.With("run", as.RunID)
	l := &lease{a: a, as: as, log: log, next: as.NextSeq, stop: make(chan struct{})}
	run, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	defer cancel(nil)
	defer context.AfterFunc(ctx, func() { cancel(errStopped) })()
	l.cancel = cancel

	var bg sync.WaitGroup
	bg.Go(l.keep)
	bg.Go(l.sendEvents)
	log.Info("start", "experiment", as.Name, "recover", as.Recover, "kind", as.Kind)
	var rep agentproto.Report
	if as.Recover {
		rep = a.recover(l)
	} else {
		rep = a.execute(run, l)
	}
	rep.Token = as.Token
	l.finish(ctx, rep)
	close(l.stop)
	bg.Wait()
	log.Info("end", "status", rep.Status, "exit", rep.ExitCode, "reason", rep.Reason)
}

// execute is the same path as `chaosctl run`: admission with this agent's own
// config, then the runner.
func (a *Agent) execute(ctx context.Context, l *lease) agentproto.Report {
	fail := func(s runner.Status, err error) agentproto.Report {
		return agentproto.Report{Status: string(s), Reason: err.Error(), ExitCode: s.ExitCode()}
	}
	exp, err := experiment.Parse(l.as.Experiment)
	if err != nil {
		return fail(runner.StatusRejected, err)
	}
	if l.as.Version != "" {
		exp.Version = l.as.Version
	}
	if exp.Spec.Environment != a.set.Environment {
		return fail(runner.StatusRejected, fmt.Errorf("the experiment is for environment %q, this agent serves %q", exp.Spec.Environment, a.set.Environment))
	}
	kubeCtx := ""
	if exp.Spec.Target.Kind == "kubernetes" {
		if kubeCtx, err = a.Platform.KubeContext(a.env); err != nil {
			return fail(runner.StatusError, err)
		}
		if err := safety.AdmitKubeContext(a.env, kubeCtx); err != nil {
			return fail(runner.StatusRejected, err)
		}
	}
	reg := a.Platform.Registry(a.env, kubeCtx)
	inj, err := safety.Admit(a.Config, exp, reg)
	if err == nil && l.as.Kind == storage.JobRun {
		err = safety.AdmitWindow(a.env, exp, time.Now())
	}
	if err != nil {
		return fail(runner.StatusRejected, err)
	}
	maxTargets := a.Config.Guardrails.MaxTargets
	if l.as.MaxTargets > 0 {
		maxTargets = min(maxTargets, l.as.MaxTargets)
	}
	o := runner.Options{
		RunID: l.as.RunID, IdempotencyKey: l.as.IdempotencyKey, Experiment: exp, Injector: inj, Registry: reg,
		Metrics: a.Platform.Metrics(a.env), Store: l, Seed: l.as.Seed, DryRun: l.as.Kind == storage.JobDryRun,
		MaxTargets: maxTargets, KubeContext: kubeCtx, OnEvent: l.event,
	}
	if load := exp.Spec.Load; load != nil { // admitted above, so the target exists
		o.Load = a.Platform.Load
		o.LoadURL, _ = a.env.Load.URL(load.Params.Target)
	}
	if a.Tune != nil {
		a.Tune(&o)
	}
	res := runner.Run(ctx, o)
	b, err := json.Marshal(res)
	if err != nil {
		l.log.Error("encode report", "err", err)
	}
	return agentproto.Report{Status: string(res.Status), Reason: res.Reason, ExitCode: res.ExitCode, Report: b}
}

// recover undoes a run whose agent is gone. It ignores aborts, a lost server
// and a shutdown: rolling back is what all of them ask for anyway.
func (a *Agent) recover(l *lease) agentproto.Report {
	rec := l.as.Record
	if rec == nil {
		// The first save comes before the first injection, so there is nothing
		// to undo. Sweeping by run ID anyway costs nothing.
		rec = &rollback.Record{RunID: l.as.RunID, IdempotencyKey: l.as.IdempotencyKey, Experiment: l.as.Name, Version: l.as.Version,
			Environment: a.set.Environment, Fault: l.as.Fault, CreatedAt: time.Now().UTC()}
		if exp, err := experiment.Parse(l.as.Experiment); err == nil {
			rec.Target = exp.Spec.Target // where to sweep
		}
	}
	x := &recovery.Runner{
		Registry: a.Platform.Registry(a.env, rec.KubeContext), Store: l, By: "agent " + a.Name, Backoff: a.RecoveryBackoff,
		Log: func(f string, args ...any) {
			l.event(runner.Event{Time: time.Now(), Type: "info", Message: "recovery: " + fmt.Sprintf(f, args...)})
		},
	}
	x.Run(context.Background(), rec)
	return agentproto.Report{Status: rec.Status, Reason: rec.Reason, ExitCode: rec.ExitCode}
}

// lease is the agent's hold on one run: it keeps it, and everything written for
// the run goes through it with the fencing token.
type lease struct {
	a      *Agent
	as     *agentproto.Assignment
	log    *slog.Logger
	cancel context.CancelCauseFunc
	stop   chan struct{} // closed when the run was reported

	mu     sync.Mutex
	lost   bool // the server said 409: no more writes
	queue  []storage.StoredEvent
	next   int64
	sendMu sync.Mutex // one batch at a time, in order
}

func (l *lease) path(what string) string { return "/agent/runs/" + l.as.RunID + "/" + what }

func (l *lease) isLost() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lost
}

// check notices a lost lease in the answer to any call.
func (l *lease) check(err error) error {
	if errors.Is(err, storage.ErrStaleLease) {
		l.mu.Lock()
		first := !l.lost
		l.lost = true
		l.mu.Unlock()
		if first {
			l.log.Warn("another agent took over this run; undoing only what this one injected")
			l.cancel(errors.New("the lease was lost to another agent"))
		}
	}
	return err
}

// keep renews the lease until the run was reported. It goes on during the
// rollback, so nobody else starts recovering meanwhile.
func (l *lease) keep() {
	renew, limit := time.Duration(l.a.set.RenewMs)*time.Millisecond, time.Duration(l.a.set.SelfAbortMs)*time.Millisecond
	last, alone := time.Now(), false // when the last successful renewal was sent, not answered
	t := time.NewTicker(renew)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-t.C:
		}
		sent := time.Now()
		var r agentproto.HeartbeatReply
		_, err := l.a.client.post(context.Background(), renew/2, l.path("heartbeat"), agentproto.Heartbeat{Token: l.as.Token}, &r)
		switch {
		case err == nil:
			last = sent
			if r.Abort {
				l.cancel(errors.New(r.Reason))
			}
		case errors.Is(l.check(err), storage.ErrStaleLease):
			return
		default:
			l.log.Warn("heartbeat failed", "err", err)
			if time.Since(last) >= limit && !alone {
				alone = true
				err := fmt.Errorf("lost contact with the server for %s", time.Since(last).Round(time.Second))
				l.log.Warn("ending the run", "reason", err)
				l.cancel(err)
			}
		}
	}
}

// SaveRun is the runner's rollback.Saver. The runner injects nothing if the
// intent can't be saved, so a lost lease or server stops new faults by itself.
func (l *lease) SaveRun(ctx context.Context, r *rollback.Record) error {
	if l.isLost() {
		return storage.ErrStaleLease
	}
	r.UpdatedAt = time.Now().UTC()
	_, err := l.a.client.post(ctx, 5*time.Second, l.path("record"), agentproto.Record{Token: l.as.Token, Record: r}, nil)
	return l.check(err)
}

// ReleaseLocksHeldBy does nothing: the server frees the target together with
// the final report.
func (l *lease) ReleaseLocksHeldBy(context.Context, string) ([]string, error) { return nil, nil }

func (l *lease) event(e runner.Event) {
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.queue = append(l.queue, storage.StoredEvent{Seq: l.next, Data: b})
	l.next++
}

func (l *lease) sendEvents() {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-t.C:
			_ = l.flush()
		}
	}
}

// flush sends what is queued. Events stay queued until the server has them; it
// ignores numbers it already knows, so sending twice is harmless.
func (l *lease) flush() error {
	l.sendMu.Lock()
	defer l.sendMu.Unlock()
	for {
		l.mu.Lock()
		batch := l.queue[:min(len(l.queue), 200)]
		lost := l.lost
		l.mu.Unlock()
		if lost {
			return storage.ErrStaleLease
		}
		if len(batch) == 0 {
			return nil
		}
		if _, err := l.a.client.post(context.Background(), 5*time.Second, l.path("events"), agentproto.Events{Token: l.as.Token, Events: batch}, nil); err != nil {
			return l.check(err)
		}
		l.mu.Lock()
		l.queue = l.queue[len(batch):]
		l.mu.Unlock()
	}
}

// finish reports the result. The faults are already gone, so there is no hurry:
// it keeps trying until the server answers, or for a minute once the agent is
// shutting down. If it never gets through, the lease expires and another agent
// closes the run.
func (l *lease) finish(ctx context.Context, rep agentproto.Report) {
	var stopping time.Time
	for {
		err := l.flush()
		if err == nil || errors.Is(err, errRefused) {
			_, err = l.a.client.post(context.Background(), 15*time.Second, l.path("report"), rep, nil)
			_ = l.check(err)
		}
		if err == nil || errors.Is(err, storage.ErrStaleLease) || l.isLost() {
			return
		}
		if errors.Is(err, errRefused) {
			l.log.Error("the server refused the report", "err", err)
			return
		}
		l.log.Warn("report not delivered, trying again", "err", err)
		if ctx.Err() != nil && stopping.IsZero() {
			stopping = time.Now()
		}
		if !stopping.IsZero() && time.Since(stopping) > time.Minute {
			l.log.Error("giving up on the report; another agent will close the run")
			return
		}
		time.Sleep(l.a.Retry)
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
