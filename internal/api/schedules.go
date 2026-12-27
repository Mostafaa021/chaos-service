package api

import (
	"net/http"

	"github.com/Mostafaa021/chaos-service/internal/control"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

func (s *Server) listSchedules(w http.ResponseWriter, r *http.Request, _ storage.User) error {
	all, err := s.svc.Schedules(r.Context())
	if err != nil {
		return err
	}
	return reply(w, 200, all)
}

// scheduleInput is what a person may set. Everything else is the server's.
type scheduleInput struct {
	Name    string       `json:"name"`
	On      bool         `json:"on"`
	Plan    control.Plan `json:"plan"`
	Version int          `json:"version"` // the one the page showed, for a change
}

func (s *Server) saveSchedule(w http.ResponseWriter, r *http.Request, u storage.User, id string, status int) error {
	var in scheduleInput
	if err := decode(r, &in); err != nil {
		return err
	}
	got, err := s.svc.SaveSchedule(r.Context(), u, in.Version, control.ScheduleInfo{ID: id, Name: in.Name, On: in.On, Plan: in.Plan})
	if err != nil {
		return err
	}
	return reply(w, status, got)
}

func (s *Server) createSchedule(w http.ResponseWriter, r *http.Request, u storage.User) error {
	return s.saveSchedule(w, r, u, "", 201)
}

func (s *Server) updateSchedule(w http.ResponseWriter, r *http.Request, u storage.User) error {
	return s.saveSchedule(w, r, u, r.PathValue("id"), 200)
}

func (s *Server) deleteSchedule(w http.ResponseWriter, r *http.Request, u storage.User) error {
	if err := s.svc.DeleteSchedule(r.Context(), u.Name, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}
