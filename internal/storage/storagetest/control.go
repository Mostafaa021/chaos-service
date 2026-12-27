package storagetest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// RunControl is the conformance suite of storage.ControlStore. Unlike Run it
// needs a store nobody else uses: the kill switch and Reap act on every run.
// Each test ends the jobs it queued.
func RunControl(t *testing.T, open func(t *testing.T) storage.ControlStore) {
	tests := []struct {
		name string
		fn   func(*testing.T, storage.ControlStore)
	}{
		{"Users", users},
		{"Sessions", sessions},
		{"ExperimentVersions", experimentVersions},
		{"ConcurrentEditsHaveOneWinner", concurrentEdits},
		{"QueueRoundTrip", queueRoundTrip},
		{"IdempotencyKeyIsUsedOnce", idempotencyKey},
		{"ConcurrentClaimsHaveOneWinner", concurrentClaims},
		{"ConcurrencyLimitHoldsAcrossClaimers", concurrencyLimit},
		{"ClaimsAreOldestFirstPerEnvironmentAndKind", claimOrder},
		{"StaleTokenChangesNothing", staleToken},
		{"ExpiredLeaseGoesToRecovery", expiredLease},
		{"RecoveryIsClaimedFirstDespiteTheLimit", recoveryFirst},
		{"ExpiredDryRunEnds", expiredDryRun},
		{"WaitingTooLongIsCancelled", waitedTooLong},
		{"FinishIsRepeatableAndFreesLocks", finish},
		{"ManualInterventionKeepsTheLock", manualKeepsLock},
		{"Abort", abort},
		{"EventsResumeWithoutGapsOrDuplicates", events},
		{"KillSwitch", killSwitch},
		{"KillSwitchRacesEnqueue", killSwitchRace},
		{"TrafficLimits", trafficLimits},
		{"ConcurrentLimitChangesHaveOneWinner", concurrentLimits},
		{"SafetyRules", safetyRules},
		{"ConcurrentRuleChangesHaveOneWinner", concurrentRules},
		{"Schedules", schedules},
		{"ADueScheduleIsClaimedOnce", claimSchedule},
		{"Teams", teams},
		{"ApprovalsHoldARunBack", approvals},
		{"ConcurrentApprovalsAllCount", concurrentApprovals},
		{"UnansweredApprovalEndsAndTheWaitForATurnStartsAfterIt", approvalWaits},
		{"NoticesAreSentOnce", notices},
		{"JobsSince", jobsSince},
		{"PruneRemovesARunFromTheQueueToo", pruneJobs},
		{"AgentsAndAudit", agentsAndAudit},
		{"AuditCanBeSearched", auditSearch},
		{"OldRunsCanBeFound", oldRuns},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := open(t)
			t.Cleanup(func() { _ = s.Close() })
			tc.fn(t, s)
		})
	}
}

var bg = context.Background()

func newJob(env string) storage.Job {
	return storage.Job{
		RunID: id("job"), Kind: storage.JobRun, Name: "payments latency", Environment: env, Fault: "toxiproxy.latency",
		Schedule: "Weekly", BuildURL: "https://jenkins.example/job/pay/7/", ExperimentID: "e1", ExperimentVersion: 3, Document: json.RawMessage(`{"kind":"Experiment"}`),
		TargetKey: "mesh/toxiproxy", Seed: 1 << 60, RequestedBy: "sara",
	}
}

func enqueue(t *testing.T, s storage.ControlStore, j storage.Job) storage.Job {
	t.Helper()
	got, created, err := s.Enqueue(bg, j)
	must(t, err)
	if !created {
		t.Fatal("a new job must be created")
	}
	return got
}

func claim(t *testing.T, s storage.ControlStore, env string, lease time.Duration) *storage.Job {
	t.Helper()
	j, err := s.Claim(bg, storage.ClaimRequest{Environment: env, Owner: "agent-1", Kind: storage.JobRun, Lease: lease, MaxConcurrent: 1})
	must(t, err)
	return j
}

func end(t *testing.T, s storage.ControlStore, j *storage.Job) {
	t.Helper()
	must(t, s.Finish(bg, j.RunID, j.Token, storage.JobResult{Status: "Passed"}))
}

func wantErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func users(t *testing.T, s storage.ControlStore) {
	name := id("Sara")
	must(t, s.CreateUser(bg, storage.User{Name: name, Role: "engineer", PasswordHash: "h1"}))
	wantErr(t, s.CreateUser(bg, storage.User{Name: name, Role: "admin", PasswordHash: "h2"}), storage.ErrExists)
	u, err := s.GetUser(bg, name)
	must(t, err)
	if u.Name != name || u.Role != "engineer" || u.PasswordHash != "h1" || u.Disabled || u.CreatedAt.IsZero() {
		t.Fatalf("%+v", u)
	}
	// Each change keeps what it does not name, or a new password would undo an
	// admin's "disabled" of a moment earlier.
	role, hash, yes := "viewer", "h3", true
	for _, c := range []storage.UserChange{{Disabled: &yes}, {PasswordHash: &hash}, {Role: &role}, {}} {
		u, err = s.UpdateUser(bg, name, c)
		must(t, err)
	}
	if u.Name != name || u.Role != "viewer" || u.PasswordHash != "h3" || !u.Disabled || u.CreatedAt.IsZero() {
		t.Fatalf("%+v", u)
	}
	all, err := s.ListUsers(bg)
	must(t, err)
	if !slices.ContainsFunc(all, func(o storage.User) bool {
		return o.Name == name && o.Role == "viewer" && o.Disabled && o.PasswordHash == "h3"
	}) {
		t.Fatalf("update not visible in %+v", all)
	}
	_, err = s.GetUser(bg, "nobody")
	wantErr(t, err, storage.ErrNotFound)
	_, err = s.UpdateUser(bg, "nobody", storage.UserChange{Role: &role})
	wantErr(t, err, storage.ErrNotFound)
}

func sessions(t *testing.T, s storage.ControlStore) {
	name := id("omar")
	u := storage.User{Name: name, Role: "viewer", PasswordHash: "h"}
	must(t, s.CreateUser(bg, u))
	a, b, short := id("a"), id("b"), id("short")
	must(t, s.CreateSession(bg, a, name, time.Hour))
	must(t, s.CreateSession(bg, b, name, time.Hour))
	must(t, s.CreateSession(bg, short, name, time.Millisecond))
	time.Sleep(20 * time.Millisecond)
	if until := sessionUntil(t, s, name); until == nil || time.Until(*until) < 50*time.Minute || time.Until(*until) > 70*time.Minute {
		t.Fatalf("the last session ends in an hour, not at %v", until)
	}
	got, err := s.SessionUser(bg, a)
	must(t, err)
	if got.Name != name || got.Role != "viewer" {
		t.Fatalf("%+v", got)
	}
	_, err = s.SessionUser(bg, short)
	wantErr(t, err, storage.ErrNotFound)
	must(t, s.DeleteSession(bg, a))
	must(t, s.DeleteSession(bg, "unknown"))
	_, err = s.SessionUser(bg, a)
	wantErr(t, err, storage.ErrNotFound)
	yes, no := true, false
	_, err = s.UpdateUser(bg, name, storage.UserChange{Disabled: &yes})
	must(t, err)
	_, err = s.SessionUser(bg, b)
	wantErr(t, err, storage.ErrNotFound) // a disabled user is out at once
	_, err = s.UpdateUser(bg, name, storage.UserChange{Disabled: &no})
	must(t, err)
	must(t, s.DeleteSessionsOf(bg, name))
	_, err = s.SessionUser(bg, b)
	wantErr(t, err, storage.ErrNotFound)
	if until := sessionUntil(t, s, name); until != nil {
		t.Fatalf("no session is left, but one until %v", until)
	}
	// The token of a pipeline is a session too, and lasts up to a year.
	year := id("year")
	must(t, s.CreateSession(bg, year, name, 366*24*time.Hour))
	_, err = s.SessionUser(bg, year)
	must(t, err)
	if until := sessionUntil(t, s, name); until == nil || time.Until(*until) < 365*24*time.Hour {
		t.Fatalf("ends at %v, not in a year", until)
	}
}

func sessionUntil(t *testing.T, s storage.ControlStore, name string) *time.Time {
	t.Helper()
	all, err := s.ListUsers(bg)
	must(t, err)
	i := slices.IndexFunc(all, func(u storage.User) bool { return u.Name == name })
	if i < 0 {
		t.Fatalf("%s is missing", name)
	}
	return all[i].SessionUntil
}

func savedExperiment(name string) storage.SavedExperiment {
	return storage.SavedExperiment{ID: id("exp"), Name: name, Team: "payments", Environment: "mesh",
		Fault: "toxiproxy.latency", Document: json.RawMessage(`{"n":"` + name + `"}`), UpdatedBy: "sara"}
}

func experimentVersions(t *testing.T, s storage.ControlStore) {
	e := savedExperiment("one")
	must(t, s.CreateExperiment(bg, e))
	wantErr(t, s.CreateExperiment(bg, e), storage.ErrExists)
	two := savedExperiment("two")
	v2, err := s.UpdateExperiment(bg, e.ID, 1, two)
	must(t, err)
	if v2.ID != e.ID || v2.Version != 2 {
		t.Fatalf("%+v", v2)
	}
	_, err = s.UpdateExperiment(bg, e.ID, 1, two)
	wantErr(t, err, storage.ErrConflict)
	_, err = s.UpdateExperiment(bg, "missing", 1, two)
	wantErr(t, err, storage.ErrNotFound)
	for v, want := range map[int]string{0: `{"n":"two"}`, 1: `{"n":"one"}`, 2: `{"n":"two"}`} {
		got, err := s.GetExperiment(bg, e.ID, v)
		must(t, err)
		if string(got.Document) != want || got.Team != "payments" || got.UpdatedBy != "sara" || got.UpdatedAt.IsZero() {
			t.Fatalf("version %d: %+v", v, got)
		}
	}
	_, err = s.GetExperiment(bg, e.ID, 3)
	wantErr(t, err, storage.ErrNotFound)
	listed := func(archived bool) bool {
		all, err := s.ListExperiments(bg, archived)
		must(t, err)
		return slices.ContainsFunc(all, func(o storage.SavedExperiment) bool { return o.ID == e.ID && o.Name == "two" && o.Archived == archived })
	}
	if !listed(false) || listed(true) {
		t.Fatal("must be listed as active only")
	}
	must(t, s.ArchiveExperiment(bg, e.ID, true))
	if listed(false) || !listed(true) {
		t.Fatal("must be listed as archived only")
	}
	_, err = s.UpdateExperiment(bg, e.ID, 2, two)
	wantErr(t, err, storage.ErrConflict)
	must(t, s.ArchiveExperiment(bg, e.ID, false))
	wantErr(t, s.ArchiveExperiment(bg, "missing", true), storage.ErrNotFound)
}

// together runs fn n times at once and returns how many returned true.
func together(n int, fn func(i int) bool) int {
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-start
			if fn(i) {
				mu.Lock()
				won++
				mu.Unlock()
			}
		})
	}
	close(start)
	wg.Wait()
	return won
}

func concurrentEdits(t *testing.T, s storage.ControlStore) {
	e := savedExperiment("one")
	must(t, s.CreateExperiment(bg, e))
	won := together(8, func(int) bool {
		_, err := s.UpdateExperiment(bg, e.ID, 1, e)
		if err != nil && !errors.Is(err, storage.ErrConflict) {
			t.Error(err)
		}
		return err == nil
	})
	if won != 1 {
		t.Fatalf("%d edits of version 1 succeeded, want 1", won)
	}
}

func queueRoundTrip(t *testing.T, s storage.ControlStore) {
	env := id("env")
	in := newJob(env)
	enqueue(t, s, in)
	got, err := s.GetJob(bg, in.RunID)
	must(t, err)
	if got.State != storage.JobPending || got.Status != storage.StatusPending || got.Name != in.Name || got.Seed != in.Seed ||
		string(got.Document) != string(in.Document) || got.ExperimentID != "e1" || got.ExperimentVersion != 3 ||
		got.RequestedBy != "sara" || got.Schedule != "Weekly" || got.BuildURL != in.BuildURL || got.TargetKey != in.TargetKey || got.CreatedAt.IsZero() || got.StartedAt != nil {
		t.Fatalf("%+v", got)
	}
	_, err = s.GetJob(bg, "missing")
	wantErr(t, err, storage.ErrNotFound)
	if k, err := s.FindJobByKey(bg, ""); k != nil || err != nil {
		t.Fatalf("an empty key matches nothing: %v %v", k, err)
	}
	j := claim(t, s, env, time.Minute)
	if j == nil || j.RunID != in.RunID || j.State != storage.JobRunning || j.Owner != "agent-1" || j.Token < 1 || j.StartedAt == nil {
		t.Fatalf("%+v", j)
	}
	rec := sampleRecord(j.RunID)
	rec.Status = "Observing"
	must(t, s.SaveRunFenced(bg, rec, j.Token))
	stored, err := s.LoadRun(bg, j.RunID)
	must(t, err)
	got, err = s.GetJob(bg, j.RunID)
	must(t, err)
	if len(stored.Items) != len(rec.Items) || got.Status != "Observing" {
		t.Fatalf("record items %d, queue status %s", len(stored.Items), got.Status)
	}
	unfinished := func() bool {
		all, err := s.ListJobs(bg, storage.JobFilter{Unfinished: true, ExperimentID: "e1"})
		must(t, err)
		return slices.ContainsFunc(all, func(o storage.Job) bool { return o.RunID == in.RunID })
	}
	if !unfinished() {
		t.Fatal("a running job is unfinished")
	}
	end(t, s, j)
	if unfinished() {
		t.Fatal("a finished job is not unfinished")
	}
}

func idempotencyKey(t *testing.T, s storage.ControlStore) {
	key := id("key")
	ids := make([]string, 8)
	won := together(8, func(i int) bool {
		j := newJob(id("env"))
		j.IdempotencyKey = key
		got, created, err := s.Enqueue(bg, j)
		if err != nil {
			t.Error(err)
		}
		ids[i] = got.RunID
		return created
	})
	slices.Sort(ids)
	if won != 1 || len(slices.Compact(ids)) != 1 {
		t.Fatalf("%d jobs created for one key", won)
	}
	found, err := s.FindJobByKey(bg, key)
	must(t, err)
	if found == nil || found.RunID != ids[0] {
		t.Fatalf("%+v", found)
	}
	_, err = s.RequestAbort(bg, found.RunID, "test", "")
	must(t, err)
}

func concurrentClaims(t *testing.T, s storage.ControlStore) {
	env := id("env")
	in := enqueue(t, s, newJob(env))
	var mu sync.Mutex
	var winner *storage.Job
	won := together(20, func(int) bool {
		j, err := s.Claim(bg, storage.ClaimRequest{Environment: env, Owner: id("agent"), Kind: storage.JobRun, Lease: time.Minute, MaxConcurrent: 20})
		if err != nil {
			t.Error(err)
		}
		if j != nil {
			mu.Lock()
			winner = j
			mu.Unlock()
		}
		return j != nil
	})
	if won != 1 {
		t.Fatalf("%d agents claimed one run", won)
	}
	stored, err := s.GetJob(bg, in.RunID)
	must(t, err)
	if stored.Owner != winner.Owner || stored.Token != winner.Token {
		t.Fatalf("stored %+v, winner %+v", stored, winner)
	}
	end(t, s, winner)
}

func concurrencyLimit(t *testing.T, s storage.ControlStore) {
	env := id("env")
	for range 6 {
		enqueue(t, s, newJob(env))
	}
	req := storage.ClaimRequest{Environment: env, Owner: "a", Kind: storage.JobRun, Lease: time.Minute, MaxConcurrent: 2}
	var mu sync.Mutex
	var got []*storage.Job
	take := func(int) bool {
		j, err := s.Claim(bg, req)
		if err != nil {
			t.Error(err)
		}
		if j == nil {
			return false
		}
		mu.Lock()
		got = append(got, j)
		mu.Unlock()
		return true
	}
	if n := together(10, take); n != 2 {
		t.Fatalf("%d runs at once, limit is 2", n)
	}
	for len(got) > 0 { // each finished run lets exactly one more in
		j := got[0]
		got = got[1:]
		end(t, s, j)
		together(3, take)
		if len(got) > 2 {
			t.Fatalf("%d runs at once, limit is 2", len(got))
		}
	}
	left, err := s.Claim(bg, req)
	must(t, err)
	if left != nil {
		t.Fatal("every run should have been claimed")
	}
}

func claimOrder(t *testing.T, s storage.ControlStore) {
	env := id("env")
	dry := newJob(env)
	dry.Kind = storage.JobDryRun
	enqueue(t, s, dry)
	first := enqueue(t, s, newJob(env))
	second := enqueue(t, s, newJob(env))
	if j := claim(t, s, id("other"), time.Minute); j != nil {
		t.Fatalf("claimed a run of another environment: %+v", j)
	}
	a := claim(t, s, env, time.Minute)
	if a == nil || a.RunID != first.RunID {
		t.Fatalf("claimed %+v, want the oldest run %s", a, first.RunID)
	}
	d, err := s.Claim(bg, storage.ClaimRequest{Environment: env, Owner: "a", Kind: storage.JobDryRun, Lease: time.Minute})
	must(t, err)
	if d == nil || d.RunID != dry.RunID {
		t.Fatal("a dry run does not wait for a running experiment")
	}
	end(t, s, d)
	end(t, s, a)
	b := claim(t, s, env, time.Minute)
	if b == nil || b.RunID != second.RunID {
		t.Fatalf("claimed %+v", b)
	}
	end(t, s, b)
}

func staleToken(t *testing.T, s storage.ControlStore) {
	env := id("env")
	enqueue(t, s, newJob(env))
	old := claim(t, s, env, time.Millisecond)
	must(t, s.SaveRunFenced(bg, sampleRecord(old.RunID), old.Token))
	time.Sleep(20 * time.Millisecond)
	_, err := s.Reap(bg, time.Hour, time.Hour)
	must(t, err)

	refused := func(when string) {
		t.Helper()
		rec := sampleRecord(old.RunID)
		rec.Reason = "written by the old agent"
		_, renew := s.Renew(bg, old.RunID, old.Token, time.Minute)
		for what, err := range map[string]error{
			"save": s.SaveRunFenced(bg, rec, old.Token), "renew": renew,
			"events": s.AppendEvents(bg, old.RunID, old.Token, []storage.StoredEvent{{Seq: 99, Data: json.RawMessage(`{}`)}}),
			"finish": s.Finish(bg, old.RunID, old.Token, storage.JobResult{Status: "Passed", Report: []byte(`{}`)}),
		} {
			if !errors.Is(err, storage.ErrStaleLease) {
				t.Fatalf("%s: %s with an old token = %v, want ErrStaleLease", when, what, err)
			}
		}
		stored, err := s.LoadRun(bg, old.RunID)
		must(t, err)
		ev, err := s.Events(bg, old.RunID, 0, 100)
		must(t, err)
		_, rep := s.LoadReport(bg, old.RunID)
		if stored.Reason == rec.Reason || len(ev) != 0 || !errors.Is(rep, storage.ErrNotFound) {
			t.Fatalf("%s: a refused write still changed something", when)
		}
	}
	refused("before another agent took over")
	next := claim(t, s, env, time.Minute)
	if next == nil || next.Token <= old.Token || next.State != storage.JobRecovering {
		t.Fatalf("%+v", next)
	}
	refused("after another agent took over")
	end(t, s, next)
	must(t, s.Finish(bg, next.RunID, next.Token, storage.JobResult{Status: "Passed"}))
	wantErr(t, s.Finish(bg, old.RunID, old.Token, storage.JobResult{Status: "Failed", ExitCode: 1}), storage.ErrStaleLease)
}

func expiredLease(t *testing.T, s storage.ControlStore) {
	env := id("env")
	enqueue(t, s, newJob(env))
	j := claim(t, s, env, time.Minute)
	reaped, err := s.Reap(bg, time.Hour, time.Hour)
	must(t, err)
	if len(reaped) != 0 {
		t.Fatalf("a valid lease was reaped: %+v", reaped)
	}
	_, err = s.Renew(bg, j.RunID, j.Token, time.Millisecond)
	must(t, err)
	time.Sleep(20 * time.Millisecond)
	// Late, but nobody took over yet: the owner may carry on.
	_, err = s.Renew(bg, j.RunID, j.Token, time.Millisecond)
	must(t, err)
	time.Sleep(20 * time.Millisecond)
	reaped, err = s.Reap(bg, time.Hour, time.Hour)
	must(t, err)
	if len(reaped) != 1 || reaped[0].RunID != j.RunID || reaped[0].State != storage.JobRecoveryPending {
		t.Fatalf("%+v", reaped)
	}
	end(t, s, claim(t, s, env, time.Minute))
}

func recoveryFirst(t *testing.T, s storage.ControlStore) {
	env := id("env")
	lost := enqueue(t, s, newJob(env))
	claim(t, s, env, time.Millisecond)
	waiting := enqueue(t, s, newJob(env))
	time.Sleep(20 * time.Millisecond)
	_, err := s.Reap(bg, time.Hour, time.Hour)
	must(t, err)
	r := claim(t, s, env, time.Minute)
	if r == nil || r.RunID != lost.RunID || r.State != storage.JobRecovering {
		t.Fatalf("%+v", r)
	}
	if j := claim(t, s, env, time.Minute); j != nil {
		t.Fatal("a new run must wait until the recovery is done")
	}
	end(t, s, r)
	n := claim(t, s, env, time.Minute)
	if n == nil || n.RunID != waiting.RunID {
		t.Fatalf("%+v", n)
	}
	end(t, s, n)
}

func expiredDryRun(t *testing.T, s storage.ControlStore) {
	j := newJob(id("env"))
	j.Kind = storage.JobDryRun
	enqueue(t, s, j)
	_, err := s.Claim(bg, storage.ClaimRequest{Environment: j.Environment, Owner: "a", Kind: storage.JobDryRun, Lease: time.Millisecond})
	must(t, err)
	time.Sleep(20 * time.Millisecond)
	_, err = s.Reap(bg, time.Hour, time.Hour)
	must(t, err)
	got, err := s.GetJob(bg, j.RunID)
	must(t, err)
	if got.State != storage.JobDone || got.ExitCode != storage.ExitError || got.Reason != storage.ReasonAgentLost {
		t.Fatalf("a dry run has nothing to recover: %+v", got)
	}
}

func waitedTooLong(t *testing.T, s storage.ControlStore) {
	j := enqueue(t, s, newJob(id("env")))
	key := id("lock")
	_, _, err := s.TryLock(bg, key, j.RunID, time.Hour)
	must(t, err)
	time.Sleep(20 * time.Millisecond)
	reaped, err := s.Reap(bg, 10*time.Millisecond, time.Hour)
	must(t, err)
	if len(reaped) != 1 || reaped[0].Status != storage.StatusCancelled || reaped[0].Reason != storage.ReasonWaitedTooLong ||
		reaped[0].ExitCode != storage.ExitCancelled || reaped[0].FinishedAt == nil {
		t.Fatalf("%+v", reaped)
	}
	isFree(t, s, key, true)
}

func isFree(t *testing.T, s storage.ControlStore, key string, want bool) {
	t.Helper()
	probe := id("probe")
	_, ok, err := s.TryLock(bg, key, probe, time.Hour)
	must(t, err)
	must(t, s.ReleaseLock(bg, key, probe))
	if ok != want {
		t.Fatalf("lock free = %v, want %v", ok, want)
	}
}

func finish(t *testing.T, s storage.ControlStore) {
	env, key := id("env"), id("lock")
	enqueue(t, s, newJob(env))
	j := claim(t, s, env, time.Minute)
	_, _, err := s.TryLock(bg, key, j.RunID, time.Hour)
	must(t, err)
	r := storage.JobResult{Status: "Failed", Reason: "errors too high", ExitCode: 1, Report: []byte(`{"a":1}`)}
	must(t, s.Finish(bg, j.RunID, j.Token, r))
	must(t, s.Finish(bg, j.RunID, j.Token, r)) // the answer to the first call got lost
	got, err := s.GetJob(bg, j.RunID)
	must(t, err)
	rep, err := s.LoadReport(bg, j.RunID)
	must(t, err)
	if got.State != storage.JobDone || got.Status != "Failed" || got.Reason != r.Reason || got.ExitCode != 1 || got.FinishedAt == nil || string(rep) != `{"a":1}` {
		t.Fatalf("%+v %s", got, rep)
	}
	isFree(t, s, key, true)
	_, err = s.RequestRecovery(bg, j.RunID)
	wantErr(t, err, storage.ErrConflict) // nothing to recover
}

func manualKeepsLock(t *testing.T, s storage.ControlStore) {
	env, key := id("env"), id("lock")
	enqueue(t, s, newJob(env))
	j := claim(t, s, env, time.Minute)
	_, _, err := s.TryLock(bg, key, j.RunID, time.Hour)
	must(t, err)
	must(t, s.Finish(bg, j.RunID, j.Token, storage.JobResult{Status: "NeedsManualIntervention", ExitCode: 4, Report: []byte(`{"first":true}`)}))
	isFree(t, s, key, false)
	attention := func() bool {
		all, err := s.ListJobs(bg, storage.JobFilter{NeedsAttention: true})
		must(t, err)
		return slices.ContainsFunc(all, func(o storage.Job) bool { return o.RunID == j.RunID })
	}
	if !attention() {
		t.Fatal("must be listed as needing attention")
	}
	q, err := s.RequestRecovery(bg, j.RunID)
	must(t, err)
	if q.State != storage.JobRecoveryPending || q.FinishedAt != nil {
		t.Fatalf("%+v", q)
	}
	_, err = s.RequestRecovery(bg, j.RunID)
	wantErr(t, err, storage.ErrConflict) // already queued
	r := claim(t, s, env, time.Minute)
	must(t, s.Finish(bg, r.RunID, r.Token, storage.JobResult{Status: "Inconclusive", ExitCode: 2}))
	isFree(t, s, key, true)
	rep, err := s.LoadReport(bg, j.RunID)
	must(t, err)
	if attention() || string(rep) != `{"first":true}` {
		t.Fatalf("still listed, or the original report was lost: %s", rep)
	}
}

func abort(t *testing.T, s storage.ControlStore) {
	env, key := id("env"), id("lock")
	p := enqueue(t, s, newJob(env))
	_, _, err := s.TryLock(bg, key, p.RunID, time.Hour)
	must(t, err)
	got, err := s.RequestAbort(bg, p.RunID, "sara", "wrong target")
	must(t, err)
	if got.State != storage.JobDone || got.Status != storage.StatusCancelled || got.Reason != "aborted by sara: wrong target" || got.ExitCode != 2 {
		t.Fatalf("%+v", got)
	}
	isFree(t, s, key, true)

	enqueue(t, s, newJob(env))
	j := claim(t, s, env, time.Minute)
	_, err = s.RequestAbort(bg, j.RunID, "sara", "")
	must(t, err)
	_, err = s.RequestAbort(bg, j.RunID, "omar", "later")
	must(t, err)
	seen, err := s.Renew(bg, j.RunID, j.Token, time.Minute)
	must(t, err)
	if seen.State != storage.JobRunning || !seen.AbortRequested || seen.AbortReason != "aborted by sara" {
		t.Fatalf("the owner must see the first abort request: %+v", seen)
	}
	end(t, s, j)
	done, err := s.RequestAbort(bg, j.RunID, "sara", "too late")
	must(t, err)
	if done.Status != "Passed" {
		t.Fatalf("a finished run must not change: %+v", done)
	}
	_, err = s.RequestAbort(bg, "missing", "sara", "")
	wantErr(t, err, storage.ErrNotFound)
}

func events(t *testing.T, s storage.ControlStore) {
	env := id("env")
	enqueue(t, s, newJob(env))
	j := claim(t, s, env, time.Minute)
	ev := func(n int64) storage.StoredEvent {
		return storage.StoredEvent{Seq: n, Data: json.RawMessage(`{"n":1}`)}
	}
	must(t, s.AppendEvents(bg, j.RunID, j.Token, []storage.StoredEvent{ev(1), ev(2)}))
	must(t, s.AppendEvents(bg, j.RunID, j.Token, []storage.StoredEvent{ev(2), ev(3)})) // a retry overlaps
	must(t, s.AppendEvents(bg, j.RunID, j.Token, nil))
	for _, tc := range []struct {
		after int64
		limit int
		want  []int64
	}{{0, 10, []int64{1, 2, 3}}, {1, 10, []int64{2, 3}}, {0, 2, []int64{1, 2}}, {3, 10, nil}} {
		got, err := s.Events(bg, j.RunID, tc.after, tc.limit)
		must(t, err)
		var seqs []int64
		for _, e := range got {
			seqs = append(seqs, e.Seq)
			if string(e.Data) != `{"n":1}` {
				t.Fatalf("data %s", e.Data)
			}
		}
		if !slices.Equal(seqs, tc.want) {
			t.Fatalf("after %d limit %d: %v, want %v", tc.after, tc.limit, seqs, tc.want)
		}
	}
	end(t, s, j)
}

func killSwitch(t *testing.T, s storage.ControlStore) {
	env, key := id("env"), id("lock")
	enqueue(t, s, newJob(env))
	running := claim(t, s, env, time.Minute)
	waiting := enqueue(t, s, newJob(env))
	_, _, err := s.TryLock(bg, key, waiting.RunID, time.Hour)
	must(t, err)

	k, err := s.ActivateKillSwitch(bg, "sara", "site down")
	must(t, err)
	if !k.On || k.By != "sara" || k.Reason != "site down" || k.At == nil {
		t.Fatalf("%+v", k)
	}
	again, err := s.ActivateKillSwitch(bg, "omar", "me too")
	must(t, err)
	if again.By != "sara" {
		t.Fatalf("the second press must not replace the first: %+v", again)
	}
	w, err := s.GetJob(bg, waiting.RunID)
	must(t, err)
	if w.State != storage.JobDone || w.Status != storage.StatusCancelled || w.Reason != "kill switch pressed by sara: site down" {
		t.Fatalf("%+v", w)
	}
	isFree(t, s, key, true)
	r, err := s.Renew(bg, running.RunID, running.Token, time.Minute)
	must(t, err)
	if !r.AbortRequested || r.AbortReason != "kill switch pressed by sara: site down" {
		t.Fatalf("%+v", r)
	}
	_, _, err = s.Enqueue(bg, newJob(env))
	wantErr(t, err, storage.ErrKillSwitch)
	wantErr(t, s.ResetKillSwitch(bg), storage.ErrConflict)
	end(t, s, running)
	must(t, s.ResetKillSwitch(bg))
	k, err = s.KillSwitch(bg)
	must(t, err)
	if k.On || k.By != "" {
		t.Fatalf("%+v", k)
	}
	j := enqueue(t, s, newJob(env))
	_, err = s.RequestAbort(bg, j.RunID, "test", "")
	must(t, err)
}

// Whatever the timing, no run may stay queued once the switch is on.
func killSwitchRace(t *testing.T, s storage.ControlStore) {
	env := id("env")
	together(9, func(i int) bool {
		if i == 0 {
			_, err := s.ActivateKillSwitch(bg, "sara", "race")
			if err != nil {
				t.Error(err)
			}
			return true
		}
		_, _, err := s.Enqueue(bg, newJob(env))
		if err != nil && !errors.Is(err, storage.ErrKillSwitch) {
			t.Error(err)
		}
		return true
	})
	if j := claim(t, s, env, time.Minute); j != nil {
		t.Fatalf("run %s slipped past the kill switch", j.RunID)
	}
	must(t, s.ResetKillSwitch(bg))
}

func trafficLimits(t *testing.T, s storage.ControlStore) {
	env, other := id("env"), id("env")
	get := func(name string) *storage.TrafficLimit {
		all, err := s.TrafficLimits(bg)
		must(t, err)
		for _, l := range all {
			if l.Environment == name {
				return &l
			}
		}
		return nil
	}
	if get(env) != nil {
		t.Fatal("no limit was set yet")
	}
	l, err := s.SetTrafficLimit(bg, 0, storage.TrafficLimit{Environment: env, Limit: 300, Previous: 125, UpdatedBy: "anna"})
	must(t, err)
	if l.Version != 1 || l.Limit != 300 || l.UpdatedAt.IsZero() {
		t.Fatalf("%+v", l)
	}
	l, err = s.SetTrafficLimit(bg, 1, storage.TrafficLimit{Environment: env, Limit: 0, Previous: 300, UpdatedBy: "sara"})
	must(t, err)
	if got := get(env); got == nil || got.Version != 2 || got.Limit != 0 || got.Previous != 300 || got.UpdatedBy != "sara" || !sameTime(got.UpdatedAt, l.UpdatedAt) {
		t.Fatalf("%+v", got)
	}
	for _, from := range []int{0, 1, 3} {
		_, err = s.SetTrafficLimit(bg, from, storage.TrafficLimit{Environment: env, Limit: 9, UpdatedBy: "omar"})
		wantErr(t, err, storage.ErrConflict)
	}
	if got := get(env); got.Limit != 0 || get(other) != nil {
		t.Fatalf("a refused change must change nothing: %+v", got)
	}
}

func safetyRules(t *testing.T, s storage.ControlStore) {
	env, other := id("env"), id("env")
	get := func(name string) *storage.EnvironmentRules {
		all, err := s.Rules(bg)
		must(t, err)
		for _, r := range all {
			if r.Environment == name {
				return &r
			}
		}
		return nil
	}
	if get(env) != nil {
		t.Fatal("no rules were set yet")
	}
	first := json.RawMessage(`{"maxTargets":1,"windows":{"timezone":"Africa/Cairo","open":[]}}`)
	r, err := s.SetRules(bg, 0, storage.EnvironmentRules{Environment: env, Rules: first, UpdatedBy: "anna"})
	must(t, err)
	if r.Version != 1 || string(r.Rules) != string(first) || r.UpdatedAt.IsZero() {
		t.Fatalf("%+v", r)
	}
	r, err = s.SetRules(bg, 1, storage.EnvironmentRules{Environment: env, Rules: json.RawMessage(`{}`), UpdatedBy: "omar"})
	must(t, err)
	if got := get(env); got == nil || got.Version != 2 || string(got.Rules) != `{}` || got.UpdatedBy != "omar" || !sameTime(got.UpdatedAt, r.UpdatedAt) {
		t.Fatalf("%+v", got)
	}
	for _, from := range []int{0, 1, 3} {
		_, err = s.SetRules(bg, from, storage.EnvironmentRules{Environment: env, Rules: first, UpdatedBy: "sara"})
		wantErr(t, err, storage.ErrConflict)
	}
	if got := get(env); got.UpdatedBy != "omar" || get(other) != nil {
		t.Fatalf("a refused change must change nothing: %+v", got)
	}
}

func notices(t *testing.T, s storage.ControlStore) {
	claim := func(key string, lease time.Duration, want bool) {
		t.Helper()
		won, err := s.ClaimNotice(bg, key, lease)
		must(t, err)
		if won != want {
			t.Fatalf("claim %s = %v, want %v", key, won, want)
		}
	}
	a, b := id("run:a"), id("run:b")
	claim(a, time.Minute, true)
	claim(a, time.Minute, false) // someone is sending it
	claim(b, time.Millisecond, true)
	time.Sleep(20 * time.Millisecond)
	claim(b, time.Minute, true) // the first sender failed
	must(t, s.NoticeSent(bg, b))
	must(t, s.NoticeSent(bg, id("unknown")))

	c := id("run:c")
	claim(c, time.Millisecond, true)
	must(t, s.NoticeSent(bg, c))
	time.Sleep(20 * time.Millisecond)
	claim(c, time.Minute, false) // sent stays sent, also after the lease

	for _, lease := range []time.Duration{time.Millisecond, time.Minute} { // a new key, then an expired one
		if won := together(8, func(int) bool {
			ok, err := s.ClaimNotice(bg, a+"x", lease)
			if err != nil {
				t.Error(err)
			}
			return ok
		}); lease == time.Minute && won != 1 || won < 1 {
			t.Fatalf("%d senders got the same message", won)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func pruneJobs(t *testing.T, s storage.ControlStore) {
	env := id("prune")
	// job runs one until it ends with this exit code.
	job := func(kind storage.JobKind, exit int) string {
		j := newJob(env)
		j.Kind, j.TargetKey = kind, id("target")
		enqueue(t, s, j)
		c, err := s.Claim(bg, storage.ClaimRequest{Environment: env, Owner: "agent-1", Kind: kind, Lease: time.Minute, MaxConcurrent: 9})
		must(t, err)
		must(t, s.AppendEvents(bg, c.RunID, c.Token, []storage.StoredEvent{{Seq: 1, Data: json.RawMessage(`{}`)}}))
		if exit >= 0 {
			must(t, s.Finish(bg, c.RunID, c.Token, storage.JobResult{Status: "Ended", ExitCode: exit, Report: []byte(`{}`)}))
		}
		return c.RunID
	}
	passed, dry, manual, running := job(storage.JobRun, 0), job(storage.JobDryRun, 0), job(storage.JobRun, 4), job(storage.JobRun, -1)
	// Its record says that the fault is gone, but the job goes on.
	r := sampleRecord(running)
	r.Final, r.Items = true, nil
	must(t, s.SaveRun(bg, r))
	waiting := enqueue(t, s, func() storage.Job { j := newJob(env); j.TargetKey = id("target"); return j }()).RunID
	cancelled := enqueue(t, s, func() storage.Job { j := newJob(env); j.TargetKey = id("target"); return j }()).RunID
	_, err := s.RequestAbort(bg, cancelled, "sara", "")
	must(t, err)

	now, err := s.Now(bg)
	must(t, err)
	_, err = s.Prune(bg, now.Add(time.Hour), false)
	must(t, err)
	for runID, stays := range map[string]bool{passed: false, dry: false, cancelled: false, manual: true, running: true, waiting: true} {
		_, err := s.GetJob(bg, runID)
		if stays != (err == nil) || err != nil && !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("%s: %v, want it to stay: %v", runID, err, stays)
		}
		ev, err := s.Events(bg, runID, 0, 10)
		must(t, err)
		if want := stays && runID != waiting; want != (len(ev) == 1) {
			t.Errorf("%s: %d events", runID, len(ev))
		}
	}
}

func auditSearch(t *testing.T, s storage.ControlStore) {
	run, user := id("run"), id("Sara")
	for _, a := range []storage.AuditEntry{
		{User: user, Action: "run.start", Object: run, Detail: "Slow payments"},
		{User: user, Action: "run.abort", Object: run, Detail: "50% is too much"},
		{User: id("omar"), Action: "run.start", Object: run + "-2"},
	} {
		must(t, s.Audit(bg, a))
	}
	list := func(f storage.AuditFilter) (out []storage.AuditEntry) {
		out, err := s.ListAudit(bg, f)
		must(t, err)
		return out
	}
	all := list(storage.AuditFilter{About: run})
	if len(all) != 3 || !(all[0].Seq > all[1].Seq && all[1].Seq > all[2].Seq) {
		t.Fatalf("newest first: %+v", all)
	}
	day := storage.Period{From: all[0].At.Add(-time.Hour), To: all[0].At.Add(time.Hour)}
	for name, c := range map[string]struct {
		f    storage.AuditFilter
		want int
	}{
		"who, in small letters":  {storage.AuditFilter{User: strings.ToLower(user)}, 2},
		"what":                   {storage.AuditFilter{About: run, Action: "run.start"}, 2},
		"a word of the detail":   {storage.AuditFilter{User: user, About: "slow PAY"}, 1},
		"% is a character":       {storage.AuditFilter{User: user, About: "50% is"}, 1},
		"_ is a character":       {storage.AuditFilter{User: user, About: "50_ is"}, 0},
		"older than the newest":  {storage.AuditFilter{About: run, Before: all[0].Seq}, 2},
		"at most one":            {storage.AuditFilter{About: run, Limit: 1}, 1},
		"in this period":         {storage.AuditFilter{About: run, Period: day}, 3},
		"after it":               {storage.AuditFilter{About: run, Period: storage.Period{From: day.To}}, 0},
		"before it":              {storage.AuditFilter{About: run, Period: storage.Period{To: day.From}}, 0},
		"To itself is not in it": {storage.AuditFilter{About: run, Period: storage.Period{To: all[2].At}}, 0},
	} {
		if got := list(c.f); len(got) != c.want {
			t.Errorf("%s: %d entries, want %d: %+v", name, len(got), c.want, got)
		}
	}
}

func oldRuns(t *testing.T, s storage.ControlStore) {
	env, other := id("env"), id("env")
	add := func(env, name, by string) storage.Job {
		j := newJob(env)
		j.Name, j.RequestedBy = name, by
		out, _, err := s.Enqueue(bg, j)
		must(t, err)
		return out
	}
	a := add(env, "Slow payments", "sara")
	b := add(env, "Kill a pod", "omar")
	c := add(other, "Slow orders", "sara")
	_, err := s.RequestAbort(bg, a.RunID, "sara", "")
	must(t, err)
	find := func(f storage.JobFilter) (ids []string) {
		js, err := s.ListJobs(bg, f)
		must(t, err)
		for _, j := range js {
			if j.Environment == env || j.Environment == other { // other tests share the store
				ids = append(ids, j.RunID)
			}
		}
		return ids
	}
	for name, x := range map[string]struct {
		f    storage.JobFilter
		want []string
	}{
		"environment":           {storage.JobFilter{Environment: env}, []string{b.RunID, a.RunID}},
		"finished":              {storage.JobFilter{Environment: env, Finished: true}, []string{a.RunID}},
		"result":                {storage.JobFilter{Environment: env, Status: storage.StatusCancelled}, []string{a.RunID}},
		"a part of the name":    {storage.JobFilter{Name: "SLOW ", Limit: 1000}, []string{c.RunID, a.RunID}},
		"who":                   {storage.JobFilter{Environment: env, RequestedBy: "Omar"}, []string{b.RunID}},
		"requested before":      {storage.JobFilter{Environment: env, Before: b.RunID}, []string{a.RunID}},
		"before an unknown run": {storage.JobFilter{Environment: env, Before: "nope"}, nil},
		"in this period":        {storage.JobFilter{Environment: env, Period: storage.Period{From: a.CreatedAt.Add(-time.Minute), To: b.CreatedAt.Add(time.Minute)}}, []string{b.RunID, a.RunID}},
		"after it":              {storage.JobFilter{Environment: env, Period: storage.Period{From: b.CreatedAt.Add(time.Minute)}}, nil},
		"before it":             {storage.JobFilter{Environment: env, Period: storage.Period{To: a.CreatedAt}}, nil},
	} {
		if got := find(x.f); !slices.Equal(got, x.want) {
			t.Errorf("%s: %v, want %v", name, got, x.want)
		}
	}
}

func jobsSince(t *testing.T, s storage.ControlStore) {
	exp := id("exp")
	list := func(since time.Time) (ids []string) {
		js, err := s.ListJobs(bg, storage.JobFilter{ExperimentID: exp, Since: since})
		must(t, err)
		for _, j := range js {
			ids = append(ids, j.RunID)
		}
		return ids
	}
	old := newJob(id("env"))
	old.ExperimentID = exp
	_, _, err := s.Enqueue(bg, old)
	must(t, err)
	time.Sleep(20 * time.Millisecond)
	now, err := s.Now(bg)
	must(t, err)
	if got := list(now); len(got) != 0 {
		t.Fatalf("created earlier and not finished: %v", got)
	}
	_, err = s.RequestAbort(bg, old.RunID, "sara", "")
	must(t, err)
	if got := list(now); len(got) != 1 { // finished since then
		t.Fatal(got)
	}
	if later, all := list(now.Add(time.Hour)), list(time.Time{}); len(later) != 0 || len(all) != 1 {
		t.Fatal(later, all)
	}
}

func concurrentLimits(t *testing.T, s storage.ControlStore) {
	env := id("env")
	for from := range 2 { // the first row, then an existing one
		if won := together(8, func(i int) bool {
			_, err := s.SetTrafficLimit(bg, from, storage.TrafficLimit{Environment: env, Limit: i, UpdatedBy: "anna"})
			if err != nil && !errors.Is(err, storage.ErrConflict) {
				t.Error(err)
			}
			return err == nil
		}); won != 1 {
			t.Fatalf("%d changes of version %d won, want 1", won, from)
		}
	}
}

func concurrentRules(t *testing.T, s storage.ControlStore) {
	env := id("env")
	for from := range 2 { // the first row, then an existing one
		if won := together(8, func(int) bool {
			_, err := s.SetRules(bg, from, storage.EnvironmentRules{Environment: env, Rules: json.RawMessage(`{}`), UpdatedBy: "anna"})
			if err != nil && !errors.Is(err, storage.ErrConflict) {
				t.Error(err)
			}
			return err == nil
		}); won != 1 {
			t.Fatalf("%d changes of version %d won, want 1", won, from)
		}
	}
}

func agentsAndAudit(t *testing.T, s storage.ControlStore) {
	name := id("agent")
	must(t, s.SaveAgent(bg, storage.Agent{Name: name, Environment: "mesh", Version: "1"}))
	must(t, s.SaveAgent(bg, storage.Agent{Name: name, Environment: "mesh", Version: "2"}))
	all, err := s.ListAgents(bg)
	must(t, err)
	n := 0
	for _, a := range all {
		if a.Name == name && a.Version == "2" && !a.LastSeen.IsZero() {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%+v", all)
	}
	must(t, s.Audit(bg, storage.AuditEntry{User: "sara", Action: "run.start", Object: "r1"}))
	must(t, s.Audit(bg, storage.AuditEntry{User: "sara", Action: "run.abort", Object: "r1", Detail: "why"}))
	log, err := s.ListAudit(bg, storage.AuditFilter{Limit: 2})
	must(t, err)
	if len(log) != 2 || log[0].Action != "run.abort" || log[0].Detail != "why" || log[1].Action != "run.start" || log[0].At.IsZero() {
		t.Fatalf("%+v", log)
	}
}

func schedules(t *testing.T, s storage.ControlStore) {
	next := time.Date(2030, 3, 4, 9, 30, 15, 0, time.UTC)
	sc := storage.Schedule{ID: id("s"), Name: "Weekly checkout", Plan: json.RawMessage(`{"days":["mon"]}`), SavedBy: "emil", NextAt: &next}
	_, err := s.GetSchedule(bg, sc.ID)
	wantErr(t, err, storage.ErrNotFound)
	_, err = s.UpdateSchedule(bg, 1, sc)
	wantErr(t, err, storage.ErrNotFound)
	wantErr(t, s.DeleteSchedule(bg, sc.ID), storage.ErrNotFound)

	got, err := s.CreateSchedule(bg, sc)
	must(t, err)
	if got.Version != 1 || got.Name != sc.Name || string(got.Plan) != string(sc.Plan) || got.SavedBy != "emil" || got.SavedAt.IsZero() ||
		got.NextAt == nil || !got.NextAt.Equal(next) || got.Last != nil {
		t.Fatalf("%+v", got)
	}
	_, err = s.CreateSchedule(bg, sc)
	wantErr(t, err, storage.ErrExists)

	sc.Name, sc.SavedBy, sc.NextAt = "Weekly orders", "sara", nil
	got, err = s.UpdateSchedule(bg, 1, sc)
	must(t, err)
	if got.Version != 2 || got.Name != "Weekly orders" || got.SavedBy != "sara" || got.NextAt != nil {
		t.Fatalf("%+v", got)
	}
	_, err = s.UpdateSchedule(bg, 1, sc)
	wantErr(t, err, storage.ErrConflict)

	all, err := s.ListSchedules(bg)
	must(t, err)
	if i := slices.IndexFunc(all, func(x storage.Schedule) bool { return x.ID == sc.ID }); i < 0 || all[i].Version != 2 {
		t.Fatalf("%+v", all)
	}
	must(t, s.DeleteSchedule(bg, sc.ID))
	_, err = s.GetSchedule(bg, sc.ID)
	wantErr(t, err, storage.ErrNotFound)
}

func claimSchedule(t *testing.T, s storage.ControlStore) {
	now, err := s.Now(bg)
	must(t, err)
	due, later := now.Add(-time.Minute).Truncate(time.Second), now.Add(time.Hour).Truncate(time.Second)
	claim := func(id string, at time.Time, lease time.Duration) bool {
		t.Helper()
		won, err := s.ClaimSchedule(bg, id, at, lease)
		must(t, err)
		return won
	}
	sc, err := s.CreateSchedule(bg, storage.Schedule{ID: id("s"), Name: "n", Plan: json.RawMessage(`{}`), SavedBy: "emil", NextAt: &due})
	must(t, err)
	if claim(sc.ID, due.Add(time.Second), time.Minute) || claim("s-nobody", due, time.Minute) {
		t.Fatal("claimed for a time that is not its own")
	}
	if won := together(8, func(int) bool { return claim(sc.ID, due, time.Second) }); won != 1 {
		t.Fatalf("%d servers start the same run, want 1", won)
	}
	time.Sleep(1100 * time.Millisecond) // that server died
	if !claim(sc.ID, due, time.Minute) {
		t.Fatal("after the lease another server must be able to try")
	}
	must(t, s.ScheduleDone(bg, sc.ID, due, storage.ScheduleOutcome{Run: "r1", Next: &later}))
	must(t, s.ScheduleDone(bg, sc.ID, due, storage.ScheduleOutcome{Note: "too late"})) // the dead one comes back
	got, err := s.GetSchedule(bg, sc.ID)
	must(t, err)
	if got.NextAt == nil || !got.NextAt.Equal(later) || got.Last == nil || !got.Last.Due.Equal(due) || got.Last.Run != "r1" || got.Last.Note != "" || got.Version != 1 {
		t.Fatalf("%+v %+v", got, got.Last)
	}
	if claim(sc.ID, due, time.Minute) || claim(sc.ID, later, time.Minute) {
		t.Fatal("claimed again, or before its time")
	}

	// Saving frees a claim and keeps what happened last time.
	got.NextAt = &due
	got, err = s.UpdateSchedule(bg, 1, got)
	must(t, err)
	if got.Last == nil || got.Last.Run != "r1" || !claim(sc.ID, due, time.Minute) {
		t.Fatalf("%+v", got)
	}
	must(t, s.ScheduleDone(bg, sc.ID, due, storage.ScheduleOutcome{Note: "busy"}))
	if got, err = s.GetSchedule(bg, sc.ID); err != nil || got.NextAt != nil || got.Last.Run != "" || got.Last.Note != "busy" {
		t.Fatalf("%+v %v", got, err)
	}
}

func teams(t *testing.T, s storage.ControlStore) {
	a, b, env, who := id("team-a"), id("Team-b"), id("env"), id("user")
	must(t, s.CreateTeam(bg, a))
	must(t, s.CreateTeam(bg, b))
	wantErr(t, s.CreateTeam(bg, a), storage.ErrExists)
	all, err := s.ListTeams(bg)
	must(t, err)
	if i, j := slices.Index(all, a), slices.Index(all, b); i < 0 || j < 0 {
		t.Fatal(all)
	}

	must(t, s.CreateUser(bg, storage.User{Name: who, Role: "viewer", PasswordHash: "h"}))
	set := func(team string) (storage.User, error) { return s.UpdateUser(bg, who, storage.UserChange{Team: &team}) }
	if _, err := set("no-such-team"); err != nil {
		wantErr(t, err, storage.ErrNotFound)
	} else {
		t.Fatal("a team that doesn't exist was accepted")
	}
	u, err := set(b)
	must(t, err)
	role := "engineer"
	if u, err = s.UpdateUser(bg, who, storage.UserChange{Role: &role}); err != nil || u.Team != b || u.Role != role {
		t.Fatalf("a new role must keep the team: %+v %v", u, err)
	}
	wantErr(t, s.DeleteTeam(bg, b), storage.ErrConflict) // it has a member
	if u, err = set(""); err != nil || u.Team != "" {
		t.Fatalf("%+v %v", u, err)
	}
	must(t, s.DeleteTeam(bg, b))
	wantErr(t, s.DeleteTeam(bg, b), storage.ErrNotFound)

	o := storage.Owner{Environment: env, Service: "payments", Team: a}
	wantErr(t, s.SetOwner(bg, "", storage.Owner{Environment: env, Service: "payments", Team: b}), storage.ErrNotFound)
	must(t, s.SetOwner(bg, "", o))
	wantErr(t, s.SetOwner(bg, "", o), storage.ErrConflict) // someone else was faster
	wantErr(t, s.DeleteTeam(bg, a), storage.ErrConflict)   // it owns a service
	os, err := s.Owners(bg)
	must(t, err)
	if !slices.Contains(os, o) {
		t.Fatal(os)
	}
	o.Team = ""
	must(t, s.SetOwner(bg, a, o))
	if os, err = s.Owners(bg); err != nil || slices.ContainsFunc(os, func(x storage.Owner) bool { return x.Environment == env }) {
		t.Fatal(os, err)
	}
	must(t, s.DeleteTeam(bg, a))
}

func asked(env string, teams ...string) storage.Job {
	j := newJob(env)
	for _, n := range teams {
		j.Approvals = append(j.Approvals, storage.Approval{Team: n})
	}
	return j
}

func approvals(t *testing.T, s storage.ControlStore) {
	env := id("env")
	waits := func(j storage.Job) {
		t.Helper()
		got, err := s.GetJob(bg, j.RunID)
		must(t, err)
		if got.State != storage.JobWaitingApproval || got.Status != storage.StatusWaitingApproval {
			t.Fatalf("%+v", got)
		}
		if c := claim(t, s, env, time.Minute); c != nil {
			t.Fatalf("claimed %s, which waits for an approval", c.RunID)
		}
	}
	listed := func() []string {
		js, err := s.ListJobs(bg, storage.JobFilter{WaitsApproval: true, Limit: 1000})
		must(t, err)
		var out []string
		for _, j := range js {
			out = append(out, j.RunID)
		}
		return out
	}
	yes := func(team string) storage.Approval { return storage.Approval{Team: team, By: "nora", Approved: true} }

	j := enqueue(t, s, asked(env, "orders", ""))
	waits(j)
	if !slices.Contains(listed(), j.RunID) {
		t.Fatal("not listed")
	}
	_, err := s.Decide(bg, j.RunID, yes("shipping"))
	wantErr(t, err, storage.ErrConflict) // was not asked
	_, err = s.Decide(bg, j.RunID, yes("orders"))
	must(t, err)
	waits(j) // the other answer is missing
	_, err = s.Decide(bg, j.RunID, yes("orders"))
	wantErr(t, err, storage.ErrConflict) // answered already
	got, err := s.Decide(bg, j.RunID, yes(""))
	must(t, err)
	if got.State != storage.JobPending || got.Status != storage.StatusPending || len(got.Approvals) != 2 ||
		got.Approvals[0].By != "nora" || !got.Approvals[0].Approved || got.Approvals[0].At == nil {
		t.Fatalf("%+v", got)
	}
	if slices.Contains(listed(), j.RunID) {
		t.Fatal("still listed")
	}
	c := claim(t, s, env, time.Minute)
	if c == nil || c.RunID != j.RunID || len(c.Approvals) != 2 {
		t.Fatalf("%+v", c)
	}
	_, err = s.Decide(bg, j.RunID, yes(""))
	wantErr(t, err, storage.ErrConflict)
	end(t, s, c)

	// One refusal ends it, whatever the others say.
	j = enqueue(t, s, asked(env, "orders", "payments"))
	got, err = s.Decide(bg, j.RunID, storage.Approval{Team: "payments", By: "omar", Reason: "release today"})
	must(t, err)
	if got.State != storage.JobDone || got.Status != storage.StatusCancelled || got.ExitCode != storage.ExitCancelled ||
		got.Reason != "declined by omar for team payments: release today" || got.FinishedAt == nil {
		t.Fatalf("%+v", got)
	}
	_, err = s.Decide(bg, j.RunID, yes("orders"))
	wantErr(t, err, storage.ErrConflict)

	// Whoever may stop a waiting run may stop this one too, and so does the kill switch.
	j = enqueue(t, s, asked(env, "orders"))
	if got, err = s.RequestAbort(bg, j.RunID, "sara", ""); err != nil || got.Status != storage.StatusCancelled {
		t.Fatalf("%+v %v", got, err)
	}
	j = enqueue(t, s, asked(env, "orders"))
	_, err = s.ActivateKillSwitch(bg, "sara", "stop")
	must(t, err)
	if got, err = s.GetJob(bg, j.RunID); err != nil || got.State != storage.JobDone {
		t.Fatalf("%+v %v", got, err)
	}
	must(t, s.ResetKillSwitch(bg))
}

func concurrentApprovals(t *testing.T, s storage.ControlStore) {
	env := id("env")
	names := []string{"t0", "t1", "t2", "t3", "t4", "t5"}
	j := enqueue(t, s, asked(env, names...))
	n := together(2*len(names), func(i int) bool { // two people per team
		_, err := s.Decide(bg, j.RunID, storage.Approval{Team: names[i/2], By: "nora", Approved: true})
		return err == nil
	})
	if n != len(names) {
		t.Fatalf("%d answers counted, want one per team", n)
	}
	c := claim(t, s, env, time.Minute)
	if c == nil {
		t.Fatal("every team approved, but the run still waits")
	}
	end(t, s, c)
}

func approvalWaits(t *testing.T, s storage.ControlStore) {
	env := id("env")
	j := enqueue(t, s, asked(env, "orders"))
	time.Sleep(time.Second)
	_, err := s.Reap(bg, time.Millisecond, time.Hour)
	must(t, err)
	if _, err := s.Decide(bg, j.RunID, storage.Approval{Team: "orders", By: "nora", Approved: true}); err != nil {
		t.Fatalf("the time to wait for a turn must not count while a team is asked: %v", err)
	}
	_, err = s.Reap(bg, 900*time.Millisecond, time.Millisecond) // a slow database has 900 ms from the approval to here
	must(t, err)
	c := claim(t, s, env, time.Minute)
	if c == nil {
		t.Fatal("the wait for a turn starts with the approval")
	}
	end(t, s, c)

	j = enqueue(t, s, asked(env, "orders"))
	time.Sleep(20 * time.Millisecond)
	reaped, err := s.Reap(bg, time.Hour, 10*time.Millisecond)
	must(t, err)
	if len(reaped) != 1 || reaped[0].RunID != j.RunID || reaped[0].Status != storage.StatusCancelled || reaped[0].Reason != storage.ReasonNotApproved {
		t.Fatalf("%+v", reaped)
	}
}
