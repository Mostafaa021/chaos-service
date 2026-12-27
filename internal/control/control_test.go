package control

import (
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/rollback"
)

// The numbers behind "an agent has let go before another one takes over": it
// notices a lost server at a heartbeat, so one renewal comes on top.
func TestAnAgentLetsGoBeforeItsLeaseEnds(t *testing.T) {
	d := DefaultTimings()
	if d.SelfAbort+d.Renew >= d.Lease {
		t.Fatalf("an agent gives up after %s to %s, but its lease ends after %s", d.SelfAbort, d.SelfAbort+d.Renew, d.Lease)
	}
	if d.Lease > rollback.StaleAfter {
		t.Fatalf("a lease of %s outlives a heartbeat (%s)", d.Lease, rollback.StaleAfter)
	}
}
