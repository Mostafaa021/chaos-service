package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Mostafaa021/chaos-service/internal/notify"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/watchdog"
	"github.com/Mostafaa021/chaos-service/internal/wiring"
)

func newWatchdogCmd(g *globalFlags) *cobra.Command {
	var listen string
	var envs []string
	cmd := &cobra.Command{
		Use:   "watchdog",
		Short: "Remove faults whose run is gone, without the server or a database",
		Long: `Every fault carries an end time a little after its planned end. The watchdog looks
every 15 seconds and removes the faults that are still there after it: their agent
or "chaosctl run" is gone. Run one next to the agents, with the same config file.

GET /healthz on --listen answers 200 while it can reach everything it watches.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			cfg, err := safety.LoadConfig(g.config)
			if err != nil {
				return exitf(3, "%v", err)
			}
			watches, err := watchesFor(cfg, envs)
			if err != nil {
				return exitf(3, "%v", err)
			}
			l, err := net.Listen("tcp", listen)
			if err != nil {
				return exitf(3, "%v", err)
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			log := newLogger()
			w := &watchdog.Watchdog{Watches: watches, Log: log}
			if sender, err := messages(cfg, log); err != nil {
				log.Warn("no messages to people", "err", err) // cleaning up matters more
			} else if sender != nil {
				b := &notify.Background{Sender: sender, Log: log}
				b.Start(ctx)
				w.Removed = func(watch string, f plugins.Leftover, late time.Duration) { b.Add(removedNotice(watch, f, late)) }
			}
			srv := &http.Server{Handler: w.Handler(), ReadHeaderTimeout: 10 * time.Second}
			go func() {
				if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
					log.Error("health address", "err", err) // cleaning up goes on
				}
			}()
			for _, x := range watches {
				log.Info("watching", "watch", x.Name)
			}
			w.Run(ctx)
			_ = srv.Close()
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", envOr("CHAOS_WATCHDOG_LISTEN", "127.0.0.1:8091"), "address of the health check ($CHAOS_WATCHDOG_LISTEN)")
	cmd.Flags().StringSliceVar(&envs, "env", nil, "environments to watch (default: all in the config file)")
	return cmd
}

// watchesFor finds the faults that need a watchdog: those allowed in an
// environment that don't end by themselves.
func watchesFor(cfg *safety.Config, envs []string) ([]watchdog.Watch, error) {
	if len(envs) == 0 {
		envs = cfg.EnvNames()
	}
	var out []watchdog.Watch
	for _, name := range envs {
		env, ok := cfg.Env(name)
		if !ok {
			return nil, fmt.Errorf("environment %q is not in the config file", name)
		}
		faults, seen := cfg.FaultsIn(env), map[string]bool{}
		for _, inj := range wiring.Registry(env, "", 0).All() {
			x, ok := inj.(plugins.Expirer)
			info := inj.Info()
			// One fault finds what all faults on its platform left behind.
			if !ok || !slices.Contains(faults, info.Name) || seen[info.TargetKind] || info.TargetKind == "toxiproxy" && env.Toxiproxy.URL == "" {
				continue
			}
			seen[info.TargetKind] = true
			out = append(out, watchdog.Watch{Name: name + " " + info.TargetKind, Fault: x})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("nothing to watch: no environment allows a fault that would stay by itself")
	}
	return out, nil
}
