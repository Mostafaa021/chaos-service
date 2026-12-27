package wiring

import (
	"fmt"

	"github.com/Mostafaa021/chaos-service/internal/notify"
	"github.com/Mostafaa021/chaos-service/internal/notify/msteams"
	"github.com/Mostafaa021/chaos-service/internal/safety"
)

// Messages builds the sender of messages to people, or nil if there is none.
// notes says in words what is missing. It never repeats an address.
func Messages(cfg safety.NotifyConfig, getenv func(string) string) (s notify.Sender, notes []string, err error) {
	t := cfg.MSTeams
	if t == nil {
		return nil, []string{"no messages to people: there is no notify part in the config file"}, nil
	}
	common := getenv(t.WebhookEnv)
	if common == "" {
		return nil, []string{fmt.Sprintf("no messages to Microsoft Teams: variable %s is empty", t.WebhookEnv)}, nil
	}
	teams := map[string]string{}
	for team, name := range t.Teams {
		if v := getenv(name); v != "" {
			teams[team] = v
		} else {
			notes = append(notes, fmt.Sprintf("messages for team %s go to the common channel: variable %s is empty", team, name))
		}
	}
	sender, err := msteams.New(common, teams)
	if err != nil {
		return nil, notes, err // not sender: a nil *Sender would not be a nil interface
	}
	return sender, notes, nil
}
