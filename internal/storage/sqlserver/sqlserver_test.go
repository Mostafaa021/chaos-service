package sqlserver_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/rollback"

	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/sqlserver"
	"github.com/Mostafaa021/chaos-service/internal/storage/storagetest"
)

// TestConformance needs a real SQL Server:
//
//	docker compose -f examples/storage/sqlserver/docker-compose.yml up -d --wait
//	CHAOSCTL_TEST_SQLSERVER_DSN=... go test ./internal/storage/sqlserver/
//
// It uses its own schema, so it never touches chaosctl's real data.
func TestConformance(t *testing.T) {
	dsn := os.Getenv("CHAOSCTL_TEST_SQLSERVER_DSN")
	if dsn == "" {
		t.Skip("CHAOSCTL_TEST_SQLSERVER_DSN not set")
	}
	storagetest.Run(t, func(t *testing.T) storage.Store {
		s, err := sqlserver.Open(context.Background(), dsn, "chaos_conformance")
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}

// TestControlConformance runs the server's half of the port in a schema of its
// own, emptied first: a failed earlier run may have left unfinished jobs.
func TestControlConformance(t *testing.T) {
	dsn := os.Getenv("CHAOSCTL_TEST_SQLSERVER_DSN")
	if dsn == "" {
		t.Skip("CHAOSCTL_TEST_SQLSERVER_DSN not set")
	}
	const schema = "chaos_control_test"
	open := func(t *testing.T) storage.ControlStore {
		s, err := sqlserver.Open(context.Background(), dsn, schema)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	open(t).Close()
	db, err := sql.Open("sqlserver", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{"DELETE FROM [" + schema + "].[run_queue]", "DELETE FROM [" + schema + "].[target_locks]",
		"UPDATE [" + schema + "].[kill_switch] SET is_on=0"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	storagetest.RunControl(t, open)
}

// TestConcurrentFirstMigration: two chaosctl processes starting at once on an
// empty database must not both create the tables.
func TestConcurrentFirstMigration(t *testing.T) {
	dsn := os.Getenv("CHAOSCTL_TEST_SQLSERVER_DSN")
	if dsn == "" {
		t.Skip("CHAOSCTL_TEST_SQLSERVER_DSN not set")
	}
	schema := "chaos_migrate_" + t.Name()[len(t.Name())-9:]
	errs := make(chan error, 4)
	for range 4 {
		go func() {
			s, err := sqlserver.Open(context.Background(), dsn, schema)
			if err == nil {
				s.Close()
			}
			errs <- err
		}()
	}
	for range 4 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

// Review finding: one row whose JSON does not decode must not break ListRuns
// (and with it `runs` and `cleanup --all`); LoadRun of that run still errors.
func TestDamagedRowIsSkippedByListRuns(t *testing.T) {
	dsn := os.Getenv("CHAOSCTL_TEST_SQLSERVER_DSN")
	if dsn == "" {
		t.Skip("CHAOSCTL_TEST_SQLSERVER_DSN not set")
	}
	ctx := context.Background()
	s, err := sqlserver.Open(ctx, dsn, "chaos_damaged")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var warned []string
	s.Warnf = func(f string, a ...any) { warned = append(warned, fmt.Sprintf(f, a...)) }
	good, damaged, older := "good-"+t.Name(), "bad-"+t.Name(), "older-"+t.Name()
	for i, id := range []string{good, damaged, older} {
		if err := s.SaveRun(ctx, &rollback.Record{RunID: id, CreatedAt: time.Now().Add(-time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlserver", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer db.ExecContext(ctx, `DELETE FROM [chaos_damaged].[runs] WHERE run_id IN (@a, @b, @c)`, sql.Named("a", good), sql.Named("b", damaged), sql.Named("c", older))
	if _, err := db.ExecContext(ctx, `UPDATE [chaos_damaged].[runs] SET target_json='{bad' WHERE run_id=@id`, sql.Named("id", damaged)); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListRuns(ctx, storage.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range all {
		ids = append(ids, r.RunID)
	}
	if !slices.Contains(ids, good) || slices.Contains(ids, damaged) {
		t.Fatalf("ListRuns = %v; want %s and not %s", ids, good, damaged)
	}
	// A page that is short because of it would look like the last one.
	if page, err := s.ListRuns(ctx, storage.RunFilter{Limit: 2}); err != nil || len(page) != 2 || page[0].RunID != good || page[1].RunID != older {
		t.Fatalf("a page of 2 = %v, %v", page, err)
	}
	if len(warned) == 0 || !strings.Contains(warned[0], damaged) {
		t.Fatalf("warnings %q", warned)
	}
	if _, err := s.LoadRun(ctx, damaged); err == nil {
		t.Fatal("LoadRun of the damaged run must still report it")
	}
}

// Many runs go in several transactions, so that agents don't wait for all of them.
func TestPruneRemovesMoreThanOneBatch(t *testing.T) {
	dsn := os.Getenv("CHAOSCTL_TEST_SQLSERVER_DSN")
	if dsn == "" {
		t.Skip("CHAOSCTL_TEST_SQLSERVER_DSN not set")
	}
	ctx := context.Background()
	s, err := sqlserver.Open(ctx, dsn, "chaos_prune")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := range 250 {
		if err := s.SaveReport(ctx, fmt.Sprintf("r-%d", i), []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	now, err := s.Now(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.Prune(ctx, now.Add(time.Hour), false); n != 250 || err != nil {
		t.Fatalf("removed %d, %v", n, err)
	}
}
