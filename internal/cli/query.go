package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/wiring"
)

// query: evaluate PromQL the way a run would, without touching anything.
// Answers "does my steady-state query return data, and what is it now?"
// before a run finds out at pre-check.
func newQueryCmd(g *globalFlags) *cobra.Command {
	var envName, promql string
	cmd := &cobra.Command{
		Use:   "query [EXPERIMENT.yaml]",
		Short: "Evaluate an experiment's steady-state queries (or any PromQL) now; injects nothing",
		Long: `Runs each steady-state query of the experiment once against its environment's
Prometheus and shows the value, the bounds and whether it is within them, with the
same rules as a run (no data is never read as zero).

  chaosctl query examples/experiments/mesh-reviews-latency.yaml
  chaosctl query --env mesh --promql 'sum(rate(demo_http_requests_total[1m]))'

Exit 0: every check returned data and is within bounds. 1: a check is out of
bounds (a run would be Skipped at pre-check). 3: a query failed or returned no
data (a run would end in Error).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (len(args) == 1) == (promql != "") {
				return exitf(3, "give an experiment file or --promql (with --env), not both")
			}
			cfg, err := safety.LoadConfig(g.config)
			if err != nil {
				return exitf(3, "%v", err)
			}
			var checks []experiment.Check
			if promql != "" {
				checks = []experiment.Check{{Name: "query", Query: promql}}
			} else {
				exp, err := experiment.LoadFile(args[0])
				if err != nil {
					return exitf(3, "%v", err)
				}
				envName, checks = exp.Spec.Environment, exp.Spec.SteadyState
			}
			env, ok := cfg.Env(envName)
			if !ok {
				return exitf(3, "environment %q is not in %s", envName, g.config)
			}
			fmt.Printf("prometheus %s · env %s · %s\n\n", env.Prometheus.URL, envName, time.Now().Format(time.TimeOnly))
			m := wiring.Metrics(env)
			w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(w, "CHECK\tVALUE\tBOUNDS\tRESULT")
			worst := 0
			for _, c := range checks {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				v, err := m.Query(ctx, c.Query)
				cancel()
				bounds := c.Bounds()
				if c.Min == nil && c.Max == nil {
					bounds = "-"
				}
				switch {
				case errors.Is(err, plugins.ErrNoData):
					fmt.Fprintf(w, "%s\t-\t%s\tNO DATA (a run would end in Error)\n", c.Name, bounds)
					worst = 3
				case err != nil:
					fmt.Fprintf(w, "%s\t-\t%s\tERROR: %v\n", c.Name, bounds, err)
					worst = 3
				case bounds != "-" && !c.Within(v):
					fmt.Fprintf(w, "%s\t%g\t%s\tOUT OF BOUNDS (a run would be Skipped)\n", c.Name, v, bounds)
					worst = max(worst, 1)
				default:
					fmt.Fprintf(w, "%s\t%g\t%s\tok\n", c.Name, v, bounds)
				}
			}
			w.Flush()
			if worst != 0 {
				return &ExitError{Code: worst}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&envName, "env", "", "environment to query (with --promql)")
	cmd.Flags().StringVar(&promql, "promql", "", "an ad-hoc PromQL expression instead of an experiment file")
	return cmd
}
