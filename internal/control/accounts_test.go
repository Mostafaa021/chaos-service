package control

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/memory"
)

func accounts(t *testing.T) (*Accounts, *memory.Store) {
	t.Helper()
	st := memory.New()
	a := &Accounts{Store: st, Cost: 4, Audit: func(context.Context, string, string, string, string) {}}
	if _, err := a.CreateUser(context.Background(), "test", "vera", RoleViewer, "a long password"); err != nil {
		t.Fatal(err)
	}
	return a, st
}

func TestOnlyHashesAreStored(t *testing.T) {
	a, st := accounts(t)
	ctx := context.Background()
	token, u, err := a.SignIn(ctx, "vera", "a long password")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(u.PasswordHash, "long") || !strings.HasPrefix(u.PasswordHash, "$2") {
		t.Fatalf("not a bcrypt hash: %q", u.PasswordHash)
	}
	if _, err := st.SessionUser(ctx, token); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("the token itself must not work as a key in the store: %v", err)
	}
	if got, err := st.SessionUser(ctx, HashToken(token)); err != nil || got.Name != "vera" {
		t.Fatalf("%v %v", got, err)
	}
}

// Guesses sent in parallel must not get more tries than guesses sent in a row.
func TestParallelGuessesShareOneLimit(t *testing.T) {
	a, _ := accounts(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	tried := 0
	for range 40 {
		wg.Go(func() {
			if _, _, err := a.SignIn(context.Background(), "vera", "guess"); errors.Is(err, ErrBadLogin) {
				mu.Lock()
				tried++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if tried != maxFailures {
		t.Fatalf("%d guesses were checked, want %d", tried, maxFailures)
	}
}

func TestPasswordLength(t *testing.T) {
	a, _ := accounts(t)
	for _, pw := range []string{"", strings.Repeat("x", 11), strings.Repeat("x", 73)} { // bcrypt would ignore what follows 72
		if _, err := a.CreateUser(context.Background(), "test", "omar", RoleViewer, pw); !errors.Is(err, ErrBadAccount) {
			t.Errorf("%d characters: %v", len(pw), err)
		}
	}
}

func TestRolesIncludeTheLowerOnes(t *testing.T) {
	for _, tc := range []struct {
		role, min string
		want      bool
	}{
		{RoleAdmin, RoleViewer, true}, {RoleEngineer, RoleEngineer, true}, {RoleViewer, RoleEngineer, false},
		{RoleEngineer, RoleAdmin, false}, {"", RoleViewer, false}, {"root", RoleViewer, false},
	} {
		if AtLeast(tc.role, tc.min) != tc.want {
			t.Errorf("AtLeast(%q, %q) != %v", tc.role, tc.min, tc.want)
		}
	}
}

// looseNames finds users the way SQL Server compares text: spaces at the end
// don't count.
type looseNames struct{ *memory.Store }

func (s looseNames) GetUser(ctx context.Context, name string) (storage.User, error) {
	return s.Store.GetUser(ctx, strings.TrimRight(name, " "))
}

// Another spelling of a name must not bring five more guesses.
func TestOtherSpellingsOfANameAreNoAccount(t *testing.T) {
	a, st := accounts(t)
	a.Store = looseNames{st}
	for _, name := range []string{"vera ", "vera  ", "\uff56era", "", " vera"} {
		if _, _, err := a.SignIn(context.Background(), name, "a long password"); !errors.Is(err, ErrBadLogin) {
			t.Errorf("%q: %v, want the same answer as for an unknown name", name, err)
		}
	}
	if _, _, err := a.SignIn(context.Background(), "VERA", "a long password"); err != nil {
		t.Fatal(err)
	}
}

// disabledMeanwhile lets an admin disable the account while the new password
// is being hashed, right before it is stored.
type disabledMeanwhile struct{ *memory.Store }

func (s disabledMeanwhile) UpdateUser(ctx context.Context, name string, c storage.UserChange) (storage.User, error) {
	yes := true
	if _, err := s.Store.UpdateUser(ctx, name, storage.UserChange{Disabled: &yes}); err != nil {
		return storage.User{}, err
	}
	return s.Store.UpdateUser(ctx, name, c)
}

func TestNewPasswordDoesNotEnableAnAccountDisabledMeanwhile(t *testing.T) {
	a, st := accounts(t)
	ctx := context.Background()
	u, err := st.GetUser(ctx, "vera")
	if err != nil {
		t.Fatal(err)
	}
	a.Store = disabledMeanwhile{st}
	if err := a.ChangeOwnPassword(ctx, u, "a long password", "another long password"); err != nil {
		t.Fatal(err)
	}
	if u, err = st.GetUser(ctx, "vera"); err != nil || !u.Disabled {
		t.Fatalf("%+v %v: the admin's change was undone", u, err)
	}
	if _, _, err := a.SignIn(ctx, "vera", "another long password"); !errors.Is(err, ErrBadLogin) {
		t.Fatalf("a disabled user signed in: %v", err)
	}
}
