package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// The project choice (the header dropdown): one project id, or 0 for All
// projects. It is kept in a cookie of its own, apart from the 12-hour
// sign-in, so it survives closing the browser and signing in again.
const choiceCookieName = "factory_hub_project"
const choiceMaxAge = 400 * 24 * 60 * 60

// menuItem is one row of the main menu. The same table gives the menu, the
// current-page mark and the page a project switch leads to.
type menuItem struct {
	Key   string
	Path  string
	Label string
}

var menu = []menuItem{
	{"home", "/", "Needs you"},
	{"requirements", "/requirements", "Requirements"},
	{"epics", "/epics", "Epics"},
	{"tasks", "/tasks", "Tasks"},
	{"sessions", "/sessions", "Sessions"},
	{"gallery", "/gallery", "Gallery"},
	{"tests", "/tests", "Tests"},
	{"release", "/release", "Release"},
	{"workers", "/workers", "Workers"},
	{"settings", "/settings", "Settings"},
}

// switchTarget is where a project switch from the page with this key goes.
func switchTarget(key string) string {
	for _, m := range menu {
		if m.Key != key {
			continue
		}
		return m.Path
	}
	return "/"
}

// choiceState is what requireSession loads once per request.
type choiceState struct {
	Projects []store.Project
	ID       int64 // 0 = All projects
}

const ctxKeyChoice ctxKey = ctxKeySession + 1

func choiceFromContext(ctx context.Context) *choiceState {
	c, _ := ctx.Value(ctxKeyChoice).(*choiceState)
	if c == nil {
		return &choiceState{}
	}
	return c
}

func (c *choiceState) has(id int64) bool {
	for _, p := range c.Projects {
		if p.ID == id {
			return true
		}
	}
	return false
}

// loadChoice reads the projects and the remembered choice. A missing,
// malformed or unknown id means All projects.
func (s *Server) loadChoice(r *http.Request) (*choiceState, bool, error) {
	projects, err := s.store.Projects()
	if err != nil {
		return nil, false, err
	}
	c := &choiceState{Projects: projects}
	ck, err := r.Cookie(choiceCookieName)
	if err != nil {
		return c, false, nil
	}
	if id, perr := strconv.ParseInt(ck.Value, 10, 64); perr == nil && c.has(id) {
		c.ID = id
	}
	return c, true, nil
}

// writeChoice puts the choice in the response, replacing an earlier one.
func (s *Server) writeChoice(w http.ResponseWriter, id int64) {
	h := w.Header()
	var keep []string
	for _, v := range h.Values("Set-Cookie") {
		if !strings.HasPrefix(v, choiceCookieName+"=") {
			keep = append(keep, v)
		}
	}
	h.Del("Set-Cookie")
	for _, v := range keep {
		h.Add("Set-Cookie", v)
	}
	val := "all"
	if id != 0 {
		val = strconv.FormatInt(id, 10)
	}
	http.SetCookie(w, &http.Cookie{
		Name: choiceCookieName, Value: val, Path: "/", MaxAge: choiceMaxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: !s.cfg.InsecureCookies,
	})
}

// choose sets the choice outright (0 = All projects). Call it before
// baseData and before the header is written.
func (s *Server) choose(w http.ResponseWriter, r *http.Request, id int64) {
	c := choiceFromContext(r.Context())
	c.ID = id
	s.writeChoice(w, id)
}

// follow is the rule for opening an item: another single project chosen
// switches to the item's project, All projects stays. Background (htmx)
// requests never change the choice.
func (s *Server) follow(w http.ResponseWriter, r *http.Request, projectID int64) {
	if r.Header.Get("HX-Request") != "" {
		return
	}
	c := choiceFromContext(r.Context())
	if c.ID != 0 && c.ID != projectID {
		s.choose(w, r, projectID)
	}
}

// handleChoice is POST /choice: set the choice, then go to the path the menu
// table gives for the page key. Never a path taken from the form.
func (s *Server) handleChoice(w http.ResponseWriter, r *http.Request) {
	var id int64
	if v := r.PostFormValue("project"); v != "" && v != "all" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || !choiceFromContext(r.Context()).has(n) {
			http.NotFound(w, r)
			return
		}
		id = n
	}
	s.choose(w, r, id)
	page := r.PostFormValue("page")
	redirect(w, r, switchPath(page, r.PostFormValue("filter") != "", r.PostForm["state"]))
}
