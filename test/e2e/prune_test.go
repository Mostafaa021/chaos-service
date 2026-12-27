//go:build e2e

package e2e

import (
	"database/sql"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Nobody can wait 90 days: these statements make a run 100 days older.
func older(schema string, ids ...string) string {
	in := ` WHERE run_id IN ('` + strings.Join(ids, `','`) + `');`
	t := func(name string) string { return `UPDATE [` + schema + `].[` + name + `] SET ` }
	back := func(col string) string { return col + `=DATEADD(day,-100,` + col + `)` }
	return t("runs") + back("created_at") + `,` + back("updated_at") + in +
		t("run_reports") + back("saved_at") + in +
		t("run_queue") + back("created_at") + `,` + back("finished_at") + in
}

var runID = regexp.MustCompile(`run (r[0-9-]+[0-9a-f]+)`)

// oldRuns is a scenario of the command line on SQL Server.
func oldRuns(t *testing.T) {
	if storageKind != "sqlserver" {
		t.Skip("runs are made older with SQL")
	}
	of := func(out string) string {
		t.Helper()
		m := runID.FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("no run ID in:\n%s", out)
		}
		return m[1]
	}
	out, code := chaosctl(t, "run", exp("mesh-payments-stop.yaml"))
	expect(t, out, code, 2, "Skipped")
	skipped := of(out)
	out, code = chaosctl(t, "run", exp("mesh-gateway-stop.yaml"))
	expect(t, out, code, 2, "Rejected")
	rejected := of(out) // has a report, and no record
	p := startChaosctl(t, "run", exp("mesh-reviews-latency.yaml"))
	p.waitFor(t, "▶ Observing", 2*time.Minute)
	dead := of(p.text())
	p.kill(t)
	out, code = chaosctl(t, "run", exp("mesh-payments-stop.yaml"))
	expect(t, out, code, 2, "Skipped")
	recent := of(out)

	db, err := sql.Open("sqlserver", os.Getenv("CHAOSCTL_SQLSERVER_DSN"))
	must(err)
	defer db.Close()
	_, err = db.Exec(older("chaos_e2e", skipped, rejected, dead))
	must(err)

	// A page doesn't hide the run that left a fault behind.
	out, code = chaosctl(t, "runs", "--limit", "1")
	expect(t, out, code, 0, "older runs: chaosctl runs --before "+recent)
	expect(t, out, code, 0, dead)
	out, code = chaosctl(t, "runs", "--limit", "0")
	if expect(t, out, code, 0, skipped); strings.Index(out, recent) > strings.Index(out, skipped) {
		t.Fatalf("the newest run must be first:\n%s", out)
	}

	out, code = chaosctl(t, "prune", "--older-than", "2h")
	expect(t, out, code, 3, "at least 1d")
	out, code = chaosctl(t, "prune", "--older-than", "90d", "--dry-run")
	expect(t, out, code, 0, "would remove 2 run(s)")
	out, code = chaosctl(t, "report", skipped)
	expect(t, out, code, 0, "Skipped")

	out, code = chaosctl(t, "prune", "--older-than", "90d")
	expect(t, out, code, 0, "removed 2 run(s)")
	expect(t, out, code, 0, "whose fault may still be active: "+dead)
	for id, want := range map[string]int{skipped: 3, rejected: 3, recent: 0} {
		if out, code := chaosctl(t, "report", id); code != want {
			t.Errorf("report %s: exit %d, want %d\n%s", id, code, want, out)
		}
	}
	if len(chaosToxics(t)) != 1 {
		t.Fatal("removing old runs must not touch a fault")
	}
	out, code = chaosctl(t, "cleanup", "--run-id", dead) // its record is still there to undo it
	expect(t, out, code, 0, "clean")
	if tx := chaosToxics(t); len(tx) != 0 {
		t.Fatalf("cleanup left toxics: %v", tx)
	}
}

// oldRunsOfTheServer removes runs as an administrator does: in the container of
// the server, while it goes on working.
func oldRunsOfTheServer(t *testing.T) {
	e, v := signIn(t, "emil"), signIn(t, "vera")
	one := func(name string) run {
		r := e.start(e.experiment("mesh-payments-stop.yaml", "name: mesh-payments-stop", "name: "+name))
		return e.end(r.RunID, "Skipped", 2, "")
	}
	old, recent := one("prune-old"), one("prune-recent")
	if out, err := composeServer("", "exec", "-T", "sqlserver", "sh", "-c",
		`/opt/mssql-tools18/bin/sqlcmd -C -S localhost -U sa -P "$MSSQL_SA_PASSWORD" -d chaos -b -Q "SET QUOTED_IDENTIFIER ON; `+older("chaos", old.RunID)+`"`); err != nil {
		t.Fatalf("make the run older: %v\n%s", err, out)
	}
	prune := func(want string, more ...string) {
		t.Helper()
		args := append([]string{"prune", "--older-than", "90d"}, more...)
		out, err := composeServer("", append([]string{"exec", "-T", "server", "chaosctl"}, args...)...)
		recordCommand(args, 0, out)
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("%v, want %q:\n%s", err, want, out)
		}
	}
	prune("would remove 1 run(s)", "--dry-run")
	e.get(old.RunID) // a dry run removes nothing
	prune("removed 1 run(s)")

	if code := v.call("GET", "/api/runs/"+old.RunID, "", nil); code != 404 {
		t.Fatalf("the old run = %d", code)
	}
	if code := v.call("GET", "/api/runs/"+old.RunID+"/report", "", nil); code != 404 {
		t.Fatalf("its report = %d", code)
	}
	var found []run
	v.call("GET", "/api/runs?state=finished&name=prune-", "", &found)
	if len(found) != 1 || found[0].RunID != recent.RunID {
		t.Fatalf("results: %+v", found)
	}
	var log []struct{ User, Action, Detail string }
	v.call("GET", "/api/audit?action=runs.prune", "", &log)
	if len(log) != 1 || log[0].User != "system:prune" || !strings.HasPrefix(log[0].Detail, "1 that ended before ") {
		t.Fatalf("audit log: %+v", log)
	}
	// Who started it stays in the audit log.
	v.call("GET", "/api/audit?action=run.start&about="+old.RunID, "", &log)
	if len(log) != 1 || log[0].User != "emil" {
		t.Fatalf("audit log of the old run: %+v", log)
	}
}
