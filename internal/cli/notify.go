package cli

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Mostafaa021/chaos-service/internal/notify"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/wiring"
)

// messages returns the sender of messages to people, or nil if there is none,
// and says why in the log.
func messages(cfg *safety.Config, log *slog.Logger) (notify.Sender, error) {
	s, notes, err := wiring.Messages(cfg.Notify, os.Getenv)
	for _, n := range notes {
		log.Info(n)
	}
	return s, err
}

func removedNotice(watch string, f plugins.Leftover, late time.Duration) notify.Notice {
	n := notify.Notice{
		Level: notify.Problem, Title: "Forgotten fault removed",
		Text: "The part that ran this experiment is gone, so the watchdog removed its fault. Check that the agent is running.",
		Facts: []notify.Fact{{Name: "Where", Value: watch}, {Name: "What", Value: f.What},
			{Name: "Run", Value: f.RunID}, {Name: "After its end time", Value: late.Round(time.Second).String()}},
	}
	return n
}

func newNotifyCmd(g *globalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "notify", Short: "Messages to people, such as Microsoft Teams"}
	var team string
	test := &cobra.Command{
		Use:   "test",
		Short: "Send a test message to the channel in the config file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := safety.LoadConfig(g.config)
			if err != nil {
				return exitf(3, "%v", err)
			}
			sender, notes, err := wiring.Messages(cfg.Notify, os.Getenv)
			for _, n := range notes {
				fmt.Fprintln(os.Stderr, n)
			}
			if err != nil {
				return exitf(3, "%v", err)
			}
			if sender == nil {
				return exitf(3, "nothing sent")
			}
			n := notify.Notice{Title: "Test message from Chaos", Text: "Messages about experiments will arrive in this channel."}
			if err := sender.Send(context.Background(), team, n); err != nil {
				return exitf(3, "%v", err)
			}
			where := "the common channel"
			for name, env := range cfg.Notify.MSTeams.Teams {
				if strings.EqualFold(name, team) && os.Getenv(env) != "" {
					where = "the channel of team " + name
				}
			}
			fmt.Fprintln(cmd.OutOrStdout(), "sent to "+where)
			return nil
		},
	}
	test.Flags().StringVar(&team, "team", "", "send it as a request for the approval of this team: to its own channel, else to the common one")
	cmd.AddCommand(test)
	return cmd
}
