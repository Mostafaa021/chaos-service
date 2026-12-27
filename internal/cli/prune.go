package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// A pipeline that starts a run again with the same key gets the result of the
// first one, as long as its record exists. So the newest runs always stay.
const minPruneAge = 24 * time.Hour

// The server can't reach the targets, so in its container `cleanup` is no help.
const howToCleanUp = "  undo it with `chaosctl cleanup --all`, or on the page Needs attention if the app started it\n"

func newPruneCmd(g *globalFlags) *cobra.Command {
	var olderThan string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "prune --older-than 90d",
		Short: "Remove old runs with their reports from the store",
		Long: `Removes every run that ended before the given time: its record, its report and,
if a chaos server uses the same database, its entry in the results and its events.
This can't be undone. Try it with --dry-run first.

A run that never ended, or whose fault may still be active, always stays, because
its record is what undoes the fault. The audit log and saved experiments stay, too.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			age, err := parseAge(olderThan)
			if err != nil {
				return exitf(3, "--older-than: %v", err)
			}
			return withStore(g, func(ctx context.Context, store storage.Store) error {
				ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
				defer stop()
				return prune(ctx, os.Stdout, store, age, dryRun)
			})
		},
	}
	cmd.Flags().StringVar(&olderThan, "older-than", "", "how long ago a run must have ended, such as 90d or 36h (at least 1d)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only say how many runs would be removed")
	_ = cmd.MarkFlagRequired("older-than")
	return cmd
}

// withStore opens the store for a command that needs nothing else.
func withStore(g *globalFlags, fn func(context.Context, storage.Store) error) error {
	cfg, err := loadConfigOptional(g)
	if err != nil {
		return exitf(3, "%v", err)
	}
	ctx := context.Background()
	store, err := openStore(ctx, g, cfg)
	if err != nil {
		return exitf(3, "%v", err)
	}
	defer store.Close()
	if err := fn(ctx, store); err != nil {
		return exitf(3, "%v", err)
	}
	return nil
}

// parseAge reads a duration that may be given in days.
func parseAge(s string) (time.Duration, error) {
	var d time.Duration
	var err error
	if days, ok := strings.CutSuffix(s, "d"); ok {
		var n int
		n, err = strconv.Atoi(days)
		d = time.Duration(min(max(n, 0), 36500)) * 24 * time.Hour // more would overflow
	} else {
		d, err = time.ParseDuration(s)
	}
	if err != nil {
		return 0, fmt.Errorf("%q is not a time such as 90d or 36h", s)
	}
	if d < minPruneAge {
		return 0, fmt.Errorf("at least 1d: a pipeline that starts a run again must still find the first one")
	}
	return d, nil
}

func prune(ctx context.Context, w io.Writer, store storage.Store, age time.Duration, dryRun bool) error {
	now, err := store.Now(ctx)
	if err != nil {
		return err
	}
	before := now.Add(-age)
	open, err := store.ListRuns(ctx, storage.RunFilter{NeedsCleanup: true})
	if err != nil {
		return err
	}
	n, err := store.Prune(ctx, before, dryRun)
	when := before.Local().Format("2 Jan 2006, 15:04 MST")
	done := "removed"
	if dryRun {
		done = "would remove"
	}
	if n > 0 || err == nil {
		fmt.Fprintf(w, "%s %d run(s) that ended before %s, with their reports (%s)\n", done, n, when, store.Describe())
	}
	if n > 0 && !dryRun {
		if cs, ok := storage.Control(store); ok {
			// Also after Ctrl+C: what is gone by then belongs into the log.
			if e := cs.Audit(context.WithoutCancel(ctx), storage.AuditEntry{User: "system:prune", Action: "runs.prune", Object: "runs", Detail: fmt.Sprintf("%d that ended before %s", n, before.UTC().Format("2006-01-02 15:04 UTC"))}); e != nil {
				fmt.Fprintf(w, "warning: this is not in the audit log: %v\n", e)
			}
		}
	}
	if err != nil {
		return err
	}
	var kept []string
	for _, r := range open {
		if r.UpdatedAt.Before(before) {
			kept = append(kept, r.RunID)
		}
	}
	if len(kept) > 0 {
		fmt.Fprintf(w, "kept %d older run(s) that never ended or whose fault may still be active: %s\n%s", len(kept), someOf(kept), howToCleanUp)
	}
	return nil
}

func someOf(ids []string) string {
	const most = 10
	if len(ids) <= most {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(ids[:most], ", "), len(ids)-most)
}

func newRunsCmd(g *globalFlags) *cobra.Command {
	var f storage.RunFilter
	cmd := &cobra.Command{
		Use:   "runs",
		Short: "List the newest runs, and older ones page by page",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if f.Limit < 0 {
				return exitf(3, "--limit must be 0 (all) or more")
			}
			return withStore(g, func(ctx context.Context, store storage.Store) error {
				return printRuns(ctx, os.Stdout, store, f)
			})
		},
	}
	cmd.Flags().IntVar(&f.Limit, "limit", 50, "how many; 0 = all")
	cmd.Flags().StringVar(&f.Before, "before", "", "only runs that began before this one (its ID)")
	return cmd
}

func printRuns(ctx context.Context, out io.Writer, store storage.Store, f storage.RunFilter) error {
	limit := f.Limit
	if limit > 0 {
		f.Limit++ // one more tells whether there is another page
	}
	recs, err := store.ListRuns(ctx, f)
	if err != nil {
		return err
	}
	more := limit > 0 && len(recs) > limit
	if more {
		recs = recs[:limit]
	}
	open, err := store.ListRuns(ctx, storage.RunFilter{NeedsCleanup: true})
	if err != nil {
		return err
	}
	now, err := store.Now(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "RUN\tEXPERIMENT\tSTATUS\tEXIT\tPENDING\tUPDATED")
	shown := map[string]bool{}
	for _, r := range recs {
		shown[r.RunID] = true
		status := r.Status
		switch {
		case !r.Final && r.Alive(now):
			status += " (running)"
		case !r.Final:
			status += " (DEAD — run cleanup)"
		case r.MayHaveActiveFault():
			status += " (fault may be active — run cleanup)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%d\t%s\n", r.RunID, r.Experiment, status, r.ExitCode, len(r.Pending()), r.UpdatedAt.Format(time.DateTime))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if more {
		fmt.Fprintf(out, "older runs: chaosctl runs --before %s\n", recs[len(recs)-1].RunID)
	}
	// A page must not hide what somebody still has to do.
	var hidden []string
	for _, r := range open {
		if !shown[r.RunID] && !r.Alive(now) {
			hidden = append(hidden, r.RunID)
		}
	}
	if len(hidden) > 0 {
		fmt.Fprintf(out, "not in this list: %d run(s) never ended or may still have an active fault: %s\n%s", len(hidden), someOf(hidden), howToCleanUp)
	}
	return nil
}
