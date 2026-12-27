// Package rollback keeps the rollback record of a run (design §10–§11) and
// executes rollbacks with retries and a run-ID sweep.
//
// The record is written before every injection, so a crashed CLI can be
// cleaned up by another process with `chaosctl cleanup`. Where it is kept is
// not this package's business: anything implementing Saver will do, and
// internal/storage provides the providers (files, SQL Server, ...).
package rollback

import (
	"context"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
)

// Saver persists a record. Every storage provider implements it; SaveRun sets
// UpdatedAt (the heartbeat that tells cleanup a runner is alive).
type Saver interface {
	SaveRun(ctx context.Context, r *Record) error
}

type ItemState string

const (
	ItemIntent     ItemState = "intent"      // about to inject — may or may not have happened
	ItemApplied    ItemState = "applied"     // injection confirmed
	ItemRolledBack ItemState = "rolled-back" // undo confirmed
	ItemFailed     ItemState = "failed"      // undo failed after all retries
)

// NeedsRollback reports whether the item may still have an active fault.
func (s ItemState) NeedsRollback() bool {
	return s == ItemIntent || s == ItemApplied || s == ItemFailed
}

type Item struct {
	Seq       int            `json:"seq"`
	Plugin    string         `json:"plugin"`
	Target    plugins.Target `json:"target"`
	Undo      plugins.Undo   `json:"undo,omitempty"`
	State     ItemState      `json:"state"`
	Attempts  int            `json:"attempts"`
	LastError string         `json:"lastError,omitempty"`
	UpdatedAt time.Time      `json:"updatedAt"`
}

// Record is everything needed to undo a run, without the process that started it.
type Record struct {
	RunID          string         `json:"runId"`
	IdempotencyKey string         `json:"idempotencyKey,omitempty"`
	Experiment     string         `json:"experiment"`
	Version        string         `json:"version"`
	Environment    string         `json:"environment"`
	Fault          string         `json:"fault"`
	Params         map[string]any `json:"params,omitempty"`
	// Target is the experiment's target spec, so cleanup can find run-scoped
	// state (e.g. the namespace) even with no item recorded.
	Target experiment.Target `json:"target"`
	// KubeContext is the kube context the run used; cleanup must use the same
	// one, not whatever the kubeconfig's current context is by then.
	KubeContext string    `json:"kubeContext,omitempty"`
	Status      string    `json:"status"`
	Final       bool      `json:"final"`
	ExitCode    int       `json:"exitCode"`
	Reason      string    `json:"reason,omitempty"`
	ReportPath  string    `json:"reportPath,omitempty"`
	PID         int       `json:"pid"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	Items       []Item    `json:"items"`
}

// AddIntent appends an item in the intent state and returns its index.
func (r *Record) AddIntent(plugin string, t plugins.Target) int {
	r.Items = append(r.Items, Item{
		Seq: len(r.Items) + 1, Plugin: plugin, Target: t,
		State: ItemIntent, UpdatedAt: time.Now(),
	})
	return len(r.Items) - 1
}

// StaleAfter is how long a non-final record may go without a save before its
// runner is considered dead (runners save at least every observation tick).
const StaleAfter = 60 * time.Second

// Alive reports whether a non-final run still has a live runner. now must come
// from the clock that set UpdatedAt: the store's (storage.Store.Now).
func (r *Record) Alive(now time.Time) bool {
	return !r.Final && now.Sub(r.UpdatedAt) < StaleAfter
}

// Pending returns items that may still have an active fault.
func (r *Record) Pending() []Item {
	var out []Item
	for _, it := range r.Items {
		if it.State.NeedsRollback() {
			out = append(out, it)
		}
	}
	return out
}

// NeedsCleanup reports whether `chaosctl cleanup --all` has to look at this run:
// it never ended, or left a fault behind.
func (r *Record) NeedsCleanup() bool { return !r.Final || r.MayHaveActiveFault() }

// MayHaveActiveFault reports whether a fault of this run may still be active:
// an item was never confirmed rolled back, or the run ended
// NeedsManualIntervention (exit 4: rollback or verification failed).
func (r *Record) MayHaveActiveFault() bool {
	return len(r.Pending()) > 0 || (r.Final && r.ExitCode == 4)
}
