package web

import (
	"errors"
	"net/http"
	"slices"

	"github.com/aros-utveckling/house-auth-client"
	"github.com/aros-utveckling/factory-hub/internal/roles"
)

type loginPageData struct {
	Error string
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	render(w, s.loginTmpl, "login", loginPageData{})
}

// handleRoot is also the URL registered with homeauth, so a dashboard launch
// lands here with a single-use ?homeauth_token=.
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if token := r.URL.Query().Get("homeauth_token"); token != "" {
		s.handleDashboardLaunch(w, r, token)
		return
	}
	s.requireSession(s.handleHome)(w, r)
}

func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.StartOIDC(w, r, s.cfg.ServiceKey, s.cfg.RedirectURI); err != nil {
		render(w, s.loginTmpl, "login", loginPageData{Error: "Could not start sign-in. Please try again."})
	}
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	sess, err := s.auth.FinishOIDC(w, r, s.cfg.ServiceKey, s.cfg.ServiceSecret, s.cfg.RedirectURI)
	if err != nil {
		msg := "Could not verify account access. Please try again."
		if errors.Is(err, authclient.ErrRejected) {
			msg = "Sign-in was cancelled or expired. Please try again."
		}
		render(w, s.loginTmpl, "login", loginPageData{Error: msg})
		return
	}
	if msg := s.finishLogin(w, r, sess); msg != "" {
		render(w, s.loginTmpl, "login", loginPageData{Error: msg})
	}
}

func (s *Server) handleDashboardLaunch(w http.ResponseWriter, r *http.Request, token string) {
	sess, err := s.auth.VerifyServiceToken(r.Context(), s.cfg.ServiceKey, s.cfg.ServiceSecret, token)
	if err != nil {
		render(w, s.loginTmpl, "login", loginPageData{Error: "Sign-in link expired or invalid. Please sign in again."})
		return
	}
	if msg := s.finishLogin(w, r, sess); msg != "" {
		render(w, s.loginTmpl, "login", loginPageData{Error: msg})
	}
}

// finishLogin gates on the "user" role and returns the message to show when
// denied, or "" once it has written the redirect.
func (s *Server) finishLogin(w http.ResponseWriter, r *http.Request, sess authclient.ServiceSession) string {
	if !slices.Contains(sess.Roles, roles.User) {
		return "Account not permitted. This account isn't allowed to sign in. Contact your administrator."
	}
	if _, err := s.store.UpsertUser(sess.UserID, sess.Email); err != nil {
		return "Could not verify account access. Please try again."
	}
	sessID, err := s.sessions.Create(session{UserID: sess.UserID, Email: sess.Email})
	if err != nil {
		return "Could not start a session. Please try again."
	}
	s.setSessionCookie(w, sessID)
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return ""
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		s.sessions.Delete(cookie.Value)
	}
	s.clearSessionCookie(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
