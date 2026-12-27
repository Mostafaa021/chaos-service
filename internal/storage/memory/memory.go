// Package memory is an in-process storage provider with the full control
// store. It exists for unit tests of the server and the agent: it passes the
// same conformance suites as SQL Server, so a test against it means something.
// It is not registered as a selectable provider, because it forgets everything
// when the process ends, including what must be rolled back.
package memory

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

type session struct {
	user    string
	expires time.Time
}

// Store implements storage.ControlStore.
type Store struct {
	mu       sync.Mutex
	offset   time.Duration // see Advance
	runs     map[string][]byte
	reports  map[string][]byte
	reported map[string]time.Time // by run: when its report was saved
	locks    map[string]storage.Lock
	users    map[string]storage.User
	sessions map[string]session
	exps     map[string][]storage.SavedExperiment // by ID, index = version-1
	archived map[string]bool
	teams    map[string]string           // name by lower-case name
	owners   map[[2]string]storage.Owner // by lower-case environment and service
	jobs     []*storage.Job              // oldest first
	approved map[string]time.Time        // by run: when the last team approved
	events   map[string][]storage.StoredEvent
	kill     storage.KillSwitch
	agents   map[string]storage.Agent
	audit    []storage.AuditEntry
	limits   map[string]storage.TrafficLimit
	rules    map[string]storage.EnvironmentRules
	notices  map[string]*notice
	plans    map[string]*schedule
}

type schedule struct {
	storage.Schedule
	claimed time.Time // until then a server starts the run that is due
}

type notice struct {
	until time.Time // reserved
	sent  bool
}

var _ storage.ControlStore = (*Store)(nil)

func New() *Store {
	return &Store{
		runs: map[string][]byte{}, reports: map[string][]byte{}, reported: map[string]time.Time{}, locks: map[string]storage.Lock{},
		users: map[string]storage.User{}, sessions: map[string]session{},
		exps: map[string][]storage.SavedExperiment{}, archived: map[string]bool{},
		events: map[string][]storage.StoredEvent{}, agents: map[string]storage.Agent{},
		limits: map[string]storage.TrafficLimit{}, teams: map[string]string{}, owners: map[[2]string]storage.Owner{},
		approved: map[string]time.Time{}, notices: map[string]*notice{}, rules: map[string]storage.EnvironmentRules{},
		plans: map[string]*schedule{},
	}
}

// Advance moves the store's clock forward, so tests expire leases without waiting.
func (s *Store) Advance(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.offset += d
}

func (s *Store) now() time.Time { return time.Now().UTC().Add(s.offset) }

func (s *Store) Now(context.Context) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now(), nil
}

func (s *Store) Describe() string { return "memory" }
func (s *Store) Close() error     { return nil }

// ---- runs, reports, locks ----

func (s *Store) SaveRun(_ context.Context, r *rollback.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveRun(r)
}

func (s *Store) saveRun(r *rollback.Record) error {
	r.UpdatedAt = s.now()
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	s.runs[r.RunID] = b
	return nil
}

func (s *Store) LoadRun(_ context.Context, id string) (*rollback.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.runs[id]
	if !ok {
		return nil, fmt.Errorf("run %s: %w", id, storage.ErrNotFound)
	}
	var r rollback.Record
	return &r, json.Unmarshal(b, &r)
}

func (s *Store) ListRuns(_ context.Context, f storage.RunFilter) ([]*rollback.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []*rollback.Record{}
	for _, b := range s.runs {
		var r rollback.Record
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, err
		}
		out = append(out, &r)
	}
	return f.Choose(out)
}

func (s *Store) FindRunByKey(ctx context.Context, key string) (*rollback.Record, error) {
	if key == "" {
		return nil, nil
	}
	all, err := s.ListRuns(ctx, storage.RunFilter{})
	for _, r := range all {
		if r.IdempotencyKey == key {
			return r, err
		}
	}
	return nil, err
}

func (s *Store) SaveReport(_ context.Context, id string, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveReport(id, b)
	return nil
}

func (s *Store) saveReport(id string, b []byte) {
	s.reports[id], s.reported[id] = slices.Clone(b), s.now()
}

func (s *Store) Prune(_ context.Context, before time.Time, dryRun bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := map[string]bool{} // by run: whether everything about it is old and ended
	and := func(id string, ended bool, at time.Time) {
		was, known := old[id]
		old[id] = ended && at.Before(before) && (was || !known)
	}
	for id, b := range s.runs {
		var r rollback.Record
		if err := json.Unmarshal(b, &r); err != nil {
			return 0, err
		}
		and(id, !r.NeedsCleanup(), r.UpdatedAt)
	}
	for id, at := range s.reported {
		and(id, true, at)
	}
	for _, j := range s.jobs {
		if j.FinishedAt == nil {
			and(j.RunID, false, time.Time{})
			continue
		}
		and(j.RunID, j.State == storage.JobDone && j.ExitCode != storage.ExitNeedsManual, *j.FinishedAt)
	}
	n := 0
	for id, gone := range old {
		if !gone {
			continue
		}
		if n++; !dryRun {
			delete(s.runs, id)
			delete(s.reports, id)
			delete(s.reported, id)
			delete(s.events, id)
			delete(s.approved, id)
			s.jobs = slices.DeleteFunc(s.jobs, func(j *storage.Job) bool { return j.RunID == id })
		}
	}
	return n, nil
}

func (s *Store) LoadReport(_ context.Context, id string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.reports[id]
	if !ok {
		return nil, fmt.Errorf("report %s: %w", id, storage.ErrNotFound)
	}
	return slices.Clone(b), nil
}

func (s *Store) TryLock(_ context.Context, key, runID string, ttl time.Duration) (storage.Lock, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.locks[key]; ok {
		return l, l.RunID == runID, nil
	}
	l := storage.Lock{Key: key, RunID: runID, AcquiredAt: s.now(), ExpiresAt: s.now().Add(ttl)}
	s.locks[key] = l
	return l, true, nil
}

func (s *Store) TakeOverLock(_ context.Context, key, from, to string, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.locks[key]; !ok || l.RunID != from {
		return false, nil
	}
	s.locks[key] = storage.Lock{Key: key, RunID: to, AcquiredAt: s.now(), ExpiresAt: s.now().Add(ttl)}
	return true, nil
}

func (s *Store) ReleaseLock(_ context.Context, key, runID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks[key].RunID == runID {
		delete(s.locks, key)
	}
	return nil
}

func (s *Store) ReleaseLocksHeldBy(_ context.Context, runID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.releaseHeldBy(runID), nil
}

func (s *Store) releaseHeldBy(runID string) []string {
	var keys []string
	for k, l := range s.locks {
		if l.RunID == runID {
			keys = append(keys, k)
			delete(s.locks, k)
		}
	}
	return keys
}

// ---- accounts ----

func (s *Store) CreateUser(_ context.Context, u storage.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := strings.ToLower(u.Name)
	if _, dup := s.users[k]; dup {
		return fmt.Errorf("user %s: %w", u.Name, storage.ErrExists)
	}
	u.CreatedAt, u.Team = s.now(), ""
	s.users[k] = u
	return nil
}

func (s *Store) GetUser(_ context.Context, name string) (storage.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[strings.ToLower(name)]
	if !ok {
		return u, fmt.Errorf("user %s: %w", name, storage.ErrNotFound)
	}
	return u, nil
}

func (s *Store) ListUsers(context.Context) ([]storage.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []storage.User{}
	for k, u := range s.users {
		for _, se := range s.sessions {
			if se.user == k && s.now().Before(se.expires) && (u.SessionUntil == nil || se.expires.After(*u.SessionUntil)) {
				until := se.expires
				u.SessionUntil = &until
			}
		}
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

func (s *Store) UpdateUser(_ context.Context, name string, c storage.UserChange) (storage.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := strings.ToLower(name)
	u, ok := s.users[k]
	if !ok {
		return u, fmt.Errorf("user %s: %w", name, storage.ErrNotFound)
	}
	if c.Role != nil {
		u.Role = *c.Role
	}
	if c.Team != nil {
		if u.Team = s.teams[strings.ToLower(*c.Team)]; u.Team == "" && *c.Team != "" {
			return u, fmt.Errorf("team %s: %w", *c.Team, storage.ErrNotFound)
		}
	}
	if c.PasswordHash != nil {
		u.PasswordHash = *c.PasswordHash
	}
	if c.Disabled != nil {
		u.Disabled = *c.Disabled
	}
	s.users[k] = u
	return u, nil
}

func (s *Store) CreateSession(_ context.Context, hash, user string, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[hash] = session{user: strings.ToLower(user), expires: s.now().Add(ttl)}
	return nil
}

func (s *Store) SessionUser(_ context.Context, hash string) (storage.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	se, ok := s.sessions[hash]
	u := s.users[se.user]
	if !ok || !s.now().Before(se.expires) || u.Name == "" || u.Disabled {
		return storage.User{}, fmt.Errorf("session: %w", storage.ErrNotFound)
	}
	return u, nil
}

func (s *Store) DeleteSession(_ context.Context, hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, hash)
	return nil
}

func (s *Store) DeleteSessionsOf(_ context.Context, user string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, se := range s.sessions {
		if se.user == strings.ToLower(user) {
			delete(s.sessions, k)
		}
	}
	return nil
}

// ---- teams and owners ----

func (s *Store) CreateTeam(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := strings.ToLower(name)
	if _, dup := s.teams[k]; dup {
		return fmt.Errorf("team %s: %w", name, storage.ErrExists)
	}
	s.teams[k] = name
	return nil
}

func (s *Store) DeleteTeam(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := strings.ToLower(name)
	if _, ok := s.teams[k]; !ok {
		return fmt.Errorf("team %s: %w", name, storage.ErrNotFound)
	}
	used := false
	for _, u := range s.users {
		used = used || strings.EqualFold(u.Team, name)
	}
	for _, o := range s.owners {
		used = used || strings.EqualFold(o.Team, name)
	}
	if used {
		return fmt.Errorf("team %s still has members or services: %w", name, storage.ErrConflict)
	}
	delete(s.teams, k)
	return nil
}

func (s *Store) ListTeams(context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, n := range s.teams {
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return out, nil
}

func (s *Store) Owners(context.Context) ([]storage.Owner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []storage.Owner{}
	for _, o := range s.owners {
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b storage.Owner) int {
		return cmp.Or(strings.Compare(a.Environment, b.Environment), strings.Compare(a.Service, b.Service))
	})
	return out, nil
}

func (s *Store) SetOwner(_ context.Context, from string, o storage.Owner) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := [2]string{strings.ToLower(o.Environment), strings.ToLower(o.Service)}
	if !strings.EqualFold(s.owners[k].Team, from) {
		return fmt.Errorf("owner of %s: %w", o.Service, storage.ErrConflict)
	}
	if o.Team == "" {
		delete(s.owners, k)
		return nil
	}
	name, ok := s.teams[strings.ToLower(o.Team)]
	if !ok {
		return fmt.Errorf("team %s: %w", o.Team, storage.ErrNotFound)
	}
	o.Team = name
	s.owners[k] = o
	return nil
}

// ---- experiments ----

func (s *Store) CreateExperiment(_ context.Context, e storage.SavedExperiment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.exps[e.ID]; dup {
		return fmt.Errorf("experiment %s: %w", e.ID, storage.ErrExists)
	}
	e.Version, e.UpdatedAt, e.Archived = 1, s.now(), false
	s.exps[e.ID] = []storage.SavedExperiment{e}
	return nil
}

func (s *Store) UpdateExperiment(_ context.Context, id string, from int, e storage.SavedExperiment) (storage.SavedExperiment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vs, ok := s.exps[id]
	if !ok {
		return e, fmt.Errorf("experiment %s: %w", id, storage.ErrNotFound)
	}
	if len(vs) != from || s.archived[id] {
		return e, fmt.Errorf("experiment %s: %w", id, storage.ErrConflict)
	}
	e.ID, e.Version, e.UpdatedAt, e.Archived = id, from+1, s.now(), false
	s.exps[id] = append(vs, e)
	return e, nil
}

func (s *Store) GetExperiment(_ context.Context, id string, version int) (storage.SavedExperiment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vs := s.exps[id]
	if version == 0 {
		version = len(vs)
	}
	if version < 1 || version > len(vs) {
		return storage.SavedExperiment{}, fmt.Errorf("experiment %s: %w", id, storage.ErrNotFound)
	}
	e := vs[version-1]
	e.Archived = s.archived[id]
	return e, nil
}

func (s *Store) ListExperiments(_ context.Context, archived bool) ([]storage.SavedExperiment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []storage.SavedExperiment{}
	for id, vs := range s.exps {
		if s.archived[id] == archived {
			e := vs[len(vs)-1]
			e.Archived = archived
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func (s *Store) ArchiveExperiment(_ context.Context, id string, archived bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.exps[id]; !ok {
		return fmt.Errorf("experiment %s: %w", id, storage.ErrNotFound)
	}
	s.archived[id] = archived
	return nil
}

// ---- run queue ----

func (s *Store) job(id string) (*storage.Job, error) {
	for _, j := range s.jobs {
		if j.RunID == id {
			return j, nil
		}
	}
	return nil, fmt.Errorf("run %s: %w", id, storage.ErrNotFound)
}

func (s *Store) Enqueue(_ context.Context, j storage.Job) (storage.Job, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.IdempotencyKey != "" {
		for _, o := range s.jobs {
			if o.IdempotencyKey == j.IdempotencyKey {
				return *o, false, nil
			}
		}
	}
	if s.kill.On {
		return j, false, storage.ErrKillSwitch
	}
	if _, err := s.job(j.RunID); err == nil {
		return j, false, fmt.Errorf("run %s: %w", j.RunID, storage.ErrExists)
	}
	j.State, j.Status, j.CreatedAt, j.Token = storage.JobPending, storage.StatusPending, s.now(), 0
	if len(j.Approvals) > 0 {
		j.State, j.Status = storage.JobWaitingApproval, storage.StatusWaitingApproval
	}
	s.jobs = append(s.jobs, &j)
	return j, true, nil
}

func (s *Store) GetJob(_ context.Context, id string) (storage.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.job(id)
	if err != nil {
		return storage.Job{}, err
	}
	return *j, nil
}

func (s *Store) FindJobByKey(_ context.Context, key string) (*storage.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if key != "" && j.IdempotencyKey == key {
			c := *j
			return &c, nil
		}
	}
	return nil, nil
}

func (s *Store) ListJobs(_ context.Context, f storage.JobFilter) ([]storage.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Kind == "" {
		f.Kind = storage.JobRun
	}
	if f.Limit <= 0 {
		f.Limit = 100
	}
	jobs := s.jobs
	if f.Before != "" {
		jobs = jobs[:max(0, slices.IndexFunc(jobs, func(j *storage.Job) bool { return j.RunID == f.Before }))]
	}
	out := []storage.Job{}
	for _, j := range slices.Backward(jobs) {
		if j.Kind != f.Kind || f.Unfinished && j.State == storage.JobDone || f.Finished && j.State != storage.JobDone ||
			f.WaitsApproval && j.State != storage.JobWaitingApproval ||
			f.NeedsAttention && (j.State != storage.JobDone || j.ExitCode != storage.ExitNeedsManual) ||
			f.ExperimentID != "" && j.ExperimentID != f.ExperimentID ||
			f.Status != "" && j.Status != f.Status || f.Environment != "" && j.Environment != f.Environment ||
			!has(j.Name, f.Name) || f.RequestedBy != "" && !strings.EqualFold(j.RequestedBy, f.RequestedBy) || !f.Holds(j.CreatedAt) ||
			j.CreatedAt.Before(f.Since) && (j.FinishedAt == nil || j.FinishedAt.Before(f.Since)) {
			continue
		}
		if out = append(out, *j); len(out) == f.Limit {
			break
		}
	}
	return out, nil
}

func (s *Store) Claim(_ context.Context, c storage.ClaimRequest) (*storage.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var pick *storage.Job
	active := 0
	for _, j := range s.jobs {
		if j.Environment != c.Environment || j.Kind != c.Kind {
			continue
		}
		if j.State.Active() {
			active++
		}
		if j.State == storage.JobRecoveryPending && (pick == nil || pick.State == storage.JobPending) ||
			j.State == storage.JobPending && pick == nil {
			pick = j
		}
	}
	if pick == nil {
		return nil, nil
	}
	now := s.now()
	if pick.State == storage.JobRecoveryPending {
		pick.State = storage.JobRecovering
	} else {
		if c.Kind == storage.JobRun && active >= c.MaxConcurrent {
			return nil, nil
		}
		pick.State, pick.StartedAt = storage.JobRunning, &now
	}
	pick.Owner, pick.Token, pick.LeaseUntil = c.Owner, pick.Token+1, now.Add(c.Lease)
	j := *pick
	return &j, nil
}

// held returns the job if token is its current lease.
func (s *Store) held(id string, token int64) (*storage.Job, error) {
	j, err := s.job(id)
	if err != nil {
		return nil, err
	}
	if j.Token != token || j.State != storage.JobRunning && j.State != storage.JobRecovering {
		return nil, fmt.Errorf("run %s: %w", id, storage.ErrStaleLease)
	}
	return j, nil
}

func (s *Store) Renew(_ context.Context, id string, token int64, lease time.Duration) (storage.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.held(id, token)
	if err != nil {
		return storage.Job{}, err
	}
	j.LeaseUntil = s.now().Add(lease)
	return *j, nil
}

func (s *Store) SaveRunFenced(_ context.Context, r *rollback.Record, token int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.held(r.RunID, token)
	if err != nil {
		return err
	}
	j.Status = r.Status
	return s.saveRun(r)
}

func (s *Store) AppendEvents(_ context.Context, id string, token int64, ev []storage.StoredEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.held(id, token); err != nil {
		return err
	}
	for _, e := range ev {
		if !slices.ContainsFunc(s.events[id], func(o storage.StoredEvent) bool { return o.Seq == e.Seq }) {
			s.events[id] = append(s.events[id], e)
		}
	}
	return nil
}

func (s *Store) Events(_ context.Context, id string, after int64, limit int) ([]storage.StoredEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []storage.StoredEvent{}
	for _, e := range s.events[id] {
		if e.Seq > after {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) Finish(_ context.Context, id string, token int64, r storage.JobResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, err := s.job(id); err == nil && j.State == storage.JobDone && j.Token == token && token > 0 {
		return nil // the first answer got lost and the agent asks again
	}
	j, err := s.held(id, token)
	if err != nil {
		return err
	}
	s.done(j, r.Status, r.Reason, r.ExitCode)
	if r.Report != nil {
		s.saveReport(id, r.Report)
	}
	return nil
}

func (s *Store) done(j *storage.Job, status, reason string, exit int) {
	now := s.now()
	j.State, j.Status, j.Reason, j.ExitCode, j.FinishedAt = storage.JobDone, status, reason, exit, &now
	if exit != storage.ExitNeedsManual {
		s.releaseHeldBy(j.RunID)
	}
}

func (s *Store) Decide(_ context.Context, id string, d storage.Approval) (storage.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.job(id)
	if err != nil {
		return storage.Job{}, err
	}
	if j.State != storage.JobWaitingApproval {
		return *j, fmt.Errorf("run %s doesn't wait for an approval: %w", id, storage.ErrConflict)
	}
	now := s.now()
	d.At = &now
	as, all, err := storage.Answer(j.Approvals, d)
	if err != nil {
		return *j, err
	}
	j.Approvals = as
	switch {
	case !d.Approved:
		s.done(j, storage.StatusCancelled, storage.DeclineReason(d), storage.ExitCancelled)
	case all:
		j.State, j.Status = storage.JobPending, storage.StatusPending
		s.approved[id] = now
	}
	return *j, nil
}

func (s *Store) RequestAbort(_ context.Context, id, by, reason string) (storage.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.job(id)
	if err != nil {
		return storage.Job{}, err
	}
	s.abort(j, storage.AbortReason(by, reason))
	return *j, nil
}

func (s *Store) abort(j *storage.Job, why string) {
	switch {
	case j.State == storage.JobDone:
	case j.State == storage.JobPending || j.State == storage.JobWaitingApproval:
		s.done(j, storage.StatusCancelled, why, storage.ExitCancelled)
	case !j.AbortRequested:
		j.AbortRequested, j.AbortReason = true, why
	}
}

func (s *Store) RequestRecovery(_ context.Context, id string) (storage.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.job(id)
	if err != nil {
		return storage.Job{}, err
	}
	if j.State != storage.JobDone || j.ExitCode != storage.ExitNeedsManual {
		return *j, fmt.Errorf("run %s: %w", id, storage.ErrConflict)
	}
	j.State, j.Status, j.FinishedAt = storage.JobRecoveryPending, storage.StatusRecoveryPending, nil
	return *j, nil
}

func (s *Store) Reap(_ context.Context, maxWait, maxApproval time.Duration) ([]storage.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []storage.Job
	now := s.now()
	for _, j := range s.jobs {
		since := j.CreatedAt
		if at, ok := s.approved[j.RunID]; ok {
			since = at
		}
		held := j.State == storage.JobRunning || j.State == storage.JobRecovering
		switch {
		case held && !now.Before(j.LeaseUntil) && j.Kind == storage.JobDryRun:
			s.done(j, storage.StatusError, storage.ReasonAgentLost, storage.ExitError)
		case held && !now.Before(j.LeaseUntil):
			j.State, j.Status = storage.JobRecoveryPending, storage.StatusRecoveryPending
		case j.State == storage.JobWaitingApproval && now.Sub(since) >= maxApproval:
			s.done(j, storage.StatusCancelled, storage.ReasonNotApproved, storage.ExitCancelled)
		case j.State == storage.JobPending && now.Sub(since) >= maxWait:
			s.done(j, storage.StatusCancelled, storage.ReasonWaitedTooLong, storage.ExitCancelled)
		default:
			continue
		}
		out = append(out, *j)
	}
	return out, nil
}

// ---- kill switch, agents, audit ----

func (s *Store) KillSwitch(context.Context) (storage.KillSwitch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kill, nil
}

func (s *Store) ActivateKillSwitch(_ context.Context, by, reason string) (storage.KillSwitch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kill.On {
		return s.kill, nil
	}
	now := s.now()
	s.kill = storage.KillSwitch{On: true, By: by, Reason: reason, At: &now}
	for _, j := range s.jobs {
		s.abort(j, storage.KillSwitchReason(by, reason))
	}
	return s.kill, nil
}

func (s *Store) ResetKillSwitch(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if s.kill.On && j.State != storage.JobDone {
			return fmt.Errorf("run %s is not finished: %w", j.RunID, storage.ErrConflict)
		}
	}
	s.kill = storage.KillSwitch{}
	return nil
}

func (s *Store) TrafficLimits(context.Context) ([]storage.TrafficLimit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []storage.TrafficLimit{}
	for _, l := range s.limits {
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b storage.TrafficLimit) int { return strings.Compare(a.Environment, b.Environment) })
	return out, nil
}

func (s *Store) SetTrafficLimit(_ context.Context, from int, l storage.TrafficLimit) (storage.TrafficLimit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.limits[l.Environment].Version != from {
		return l, fmt.Errorf("traffic limit of %s: %w", l.Environment, storage.ErrConflict)
	}
	l.Version, l.UpdatedAt = from+1, s.now()
	s.limits[l.Environment] = l
	return l, nil
}

func (s *Store) Rules(context.Context) ([]storage.EnvironmentRules, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.SortedFunc(maps.Values(s.rules), func(a, b storage.EnvironmentRules) int { return strings.Compare(a.Environment, b.Environment) }), nil
}

func (s *Store) SetRules(_ context.Context, from int, r storage.EnvironmentRules) (storage.EnvironmentRules, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rules[r.Environment].Version != from {
		return r, fmt.Errorf("safety rules of %s: %w", r.Environment, storage.ErrConflict)
	}
	r.Version, r.UpdatedAt = from+1, s.now()
	s.rules[r.Environment] = r
	return r, nil
}

// ---- schedules ----

func (s *Store) ListSchedules(context.Context) ([]storage.Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []storage.Schedule{}
	for _, p := range s.plans {
		out = append(out, p.Schedule)
	}
	slices.SortFunc(out, func(a, b storage.Schedule) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (s *Store) schedule(id string) (*schedule, error) {
	if p, ok := s.plans[id]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("schedule %s: %w", id, storage.ErrNotFound)
}

func (s *Store) GetSchedule(_ context.Context, id string) (storage.Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.schedule(id)
	if err != nil {
		return storage.Schedule{}, err
	}
	return p.Schedule, nil
}

func (s *Store) CreateSchedule(_ context.Context, sc storage.Schedule) (storage.Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.plans[sc.ID]; ok {
		return sc, fmt.Errorf("schedule %s: %w", sc.ID, storage.ErrExists)
	}
	sc.Version, sc.SavedAt, sc.Last = 1, s.now(), nil
	s.plans[sc.ID] = &schedule{Schedule: sc}
	return sc, nil
}

func (s *Store) UpdateSchedule(_ context.Context, from int, sc storage.Schedule) (storage.Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.schedule(sc.ID)
	if err != nil {
		return sc, err
	}
	if p.Version != from {
		return p.Schedule, fmt.Errorf("schedule %s: %w", sc.ID, storage.ErrConflict)
	}
	sc.Version, sc.SavedAt, sc.Last = from+1, s.now(), p.Last
	s.plans[sc.ID] = &schedule{Schedule: sc}
	return sc, nil
}

func (s *Store) DeleteSchedule(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.schedule(id)
	delete(s.plans, id)
	return err
}

func (s *Store) ClaimSchedule(_ context.Context, id string, due time.Time, lease time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now := s.plans[id], s.now()
	if p == nil || p.NextAt == nil || !p.NextAt.Equal(due) || due.After(now) || p.claimed.After(now) {
		return false, nil
	}
	p.claimed = now.Add(lease)
	return true, nil
}

func (s *Store) ScheduleDone(_ context.Context, id string, due time.Time, o storage.ScheduleOutcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.plans[id]; p != nil && p.NextAt != nil && p.NextAt.Equal(due) {
		p.Last, p.NextAt, p.claimed = &storage.ScheduleOutcome{Due: due, Run: o.Run, Note: o.Note}, o.Next, time.Time{}
	}
	return nil
}

// ---- messages ----

func (s *Store) ClaimNotice(_ context.Context, key string, lease time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, now := s.notices[key], s.now()
	if n != nil && (n.sent || now.Before(n.until)) {
		return false, nil
	}
	s.notices[key] = &notice{until: now.Add(lease)}
	return true, nil
}

func (s *Store) NoticeSent(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.notices[key]; n != nil {
		n.sent = true
	}
	return nil
}

func (s *Store) SaveAgent(_ context.Context, a storage.Agent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a.LastSeen = s.now()
	s.agents[a.Name] = a
	return nil
}

func (s *Store) ListAgents(context.Context) ([]storage.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []storage.Agent{}
	for _, a := range s.agents {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Store) Audit(_ context.Context, a storage.AuditEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a.At = s.now()
	a.Seq = int64(len(s.audit)) + 1
	s.audit = append(s.audit, a)
	return nil
}

func (s *Store) ListAudit(_ context.Context, f storage.AuditFilter) ([]storage.AuditEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Limit <= 0 {
		f.Limit = 100
	}
	out := []storage.AuditEntry{}
	for _, a := range slices.Backward(s.audit) {
		if f.Before != 0 && a.Seq >= f.Before || f.User != "" && !strings.EqualFold(a.User, f.User) || f.Action != "" && a.Action != f.Action ||
			!has(a.Object, f.About) && !has(a.Detail, f.About) || !f.Holds(a.At) {
			continue
		}
		if out = append(out, a); len(out) == f.Limit {
			break
		}
	}
	return out, nil
}

func has(s, part string) bool { return strings.Contains(strings.ToLower(s), strings.ToLower(part)) }
