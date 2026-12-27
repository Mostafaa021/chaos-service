package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/file"

	// Storage providers compiled into chaosctl. Add a provider here (and
	// nowhere else) to make it selectable with storage.provider.
	_ "github.com/Mostafaa021/chaos-service/internal/storage/file"
	_ "github.com/Mostafaa021/chaos-service/internal/storage/sqlserver"
)

// openStore opens the storage configured in chaosctl.yaml (default: files in
// --state-dir). cfg may be nil for commands that run without a config file.
func openStore(ctx context.Context, g *globalFlags, cfg *safety.Config) (storage.Store, error) {
	var sc storage.Config
	if cfg != nil {
		sc = cfg.Storage
	}
	return storage.Open(ctx, sc, g.stateDir, os.Getenv)
}

// loadConfigOptional loads the config, or returns nil if the file does not
// exist (for read-only commands like `runs`, which default to file storage).
func loadConfigOptional(g *globalFlags) (*safety.Config, error) {
	if _, err := os.Stat(g.config); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return safety.LoadConfig(g.config)
}

// reportLocation tells a human where a run's report is.
func reportLocation(st storage.Store, runID, explicitPath string) string {
	if explicitPath != "" {
		return explicitPath
	}
	if fs, ok := st.(*file.Store); ok {
		return fs.ReportPath(runID)
	}
	return fmt.Sprintf("%s (chaosctl report %s)", st.Describe(), runID)
}
