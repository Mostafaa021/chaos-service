package cli

import (
	"strings"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/safety"
)

// Review finding: a typo in --fault must be refused, not swept as "clean".
func TestLostRecordRejectsUnknownFault(t *testing.T) {
	cfg := &safety.Config{Environments: map[string]safety.Environment{"mesh": {}}}
	if _, err := lostRecord(cfg, "r1", "docker.container_stop", ""); err == nil || !strings.Contains(err.Error(), "unknown fault type") {
		t.Fatalf("typo in --fault: got %v, want an unknown fault type error", err)
	}
	rec, err := lostRecord(cfg, "r1", "docker.container-stop", "")
	if err != nil || rec.Fault != "docker.container-stop" || rec.Environment != "mesh" {
		t.Fatalf("valid fault: %+v %v", rec, err)
	}
}
