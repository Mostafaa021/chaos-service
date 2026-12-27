// Package api is the HTTP face of the chaos server (design §20, request-flows
// §3–§5): /api for people in a browser, /agent for the agents. It translates
// between HTTP and internal/control and holds no rules of its own, except who
// is calling and what their role allows.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Mostafaa021/chaos-service/internal/control"
	"github.com/Mostafaa021/chaos-service/internal/experiment"
	"github.com/Mostafaa021/chaos-service/internal/safety"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

const (
	cookieName = "chaos_session"
	maxBody    = 1 << 20  // people
	maxReport  = 32 << 20 // agents: a report holds the whole timeline
)

// Server serves the API. Create it with New.
type Server struct {
	svc      *control.Service
	accounts *control.Accounts
	log      *slog.Logger
	origin   string            // scheme://host of the public address
	secure   bool              // cookies only over https
	agents   map[string]string // environment → hash of its agent token
	closing  <-chan struct{}   // ends live streams, so a shutdown doesn't wait for browsers

	streamPoll time.Duration
	seenMu     sync.Mutex
	seen       map[string]time.Time // agent → when it was last written to the store
}

// Options configures New.
type Options struct {
	Service     *control.Service
	Accounts    *control.Accounts
	PublicURL   string
	AgentTokens map[string]string // environment → token
	Closing     <-chan struct{}
}

// MinAgentToken keeps guessable tokens out.
const MinAgentToken = 32

func New(o Options) (*Server, error) {
	u, err := url.Parse(o.PublicURL)
	if err != nil || u.Host == "" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		return nil, fmt.Errorf("public URL %q must be scheme://host[:port]", o.PublicURL)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && isLocal(u.Hostname()):
	default:
		return nil, fmt.Errorf("public URL %q must use https: over plain http passwords and sessions can be read on the way (only localhost may use http)", o.PublicURL)
	}
	s := &Server{
		svc: o.Service, accounts: o.Accounts, log: o.Service.Log, origin: u.Scheme + "://" + strings.ToLower(u.Host),
		secure: u.Scheme == "https", agents: map[string]string{}, closing: o.Closing,
		streamPoll: 500 * time.Millisecond, seen: map[string]time.Time{},
	}
	used := map[string]string{}
	for env, tok := range o.AgentTokens {
		if len(tok) < MinAgentToken {
			return nil, fmt.Errorf("the agent token of environment %s needs at least %d characters", env, MinAgentToken)
		}
		h := control.HashToken(tok)
		if other, dup := used[h]; dup {
			return nil, fmt.Errorf("environments %s and %s share an agent token: each needs its own", env, other)
		}
		used[h], s.agents[env] = env, h
	}
	return s, nil
}

func isLocal(host string) bool { return host == "localhost" || host == "127.0.0.1" || host == "::1" }

type userHandler func(w http.ResponseWriter, r *http.Request, u storage.User) error

// Handler returns every route.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	m.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if _, err := s.svc.Store.Now(ctx); err != nil {
			s.log.Error("not ready", "err", err)
			http.Error(w, "storage unavailable", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})

	m.Handle("POST /api/login", s.wrap(s.login))
	user := func(pattern, role string, h userHandler) { m.Handle(pattern, s.wrap(s.asUser(role, false, h))) }
	// A pipeline may call these and nothing else (design §17.1).
	pipeline := func(pattern, role string, h userHandler) { m.Handle(pattern, s.wrap(s.asUser(role, true, h))) }
	const v, e, a = control.RoleViewer, control.RoleEngineer, control.RoleAdmin
	user("POST /api/logout", v, s.logout)
	user("GET /api/me", v, s.me)
	user("POST /api/me/password", v, s.changePassword)
	user("GET /api/users", a, s.listUsers)
	user("POST /api/users", a, s.createUser)
	user("PATCH /api/users/{name}", a, s.changeUser)
	user("POST /api/users/{name}/token", a, s.newToken)

	user("GET /api/teams", a, s.teams)
	user("POST /api/teams", a, s.createTeam)
	user("DELETE /api/teams/{name}", a, s.deleteTeam)
	user("PUT /api/users/{name}/team", a, s.setMember)
	user("PUT /api/owners", a, s.setOwner)

	user("GET /api/plugins", v, s.plugins)
	user("GET /api/environments", v, s.environments)
	user("GET /api/check-templates", v, s.checkTemplates)
	user("PUT /api/environments/{name}/traffic-limit", a, s.setTrafficLimit)
	user("GET /api/rules", a, s.listRules)
	user("PUT /api/environments/{name}/rules", a, s.setRules)

	pipeline("GET /api/experiments", v, s.listExperiments)
	user("POST /api/experiments", e, s.createExperiment)
	user("POST /api/experiments/dry-run", e, s.dryRun)
	user("POST /api/experiments/approvers", e, s.approvers)
	user("GET /api/experiments/{id}", v, s.getExperiment)
	user("PUT /api/experiments/{id}", e, s.updateExperiment)
	user("POST /api/experiments/{id}/clone", e, s.cloneExperiment)
	user("POST /api/experiments/{id}/archive", e, s.archive(true))
	user("POST /api/experiments/{id}/restore", e, s.archive(false))
	user("GET /api/experiments/{id}/export", v, s.exportExperiment)

	pipeline("GET /api/runs", v, s.listRuns)
	pipeline("POST /api/runs", e, s.startRun)
	pipeline("GET /api/runs/{id}", v, s.getRun)
	pipeline("GET /api/runs/{id}/report", v, s.getReport)
	pipeline("GET /api/runs/{id}/events", v, s.streamEvents)
	pipeline("POST /api/runs/{id}/abort", e, s.abortRun)
	user("POST /api/runs/{id}/approval", e, s.answerRun)
	user("POST /api/runs/{id}/retry-rollback", e, s.retryRollback)

	user("GET /api/schedules", v, s.listSchedules)
	user("POST /api/schedules", e, s.createSchedule)
	user("PUT /api/schedules/{id}", e, s.updateSchedule)
	user("DELETE /api/schedules/{id}", e, s.deleteSchedule)

	user("GET /api/audit", v, s.listAudit)

	user("GET /api/killswitch", v, s.getKillSwitch)
	user("POST /api/killswitch", v, s.activateKillSwitch) // anyone signed in may stop everything
	user("DELETE /api/killswitch", a, s.resetKillSwitch)

	s.agentRoutes(m)
	m.Handle("/", s.wrap(func(http.ResponseWriter, *http.Request) error {
		return problem{Status: 404, Code: "NOT_FOUND", Detail: "no such address"}
	}))
	return m
}

// ---- errors ----

// problem is an RFC 9457 error body.
type problem struct {
	Title    string   `json:"title"`
	Status   int      `json:"status"`
	Code     string   `json:"code"`
	Detail   string   `json:"detail"`
	Problems []string `json:"problems,omitempty"` // every mistake in an experiment
	ReqID    string   `json:"requestId,omitempty"`
}

func (p problem) Error() string { return p.Code + ": " + p.Detail }

var rejectionStatus = map[string]int{
	safety.CodeEnvNotAllowed: 403, safety.CodeFaultNotAllowed: 403, safety.CodeTargetNotOptedIn: 403, safety.CodeNeedsApproval: 403,
	safety.CodeInvalidParams: 422, safety.CodeGuardrailExceeded: 422,
	safety.CodeTargetBusy: 409, safety.CodeOutsideWindow: 409, safety.CodeInUse: 409, safety.CodeKillSwitch: 423,
}

func asProblem(err error) problem {
	var p problem
	var invalid *experiment.ValidationError
	var tooBig *http.MaxBytesError
	rej, rejected := safety.AsRejection(err)
	switch {
	case errors.As(err, &p):
	case rejected:
		p = problem{Status: rejectionStatus[rej.Code], Code: rej.Code, Detail: rej.Message}
	case errors.As(err, &invalid):
		p = problem{Status: 422, Code: safety.CodeInvalidParams, Detail: "the experiment has mistakes", Problems: invalid.Problems}
	case errors.As(err, &tooBig):
		p = problem{Status: 413, Code: "TOO_LARGE", Detail: "the request is too large"}
	case errors.Is(err, storage.ErrNotFound):
		p = problem{Status: 404, Code: "NOT_FOUND", Detail: err.Error()}
	case errors.Is(err, storage.ErrStaleLease):
		p = problem{Status: 409, Code: "STALE_LEASE", Detail: err.Error()}
	case errors.Is(err, storage.ErrConflict), errors.Is(err, storage.ErrExists):
		p = problem{Status: 409, Code: "CONFLICT", Detail: err.Error()}
	case errors.Is(err, storage.ErrKillSwitch):
		p = problem{Status: 423, Code: safety.CodeKillSwitch, Detail: err.Error()}
	case errors.Is(err, control.ErrBadLogin):
		p = problem{Status: 401, Code: "BAD_LOGIN", Detail: err.Error()}
	case errors.Is(err, control.ErrTooMany):
		p = problem{Status: 429, Code: "TOO_MANY_ATTEMPTS", Detail: err.Error()}
	case errors.Is(err, control.ErrBadAccount):
		p = problem{Status: 422, Code: "INVALID_ACCOUNT", Detail: err.Error()}
	case errors.Is(err, control.ErrBadTeam):
		p = problem{Status: 422, Code: "INVALID_TEAM", Detail: err.Error()}
	case errors.Is(err, control.ErrNotApprover):
		p = problem{Status: 403, Code: "FORBIDDEN", Detail: err.Error()}
	}
	if p.Status == 0 {
		// The cause may name hosts or tables: it goes to the log, not to the caller.
		p = problem{Status: 503, Code: "UNAVAILABLE", Detail: "the server could not do this right now, try again"}
	}
	p.Title = http.StatusText(p.Status)
	return p
}

type handler func(w http.ResponseWriter, r *http.Request) error

// wrap adds what every request gets: an ID, a log line, the same-site check,
// safe headers, a body limit and one error format.
func (s *Server) wrap(h handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, id := time.Now(), control.RequestID()
		w.Header().Set("X-Request-Id", id)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		limit := int64(maxBody)
		if strings.HasPrefix(r.URL.Path, "/agent/") {
			limit = maxReport
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		if r.Method != http.MethodGet { // not on GET: it would cut live streams
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(time.Minute))
		}
		rec := &statusWriter{ResponseWriter: w}
		err := s.sameSite(r)
		if err == nil {
			err = h(rec, r)
		}
		if err != nil && rec.status == 0 && r.Context().Err() == nil {
			p := asProblem(err)
			p.ReqID = id
			if p.Status >= 500 {
				s.log.Error("request failed", "id", id, "method", r.Method, "path", r.URL.Path, "err", err)
			}
			w.Header().Set("Content-Type", "application/problem+json")
			rec.WriteHeader(p.Status)
			_ = json.NewEncoder(rec).Encode(p)
		}
		s.log.Debug("request", "id", id, "method", r.Method, "path", r.URL.Path, "status", rec.status, "ms", time.Since(start).Milliseconds())
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(c int) {
	if w.status == 0 {
		w.status = c
	}
	w.ResponseWriter.WriteHeader(c)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// sameSite refuses writes that a browser sends on behalf of another site. The
// SameSite=Strict cookie already stops them; this also covers other origins on
// the same host name. Clients that are not browsers send neither header.
func (s *Server) sameSite(r *http.Request) error {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || !strings.HasPrefix(r.URL.Path, "/api/") {
		return nil
	}
	if o := r.Header.Get("Origin"); o != "" && !strings.EqualFold(o, s.origin) {
		return problem{Status: 403, Code: "FORBIDDEN", Detail: "requests from " + o + " are not accepted here (this server is " + s.origin + ")"}
	}
	if f := r.Header.Get("Sec-Fetch-Site"); f != "" && f != "same-origin" && f != "none" {
		return problem{Status: 403, Code: "FORBIDDEN", Detail: "cross-site request"}
	}
	return nil
}

func reply(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

// decode reads a JSON body strictly. Asking for the JSON content type also
// keeps plain HTML forms of other sites out.
func decode(r *http.Request, v any) error {
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
		return problem{Status: 415, Code: "UNSUPPORTED_MEDIA_TYPE", Detail: "send Content-Type: application/json"}
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		return problem{Status: 400, Code: "BAD_REQUEST", Detail: "invalid JSON: " + err.Error()}
	}
	return nil
}

// ---- who is calling ----

var errSignIn = problem{Status: 401, Code: "NOT_SIGNED_IN", Detail: "sign in first"}

func (s *Server) asUser(role string, pipeline bool, h userHandler) handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		u, err := s.caller(r)
		if err != nil {
			return err
		}
		if !control.AtLeast(u.Role, role) && !(pipeline && u.Role == control.RolePipeline) {
			return problem{Status: 403, Code: "FORBIDDEN", Detail: "this needs the role " + role + ", you are " + u.Role}
		}
		return h(w, r, u)
	}
}

var errToken = problem{Status: 401, Code: "BAD_TOKEN", Detail: "the token is unknown, was replaced by a newer one, or has ended: ask an administrator for a new one"}

// caller is the person of the session cookie, or the pipeline of the token.
func (s *Server) caller(r *http.Request) (storage.User, error) {
	token, machine := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	unknown := errToken
	if !machine {
		unknown = errSignIn
		c, err := r.Cookie(cookieName)
		if err != nil {
			return storage.User{}, unknown
		}
		token = c.Value
	}
	u, err := s.svc.Store.SessionUser(r.Context(), control.HashToken(token))
	if errors.Is(err, storage.ErrNotFound) || err == nil && machine != (u.Role == control.RolePipeline) {
		return storage.User{}, unknown
	}
	return u, err
}

// agentEnvironment returns the environment whose token the caller has.
func (s *Server) agentEnvironment(r *http.Request) (string, error) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if ok {
		h := control.HashToken(tok)
		for env, want := range s.agents {
			if subtle.ConstantTimeCompare([]byte(h), []byte(want)) == 1 {
				return env, nil
			}
		}
	}
	return "", problem{Status: 401, Code: "BAD_AGENT_TOKEN", Detail: "unknown agent token"}
}

// ---- accounts ----

type userView struct {
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	Team      string    `json:"team"` // "" = none
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"createdAt"`
	// TokenUntil is when the token of a pipeline ends; missing = it has none.
	TokenUntil *time.Time `json:"tokenUntil,omitempty"`
}

func viewUser(u storage.User) userView {
	v := userView{Name: u.Name, Role: u.Role, Team: u.Team, Disabled: u.Disabled, CreatedAt: u.CreatedAt}
	if u.Role == control.RolePipeline {
		v.TokenUntil = u.SessionUntil
	}
	return v
}

func (s *Server) cookie(value string, age time.Duration) *http.Cookie {
	c := &http.Cookie{Name: cookieName, Value: value, Path: "/", HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode, MaxAge: int(age.Seconds())}
	if value == "" {
		c.MaxAge = -1
	}
	return c
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Name, Password string }
	if err := decode(r, &in); err != nil {
		return err
	}
	tok, u, err := s.accounts.SignIn(r.Context(), in.Name, in.Password)
	if err != nil {
		return err
	}
	http.SetCookie(w, s.cookie(tok, control.SessionTTL))
	return reply(w, 200, viewUser(u))
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	if c, err := r.Cookie(cookieName); err == nil {
		if err := s.svc.Store.DeleteSession(r.Context(), control.HashToken(c.Value)); err != nil {
			return err
		}
	}
	http.SetCookie(w, s.cookie("", 0))
	w.WriteHeader(204)
	return nil
}

func (s *Server) me(w http.ResponseWriter, _ *http.Request, u storage.User) error {
	return reply(w, 200, viewUser(u))
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, u storage.User) error {
	var in struct{ Current, New string }
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := s.accounts.ChangeOwnPassword(r.Context(), u, in.Current, in.New); err != nil {
		if errors.Is(err, control.ErrBadLogin) { // 401 would look like an ended session
			return problem{Status: 422, Code: "BAD_LOGIN", Detail: "the current password is wrong"}
		}
		return err
	}
	http.SetCookie(w, s.cookie("", 0)) // every session ended, this one too
	w.WriteHeader(204)
	return nil
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	us, err := s.svc.Store.ListUsers(r.Context())
	if err != nil {
		return err
	}
	out := make([]userView, len(us))
	for i, u := range us {
		out[i] = viewUser(u)
	}
	return reply(w, 200, out)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request, me storage.User) error {
	var in struct{ Name, Role, Password string }
	if err := decode(r, &in); err != nil {
		return err
	}
	u, err := s.accounts.CreateUser(r.Context(), me.Name, in.Name, in.Role, in.Password)
	if err != nil {
		return err
	}
	return reply(w, 201, viewUser(u))
}

func (s *Server) changeUser(w http.ResponseWriter, r *http.Request, me storage.User) error {
	var in struct {
		Role     *string
		Disabled *bool
		Password *string
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	u, err := s.accounts.ChangeUser(r.Context(), me.Name, r.PathValue("name"), control.UserChange(in))
	if err != nil {
		return err
	}
	return reply(w, 200, viewUser(u))
}

func (s *Server) newToken(w http.ResponseWriter, r *http.Request, me storage.User) error {
	var in struct{ Days int }
	if err := decode(r, &in); err != nil {
		return err
	}
	token, until, err := s.accounts.NewToken(r.Context(), me.Name, r.PathValue("name"), in.Days)
	if err != nil {
		return err
	}
	return reply(w, 201, map[string]any{"token": token, "until": until})
}

// ---- what can be tested ----

func (s *Server) plugins(w http.ResponseWriter, _ *http.Request, _ storage.User) error {
	type view struct {
		Info    any  `json:"info"`
		Allowed bool `json:"allowed"` // by guardrails.allowedFaults
	}
	out := []view{}
	for _, inj := range s.svc.Plugins("").All() {
		info := inj.Info()
		out = append(out, view{info, contains(s.svc.Config.Guardrails.AllowedFaults, info.Name)})
	}
	return reply(w, 200, out)
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

type agentView struct {
	storage.Agent
	Connected bool `json:"connected"`
}

// environments never includes addresses or tokens, only what a tester needs.
func (s *Server) environments(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	agents, err := s.svc.Store.ListAgents(r.Context())
	if err != nil {
		return err
	}
	now, err := s.svc.Store.Now(r.Context())
	if err != nil {
		return err
	}
	type view struct {
		Name              string   `json:"name"`
		MaxConcurrentRuns int      `json:"maxConcurrentRuns"`
		Proxies           []string `json:"proxies"`
		// AllowedFaults is what the global and the environment's own list both allow.
		AllowedFaults  []string                   `json:"allowedFaults"`
		Services       []safety.KubernetesService `json:"services"` // Kubernetes services to pick
		Agents         []agentView                `json:"agents"`
		AgentConnected bool                       `json:"agentConnected"`
		Traffic        *trafficView               `json:"traffic,omitempty"` // missing = no extra traffic here
		Windows        *windowsView               `json:"windows,omitempty"` // missing = open at any hour
		Limits         limitsView                 `json:"limits"`
	}
	limits, err := s.svc.TrafficLimits(r.Context())
	if err != nil {
		return err
	}
	rules, err := safety.LoadRules(r.Context(), s.svc.Store)
	if err != nil {
		return err
	}
	envs := []view{}
	for _, name := range s.svc.Config.EnvNames() {
		cfg := s.svc.Config.With(name, rules[name].Rules) // what counts right now
		env, _ := cfg.Env(name)
		v := view{Name: name, MaxConcurrentRuns: env.ConcurrentRuns(), Proxies: append([]string{}, env.Toxiproxy.Proxies...), Agents: []agentView{},
			AllowedFaults: append([]string{}, cfg.FaultsIn(env)...), Services: append([]safety.KubernetesService{}, env.Kubernetes.Services...), Limits: limitsOf(cfg)}
		if env.Load != nil {
			v.Traffic = &trafficView{limits[name], env.Load.HardLimit, env.Load.Names()}
		}
		if env.Windows != nil {
			at, _ := env.Windows.Next(now, 0)
			v.Windows = &windowsView{*env.Windows, at.Equal(now), env.Windows.Local(at)}
		}
		for _, a := range agents {
			if a.Environment == name {
				on := now.Sub(a.LastSeen) < 3*seenEvery
				v.Agents = append(v.Agents, agentView{a, on})
				v.AgentConnected = v.AgentConnected || on
			}
		}
		envs = append(envs, v)
	}
	g := s.svc.Config.Guardrails
	return reply(w, 200, map[string]any{"environments": envs, "guardrails": map[string]any{
		"maxDuration": g.MaxDuration, "maxBlastRadiusPercent": g.MaxBlastRadiusPercent, "maxTargets": g.MaxTargets, "allowedFaults": g.AllowedFaults,
	}})
}

// limitsView are the most an experiment may ask for.
type limitsView struct {
	MaxDuration           experiment.Duration `json:"maxDuration"`
	MaxBlastRadiusPercent int                 `json:"maxBlastRadiusPercent"`
	MaxTargets            int                 `json:"maxTargets"`
}

func limitsOf(cfg *safety.Config) limitsView {
	g := cfg.Guardrails
	return limitsView{g.MaxDuration, g.MaxBlastRadiusPercent, g.MaxTargets}
}

// listRules shows an administrator the outer limits, which are in the settings
// file, and what was made stricter in the app.
func (s *Server) listRules(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	set, err := safety.LoadRules(r.Context(), s.svc.Store)
	if err != nil {
		return err
	}
	type file struct {
		limitsView
		AllowedFaults []string              `json:"allowedFaults"`
		Windows       *safety.WindowsConfig `json:"windows,omitempty"`
	}
	type view struct {
		Environment string `json:"environment"`
		File        file   `json:"file"`
		safety.StoredRules
	}
	out := []view{}
	for _, name := range s.svc.Config.EnvNames() {
		env, _ := s.svc.Config.Env(name)
		out = append(out, view{name, file{limitsOf(s.svc.Config), append([]string{}, s.svc.Config.FaultsIn(env)...), env.Windows}, set[name]})
	}
	return reply(w, 200, out)
}

func (s *Server) setRules(w http.ResponseWriter, r *http.Request, u storage.User) error {
	var in struct {
		Rules   json.RawMessage `json:"rules"`
		Version *int            `json:"version"` // the one the page showed; 0 = never changed
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Rules == nil || string(in.Rules) == "null" || in.Version == nil {
		return problem{Status: 400, Code: "BAD_REQUEST", Detail: "rules and version are required"}
	}
	rules, err := safety.ParseRules(in.Rules)
	if err != nil {
		return problem{Status: 422, Code: safety.CodeInvalidParams, Detail: "rules: " + err.Error()}
	}
	set, err := s.svc.SetRules(r.Context(), u.Name, r.PathValue("name"), *in.Version, rules)
	if err != nil {
		return err
	}
	return reply(w, 200, set)
}

// windowsView says when experiments may run, and from when the next one can.
type windowsView struct {
	safety.WindowsConfig
	OpenNow bool      `json:"openNow"`
	OpensAt time.Time `json:"opensAt"` // on the clock of the environment
}

// trafficView names where extra traffic may go, never the addresses.
type trafficView struct {
	storage.TrafficLimit
	HardLimit int      `json:"hardLimit"`
	Targets   []string `json:"targets"`
}

func (s *Server) setTrafficLimit(w http.ResponseWriter, r *http.Request, u storage.User) error {
	var in struct {
		Limit   *int `json:"limit"`
		Version *int `json:"version"` // the one the page showed; 0 = never changed
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Limit == nil || in.Version == nil {
		return problem{Status: 400, Code: "BAD_REQUEST", Detail: "limit and version are required"}
	}
	l, err := s.svc.SetTrafficLimit(r.Context(), u.Name, r.PathValue("name"), *in.Version, *in.Limit)
	if err != nil {
		return err
	}
	return reply(w, 200, l)
}

// checkTemplates returns the ready-made checks with the query filled in for
// every service, so the page never builds a query itself.
func (s *Server) checkTemplates(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	name := r.URL.Query().Get("environment")
	env, ok := s.svc.Config.Env(name)
	if !ok {
		return problem{Status: 404, Code: "NOT_FOUND", Detail: "no environment " + strconv.Quote(name)}
	}
	type view struct {
		safety.CheckTemplate
		Queries map[string]string `json:"queries"` // service → query
	}
	out := []view{}
	for _, t := range env.Checks.Templates {
		v := view{t, map[string]string{}}
		for _, svc := range env.Checks.Services {
			v.Queries[svc] = t.QueryFor(svc)
		}
		out = append(out, v)
	}
	return reply(w, 200, map[string]any{"services": append([]string{}, env.Checks.Services...), "templates": out})
}

// ---- experiments ----

// readDocument accepts {"document": {...}} as JSON, or the experiment itself as YAML.
func readDocument(r *http.Request) ([]byte, int, error) {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "application/yaml" || ct == "text/yaml" {
		b, err := io.ReadAll(r.Body)
		return b, 0, err
	}
	var in struct {
		Version  int             `json:"version"`
		Document json.RawMessage `json:"document"`
	}
	err := decode(r, &in)
	return in.Document, in.Version, err
}

// badDocument marks a document that could not be read at all as the caller's mistake.
func badDocument(err error) error {
	if p := asProblem(err); p.Status != 503 {
		return err
	}
	return problem{Status: 422, Code: safety.CodeInvalidParams, Detail: err.Error()}
}

func (s *Server) checkDocument(doc []byte) error {
	if _, err := s.svc.CheckDocument(doc); err != nil {
		return badDocument(err)
	}
	return nil
}

func (s *Server) listExperiments(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	es, err := s.svc.Store.ListExperiments(r.Context(), r.URL.Query().Get("archived") == "true")
	if err != nil {
		return err
	}
	for i := range es {
		es[i].Document = nil
	}
	return reply(w, 200, es)
}

func (s *Server) createExperiment(w http.ResponseWriter, r *http.Request, u storage.User) error {
	doc, _, err := readDocument(r)
	if err != nil {
		return err
	}
	return s.create(w, r, u, doc)
}

func (s *Server) create(w http.ResponseWriter, r *http.Request, u storage.User, doc []byte) error {
	if err := s.checkDocument(doc); err != nil {
		return err
	}
	e, err := s.svc.CreateExperiment(r.Context(), u.Name, doc)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/experiments/"+e.ID)
	return reply(w, 201, e)
}

func (s *Server) experiment(r *http.Request) (storage.SavedExperiment, error) {
	v := 0
	if q := r.URL.Query().Get("version"); q != "" {
		var err error
		if v, err = strconv.Atoi(q); err != nil || v < 1 {
			return storage.SavedExperiment{}, problem{Status: 400, Code: "BAD_REQUEST", Detail: "version must be a positive number"}
		}
	}
	return s.svc.Store.GetExperiment(r.Context(), r.PathValue("id"), v)
}

func (s *Server) getExperiment(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	e, err := s.experiment(r)
	if err != nil {
		return err
	}
	return reply(w, 200, e)
}

func (s *Server) updateExperiment(w http.ResponseWriter, r *http.Request, u storage.User) error {
	doc, from, err := readDocument(r)
	if err != nil {
		return err
	}
	if from < 1 {
		return problem{Status: 400, Code: "BAD_REQUEST", Detail: "send the version you edited, so a change by someone else is not lost"}
	}
	if err := s.checkDocument(doc); err != nil {
		return err
	}
	e, err := s.svc.UpdateExperiment(r.Context(), u.Name, r.PathValue("id"), from, doc)
	if err != nil {
		return err
	}
	return reply(w, 200, e)
}

func (s *Server) cloneExperiment(w http.ResponseWriter, r *http.Request, u storage.User) error {
	e, err := s.experiment(r)
	if err != nil {
		return err
	}
	exp, err := experiment.Parse(e.Document)
	if err != nil {
		return err
	}
	exp.Metadata.Name += "-copy"
	doc, err := json.Marshal(exp)
	if err != nil {
		return err
	}
	return s.create(w, r, u, doc)
}

func (s *Server) archive(on bool) userHandler {
	return func(w http.ResponseWriter, r *http.Request, u storage.User) error {
		if err := s.svc.Archive(r.Context(), u.Name, r.PathValue("id"), on); err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	}
}

// exportExperiment returns the file `chaosctl run` accepts.
func (s *Server) exportExperiment(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	e, err := s.experiment(r)
	if err != nil {
		return err
	}
	exp, err := experiment.Parse(e.Document)
	if err != nil {
		return err
	}
	b, err := yaml.Marshal(exp)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": e.ID + "-v" + strconv.Itoa(e.Version) + ".yaml"}))
	_, err = w.Write(b)
	return err
}

func (s *Server) dryRun(w http.ResponseWriter, r *http.Request, u storage.User) error {
	doc, _, err := readDocument(r)
	if err != nil {
		return err
	}
	if err := s.checkDocument(doc); err != nil {
		return err
	}
	j, err := s.svc.DryRun(r.Context(), u.Name, doc)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/runs/"+j.RunID)
	return reply(w, 202, listed(j))
}

// ---- runs ----

func listed(j storage.Job) storage.Job {
	j.Document = nil
	return j
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request, u storage.User) error {
	q := r.URL.Query()
	if q.Has("key") { // the run of one Idempotency-Key, if there is one
		out := []runView{}
		j, err := s.svc.Store.FindJobByKey(r.Context(), q.Get("key"))
		if err != nil {
			return err
		}
		if j != nil {
			out = append(out, runView{Job: listed(*j), MayAnswer: control.MayAnswer(u, *j)})
		}
		return reply(w, 200, out)
	}
	f := storage.JobFilter{ExperimentID: q.Get("experimentId"), Status: q.Get("status"), Environment: q.Get("environment"),
		Name: q.Get("name"), RequestedBy: q.Get("by"), Before: q.Get("before")}
	switch q.Get("state") {
	case "":
	case "unfinished":
		f.Unfinished = true
	case "attention":
		f.NeedsAttention = true
	case "approval":
		f.WaitsApproval = true
	case "finished":
		f.Finished = true
	default:
		return problem{Status: 400, Code: "BAD_REQUEST", Detail: "state must be unfinished, finished, attention or approval"}
	}
	var err error
	if f.Limit, f.Period, err = page(q); err != nil {
		return err
	}
	js, err := s.svc.Store.ListJobs(r.Context(), f)
	if err != nil {
		return err
	}
	out := make([]runView, len(js))
	for i, j := range js {
		out[i] = runView{Job: listed(j), MayAnswer: control.MayAnswer(u, j)}
	}
	return reply(w, 200, out)
}

// page reads what every long list has: how many at most, and the period.
func page(q url.Values) (limit int, p storage.Period, err error) {
	if l := q.Get("limit"); l != "" {
		if limit, err = strconv.Atoi(l); err != nil || limit < 1 || limit > 500 {
			return 0, p, problem{Status: 400, Code: "BAD_REQUEST", Detail: "limit must be 1..500"}
		}
	}
	for name, t := range map[string]*time.Time{"from": &p.From, "to": &p.To} {
		if v := q.Get(name); v != "" {
			// Outside of these years a database can't store it.
			if *t, err = time.Parse(time.RFC3339, v); err != nil || t.UTC().Year() < 1 || t.UTC().Year() > 9999 {
				return 0, p, problem{Status: 400, Code: "BAD_REQUEST", Detail: name + " must be a time such as 2026-12-23T00:00:00Z"}
			}
		}
	}
	return limit, p, nil
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	q := r.URL.Query()
	f := storage.AuditFilter{User: q.Get("user"), Action: q.Get("action"), About: q.Get("about")}
	var err error
	if f.Limit, f.Period, err = page(q); err != nil {
		return err
	}
	if b := q.Get("before"); b != "" {
		if f.Before, err = strconv.ParseInt(b, 10, 64); err != nil || f.Before < 1 {
			return problem{Status: 400, Code: "BAD_REQUEST", Detail: "before must be the number of an entry"}
		}
	}
	out, err := s.svc.Store.ListAudit(r.Context(), f)
	if err != nil {
		return err
	}
	return reply(w, 200, out)
}

func (s *Server) startRun(w http.ResponseWriter, r *http.Request, u storage.User) error {
	var in struct {
		ExperimentID string `json:"experimentId"`
		Version      int    `json:"version"`
		Seed         int64  `json:"seed,string"`
		BuildURL     string `json:"buildUrl"` // of a pipeline
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	key := r.Header.Get("Idempotency-Key")
	if len(key) > 200 || in.Version < 0 || in.Seed < 0 {
		return problem{Status: 400, Code: "BAD_REQUEST", Detail: "Idempotency-Key is limited to 200 characters; version and seed can't be negative"}
	}
	j, created, err := s.svc.Start(r.Context(), u.Name, control.StartRequest{ExperimentID: in.ExperimentID, Version: in.Version, Seed: in.Seed, IdempotencyKey: key,
		BuildURL: in.BuildURL, Pipeline: u.Role == control.RolePipeline})
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/runs/"+j.RunID)
	if !created {
		return reply(w, 200, listed(j))
	}
	return reply(w, 201, listed(j))
}

type runView struct {
	storage.Job
	QueuePosition int      `json:"queuePosition"`         // runs ahead of a waiting one
	MayAnswer     []string `json:"mayAnswer"`             // teams the caller can approve it for; "" = administrators
	ManualSteps   []string `json:"manualSteps,omitempty"` // how to undo by hand what may still be active
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request, u storage.User) error {
	j, err := s.svc.Store.GetJob(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	v := runView{Job: j, MayAnswer: control.MayAnswer(u, j)}
	if v.QueuePosition, err = s.svc.QueuePosition(r.Context(), j); err != nil {
		return err
	}
	if j.State == storage.JobDone && j.ExitCode == storage.ExitNeedsManual {
		if v.ManualSteps, err = s.svc.ManualSteps(r.Context(), j); err != nil {
			return err
		}
	}
	return reply(w, 200, v)
}

func (s *Server) getReport(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	b, err := s.svc.Store.LoadReport(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	_, err = w.Write(b)
	return err
}

func (s *Server) abortRun(w http.ResponseWriter, r *http.Request, u storage.User) error {
	var in struct{ Reason string }
	if err := decode(r, &in); err != nil {
		return err
	}
	j, err := s.svc.Store.GetJob(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if !control.MayAbort(u, j) {
		return problem{Status: 403, Code: "FORBIDDEN", Detail: "a pipeline can only end the runs that it started"}
	}
	j, err = s.svc.Abort(r.Context(), u.Name, j.RunID, cut(in.Reason))
	if err != nil {
		return err
	}
	return reply(w, 202, listed(j))
}

// cut keeps a reason to one readable line.
func cut(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return s
}

func (s *Server) retryRollback(w http.ResponseWriter, r *http.Request, u storage.User) error {
	j, err := s.svc.RetryRollback(r.Context(), u.Name, r.PathValue("id"))
	if err != nil {
		return err
	}
	return reply(w, 202, listed(j))
}

// streamEvents sends the whole history of a run, then what happens live, as
// server-sent events. Every event has its number as ID: a browser that lost
// the connection sends the last one it saw and misses nothing.
//
//	event: run      one runner event        (id: its number)
//	event: status   the run as it is now    (when it changed)
//	event: end      the run is over; nothing follows
func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	after := int64(0)
	if id := r.Header.Get("Last-Event-ID"); id != "" {
		var err error
		if after, err = strconv.ParseInt(id, 10, 64); err != nil || after < 0 {
			return problem{Status: 400, Code: "BAD_REQUEST", Detail: "Last-Event-ID must be a number"}
		}
	}
	ctx, runID := r.Context(), r.PathValue("id")
	if _, err := s.svc.Store.GetJob(ctx, runID); err != nil {
		return err
	}
	rc := http.NewResponseController(w)
	send := func(f string, a ...any) error {
		_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second)) // a stuck client must not hold us forever
		if _, err := fmt.Fprintf(w, f, a...); err != nil {
			return err
		}
		return rc.Flush()
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	if err := send("retry: 2000\n\n"); err != nil {
		return err
	}
	var last string
	ping, session := time.Now(), time.Now()
	for {
		// The run is read before its events: if it is over now, every event of
		// it is already stored, and the batch below is the last one.
		j, err := s.svc.Store.GetJob(ctx, runID)
		if err != nil {
			return err // the browser reconnects
		}
		const batch = 500
		ev, err := s.svc.Store.Events(ctx, runID, after, batch)
		if err != nil {
			return err
		}
		for _, e := range ev {
			if err := send("id: %d\nevent: run\ndata: %s\n\n", e.Seq, e.Data); err != nil {
				return err
			}
			after = e.Seq
		}
		if len(ev) == batch {
			continue
		}
		b, err := json.Marshal(listed(j))
		if err != nil {
			return err
		}
		if string(b) != last {
			last = string(b)
			if err := send("event: status\ndata: %s\n\n", b); err != nil {
				return err
			}
			ping = time.Now()
		}
		if j.State == storage.JobDone {
			return send("event: end\ndata: {}\n\n")
		}
		if time.Since(ping) > 15*time.Second {
			ping = time.Now()
			if err := send(": ping\n\n"); err != nil {
				return err
			}
		}
		if time.Since(session) > 30*time.Second {
			session = time.Now()
			if _, err := s.caller(r); err != nil {
				return err // signed out or disabled meanwhile
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.closing:
			return nil
		case <-time.After(s.streamPoll):
		}
	}
}

// ---- kill switch ----

func (s *Server) getKillSwitch(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	k, err := s.svc.Store.KillSwitch(r.Context())
	if err != nil {
		return err
	}
	return reply(w, 200, k)
}

func (s *Server) activateKillSwitch(w http.ResponseWriter, r *http.Request, u storage.User) error {
	var in struct{ Reason string }
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Reason = cut(in.Reason); in.Reason == "" {
		return problem{Status: 422, Code: "REASON_REQUIRED", Detail: "say why, so the others know what is going on"}
	}
	k, err := s.svc.ActivateKillSwitch(r.Context(), u.Name, in.Reason)
	if err != nil {
		return err
	}
	return reply(w, 202, k)
}

func (s *Server) resetKillSwitch(w http.ResponseWriter, r *http.Request, u storage.User) error {
	err := s.svc.ResetKillSwitch(r.Context(), u.Name)
	if errors.Is(err, storage.ErrConflict) {
		return problem{Status: 409, Code: "RUNS_NOT_FINISHED", Detail: "some runs are still rolling back, wait until they are done"}
	}
	if err != nil {
		return err
	}
	return reply(w, 200, storage.KillSwitch{})
}
