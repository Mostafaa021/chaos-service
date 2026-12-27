package cli

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/kubernetes"
	"github.com/Mostafaa021/chaos-service/internal/report"
	"github.com/Mostafaa021/chaos-service/internal/runner"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/wiring"
)

type runFlags struct {
	idempotencyKey string
	seed           int64
	dryRun         bool
	reportPath     string
	junitPath      string
	kubeContext    string
	jsonEvents     bool
	local          bool
	server         string
	buildURL       string
}

func newRunCmd(g *globalFlags) *cobra.Command {
	f := &runFlags{}
	cmd := &cobra.Command{
		Use:   "run EXPERIMENT",
		Short: "Run an experiment: a file on this computer, or a saved one on the chaos server",
		Long: `Runs one experiment end to end:
  admission → pre-check → resolve targets → inject → observe → roll back → verify.

Without --server, EXPERIMENT is a file and this process is the runner. With
--server, it is the name or the ID of an experiment that is saved in the app: the
server runs it, and this process shows it live and waits for the result. The
token of the pipeline is in $CHAOS_TOKEN.

Ctrl+C (or SIGTERM from Jenkins) aborts the run and ROLLS BACK before exiting.
Exit codes: 0 Passed/DryRun · 1 Failed · 2 Inconclusive/Skipped/Rejected/Cancelled
            3 Error · 4 NeedsManualIntervention (fault may still be active)`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if f.server == "" {
				return runExperiment(g, f, args[0])
			}
			r, err := newRemote(f.server)
			if err != nil {
				return err
			}
			r.jsonEvents = f.jsonEvents
			ctx, stop := abortContext("asking the server to end the run (press Ctrl+C again to stop waiting for it)", "stopped waiting: the server still ends the run", 3)
			defer stop()
			return r.run(ctx, f, args[0])
		},
	}
	cmd.Flags().StringVar(&f.idempotencyKey, "idempotency-key", "", "same key = same run (Jenkins retries never inject twice)")
	cmd.Flags().Int64Var(&f.seed, "seed", 0, "random seed for target selection (0 = random; stored in the report)")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "resolve targets and check metrics, inject nothing")
	cmd.Flags().StringVar(&f.reportPath, "report", "", "write the JSON report here (default <state-dir>/reports/<run-id>.json)")
	cmd.Flags().StringVar(&f.junitPath, "junit", "", "also write a JUnit XML report (for Jenkins)")
	cmd.Flags().StringVar(&f.kubeContext, "kube-context", "", "kube context (must be allowed by the environment)")
	cmd.Flags().BoolVar(&f.jsonEvents, "json-events", false, "print events as JSON lines instead of text")
	cmd.Flags().BoolVar(&f.local, "local", true, "run in this process, as without --server")
	cmd.Flags().StringVar(&f.server, "server", "", "run on the chaos server: the address of the app, such as https://chaos.example.com")
	cmd.Flags().StringVar(&f.buildURL, "build-url", envOr("BUILD_URL", ""), "with --server: page of the build, shown at the run ($BUILD_URL)")
	for _, only := range []string{"local", "dry-run", "kube-context"} { // the agent decides, or a person in the app
		cmd.MarkFlagsMutuallyExclusive("server", only)
	}
	return cmd
}

func runExperiment(g *globalFlags, f *runFlags, path string) error {
	if !f.local {
		return exitf(3, "give --server to run on the chaos server")
	}
	cfg, err := safety.LoadConfig(g.config)
	if err != nil {
		return exitf(3, "%v", err)
	}
	exp, err := experiment.LoadFile(path)
	if err != nil {
		var ve *experiment.ValidationError
		if errors.As(err, &ve) {
			return exitf(2, "Rejected (INVALID_PARAMS): %v", err)
		}
		return exitf(3, "%v", err)
	}
	bg := context.Background()
	store, err := openStore(bg, g, cfg)
	if err != nil {
		return exitf(3, "%v", err)
	}
	defer store.Close()

	// Idempotency (request-flows §5.8): a Jenkins retry returns the first result.
	if prev, err := store.FindRunByKey(bg, f.idempotencyKey); err != nil {
		return exitf(3, "%v", err)
	} else if prev != nil {
		now, err := store.Now(bg)
		if err != nil {
			return exitf(3, "%v", err)
		}
		switch {
		case prev.Final:
			fmt.Printf("idempotency key %q already used by run %s → %s (exit %d): %s\n", f.idempotencyKey, prev.RunID, prev.Status, prev.ExitCode, prev.Reason)
			if prev.ReportPath != "" {
				fmt.Printf("report: %s\n", prev.ReportPath)
			}
			return &ExitError{Code: prev.ExitCode}
		case prev.Alive(now):
			return exitf(2, "Rejected (TARGET_BUSY): run %s with this idempotency key is still in progress", prev.RunID)
		default:
			fmt.Printf("previous run %s with this key died mid-run — cleaning it up first\n", prev.RunID)
			if code := cleanupRecord(bg, cfg, store, prev); code == 4 {
				return exitf(4, "could not clean up previous run %s — see `chaosctl cleanup --run-id %s`", prev.RunID, prev.RunID)
			}
		}
	}

	// An administrator may have made this environment stricter in the web app.
	rules, err := safety.InForce(bg, store, cfg, exp.Spec.Environment)
	if err != nil {
		return exitf(3, "%v", err)
	}
	env, _ := rules.Env(exp.Spec.Environment)
	// Resolve the kube context now, so the record names the cluster actually used.
	kubeCtx := f.kubeContext
	if exp.Spec.Target.Kind == "kubernetes" {
		if c, err := kubernetes.ResolveContext(env.Kubernetes.Kubeconfig, f.kubeContext); err == nil {
			kubeCtx = c
		}
		// The client is built for exactly this context, so a later change of
		// the kubeconfig's current context cannot redirect the run.
	}
	reg := wiring.Registry(env, kubeCtx, cfg.Guardrails.MaxDuration.D())
	runID := newRunID()
	seed := f.seed
	if seed == 0 {
		seed = randomSeed()
	}
	rejected := func(rej *safety.Rejection) error {
		res := &runner.Result{
			RunID: runID, IdempotencyKey: f.idempotencyKey, Experiment: exp.Metadata.Name, Version: exp.Version,
			Environment: exp.Spec.Environment, Fault: exp.FaultType(), Status: runner.StatusRejected,
			Reason: rej.Error(), StartedAt: time.Now(), FinishedAt: time.Now(), Seed: seed,
		}
		res.ExitCode = res.Status.ExitCode()
		writeReports(store, f, res)
		fmt.Print(report.Summary(res))
		return &ExitError{Code: res.ExitCode}
	}

	// Admission (§7): nothing has been touched yet.
	if exp.Spec.Target.Kind == "kubernetes" {
		if kubeCtx == "" {
			return exitf(3, "cannot tell which kube context to use: give --kube-context or set a current context")
		}
		if err := safety.AdmitKubeContext(env, kubeCtx); err != nil {
			rej, _ := safety.AsRejection(err)
			return rejected(rej)
		}
	}
	inj, err := safety.Admit(rules, exp, reg)
	if err == nil {
		err = admitTraffic(env, exp)
	}
	if err != nil {
		if rej, ok := safety.AsRejection(err); ok {
			return rejected(rej)
		}
		return exitf(3, "%v", err)
	}
	var lock *safety.Lock
	if !f.dryRun {
		if err := safety.AdmitKillSwitch(bg, store); err != nil {
			if rej, ok := safety.AsRejection(err); ok {
				return rejected(rej)
			}
			return exitf(3, "%v", err)
		}
		now, err := store.Now(bg)
		if err == nil {
			err = safety.AdmitWindow(env, exp, now)
		}
		if err == nil {
			err = safety.AdmitOwners(bg, store, env, exp)
		}
		if err != nil {
			if rej, ok := safety.AsRejection(err); ok {
				return rejected(rej)
			}
			return exitf(3, "%v", err)
		}
		ttl := exp.Spec.Duration.D() + exp.Spec.Recovery.Within.D() + 10*time.Minute
		lock, err = safety.AcquireLock(bg, store, safety.TargetKey(exp), runID, ttl)
		if err != nil {
			if rej, ok := safety.AsRejection(err); ok {
				return rejected(rej)
			}
			return exitf(3, "%v", err)
		}
	}

	ctx, stop := abortContext("rolling back (press Ctrl+C again to force exit; the fault may then stay active)", "forced exit — run `chaosctl cleanup --all` to remove anything left behind", 4)
	defer stop()

	loadURL := ""
	if exp.Spec.Load != nil {
		loadURL, _ = env.Load.URL(exp.Spec.Load.Params.Target)
	}
	what := "fault " + exp.FaultType()
	if exp.SearchesLimit() {
		what = "searching for the traffic limit"
	}
	fmt.Printf("run %s · %s v%s · env %s · %s · store %s\n", runID, exp.Metadata.Name, exp.Version, exp.Spec.Environment, what, store.Describe())
	res := runner.Run(ctx, runner.Options{
		RunID: runID, IdempotencyKey: f.idempotencyKey, Experiment: exp,
		Injector: inj, Registry: reg, Metrics: wiring.Metrics(env), Store: store,
		Seed: seed, DryRun: f.dryRun, MaxTargets: rules.Guardrails.MaxTargets, KubeContext: kubeCtx,
		Load: wiring.Load(), LoadURL: loadURL,
		OnEvent: func(e runner.Event) {
			if f.jsonEvents {
				b, _ := json.Marshal(e)
				fmt.Println(string(b))
				return
			}
			report.PrintEvent(os.Stdout, e)
		},
	})
	// The target stays locked while a fault may still be active: only a
	// successful `chaosctl cleanup` releases it, and AcquireLock refuses to
	// take it over even after its TTL (the record says NeedsManualIntervention).
	if res.Status == runner.StatusNeedsManualIntervention {
		fmt.Fprintf(os.Stderr, "chaosctl: target stays locked until `chaosctl cleanup --run-id %s` succeeds\n", runID)
	} else if err := lock.Release(bg); err != nil {
		fmt.Fprintf(os.Stderr, "chaosctl: release lock: %v (it expires on its own)\n", err)
	}
	where := writeReports(store, f, res)
	if !f.dryRun {
		if rec, err := store.LoadRun(bg, runID); err == nil {
			rec.ReportPath = where
			_ = store.SaveRun(bg, rec)
		}
	}
	fmt.Println()
	fmt.Print(report.Summary(res))
	if where != "" {
		fmt.Printf("  report     : %s\n", where)
	}
	if res.ExitCode != 0 {
		return &ExitError{Code: res.ExitCode}
	}
	return nil
}

// admitTraffic applies the limit of the config file: a limit set in the app
// belongs to the server.
func admitTraffic(env safety.Environment, exp *experiment.Experiment) error {
	if exp.Spec.Load == nil {
		return nil
	}
	return safety.AdmitTraffic(exp, env.Load.Limit(nil))
}

// writeReports stores the JSON report (always), writes it to --report too if
// given, and writes JUnit if asked. Returns where the report can be found.
func writeReports(st storage.Store, f *runFlags, res *runner.Result) string {
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "chaosctl: encode report: %v\n", err)
		return ""
	}
	where := reportLocation(st, res.RunID, f.reportPath)
	if err := st.SaveReport(context.Background(), res.RunID, b); err != nil {
		fmt.Fprintf(os.Stderr, "chaosctl: store report: %v\n", err)
		where = f.reportPath
	}
	if f.reportPath != "" {
		if err := report.WriteJSON(f.reportPath, res); err != nil {
			fmt.Fprintf(os.Stderr, "chaosctl: write report: %v\n", err)
		}
	}
	if f.junitPath != "" {
		if err := report.WriteJUnit(f.junitPath, res); err != nil {
			fmt.Fprintf(os.Stderr, "chaosctl: write junit: %v\n", err)
		}
	}
	return where
}

// abortContext is cancelled by the first Ctrl+C / SIGTERM (→ abort + rollback).
// A second one exits at once with code: in this process that leaves the record for
// cleanup.
func abortContext(first, second string, code int) (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		n := 0
		for range ch {
			n++
			if n == 1 {
				fmt.Fprintln(os.Stderr, "\nchaosctl: abort requested — "+first)
				cancel()
				continue
			}
			fmt.Fprintln(os.Stderr, "chaosctl: "+second)
			os.Exit(code)
		}
	}()
	// After signal.Stop no more signals are sent on ch, so closing it is safe
	// and ends the goroutine above (it would otherwise wait forever).
	return ctx, func() { signal.Stop(ch); close(ch); cancel() }
}

func newRunID() string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return "r" + time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func randomSeed() int64 {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	s := int64(binary.LittleEndian.Uint64(b) >> 1)
	if s == 0 {
		s = 1
	}
	return s
}
