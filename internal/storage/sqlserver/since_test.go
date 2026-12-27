package sqlserver

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// Review finding CR63: every server asks for the runs of the last hour every few
// seconds, and runs are never deleted. The question must not read them all.
func TestTheRunsOfTheLastHourAreFoundWithoutReadingAllRuns(t *testing.T) {
	dsn := os.Getenv("CHAOSCTL_TEST_SQLSERVER_DSN")
	if dsn == "" {
		t.Skip("CHAOSCTL_TEST_SQLSERVER_DSN not set")
	}
	ctx := context.Background()
	s, err := Open(ctx, dsn, "chaos_since_test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := s.t("run_queue")
	// 5,000 finished runs, ten minutes apart, each with a document of 3 KB.
	if _, err := s.db.ExecContext(ctx, `DELETE FROM `+q+`;
INSERT INTO `+q+` (run_id, kind, state, status, exit_code, experiment_version, name, environment, fault, document, seed, requested_by, token, abort_requested, created_at, finished_at)
SELECT CONCAT('r', i), 'run', 'Done', 'Passed', 0, 1, 'x', 'mesh', 'f', REPLICATE(N'd', 1500), 1, 'a', 1, 0, DATEADD(minute, -10*i, SYSUTCDATETIME()), DATEADD(minute, 3-10*i, SYSUTCDATETIME())
  FROM (SELECT TOP (5000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)) i FROM sys.all_objects a CROSS JOIN sys.all_objects b) n ORDER BY i DESC`); err != nil {
		t.Fatal(err)
	}
	now, err := s.Now(ctx)
	if err != nil {
		t.Fatal(err)
	}
	js, err := s.ListJobs(ctx, storage.JobFilter{Since: now.Add(-time.Hour), Limit: 1000})
	if err != nil || len(js) != 6 {
		t.Fatalf("%d runs, want 6: %v", len(js), err)
	}
	read := func() (pages int64) { // what SQL Server read for the last such query
		t.Helper()
		if err := s.db.QueryRowContext(ctx, `SELECT TOP 1 SUM(st.last_logical_reads) FROM sys.dm_exec_query_stats st CROSS APPLY sys.dm_exec_sql_text(st.sql_handle) x
 WHERE CHARINDEX('SELECT TOP (@n)', x.text)>0 AND CHARINDEX(@q, x.text)>0 AND CHARINDEX('dm_exec_query_stats', x.text)=0
 GROUP BY st.sql_handle ORDER BY MAX(st.last_execution_time) DESC`, sql.Named("q", q)).Scan(&pages); err != nil {
			t.Fatal(err)
		}
		return pages
	}
	if pages := read(); pages > 300 {
		t.Fatalf("read %d pages for 6 runs", pages)
	}

	// The page of results looks through all of them, but not through their documents.
	if js, err = s.ListJobs(ctx, storage.JobFilter{Finished: true, Status: "Failed"}); err != nil || len(js) != 0 {
		t.Fatalf("%d runs, want none: %v", len(js), err)
	}
	if pages := read(); pages > 300 {
		t.Fatalf("read %d pages to find that no run failed", pages)
	}
}
