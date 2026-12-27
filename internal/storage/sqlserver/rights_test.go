package sqlserver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/storagetest"
)

// rights is a database whose administrator gives chaosctl a login of its own.
type rights struct {
	t      *testing.T
	admin  *sql.DB
	schema string
	login  string
	dsn    string // of that login
}

func newRights(t *testing.T) *rights {
	dsn := os.Getenv("CHAOSCTL_TEST_SQLSERVER_DSN")
	if dsn == "" {
		t.Skip("CHAOSCTL_TEST_SQLSERVER_DSN not set")
	}
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	r := &rights{t: t, schema: "chaos_rights_" + id[:8], login: "chaos_app_" + id[:8]}
	admin, err := sql.Open("sqlserver", dsn)
	if err != nil {
		t.Fatal(err)
	}
	r.admin = admin
	password := "Aa1-" + id
	r.exec("CREATE LOGIN [" + r.login + "] WITH PASSWORD = '" + password + "'")
	r.exec("CREATE USER [" + r.login + "] FOR LOGIN [" + r.login + "]")
	t.Cleanup(func() {
		defer admin.Close()
		r.exec(strings.ReplaceAll(`DECLARE @q nvarchar(max) = N'';
SELECT @q += N'ALTER TABLE [{s}].[' + OBJECT_NAME(parent_object_id) + N'] DROP CONSTRAINT [' + name + N'];' FROM sys.foreign_keys WHERE schema_id = SCHEMA_ID('{s}');
SELECT @q += N'DROP TABLE [{s}].[' + name + N'];' FROM sys.tables WHERE schema_id = SCHEMA_ID('{s}');
EXEC(@q);
DROP SCHEMA IF EXISTS [{s}];`, "{s}", r.schema))
		r.exec("DROP USER [" + r.login + "]")
		r.exec("DROP LOGIN [" + r.login + "]")
	})
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(r.login, password)
	r.dsn = u.String()
	return r
}

func (r *rights) exec(q string) {
	r.t.Helper()
	if _, err := r.admin.Exec(q); err != nil {
		r.t.Fatalf("%v", err)
	}
}

// setup does what an administrator does with the printed SQL.
func (r *rights) setup() string {
	r.t.Helper()
	script, err := Script(r.schema)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, batch := range strings.Split(script, "\nGO\n") {
		r.exec(batch)
	}
	return script
}

// grant runs the lines that the script shows for the login "chaos_app".
func (r *rights) grant(script string) {
	r.t.Helper()
	n := 0
	for _, line := range strings.Split(script, "\n") {
		if q, ok := strings.CutPrefix(line, "--   GRANT "); ok {
			r.exec("GRANT " + strings.ReplaceAll(q, "[chaos_app]", "["+r.login+"]"))
			n++
		}
	}
	if n != 1 {
		r.t.Fatalf("%d lines with rights in\n%s", n, script)
	}
}

func (r *rights) open() (*Store, error) { return Open(context.Background(), r.dsn, r.schema) }

func TestALoginThatOnlyReadsAndWritesRowsIsEnough(t *testing.T) {
	r := newRights(t)
	r.grant(r.setup())
	open := func(t *testing.T) *Store {
		s, err := r.open()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	storagetest.RunControl(t, func(t *testing.T) storage.ControlStore { return open(t) })
	storagetest.Run(t, func(t *testing.T) storage.Store { return open(t) })
}

// Every version is once the newest one: chaosctl is updated before its tables.
func TestWithoutRightsTheErrorSaysWhatToDo(t *testing.T) {
	r := newRights(t)
	all := migrations
	t.Cleanup(func() { migrations = all })
	refused := func(want ...string) {
		t.Helper()
		s, err := r.open()
		if err == nil {
			s.Close()
			t.Fatal("opened")
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("version %d: %v; want %q", len(migrations), err, w)
			}
		}
	}
	for n := range all {
		migrations = all[:n+1]
		refused("chaosctl storage setup", "needs")
		script := r.setup()
		if n == 0 {
			refused("the login has no rights on the schema", "SELECT, INSERT, UPDATE and DELETE")
			r.grant(script)
		}
		s, err := r.open()
		if err != nil {
			t.Fatalf("version %d after the set-up: %v", n+1, err)
		}
		s.Close()
	}
	r.setup() // once more changes nothing
	migrations = all[:len(all)-1]
	refused("upgrade chaosctl")
}

func TestThePrintedSQLMakesTheSameTables(t *testing.T) {
	r := newRights(t)
	r.setup()
	own, err := Open(context.Background(), os.Getenv("CHAOSCTL_TEST_SQLSERVER_DSN"), "chaos_conformance")
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	describe := func(schema string) []string {
		t.Helper()
		rows, err := r.admin.Query(`
SELECT CONCAT('column ', t.name, '.', c.name, ' ', TYPE_NAME(c.user_type_id), ' ', c.max_length, ' ', c.scale, ' ', c.is_nullable, ' ', c.is_identity)
FROM sys.columns c JOIN sys.tables t ON t.object_id = c.object_id WHERE t.schema_id = SCHEMA_ID(@s)
UNION ALL SELECT CONCAT('index ', t.name, '.', i.name, ' ', i.is_unique, ' ', i.filter_definition, ' ', COL_NAME(x.object_id, x.column_id), ' ', x.key_ordinal, ' ', x.is_included_column)
FROM sys.indexes i JOIN sys.tables t ON t.object_id = i.object_id JOIN sys.index_columns x ON x.object_id = i.object_id AND x.index_id = i.index_id WHERE t.schema_id = SCHEMA_ID(@s)
UNION ALL SELECT CONCAT('key ', name, ' ', OBJECT_NAME(referenced_object_id), ' ', delete_referential_action) FROM sys.foreign_keys WHERE schema_id = SCHEMA_ID(@s)
UNION ALL SELECT CONCAT('check ', name, ' ', definition) FROM sys.check_constraints WHERE schema_id = SCHEMA_ID(@s)`, sql.Named("s", schema))
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var all []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			all = append(all, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		slices.Sort(all)
		return all
	}
	a, b := describe("chaos_conformance"), describe(r.schema)
	if len(a) < 100 || !slices.Equal(a, b) {
		t.Errorf("by chaosctl (%d)\n%s\n\nby the SQL (%d)\n%s", len(a), strings.Join(a, "\n"), len(b), strings.Join(b, "\n"))
	}
}

// In SQL Server Management Studio, a new window starts in master.
func TestThePrintedSQLDoesNothingInASystemDatabase(t *testing.T) {
	r := newRights(t)
	script, err := Script(r.schema)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	conn, err := r.admin.Conn(ctx) // one session, as sqlcmd has
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "USE [tempdb]"); err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, batch := range strings.Split(script, "\nGO\n") {
		if _, err := conn.ExecContext(ctx, batch); err != nil {
			said = append(said, err.Error())
		}
	}
	if len(said) != 1 || !strings.Contains(said[0], "choose the database of chaosctl first") {
		t.Errorf("it says %q", said)
	}
	var made sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT SCHEMA_ID('"+r.schema+"')").Scan(&made); err != nil || made.Valid {
		t.Errorf("schema in tempdb: %v, %v", made, err)
	}
}

func TestScriptRefusesABadSchemaName(t *testing.T) {
	if s, err := Script("x]; DROP TABLE y"); err == nil {
		t.Errorf("printed %s", s)
	}
}
