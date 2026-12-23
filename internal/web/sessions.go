package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

func (s *Server) handleSessionOpen(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.choose(w, r, p.ID)
	workerID, _ := strconv.ParseInt(r.PostFormValue("worker"), 10, 64)
	id, err := s.store.OpenSession(p.ID, workerID)
	if err != nil {
		actionError(w, r, err)
		return
	}
	redirect(w, r, fmt.Sprintf("/sessions/%d", id))
}

// SessionView is everything the session page shows (RQ-28).
type SessionView struct {
	Project  store.Project
	Session  store.Session
	Worker   store.Worker
	Workers  []store.Worker // the project's workers, for move and reopen
	Messages []store.Message
	Task     *store.Task
	// Busy is set while the allocated worker still holds a run of another
	// task, which must finish first (RQ-22).
	Busy bool
	// GivenBack is the open task's last run when the worker gave it back
	// (TQ-61), so the page can show why and until when.
	GivenBack *store.Run
	Drafts    []draftView
	Names     map[string]string
	// Choices are the forms of the unanswered choices of an open session.
	Choices []choiceForm
	// Unanswered are the IDs of all unanswered choices, open session or not.
	Unanswered []int64
	// Accept is the Accept all form for this session's own drafts (nil when
	// none has a test); OtherDrafts: the list has drafts from elsewhere.
	Accept      *acceptForm
	OtherDrafts bool
	Stamp       string
}

type sessionData struct {
	baseData
	SessionView
	Problems []string
	Text     string // the written text, kept after a refusal
	Result   *acceptResult
}

// draftView is a draft compared with its approved version.
type draftView struct {
	Number          int64
	Draft           store.Version
	Approved        *store.Version
	TitleChanged    bool
	TextChanged     bool
	PriorityChanged bool
	PicturesChanged bool // the pictures differ from the approved version's: image, order or caption
	Tests           []testDiff
}

type testDiff struct {
	Number int64
	Old    *store.Test
	New    *store.Test
	Status string // new, removed, changed or same
}

// picturesDiffer says whether two lists differ in image, order or caption.
func picturesDiffer(a, b []store.Image) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Caption != b[i].Caption {
			return true
		}
	}
	return false
}

func compareDraft(r store.Requirement) draftView {
	d := draftView{Number: r.Number, Draft: *r.Draft, Approved: r.Approved}
	old := map[int64]*store.Test{}
	if a := r.Approved; a != nil {
		d.TitleChanged = a.Title != d.Draft.Title
		d.TextChanged = a.Text != d.Draft.Text
		d.PriorityChanged = a.Priority != d.Draft.Priority
		d.PicturesChanged = picturesDiffer(a.Pictures, d.Draft.Pictures)
		for i := range a.Tests {
			old[a.Tests[i].Number] = &a.Tests[i]
		}
	}
	seen := map[int64]bool{}
	for i := range d.Draft.Tests {
		t := &d.Draft.Tests[i]
		seen[t.Number] = true
		td := testDiff{Number: t.Number, New: t, Old: old[t.Number], Status: "same"}
		switch {
		case td.Old == nil:
			td.Status = "new"
		case *td.Old != *t:
			td.Status = "changed"
		}
		d.Tests = append(d.Tests, td)
	}
	if r.Approved != nil {
		for i := range r.Approved.Tests {
			t := &r.Approved.Tests[i]
			if !seen[t.Number] {
				d.Tests = append(d.Tests, testDiff{Number: t.Number, Old: t, Status: "removed"})
			}
		}
	}
	return d
}

func (s *Server) loadSessionView(id int64) (SessionView, error) {
	var v SessionView
	ss, err := s.store.Session(id)
	if err != nil {
		return v, err
	}
	v.Session = ss
	if v.Project, err = s.store.Project(ss.ProjectID); err != nil {
		return v, err
	}
	if v.Worker, err = s.store.Worker(ss.WorkerID); err != nil {
		return v, err
	}
	all, err := s.store.Workers()
	if err != nil {
		return v, err
	}
	for _, wk := range all {
		for _, pid := range wk.ProjectIDs {
			if pid == ss.ProjectID {
				v.Workers = append(v.Workers, wk)
			}
		}
	}
	if v.Messages, err = s.store.Messages(id); err != nil {
		return v, err
	}
	for _, f := range unansweredChoices(id, v.Messages) {
		v.Unanswered = append(v.Unanswered, f.MessageID)
		if ss.Open() {
			v.Choices = append(v.Choices, f)
		}
	}
	if v.Task, err = s.store.OpenWriteTask(id); err != nil {
		return v, err
	}
	if v.Task != nil && v.Task.State == store.TaskReady {
		runs, err := s.store.Runs(v.Task.ID)
		if err != nil {
			return v, err
		}
		if n := len(runs); n > 0 && runs[n-1].Outcome == store.OutcomeGivenBack {
			v.GivenBack = &runs[n-1]
		}
	}
	if ss.Open() {
		st, err := s.store.WorkerStatus(ss.WorkerID)
		if err != nil {
			return v, err
		}
		v.Busy = st.CurrentTaskID != 0 && (v.Task == nil || st.CurrentTaskID != v.Task.ID)
	}
	reqs, err := s.store.Requirements(ss.ProjectID)
	if err != nil {
		return v, err
	}
	linked, err := s.store.SessionDraftVersions(id)
	if err != nil {
		return v, err
	}
	var own []store.Requirement
	for _, r := range reqs {
		if r.Draft != nil {
			v.Drafts = append(v.Drafts, compareDraft(r))
			if linked[r.Draft.ID] {
				own = append(own, r)
			} else {
				v.OtherDrafts = true
			}
		}
	}
	if f := newAcceptForm("/sessions/"+strconv.FormatInt(id, 10)+"/accept-all", own); f.N > 0 {
		v.Accept = &f
	}
	if v.Names, err = s.store.ActorNames(); err != nil {
		return v, err
	}
	return v, nil
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "session")
	if !ok {
		return
	}
	s.renderSession(w, r, id, nil)
}

func (s *Server) renderSession(w http.ResponseWriter, r *http.Request, id int64, problems []string) {
	s.renderSessionText(w, r, id, problems, "")
}

func (s *Server) renderSessionText(w http.ResponseWriter, r *http.Request, id int64, problems []string, text string) {
	v, err := s.loadSessionView(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	v.Stamp, _ = s.liveStamp(v)
	s.follow(w, r, v.Project.ID)
	data := sessionData{baseData: s.baseData(r), SessionView: v, Problems: problems, Text: text}
	data.Active = "sessions"
	if problems != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	render(w, s.sessionTmpl, "layout", data)
}

// liveStamp renders the live region and returns a hash of it, so polling
// can skip the swap when nothing changed.
func (s *Server) liveStamp(v SessionView) (string, []byte) {
	v.Stamp = ""
	var buf bytes.Buffer
	s.sessionTmpl.ExecuteTemplate(&buf, "session-live-inner", v)
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:8]), buf.Bytes()
}

// handleSessionLive answers the session page's poll: 204 when nothing
// changed, else the new live region. New replies appear without a reload
// (RQ-28).
func (s *Server) handleSessionLive(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "session")
	if !ok {
		return
	}
	v, err := s.loadSessionView(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	stamp, _ := s.liveStamp(v)
	// Forms the page has are never sent again: only new ones are appended
	// and answered ones removed, so ticks and comments survive. A form of a
	// choice that is still unanswered stays, even if the session was closed.
	shown := map[int64]bool{}
	var remove []int64
	pending := map[int64]bool{}
	for _, id := range v.Unanswered {
		pending[id] = true
	}
	for _, id := range shownChoices(r) {
		if shown[id] {
			continue
		}
		shown[id] = true
		if !pending[id] {
			remove = append(remove, id)
		}
	}
	var add []choiceForm
	for _, f := range v.Choices {
		if !shown[f.MessageID] {
			add = append(add, f)
		}
	}
	if stamp == r.URL.Query().Get("since") && len(add) == 0 && len(remove) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	v.Stamp = stamp
	s.renderLive(w, v, add, remove)
}

// sessionAction runs a close, reopen or move and wakes the worker it
// concerns.
func (s *Server) sessionAction(do func(sessionID, workerID int64, who string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "session")
		if !ok {
			return
		}
		workerID, _ := strconv.ParseInt(r.PostFormValue("worker"), 10, 64)
		who := store.UserActor(sessionFromContext(r.Context()).UserID)
		err := do(id, workerID, who)
		var cerr *store.ConflictError
		if errors.As(err, &cerr) {
			s.renderSession(w, r, id, []string{cerr.Reason})
			return
		}
		if err != nil {
			actionError(w, r, err)
			return
		}
		if workerID != 0 {
			s.waiters.wake(workerID)
		}
		redirect(w, r, fmt.Sprintf("/sessions/%d", id))
	}
}

func (s *Server) closeSession(sessionID, _ int64, who string) error {
	return s.store.CloseSession(sessionID, who)
}

func (s *Server) reopenSession(sessionID, workerID int64, _ string) error {
	return s.store.ReopenSession(sessionID, workerID)
}

func (s *Server) moveSession(sessionID, workerID int64, who string) error {
	return s.store.MoveSession(sessionID, workerID, who)
}

// draftPics is one side of a draft's pictures on the session page. Mark is
// "old" or "new" when the pictures differ from the approved version's.
type draftPics struct {
	Project, Number int64
	Pics            []store.Image
	Mark            string
}

// renderSessionResult renders the page after Accept all left drafts.
func (s *Server) renderSessionResult(w http.ResponseWriter, r *http.Request, id int64, res *acceptResult) {
	v, err := s.loadSessionView(id)
	if err != nil {
		serverError(w, err)
		return
	}
	v.Stamp, _ = s.liveStamp(v)
	data := sessionData{baseData: s.baseData(r), SessionView: v, Result: res}
	data.Active = "sessions"
	render(w, s.sessionTmpl, "layout", data)
}
