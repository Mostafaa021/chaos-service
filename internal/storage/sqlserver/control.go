package sqlserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

var _ storage.ControlStore = (*Store)(nil)

func ms(d time.Duration) sql.NamedArg { return sql.Named("ms", d.Milliseconds()) }

// changed turns "no row matched" into notFound.
func changed(res sql.Result, err error, notFound string) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return fmt.Errorf("%s: %w", notFound, storage.ErrNotFound)
}

// all scans every row of a query.
func all[T any](rows *sql.Rows, err error, scan func(scanner) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(dest ...any) error }

func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	u := t.Time.UTC()
	return &u
}

// ---- accounts ----

const userColumns = `u.name, u.role, u.team, u.password_hash, u.disabled, u.created_at`

func scanUser(r scanner, more ...any) (storage.User, error) {
	var u storage.User
	var team sql.NullString
	err := r.Scan(append([]any{&u.Name, &u.Role, &team, &u.PasswordHash, &u.Disabled, &u.CreatedAt}, more...)...)
	u.Team, u.CreatedAt = team.String, u.CreatedAt.UTC()
	return u, err
}

func (s *Store) CreateUser(ctx context.Context, u storage.User) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO `+s.t("users")+` (name, role, password_hash, disabled, created_at)
VALUES (@name, @role, @hash, @disabled, SYSUTCDATETIME())`, sql.Named("name", u.Name), sql.Named("role", u.Role),
		sql.Named("hash", u.PasswordHash), sql.Named("disabled", u.Disabled))
	if err != nil && isDuplicateKey(err) {
		return fmt.Errorf("user %s: %w", u.Name, storage.ErrExists)
	}
	return err
}

func (s *Store) GetUser(ctx context.Context, name string) (storage.User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM `+s.t("users")+` u WHERE u.name=@name`, sql.Named("name", name)))
	if errors.Is(err, sql.ErrNoRows) {
		return storage.User{}, fmt.Errorf("user %s: %w", name, storage.ErrNotFound)
	}
	return u, err
}

func (s *Store) ListUsers(ctx context.Context) ([]storage.User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+`, (SELECT MAX(x.expires_at) FROM `+s.t("sessions")+` x
        WHERE x.user_name=u.name AND x.expires_at > SYSUTCDATETIME()) FROM `+s.t("users")+` u ORDER BY u.name`)
	return all(rows, err, func(r scanner) (storage.User, error) {
		var until sql.NullTime
		u, err := scanUser(r, &until)
		u.SessionUntil = timePtr(until)
		return u, err
	})
}

func (s *Store) UpdateUser(ctx context.Context, name string, c storage.UserChange) (storage.User, error) {
	var role, hash, team sql.NullString
	var disabled sql.NullBool
	if c.Role != nil {
		role = sql.NullString{String: *c.Role, Valid: true}
	}
	if c.Team != nil {
		team = sql.NullString{String: *c.Team, Valid: true}
	}
	if c.PasswordHash != nil {
		hash = sql.NullString{String: *c.PasswordHash, Valid: true}
	}
	if c.Disabled != nil {
		disabled = sql.NullBool{Bool: *c.Disabled, Valid: true}
	}
	u, err := scanUser(s.db.QueryRowContext(ctx, `UPDATE `+s.t("users")+`
   SET role=COALESCE(@role, role), password_hash=COALESCE(@hash, password_hash), disabled=COALESCE(@disabled, disabled),
       team=CASE WHEN @team IS NULL THEN team ELSE NULLIF(@team, '') END
OUTPUT `+strings.ReplaceAll(userColumns, "u.", "inserted.")+` WHERE name=@name`,
		sql.Named("name", name), sql.Named("role", role), sql.Named("hash", hash), sql.Named("disabled", disabled), sql.Named("team", team)))
	if isForeignKey(err) {
		return storage.User{}, fmt.Errorf("team %s: %w", team.String, storage.ErrNotFound)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return storage.User{}, fmt.Errorf("user %s: %w", name, storage.ErrNotFound)
	}
	return u, err
}

// CreateSession also drops expired sessions, so the table does not grow forever.
// DATEADD counts in 32 bits: milliseconds alone end after 24 days.
func (s *Store) CreateSession(ctx context.Context, tokenHash, user string, ttl time.Duration) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM `+s.t("sessions")+` WHERE expires_at <= SYSUTCDATETIME();
INSERT INTO `+s.t("sessions")+` (token_hash, user_name, expires_at) VALUES (@h, @user, DATEADD(second, @s, DATEADD(millisecond, @ms, SYSUTCDATETIME())))`,
		sql.Named("h", keyHash(tokenHash)), sql.Named("user", user), sql.Named("s", int64(ttl/time.Second)), ms(ttl%time.Second))
	return err
}

func (s *Store) SessionUser(ctx context.Context, tokenHash string) (storage.User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM `+s.t("sessions")+` x JOIN `+s.t("users")+` u ON u.name=x.user_name
 WHERE x.token_hash=@h AND x.expires_at > SYSUTCDATETIME() AND u.disabled=0`, sql.Named("h", keyHash(tokenHash))))
	if errors.Is(err, sql.ErrNoRows) {
		return storage.User{}, fmt.Errorf("session: %w", storage.ErrNotFound)
	}
	return u, err
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM `+s.t("sessions")+` WHERE token_hash=@h`, sql.Named("h", keyHash(tokenHash)))
	return err
}

func (s *Store) DeleteSessionsOf(ctx context.Context, user string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM `+s.t("sessions")+` WHERE user_name=@user`, sql.Named("user", user))
	return err
}

// ---- teams and owners ----

func (s *Store) CreateTeam(ctx context.Context, name string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO `+s.t("teams")+` (name) VALUES (@name)`, sql.Named("name", name))
	if err != nil && isDuplicateKey(err) {
		return fmt.Errorf("team %s: %w", name, storage.ErrExists)
	}
	return err
}

func (s *Store) DeleteTeam(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM `+s.t("teams")+` WHERE name=@name`, sql.Named("name", name))
	if isForeignKey(err) {
		return fmt.Errorf("team %s still has members or services: %w", name, storage.ErrConflict)
	}
	return changed(res, err, "team "+name)
}

func (s *Store) ListTeams(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM `+s.t("teams")+` ORDER BY name`)
	return all(rows, err, func(r scanner) (string, error) {
		var n string
		err := r.Scan(&n)
		return n, err
	})
}

func (s *Store) Owners(ctx context.Context) ([]storage.Owner, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT environment, service, team FROM `+s.t("service_owners")+` ORDER BY environment, service`)
	return all(rows, err, func(r scanner) (storage.Owner, error) {
		var o storage.Owner
		err := r.Scan(&o.Environment, &o.Service, &o.Team)
		return o, err
	})
}

func (s *Store) SetOwner(ctx context.Context, from string, o storage.Owner) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		args := []any{sql.Named("env", o.Environment), sql.Named("service", o.Service), sql.Named("team", o.Team)}
		const where = ` WHERE environment=@env AND service=@service`
		var current string
		err := tx.QueryRowContext(ctx, `SELECT team FROM `+s.t("service_owners")+` WITH (UPDLOCK, SERIALIZABLE)`+where, args...).Scan(&current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !strings.EqualFold(current, from) {
			return fmt.Errorf("owner of %s: %w", o.Service, storage.ErrConflict)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+s.t("service_owners")+where, args...); err != nil || o.Team == "" {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO `+s.t("service_owners")+` (environment, service, team) VALUES (@env, @service, @team)`, args...)
		return err
	})
	if isForeignKey(err) {
		return fmt.Errorf("team %s: %w", o.Team, storage.ErrNotFound)
	}
	return err
}

// ---- experiments ----

const experimentColumns = `v.id, v.version, v.name, v.team, v.environment, v.fault, v.document, v.updated_by, v.updated_at, e.archived`

func scanExperiment(r scanner) (storage.SavedExperiment, error) {
	var (
		e   storage.SavedExperiment
		doc string
	)
	err := r.Scan(&e.ID, &e.Version, &e.Name, &e.Team, &e.Environment, &e.Fault, &doc, &e.UpdatedBy, &e.UpdatedAt, &e.Archived)
	e.Document, e.UpdatedAt = json.RawMessage(doc), e.UpdatedAt.UTC()
	return e, err
}

func (s *Store) insertVersion(ctx context.Context, tx *sql.Tx, e *storage.SavedExperiment) error {
	err := tx.QueryRowContext(ctx, `INSERT INTO `+s.t("experiment_versions")+`
       (id, version, name, team, environment, fault, document, updated_by, updated_at)
OUTPUT inserted.updated_at
VALUES (@id, @version, @name, @team, @env, @fault, @doc, @by, SYSUTCDATETIME())`,
		sql.Named("id", e.ID), sql.Named("version", e.Version), sql.Named("name", e.Name), sql.Named("team", e.Team),
		sql.Named("env", e.Environment), sql.Named("fault", e.Fault), sql.Named("doc", string(e.Document)),
		sql.Named("by", e.UpdatedBy)).Scan(&e.UpdatedAt)
	e.UpdatedAt = e.UpdatedAt.UTC()
	return err
}

func (s *Store) CreateExperiment(ctx context.Context, e storage.SavedExperiment) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+s.t("experiments")+` (id, latest, archived) VALUES (@id, 1, 0)`, sql.Named("id", e.ID)); err != nil {
			return err
		}
		e.Version = 1
		return s.insertVersion(ctx, tx, &e)
	})
	if err != nil && isDuplicateKey(err) {
		return fmt.Errorf("experiment %s: %w", e.ID, storage.ErrExists)
	}
	return err
}

func (s *Store) UpdateExperiment(ctx context.Context, id string, from int, e storage.SavedExperiment) (storage.SavedExperiment, error) {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var latest int
		var archived bool
		err := tx.QueryRowContext(ctx, `SELECT latest, archived FROM `+s.t("experiments")+` WITH (UPDLOCK) WHERE id=@id`, sql.Named("id", id)).Scan(&latest, &archived)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("experiment %s: %w", id, storage.ErrNotFound)
		}
		if err != nil {
			return err
		}
		if latest != from || archived {
			return fmt.Errorf("experiment %s: %w", id, storage.ErrConflict)
		}
		e.ID, e.Version, e.Archived = id, from+1, false
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.t("experiments")+` SET latest=@v WHERE id=@id`, sql.Named("v", e.Version), sql.Named("id", id)); err != nil {
			return err
		}
		return s.insertVersion(ctx, tx, &e)
	})
	return e, err
}

func (s *Store) GetExperiment(ctx context.Context, id string, version int) (storage.SavedExperiment, error) {
	e, err := scanExperiment(s.db.QueryRowContext(ctx, `SELECT `+experimentColumns+` FROM `+s.t("experiments")+` e
  JOIN `+s.t("experiment_versions")+` v ON v.id=e.id AND v.version = CASE WHEN @v=0 THEN e.latest ELSE @v END
 WHERE e.id=@id`, sql.Named("id", id), sql.Named("v", version)))
	if errors.Is(err, sql.ErrNoRows) {
		return storage.SavedExperiment{}, fmt.Errorf("experiment %s: %w", id, storage.ErrNotFound)
	}
	return e, err
}

func (s *Store) ListExperiments(ctx context.Context, archived bool) ([]storage.SavedExperiment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+experimentColumns+` FROM `+s.t("experiments")+` e
  JOIN `+s.t("experiment_versions")+` v ON v.id=e.id AND v.version=e.latest
 WHERE e.archived=@a ORDER BY v.updated_at DESC`, sql.Named("a", archived))
	return all(rows, err, scanExperiment)
}

func (s *Store) ArchiveExperiment(ctx context.Context, id string, archived bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE `+s.t("experiments")+` SET archived=@a WHERE id=@id`, sql.Named("a", archived), sql.Named("id", id))
	return changed(res, err, "experiment "+id)
}

// ---- run queue ----

const jobColumns = `q.run_id, q.kind, q.state, q.status, q.reason, q.exit_code, q.experiment_id, q.experiment_version, q.name,
       q.environment, q.fault, q.document, q.target_key, q.idempotency_key, q.seed, q.requested_by, q.owner, q.token,
       q.lease_until, q.abort_requested, q.abort_reason, q.created_at, q.started_at, q.finished_at, q.approvals, q.schedule_name, q.build_url`

// insertedJobColumns is jobColumns for an OUTPUT clause.
var insertedJobColumns = strings.ReplaceAll(jobColumns, "q.", "inserted.")

func scanJob(r scanner) (storage.Job, error) {
	var (
		j                                                  storage.Job
		reason, expID, doc, target, key, owner, abortedWhy sql.NullString
		approvals, schedule, build                         sql.NullString
		lease, started, finished                           sql.NullTime
	)
	err := r.Scan(&j.RunID, &j.Kind, &j.State, &j.Status, &reason, &j.ExitCode, &expID, &j.ExperimentVersion, &j.Name,
		&j.Environment, &j.Fault, &doc, &target, &key, &j.Seed, &j.RequestedBy, &owner, &j.Token,
		&lease, &j.AbortRequested, &abortedWhy, &j.CreatedAt, &started, &finished, &approvals, &schedule, &build)
	j.Reason, j.ExperimentID, j.Document = reason.String, expID.String, json.RawMessage(doc.String)
	j.TargetKey, j.IdempotencyKey, j.Owner, j.AbortReason = target.String, key.String, owner.String, abortedWhy.String
	j.Schedule, j.BuildURL = schedule.String, build.String
	j.CreatedAt, j.StartedAt, j.FinishedAt = j.CreatedAt.UTC(), timePtr(started), timePtr(finished)
	if lease.Valid {
		j.LeaseUntil = lease.Time.UTC()
	}
	if err == nil && approvals.Valid {
		err = json.Unmarshal([]byte(approvals.String), &j.Approvals)
	}
	return j, err
}

func (s *Store) Enqueue(ctx context.Context, j storage.Job) (storage.Job, bool, error) {
	if prev, err := s.FindJobByKey(ctx, j.IdempotencyKey); err != nil || prev != nil {
		if err != nil {
			return j, false, err
		}
		return *prev, false, nil
	}
	state, asked := storage.JobPending, sql.NullString{}
	if len(j.Approvals) > 0 {
		b, err := json.Marshal(j.Approvals)
		if err != nil {
			return j, false, err
		}
		state, asked = storage.JobWaitingApproval, sql.NullString{String: string(b), Valid: true}
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		// The shared lock is held to the end of the transaction, so pressing the
		// switch waits for this insert and then cancels it.
		var on bool
		if err := tx.QueryRowContext(ctx, `SELECT is_on FROM `+s.t("kill_switch")+` WITH (HOLDLOCK, ROWLOCK) WHERE id=1`).Scan(&on); err != nil {
			return err
		}
		if on {
			return storage.ErrKillSwitch
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO `+s.t("run_queue")+`
       (run_id, kind, state, status, exit_code, experiment_id, experiment_version, name, environment, fault, document,
        target_key, idempotency_key, seed, requested_by, token, abort_requested, created_at, approvals, schedule_name, build_url)
VALUES (@id, @kind, @state, @state, 0, @exp, @expv, @name, @env, @fault, @doc, @target, @key, @seed, @by, 0, 0, SYSUTCDATETIME(), @asked, @schedule, @build)`,
			sql.Named("id", j.RunID), sql.Named("state", string(state)), sql.Named("asked", asked), sql.Named("kind", string(j.Kind)), sql.Named("exp", nullable(j.ExperimentID)),
			sql.Named("expv", j.ExperimentVersion), sql.Named("name", j.Name), sql.Named("env", j.Environment),
			sql.Named("fault", j.Fault), sql.Named("doc", string(j.Document)), sql.Named("target", nullable(j.TargetKey)),
			sql.Named("key", nullable(j.IdempotencyKey)), sql.Named("seed", j.Seed), sql.Named("by", j.RequestedBy), sql.Named("schedule", nullable(j.Schedule)),
			sql.Named("build", nullable(j.BuildURL)))
		return err
	})
	if err != nil && isDuplicateKey(err) {
		// Two requests with one key at the same moment: the other one won.
		if prev, ferr := s.FindJobByKey(ctx, j.IdempotencyKey); ferr != nil || prev != nil {
			if ferr != nil {
				return j, false, ferr
			}
			return *prev, false, nil
		}
		return j, false, fmt.Errorf("run %s: %w", j.RunID, storage.ErrExists)
	}
	if err != nil {
		return j, false, err
	}
	got, err := s.GetJob(ctx, j.RunID)
	return got, err == nil, err
}

func (s *Store) GetJob(ctx context.Context, runID string) (storage.Job, error) {
	return s.getJob(ctx, s.db, runID, "")
}

func (s *Store) getJob(ctx context.Context, q rowQuerier, runID, hint string) (storage.Job, error) {
	j, err := scanJob(q.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM `+s.t("run_queue")+` q `+hint+` WHERE q.run_id=@id`, sql.Named("id", runID)))
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Job{}, fmt.Errorf("run %s: %w", runID, storage.ErrNotFound)
	}
	return j, err
}

func (s *Store) FindJobByKey(ctx context.Context, key string) (*storage.Job, error) {
	if key == "" {
		return nil, nil
	}
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM `+s.t("run_queue")+` q WHERE q.idempotency_key=@key`, sql.Named("key", key)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func (s *Store) ListJobs(ctx context.Context, f storage.JobFilter) ([]storage.Job, error) {
	if f.Kind == "" {
		f.Kind = storage.JobRun
	}
	if f.Limit <= 0 {
		f.Limit = 100
	}
	from := s.t("run_queue") + ` q`
	if !f.Since.IsZero() {
		// Every server asks this every few seconds, and there may be very many old runs: it
		// must begin with the few that can match (LOOP), each found by an index,
		// instead of reading them all.
		from = `(SELECT seq FROM ` + s.t("run_queue") + ` WHERE finished_at>=@since
   UNION SELECT seq FROM ` + s.t("run_queue") + ` WHERE state<>'Done') n
 INNER LOOP JOIN ` + from + ` ON q.seq=n.seq`
	}
	// First which runs, from the small index, then the runs themselves (LOOP). In
	// two steps, so that no lock in the index is held while waiting for a run:
	// whoever changes a run takes them the other way round.
	query := `SET NOCOUNT ON; DECLARE @p TABLE (seq bigint PRIMARY KEY);
INSERT @p SELECT TOP (@n) q.seq FROM ` + from + `
 WHERE q.kind=@kind
   AND (@unfinished=0 OR q.state<>'Done')
   AND (@approval=0 OR q.state='WaitingApproval')
   AND (@finished=0 OR q.state='Done')
   AND (@attention=0 OR (q.state='Done' AND q.exit_code=4))
   AND (@exp='' OR q.experiment_id=@exp)
   AND (@status='' OR q.status=@status)
   AND (@env='' OR q.environment=@env)
   AND (@name='' OR CHARINDEX(LOWER(@name), LOWER(q.name))>0)
   AND (@by='' OR q.requested_by=@by)
   AND q.created_at>=@from AND q.created_at<@to
   AND (@before='' OR q.seq<(SELECT seq FROM ` + s.t("run_queue") + ` WHERE run_id=@before))
   AND (q.created_at>=@since OR q.finished_at>=@since)
 ORDER BY q.seq DESC;
SELECT ` + jobColumns + ` FROM @p p INNER LOOP JOIN ` + s.t("run_queue") + ` q ON q.seq=p.seq ORDER BY q.seq DESC`
	var out []storage.Job
	err := again(func() error {
		rows, err := s.db.QueryContext(ctx, query, sql.Named("n", f.Limit), sql.Named("kind", string(f.Kind)), sql.Named("unfinished", f.Unfinished),
			sql.Named("approval", f.WaitsApproval), sql.Named("attention", f.NeedsAttention), sql.Named("exp", f.ExperimentID),
			sql.Named("since", dt(f.Since)), sql.Named("finished", f.Finished), sql.Named("status", f.Status), sql.Named("env", f.Environment),
			sql.Named("name", f.Name), sql.Named("by", f.RequestedBy), sinceArg(f.Period), untilArg(f.Period), sql.Named("before", f.Before))
		out, err = all(rows, err, scanJob)
		return err
	})
	return out, err
}

// Claim runs one claim per environment at a time (an application lock), so two
// agents can neither take the same run nor both be the last one under the limit.
func (s *Store) Claim(ctx context.Context, c storage.ClaimRequest) (*storage.Job, error) {
	var out *storage.Job
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		out = nil
		var rc int
		if err := tx.QueryRowContext(ctx, `DECLARE @rc int;
EXEC @rc = sp_getapplock @Resource = @res, @LockMode = 'Exclusive', @LockOwner = 'Transaction', @LockTimeout = 10000;
SELECT @rc;`, sql.Named("res", "chaosctl-claim-"+keyHash(s.schema+"/"+c.Environment))).Scan(&rc); err != nil {
			return err
		}
		if rc < 0 {
			return fmt.Errorf("could not get the claim lock (sp_getapplock returned %d)", rc)
		}
		j, err := scanJob(tx.QueryRowContext(ctx, `
WITH q AS (
  SELECT TOP (1) * FROM `+s.t("run_queue")+` WITH (UPDLOCK, ROWLOCK)
   WHERE environment=@env AND kind=@kind
     AND (state='RecoveryPending' OR (state='Pending' AND (@kind<>'run' OR @max >
          (SELECT COUNT(*) FROM `+s.t("run_queue")+` a
            WHERE a.environment=@env AND a.kind='run' AND a.state IN ('Running','RecoveryPending','Recovering')))))
   ORDER BY CASE state WHEN 'RecoveryPending' THEN 0 ELSE 1 END, seq
)
UPDATE q SET started_at = CASE state WHEN 'Pending' THEN SYSUTCDATETIME() ELSE started_at END,
             state = CASE state WHEN 'Pending' THEN 'Running' ELSE 'Recovering' END,
             owner=@owner, token=token+1, lease_until=DATEADD(millisecond, @ms, SYSUTCDATETIME())
OUTPUT `+insertedJobColumns, sql.Named("env", c.Environment), sql.Named("kind", string(c.Kind)),
			sql.Named("max", c.MaxConcurrent), sql.Named("owner", c.Owner), ms(c.Lease)))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &j
		return nil
	})
	return out, err
}

// held locks the job row for the rest of tx and checks that token is its
// current lease. Every write of an agent goes through here.
func (s *Store) held(ctx context.Context, tx *sql.Tx, runID string, token int64) (storage.Job, error) {
	j, err := s.getJob(ctx, tx, runID, "WITH (UPDLOCK, ROWLOCK)")
	if err != nil {
		return j, err
	}
	if j.Token != token || (j.State != storage.JobRunning && j.State != storage.JobRecovering) {
		return j, fmt.Errorf("run %s: %w", runID, storage.ErrStaleLease)
	}
	return j, nil
}

func (s *Store) Renew(ctx context.Context, runID string, token int64, lease time.Duration) (storage.Job, error) {
	var out storage.Job
	err := s.inTx(ctx, func(tx *sql.Tx) (err error) {
		if out, err = s.held(ctx, tx, runID, token); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE `+s.t("run_queue")+` SET lease_until=DATEADD(millisecond, @ms, SYSUTCDATETIME()) WHERE run_id=@id`,
			ms(lease), sql.Named("id", runID))
		return err
	})
	return out, err
}

func (s *Store) SaveRunFenced(ctx context.Context, r *rollback.Record, token int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := s.held(ctx, tx, r.RunID, token); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.t("run_queue")+` SET status=@s WHERE run_id=@id`,
			sql.Named("s", r.Status), sql.Named("id", r.RunID)); err != nil {
			return err
		}
		return s.saveRun(ctx, tx, r)
	})
}

func (s *Store) AppendEvents(ctx context.Context, runID string, token int64, events []storage.StoredEvent) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := s.held(ctx, tx, runID, token); err != nil || len(events) == 0 {
			return err
		}
		b, err := json.Marshal(events)
		if err != nil {
			return err
		}
		// The row lock taken by held() makes check-then-insert safe.
		_, err = tx.ExecContext(ctx, `INSERT INTO `+s.t("run_events")+` (run_id, seq, data)
SELECT @id, e.seq, MIN(e.data) FROM OPENJSON(@events) WITH (seq bigint '$.seq', data nvarchar(max) '$.data' AS JSON) e
 WHERE NOT EXISTS (SELECT 1 FROM `+s.t("run_events")+` x WHERE x.run_id=@id AND x.seq=e.seq)
 GROUP BY e.seq`, sql.Named("id", runID), sql.Named("events", string(b)))
		return err
	})
}

func (s *Store) Events(ctx context.Context, runID string, after int64, limit int) ([]storage.StoredEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT TOP (@n) seq, data FROM `+s.t("run_events")+` WHERE run_id=@id AND seq>@after ORDER BY seq`,
		sql.Named("n", limit), sql.Named("id", runID), sql.Named("after", after))
	return all(rows, err, func(r scanner) (storage.StoredEvent, error) {
		var e storage.StoredEvent
		var data string
		err := r.Scan(&e.Seq, &data)
		e.Data = json.RawMessage(data)
		return e, err
	})
}

func (s *Store) Finish(ctx context.Context, runID string, token int64, r storage.JobResult) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		j, err := s.held(ctx, tx, runID, token)
		if errors.Is(err, storage.ErrStaleLease) && j.State == storage.JobDone && j.Token == token && token > 0 {
			return nil // the first answer got lost and the agent asks again
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.t("run_queue")+`
   SET state='Done', status=@s, reason=@r, exit_code=@x, finished_at=SYSUTCDATETIME() WHERE run_id=@id`,
			sql.Named("s", r.Status), sql.Named("r", nullable(r.Reason)), sql.Named("x", r.ExitCode), sql.Named("id", runID)); err != nil {
			return err
		}
		if r.Report != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE `+s.t("run_reports")+` WITH (UPDLOCK, SERIALIZABLE) SET report_json=@r, saved_at=SYSUTCDATETIME() WHERE run_id=@id;
IF @@ROWCOUNT = 0 INSERT INTO `+s.t("run_reports")+` (run_id, report_json, saved_at) VALUES (@id, @r, SYSUTCDATETIME());`,
				sql.Named("id", runID), sql.Named("r", string(r.Report))); err != nil {
				return err
			}
		}
		if r.ExitCode == storage.ExitNeedsManual {
			return nil
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM `+s.t("target_locks")+` WHERE run_id=@id`, sql.Named("id", runID))
		return err
	})
}

func (s *Store) Decide(ctx context.Context, runID string, d storage.Approval) (storage.Job, error) {
	var out storage.Job
	err := s.inTx(ctx, func(tx *sql.Tx) (err error) {
		if out, err = s.getJob(ctx, tx, runID, "WITH (UPDLOCK, ROWLOCK)"); err != nil {
			return err
		}
		if out.State != storage.JobWaitingApproval {
			return fmt.Errorf("run %s doesn't wait for an approval: %w", runID, storage.ErrConflict)
		}
		var now time.Time
		if err = tx.QueryRowContext(ctx, `SELECT SYSUTCDATETIME()`).Scan(&now); err != nil {
			return err
		}
		now = now.UTC()
		d.At = &now
		as, all, err := storage.Answer(out.Approvals, d)
		if err != nil {
			return err
		}
		b, err := json.Marshal(as)
		if err != nil {
			return err
		}
		set := ""
		switch {
		case !d.Approved:
			set = `, state='Done', status='Cancelled', reason=@why, exit_code=2, finished_at=@now`
		case all:
			set = `, state='Pending', status='Pending', approved_at=@now`
		}
		if _, err = tx.ExecContext(ctx, `UPDATE `+s.t("run_queue")+` SET approvals=@as`+set+` WHERE run_id=@id`, sql.Named("as", string(b)),
			sql.Named("why", storage.DeclineReason(d)), sql.Named("now", now), sql.Named("id", runID)); err != nil {
			return err
		}
		out, err = s.getJob(ctx, tx, runID, "")
		return err
	})
	return out, err
}

// abortSet cancels a job that still waits and flags an active one, in one statement, so
// a claim happening at the same time sees either both changes or none.
const abortSet = `
       reason          = CASE WHEN state IN ('Pending','WaitingApproval') THEN @why ELSE reason END,
       status          = CASE WHEN state IN ('Pending','WaitingApproval') THEN 'Cancelled' ELSE status END,
       exit_code       = CASE WHEN state IN ('Pending','WaitingApproval') THEN 2 ELSE exit_code END,
       finished_at     = CASE WHEN state IN ('Pending','WaitingApproval') THEN SYSUTCDATETIME() ELSE finished_at END,
       abort_reason    = CASE WHEN state NOT IN ('Pending','WaitingApproval') AND abort_requested=0 THEN @why ELSE abort_reason END,
       abort_requested = CASE WHEN state IN ('Pending','WaitingApproval') THEN abort_requested ELSE 1 END,
       state           = CASE WHEN state IN ('Pending','WaitingApproval') THEN 'Done' ELSE state END`

// freeLocksOfDone releases the locks of the runs in @ended that are finished.
func (s *Store) freeLocksOfDone() string {
	return `
DELETE l FROM ` + s.t("target_locks") + ` l JOIN @ended d ON d.run_id=l.run_id WHERE d.state='Done';`
}

func (s *Store) RequestAbort(ctx context.Context, runID, by, reason string) (storage.Job, error) {
	var out storage.Job
	err := s.inTx(ctx, func(tx *sql.Tx) (err error) {
		if _, err = tx.ExecContext(ctx, `DECLARE @ended TABLE (run_id nvarchar(64), state nvarchar(32));
UPDATE `+s.t("run_queue")+` SET `+abortSet+`
OUTPUT inserted.run_id, inserted.state INTO @ended
 WHERE run_id=@id AND state<>'Done';`+s.freeLocksOfDone(),
			sql.Named("id", runID), sql.Named("why", storage.AbortReason(by, reason))); err != nil {
			return err
		}
		out, err = s.getJob(ctx, tx, runID, "")
		return err
	})
	return out, err
}

func (s *Store) RequestRecovery(ctx context.Context, runID string) (storage.Job, error) {
	var out storage.Job
	err := s.inTx(ctx, func(tx *sql.Tx) (err error) {
		if out, err = s.getJob(ctx, tx, runID, "WITH (UPDLOCK, ROWLOCK)"); err != nil {
			return err
		}
		if out.State != storage.JobDone || out.ExitCode != storage.ExitNeedsManual {
			return fmt.Errorf("run %s: %w", runID, storage.ErrConflict)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE `+s.t("run_queue")+` SET state='RecoveryPending', status='RecoveryPending', finished_at=NULL WHERE run_id=@id`,
			sql.Named("id", runID)); err != nil {
			return err
		}
		out, err = s.getJob(ctx, tx, runID, "")
		return err
	})
	return out, err
}

func (s *Store) Reap(ctx context.Context, maxWait, maxApproval time.Duration) ([]storage.Job, error) {
	var out []storage.Job
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `DECLARE @ended TABLE (run_id nvarchar(64), state nvarchar(32));
DECLARE @now datetime2(7) = SYSUTCDATETIME();
UPDATE `+s.t("run_queue")+`
   SET state       = CASE WHEN state IN ('Pending','WaitingApproval') OR kind='dryrun' THEN 'Done' ELSE 'RecoveryPending' END,
       status      = CASE WHEN state IN ('Pending','WaitingApproval') THEN 'Cancelled' WHEN kind='dryrun' THEN 'Error' ELSE 'RecoveryPending' END,
       reason      = CASE state WHEN 'Pending' THEN @waited WHEN 'WaitingApproval' THEN @unanswered ELSE CASE WHEN kind='dryrun' THEN @lost ELSE reason END END,
       exit_code   = CASE WHEN state IN ('Pending','WaitingApproval') THEN 2 WHEN kind='dryrun' THEN 3 ELSE exit_code END,
       finished_at = CASE WHEN state IN ('Pending','WaitingApproval') OR kind='dryrun' THEN @now ELSE finished_at END
OUTPUT inserted.run_id, inserted.state INTO @ended
 WHERE (state IN ('Running','Recovering') AND lease_until<=@now)
    OR (state='Pending' AND COALESCE(approved_at, created_at)<=DATEADD(millisecond, -@ms, @now))
    OR (state='WaitingApproval' AND created_at<=DATEADD(millisecond, -@approval, @now));`+s.freeLocksOfDone()+`
SELECT `+jobColumns+` FROM `+s.t("run_queue")+` q JOIN @ended d ON d.run_id=q.run_id ORDER BY q.seq;`,
			sql.Named("waited", storage.ReasonWaitedTooLong), sql.Named("lost", storage.ReasonAgentLost), ms(maxWait),
			sql.Named("unanswered", storage.ReasonNotApproved), sql.Named("approval", maxApproval.Milliseconds()))
		out, err = all(rows, err, scanJob)
		return err
	})
	return out, err
}

// ---- kill switch ----

func (s *Store) KillSwitch(ctx context.Context) (storage.KillSwitch, error) {
	return s.killSwitch(ctx, s.db, "")
}

func (s *Store) killSwitch(ctx context.Context, q rowQuerier, hint string) (storage.KillSwitch, error) {
	var (
		k          storage.KillSwitch
		by, reason sql.NullString
		at         sql.NullTime
	)
	err := q.QueryRowContext(ctx, `SELECT is_on, pressed_by, reason, pressed_at FROM `+s.t("kill_switch")+` `+hint+` WHERE id=1`).Scan(&k.On, &by, &reason, &at)
	k.By, k.Reason, k.At = by.String, reason.String, timePtr(at)
	return k, err
}

func (s *Store) ActivateKillSwitch(ctx context.Context, by, reason string) (storage.KillSwitch, error) {
	var k storage.KillSwitch
	err := s.inTx(ctx, func(tx *sql.Tx) (err error) {
		if k, err = s.killSwitch(ctx, tx, "WITH (XLOCK, ROWLOCK)"); err != nil || k.On {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE `+s.t("kill_switch")+` SET is_on=1, pressed_by=@by, reason=@reason, pressed_at=SYSUTCDATETIME() WHERE id=1;
DECLARE @ended TABLE (run_id nvarchar(64), state nvarchar(32));
UPDATE `+s.t("run_queue")+` SET `+abortSet+`
OUTPUT inserted.run_id, inserted.state INTO @ended
 WHERE state<>'Done';`+s.freeLocksOfDone(),
			sql.Named("by", by), sql.Named("reason", reason), sql.Named("why", storage.KillSwitchReason(by, reason))); err != nil {
			return err
		}
		k, err = s.killSwitch(ctx, tx, "")
		return err
	})
	return k, err
}

func (s *Store) ResetKillSwitch(ctx context.Context) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		k, err := s.killSwitch(ctx, tx, "WITH (XLOCK, ROWLOCK)")
		if err != nil || !k.On {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+s.t("run_queue")+` WHERE state<>'Done'`).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%d run(s) not finished: %w", n, storage.ErrConflict)
		}
		_, err = tx.ExecContext(ctx, `UPDATE `+s.t("kill_switch")+` SET is_on=0, pressed_by=NULL, reason=NULL, pressed_at=NULL WHERE id=1`)
		return err
	})
}

// ---- traffic limits ----

const limitColumns = `environment, version, max_rate, previous_rate, updated_by, updated_at`

func scanLimit(r scanner) (storage.TrafficLimit, error) {
	var l storage.TrafficLimit
	err := r.Scan(&l.Environment, &l.Version, &l.Limit, &l.Previous, &l.UpdatedBy, &l.UpdatedAt)
	l.UpdatedAt = l.UpdatedAt.UTC()
	return l, err
}

func (s *Store) TrafficLimits(ctx context.Context) ([]storage.TrafficLimit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+limitColumns+` FROM `+s.t("traffic_limits")+` ORDER BY environment`)
	return all(rows, err, scanLimit)
}

func (s *Store) SetTrafficLimit(ctx context.Context, from int, l storage.TrafficLimit) (storage.TrafficLimit, error) {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var current int
		err := tx.QueryRowContext(ctx, `SELECT version FROM `+s.t("traffic_limits")+` WITH (UPDLOCK, SERIALIZABLE) WHERE environment=@env`, sql.Named("env", l.Environment)).Scan(&current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if current != from {
			return fmt.Errorf("traffic limit of %s: %w", l.Environment, storage.ErrConflict)
		}
		q := `UPDATE ` + s.t("traffic_limits") + ` SET version=@version, max_rate=@max, previous_rate=@prev, updated_by=@by, updated_at=SYSUTCDATETIME() WHERE environment=@env`
		if from == 0 {
			q = `INSERT INTO ` + s.t("traffic_limits") + ` (` + limitColumns + `) VALUES (@env, @version, @max, @prev, @by, SYSUTCDATETIME())`
		}
		if _, err := tx.ExecContext(ctx, q, sql.Named("env", l.Environment), sql.Named("version", from+1), sql.Named("max", l.Limit),
			sql.Named("prev", l.Previous), sql.Named("by", l.UpdatedBy)); err != nil {
			return err
		}
		l, err = scanLimit(tx.QueryRowContext(ctx, `SELECT `+limitColumns+` FROM `+s.t("traffic_limits")+` WHERE environment=@env`, sql.Named("env", l.Environment)))
		return err
	})
	return l, err
}

// ---- safety rules ----

const rulesColumns = `environment, version, rules, updated_by, updated_at`

func scanRules(r scanner) (storage.EnvironmentRules, error) {
	var e storage.EnvironmentRules
	var rules string
	err := r.Scan(&e.Environment, &e.Version, &rules, &e.UpdatedBy, &e.UpdatedAt)
	e.Rules, e.UpdatedAt = json.RawMessage(rules), e.UpdatedAt.UTC()
	return e, err
}

func (s *Store) Rules(ctx context.Context) ([]storage.EnvironmentRules, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+rulesColumns+` FROM `+s.t("environment_rules")+` ORDER BY environment`)
	return all(rows, err, scanRules)
}

func (s *Store) SetRules(ctx context.Context, from int, r storage.EnvironmentRules) (storage.EnvironmentRules, error) {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var current int
		err := tx.QueryRowContext(ctx, `SELECT version FROM `+s.t("environment_rules")+` WITH (UPDLOCK, SERIALIZABLE) WHERE environment=@env`, sql.Named("env", r.Environment)).Scan(&current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if current != from {
			return fmt.Errorf("safety rules of %s: %w", r.Environment, storage.ErrConflict)
		}
		q := `UPDATE ` + s.t("environment_rules") + ` SET version=@version, rules=@rules, updated_by=@by, updated_at=SYSUTCDATETIME() WHERE environment=@env`
		if from == 0 {
			q = `INSERT INTO ` + s.t("environment_rules") + ` (` + rulesColumns + `) VALUES (@env, @version, @rules, @by, SYSUTCDATETIME())`
		}
		if _, err := tx.ExecContext(ctx, q, sql.Named("env", r.Environment), sql.Named("version", from+1),
			sql.Named("rules", string(r.Rules)), sql.Named("by", r.UpdatedBy)); err != nil {
			return err
		}
		r, err = scanRules(tx.QueryRowContext(ctx, `SELECT `+rulesColumns+` FROM `+s.t("environment_rules")+` WHERE environment=@env`, sql.Named("env", r.Environment)))
		return err
	})
	return r, err
}

// ---- schedules ----

const scheduleColumns = `schedule_id, version, name, plan_json, saved_by, saved_at, next_at, last_due, last_run, last_note`

func scanSchedule(r scanner) (storage.Schedule, error) {
	var (
		sc        storage.Schedule
		plan      string
		next, due sql.NullTime
		run, note sql.NullString
	)
	err := r.Scan(&sc.ID, &sc.Version, &sc.Name, &plan, &sc.SavedBy, &sc.SavedAt, &next, &due, &run, &note)
	sc.Plan, sc.SavedAt, sc.NextAt = json.RawMessage(plan), sc.SavedAt.UTC(), timePtr(next)
	if due.Valid {
		sc.Last = &storage.ScheduleOutcome{Due: due.Time.UTC(), Run: run.String, Note: note.String}
	}
	return sc, err
}

func nullTime(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: t.UTC(), Valid: true}
}

func (s *Store) ListSchedules(ctx context.Context) ([]storage.Schedule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+scheduleColumns+` FROM `+s.t("schedules")+` ORDER BY name, schedule_id`)
	return all(rows, err, scanSchedule)
}

func (s *Store) GetSchedule(ctx context.Context, id string) (storage.Schedule, error) {
	sc, err := scanSchedule(s.db.QueryRowContext(ctx, `SELECT `+scheduleColumns+` FROM `+s.t("schedules")+` WHERE schedule_id=@id`, sql.Named("id", id)))
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Schedule{}, fmt.Errorf("schedule %s: %w", id, storage.ErrNotFound)
	}
	return sc, err
}

func (s *Store) CreateSchedule(ctx context.Context, sc storage.Schedule) (storage.Schedule, error) {
	_, err := s.db.ExecContext(ctx, `INSERT INTO `+s.t("schedules")+` (schedule_id, version, name, plan_json, saved_by, saved_at, next_at)
VALUES (@id, 1, @name, @plan, @by, SYSUTCDATETIME(), @next)`, sql.Named("id", sc.ID), sql.Named("name", sc.Name),
		sql.Named("plan", string(sc.Plan)), sql.Named("by", sc.SavedBy), sql.Named("next", nullTime(sc.NextAt)))
	if err != nil && isDuplicateKey(err) {
		return sc, fmt.Errorf("schedule %s: %w", sc.ID, storage.ErrExists)
	}
	if err != nil {
		return sc, err
	}
	return s.GetSchedule(ctx, sc.ID)
}

func (s *Store) UpdateSchedule(ctx context.Context, from int, sc storage.Schedule) (storage.Schedule, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE `+s.t("schedules")+` SET version=version+1, name=@name, plan_json=@plan, saved_by=@by,
       saved_at=SYSUTCDATETIME(), next_at=@next, claimed_until=NULL
 WHERE schedule_id=@id AND version=@from`, sql.Named("id", sc.ID), sql.Named("from", from), sql.Named("name", sc.Name),
		sql.Named("plan", string(sc.Plan)), sql.Named("by", sc.SavedBy), sql.Named("next", nullTime(sc.NextAt)))
	if err != nil {
		return sc, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return sc, err
	}
	got, err := s.GetSchedule(ctx, sc.ID)
	if err == nil && n == 0 {
		err = fmt.Errorf("schedule %s: %w", sc.ID, storage.ErrConflict)
	}
	return got, err
}

func (s *Store) DeleteSchedule(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM `+s.t("schedules")+` WHERE schedule_id=@id`, sql.Named("id", id))
	return changed(res, err, "schedule "+id)
}

func (s *Store) ClaimSchedule(ctx context.Context, id string, due time.Time, lease time.Duration) (bool, error) {
	// One statement: a DECLARE with a value would count as a row too.
	res, err := s.db.ExecContext(ctx, `UPDATE `+s.t("schedules")+` SET claimed_until=DATEADD(millisecond, @ms, SYSUTCDATETIME())
 WHERE schedule_id=@id AND next_at=@due AND next_at<=SYSUTCDATETIME() AND (claimed_until IS NULL OR claimed_until<=SYSUTCDATETIME())`,
		sql.Named("id", id), sql.Named("due", due.UTC()), ms(lease))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) ScheduleDone(ctx context.Context, id string, due time.Time, o storage.ScheduleOutcome) error {
	_, err := s.db.ExecContext(ctx, `UPDATE `+s.t("schedules")+` SET last_due=next_at, last_run=@run, last_note=@note, next_at=@next, claimed_until=NULL
 WHERE schedule_id=@id AND next_at=@due`, sql.Named("id", id), sql.Named("due", due.UTC()), sql.Named("run", nullable(o.Run)),
		sql.Named("note", nullable(o.Note)), sql.Named("next", nullTime(o.Next)))
	return err
}

// ---- messages ----

func (s *Store) ClaimNotice(ctx context.Context, key string, lease time.Duration) (won bool, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `DECLARE @now datetime2(7) = SYSUTCDATETIME(), @won bit = 0;
UPDATE `+s.t("notices")+` WITH (UPDLOCK, SERIALIZABLE) SET claimed_until=DATEADD(millisecond, @ms, @now), @won=1
 WHERE notice_key=@key AND sent_at IS NULL AND claimed_until<=@now;
IF @won = 0 AND NOT EXISTS (SELECT 1 FROM `+s.t("notices")+` WITH (UPDLOCK, SERIALIZABLE) WHERE notice_key=@key)
BEGIN
  DELETE FROM `+s.t("notices")+` WHERE claimed_until < DATEADD(day, -7, @now);
  INSERT INTO `+s.t("notices")+` (notice_key, claimed_until) VALUES (@key, DATEADD(millisecond, @ms, @now));
  SET @won = 1;
END;
SELECT @won;`, sql.Named("key", key), ms(lease)).Scan(&won)
	})
	return won, err
}

func (s *Store) NoticeSent(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE `+s.t("notices")+` SET sent_at=SYSUTCDATETIME() WHERE notice_key=@key AND sent_at IS NULL`, sql.Named("key", key))
	return err
}

// ---- agents and audit ----

func (s *Store) SaveAgent(ctx context.Context, a storage.Agent) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE `+s.t("agents")+` WITH (UPDLOCK, SERIALIZABLE) SET environment=@env, version=@ver, last_seen=SYSUTCDATETIME() WHERE name=@name;
IF @@ROWCOUNT = 0 INSERT INTO `+s.t("agents")+` (name, environment, version, last_seen) VALUES (@name, @env, @ver, SYSUTCDATETIME());`,
			sql.Named("name", a.Name), sql.Named("env", a.Environment), sql.Named("ver", a.Version))
		return err
	})
}

func (s *Store) ListAgents(ctx context.Context) ([]storage.Agent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, environment, version, last_seen FROM `+s.t("agents")+` ORDER BY name`)
	return all(rows, err, func(r scanner) (storage.Agent, error) {
		var a storage.Agent
		err := r.Scan(&a.Name, &a.Environment, &a.Version, &a.LastSeen)
		a.LastSeen = a.LastSeen.UTC()
		return a, err
	})
}

func sinceArg(p storage.Period) sql.NamedArg { return sql.Named("from", dt(p.From)) }

func untilArg(p storage.Period) sql.NamedArg {
	if p.To.IsZero() {
		p.To = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return sql.Named("to", dt(p.To))
}

func (s *Store) Audit(ctx context.Context, a storage.AuditEntry) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO `+s.t("audit_log")+` (at, user_name, action, object, detail)
VALUES (SYSUTCDATETIME(), @user, @action, @object, @detail)`, sql.Named("user", a.User), sql.Named("action", a.Action),
		sql.Named("object", a.Object), sql.Named("detail", nullable(a.Detail)))
	return err
}

func (s *Store) ListAudit(ctx context.Context, f storage.AuditFilter) ([]storage.AuditEntry, error) {
	if f.Limit <= 0 {
		f.Limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT TOP (@n) seq, at, user_name, action, object, detail FROM `+s.t("audit_log")+`
 WHERE (@before=0 OR seq<@before)
   AND (@user='' OR user_name=@user)
   AND (@action='' OR action=@action)
   AND (@about='' OR CHARINDEX(LOWER(@about), LOWER(object))>0 OR CHARINDEX(LOWER(@about), LOWER(detail))>0)
   AND at>=@from AND at<@to
 ORDER BY seq DESC`, sql.Named("n", f.Limit), sql.Named("before", f.Before), sql.Named("user", f.User), sql.Named("action", f.Action),
		sql.Named("about", f.About), sinceArg(f.Period), untilArg(f.Period))
	return all(rows, err, func(r scanner) (storage.AuditEntry, error) {
		var a storage.AuditEntry
		var detail sql.NullString
		err := r.Scan(&a.Seq, &a.At, &a.User, &a.Action, &a.Object, &detail)
		a.At, a.Detail = a.At.UTC(), detail.String
		return a, err
	})
}
