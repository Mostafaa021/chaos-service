// Package file is the local storage provider: JSON files in the state
// directory. It is the default, needs nothing installed, and is right for a
// laptop or a single CI agent. Locks are only visible to processes that share
// the directory, so use a shared provider (sqlserver) when several machines
// run chaos against the same environment.
//
// Layout:
//
//	<dir>/runs/<run-id>.json      one rollback record per run
//	<dir>/reports/<run-id>.json   the JSON report of a run
//	<dir>/locks/<key>.lock        one target lock (JSON)
package file

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

func init() {
	storage.Register("file", func(_ context.Context, p storage.OpenParams) (storage.Store, error) {
		dir := p.Options["dir"]
		if dir == "" {
			dir = p.StateDir
		}
		return Open(dir)
	})
}

// Store keeps everything under one directory.
type Store struct {
	dir string
	// Warnf reports records that ListRuns had to skip (default: stderr).
	Warnf func(format string, a ...any)
}

// Open creates the directory layout if needed.
func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("no directory (set --state-dir or storage.options.dir)")
	}
	for _, sub := range []string{"runs", "reports", "locks"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, fmt.Errorf("state dir: %w", err)
		}
	}
	return &Store{dir: dir, Warnf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, "warning: "+f+"\n", a...) }}, nil
}

func (s *Store) Describe() string { return "file:" + s.dir }
func (s *Store) Close() error     { return nil }

// Now is this machine's clock: the files are only shared by its processes.
func (s *Store) Now(context.Context) (time.Time, error) { return time.Now().UTC(), nil }

// Dir is the root directory (reports written next to the records).
func (s *Store) Dir() string { return s.dir }

// ---- runs ----

func (s *Store) runPath(id string) string { return filepath.Join(s.dir, "runs", id+".json") }

// SaveRun writes the record atomically (temp file + fsync + rename), so a
// crash mid-write never leaves half a record.
func (s *Store) SaveRun(_ context.Context, r *rollback.Record) error {
	r.UpdatedAt = time.Now().UTC()
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.dir, "runs"), s.runPath(r.RunID), b)
}

func (s *Store) LoadRun(_ context.Context, id string) (*rollback.Record, error) {
	b, err := readRetry(s.runPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("run %s: %w", id, storage.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	var r rollback.Record
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("record %s is corrupt: %w", id, err)
	}
	return &r, nil
}

func (s *Store) ListRuns(ctx context.Context, f storage.RunFilter) ([]*rollback.Record, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, "runs"))
	if err != nil {
		return nil, err
	}
	var out []*rollback.Record
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue // skips *.tmp left by a crash mid-write
		}
		r, err := s.LoadRun(ctx, strings.TrimSuffix(name, ".json"))
		if errors.Is(err, storage.ErrNotFound) {
			continue // deleted since ReadDir
		}
		if err != nil {
			// One damaged file must not block every other run: idempotency
			// checks, `runs` and `cleanup --all` all go through here.
			if s.Warnf != nil {
				s.Warnf("skipping run record %s: %v (fix or move the file)", filepath.Join(s.dir, "runs", name), err)
			}
			continue
		}
		out = append(out, r)
	}
	return f.Choose(out)
}

func (s *Store) FindRunByKey(ctx context.Context, key string) (*rollback.Record, error) {
	if key == "" {
		return nil, nil
	}
	all, err := s.ListRuns(ctx, storage.RunFilter{})
	if err != nil {
		return nil, err
	}
	for _, r := range all {
		if r.IdempotencyKey == key {
			return r, nil
		}
	}
	return nil, nil
}

// ---- reports ----

func (s *Store) ReportPath(id string) string { return filepath.Join(s.dir, "reports", id+".json") }

func (s *Store) SaveReport(_ context.Context, id string, report []byte) error {
	return writeAtomic(filepath.Join(s.dir, "reports"), s.ReportPath(id), report)
}

func (s *Store) LoadReport(_ context.Context, id string) ([]byte, error) {
	b, err := readRetry(s.ReportPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("report %s: %w", id, storage.ErrNotFound)
	}
	return b, err
}

// Prune also finds the reports of runs without a record. One whose record can't
// be read stays: nobody knows what that run left behind.
func (s *Store) Prune(ctx context.Context, before time.Time, dryRun bool) (int, error) {
	all, err := s.ListRuns(ctx, storage.RunFilter{})
	if err != nil {
		return 0, err
	}
	var old []string
	for _, r := range all {
		if !r.NeedsCleanup() && r.UpdatedAt.Before(before) {
			old = append(old, r.RunID)
		}
	}
	entries, err := os.ReadDir(filepath.Join(s.dir, "reports"))
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		id, isReport := strings.CutSuffix(e.Name(), ".json")
		info, err := e.Info()
		if !isReport || err != nil || !info.ModTime().Before(before) {
			continue
		}
		if _, err := os.Stat(s.runPath(id)); errors.Is(err, os.ErrNotExist) {
			old = append(old, id)
		}
	}
	if dryRun {
		return len(old), nil
	}
	for n, id := range old {
		for _, p := range []string{s.ReportPath(id), s.runPath(id)} { // what an error leaves is found the next time
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return n, err
			}
		}
	}
	return len(old), nil
}

// ---- locks ----

var unsafeChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func (s *Store) lockPath(key string) string {
	return filepath.Join(s.dir, "locks", unsafeChars.ReplaceAllString(key, "_")+".lock")
}

func (s *Store) TryLock(_ context.Context, key, runID string, ttl time.Duration) (storage.Lock, bool, error) {
	p := s.lockPath(key)
	now := time.Now().UTC()
	want := storage.Lock{Key: key, RunID: runID, AcquiredAt: now, ExpiresAt: now.Add(ttl)}
	if err := createExclusive(p, want); err == nil {
		return want, true, nil
	} else if !errors.Is(err, os.ErrExist) {
		return storage.Lock{}, false, err
	}
	held, err := readLock(p)
	if errors.Is(err, os.ErrNotExist) {
		// Released between our create and our read: try once more.
		if err := createExclusive(p, want); err == nil {
			return want, true, nil
		}
		held, err = readLock(p)
	}
	if err != nil {
		return storage.Lock{}, false, err
	}
	return held, held.RunID == runID, nil
}

// takeoverMutexTTL bounds how long a crashed takeover can block the next one.
const takeoverMutexTTL = 30 * time.Second

// TakeOverLock never moves or deletes the lock file, so a concurrent TryLock
// can never create one in a gap and then lose it. Takeovers of one key are
// serialised by a second, exclusively created file; under it, the lock is
// replaced (atomic rename) only if it still names from.
func (s *Store) TakeOverLock(_ context.Context, key, from, to string, ttl time.Duration) (bool, error) {
	p := s.lockPath(key)
	mu := p + ".takeover"
	now := time.Now().UTC()
	if err := createExclusive(mu, storage.Lock{Key: key, RunID: to, AcquiredAt: now, ExpiresAt: now.Add(takeoverMutexTTL)}); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return false, err
		}
		// Another takeover is in progress. If it crashed, clear its mutex so
		// the next attempt can proceed; either way this one lost.
		if m, err := readLock(mu); err == nil && m.Expired(now) {
			_ = os.Remove(mu)
		}
		return false, nil
	}
	defer os.Remove(mu)
	held, err := readLock(p)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil // released meanwhile: the caller can TryLock again
	}
	if err != nil || held.RunID != from {
		return false, err
	}
	b, err := json.Marshal(storage.Lock{Key: key, RunID: to, AcquiredAt: now, ExpiresAt: now.Add(ttl)})
	if err != nil {
		return false, err
	}
	if err := writeAtomic(filepath.Dir(p), p, b); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) ReleaseLock(_ context.Context, key, runID string) error {
	p := s.lockPath(key)
	held, err := readLock(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if held.RunID != runID {
		return nil
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) ReleaseLocksHeldBy(_ context.Context, runID string) ([]string, error) {
	dir := filepath.Join(s.dir, "locks")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".lock" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		held, err := readLock(p)
		if err != nil || held.RunID != runID {
			continue
		}
		if err := os.Remove(p); err == nil {
			removed = append(removed, held.Key)
		}
	}
	sort.Strings(removed)
	return removed, nil
}

// ---- helpers ----

// createExclusive creates the lock file with its content in one atomic step:
// the content goes to a temp file, which is then hard-linked to the lock path.
// A link fails if the path exists, so exactly one creator wins, and a reader
// can never see a lock file that is empty or half written (os.O_EXCL followed
// by a write would allow both).
func createExclusive(p string, l storage.Lock) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), filepath.Base(p)+".*.new")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return werr
	}
	if err := os.Link(tmp.Name(), p); err != nil {
		var le *os.LinkError
		if errors.As(err, &le) && errors.Is(le.Err, os.ErrExist) {
			return os.ErrExist
		}
		return err
	}
	return nil
}

func readLock(p string) (storage.Lock, error) {
	b, err := readRetry(p)
	if err != nil {
		return storage.Lock{}, err
	}
	var l storage.Lock
	if err := json.Unmarshal(b, &l); err != nil {
		return storage.Lock{}, fmt.Errorf("lock file %s is corrupt: %w", p, err)
	}
	return l, nil
}

// readRetry reads a file, retrying briefly on Windows sharing violations
// (a concurrent rename onto it); "not exist" is returned at once.
func readRetry(p string) ([]byte, error) {
	var err error
	for i := 0; i < 200; i++ {
		var b []byte
		if b, err = os.ReadFile(p); err == nil || errors.Is(err, os.ErrNotExist) {
			return b, err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil, err
}

func writeAtomic(dir, final string, b []byte) error {
	tmp, err := os.CreateTemp(dir, filepath.Base(final)+".*.tmp")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return renameRetry(tmp.Name(), final)
}

// renameRetry retries a rename for up to 2s. On Windows, replacing a file
// fails with "Access is denied" while another process is replacing or reading
// the same file at that instant (two saves of one run: the runner and a
// `cleanup --force`). The conflict lasts microseconds, so a short retry
// resolves it; elsewhere the first attempt succeeds.
func renameRetry(from, to string) error {
	var err error
	for i := 0; i < 200; i++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	os.Remove(from)
	return err
}
