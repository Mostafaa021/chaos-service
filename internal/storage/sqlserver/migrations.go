package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
)

// migrations are applied in order, once each, and recorded in schema_version.
// Never edit a released migration: add a new one. "{s}" is the schema name.
//
// A new one only adds things, because the version before it may still be running.
// It is one batch: Script prints the same text for administrators.
var migrations = []string{
	// 1: runs, their items, reports and target locks.
	`
CREATE TABLE {s}.[runs] (
    run_id          nvarchar(64)   NOT NULL CONSTRAINT pk_runs PRIMARY KEY,
    idempotency_key nvarchar(256)  NULL,
    experiment      nvarchar(256)  NOT NULL,
    version         nvarchar(64)   NOT NULL,
    environment     nvarchar(128)  NOT NULL,
    fault           nvarchar(128)  NOT NULL,
    status          nvarchar(64)   NOT NULL,
    final           bit            NOT NULL,
    exit_code       int            NOT NULL,
    reason          nvarchar(max)  NULL,
    report_path     nvarchar(1024) NULL,
    pid             int            NOT NULL,
    kube_context    nvarchar(256)  NULL,
    target_json     nvarchar(max)  NOT NULL,
    params_json     nvarchar(max)  NULL,
    created_at      datetime2(7)   NOT NULL,
    updated_at      datetime2(7)   NOT NULL
);
CREATE INDEX ix_runs_created_at ON {s}.[runs] (created_at DESC);
CREATE INDEX ix_runs_idempotency_key ON {s}.[runs] (idempotency_key, created_at DESC) WHERE idempotency_key IS NOT NULL;

CREATE TABLE {s}.[run_items] (
    run_id      nvarchar(64)  NOT NULL CONSTRAINT fk_run_items_runs REFERENCES {s}.[runs] (run_id) ON DELETE CASCADE,
    seq         int           NOT NULL,
    plugin      nvarchar(128) NOT NULL,
    target_json nvarchar(max) NOT NULL,
    undo_json   nvarchar(max) NULL,
    state       nvarchar(32)  NOT NULL,
    attempts    int           NOT NULL,
    last_error  nvarchar(max) NULL,
    updated_at  datetime2(7)  NOT NULL,
    CONSTRAINT pk_run_items PRIMARY KEY (run_id, seq)
);

-- No foreign key to runs: a run rejected at admission has a report but no record.
CREATE TABLE {s}.[run_reports] (
    run_id      nvarchar(64)  NOT NULL CONSTRAINT pk_run_reports PRIMARY KEY,
    report_json nvarchar(max) NOT NULL,
    saved_at    datetime2(7)  NOT NULL
);

CREATE TABLE {s}.[target_locks] (
    key_hash    char(64)      NOT NULL CONSTRAINT pk_target_locks PRIMARY KEY,
    lock_key    nvarchar(max) NOT NULL,
    run_id      nvarchar(64)  NOT NULL,
    acquired_at datetime2(7)  NOT NULL,
    expires_at  datetime2(7)  NOT NULL
);
CREATE INDEX ix_target_locks_run_id ON {s}.[target_locks] (run_id);
`,

	// 2: the chaos server (storage.ControlStore): accounts, saved experiments,
	// the run queue with its leases, live events, the kill switch, audit.
	`
CREATE TABLE {s}.[users] (
    name          nvarchar(64)  NOT NULL CONSTRAINT pk_users PRIMARY KEY,
    role          nvarchar(32)  NOT NULL,
    password_hash nvarchar(256) NOT NULL,
    disabled      bit           NOT NULL,
    created_at    datetime2(7)  NOT NULL
);

CREATE TABLE {s}.[sessions] (
    token_hash char(64)     NOT NULL CONSTRAINT pk_sessions PRIMARY KEY,
    user_name  nvarchar(64) NOT NULL CONSTRAINT fk_sessions_users REFERENCES {s}.[users] (name) ON DELETE CASCADE,
    expires_at datetime2(7) NOT NULL
);
CREATE INDEX ix_sessions_user ON {s}.[sessions] (user_name);
CREATE INDEX ix_sessions_expires ON {s}.[sessions] (expires_at);

CREATE TABLE {s}.[experiments] (
    id       nvarchar(64) NOT NULL CONSTRAINT pk_experiments PRIMARY KEY,
    latest   int          NOT NULL,
    archived bit          NOT NULL
);

CREATE TABLE {s}.[experiment_versions] (
    id          nvarchar(64)  NOT NULL CONSTRAINT fk_experiment_versions REFERENCES {s}.[experiments] (id),
    version     int           NOT NULL,
    name        nvarchar(256) NOT NULL,
    team        nvarchar(256) NOT NULL,
    environment nvarchar(128) NOT NULL,
    fault       nvarchar(128) NOT NULL,
    document    nvarchar(max) NOT NULL,
    updated_by  nvarchar(64)  NOT NULL,
    updated_at  datetime2(7)  NOT NULL,
    CONSTRAINT pk_experiment_versions PRIMARY KEY (id, version)
);

CREATE TABLE {s}.[run_queue] (
    seq                bigint IDENTITY NOT NULL CONSTRAINT pk_run_queue PRIMARY KEY,
    run_id             nvarchar(64)  NOT NULL CONSTRAINT uq_run_queue_run_id UNIQUE,
    kind               nvarchar(16)  NOT NULL,
    state              nvarchar(32)  NOT NULL,
    status             nvarchar(64)  NOT NULL,
    reason             nvarchar(max) NULL,
    exit_code          int           NOT NULL,
    experiment_id      nvarchar(64)  NULL,
    experiment_version int           NOT NULL,
    name               nvarchar(256) NOT NULL,
    environment        nvarchar(128) NOT NULL,
    fault              nvarchar(128) NOT NULL,
    document           nvarchar(max) NOT NULL,
    target_key         nvarchar(max) NULL,
    idempotency_key    nvarchar(256) NULL,
    seed               bigint        NOT NULL,
    requested_by       nvarchar(64)  NOT NULL,
    owner              nvarchar(256) NULL,
    token              bigint        NOT NULL,
    lease_until        datetime2(7)  NULL,
    abort_requested    bit           NOT NULL,
    abort_reason       nvarchar(max) NULL,
    created_at         datetime2(7)  NOT NULL,
    started_at         datetime2(7)  NULL,
    finished_at        datetime2(7)  NULL
);
CREATE UNIQUE INDEX uq_run_queue_key ON {s}.[run_queue] (idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX ix_run_queue_state ON {s}.[run_queue] (state, environment, kind, seq);

CREATE TABLE {s}.[run_events] (
    run_id nvarchar(64)  NOT NULL,
    seq    bigint        NOT NULL,
    data   nvarchar(max) NOT NULL,
    CONSTRAINT pk_run_events PRIMARY KEY (run_id, seq)
);

-- Always exactly one row: every new run locks it, so none slips past the switch.
CREATE TABLE {s}.[kill_switch] (
    id         int           NOT NULL CONSTRAINT pk_kill_switch PRIMARY KEY CONSTRAINT ck_kill_switch CHECK (id = 1),
    is_on      bit           NOT NULL,
    pressed_by nvarchar(64)  NULL,
    reason     nvarchar(max) NULL,
    pressed_at datetime2(7)  NULL
);
INSERT INTO {s}.[kill_switch] (id, is_on) VALUES (1, 0);

CREATE TABLE {s}.[agents] (
    name        nvarchar(256) NOT NULL CONSTRAINT pk_agents PRIMARY KEY,
    environment nvarchar(128) NOT NULL,
    version     nvarchar(64)  NOT NULL,
    last_seen   datetime2(7)  NOT NULL
);

CREATE TABLE {s}.[audit_log] (
    seq       bigint IDENTITY NOT NULL CONSTRAINT pk_audit_log PRIMARY KEY,
    at        datetime2(7)  NOT NULL,
    user_name nvarchar(64)  NOT NULL,
    action    nvarchar(64)  NOT NULL,
    object    nvarchar(256) NOT NULL,
    detail    nvarchar(max) NULL
);
`,

	// 3: the limits of extra traffic that administrators set in the app.
	`
CREATE TABLE {s}.[traffic_limits] (
    environment    nvarchar(128) NOT NULL CONSTRAINT pk_traffic_limits PRIMARY KEY,
    version        int           NOT NULL,
    max_rate       int           NOT NULL,
    previous_rate  int           NOT NULL,
    updated_by     nvarchar(64)  NOT NULL,
    updated_at     datetime2(7)  NOT NULL
);
`,

	// 4: teams, the services they own, and runs that wait for their approval.
	`
CREATE TABLE {s}.[teams] (
    name nvarchar(64) NOT NULL CONSTRAINT pk_teams PRIMARY KEY
);

CREATE TABLE {s}.[service_owners] (
    environment nvarchar(128) NOT NULL,
    service     nvarchar(128) NOT NULL,
    team        nvarchar(64)  NOT NULL CONSTRAINT fk_service_owners_teams REFERENCES {s}.[teams] (name),
    CONSTRAINT pk_service_owners PRIMARY KEY (environment, service)
);

ALTER TABLE {s}.[users] ADD team nvarchar(64) NULL CONSTRAINT fk_users_teams REFERENCES {s}.[teams] (name);

-- approvals: JSON, the teams that were asked and their answers.
-- approved_at: when the last one approved; the wait for a turn starts then.
ALTER TABLE {s}.[run_queue] ADD approvals nvarchar(max) NULL, approved_at datetime2(7) NULL;
`,

	// 5: which messages to people were sent, so that every one is sent once.
	`
CREATE TABLE {s}.[notices] (
    notice_key    nvarchar(200) NOT NULL CONSTRAINT pk_notices PRIMARY KEY,
    claimed_until datetime2(7)  NOT NULL, -- a server is sending it, or tries again after it
    sent_at       datetime2(7)  NULL
);
CREATE INDEX ix_run_queue_finished ON {s}.[run_queue] (finished_at);
`,

	// 6: a small copy of what the list of results filters by. The runs themselves
	// hold whole documents, and are never deleted.
	`
CREATE INDEX ix_run_queue_results ON {s}.[run_queue] (seq)
  INCLUDE (kind, state, status, exit_code, experiment_id, name, environment, requested_by, created_at, finished_at);
`,

	// 7: the safety rules that administrators set in the app. rules is JSON.
	`
CREATE TABLE {s}.[environment_rules] (
    environment nvarchar(128) NOT NULL CONSTRAINT pk_environment_rules PRIMARY KEY,
    version     int           NOT NULL,
    rules       nvarchar(max) NOT NULL,
    updated_by  nvarchar(64)  NOT NULL,
    updated_at  datetime2(7)  NOT NULL
);
`,

	// 8: schedules. claimed_until: a server is starting the run that is due.
	`
CREATE TABLE {s}.[schedules] (
    schedule_id   nvarchar(64)  NOT NULL CONSTRAINT pk_schedules PRIMARY KEY,
    version       int           NOT NULL,
    name          nvarchar(256) NOT NULL,
    plan_json     nvarchar(max) NOT NULL,
    saved_by      nvarchar(64)  NOT NULL,
    saved_at      datetime2(7)  NOT NULL,
    next_at       datetime2(7)  NULL,
    claimed_until datetime2(7)  NULL,
    last_due      datetime2(7)  NULL,
    last_run      nvarchar(64)  NULL,
    last_note     nvarchar(max) NULL
);
ALTER TABLE {s}.[run_queue] ADD schedule_name nvarchar(256) NULL;
`,

	// 9: the page of the build that started a run.
	`
ALTER TABLE {s}.[run_queue] ADD build_url nvarchar(1000) NULL;
`,
}

// migrate applies pending migrations. A login that may only read and write rows
// is enough as long as there are none.
func (s *Store) migrate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	has, err := s.version(ctx, s.db)
	if err != nil {
		if isNumber(err, 229) { // SELECT denied
			return fmt.Errorf("the login has no rights on the schema %s; it needs SELECT, INSERT, UPDATE and DELETE there: %w", s.schema, err)
		}
		return err
	}
	if has == len(migrations) {
		return nil
	}
	if err := s.applyMigrations(ctx); isNumber(err, noRights...) {
		return fmt.Errorf("the tables in the schema %s are at version %d and this chaosctl needs %d, but its login may not change them. An administrator must run `chaosctl storage setup` first (%w)", s.schema, has, len(migrations), err)
	} else if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}

// 262 and 15247 CREATE denied, 2760 no right on the schema, 229 on a table; 1088 and 4902
// also mean "no such table", which can't be: the migration before made it.
var noRights = []int32{262, 15247, 2760, 229, 1088, 4902}

// isNumber also looks at the errors before the last one: some statements end
// with one that only says that they failed.
func isNumber(err error, numbers ...int32) bool {
	var e mssql.Error
	return errors.As(err, &e) && (slices.Contains(numbers, e.Number) ||
		slices.ContainsFunc(e.All, func(e mssql.Error) bool { return slices.Contains(numbers, e.Number) }))
}

// version returns how many migrations the database has.
func (s *Store) version(ctx context.Context, q rowQuerier) (int, error) {
	var v int
	err := q.QueryRowContext(ctx, `SELECT ISNULL(MAX(version), 0) FROM `+s.t("schema_version")).Scan(&v)
	if isNumber(err, 208) { // no such table
		return 0, nil
	}
	if err == nil && v > len(migrations) {
		return 0, fmt.Errorf("database schema is version %d but this chaosctl only knows %d: upgrade chaosctl", v, len(migrations))
	}
	return v, err
}

const createVersions = `IF OBJECT_ID(N'{s}.[schema_version]', 'U') IS NULL
  CREATE TABLE {s}.[schema_version] (version int NOT NULL CONSTRAINT pk_schema_version PRIMARY KEY, applied_at datetime2(3) NOT NULL);`

// applyMigrations takes an application lock, because two agents may start at
// once on an empty database.
func (s *Store) applyMigrations(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var rc int
	if err := tx.QueryRowContext(ctx, `DECLARE @rc int;
EXEC @rc = sp_getapplock @Resource = @res, @LockMode = 'Exclusive', @LockOwner = 'Transaction', @LockTimeout = 60000;
SELECT @rc;`, sql.Named("res", migrationLock+s.schema)).Scan(&rc); err != nil {
		return err
	}
	if rc < 0 {
		return fmt.Errorf("could not get the migration lock (sp_getapplock returned %d)", rc)
	}
	q := "[" + s.schema + "]"
	if _, err := tx.ExecContext(ctx, `IF SCHEMA_ID(@name) IS NULL EXEC(N'CREATE SCHEMA `+q+`');`, sql.Named("name", s.schema)); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, strings.ReplaceAll(createVersions, "{s}", q)); err != nil {
		return fmt.Errorf("create schema_version: %w", err)
	}
	current, err := s.version(ctx, tx)
	if err != nil {
		return err
	}
	for v := current + 1; v <= len(migrations); v++ {
		if _, err := tx.ExecContext(ctx, strings.ReplaceAll(migrations[v-1], "{s}", q)); err != nil {
			return fmt.Errorf("migration %d: %w", v, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+q+`.[schema_version] (version, applied_at) VALUES (@v, SYSUTCDATETIME())`, sql.Named("v", v)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const migrationLock = "chaosctl-migrate-"

// Script is what applyMigrations does, for administrators who only run SQL that
// they have read. It can run again, and on a database of any earlier version.
func Script(schema string) (string, error) {
	schema, err := checkSchema(schema)
	if err != nil {
		return "", err
	}
	quoted := func(sql string) string { return "N'" + strings.ReplaceAll(sql, "'", "''") + "'" }
	var b strings.Builder
	// sqlcmd turns QUOTED_IDENTIFIER off, and the indexes with a condition need it.
	b.WriteString(`-- The tables of chaosctl in the schema [{s}], version {n}.
-- Run it in the database of chaosctl, with a login that may create tables. It
-- can run again: what is there already stays, and so does all data.
SET QUOTED_IDENTIFIER, ANSI_NULLS, XACT_ABORT ON;
GO
IF DB_ID() <= 4 -- master, tempdb, model or msdb
BEGIN
  RAISERROR(N'Nothing was done: choose the database of chaosctl first. This is a system database.', 16, 1);
  SET NOEXEC ON;
END
GO
IF SCHEMA_ID(N'{s}') IS NULL EXEC(N'CREATE SCHEMA [{s}]');
GO
` + strings.ReplaceAll(createVersions, "{s}", "[{s}]") + "\nGO\n")
	for i, m := range migrations {
		fmt.Fprintf(&b, `
-- Version %d
BEGIN TRANSACTION;
EXEC sp_getapplock @Resource = N'`+migrationLock+`{s}', @LockMode = 'Exclusive';
IF (SELECT ISNULL(MAX(version), 0) FROM [{s}].[schema_version]) = %d
BEGIN
EXEC(%s);
INSERT INTO [{s}].[schema_version] (version, applied_at) VALUES (%d, SYSUTCDATETIME());
END
COMMIT;
GO
`, i+1, i, quoted(strings.ReplaceAll(m, "{s}", "[{s}]")), i+1)
	}
	b.WriteString(`
-- The login of chaosctl needs these rights and no others. For a login "chaos_app":
--   CREATE USER [chaos_app] FOR LOGIN [chaos_app];
--   GRANT SELECT, INSERT, UPDATE, DELETE ON SCHEMA::[{s}] TO [chaos_app];
SET NOEXEC OFF;
GO
`)
	return strings.NewReplacer("{s}", schema, "{n}", strconv.Itoa(len(migrations))).Replace(b.String()), nil
}
