package cli

import (
	"strings"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/safety"
)

func TestTheWatchdogWatchesOnlyFaultsThatWouldStay(t *testing.T) {
	cfg, err := safety.LoadConfig("../../examples/server/chaosctl.cluster.yaml")
	if err != nil {
		t.Fatal(err)
	}
	names := func(envs ...string) string {
		ws, err := watchesFor(cfg, envs)
		if err != nil {
			return err.Error()
		}
		var out []string
		for _, w := range ws {
			out = append(out, w.Name)
		}
		return strings.Join(out, ", ")
	}
	const mesh = "mesh docker, mesh toxiproxy"
	if got := names(); got != mesh {
		t.Errorf("all: %s", got) // Chaos Mesh ends its faults by itself, a killed pod is replaced
	}
	if got := names("mesh"); got != mesh {
		t.Errorf("mesh: %s", got)
	}
	if got := names("cluster"); !strings.Contains(got, "nothing to watch") {
		t.Errorf("cluster: %s", got)
	}
	if got := names("typo"); !strings.Contains(got, `"typo" is not in the config`) {
		t.Errorf("typo: %s", got)
	}
}
