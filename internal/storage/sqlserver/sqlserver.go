// Package sqlserver is the SQL Server storage provider. Every chaosctl that
// points at the same database shares run records, reports and target locks, so
// two Jenkins agents can never hit the same target at once, and any machine can
// clean up a run whose process died elsewhere.
//
// Configuration (chaosctl.yaml):
//
//	storage:
//	  provider: sqlserver
//	  dsnEnv: CHAOSCTL_SQLSERVER_DSN   # e.g. sqlserver://chaos:***@db01:1433?database=chaos
//	  options:
//	    schema: chaos                  # default "chaos"
//
// The database must exist. The schema and tables are created on first use
// (versioned migrations, see migrations.go) if the login may do that. If not, an
// administrator runs `chaosctl storage setup` first; the login itself needs only
// SELECT, INSERT, UPDATE and DELETE.
package sqlserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/golang-sql/civil"
	mssql "github.com/microsoft/go-mssqldb"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

func init() {
	storage.Register("sqlserver", func(ctx context.Context, p storage.OpenParams) (storage.Store, error) {
		if p.DSN == "" {
			return nil, errors.New("no connection string (set storage.dsnEnv and that environment variable)")
		}
		return Open(ctx, p.DSN, p.Options["schema"])
	})
	storage.RegisterScript("sqlserver", func(options map[string]string) (string, error) { return Script(options["schema"]) })
}

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// Store is a SQL Server-backed storage.Store.
type Store struct {
	db     *sql.DB
	schema string
	desc   string
	// Warnf reports rows that ListRuns had to skip (default: stderr).
	Warnf func(format string, a ...any)
}

// Open connects, checks the connection and applies pending migrations.
func Open(ctx context.Context, dsn, schema string) (*Store, error) {
	schema, err := checkSchema(schema)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlserver", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetConnMaxIdleTime(time.Minute)
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := db.PingContext(pctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect: %w", err)
	}
	s := &Store{db: db, schema: schema, desc: describe(dsn, schema),
		Warnf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, "warning: "+f+"\n", a...) }}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func checkSchema(name string) (string, error) {
	if name == "" {
		return "chaos", nil
	}
	if !identifier.MatchString(name) {
		return "", fmt.Errorf("invalid schema name %q", name)
	}
	return name, nil
}

// describe names the store without the password.
func describe(dsn, schema string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return "sqlserver:" + schema
	}
	db := u.Query().Get("database")
	return fmt.Sprintf("sqlserver:%s/%s.%s", u.Host, db, schema)
}

func (s *Store) Describe() string { return s.desc }
func (s *Store) Close() error     { return s.db.Close() }

// t returns a schema-qualified table name. The schema was validated in Open.
func (s *Store) t(name string) string { return "[" + s.schema + "].[" + name + "]" }

// ---- runs ----

// SaveRun retries when SQL Server picks it as a deadlock victim (1205): the
// whole transaction was rolled back, so running it again is safe.
func (s *Store) SaveRun(ctx context.Context, r *rollback.Record) error {
	return s.inTx(ctx, func(tx *sql.Tx) error { return s.saveRun(ctx, tx, r) })
}

// inTx runs fn in a transaction and commits it. fn may run again after a deadlock.
func (s *Store) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return again(func() error { return s.inTxOnce(ctx, fn) })
}

// again repeats what SQL Server ended to solve a deadlock.
func again(fn func() error) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = fn(); err == nil || !isDeadlock(err) {
			return err
		}
		time.Sleep(time.Duration(20*(attempt+1)) * time.Millisecond)
	}
	return err
}

func (s *Store) inTxOnce(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Now is the database's clock.
func (s *Store) Now(ctx context.Context) (time.Time, error) { return now(ctx, s.db) }

type rowQuerier interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func now(ctx context.Context, q rowQuerier) (time.Time, error) {
	var t time.Time
	err := q.QueryRowContext(ctx, `SELECT SYSUTCDATETIME()`).Scan(&t)
	return t.UTC(), err
}

func (s *Store) saveRun(ctx context.Context, tx *sql.Tx, r *rollback.Record) error {
	var err error
	if r.UpdatedAt, err = now(ctx, tx); err != nil {
		return err
	}
	target, err := json.Marshal(r.Target)
	if err != nil {
		return err
	}
	var params sql.NullString
	if r.Params != nil {
		b, err := json.Marshal(r.Params)
		if err != nil {
			return err
		}
		params = sql.NullString{String: string(b), Valid: true}
	}
	// Upsert under a key-range lock, so two concurrent first saves of one run
	// cannot both insert.
	_, err = tx.ExecContext(ctx, `
UPDATE `+s.t("runs")+` WITH (UPDLOCK, SERIALIZABLE)
   SET idempotency_key=@key, experiment=@exp, version=@ver, environment=@env, fault=@fault,
       status=@status, final=@final, exit_code=@exit, reason=@reason, report_path=@report,
       pid=@pid, kube_context=@kctx, target_json=@target, params_json=@params,
       created_at=@created, updated_at=@updated
 WHERE run_id=@id;
IF @@ROWCOUNT = 0
  INSERT INTO `+s.t("runs")+` (run_id, idempotency_key, experiment, version, environment, fault, status, final,
         exit_code, reason, report_path, pid, kube_context, target_json, params_json, created_at, updated_at)
  VALUES (@id, @key, @exp, @ver, @env, @fault, @status, @final, @exit, @reason, @report, @pid, @kctx,
          @target, @params, @created, @updated);`,
		sql.Named("id", r.RunID), sql.Named("key", nullable(r.IdempotencyKey)),
		sql.Named("exp", r.Experiment), sql.Named("ver", r.Version), sql.Named("env", r.Environment),
		sql.Named("fault", r.Fault), sql.Named("status", r.Status), sql.Named("final", r.Final),
		sql.Named("exit", r.ExitCode), sql.Named("reason", nullable(r.Reason)),
		sql.Named("report", nullable(r.ReportPath)), sql.Named("pid", r.PID),
		sql.Named("kctx", nullable(r.KubeContext)), sql.Named("target", string(target)),
		sql.Named("params", params), sql.Named("created", dt(r.CreatedAt)), sql.Named("updated", dt(r.UpdatedAt)))
	if err != nil {
		return fmt.Errorf("save run %s: %w", r.RunID, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+s.t("run_items")+` WHERE run_id=@id`, sql.Named("id", r.RunID)); err != nil {
		return fmt.Errorf("save run %s items: %w", r.RunID, err)
	}
	for _, it := range r.Items {
		tj, err := json.Marshal(it.Target)
		if err != nil {
			return err
		}
		var undo sql.NullString
		if it.Undo != nil {
			b, err := json.Marshal(it.Undo)
			if err != nil {
				return err
			}
			undo = sql.NullString{String: string(b), Valid: true}
		}
		_, err = tx.ExecContext(ctx, `
INSERT INTO `+s.t("run_items")+` (run_id, seq, plugin, target_json, undo_json, state, attempts, last_error, updated_at)
VALUES (@id, @seq, @plugin, @target, @undo, @state, @attempts, @err, @updated)`,
			sql.Named("id", r.RunID), sql.Named("seq", it.Seq), sql.Named("plugin", it.Plugin),
			sql.Named("target", string(tj)), sql.Named("undo", undo), sql.Named("state", string(it.State)),
			sql.Named("attempts", it.Attempts), sql.Named("err", nullable(it.LastError)),
			sql.Named("updated", dt(it.UpdatedAt)))
		if err != nil {
			return fmt.Errorf("save run %s item %d: %w", r.RunID, it.Seq, err)
		}
	}
	return nil
}

const runColumns = `run_id, idempotency_key, experiment, version, environment, fault, status, final, exit_code,
       reason, report_path, pid, kube_context, target_json, params_json, created_at, updated_at`

func (s *Store) LoadRun(ctx context.Context, id string) (*rollback.Record, error) {
	runs, err := s.queryRuns(ctx, `SELECT `+runColumns+` FROM `+s.t("runs")+` WHERE run_id=@id`, sql.Named("id", id))
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, fmt.Errorf("run %s: %w", id, storage.ErrNotFound)
	}
	return runs[0], nil
}

func (s *Store) ListRuns(ctx context.Context, f storage.RunFilter) ([]*rollback.Record, error) {
	if f.Limit <= 0 {
		f.Limit = math.MaxInt32
	}
	if f.Before != "" {
		if _, err := s.LoadRun(ctx, f.Before); err != nil {
			return nil, err
		}
	}
	// One damaged row must not block every other run: `runs` and
	// `cleanup --all` go through here. A direct LoadRun still reports it.
	q := `SELECT TOP (@n) ` + runColumns + ` FROM ` + s.t("runs") + ` r
 WHERE (@before='' OR EXISTS (SELECT 1 FROM ` + s.t("runs") + ` b WHERE b.run_id=@before
        AND (r.created_at<b.created_at OR r.created_at=b.created_at AND r.run_id>b.run_id)))
   AND (@open=0 OR ` + s.needsCleanup() + `)
 ORDER BY created_at DESC, run_id`
	for n := f.Limit; ; {
		runs, bad, err := s.query(ctx, true, q, sql.Named("n", n), sql.Named("before", f.Before), sql.Named("open", f.NeedsCleanup))
		if err != nil || len(runs) >= f.Limit || len(runs)+bad < n {
			return runs[:min(len(runs), f.Limit)], err
		}
		n = f.Limit + bad // or a short page would look like the last one
	}
}

// needsCleanup is rollback.Record.NeedsCleanup for the row r of runs.
func (s *Store) needsCleanup() string {
	return `(r.final=0 OR r.exit_code=4 OR EXISTS (SELECT 1 FROM ` + s.t("run_items") + ` i WHERE i.run_id=r.run_id AND i.state<>'rolled-back'))`
}

// old finds the runs that Prune may remove. A run of the server is in the queue
// as well, and both must have ended.
func (s *Store) old() string {
	return `SELECT x.run_id FROM (SELECT run_id FROM ` + s.t("runs") + ` UNION SELECT run_id FROM ` + s.t("run_queue") + ` UNION SELECT run_id FROM ` + s.t("run_reports") + `) x
  LEFT JOIN ` + s.t("runs") + ` r ON r.run_id=x.run_id
  LEFT JOIN ` + s.t("run_queue") + ` q ON q.run_id=x.run_id
  LEFT JOIN ` + s.t("run_reports") + ` p ON p.run_id=x.run_id
 WHERE (r.run_id IS NULL OR r.updated_at<@before AND NOT ` + s.needsCleanup() + `)
   AND (q.run_id IS NULL OR q.finished_at<@before AND q.state='Done' AND q.exit_code<>4)
   AND (p.run_id IS NULL OR p.saved_at<@before)`
}

func (s *Store) Prune(ctx context.Context, before time.Time, dryRun bool) (int, error) {
	// First which runs, then a few at a time: one transaction for thousands of
	// them would lock the tables, and every agent would wait.
	var ids []string
	err := again(func() error {
		rows, err := s.db.QueryContext(ctx, s.old(), sql.Named("before", dt(before)))
		ids, err = all(rows, err, func(r scanner) (id string, err error) { return id, r.Scan(&id) })
		return err
	})
	if err != nil || dryRun {
		return len(ids), err
	}
	n := 0
	for some := range slices.Chunk(ids, 100) {
		b, err := json.Marshal(some)
		if err != nil {
			return n, err
		}
		var gone int
		if err := s.inTx(ctx, func(tx *sql.Tx) error { // run_items go with their run
			return tx.QueryRowContext(ctx, `SET NOCOUNT ON; DECLARE @p TABLE (run_id nvarchar(64) PRIMARY KEY);
INSERT @p `+s.old()+` AND x.run_id IN (SELECT value FROM OPENJSON(@ids));
DELETE t FROM `+s.t("run_queue")+` t JOIN @p p ON p.run_id=t.run_id;
DELETE t FROM `+s.t("runs")+` t JOIN @p p ON p.run_id=t.run_id;
DELETE t FROM `+s.t("run_reports")+` t JOIN @p p ON p.run_id=t.run_id;
DELETE t FROM `+s.t("run_events")+` t JOIN @p p ON p.run_id=t.run_id;
SELECT COUNT(*) FROM @p;`, sql.Named("before", dt(before)), sql.Named("ids", string(b))).Scan(&gone)
		}); err != nil {
			return n, err
		}
		n += gone
	}
	return n, nil
}

func (s *Store) FindRunByKey(ctx context.Context, key string) (*rollback.Record, error) {
	if key == "" {
		return nil, nil
	}
	runs, err := s.queryRuns(ctx, `SELECT TOP (1) `+runColumns+` FROM `+s.t("runs")+`
 WHERE idempotency_key=@key ORDER BY created_at DESC`, sql.Named("key", key))
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	return runs[0], nil
}

// queryRuns loads runs, then all their items in one more query.
func (s *Store) queryRuns(ctx context.Context, q string, args ...any) ([]*rollback.Record, error) {
	runs, _, err := s.query(ctx, false, q, args...)
	return runs, err
}

// query with skipBad leaves out the runs that can't be read, and says how many.
func (s *Store) query(ctx context.Context, skipBad bool, q string, args ...any) ([]*rollback.Record, int, error) {
	bad := map[string]bool{}
	// damaged handles a row whose JSON does not decode: an error, or with
	// skipBad a warning and the run left out of the result.
	damaged := func(runID string, err error) error {
		if !skipBad {
			return err
		}
		if !bad[runID] && s.Warnf != nil {
			s.Warnf("skipping run %s in %s: %v", runID, s.desc, err)
		}
		bad[runID] = true
		return nil
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	var out []*rollback.Record
	byID := map[string]*rollback.Record{}
	for rows.Next() {
		var (
			r                                rollback.Record
			key, reason, report, kctx, param sql.NullString
			target                           string
		)
		if err := rows.Scan(&r.RunID, &key, &r.Experiment, &r.Version, &r.Environment, &r.Fault, &r.Status,
			&r.Final, &r.ExitCode, &reason, &report, &r.PID, &kctx, &target, &param, &r.CreatedAt, &r.UpdatedAt); err != nil {
			rows.Close()
			return nil, 0, err
		}
		r.IdempotencyKey, r.Reason, r.ReportPath, r.KubeContext = key.String, reason.String, report.String, kctx.String
		if err := json.Unmarshal([]byte(target), &r.Target); err != nil {
			if err := damaged(r.RunID, fmt.Errorf("run %s: target: %w", r.RunID, err)); err != nil {
				rows.Close()
				return nil, 0, err
			}
		}
		if param.Valid {
			if err := json.Unmarshal([]byte(param.String), &r.Params); err != nil {
				if err := damaged(r.RunID, fmt.Errorf("run %s: params: %w", r.RunID, err)); err != nil {
					rows.Close()
					return nil, 0, err
				}
			}
		}
		r.CreatedAt, r.UpdatedAt = r.CreatedAt.UTC(), r.UpdatedAt.UTC()
		out = append(out, &r)
		byID[r.RunID] = &r
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil { // half a list must not pass for a whole one
		return nil, 0, err
	}
	if len(out) == 0 {
		return out, 0, nil
	}
	itemQ := `SELECT run_id, seq, plugin, target_json, undo_json, state, attempts, last_error, updated_at
  FROM ` + s.t("run_items")
	ids, err := json.Marshal(slices.Collect(maps.Keys(byID)))
	if err != nil {
		return nil, 0, err
	}
	irows, err := s.db.QueryContext(ctx, itemQ+` WHERE run_id IN (SELECT value FROM OPENJSON(@ids)) ORDER BY run_id, seq`, sql.Named("ids", string(ids)))
	if err != nil {
		return nil, 0, err
	}
	defer irows.Close()
	for irows.Next() {
		var (
			runID, target string
			undo, lastErr sql.NullString
			state         string
			it            rollback.Item
		)
		if err := irows.Scan(&runID, &it.Seq, &it.Plugin, &target, &undo, &state, &it.Attempts, &lastErr, &it.UpdatedAt); err != nil {
			return nil, 0, err
		}
		r := byID[runID]
		if r == nil {
			continue
		}
		it.State, it.LastError, it.UpdatedAt = rollback.ItemState(state), lastErr.String, it.UpdatedAt.UTC()
		if err := json.Unmarshal([]byte(target), &it.Target); err != nil {
			if err := damaged(runID, fmt.Errorf("run %s item %d: %w", runID, it.Seq, err)); err != nil {
				return nil, 0, err
			}
			continue
		}
		if undo.Valid {
			var u plugins.Undo
			if err := json.Unmarshal([]byte(undo.String), &u); err != nil {
				if err := damaged(runID, fmt.Errorf("run %s item %d undo: %w", runID, it.Seq, err)); err != nil {
					return nil, 0, err
				}
				continue
			}
			it.Undo = u
		}
		r.Items = append(r.Items, it)
	}
	if err := irows.Err(); err != nil {
		return nil, 0, err
	}
	if len(bad) == 0 {
		return out, 0, nil
	}
	kept := out[:0]
	for _, r := range out {
		if !bad[r.RunID] {
			kept = append(kept, r)
		}
	}
	return kept, len(bad), nil
}

// ---- reports ----

func (s *Store) SaveReport(ctx context.Context, id string, report []byte) error {
	_, err := s.db.ExecContext(ctx, `
BEGIN TRAN;
UPDATE `+s.t("run_reports")+` WITH (UPDLOCK, SERIALIZABLE) SET report_json=@r, saved_at=@at WHERE run_id=@id;
IF @@ROWCOUNT = 0 INSERT INTO `+s.t("run_reports")+` (run_id, report_json, saved_at) VALUES (@id, @r, @at);
COMMIT;`, sql.Named("id", id), sql.Named("r", string(report)), sql.Named("at", dt(time.Now())))
	return err
}

func (s *Store) LoadReport(ctx context.Context, id string) ([]byte, error) {
	var r string
	err := s.db.QueryRowContext(ctx, `SELECT report_json FROM `+s.t("run_reports")+` WHERE run_id=@id`, sql.Named("id", id)).Scan(&r)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("report %s: %w", id, storage.ErrNotFound)
	}
	return []byte(r), err
}

// ---- locks ----

// keyHash is the primary key of a lock: lock keys (environment/kind/namespace/
// selector) can be longer than an index key may be, so they are stored in full
// but indexed by their SHA-256.
func keyHash(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

func (s *Store) TryLock(ctx context.Context, key, runID string, ttl time.Duration) (storage.Lock, bool, error) {
	want := storage.Lock{Key: key, RunID: runID}
	for attempt := 0; attempt < 3; attempt++ {
		err := s.db.QueryRowContext(ctx, `INSERT INTO `+s.t("target_locks")+` (key_hash, lock_key, run_id, acquired_at, expires_at)
OUTPUT inserted.acquired_at, inserted.expires_at
VALUES (@h, @k, @r, SYSUTCDATETIME(), DATEADD(millisecond, @ttl, SYSUTCDATETIME()))`, sql.Named("h", keyHash(key)), sql.Named("k", key), sql.Named("r", runID),
			sql.Named("ttl", ttl.Milliseconds())).Scan(&want.AcquiredAt, &want.ExpiresAt)
		if err == nil {
			want.AcquiredAt, want.ExpiresAt = want.AcquiredAt.UTC(), want.ExpiresAt.UTC()
			return want, true, nil
		}
		if !isDuplicateKey(err) {
			return storage.Lock{}, false, err
		}
		held, found, err := s.getLock(ctx, key)
		if err != nil {
			return storage.Lock{}, false, err
		}
		if found {
			return held, held.RunID == runID, nil
		}
		// Released between our insert and our read: try again.
	}
	return storage.Lock{}, false, fmt.Errorf("lock %s: contended, try again", key)
}

func (s *Store) getLock(ctx context.Context, key string) (storage.Lock, bool, error) {
	l := storage.Lock{Key: key}
	err := s.db.QueryRowContext(ctx, `SELECT run_id, acquired_at, expires_at FROM `+s.t("target_locks")+` WHERE key_hash=@h`,
		sql.Named("h", keyHash(key))).Scan(&l.RunID, &l.AcquiredAt, &l.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Lock{}, false, nil
	}
	l.AcquiredAt, l.ExpiresAt = l.AcquiredAt.UTC(), l.ExpiresAt.UTC()
	return l, err == nil, err
}

func (s *Store) TakeOverLock(ctx context.Context, key, from, to string, ttl time.Duration) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE `+s.t("target_locks")+`
   SET run_id=@to, acquired_at=SYSUTCDATETIME(), expires_at=DATEADD(millisecond, @ttl, SYSUTCDATETIME())
 WHERE key_hash=@h AND run_id=@from`, sql.Named("to", to), sql.Named("ttl", ttl.Milliseconds()),
		sql.Named("h", keyHash(key)), sql.Named("from", from))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) ReleaseLock(ctx context.Context, key, runID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM `+s.t("target_locks")+` WHERE key_hash=@h AND run_id=@r`,
		sql.Named("h", keyHash(key)), sql.Named("r", runID))
	return err
}

func (s *Store) ReleaseLocksHeldBy(ctx context.Context, runID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `DELETE FROM `+s.t("target_locks")+` OUTPUT deleted.lock_key WHERE run_id=@r`,
		sql.Named("r", runID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// ---- helpers ----

// dt sends times as UTC datetime2 values (civil.DateTime is the driver's
// datetime2 type; a plain time.Time would be sent as datetimeoffset and
// mssql.DateTime1 as the legacy 3.33ms-precision datetime). All columns hold UTC.
func dt(t time.Time) civil.DateTime {
	return civil.DateTimeOf(t.UTC())
}

func nullable(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func isDeadlock(err error) bool {
	var e mssql.Error
	return errors.As(err, &e) && e.Number == 1205
}

// isDuplicateKey reports a primary-key (2627) or unique-index (2601) violation.
func isDuplicateKey(err error) bool {
	var e mssql.Error
	if errors.As(err, &e) {
		return e.Number == 2627 || e.Number == 2601
	}
	return strings.Contains(err.Error(), "duplicate key")
}

// isForeignKey: a row that is still referred to, or refers to nothing.
func isForeignKey(err error) bool {
	var e mssql.Error
	return errors.As(err, &e) && e.Number == 547
}
