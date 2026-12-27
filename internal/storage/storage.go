// Package storage is the persistence port of chaosctl (design §5.9, §33).
//
// Everything chaosctl must remember outlives the process that wrote it:
//   - run records: what was injected where, so a crashed run can be rolled back
//     by another process (the rollback promise depends on it);
//   - target locks: one run per target at a time, across every machine that
//     shares the store;
//   - reports: the full timeline of every run, for audit and the Phase 2 UI.
//
// The interface speaks only in those terms (no tables, no queries), so any
// database can implement it: relational (SQL Server, PostgreSQL), document
// (MongoDB, Cosmos DB), key-value (Redis) or graph (Neo4j). A provider is
// correct when it passes the shared conformance suite in storage/storagetest.
//
// Providers register themselves by name (see Register) and are chosen in
// chaosctl.yaml:
//
//	storage:
//	  provider: sqlserver          # or: file (default)
//	  dsnEnv: CHAOSCTL_SQLSERVER_DSN
package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/rollback"
)

// ErrNotFound is returned when a run or report does not exist.
var ErrNotFound = errors.New("not found")

// Lock is one target lock as stored.
type Lock struct {
	Key        string    `json:"key"`
	RunID      string    `json:"runId"`
	AcquiredAt time.Time `json:"acquiredAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// Expired reports whether the lock outlived its TTL (its holder may be dead).
func (l Lock) Expired(now time.Time) bool { return !now.Before(l.ExpiresAt) }

// Store is everything chaosctl persists. Every method must be safe for
// concurrent use by several processes on several machines when the provider is
// shared (a database), and by several processes on one machine for local
// providers (files).
type Store interface {
	// SaveRun inserts or replaces a run record with all its items, atomically:
	// a reader sees either the old or the new record, never a mix. It sets
	// r.UpdatedAt to now; that write is the runner's heartbeat.
	SaveRun(ctx context.Context, r *rollback.Record) error
	// LoadRun returns ErrNotFound if the run does not exist.
	LoadRun(ctx context.Context, runID string) (*rollback.Record, error)
	// ListRuns returns the runs that f chooses, newest first (by CreatedAt). Fewer
	// than f.Limit means that there are no more: a run that can't be read doesn't
	// count. ErrNotFound if there is no run f.Before.
	ListRuns(ctx context.Context, f RunFilter) ([]*rollback.Record, error)
	// FindRunByKey returns the newest run with this idempotency key, or nil, nil.
	FindRunByKey(ctx context.Context, key string) (*rollback.Record, error)

	// SaveReport stores the JSON report of a run (insert or replace).
	SaveReport(ctx context.Context, runID string, report []byte) error
	// LoadReport returns ErrNotFound if there is no report.
	LoadReport(ctx context.Context, runID string) ([]byte, error)

	// Prune removes everything about the runs that ended before the given time
	// (by the clock of Now), and returns how many. A run that was refused has only
	// a report: it ended when that was saved. A run that NeedsCleanup is never
	// removed, however old it is: its record is what undoes the fault. dryRun
	// only counts. After an error, n runs are gone, and calling it again does the rest.
	Prune(ctx context.Context, before time.Time, dryRun bool) (n int, err error)

	// TryLock takes key for runID if nobody holds it. It never takes over a
	// lock, even an expired one: it returns the current holder instead and the
	// caller decides (safety.AcquireLock). acquired=true also when runID
	// already holds it.
	TryLock(ctx context.Context, key, runID string, ttl time.Duration) (holder Lock, acquired bool, err error)
	// TakeOverLock moves key from fromRunID to toRunID only if fromRunID still
	// holds it (compare-and-swap). ok=false means someone else got there first.
	TakeOverLock(ctx context.Context, key, fromRunID, toRunID string, ttl time.Duration) (ok bool, err error)
	// ReleaseLock removes key if runID holds it. Releasing a lock that is not
	// held, or held by someone else, is a no-op.
	ReleaseLock(ctx context.Context, key, runID string) error
	// ReleaseLocksHeldBy removes every lock runID holds and returns their keys.
	ReleaseLocksHeldBy(ctx context.Context, runID string) ([]string, error)

	// Now is the clock locks and heartbeats are written and judged by. A shared
	// provider returns the database's time, so machines whose clocks drift
	// still agree on whether a lock expired or a runner is alive.
	Now(ctx context.Context) (time.Time, error)

	// Describe names the store for humans, e.g. "file:.chaosctl" or "sqlserver:chaos@db01".
	Describe() string
	Close() error
}

// RunFilter chooses runs. The zero value means all of them.
type RunFilter struct {
	NeedsCleanup bool   // only those (rollback.Record.NeedsCleanup)
	Before       string // the ID of a run: only those that began before it
	Limit        int    // the newest ones; 0 = no limit
}

// Choose does the work of ListRuns for a provider that has all runs in memory.
func (f RunFilter) Choose(all []*rollback.Record) ([]*rollback.Record, error) {
	slices.SortFunc(all, func(a, b *rollback.Record) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(a.RunID, b.RunID))
	})
	if f.Before != "" {
		i := slices.IndexFunc(all, func(r *rollback.Record) bool { return r.RunID == f.Before })
		if i < 0 {
			return nil, fmt.Errorf("run %s: %w", f.Before, ErrNotFound)
		}
		all = all[i+1:]
	}
	if f.NeedsCleanup {
		all = slices.DeleteFunc(all, func(r *rollback.Record) bool { return !r.NeedsCleanup() })
	}
	if f.Limit > 0 && len(all) > f.Limit {
		all = all[:f.Limit]
	}
	return all, nil
}

// Config selects and configures a provider. Secrets never live in the YAML:
// the connection string is read from the environment variable named by DSNEnv.
type Config struct {
	Provider string `yaml:"provider"` // file (default) | sqlserver | any registered name
	DSNEnv   string `yaml:"dsnEnv,omitempty"`
	// Options are provider-specific settings (e.g. schema, database name).
	Options map[string]string `yaml:"options,omitempty"`
}

// OpenParams is what a provider factory receives.
type OpenParams struct {
	DSN      string            // connection string, already read from DSNEnv
	StateDir string            // the CLI's --state-dir (local providers keep data there)
	Options  map[string]string // Config.Options
}

// Factory opens a store. It must create its schema if missing (idempotent). If
// it lacks the rights for that, its error says what an administrator must do.
type Factory func(ctx context.Context, p OpenParams) (Store, error)

var (
	mu        sync.RWMutex
	factories = map[string]Factory{}
	scripts   = map[string]Script{}
)

// Register makes a provider available by name. Providers call it from init(),
// and the binary selects which providers it includes with blank imports.
func Register(name string, f Factory) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := factories[name]; dup {
		panic("storage: provider registered twice: " + name)
	}
	factories[name] = f
}

// Script returns what a database administrator can run to set up the storage,
// instead of letting chaosctl do it with a login that may create tables.
type Script func(options map[string]string) (string, error)

// RegisterScript is for providers that need such a set-up.
func RegisterScript(name string, s Script) {
	mu.Lock()
	defer mu.Unlock()
	scripts[name] = s
}

// SetupScript returns the script of the configured provider.
func SetupScript(c Config) (string, error) {
	mu.RLock()
	s, ok := scripts[c.Provider]
	mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("storage provider %q has no script for its set-up", cmp.Or(c.Provider, "file"))
	}
	return s(c.Options)
}

// Providers lists the registered provider names.
func Providers() []string {
	mu.RLock()
	defer mu.RUnlock()
	n := make([]string, 0, len(factories))
	for k := range factories {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// Open opens the configured provider. getenv is os.Getenv (a parameter for tests).
func Open(ctx context.Context, c Config, stateDir string, getenv func(string) string) (Store, error) {
	name := c.Provider
	if name == "" {
		name = "file"
	}
	mu.RLock()
	f, ok := factories[name]
	mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("storage provider %q is not available (have: %s)", name, strings.Join(Providers(), ", "))
	}
	p := OpenParams{StateDir: stateDir, Options: c.Options}
	if c.DSNEnv != "" {
		p.DSN = getenv(c.DSNEnv)
		if p.DSN == "" {
			return nil, fmt.Errorf("storage provider %s: environment variable %s is empty", name, c.DSNEnv)
		}
	}
	s, err := f(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("storage provider %s: %w", name, err)
	}
	return s, nil
}
