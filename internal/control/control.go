// Package control holds the rules of the chaos server (design §12): who may do
// what, what a run must pass before it is queued, and how queued runs are
// handed to agents. It knows nothing about HTTP (internal/api) or about any
// database (storage.ControlStore).
package control

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/agentproto"
	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/runner"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// Timings of a lease. SelfAbort must stay well below Lease: an agent that lost
// the server has stopped and rolled back before another one may take its run.
type Timings struct {
	Lease     time.Duration
	Renew     time.Duration
	SelfAbort time.Duration
	MaxWait   time.Duration // a run waiting longer for its turn is cancelled
	// MaxApproval: a run no team answered for so long is cancelled.
	MaxApproval time.Duration
}

func DefaultTimings() Timings {
	return Timings{Lease: 60 * time.Second, Renew: 10 * time.Second, SelfAbort: 40 * time.Second, MaxWait: 30 * time.Minute, MaxApproval: 24 * time.Hour}
}

// Service is the control plane. It keeps no state of its own, so any number of
// replicas can share one store.
type Service struct {
	Store   storage.ControlStore
	Config  *safety.Config
	Plugins func(environment string) *plugins.Registry // only asked for Info, ValidateParams and ManualSteps
	Timings Timings
	Log     *slog.Logger
}

// CheckDocument reads a document (JSON or YAML) and checks it against the
// config. An error is always a mistake in the document.
func (s *Service) CheckDocument(doc []byte) (*experiment.Experiment, error) {
	exp, err := experiment.Parse(doc)
	if err != nil {
		return nil, err
	}
	_, err = safety.Admit(s.Config, exp, s.Plugins(exp.Spec.Environment))
	return exp, err
}

// ParseExperiment checks everything that can be checked without touching a
// target: the document, the rules set in the app and the traffic limit in force.
func (s *Service) ParseExperiment(ctx context.Context, doc []byte) (*experiment.Experiment, error) {
	exp, err := s.CheckDocument(doc)
	if err != nil {
		return exp, err
	}
	cfg, err := safety.InForce(ctx, s.Store, s.Config, exp.Spec.Environment)
	if err != nil {
		return exp, err
	}
	if _, err := safety.Admit(cfg, exp, s.Plugins(exp.Spec.Environment)); err != nil || exp.Spec.Load == nil {
		return exp, err
	}
	limits, err := s.TrafficLimits(ctx)
	if err != nil {
		return exp, err
	}
	return exp, safety.AdmitTraffic(exp, limits[exp.Spec.Environment].Limit)
}

// AdmitWindow refuses a run that its environment has no time for now. The clock
// is the store's, so all servers agree.
func (s *Service) AdmitWindow(ctx context.Context, exp *experiment.Experiment) error {
	cfg, err := safety.InForce(ctx, s.Store, s.Config, exp.Spec.Environment)
	if err != nil {
		return err
	}
	env, _ := cfg.Env(exp.Spec.Environment)
	if env.Windows == nil {
		return nil
	}
	now, err := s.Store.Now(ctx)
	if err != nil {
		return err
	}
	return safety.AdmitWindow(env, exp, now)
}

// TrafficLimits returns the limit in force of every environment that allows
// extra traffic. Version 0 means nobody changed the start limit yet.
func (s *Service) TrafficLimits(ctx context.Context) (map[string]storage.TrafficLimit, error) {
	set, err := s.Store.TrafficLimits(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]storage.TrafficLimit{}
	for _, name := range s.Config.EnvNames() {
		if env, _ := s.Config.Env(name); env.Load != nil {
			out[name] = storage.TrafficLimit{Environment: name, Limit: env.Load.Limit(nil)}
		}
	}
	for _, l := range set {
		if _, ok := out[l.Environment]; ok { // it may have left the config
			env, _ := s.Config.Env(l.Environment)
			l.Limit = env.Load.Limit(&l.Limit)
			out[l.Environment] = l
		}
	}
	return out, nil
}

// SetTrafficLimit changes the limit of an environment. It counts for every run
// that has not started yet. storage.ErrConflict means someone else was faster.
func (s *Service) SetTrafficLimit(ctx context.Context, user, environment string, from, limit int) (storage.TrafficLimit, error) {
	limits, err := s.TrafficLimits(ctx)
	if err != nil {
		return storage.TrafficLimit{}, err
	}
	old, ok := limits[environment]
	if !ok {
		return old, fmt.Errorf("environment %q allows no extra traffic: %w", environment, storage.ErrNotFound)
	}
	env, _ := s.Config.Env(environment)
	if limit < 0 || limit > env.Load.HardLimit {
		return old, safety.Reject(safety.CodeGuardrailExceeded, "the limit must be 0..%d requests/s (the hard limit of environment %s)", env.Load.HardLimit, environment)
	}
	l, err := s.Store.SetTrafficLimit(ctx, from, storage.TrafficLimit{Environment: environment, Limit: limit, Previous: old.Limit, UpdatedBy: user})
	if err == nil {
		s.Audit(ctx, user, "traffic.limit", environment, fmt.Sprintf("%d -> %d requests/s", old.Limit, limit))
	}
	return l, err
}

// SetRules makes an environment stricter than the config file, or as strict
// again. It counts for every run that has not started yet. storage.ErrConflict
// means someone else was faster.
func (s *Service) SetRules(ctx context.Context, user, environment string, from int, r safety.Rules) (safety.StoredRules, error) {
	if _, ok := s.Config.Env(environment); !ok {
		return safety.StoredRules{}, fmt.Errorf("environment %q: %w", environment, storage.ErrNotFound)
	}
	r, err := s.Config.CheckRules(environment, r)
	if err != nil {
		return safety.StoredRules{}, err
	}
	all, err := safety.LoadRules(ctx, s.Store)
	if err != nil {
		return safety.StoredRules{}, err
	}
	set, err := s.Store.SetRules(ctx, from, storage.EnvironmentRules{Environment: environment, Rules: r.JSON(), UpdatedBy: user})
	if err != nil {
		return safety.StoredRules{}, err
	}
	s.Audit(ctx, user, "rules.change", environment, r.Changes(all[environment].Rules))
	return safety.StoredRules{Rules: r, Version: set.Version, UpdatedBy: set.UpdatedBy, UpdatedAt: set.UpdatedAt}, nil
}

// saved turns a document into what is stored: the parsed experiment as JSON,
// with defaults filled in.
func (s *Service) saved(ctx context.Context, user string, doc []byte) (storage.SavedExperiment, error) {
	exp, err := s.ParseExperiment(ctx, doc)
	if err != nil {
		return storage.SavedExperiment{}, err
	}
	b, err := json.Marshal(exp)
	if err != nil {
		return storage.SavedExperiment{}, err
	}
	return storage.SavedExperiment{
		Name: exp.Metadata.Name, Team: exp.Metadata.Team, Environment: exp.Spec.Environment,
		Fault: exp.FaultType(), Document: b, UpdatedBy: user,
	}, nil
}

func (s *Service) CreateExperiment(ctx context.Context, user string, doc []byte) (storage.SavedExperiment, error) {
	e, err := s.saved(ctx, user, doc)
	if err != nil {
		return e, err
	}
	e.ID = "e-" + randomHex(6)
	if err := s.Store.CreateExperiment(ctx, e); err != nil {
		return e, err
	}
	s.Audit(ctx, user, "experiment.create", e.ID, e.Name)
	return s.Store.GetExperiment(ctx, e.ID, 0)
}

// UpdateExperiment saves version from+1. storage.ErrConflict means someone
// else saved first. Runs keep the version they started with.
func (s *Service) UpdateExperiment(ctx context.Context, user, id string, from int, doc []byte) (storage.SavedExperiment, error) {
	e, err := s.saved(ctx, user, doc)
	if err != nil {
		return e, err
	}
	if e, err = s.Store.UpdateExperiment(ctx, id, from, e); err != nil {
		return e, err
	}
	s.Audit(ctx, user, "experiment.edit", id, fmt.Sprintf("%s version %d", e.Name, e.Version))
	return e, nil
}

// StartRequest asks for a run of a saved experiment.
type StartRequest struct {
	ExperimentID   string
	Version        int // 0 = latest
	IdempotencyKey string
	Seed           int64  // 0 = random
	Schedule       string // name of the schedule that asks; "" = a person
	Pipeline       bool   // a pipeline asks, which can't wait for an approval
	BuildURL       string // page of the build, for people who look at the run
}

// Start checks a run and queues it. created is false if the idempotency key was
// used before: the caller gets that run, whatever became of it.
func (s *Service) Start(ctx context.Context, user string, req StartRequest) (job storage.Job, created bool, err error) {
	if prev, err := s.Store.FindJobByKey(ctx, req.IdempotencyKey); err != nil || prev != nil {
		if err != nil {
			return job, false, err
		}
		return *prev, false, sameRequest(*prev, req)
	}
	saved, err := s.Store.GetExperiment(ctx, req.ExperimentID, req.Version)
	if err != nil {
		return job, false, err
	}
	if err := checkBuildURL(req.BuildURL); err != nil {
		return job, false, err
	}
	if saved.Archived {
		return job, false, fmt.Errorf("experiment %s is archived: %w", saved.ID, storage.ErrConflict)
	}
	if err := safety.AdmitKillSwitch(ctx, s.Store); err != nil {
		return job, false, err
	}
	// Again, although it passed when it was saved: guardrails may have changed.
	exp, err := s.ParseExperiment(ctx, saved.Document)
	if err != nil {
		return job, false, err
	}
	if err := s.AdmitWindow(ctx, exp); err != nil {
		return job, false, err
	}
	job = storage.Job{
		RunID: NewRunID(), Kind: storage.JobRun, ExperimentID: saved.ID, ExperimentVersion: saved.Version,
		Name: saved.Name, Environment: saved.Environment, Fault: saved.Fault, Document: saved.Document,
		TargetKey: safety.TargetKey(exp), IdempotencyKey: req.IdempotencyKey, Seed: req.Seed, RequestedBy: user,
		Schedule: req.Schedule, BuildURL: req.BuildURL,
	}
	if job.Seed == 0 {
		job.Seed = randomSeed()
	}
	asked, err := s.Approvers(ctx, user, exp)
	if err != nil {
		return job, false, err
	}
	switch {
	case req.Pipeline:
		err = s.admitPipeline(ctx, user, asked, saved, exp)
	case len(asked) > 0 && req.Schedule != "":
		err = needsApproval(asked)
	}
	if err != nil {
		return job, false, err
	}
	for _, team := range asked {
		job.Approvals = append(job.Approvals, storage.Approval{Team: team})
	}
	var lock *safety.Lock
	if len(asked) == 0 { // else the last approval locks it (Decide)
		lock, err = safety.AcquireLock(ctx, s.Store, job.TargetKey, job.RunID, s.lockTTL(exp))
	}
	if err != nil {
		if _, busy := safety.AsRejection(err); busy {
			// Maybe locked by the same request, sent twice at the same moment.
			if prev := s.waitForKey(ctx, req.IdempotencyKey); prev != nil {
				return *prev, false, sameRequest(*prev, req)
			}
		}
		return job, false, err
	}
	queued, created, err := s.Store.Enqueue(ctx, job)
	if err != nil || !created {
		if rerr := lock.Release(context.WithoutCancel(ctx)); rerr != nil {
			s.Log.Warn("release lock of a run that was not queued", "run", job.RunID, "err", rerr)
		}
		if errors.Is(err, storage.ErrKillSwitch) { // pressed between our check and now
			if rej := safety.AdmitKillSwitch(ctx, s.Store); rej != nil {
				err = rej
			}
		}
		if err == nil { // the key was used since we looked
			err = sameRequest(queued, req)
		}
		return queued, false, err
	}
	detail := fmt.Sprintf("%s version %d on %s", saved.Name, saved.Version, saved.Environment)
	if req.Schedule != "" {
		detail += ", by the schedule " + req.Schedule
	}
	if req.BuildURL != "" {
		detail += ", by the build " + req.BuildURL
	}
	for _, team := range asked {
		detail += ", asks " + storage.TeamName(team)
	}
	s.Audit(ctx, user, "run.start", job.RunID, detail)
	return queued, true, nil
}

// admitPipeline refuses what a team would have to approve: a build would hang until
// somebody answers. It also asks who saved the experiment last. Else someone from
// outside could make it harder, and the pipeline would start it for them.
func (s *Service) admitPipeline(ctx context.Context, user string, asked []string, e storage.SavedExperiment, exp *experiment.Experiment) error {
	if len(asked) > 0 {
		return safety.Reject(safety.CodeNeedsApproval, "%s must approve every run of this, and a pipeline can't wait for that: put the account %s into that team, or start it by hand", safety.TeamNames(asked), user)
	}
	asked, err := s.Approvers(ctx, e.UpdatedBy, exp)
	if err != nil || len(asked) == 0 {
		return err
	}
	return safety.Reject(safety.CodeNeedsApproval, "%s changed %s last, and %s must approve that: someone who may start it has to look at it and save it again", e.UpdatedBy, e.Name, safety.TeamNames(asked))
}

// checkBuildURL makes sure that the link is safe to show and to click.
func checkBuildURL(s string) error {
	if s == "" {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || len([]rune(s)) > 1000 {
		return safety.Reject(safety.CodeInvalidParams, "the address of the build must be a web address without a password, of at most 1000 characters")
	}
	return nil
}

// MayAbort says whether u may end j. A pipeline only ends what it started.
func MayAbort(u storage.User, j storage.Job) bool {
	return AtLeast(u.Role, RoleEngineer) || u.Role == RolePipeline && strings.EqualFold(u.Name, j.RequestedBy)
}

// sameRequest refuses a key that was used for something else: answering with
// that run would look as if the new one had started. The store may ignore case
// in keys, so the key itself is compared too.
func sameRequest(prev storage.Job, req StartRequest) error {
	if prev.IdempotencyKey == req.IdempotencyKey && prev.ExperimentID == req.ExperimentID &&
		(req.Version == 0 || req.Version == prev.ExperimentVersion) {
		return nil
	}
	return fmt.Errorf("idempotency key %q was already used for run %s (%s version %d), use a new one: %w",
		req.IdempotencyKey, prev.RunID, prev.ExperimentID, prev.ExperimentVersion, storage.ErrConflict)
}

// waitForKey looks for the run of a key for half a second. A twin of this
// request locks the target a moment before its run is in the queue.
func (s *Service) waitForKey(ctx context.Context, key string) *storage.Job {
	if key == "" {
		return nil
	}
	for range 10 {
		if prev, err := s.Store.FindJobByKey(ctx, key); err == nil && prev != nil {
			return prev
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

// lockTTL covers the longest time a healthy run can hold its target, waiting
// included. The lock normally ends with the run, long before this.
func (s *Service) lockTTL(exp *experiment.Experiment) time.Duration {
	return s.Timings.MaxWait + exp.Spec.Duration.D() + exp.Spec.Recovery.Within.D() + 10*time.Minute
}

// DryRun queues a check of an experiment (saved or not) on the real targets.
// It injects nothing, so it takes no lock and does not wait its turn.
func (s *Service) DryRun(ctx context.Context, user string, doc []byte) (storage.Job, error) {
	e, err := s.saved(ctx, user, doc)
	if err != nil {
		return storage.Job{}, err
	}
	if err := safety.AdmitKillSwitch(ctx, s.Store); err != nil {
		return storage.Job{}, err
	}
	job, _, err := s.Store.Enqueue(ctx, storage.Job{
		RunID: NewRunID(), Kind: storage.JobDryRun, Name: e.Name, Environment: e.Environment, Fault: e.Fault,
		Document: e.Document, Seed: randomSeed(), RequestedBy: user,
	})
	return job, err
}

func (s *Service) Abort(ctx context.Context, user, runID, reason string) (storage.Job, error) {
	j, err := s.Store.RequestAbort(ctx, runID, user, reason)
	if err == nil {
		detail := j.Name
		if reason != "" {
			detail += ": " + reason
		}
		s.Audit(ctx, user, "run.abort", runID, detail)
	}
	return j, err
}

// RetryRollback sends a run whose fault may still be active back to an agent.
// It works while the kill switch is on: rolling back is never blocked.
func (s *Service) RetryRollback(ctx context.Context, user, runID string) (storage.Job, error) {
	j, err := s.Store.RequestRecovery(ctx, runID)
	if err == nil {
		s.Audit(ctx, user, "run.retry-rollback", runID, j.Name)
	}
	return j, err
}

func (s *Service) ActivateKillSwitch(ctx context.Context, user, reason string) (storage.KillSwitch, error) {
	k, err := s.Store.ActivateKillSwitch(ctx, user, reason)
	if err == nil {
		s.Audit(ctx, user, "killswitch.on", "killswitch", reason)
	}
	return k, err
}

func (s *Service) ResetKillSwitch(ctx context.Context, user string) error {
	err := s.Store.ResetKillSwitch(ctx)
	if err == nil {
		s.Audit(ctx, user, "killswitch.off", "killswitch", "")
	}
	return err
}

// ManualSteps tells a person how to undo by hand what a run may have left.
func (s *Service) ManualSteps(ctx context.Context, j storage.Job) ([]string, error) {
	rec, err := s.Store.LoadRun(ctx, j.RunID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	steps := []string{}
	if !rec.MayHaveActiveFault() {
		return steps, nil
	}
	reg := s.Plugins(j.Environment)
	for _, it := range rec.Items {
		if inj, err := reg.Get(it.Plugin); err == nil {
			steps = append(steps, inj.ManualSteps(rec.RunID, it.Target, it.Undo))
		}
	}
	return steps, nil
}

// QueuePosition is how many runs of the environment are ahead of a waiting one.
func (s *Service) QueuePosition(ctx context.Context, j storage.Job) (int, error) {
	if j.State != storage.JobPending {
		return 0, nil
	}
	all, err := s.Store.ListJobs(ctx, storage.JobFilter{Unfinished: true, Kind: j.Kind, Limit: 1000})
	n, behind := 0, true
	for _, o := range all { // newest first: count what comes after j
		if o.RunID == j.RunID {
			behind = false
		} else if !behind && o.Environment == j.Environment && o.State != storage.JobWaitingApproval {
			n++
		}
	}
	return n, err
}

// ---- agents ----

func (s *Service) Settings(environment string) agentproto.Settings {
	env, _ := s.Config.Env(environment)
	return agentproto.Settings{Environment: environment, RenewMs: s.Timings.Renew.Milliseconds(), SelfAbortMs: s.Timings.SelfAbort.Milliseconds(),
		Cluster: env.Kubernetes.ClusterID}
}

// Claim hands the agent the next job of its environment, or nil. A run is
// checked again now: between queueing and this moment the config may have
// changed or its target lock may have been lost.
func (s *Service) Claim(ctx context.Context, environment, agent string, kind storage.JobKind) (*agentproto.Assignment, error) {
	env, ok := s.Config.Env(environment)
	if !ok {
		return nil, fmt.Errorf("environment %s: %w", environment, storage.ErrNotFound)
	}
	for {
		j, err := s.Store.Claim(ctx, storage.ClaimRequest{
			Environment: environment, Owner: agent, Kind: kind, Lease: s.Timings.Lease, MaxConcurrent: env.ConcurrentRuns(),
		})
		if err != nil || j == nil {
			return nil, err
		}
		a := &agentproto.Assignment{
			RunID: j.RunID, Token: j.Token, Kind: j.Kind, Name: j.Name, Fault: j.Fault, IdempotencyKey: j.IdempotencyKey,
			Seed: j.Seed, Experiment: j.Document, Recover: j.State == storage.JobRecovering, NextSeq: 1,
		}
		if j.ExperimentVersion > 0 {
			a.Version = strconv.Itoa(j.ExperimentVersion)
		}
		s.Log.Info("run claimed", "run", j.RunID, "agent", agent, "kind", j.Kind, "recover", a.Recover)
		if a.Recover {
			if a.Record, err = s.Store.LoadRun(ctx, j.RunID); err != nil && !errors.Is(err, storage.ErrNotFound) {
				return nil, err
			}
			if a.NextSeq, err = s.nextSeq(ctx, j.RunID); err != nil {
				return nil, err
			}
			return a, nil
		}
		err = s.readmit(ctx, j)
		if err == nil {
			cfg, err := safety.InForce(ctx, s.Store, s.Config, environment)
			if err != nil {
				return nil, err // as below
			}
			a.MaxTargets = cfg.Guardrails.MaxTargets
			return a, nil
		}
		var invalid *experiment.ValidationError
		if _, ok := safety.AsRejection(err); !ok && !errors.As(err, &invalid) {
			return nil, err // the lease runs out and another agent cleans up
		}
		if err := s.Store.Finish(ctx, j.RunID, j.Token, storage.JobResult{
			Status: string(runner.StatusRejected), Reason: err.Error(), ExitCode: runner.StatusRejected.ExitCode(),
		}); err != nil {
			return nil, err
		}
	}
}

// readmit checks a run again and locks its target. more are approvals that are
// not stored yet.
func (s *Service) readmit(ctx context.Context, j *storage.Job, more ...storage.Approval) error {
	exp, err := s.ParseExperiment(ctx, j.Document)
	if err != nil || j.Kind == storage.JobDryRun {
		return err
	}
	now := *j
	now.Approvals = slices.Concat(j.Approvals, more)
	if err := s.admitOwners(ctx, &now, exp); err != nil {
		return err
	}
	if err := s.AdmitWindow(ctx, exp); err != nil {
		return err
	}
	_, err = safety.AcquireLock(ctx, s.Store, j.TargetKey, j.RunID, s.lockTTL(exp))
	return err
}

func (s *Service) nextSeq(ctx context.Context, runID string) (int64, error) {
	next := int64(1)
	for {
		ev, err := s.Store.Events(ctx, runID, next-1, 1000)
		if err != nil || len(ev) == 0 {
			return next, err
		}
		next = ev[len(ev)-1].Seq + 1
	}
}

// Reap runs until ctx ends. It starts late on purpose: after the server was
// down, agents that kept their runs safe get the chance to report before their
// expired leases are given away.
func (s *Service) Reap(ctx context.Context) {
	for wait := 2 * s.Timings.Renew; ; wait = s.Timings.Renew / 2 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		jobs, err := s.Store.Reap(ctx, s.Timings.MaxWait, s.Timings.MaxApproval)
		if err != nil && ctx.Err() == nil {
			s.Log.Error("reap", "err", err)
		}
		for _, j := range jobs {
			s.Log.Warn("run taken from the queue or its agent", "run", j.RunID, "state", j.State, "status", j.Status, "reason", j.Reason, "agent", j.Owner)
		}
	}
}

// Audit is best effort: the change it describes already happened, and failing
// the request now would tell the caller it did not.
func (s *Service) Audit(ctx context.Context, user, action, object, detail string) {
	if err := s.Store.Audit(context.WithoutCancel(ctx), storage.AuditEntry{User: user, Action: action, Object: object, Detail: detail}); err != nil {
		s.Log.Error("audit entry lost", "user", user, "action", action, "object", object, "err", err)
	}
}

// NewRunID is sortable by time and safe in container, toxic and label names.
func NewRunID() string { return "r" + time.Now().UTC().Format("20060102150405") + "-" + randomHex(4) }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomSeed() int64 {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return max(int64(binary.LittleEndian.Uint64(b)>>1), 1)
}

// RequestID names one request in the log and in its error answer.
func RequestID() string { return randomHex(8) }
