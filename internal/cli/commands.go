package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/recovery"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/wiring"
)

// validate: static checks + admission, no cluster access (request-flows §5.3).
func newValidateCmd(g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "validate EXPERIMENT.yaml...",
		Short: "Check experiment files against the schema, plugin params and guardrails (touches nothing)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := safety.LoadConfig(g.config)
			if err != nil {
				return exitf(3, "%v", err)
			}
			bad := 0
			for _, p := range args {
				exp, err := experiment.LoadFile(p)
				if err == nil {
					env, _ := cfg.Env(exp.Spec.Environment)
					_, err = safety.Admit(cfg, exp, wiring.Registry(env, "", cfg.Guardrails.MaxDuration.D()))
					if err == nil {
						err = admitTraffic(env, exp)
					}
				}
				if err != nil {
					bad++
					fmt.Printf("✗ %s\n  %s\n", p, strings.ReplaceAll(err.Error(), "\n", "\n  "))
					continue
				}
				fmt.Printf("✓ %s (%s v%s)\n", p, exp.Metadata.Name, exp.Version)
			}
			if bad > 0 {
				return &ExitError{Code: 2}
			}
			return nil
		},
	}
}

func newCleanupCmd(g *globalFlags) *cobra.Command {
	var runID, key, fault, envName string
	var all, force bool
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Roll back runs that did not finish (crashed CLI, killed Jenkins pod)",
		Long: `Rolls back every item still pending in the rollback record, then sweeps for
anything tagged with the run ID. Idempotent: safe to run any number of times.
Use it after a forced exit, or in a Jenkins 'post { aborted { ... } }' block.

If the run's record is lost (an ephemeral workspace with file storage), give
--fault and --env as well: chaosctl then sweeps that fault type for the run ID
alone. The first line of every run prints both ("run <id> · ... · fault <type>").`,
		RunE: func(cmd *cobra.Command, args []string) error {
			n := 0
			for _, set := range []bool{runID != "", key != "", all} {
				if set {
					n++
				}
			}
			if n != 1 {
				return exitf(3, "give exactly one of --run-id, --idempotency-key or --all")
			}
			if fault != "" && runID == "" {
				return exitf(3, "--fault only applies with --run-id")
			}
			cfg, err := safety.LoadConfig(g.config)
			if err != nil {
				return exitf(3, "%v", err)
			}
			ctx := context.Background()
			store, err := openStore(ctx, g, cfg)
			if err != nil {
				return exitf(3, "%v", err)
			}
			defer store.Close()
			var recs []*rollback.Record
			switch {
			case runID != "":
				r, err := store.LoadRun(ctx, runID)
				switch {
				case errors.Is(err, storage.ErrNotFound) && fault != "":
					r, err = lostRecord(cfg, runID, fault, envName)
					if err != nil {
						return exitf(3, "%v", err)
					}
					fmt.Printf("no record of run %s in %s — sweeping %s by run ID alone\n", runID, store.Describe(), fault)
				case errors.Is(err, storage.ErrNotFound):
					return exitf(3, "%v (if the record is lost, add --fault TYPE [--env NAME] to sweep by run ID)", err)
				case err != nil:
					return exitf(3, "%v", err)
				}
				recs = []*rollback.Record{r}
			case key != "":
				r, err := store.FindRunByKey(ctx, key)
				if err != nil {
					return exitf(3, "%v", err)
				}
				if r == nil {
					fmt.Printf("no run with idempotency key %q — nothing to clean up\n", key)
					return nil
				}
				recs = []*rollback.Record{r}
			default:
				if recs, err = store.ListRuns(ctx, storage.RunFilter{NeedsCleanup: true}); err != nil {
					return exitf(3, "%v", err)
				}
			}
			now, err := store.Now(ctx)
			if err != nil {
				return exitf(3, "%v", err)
			}
			worst := 0
			for _, r := range recs {
				if r.Alive(now) && !force {
					fmt.Printf("run %s is still running (record updated %s ago) — skipped; use --force to roll it back anyway\n",
						r.RunID, now.Sub(r.UpdatedAt).Round(time.Second))
					worst = max(worst, 2)
					continue
				}
				worst = max(worst, cleanupRecord(ctx, cfg, store, r))
			}
			if len(recs) == 0 {
				fmt.Println("nothing to clean up")
			}
			if worst != 0 {
				return &ExitError{Code: worst}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&runID, "run-id", "", "clean up this run")
	cmd.Flags().StringVar(&key, "idempotency-key", "", "clean up the run started with this key (Jenkins post-aborted)")
	cmd.Flags().BoolVar(&all, "all", false, "clean up every unfinished run in the store")
	cmd.Flags().BoolVar(&force, "force", false, "also roll back runs whose runner still looks alive")
	cmd.Flags().StringVar(&fault, "fault", "", "with --run-id, when its record is lost: the fault type to sweep for")
	cmd.Flags().StringVar(&envName, "env", "", "with --fault: the environment (default: the only one configured)")
	return cmd
}

// lostRecord stands in for a record that no longer exists, so the executor
// can sweep the fault type by run ID. It is saved afterwards as an audit trail.
func lostRecord(cfg *safety.Config, runID, fault, envName string) (*rollback.Record, error) {
	if envName == "" {
		if len(cfg.Environments) != 1 {
			return nil, fmt.Errorf("several environments are configured: give --env")
		}
		for n := range cfg.Environments {
			envName = n
		}
	}
	env, ok := cfg.Env(envName)
	if !ok {
		return nil, fmt.Errorf("environment %q is not configured", envName)
	}
	// A typo here would sweep nothing and report "clean" while the fault
	// stays, and the saved record would then hide --fault from every retry.
	if _, err := wiring.Registry(env, "", cfg.Guardrails.MaxDuration.D()).Get(fault); err != nil {
		return nil, fmt.Errorf("--fault: %v", err)
	}
	now := time.Now().UTC()
	return &rollback.Record{
		RunID: runID, Experiment: "(record lost)", Environment: envName, Fault: fault,
		Status: "Unknown", CreatedAt: now,
	}, nil
}

// cleanupRecord rolls back a record and returns 0 (clean) or 4 (still active).
func cleanupRecord(ctx context.Context, cfg *safety.Config, store storage.Store, rec *rollback.Record) int {
	env, ok := cfg.Env(rec.Environment)
	if !ok {
		fmt.Printf("run %s: environment %q not in config — cannot clean up\n", rec.RunID, rec.Environment)
		return 4
	}
	// The kube context the run used, not whatever is current now.
	x := &recovery.Runner{
		Registry: wiring.Registry(env, rec.KubeContext, cfg.Guardrails.MaxDuration.D()), Store: store,
		Log: func(f string, a ...any) { fmt.Printf(f+"\n", a...) },
	}
	if !x.Run(ctx, rec) {
		return 4
	}
	return 0
}

// cleanup: undo whatever a crashed or killed chaosctl left behind (request-flows §5.9).
func newPluginsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "plugins",
		Short: "List fault types and their params",
		RunE: func(cmd *cobra.Command, args []string) error {
			reg := wiring.Registry(safety.Environment{}, "", 0)
			if asJSON {
				infos := []any{}
				for _, i := range reg.All() {
					infos = append(infos, i.Info())
				}
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(infos)
			}
			for _, i := range reg.All() {
				info := i.Info()
				fmt.Printf("%s  (target.kind: %s, blast radius: %v)\n  %s\n", info.Name, info.TargetKind, info.UsesBlastRadius, info.Description)
				for _, p := range info.Params {
					req := ""
					if p.Required {
						req = " (required)"
					}
					def := ""
					if p.Default != "" {
						def = " [default " + p.Default + "]"
					}
					fmt.Printf("    %-18s %-7s %s%s%s\n", p.Name, p.Type, p.Description, def, req)
				}
				fmt.Println()
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}

func newReportCmd(g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "report RUN_ID",
		Short: "Print the stored JSON report of a run",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withStore(g, func(ctx context.Context, store storage.Store) error {
				b, err := store.LoadReport(ctx, args[0])
				if err != nil {
					return err
				}
				_, err = os.Stdout.Write(append(b, '\n'))
				return err
			})
		},
	}
}
