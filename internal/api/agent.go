package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/Mostafaa021/chaos-service/internal/agentproto"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// seenEvery limits how often an agent's "last seen" is written: agents ask for
// work every few seconds. An agent silent for 3 times as long counts as gone.
const seenEvery = 10 * time.Second

type agentHandler func(w http.ResponseWriter, r *http.Request, environment string) error

func (s *Server) agentRoutes(m *http.ServeMux) {
	agent := func(pattern string, h agentHandler) {
		m.Handle(pattern, s.wrap(func(w http.ResponseWriter, r *http.Request) error {
			env, err := s.agentEnvironment(r)
			if err != nil {
				return err
			}
			return h(w, r, env)
		}))
	}
	// run also checks that the run belongs to the agent's environment: a token
	// must not give access to any other one.
	run := func(pattern string, h agentHandler) {
		agent(pattern, func(w http.ResponseWriter, r *http.Request, env string) error {
			j, err := s.svc.Store.GetJob(r.Context(), r.PathValue("id"))
			if err != nil {
				return err
			}
			if j.Environment != env {
				return fmt.Errorf("run %s: %w", j.RunID, storage.ErrNotFound)
			}
			return h(w, r, env)
		})
	}
	agent("POST /agent/register", s.agentRegister)
	agent("POST /agent/claim", s.agentClaim)
	run("POST /agent/runs/{id}/heartbeat", s.agentHeartbeat)
	run("POST /agent/runs/{id}/record", s.agentRecord)
	run("POST /agent/runs/{id}/events", s.agentEvents)
	run("POST /agent/runs/{id}/report", s.agentReport)
}

func (s *Server) agentRegister(w http.ResponseWriter, r *http.Request, env string) error {
	var in agentproto.Register
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Name == "" || len(in.Name) > 200 || len(in.Version) > 64 {
		return problem{Status: 422, Code: "INVALID_AGENT", Detail: "an agent needs a name of at most 200 characters"}
	}
	set := s.svc.Settings(env)
	if in.Cluster == "" && set.Cluster != "" { // it doesn't know yet that it has to say where it is
		return reply(w, 200, set)
	}
	if err := rightCluster(set, in.Cluster); err != nil {
		return err
	}
	// The name is only unique within its environment.
	if err := s.svc.Store.SaveAgent(r.Context(), storage.Agent{Name: env + "/" + in.Name, Environment: env, Version: in.Version}); err != nil {
		return err
	}
	return reply(w, 200, set)
}

// rightCluster keeps out an agent that was installed with the token of another
// cluster's environment (design §23).
func rightCluster(set agentproto.Settings, cluster string) error {
	if set.Cluster == "" || cluster == set.Cluster {
		return nil
	}
	if cluster == "" { // the setting is newer than the agent's start, or the agent is older than the setting
		cluster = "an unknown one: restart or update it"
	}
	return problem{Status: 403, Code: "WRONG_CLUSTER", Detail: fmt.Sprintf("environment %s belongs to the cluster %s, but this agent runs in %s", set.Environment, set.Cluster, cluster)}
}

func (s *Server) agentClaim(w http.ResponseWriter, r *http.Request, env string) error {
	var in agentproto.Claim
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Name == "" || in.Kind != storage.JobRun && in.Kind != storage.JobDryRun {
		return problem{Status: 422, Code: "INVALID_AGENT", Detail: "name and kind (run or dryrun) are required"}
	}
	if err := rightCluster(s.svc.Settings(env), in.Cluster); err != nil {
		return err
	}
	a, err := s.svc.Claim(r.Context(), env, in.Name, in.Kind)
	if err != nil {
		return err
	}
	if a == nil {
		w.WriteHeader(204)
		return nil
	}
	return reply(w, 200, a)
}

func (s *Server) agentHeartbeat(w http.ResponseWriter, r *http.Request, _ string) error {
	var in agentproto.Heartbeat
	if err := decode(r, &in); err != nil {
		return err
	}
	j, err := s.svc.Store.Renew(r.Context(), r.PathValue("id"), in.Token, s.svc.Timings.Lease)
	if err != nil {
		return err
	}
	return reply(w, 200, agentproto.HeartbeatReply{Abort: j.AbortRequested, Reason: j.AbortReason})
}

func (s *Server) agentRecord(w http.ResponseWriter, r *http.Request, _ string) error {
	var in agentproto.Record
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Record == nil || in.Record.RunID != r.PathValue("id") {
		return problem{Status: 422, Code: "INVALID_RECORD", Detail: "the record must be of this run"}
	}
	if err := s.svc.Store.SaveRunFenced(r.Context(), in.Record, in.Token); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) agentEvents(w http.ResponseWriter, r *http.Request, _ string) error {
	var in agentproto.Events
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := s.svc.Store.AppendEvents(r.Context(), r.PathValue("id"), in.Token, in.Events); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) agentReport(w http.ResponseWriter, r *http.Request, _ string) error {
	var in agentproto.Report
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Status == "" || in.ExitCode < 0 || in.ExitCode > 4 {
		return problem{Status: 422, Code: "INVALID_REPORT", Detail: "status and an exit code of 0..4 are required"}
	}
	id := r.PathValue("id")
	if err := s.svc.Store.Finish(r.Context(), id, in.Token, storage.JobResult{Status: in.Status, Reason: in.Reason, ExitCode: in.ExitCode, Report: in.Report}); err != nil {
		return err
	}
	s.log.Info("run finished", "run", id, "status", in.Status, "exit", in.ExitCode, "reason", in.Reason)
	w.WriteHeader(204)
	return nil
}
