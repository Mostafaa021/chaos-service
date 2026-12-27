package control

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// Roles, from least to most (request-flows §3).
const (
	RoleViewer   = "viewer"
	RoleEngineer = "engineer"
	RoleAdmin    = "admin"

	// RolePipeline is for a machine such as Jenkins (design §17.1). It has no rank,
	// so AtLeast refuses it everything that is not opened for it by name. It has
	// no password either: it can't sign in, and works with one token.
	RolePipeline = "pipeline"
)

var rank = map[string]int{RoleViewer: 1, RoleEngineer: 2, RoleAdmin: 3}

// AtLeast reports whether role includes everything min may do.
func AtLeast(role, min string) bool { return rank[role] > 0 && rank[role] >= rank[min] }

const (
	SessionTTL  = 12 * time.Hour
	minPassword = 12
	maxPassword = 72 // bcrypt ignores the rest
	maxFailures = 5
	failWindow  = time.Minute

	// TokenPrefix makes a token easy to recognise, also for tools that look for
	// secrets in files.
	TokenPrefix  = "chaos_"
	MaxTokenDays = 366
)

var (
	ErrBadLogin   = errors.New("wrong name or password")
	ErrTooMany    = errors.New("too many failed sign-ins, wait a minute")
	ErrBadAccount = errors.New("invalid account")

	userName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,63}$`)
)

// Accounts signs people in and manages users.
type Accounts struct {
	Store storage.ControlStore
	Audit func(ctx context.Context, user, action, object, detail string)
	Cost  int // bcrypt cost (0 = default)

	mu       sync.Mutex
	failures map[string][]time.Time // by lower-case name, within failWindow
	dummy    []byte
	hashing  chan struct{}
	once     sync.Once
}

func (a *Accounts) init() {
	a.once.Do(func() {
		if a.Cost == 0 {
			a.Cost = 12
		}
		a.failures = map[string][]time.Time{}
		a.hashing = make(chan struct{}, 4) // hashing is slow on purpose; don't let it take every core
		a.dummy, _ = bcrypt.GenerateFromPassword([]byte("no such user"), a.Cost)
	})
}

// SignIn returns a new session token. The store only ever sees its hash.
func (a *Accounts) SignIn(ctx context.Context, name, password string) (token string, u storage.User, err error) {
	a.init()
	key := strings.ToLower(name)
	if userName.MatchString(name) {
		if !a.attempt(key) {
			return "", u, ErrTooMany
		}
		u, err = a.Store.GetUser(ctx, name)
	} else {
		// Never ask the store: a database may take "vera " or full-width letters
		// for "vera", and every spelling would get its own five tries.
		err = storage.ErrNotFound
	}
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return "", u, err
	}
	hash := a.dummy // same work for an unknown name, so timing does not reveal it
	known := err == nil && u.PasswordHash != ""
	if known {
		hash = []byte(u.PasswordHash)
	}
	select {
	case a.hashing <- struct{}{}:
		defer func() { <-a.hashing }()
	case <-ctx.Done():
		return "", u, ctx.Err()
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil || !known || u.Disabled {
		return "", storage.User{}, ErrBadLogin
	}
	a.mu.Lock()
	delete(a.failures, key)
	a.mu.Unlock()
	token = newToken()
	if err := a.Store.CreateSession(ctx, HashToken(token), u.Name, SessionTTL); err != nil {
		return "", u, err
	}
	a.Audit(ctx, u.Name, "login", u.Name, "")
	return token, u, nil
}

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewToken gives a pipeline a token for so many days. It replaces the one before.
// The caller shows it once: like for a session, the store only keeps its hash.
func (a *Accounts) NewToken(ctx context.Context, by, name string, days int) (token string, until time.Time, err error) {
	u, err := a.Store.GetUser(ctx, name)
	switch {
	case err != nil:
		return "", until, err
	case u.Role != RolePipeline:
		return "", until, fmt.Errorf("%w: only the account of a pipeline has a token, people sign in", ErrBadAccount)
	case u.Disabled:
		return "", until, fmt.Errorf("%w: %s is disabled, enable it first", ErrBadAccount, u.Name)
	case days < 1 || days > MaxTokenDays:
		return "", until, fmt.Errorf("%w: a token lasts 1 to %d days", ErrBadAccount, MaxTokenDays)
	}
	now, err := a.Store.Now(ctx)
	if err != nil {
		return "", until, err
	}
	if err := a.Store.DeleteSessionsOf(ctx, u.Name); err != nil {
		return "", until, err
	}
	token, ttl := TokenPrefix+newToken(), time.Duration(days)*24*time.Hour
	if err := a.Store.CreateSession(ctx, HashToken(token), u.Name, ttl); err != nil {
		return "", until, err
	}
	until = now.Add(ttl)
	a.Audit(ctx, by, "user.token", u.Name, "until "+until.UTC().Format(time.DateOnly))
	return token, until, nil
}

// attempt counts a try as failed before it is checked, so parallel guesses
// can't get past the limit; a success clears the count.
func (a *Accounts) attempt(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for k, ts := range a.failures {
		if now.Sub(ts[len(ts)-1]) > failWindow {
			delete(a.failures, k)
		}
	}
	recent := a.failures[key][:0:0]
	for _, t := range a.failures[key] {
		if now.Sub(t) <= failWindow {
			recent = append(recent, t)
		}
	}
	if len(recent) >= maxFailures {
		return false
	}
	a.failures[key] = append(recent, now)
	return true
}

// HashToken is what is stored of a session or compared of an agent token. The
// tokens are long and random, so a fast hash is enough.
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func (a *Accounts) hash(password string) (string, error) {
	a.init()
	if len(password) < minPassword || len(password) > maxPassword {
		return "", fmt.Errorf("%w: the password must have %d to %d characters", ErrBadAccount, minPassword, maxPassword)
	}
	b, err := bcrypt.GenerateFromPassword([]byte(password), a.Cost)
	return string(b), err
}

var errNoPassword = fmt.Errorf("%w: a pipeline has no password, it works with a token", ErrBadAccount)

// CreateUser adds an account. by is who did it, for the audit log.
func (a *Accounts) CreateUser(ctx context.Context, by, name, role, password string) (storage.User, error) {
	if !userName.MatchString(name) {
		return storage.User{}, fmt.Errorf("%w: a name has 2 to 64 letters, digits, dots, dashes or underscores", ErrBadAccount)
	}
	if rank[role] == 0 && role != RolePipeline {
		return storage.User{}, fmt.Errorf("%w: role must be viewer, engineer, admin or pipeline", ErrBadAccount)
	}
	h := ""
	if role != RolePipeline {
		var err error
		if h, err = a.hash(password); err != nil {
			return storage.User{}, err
		}
	} else if password != "" {
		return storage.User{}, errNoPassword
	}
	if err := a.Store.CreateUser(ctx, storage.User{Name: name, Role: role, PasswordHash: h}); err != nil {
		return storage.User{}, err
	}
	a.Audit(ctx, by, "user.create", name, role)
	return a.Store.GetUser(ctx, name)
}

// UserChange holds what to change; nil = keep.
type UserChange struct {
	Role     *string
	Disabled *bool
	Password *string
}

// ChangeUser edits an account. Admins can't lock themselves out: their own role
// and status are changed by another admin, so one always remains.
func (a *Accounts) ChangeUser(ctx context.Context, by, name string, c UserChange) (storage.User, error) {
	u, err := a.Store.GetUser(ctx, name)
	if err != nil {
		return u, err
	}
	if strings.EqualFold(by, u.Name) && (c.Role != nil && *c.Role != u.Role || c.Disabled != nil && *c.Disabled) {
		return u, fmt.Errorf("%w: you can't change your own role or disable yourself", ErrBadAccount)
	}
	if c.Role != nil && *c.Role != u.Role && rank[*c.Role] == 0 { // so no person becomes a pipeline either
		return u, fmt.Errorf("%w: role must be viewer, engineer or admin", ErrBadAccount)
	}
	if c.Role != nil && *c.Role != u.Role && u.Role == RolePipeline {
		return u, fmt.Errorf("%w: %s is the account of a pipeline and stays one", ErrBadAccount, u.Name)
	}
	if c.Password != nil && u.Role == RolePipeline {
		return u, errNoPassword
	}
	set := storage.UserChange{Role: c.Role, Disabled: c.Disabled}
	if c.Password != nil {
		h, err := a.hash(*c.Password)
		if err != nil {
			return u, err
		}
		set.PasswordHash = &h
	}
	// Only what was asked for: hashing takes a while, and an admin may have
	// disabled the account since it was read above.
	if u, err = a.Store.UpdateUser(ctx, u.Name, set); err != nil {
		return u, err
	}
	if c.Password != nil || u.Disabled {
		if err := a.Store.DeleteSessionsOf(ctx, u.Name); err != nil {
			return u, err
		}
	}
	a.Audit(ctx, by, "user.change", u.Name, fmt.Sprintf("role %s, disabled %v, new password %v", u.Role, u.Disabled, c.Password != nil))
	return u, nil
}

// ChangeOwnPassword needs the current password: a stolen session alone must not
// be enough to take over the account. It ends every session of the user.
func (a *Accounts) ChangeOwnPassword(ctx context.Context, u storage.User, current, next string) error {
	a.init()
	key := strings.ToLower(u.Name)
	if !a.attempt(key) {
		return ErrTooMany
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(current)) != nil {
		return ErrBadLogin
	}
	a.mu.Lock()
	delete(a.failures, key)
	a.mu.Unlock()
	_, err := a.ChangeUser(ctx, u.Name, u.Name, UserChange{Password: &next})
	return err
}
