package sqlserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// Whoever changes a run writes the run first and the small index of the list
// after it. A list that keeps its place in the index while it waits for the run
// is a deadlock, and SQL Server ends it with an error.
func TestAListNeverStandsInTheWayOfAChange(t *testing.T) {
	dsn := os.Getenv("CHAOSCTL_TEST_SQLSERVER_DSN")
	if dsn == "" {
		t.Skip("CHAOSCTL_TEST_SQLSERVER_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := Open(ctx, dsn, "chaos_deadlock")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM `+s.t("run_queue")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Enqueue(ctx, storage.Job{RunID: "r1", Kind: storage.JobRun, Name: "n", Environment: "e", Fault: "f", Document: json.RawMessage(`{}`), RequestedBy: "u"}); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]storage.JobFilter{"what is active": {Unfinished: true}, "what is new": {Since: time.Now().Add(-time.Hour)}} {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.t("run_queue")+` SET token=token+1`); err != nil { // in no index
			t.Fatal(err)
		}
		type answer struct {
			jobs []storage.Job
			err  error
		}
		listed := make(chan answer, 1)
		go func() {
			js, err := s.ListJobs(ctx, f)
			listed <- answer{js, err}
		}()
		for waits := 0; waits == 0; time.Sleep(10 * time.Millisecond) { // until the list waits for the run
			if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sys.dm_exec_requests WHERE blocking_session_id<>0 AND database_id=DB_ID()`).Scan(&waits); err != nil {
				t.Fatal(err)
			}
		}
		began := time.Now()
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.t("run_queue")+` SET state='Running', status='Running'`); err != nil { // in every index of the list
			t.Fatal(name, err)
		}
		if d := time.Since(began); d > time.Second {
			t.Errorf("%s: the change waited %s for the list", name, d.Round(time.Millisecond))
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(name, err)
		}
		if a := <-listed; a.err != nil || len(a.jobs) != 1 || a.jobs[0].Status != "Running" {
			t.Errorf("%s: %+v", name, a)
		}
	}
}

func TestOnlyADeadlockIsTriedAgain(t *testing.T) {
	deadlock, other := fmt.Errorf("list: %w", mssql.Error{Number: 1205}), errors.New("other")
	for _, tc := range []struct {
		answers []error
		want    error
	}{
		{[]error{nil}, nil},
		{[]error{deadlock, deadlock, nil}, nil},
		{[]error{deadlock, deadlock, deadlock}, deadlock},
		{[]error{other}, other},
	} {
		tries := 0
		if err := again(func() error { tries++; return tc.answers[tries-1] }); err != tc.want || tries != len(tc.answers) {
			t.Errorf("%v: %v after %d tries", tc.answers, err, tries)
		}
	}
}
