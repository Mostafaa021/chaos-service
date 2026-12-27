package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStorageSetup(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "chaosctl.yaml")
	if err := os.WriteFile(config, []byte(`environments: { lab: { prometheus: { url: "http://localhost:9090" } } }
guardrails: { maxDuration: 5m, maxBlastRadiusPercent: 50, maxTargets: 1, allowedFaults: [docker.stop] }
storage: { provider: sqlserver, dsnEnv: NOT_SET_HERE, options: { schema: team_a } }
`), 0o600); err != nil {
		t.Fatal(err)
	}
	none := filepath.Join(dir, "none.yaml")
	for _, c := range []struct {
		name, config string
		args         []string
		out, err     string
	}{
		{"the SQL for the schema of the config file, without a connection", config, []string{"--print-sql"}, "CREATE SCHEMA [team_a]", ""},
		{"the SQL without a config file", none, []string{"--print-sql", "--provider", "sqlserver"}, "CREATE SCHEMA [chaos]", ""},
		{"the provider named twice: the schema of the config file still counts", config, []string{"--print-sql", "--provider", "sqlserver"}, "CREATE SCHEMA [team_a]", ""},
		{"files need no SQL", none, []string{"--print-sql"}, "", `"file" has no script`},
		{"files are always ready", none, nil, "ready for this version", ""},
		{"the database can't be reached without an address", config, nil, "", "NOT_SET_HERE is empty"},
		{"a provider without --print-sql would do nothing", none, []string{"--provider", "sqlserver"}, "", "only goes with --print-sql"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := newStorageCmd(&globalFlags{config: c.config, stateDir: dir})
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetArgs(append([]string{"setup"}, c.args...))
			err := cmd.Execute()
			if !strings.Contains(out.String(), c.out) || (c.out == "" && out.Len() > 0) {
				t.Errorf("printed %q, want %q", out.String(), c.out)
			}
			var exit *ExitError
			if c.err == "" && err != nil || c.err != "" && (!errors.As(err, &exit) || exit.Code != 3 || !strings.Contains(err.Error(), c.err)) {
				t.Errorf("error %v, want %q with exit code 3", err, c.err)
			}
		})
	}
}
