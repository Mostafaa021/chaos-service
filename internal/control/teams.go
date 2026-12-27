package control

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// Teams own services, and approve runs that other teams start on them (design §7.1).

var (
	ErrBadTeam     = errors.New("invalid team")
	ErrNotApprover = errors.New("not allowed to answer")

	teamName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,62}[A-Za-z0-9]$`)
)

func (s *Service) CreateTeam(ctx context.Context, by, name string) error {
	if !teamName.MatchString(name) {
		return fmt.Errorf("%w: a name has 2 to 64 letters, digits, spaces, dots, dashes or underscores", ErrBadTeam)
	}
	err := s.Store.CreateTeam(ctx, name)
	if err == nil {
		s.Audit(ctx, by, "team.create", name, "")
	}
	return err
}

// DeleteTeam only takes a team without members and services: runs may wait for it.
func (s *Service) DeleteTeam(ctx context.Context, by, name string) error {
	err := s.Store.DeleteTeam(ctx, name)
	if err == nil {
		s.Audit(ctx, by, "team.delete", name, "")
	}
	return err
}

// SetMember puts an account into a team ("" = into none).
func (s *Service) SetMember(ctx context.Context, by, user, team string) (storage.User, error) {
	team, err := s.team(ctx, team)
	if err != nil {
		return storage.User{}, err
	}
	u, err := s.Store.UpdateUser(ctx, user, storage.UserChange{Team: &team})
	if err == nil {
		s.Audit(ctx, by, "team.member", u.Name, orNone(team))
	}
	return u, err
}

// team returns the name as it was created: a database may ignore case.
func (s *Service) team(ctx context.Context, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	all, err := s.Store.ListTeams(ctx)
	if err != nil {
		return "", err
	}
	if i := slices.IndexFunc(all, func(t string) bool { return strings.EqualFold(t, name) }); i >= 0 {
		return all[i], nil
	}
	return "", fmt.Errorf("team %s: %w", name, storage.ErrNotFound)
}

func orNone(team string) string {
	if team == "" {
		return "no team"
	}
	return team
}

// Service of an environment and the team it belongs to, if any.
type OwnedService struct {
	storage.Owner
	Known bool `json:"known"` // false: no longer in the settings file
}

// Services lists every service that has an owner or can get one.
func (s *Service) Services(ctx context.Context) ([]OwnedService, error) {
	owners, err := s.Store.Owners(ctx)
	if err != nil {
		return nil, err
	}
	out := []OwnedService{}
	for _, name := range s.Config.EnvNames() {
		env, _ := s.Config.Env(name)
		for _, svc := range env.ServiceNames() {
			o := storage.Owner{Environment: name, Service: svc}
			if i := slices.IndexFunc(owners, func(x storage.Owner) bool { return x.Environment == name && x.Service == svc }); i >= 0 {
				o = owners[i]
				owners = slices.Delete(owners, i, i+1)
			}
			out = append(out, OwnedService{o, true})
		}
	}
	for _, o := range owners {
		out = append(out, OwnedService{o, false})
	}
	return out, nil
}

// SetOwner gives a service to a team ("" = to nobody). from is the team the
// page showed: storage.ErrConflict means someone else was faster.
func (s *Service) SetOwner(ctx context.Context, by, from string, o storage.Owner) error {
	env, ok := s.Config.Env(o.Environment)
	if o.Team != "" && (!ok || !slices.Contains(env.ServiceNames(), o.Service)) {
		return fmt.Errorf("service %s of environment %s: %w", o.Service, o.Environment, storage.ErrNotFound)
	}
	var err error
	if o.Team, err = s.team(ctx, o.Team); err != nil {
		return err
	}
	if err = s.Store.SetOwner(ctx, from, o); err == nil {
		s.Audit(ctx, by, "service.owner", o.Environment+"/"+o.Service, orNone(from)+" -> "+orNone(o.Team))
	}
	return err
}

// Approvers returns the teams that must approve if user starts exp now.
func (s *Service) Approvers(ctx context.Context, user string, exp *experiment.Experiment) ([]string, error) {
	owners, err := s.Store.Owners(ctx)
	if err != nil || len(owners) == 0 {
		return nil, err
	}
	u, err := s.Store.GetUser(ctx, user)
	if err != nil {
		return nil, err
	}
	env, _ := s.Config.Env(exp.Spec.Environment)
	return safety.Approvers(env, exp, owners, u.Team, u.Role == RoleAdmin), nil
}

// admitOwners refuses a run that would need an approval today which it does not
// have: a service or a person may have changed teams since it was started.
func (s *Service) admitOwners(ctx context.Context, j *storage.Job, exp *experiment.Experiment) error {
	need, err := s.Approvers(ctx, j.RequestedBy, exp)
	if err != nil {
		return err
	}
	need = slices.DeleteFunc(need, func(team string) bool {
		return slices.ContainsFunc(j.Approvals, func(a storage.Approval) bool { return a.Approved && strings.EqualFold(a.Team, team) })
	})
	if len(need) > 0 {
		return safety.Reject(safety.CodeNeedsApproval, "%s must approve this now, because a team or an owner changed after the start: start it again", safety.TeamNames(need))
	}
	return nil
}

// MayAnswer lists the teams u can answer for on a waiting run: their own, or
// any as an administrator. Nobody approves their own run.
func MayAnswer(u storage.User, j storage.Job) []string {
	out := []string{}
	if j.State != storage.JobWaitingApproval || !AtLeast(u.Role, RoleEngineer) || strings.EqualFold(u.Name, j.RequestedBy) {
		return out
	}
	for _, a := range j.Approvals {
		if a.By == "" && (u.Role == RoleAdmin || u.Team != "" && strings.EqualFold(a.Team, u.Team)) {
			out = append(out, a.Team)
		}
	}
	return out
}

// Decide records the answer of u for one team that was asked. The target is
// locked with the last approval, not before: a run that waits for hours must not
// keep others off the service.
func (s *Service) Decide(ctx context.Context, u storage.User, runID string, d storage.Approval) (storage.Job, error) {
	j, err := s.Store.GetJob(ctx, runID)
	if err != nil {
		return j, err
	}
	if j.State != storage.JobWaitingApproval {
		return j, fmt.Errorf("run %s doesn't wait for an approval any more: %w", runID, storage.ErrConflict)
	}
	if !slices.ContainsFunc(MayAnswer(u, j), func(t string) bool { return strings.EqualFold(t, d.Team) }) {
		return j, fmt.Errorf("%w for %s: only its engineers and administrators can, not the person who started the run, and only once", ErrNotApprover, storage.TeamName(d.Team))
	}
	d.By = u.Name
	locked := false
	if d.Approved {
		if _, all, err := storage.Answer(j.Approvals, d); err != nil {
			return j, err
		} else if all {
			if err := s.readmit(ctx, &j, d); err != nil {
				return j, err
			}
			locked = true
		}
	}
	got, err := s.Store.Decide(ctx, runID, d)
	if err != nil {
		if locked {
			s.unlockUnapproved(ctx, j)
		}
		return got, err
	}
	if got.State == storage.JobPending && !locked {
		// Two teams approved at the same moment, and neither saw that it was the last.
		// If this fails, the check when an agent takes the run gives the reason.
		if err := s.readmit(ctx, &got); err != nil {
			s.Log.Warn("lock the target of an approved run", "run", runID, "err", err)
		}
	}
	what := "run.approve"
	if !d.Approved {
		what = "run.decline"
	}
	detail := j.Name + ", for " + storage.TeamName(d.Team)
	if d.Team != "" && !strings.EqualFold(d.Team, u.Team) {
		detail += " as administrator"
	}
	if d.Reason != "" {
		detail += ": " + d.Reason
	}
	s.Audit(ctx, u.Name, what, runID, detail)
	return got, nil
}

// unlockUnapproved frees the target after an approval that was not stored,
// unless the run got its last approval from someone else at the same moment.
func (s *Service) unlockUnapproved(ctx context.Context, j storage.Job) {
	ctx = context.WithoutCancel(ctx)
	now, err := s.Store.GetJob(ctx, j.RunID)
	if err == nil && (now.State == storage.JobWaitingApproval || now.State == storage.JobDone && now.ExitCode != storage.ExitNeedsManual) {
		err = s.Store.ReleaseLock(ctx, j.TargetKey, j.RunID)
	}
	if err != nil {
		s.Log.Warn("release the lock of a run that was not approved", "run", j.RunID, "err", err)
	}
}
