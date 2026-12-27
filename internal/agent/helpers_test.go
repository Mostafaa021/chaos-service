package agent_test

import (
	"context"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// deadRecord injects j's fault and returns the record its agent stored before it died.
func deadRecord(j storage.Job, w *world) *rollback.Record {
	tg := plugins.Target{Kind: "toxiproxy", ID: "payments", Name: "payments"}
	if _, err := w.p.Inject(context.Background(), j.RunID, tg, nil); err != nil {
		w.t.Fatal(err)
	}
	r := &rollback.Record{RunID: j.RunID, Experiment: j.Name, Environment: "mesh", Fault: "fake.fault", Status: "Observing", CreatedAt: time.Now()}
	i := r.AddIntent("fake.fault", tg)
	r.Items[i].State = rollback.ItemApplied
	return r
}
