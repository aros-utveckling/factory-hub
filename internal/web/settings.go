package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

type settingsData struct {
	baseData
	LeaseMinutes int
	AttemptLimit int
	IdleMinutes  int
	RoundLimit   int
	Problems     []string
	Saved        bool
}

// handleSettings shows the lease length, attempt limit (TQ-33) and session
// idle time (RQ-26).
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	l, err := s.store.Limits()
	if err != nil {
		serverError(w, err)
		return
	}
	data := settingsData{baseData: s.baseData(r), LeaseMinutes: int(l.LeaseLength.Minutes()), AttemptLimit: l.AttemptLimit,
		IdleMinutes: int(l.SessionIdle.Minutes()), RoundLimit: l.RoundLimit, Saved: r.URL.Query().Has("saved")}
	data.Active = "settings"
	render(w, s.settingsTmpl, "layout", data)
}

func (s *Server) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	num := func(k string) int { n, _ := strconv.Atoi(r.PostFormValue(k)); return n }
	data := settingsData{baseData: s.baseData(r), LeaseMinutes: num("lease_minutes"), AttemptLimit: num("attempt_limit"),
		IdleMinutes: num("idle_minutes"), RoundLimit: num("round_limit")}
	err := s.store.SetLimits(data.LeaseMinutes, data.AttemptLimit, data.IdleMinutes)
	if err == nil && r.PostForm.Has("round_limit") {
		err = s.store.SetRoundLimit(data.RoundLimit) // TQ-57
	}
	var verr *store.ValidationError
	if errors.As(err, &verr) {
		data.Problems = verr.Problems
		data.Active = "settings"
		w.WriteHeader(http.StatusUnprocessableEntity)
		render(w, s.settingsTmpl, "layout", data)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/settings?saved")
}
