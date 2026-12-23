package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// acceptField is one shown draft in an Accept all form: its number and the
// token of what the page showed.
type acceptField struct {
	Number int64
	Token  string
}

// acceptForm is the Accept all button and the versions its form carries.
type acceptForm struct {
	Action string
	N      int // drafts with a test: what the button can approve
	Fields []acceptField
}

// acceptResult is what a press of an accept-all button did, for the page.
type acceptResult struct {
	Approved int
	Left     []store.LeftDraft
	Project  int64
}

// newAcceptForm covers the given drafts, tokens from the data the page is
// rendered from. Drafts without a test are carried but not counted.
func newAcceptForm(action string, reqs []store.Requirement) acceptForm {
	f := acceptForm{Action: action}
	for _, r := range reqs {
		if r.Draft == nil {
			continue
		}
		f.Fields = append(f.Fields, acceptField{r.Number, store.DraftToken(*r.Draft)})
		if len(r.Draft.Tests) > 0 {
			f.N++
		}
	}
	return f
}

// shownDrafts reads the form's fields: "draft" holds the number, "token"
// the token, side by side.
func shownDrafts(r *http.Request) []store.ShownDraft {
	nums, toks := r.PostForm["draft"], r.PostForm["token"]
	var out []store.ShownDraft
	for i, n := range nums {
		v, err := strconv.ParseInt(n, 10, 64)
		if err != nil || i >= len(toks) {
			continue
		}
		out = append(out, store.ShownDraft{Number: v, Token: toks[i]})
	}
	return out
}

func (s *Server) handleSessionAcceptAll(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "session")
	if !ok {
		return
	}
	ss, err := s.store.Session(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	done, left, err := s.store.AcceptAllDrafts(ss.ProjectID, id, shownDrafts(r), who)
	if err != nil {
		actionError(w, r, err)
		return
	}
	if len(left) == 0 {
		redirect(w, r, "/sessions/"+strconv.FormatInt(id, 10))
		return
	}
	s.renderSessionResult(w, r, id, &acceptResult{Approved: len(done), Left: left, Project: ss.ProjectID})
}

func (s *Server) handleRequirementsAcceptAll(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.choose(w, r, p.ID)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	done, left, err := s.store.AcceptAllDrafts(p.ID, 0, shownDrafts(r), who)
	if err != nil {
		actionError(w, r, err)
		return
	}
	if len(left) == 0 {
		redirect(w, r, "/requirements")
		return
	}
	s.renderRequirements(w, r, &acceptResult{Approved: len(done), Left: left, Project: p.ID})
}

// epicApproveForm is the Approve all button of the Epics page.
type epicApproveForm struct {
	Action string
	N      int
	Fields []acceptField
}

// epicResult is what a press of Approve all did, for the Epics page.
type epicResult struct {
	Approved int
	Left     []store.LeftEpic
}

func shownEpics(r *http.Request) []store.ShownEpic {
	nums, toks := r.PostForm["epic"], r.PostForm["token"]
	var out []store.ShownEpic
	for i, n := range nums {
		v, err := strconv.ParseInt(n, 10, 64)
		if err != nil || i >= len(toks) {
			continue
		}
		out = append(out, store.ShownEpic{Number: v, Token: toks[i]})
	}
	return out
}

// epicsReturn is the Epics address with the same ticks as the page had.
func epicsReturn(r *http.Request) string {
	q := url.Values{}
	if r.URL.Query().Has("filter") || r.URL.Query().Has("state") {
		q.Set("filter", "1")
		for _, s := range knownStates("epics", r.URL.Query()["state"]) {
			q.Add("state", s)
		}
	}
	if len(q) == 0 {
		return "/epics"
	}
	return "/epics?" + q.Encode()
}

func (s *Server) handleEpicsApproveAll(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.choose(w, r, p.ID)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	done, left, err := s.store.ApproveAllEpics(p.ID, shownEpics(r), who)
	if err != nil {
		actionError(w, r, err)
		return
	}
	if len(done) > 0 {
		s.waiters.wakeAll()
	}
	if len(left) == 0 {
		redirect(w, r, epicsReturn(r))
		return
	}
	s.renderEpicsPage(w, r, nil, http.StatusOK, &epicResult{Approved: len(done), Left: left})
}
