package web

import (
	"net/http"
	"time"

	house "github.com/aros-utveckling/house-app/web"
)

const sessionCookieName = "factory_hub_session"
const sessionTTL = 12 * time.Hour

// session is the server-side record behind the opaque cookie value. It is
// intentionally not the homeauth JWT itself: homeauth's token is used only
// once, at login, to prove identity; afterwards this app has its own
// short-lived session, independent of the auth server.
type session struct {
	UserID int64
	Email  string
}

type sessionStore = house.Store[session]

func newSessionStore() *sessionStore { return house.NewStore[session](sessionTTL) }

func (s *Server) cookieConfig() house.CookieConfig {
	return house.CookieConfig{Name: sessionCookieName, TTL: sessionTTL, Insecure: s.cfg.InsecureCookies}
}

// setSessionCookie marks the cookie Secure unless the server was started
// with InsecureCookies (local plain-HTTP development only — browsers refuse
// Secure cookies over http:// on anything but localhost).
func (s *Server) setSessionCookie(w http.ResponseWriter, id string) {
	house.SetCookie(w, s.cookieConfig(), id)
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	house.ClearCookie(w, s.cookieConfig())
}
