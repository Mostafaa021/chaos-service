package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Mostafaa021/chaos-service/internal/agent"
	"github.com/Mostafaa021/chaos-service/internal/api"
	"github.com/Mostafaa021/chaos-service/internal/control"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/plugins/injector/kubernetes"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/wiring"
)

// openControl opens the configured storage and requires its control half.
func openControl(ctx context.Context, g *globalFlags, cfg *safety.Config) (storage.ControlStore, error) {
	st, err := openStore(ctx, g, cfg)
	if err != nil {
		return nil, err
	}
	cs, ok := storage.Control(st)
	if !ok {
		st.Close()
		return nil, fmt.Errorf("storage %s can't run the server: it has no shared queue. Set storage.provider to sqlserver", st.Describe())
	}
	return cs, nil
}

func newLogger() *slog.Logger {
	level := slog.LevelInfo
	if os.Getenv("CHAOS_LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

func newServeCmd(g *globalFlags) *cobra.Command {
	var listen, publicURL string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the chaos server: accounts, experiments, the run queue and the HTTP API",
		Long: `Runs the HTTP API that the web app and the agents use. The server never touches
a target itself: start at least one "chaosctl agent" per environment.

It needs storage.provider: sqlserver, and for every environment that should run
experiments an agentTokenEnv whose variable holds a random token.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			l, err := net.Listen("tcp", listen)
			if err != nil {
				return exitf(3, "%v", err)
			}
			defer l.Close()
			if err := serve(ctx, g, l, publicURL, newLogger()); err != nil {
				return exitf(3, "%v", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", envOr("CHAOS_LISTEN", ":8080"), "address to listen on ($CHAOS_LISTEN)")
	cmd.Flags().StringVar(&publicURL, "public-url", envOr("CHAOS_PUBLIC_URL", ""), "address people open in the browser, e.g. https://chaos.example.com ($CHAOS_PUBLIC_URL)")
	return cmd
}

func serve(ctx context.Context, g *globalFlags, l net.Listener, publicURL string, log *slog.Logger) error {
	cfg, err := safety.LoadConfig(g.config)
	if err != nil {
		return err
	}
	tokens := map[string]string{}
	for _, name := range cfg.EnvNames() {
		env, _ := cfg.Env(name)
		if env.AgentTokenEnv == "" {
			log.Warn("no agent can serve this environment: agentTokenEnv is not set", "environment", name)
			continue
		}
		if tokens[name] = os.Getenv(env.AgentTokenEnv); tokens[name] == "" {
			return fmt.Errorf("environment %s: variable %s is empty", name, env.AgentTokenEnv)
		}
	}
	store, err := openControl(ctx, g, cfg)
	if err != nil {
		return err
	}
	defer store.Close()
	svc := &control.Service{
		Store: store, Config: cfg, Timings: control.DefaultTimings(), Log: log,
		Plugins: func(name string) *plugins.Registry {
			env, _ := cfg.Env(name)
			return wiring.Registry(env, "", cfg.Guardrails.MaxDuration.D())
		},
	}
	h, err := api.New(api.Options{
		Service: svc, Accounts: &control.Accounts{Store: store, Audit: svc.Audit},
		PublicURL: publicURL, AgentTokens: tokens, Closing: ctx.Done(),
	})
	if err != nil {
		return err
	}
	if users, err := store.ListUsers(ctx); err == nil && len(users) == 0 {
		log.Warn("there is no account yet: create one with `chaosctl user add NAME --role admin`")
	}
	go svc.Reap(ctx)
	go (&control.Scheduler{Service: svc}).Run(ctx)
	if sender, err := messages(cfg, log); err != nil {
		return err
	} else if sender != nil {
		go (&control.Announcer{Service: svc, Sender: sender, PublicURL: publicURL}).Run(ctx)
	}

	// No WriteTimeout or ReadTimeout: they would cut live event streams. The
	// handlers set their own deadlines.
	srv := &http.Server{Handler: h.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	log.Info("server ready", "listen", l.Addr().String(), "publicUrl", publicURL, "storage", store.Describe(), "version", Version)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	log.Info("stopping; runs go on in their agents")
	stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(stop); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

func newAgentCmd(g *globalFlags) *cobra.Command {
	var server, name, kubeContext string
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Run queued experiments next to their targets",
		Long: `Asks the chaos server for work and runs it here, where Docker, Toxiproxy,
Kubernetes and Prometheus can be reached. It only makes outgoing calls.

The token comes from $CHAOS_AGENT_TOKEN. It decides which environment this agent
serves, and that environment must be in the config file. On SIGTERM the agent
rolls back what is running before it exits, so give it time to stop.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			cfg, err := safety.LoadConfig(g.config)
			if err != nil {
				return exitf(3, "%v", err)
			}
			token := os.Getenv("CHAOS_AGENT_TOKEN")
			if token == "" {
				return exitf(3, "CHAOS_AGENT_TOKEN is empty")
			}
			u, err := url.Parse(server)
			if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
				return exitf(3, "--server %q must be http(s)://host[:port]", server)
			}
			log := newLogger()
			if u.Scheme == "http" {
				log.Warn("the agent token travels unencrypted: only use http inside one machine, pod or private container network", "server", server)
			}
			if name == "" {
				if name, err = os.Hostname(); err != nil {
					return exitf(3, "%v (give --name)", err)
				}
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			a := &agent.Agent{Server: server, Token: token, Name: name, Version: Version, Config: cfg, Log: log, Platform: agent.Platform{
				Registry: func(env safety.Environment, kubeCtx string) *plugins.Registry {
					return wiring.Registry(env, kubeCtx, cfg.Guardrails.MaxDuration.D())
				},
				Metrics: wiring.Metrics,
				Load:    wiring.Load(),
				KubeContext: func(env safety.Environment) (string, error) {
					return kubernetes.ResolveContext(env.Kubernetes.Kubeconfig, kubeContext)
				},
				Cluster: func(ctx context.Context, env safety.Environment) (string, error) {
					c, err := kubernetes.ResolveContext(env.Kubernetes.Kubeconfig, kubeContext)
					if err != nil {
						return "", err
					}
					ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
					defer cancel()
					return wiring.ClusterID(ctx, env, c)
				},
			}}
			if err := a.Run(ctx); err != nil {
				return exitf(3, "%v", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&server, "server", envOr("CHAOS_SERVER_URL", ""), "address of the chaos server ($CHAOS_SERVER_URL)")
	cmd.Flags().StringVar(&name, "name", envOr("CHAOS_AGENT_NAME", ""), "name shown to people (default: host name) ($CHAOS_AGENT_NAME)")
	cmd.Flags().StringVar(&kubeContext, "kube-context", "", "kube context for Kubernetes faults (default: the kubeconfig's current one; must be allowed by the config)")
	return cmd
}

func newUserCmd(g *globalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "user", Short: "Manage accounts of the chaos server directly in its database"}
	var role string
	with := func(fn func(ctx context.Context, a *control.Accounts, password string) error) error {
		cfg, err := safety.LoadConfig(g.config)
		if err != nil {
			return exitf(3, "%v", err)
		}
		ctx := context.Background()
		store, err := openControl(ctx, g, cfg)
		if err != nil {
			return exitf(3, "%v", err)
		}
		defer store.Close()
		password, err := readPassword()
		if err != nil {
			return exitf(3, "%v", err)
		}
		svc := &control.Service{Store: store, Log: newLogger()}
		if err := fn(ctx, &control.Accounts{Store: store, Audit: svc.Audit}, password); err != nil {
			return exitf(2, "%v", err)
		}
		return nil
	}
	add := &cobra.Command{
		Use: "add NAME", Short: "Add an account; asks for the password (or reads it from stdin)", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if role == control.RolePipeline {
				return exitf(2, "add the account of a pipeline on the page Users of the app: there it gets its token")
			}
			return with(func(ctx context.Context, a *control.Accounts, pw string) error {
				u, err := a.CreateUser(ctx, "chaosctl", args[0], role, pw)
				if err == nil {
					fmt.Printf("added %s (%s)\n", u.Name, u.Role)
				}
				return err
			})
		},
	}
	add.Flags().StringVar(&role, "role", control.RoleViewer, "viewer, engineer or admin")
	reset := &cobra.Command{
		Use: "reset-password NAME", Short: "Set a new password, enable the account and end its sessions", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return with(func(ctx context.Context, a *control.Accounts, pw string) error {
				off := false
				_, err := a.ChangeUser(ctx, "chaosctl", args[0], control.UserChange{Password: &pw, Disabled: &off})
				if err == nil {
					fmt.Printf("new password set for %s\n", args[0])
				}
				return err
			})
		},
	}
	cmd.AddCommand(add, reset)
	return cmd
}

// readPassword never takes the password from an argument: those end up in the
// shell history and in process lists.
func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	ask := func(prompt string) (string, error) {
		fmt.Fprint(os.Stderr, prompt)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	a, err := ask("Password: ")
	if err != nil {
		return "", err
	}
	b, err := ask("Again: ")
	if err == nil && a != b {
		err = errors.New("the two passwords differ")
	}
	return a, err
}
