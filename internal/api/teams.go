package api

import (
	"net/http"

	"github.com/Mostafaa021/chaos-service/internal/storage"
)

// teams is for administrators only, because it lists every account.
func (s *Server) teams(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	names, err := s.svc.Store.ListTeams(r.Context())
	if err != nil {
		return err
	}
	users, err := s.svc.Store.ListUsers(r.Context())
	if err != nil {
		return err
	}
	services, err := s.svc.Services(r.Context())
	if err != nil {
		return err
	}
	members := make([]userView, len(users))
	for i, u := range users {
		members[i] = viewUser(u)
	}
	return reply(w, 200, map[string]any{"teams": names, "users": members, "services": services})
}

func (s *Server) createTeam(w http.ResponseWriter, r *http.Request, me storage.User) error {
	var in struct{ Name string }
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := s.svc.CreateTeam(r.Context(), me.Name, in.Name); err != nil {
		return err
	}
	return reply(w, 201, map[string]string{"name": in.Name})
}

func (s *Server) deleteTeam(w http.ResponseWriter, r *http.Request, me storage.User) error {
	if err := s.svc.DeleteTeam(r.Context(), me.Name, r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) setMember(w http.ResponseWriter, r *http.Request, me storage.User) error {
	var in struct{ Team *string }
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Team == nil {
		return problem{Status: 400, Code: "BAD_REQUEST", Detail: "team is required, \"\" for none"}
	}
	u, err := s.svc.SetMember(r.Context(), me.Name, r.PathValue("name"), *in.Team)
	if err != nil {
		return err
	}
	return reply(w, 200, viewUser(u))
}

func (s *Server) setOwner(w http.ResponseWriter, r *http.Request, me storage.User) error {
	var in struct {
		storage.Owner
		From *string `json:"from"` // the team the page showed
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.From == nil {
		return problem{Status: 400, Code: "BAD_REQUEST", Detail: "from is required, \"\" for a service without owner"}
	}
	if err := s.svc.SetOwner(r.Context(), me.Name, *in.From, in.Owner); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

// approvers says who will be asked if the caller starts this document now, saved
// or not. Outside the time window of its environment that is a refusal.
func (s *Server) approvers(w http.ResponseWriter, r *http.Request, u storage.User) error {
	doc, _, err := readDocument(r)
	if err != nil {
		return err
	}
	exp, err := s.svc.CheckDocument(doc)
	if err != nil {
		return badDocument(err)
	}
	if err := s.svc.AdmitWindow(r.Context(), exp); err != nil {
		return err
	}
	asked, err := s.svc.Approvers(r.Context(), u.Name, exp)
	if err != nil {
		return err
	}
	return reply(w, 200, map[string]any{"teams": append([]string{}, asked...)})
}

func (s *Server) answerRun(w http.ResponseWriter, r *http.Request, u storage.User) error {
	var in struct {
		Team     *string `json:"team"` // "" = as administrator, for a target nobody knows
		Approved *bool   `json:"approved"`
		Reason   string  `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Team == nil || in.Approved == nil {
		return problem{Status: 400, Code: "BAD_REQUEST", Detail: "team and approved are required"}
	}
	if !*in.Approved && cut(in.Reason) == "" {
		return problem{Status: 422, Code: "REASON_REQUIRED", Detail: "say why you decline, so that the other team can react"}
	}
	j, err := s.svc.Decide(r.Context(), u, r.PathValue("id"), storage.Approval{Team: *in.Team, Approved: *in.Approved, Reason: cut(in.Reason)})
	if err != nil {
		return err
	}
	return reply(w, 200, listed(j))
}
