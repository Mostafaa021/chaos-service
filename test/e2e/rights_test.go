//go:build e2e

package e2e

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// limitedLogin: chaosctl's own login may not create tables, so an administrator
// sets them up. A scenario of the command line on SQL Server.
func limitedLogin(t *testing.T) {
	if storageKind != "sqlserver" {
		t.Skip("files need no login")
	}
	const schema, login, dsnEnv = "chaos_e2e_setup", "chaos_e2e_app", "CHAOSCTL_E2E_APP_DSN"
	adminDSN := os.Getenv("CHAOSCTL_SQLSERVER_DSN")
	db, err := sql.Open("sqlserver", adminDSN)
	must(err)
	defer db.Close()
	do := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	clean := strings.ReplaceAll(`DECLARE @q nvarchar(max) = N'';
SELECT @q += N'ALTER TABLE [{s}].[' + OBJECT_NAME(parent_object_id) + N'] DROP CONSTRAINT [' + name + N'];' FROM sys.foreign_keys WHERE schema_id = SCHEMA_ID('{s}');
SELECT @q += N'DROP TABLE [{s}].[' + name + N'];' FROM sys.tables WHERE schema_id = SCHEMA_ID('{s}');
EXEC(@q);
DROP SCHEMA IF EXISTS [{s}];
DROP USER IF EXISTS [`+login+`];
IF SUSER_ID('`+login+`') IS NOT NULL DROP LOGIN [`+login+`];`, "{s}", schema)
	do(clean) // left over from an interrupted run
	defer do(clean)
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	password := "Aa1-" + hex.EncodeToString(b)
	do("CREATE LOGIN [" + login + "] WITH PASSWORD = '" + password + "'; CREATE USER [" + login + "] FOR LOGIN [" + login + "];")
	u, err := url.Parse(adminDSN)
	must(err)
	u.User = url.UserPassword(login, password)

	config, err := os.ReadFile(fileCfgPath)
	must(err)
	was := cfgPath
	defer func() { cfgPath = was }()
	cfgPath = filepath.Join(t.TempDir(), "chaosctl.yaml")
	must(os.WriteFile(cfgPath, append(config, []byte("\nstorage: { provider: sqlserver, dsnEnv: "+dsnEnv+", options: { schema: "+schema+" } }\n")...), 0o600))

	t.Setenv(dsnEnv, u.String())
	out, code := chaosctl(t, "run", exp("mesh-reviews-latency.yaml"))
	expect(t, out, code, 3, "An administrator must run `chaosctl storage setup` first")
	if len(chaosToxics(t)) != 0 {
		t.Fatal("a run without storage must not break anything")
	}

	t.Setenv(dsnEnv, adminDSN)
	out, code = chaosctl(t, "storage", "setup")
	expect(t, out, code, 0, "ready for this version")

	t.Setenv(dsnEnv, u.String())
	out, code = chaosctl(t, "runs")
	expect(t, out, code, 3, "it needs SELECT, INSERT, UPDATE and DELETE")
	do("GRANT SELECT, INSERT, UPDATE, DELETE ON SCHEMA::[" + schema + "] TO [" + login + "]")
	out, code = chaosctl(t, "run", exp("mesh-reviews-latency.yaml"))
	expect(t, out, code, 0, "Passed")
	out, code = chaosctl(t, "runs")
	expect(t, out, code, 0, "Passed")
}
