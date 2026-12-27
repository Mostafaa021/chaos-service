package safety

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/plugins"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// Rejection codes, shared with the API error codes in request-flows.md §5.4.
const (
	CodeEnvNotAllowed     = "ENV_NOT_ALLOWED"
	CodeFaultNotAllowed   = "FAULT_NOT_ALLOWED"
	CodeInvalidParams     = "INVALID_PARAMS"
	CodeGuardrailExceeded = "GUARDRAIL_EXCEEDED"
	CodeTargetNotOptedIn  = "TARGET_NOT_OPTED_IN"
	CodeTargetBusy        = "TARGET_BUSY"
	CodeKillSwitch        = "KILL_SWITCH_ACTIVE"
	CodeNeedsApproval     = "NEEDS_APPROVAL"
	CodeOutsideWindow     = "OUTSIDE_WINDOW"
	CodeInUse             = "IN_USE"
)

// Rejection means the run must not start. Nothing has been touched.
type Rejection struct {
	Code    string
	Message string
}

func (r *Rejection) Error() string { return r.Code + ": " + r.Message }

// Reject builds a Rejection for a rule that is checked outside this package.
func Reject(code, format string, a ...any) *Rejection { return reject(code, format, a...) }

func reject(code, format string, a ...any) *Rejection {
	return &Rejection{Code: code, Message: fmt.Sprintf(format, a...)}
}

// AdmitKillSwitch refuses a run while the server's kill switch is on. A store
// without a control half has no switch.
func AdmitKillSwitch(ctx context.Context, st storage.Store) error {
	cs, ok := storage.Control(st)
	if !ok {
		return nil
	}
	k, err := cs.KillSwitch(ctx)
	if err != nil {
		return fmt.Errorf("kill switch: %w", err)
	}
	if k.On {
		return reject(CodeKillSwitch, "%s", storage.KillSwitchReason(k.By, k.Reason))
	}
	return nil
}

// AsRejection unwraps a Rejection.
func AsRejection(err error) (*Rejection, bool) {
	var r *Rejection
	ok := errors.As(err, &r)
	return r, ok
}

// Admit runs the static admission checks (design §7) that need no cluster access.
// Opt-in and blast radius against real targets are checked after resolution.
func Admit(cfg *Config, exp *experiment.Experiment, reg *plugins.Registry) (plugins.Injector, error) {
	s := exp.Spec
	env, ok := cfg.Env(s.Environment)
	if !ok {
		return nil, reject(CodeEnvNotAllowed, "environment %q is not configured (have: %s)", s.Environment, strings.Join(envNames(cfg), ", "))
	}
	g := cfg.Guardrails
	if exp.SearchesLimit() { // no fault, so no injector either
		if s.Duration.D() > g.MaxDuration.D() {
			return nil, reject(CodeGuardrailExceeded, "all steps together take %s, more than the guardrail maxDuration %s", s.Duration, g.MaxDuration)
		}
		return nil, admitLoad(env, exp)
	}
	if !slices.Contains(g.AllowedFaults, s.Fault.Type) {
		return nil, reject(CodeFaultNotAllowed, "fault %q is not in guardrails.allowedFaults", s.Fault.Type)
	}
	if !slices.Contains(cfg.FaultsIn(env), s.Fault.Type) {
		return nil, reject(CodeFaultNotAllowed, "fault %q is not allowed in environment %q", s.Fault.Type, s.Environment)
	}
	inj, err := reg.Get(s.Fault.Type)
	if err != nil {
		return nil, reject(CodeInvalidParams, "%v", err)
	}
	info := inj.Info()
	if info.TargetKind != s.Target.Kind {
		return nil, reject(CodeInvalidParams, "fault %s needs target.kind %q, got %q", info.Name, info.TargetKind, s.Target.Kind)
	}
	if err := inj.ValidateParams(s.Fault.Params); err != nil {
		return nil, reject(CodeInvalidParams, "%v", err)
	}
	if s.Duration.D() > g.MaxDuration.D() {
		return nil, reject(CodeGuardrailExceeded, "duration %s exceeds guardrail maxDuration %s", s.Duration, g.MaxDuration)
	}
	if br := s.BlastRadius; br != nil {
		if !info.UsesBlastRadius {
			return nil, reject(CodeInvalidParams, "fault %s acts on a single target; remove blastRadius (limit impact with its params instead)", info.Name)
		}
		if br.Mode == experiment.BlastPercent && br.Value > g.MaxBlastRadiusPercent {
			return nil, reject(CodeGuardrailExceeded, "blast radius %d%% exceeds guardrail maxBlastRadiusPercent %d%%", br.Value, g.MaxBlastRadiusPercent)
		}
		if br.Mode == experiment.BlastCount && br.Value > g.MaxTargets {
			return nil, reject(CodeGuardrailExceeded, "blast radius %d targets exceeds guardrail maxTargets %d", br.Value, g.MaxTargets)
		}
		if br.AllowFullOutage {
			return nil, reject(CodeGuardrailExceeded, "allowFullOutage is not permitted in Phase 1")
		}
	}
	if err := admitLoad(env, exp); err != nil {
		return nil, err
	}
	return inj, nil
}

// admitLoad checks the extra traffic: allowed here, to this address, and below
// the hard limit.
func admitLoad(env Environment, exp *experiment.Experiment) error {
	s := exp.Spec
	if s.Load == nil {
		return nil
	}
	if env.Load == nil {
		return reject(CodeGuardrailExceeded, "extra traffic is not allowed in environment %q", s.Environment)
	}
	if _, ok := env.Load.URL(s.Load.Params.Target); !ok {
		return reject(CodeInvalidParams, "traffic target %q is not allowed in environment %q (have: %s)", s.Load.Params.Target, s.Environment, strings.Join(env.Load.Names(), ", "))
	}
	return AdmitTraffic(exp, env.Load.HardLimit)
}

// AdmitTraffic refuses extra traffic above a limit. Admit only knows the hard
// limit; the limit in force is kept by whoever asks (the server's store, or the
// start limit of the config file).
func AdmitTraffic(exp *experiment.Experiment, limit int) error {
	l := exp.Spec.Load
	if l == nil || l.Params.Highest() <= limit {
		return nil
	}
	if limit == 0 {
		return reject(CodeGuardrailExceeded, "extra traffic is switched off in environment %q", exp.Spec.Environment)
	}
	return reject(CodeGuardrailExceeded, "%d requests/s of extra traffic exceed the limit of %d in environment %q", l.Params.Highest(), limit, exp.Spec.Environment)
}

func envNames(cfg *Config) []string {
	n := make([]string, 0, len(cfg.Environments))
	for k := range cfg.Environments {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// TargetKey identifies the thing being experimented on, for locking.
func TargetKey(exp *experiment.Experiment) string {
	s := exp.Spec
	if exp.SearchesLimit() {
		return strings.Join([]string{s.Environment, "load", s.Load.Params.Target}, "/")
	}
	keys := make([]string, 0, len(s.Target.Selector))
	for k, v := range s.Target.Selector {
		keys = append(keys, k+"="+v)
	}
	sort.Strings(keys)
	parts := []string{s.Environment, s.Target.Kind, s.Target.Namespace, strings.Join(keys, ",")}
	if s.Target.Kind == "toxiproxy" && s.Fault != nil {
		if p, ok := s.Fault.Params["proxy"].(string); ok {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "/")
}

// AdmitKubeContext refuses a kube context the environment does not allow,
// before anything talks to the cluster (an allow-list: prod is never in it).
func AdmitKubeContext(env Environment, kubeContext string) error {
	if slices.Contains(env.Kubernetes.Contexts, kubeContext) {
		return nil
	}
	return reject(CodeEnvNotAllowed, "kube context %q is not allowed for this environment (allowed: %s)",
		kubeContext, strings.Join(env.Kubernetes.Contexts, ", "))
}

// Lock is a held target lock. Where it lives is the storage provider's
// business: a file for local use, a database row when several machines share
// one store (then two Jenkins agents can never hit the same target at once).
type Lock struct {
	st         storage.Store
	key, runID string
}

// AcquireLock takes the target lock for runID. A lock whose TTL has passed is
// taken over only if its run is gone or provably clean: a run that ended
// NeedsManualIntervention, or still has items not confirmed rolled back, keeps
// its target locked until `chaosctl cleanup` succeeds, however old the lock.
func AcquireLock(ctx context.Context, st storage.Store, key, runID string, ttl time.Duration) (*Lock, error) {
	held, ok, err := st.TryLock(ctx, key, runID, ttl)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", key, err)
	}
	if ok {
		return &Lock{st: st, key: key, runID: runID}, nil
	}
	now, err := st.Now(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", key, err)
	}
	if !held.Expired(now) {
		return nil, reject(CodeTargetBusy, "target %s is locked by run %s (until %s)", key, held.RunID, held.ExpiresAt.Local().Format(time.TimeOnly))
	}
	rec, err := st.LoadRun(ctx, held.RunID)
	switch {
	case err == nil && rec.MayHaveActiveFault():
		return nil, reject(CodeTargetBusy, "target %s is locked by run %s, whose fault may still be active (status %s, %d item(s) not confirmed rolled back): run `chaosctl cleanup --run-id %s` first",
			key, held.RunID, rec.Status, len(rec.Pending()), held.RunID)
	case err == nil && rec.Alive(now):
		return nil, reject(CodeTargetBusy, "target %s is locked by run %s, which is still running (last heartbeat %s ago)",
			key, held.RunID, now.Sub(rec.UpdatedAt).Round(time.Second))
	case err != nil && !errors.Is(err, storage.ErrNotFound):
		return nil, fmt.Errorf("lock %s: check holder %s: %w", key, held.RunID, err)
	}
	ok, err = st.TakeOverLock(ctx, key, held.RunID, runID, ttl)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", key, err)
	}
	if !ok {
		return nil, reject(CodeTargetBusy, "target %s was just locked by another run", key)
	}
	return &Lock{st: st, key: key, runID: runID}, nil
}

// Release frees the lock. Safe on a nil lock (dry runs take none).
func (l *Lock) Release(ctx context.Context) error {
	if l == nil {
		return nil
	}
	return l.st.ReleaseLock(ctx, l.key, l.runID)
}
