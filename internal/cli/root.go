// Package cli implements the chaosctl commands. `run` works in local mode
// (request-flows.md §5.9): the CLI process itself is the runner. `serve` and
// `agent` split that in two (design §12).
package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

// Version is set at build time with -ldflags "-X .../internal/cli.Version=...".
var Version = "dev"

// ExitError carries a specific process exit code (design §6 mapping).
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit %d", e.Code)
	}
	return e.Err.Error()
}

func exitf(code int, format string, a ...any) error {
	return &ExitError{Code: code, Err: fmt.Errorf(format, a...)}
}

type globalFlags struct {
	config   string
	stateDir string
}

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	g := &globalFlags{}
	root := &cobra.Command{
		Use:           "chaosctl",
		Short:         "Safely inject failures into services and measure how they behave",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       Version,
	}
	root.PersistentFlags().StringVar(&g.config, "config", envOr("CHAOSCTL_CONFIG", "chaosctl.yaml"), "environments + guardrails file")
	root.PersistentFlags().StringVar(&g.stateDir, "state-dir", envOr("CHAOSCTL_STATE_DIR", ".chaosctl"), "where rollback records, locks and reports are kept (file storage)")

	root.AddCommand(newRunCmd(g), newAbortCmd(), newValidateCmd(g), newCleanupCmd(g), newPluginsCmd(), newRunsCmd(g), newPruneCmd(g), newStorageCmd(g), newReportCmd(g), newQueryCmd(g),
		newServeCmd(g), newAgentCmd(g), newWatchdogCmd(g), newNotifyCmd(g), newUserCmd(g))

	err := root.Execute()
	if err == nil {
		return 0
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		if ee.Err != nil {
			fmt.Fprintln(os.Stderr, "chaosctl:", ee.Err)
		}
		return ee.Code
	}
	fmt.Fprintln(os.Stderr, "chaosctl:", err)
	return 3
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
