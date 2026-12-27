package safety

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

const composeService = "com.docker.compose.service"

// ServiceNames lists every service of the environment that can have an owner:
// the names testers pick from, whatever kind of target is behind them.
func (e Environment) ServiceNames() []string {
	out := slices.Concat(e.Toxiproxy.Proxies, e.Checks.Services)
	for _, s := range e.Kubernetes.Services {
		out = append(out, s.Name)
	}
	if e.Load != nil {
		out = append(out, e.Load.Names()...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// servicesOf names the services an experiment acts on. A part of it that can't
// be tied to one service gives "", so that nobody gets around an owner with a
// selector written by hand.
func servicesOf(env Environment, exp *experiment.Experiment) []string {
	s := exp.Spec
	var out []string
	if s.Load != nil {
		out = append(out, s.Load.Params.Target)
	}
	if s.Fault == nil {
		return out
	}
	param := func(name string) string { v, _ := s.Fault.Params[name].(string); return v }
	switch s.Target.Kind {
	case "toxiproxy":
		out = append(out, param("proxy"))
	case "docker":
		out = append(out, s.Target.Selector[composeService])
	case "kubernetes":
		found := false
		for _, svc := range env.Kubernetes.Services {
			if svc.Namespace == s.Target.Namespace && covers(svc.Selector, s.Target.Selector) {
				out, found = append(out, svc.Name), true
			}
		}
		if !found {
			out = append(out, "")
		}
	default:
		out = append(out, "")
	}
	if o := param("otherService"); o != "" { // the other end of a broken connection
		out = append(out, o)
	}
	return out
}

// covers reports whether everything that narrow selects is selected by wide too.
func covers(wide, narrow map[string]string) bool {
	for k, v := range wide {
		if got, ok := narrow[k]; !ok || got != v {
			return false
		}
	}
	return len(wide) > 0
}

// Approvers returns the teams that must approve a run of exp, sorted: the
// owners of the services it acts on, except the team of the person who starts
// it. "" stands for the administrators, who are asked when the target can't be
// tied to a known service although this environment has owners.
func Approvers(env Environment, exp *experiment.Experiment, owners []storage.Owner, team string, admin bool) []string {
	of := map[string]string{}
	for _, o := range owners {
		if o.Environment == exp.Spec.Environment {
			of[o.Service] = o.Team
		}
	}
	if len(of) == 0 {
		return nil
	}
	known, out := env.ServiceNames(), []string{}
	for _, svc := range servicesOf(env, exp) {
		owner, owned := of[svc]
		switch {
		case owned && !strings.EqualFold(owner, team):
			out = append(out, owner)
		case !owned && !slices.Contains(known, svc) && !admin:
			out = append(out, "")
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// AdmitOwners refuses a run started past the server on a service that has an
// owner: only the server knows who is asking and can ask the owner. A store
// without a control half has no owners.
func AdmitOwners(ctx context.Context, st storage.Store, env Environment, exp *experiment.Experiment) error {
	cs, ok := storage.Control(st)
	if !ok {
		return nil
	}
	owners, err := cs.Owners(ctx)
	if err != nil {
		return fmt.Errorf("service owners: %w", err)
	}
	if asked := Approvers(env, exp, owners, "", false); len(asked) > 0 {
		return reject(CodeNeedsApproval, "%s must approve this first: start it in the web app", TeamNames(asked))
	}
	return nil
}

// TeamNames is a list of teams for people to read.
func TeamNames(teams []string) string {
	names := make([]string, len(teams))
	for i, t := range teams {
		names[i] = storage.TeamName(t)
	}
	return strings.Join(names, " and ")
}
