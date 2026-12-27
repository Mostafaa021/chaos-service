package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/rollback"
)

// ControlStore is what the chaos server (`chaosctl serve`, design §12, §20)
// persists on top of Store: accounts, saved experiments, the run queue with its
// leases, live events, the kill switch and the audit log.
//
// It is optional for a provider. The server asks the opened store for it (see
// Control) and refuses to start without it: a queue needs atomic claims across
// processes, which files on one machine can't give. A provider is correct when
// it passes storagetest.RunControl.
//
// Every time comparison (lease expiry, session expiry, waiting too long) uses
// the provider's own clock, never the caller's: server replicas and agents on
// machines with drifting clocks must agree on who owns a run.
type ControlStore interface {
	Store

	// ---- accounts ----

	CreateUser(ctx context.Context, u User) error           // ErrExists
	GetUser(ctx context.Context, name string) (User, error) // ErrNotFound
	ListUsers(ctx context.Context) ([]User, error)          // by name, with SessionUntil
	// UpdateUser changes only the fields that are set, in one step, and returns
	// the result: two changes at the same moment must not undo each other.
	UpdateUser(ctx context.Context, name string, c UserChange) (User, error) // ErrNotFound
	CreateSession(ctx context.Context, tokenHash, user string, ttl time.Duration) error
	// SessionUser returns the enabled user of an unexpired session, or ErrNotFound.
	SessionUser(ctx context.Context, tokenHash string) (User, error)
	DeleteSession(ctx context.Context, tokenHash string) error // unknown = no-op
	DeleteSessionsOf(ctx context.Context, user string) error

	// ---- teams and the services they own (design §7.1) ----

	CreateTeam(ctx context.Context, name string) error // ErrExists
	// DeleteTeam refuses with ErrConflict while the team has members or services.
	DeleteTeam(ctx context.Context, name string) error // ErrNotFound
	ListTeams(ctx context.Context) ([]string, error)   // by name
	Owners(ctx context.Context) ([]Owner, error)       // by environment and service
	// SetOwner gives a service to o.Team ("" = nobody) if it still belongs to
	// from, else ErrConflict. ErrNotFound if there is no such team.
	SetOwner(ctx context.Context, from string, o Owner) error

	// ---- experiments: versions are immutable, runs are pinned to one ----

	CreateExperiment(ctx context.Context, e SavedExperiment) error // stores version 1; ErrExists on the same ID
	// UpdateExperiment adds version from+1 if the latest is still from, else ErrConflict.
	UpdateExperiment(ctx context.Context, id string, from int, e SavedExperiment) (SavedExperiment, error)
	GetExperiment(ctx context.Context, id string, version int) (SavedExperiment, error) // version 0 = latest
	ListExperiments(ctx context.Context, archived bool) ([]SavedExperiment, error)      // latest versions, newest change first
	ArchiveExperiment(ctx context.Context, id string, archived bool) error

	// ---- run queue ----

	// Enqueue adds a pending job. If the idempotency key was used before it
	// returns that job and created=false. ErrKillSwitch while the switch is on
	// (checked in the same transaction, so no run slips past it). A job with
	// Approvals waits for them (JobWaitingApproval) and can't be claimed.
	Enqueue(ctx context.Context, j Job) (job Job, created bool, err error)
	GetJob(ctx context.Context, runID string) (Job, error)
	FindJobByKey(ctx context.Context, key string) (*Job, error) // nil, nil if unused
	ListJobs(ctx context.Context, f JobFilter) ([]Job, error)   // newest first
	// Claim hands out one job of the environment, or nil. A run waiting for
	// recovery always comes first and is never held back by the concurrency
	// limit or the kill switch: something may still be broken.
	Claim(ctx context.Context, c ClaimRequest) (*Job, error)
	// Renew extends the lease and returns the job, so the owner sees abort
	// requests. ErrStaleLease if token is no longer the current one.
	Renew(ctx context.Context, runID string, token int64, lease time.Duration) (Job, error)
	// SaveRunFenced is SaveRun, but only for the current lease holder.
	SaveRunFenced(ctx context.Context, r *rollback.Record, token int64) error
	// AppendEvents stores events in order; one whose Seq is already stored is ignored.
	AppendEvents(ctx context.Context, runID string, token int64, events []StoredEvent) error
	Events(ctx context.Context, runID string, after int64, limit int) ([]StoredEvent, error)
	// Finish ends the job, stores its report and frees its target locks, all or
	// nothing. The locks stay when r.ExitCode is 4: a fault may still be active.
	Finish(ctx context.Context, runID string, token int64, r JobResult) error
	// Decide answers for one team that was asked. The last approval makes the
	// job Pending, a refusal cancels it. ErrConflict if the job no longer waits,
	// or not for that team.
	Decide(ctx context.Context, runID string, d Approval) (Job, error)
	// RequestAbort cancels a pending job (and frees its locks) or flags an
	// active one. A finished job is returned unchanged.
	RequestAbort(ctx context.Context, runID, by, reason string) (Job, error)
	// RequestRecovery queues another rollback of a run that ended with exit
	// code 4. ErrConflict for any other run.
	RequestRecovery(ctx context.Context, runID string) (Job, error)
	// Reap moves runs whose lease expired to recovery, ends dry runs whose
	// lease expired, and cancels jobs that waited longer than maxWait for their
	// turn (counted from the last approval) or than maxApproval for an answer.
	Reap(ctx context.Context, maxWait, maxApproval time.Duration) ([]Job, error)

	// ---- kill switch ----

	KillSwitch(ctx context.Context) (KillSwitch, error)
	// ActivateKillSwitch turns it on, cancels every pending job and flags every
	// active one, in one transaction. Already on = no change.
	ActivateKillSwitch(ctx context.Context, by, reason string) (KillSwitch, error)
	// ResetKillSwitch turns it off. ErrConflict while any run is unfinished.
	ResetKillSwitch(ctx context.Context) error

	// ---- traffic limits (design §15.6) ----

	// TrafficLimits returns the limits administrators have set, by environment.
	TrafficLimits(ctx context.Context) ([]TrafficLimit, error)
	// SetTrafficLimit stores version from+1 if the current one is still from
	// (0 = none yet), else ErrConflict. It sets Version and UpdatedAt.
	SetTrafficLimit(ctx context.Context, from int, l TrafficLimit) (TrafficLimit, error)

	// ---- safety rules (design §7.3) ----

	// Rules returns what administrators made stricter in the app, by environment.
	Rules(ctx context.Context) ([]EnvironmentRules, error)
	// SetRules stores version from+1 if the current one is still from (0 = none
	// yet), else ErrConflict. It sets Version and UpdatedAt.
	SetRules(ctx context.Context, from int, r EnvironmentRules) (EnvironmentRules, error)

	// ---- schedules (design §18) ----

	ListSchedules(ctx context.Context) ([]Schedule, error)            // by name
	GetSchedule(ctx context.Context, id string) (Schedule, error)     // ErrNotFound
	CreateSchedule(ctx context.Context, s Schedule) (Schedule, error) // version 1; ErrExists on the same ID
	// UpdateSchedule stores version from+1 if the current one is still from, else
	// ErrConflict. What happened last time stays.
	UpdateSchedule(ctx context.Context, from int, s Schedule) (Schedule, error)
	DeleteSchedule(ctx context.Context, id string) error // ErrNotFound
	// ClaimSchedule reserves the start at due for lease. false if the schedule is
	// not due at that time any more, or someone else holds it.
	ClaimSchedule(ctx context.Context, id string, due time.Time, lease time.Duration) (bool, error)
	// ScheduleDone notes what became of the start at due, and sets the next one. A
	// schedule that was changed or deleted since then stays as it is.
	ScheduleDone(ctx context.Context, id string, due time.Time, o ScheduleOutcome) error

	// ---- messages (design §21.1) ----

	// ClaimNotice reserves the message with this key for lease. false if it was
	// sent, or someone else holds it. A sender that fails lets the lease run out.
	// Keys are at most 200 characters, and may be forgotten after a week.
	ClaimNotice(ctx context.Context, key string, lease time.Duration) (bool, error)
	NoticeSent(ctx context.Context, key string) error // unknown = no-op

	// ---- agents and audit ----

	SaveAgent(ctx context.Context, a Agent) error // sets LastSeen
	ListAgents(ctx context.Context) ([]Agent, error)
	Audit(ctx context.Context, a AuditEntry) error                      // sets Seq and At
	ListAudit(ctx context.Context, f AuditFilter) ([]AuditEntry, error) // newest first
}

// Control returns the ControlStore of s, if its provider has one.
func Control(s Store) (ControlStore, bool) {
	c, ok := s.(ControlStore)
	return c, ok
}

var (
	ErrExists     = errors.New("already exists")
	ErrConflict   = errors.New("changed by someone else, or not possible in its current state")
	ErrStaleLease = errors.New("the lease on this run is no longer yours")
	ErrKillSwitch = errors.New("the kill switch is on")
)

type User struct {
	Name         string
	Role         string // viewer | engineer | admin | pipeline (internal/control)
	Team         string // "" = none. UpdateUser sets it, CreateUser does not
	PasswordHash string
	Disabled     bool
	CreatedAt    time.Time
	SessionUntil *time.Time // when its last session ends, nil = none. Only ListUsers fills it
}

// UserChange holds what to change; nil = keep.
type UserChange struct {
	Role         *string
	Team         *string // to "" = none. ErrNotFound if there is no such team
	PasswordHash *string
	Disabled     *bool
}

// Owner says which team a service of an environment belongs to.
type Owner struct {
	Environment string `json:"environment"`
	Service     string `json:"service"`
	Team        string `json:"team"`
}

// Approval is the answer of one team that was asked about a run.
type Approval struct {
	Team     string     `json:"team"`         // "" = the administrators: nobody knows whose service it is
	By       string     `json:"by,omitempty"` // "" = no answer yet
	Approved bool       `json:"approved"`
	Reason   string     `json:"reason,omitempty"`
	At       *time.Time `json:"at,omitempty"`
}

// SavedExperiment is one version of an experiment. Document is the experiment
// as JSON, exactly as experiment.Parse reads it.
type SavedExperiment struct {
	ID          string          `json:"id"`
	Version     int             `json:"version"`
	Name        string          `json:"name"`
	Team        string          `json:"team"`
	Environment string          `json:"environment"`
	Fault       string          `json:"fault"`
	Document    json.RawMessage `json:"document,omitempty"`
	UpdatedBy   string          `json:"updatedBy"`
	UpdatedAt   time.Time       `json:"updatedAt"`
	Archived    bool            `json:"archived"`
}

type JobKind string

const (
	JobRun    JobKind = "run"
	JobDryRun JobKind = "dryrun" // resolves targets and queries, injects nothing, takes no lock
)

type JobState string

const (
	JobWaitingApproval JobState = "WaitingApproval" // a team that owns a target has not answered yet
	JobPending         JobState = "Pending"
	JobRunning         JobState = "Running"
	JobRecoveryPending JobState = "RecoveryPending" // its agent is gone: roll back, never resume
	JobRecovering      JobState = "Recovering"
	JobDone            JobState = "Done"
)

// Active reports whether an agent holds, or must take, the job.
func (s JobState) Active() bool {
	return s == JobRunning || s == JobRecoveryPending || s == JobRecovering
}

// Schedule starts runs by itself. What Plan means is internal/control's business.
type Schedule struct {
	ID      string
	Version int
	Name    string
	Plan    json.RawMessage
	SavedBy string // runs start in the name of this person
	SavedAt time.Time
	NextAt  *time.Time // nil = switched off
	// Last is what became of the last time it was due; nil = it never was.
	Last *ScheduleOutcome
}

type ScheduleOutcome struct {
	Due  time.Time  // set by the store
	Run  string     // that was started, or "" and
	Note string     // the reason why none was
	Next *time.Time // the next time; not part of Schedule.Last
}

// Job is one entry of the run queue. The rollback record (Store.LoadRun) stays
// separate: it exists only once an agent started the run.
type Job struct {
	RunID             string          `json:"runId"`
	Kind              JobKind         `json:"kind"`
	State             JobState        `json:"state"`
	Status            string          `json:"status"` // the runner's status, for people
	Reason            string          `json:"reason,omitempty"`
	ExitCode          int             `json:"exitCode"`
	ExperimentID      string          `json:"experimentId,omitempty"`
	ExperimentVersion int             `json:"experimentVersion,omitempty"`
	Name              string          `json:"name"`
	Environment       string          `json:"environment"`
	Fault             string          `json:"fault"`
	Document          json.RawMessage `json:"document,omitempty"`
	TargetKey         string          `json:"targetKey,omitempty"`
	IdempotencyKey    string          `json:"-"`
	Seed              int64           `json:"seed,string"` // a browser can't hold 63 bits in a number
	RequestedBy       string          `json:"requestedBy"`
	Schedule          string          `json:"schedule,omitempty"` // name of the schedule that started it
	BuildURL          string          `json:"buildUrl,omitempty"` // page of the pipeline's build that started it
	Owner             string          `json:"owner,omitempty"`    // the agent
	Token             int64           `json:"-"`                  // fencing token: grows with every change of owner
	LeaseUntil        time.Time       `json:"-"`
	Approvals         []Approval      `json:"approvals,omitempty"` // of the teams that were asked
	AbortRequested    bool            `json:"abortRequested"`
	AbortReason       string          `json:"abortReason,omitempty"` // "aborted by sara: wrong target"
	CreatedAt         time.Time       `json:"createdAt"`
	StartedAt         *time.Time      `json:"startedAt,omitempty"`
	FinishedAt        *time.Time      `json:"finishedAt,omitempty"`
}

// What the store itself writes when a job ends without an agent. Same words and
// exit codes as internal/runner, which this package can't import.
const (
	StatusPending         = "Pending"
	StatusWaitingApproval = "WaitingApproval"
	StatusRecoveryPending = "RecoveryPending"
	StatusCancelled       = "Cancelled"
	StatusError           = "Error"
	ExitCancelled         = 2
	ExitError             = 3
	ExitNeedsManual       = 4

	ReasonWaitedTooLong = "waited too long for its turn"
	ReasonNotApproved   = "nobody answered the request for approval in time"
	ReasonAgentLost     = "the agent stopped responding"
)

// AbortReason is what an aborted run reports.
func AbortReason(by, reason string) string {
	if reason == "" {
		return "aborted by " + by
	}
	return "aborted by " + by + ": " + reason
}

// TeamName is what people read for a team that was asked.
func TeamName(team string) string {
	if team == "" {
		return "the administrators"
	}
	return "team " + team
}

// DeclineReason is what a run reports that a team refused.
func DeclineReason(d Approval) string {
	return "declined by " + d.By + " for " + TeamName(d.Team) + ": " + d.Reason
}

// Answer returns as with d filled in, and whether every team has approved now.
// ErrConflict if d's team was not asked or has answered already.
func Answer(as []Approval, d Approval) (out []Approval, all bool, err error) {
	out = slices.Clone(as)
	i := slices.IndexFunc(out, func(a Approval) bool { return strings.EqualFold(a.Team, d.Team) })
	if i < 0 || out[i].By != "" {
		return as, false, fmt.Errorf("%s was not asked, or has answered already: %w", TeamName(d.Team), ErrConflict)
	}
	d.Team = out[i].Team
	out[i] = d
	return out, !slices.ContainsFunc(out, func(a Approval) bool { return !a.Approved }), nil
}

type JobFilter struct {
	Kind           JobKind // "" = JobRun
	Unfinished     bool
	WaitsApproval  bool      // for the answer of a team
	NeedsAttention bool      // finished with exit code 4
	Since          time.Time // created or finished at or after it; zero = ever
	Finished       bool
	ExperimentID   string
	Status         string
	Environment    string
	Name           string // a part of it; upper and lower case are the same
	RequestedBy    string
	Period
	Before string // the ID of a run: only those requested before it
	Limit  int    // 0 = 100
}

type ClaimRequest struct {
	Environment   string
	Owner         string
	Kind          JobKind
	Lease         time.Duration
	MaxConcurrent int // runs of the environment at once (JobRun only)
}

type JobResult struct {
	Status   string
	Reason   string
	ExitCode int
	Report   []byte // JSON; nil = none
}

type StoredEvent struct {
	Seq  int64           `json:"seq"` // from 1, per run
	Data json.RawMessage `json:"data"`
}

type KillSwitch struct {
	On     bool       `json:"on"`
	By     string     `json:"by,omitempty"`
	Reason string     `json:"reason,omitempty"`
	At     *time.Time `json:"at,omitempty"`
}

// KillSwitchReason is what a run stopped by the switch reports.
func KillSwitchReason(by, reason string) string {
	return "kill switch pressed by " + by + ": " + reason
}

// EnvironmentRules are the safety rules set in the app for one environment.
// What they mean is internal/safety's business.
type EnvironmentRules struct {
	Environment string
	Version     int
	Rules       json.RawMessage
	UpdatedBy   string
	UpdatedAt   time.Time
}

// TrafficLimit is the most extra traffic an experiment may ask for in one
// environment, in requests per second. 0 = none.
type TrafficLimit struct {
	Environment string    `json:"-"`
	Version     int       `json:"version"`
	Limit       int       `json:"limit"`
	Previous    int       `json:"previous"`
	UpdatedBy   string    `json:"updatedBy"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type Agent struct {
	Name        string    `json:"name"`
	Environment string    `json:"environment"`
	Version     string    `json:"version"`
	LastSeen    time.Time `json:"lastSeen"`
}

// Period is a time from From up to To, without To. Zero = no limit.
type Period struct{ From, To time.Time }

func (p Period) Holds(t time.Time) bool {
	return !t.Before(p.From) && (p.To.IsZero() || t.Before(p.To))
}

type AuditFilter struct {
	User   string
	Action string
	About  string // a part of the object or the detail; upper and lower case are the same
	Period
	Before int64 // Seq of an entry: only older ones; 0 = all
	Limit  int   // 0 = 100
}

type AuditEntry struct {
	Seq    int64     `json:"seq"`
	At     time.Time `json:"at"`
	User   string    `json:"user"`
	Action string    `json:"action"` // e.g. run.start, killswitch.on
	Object string    `json:"object"` // e.g. the run ID
	Detail string    `json:"detail,omitempty"`
}
