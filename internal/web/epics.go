package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// handleStartPlanning creates a plan task for the picked requirements
// (RQ-7).
func (s *Server) handleStartPlanning(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.choose(w, r, p.ID)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	var numbers []int64
	for _, v := range r.PostForm["requirement"] {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			numbers = append(numbers, n)
		}
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	if _, err := s.store.StartPlanning(p.ID, numbers, who); err != nil {
		var verr *store.ValidationError
		var cerr *store.ConflictError
		switch {
		case errors.As(err, &verr):
			s.renderEpics(w, r, verr.Problems, http.StatusUnprocessableEntity)
		case errors.As(err, &cerr):
			s.renderEpics(w, r, []string{cerr.Reason}, http.StatusConflict)
		default:
			serverError(w, err)
		}
		return
	}
	s.waiters.wakeAll()
	redirect(w, r, "/epics")
}

type epicData struct {
	baseData
	Epic       store.Epic
	Project    store.Project
	Breakdowns []store.Breakdown // newest first
	Groups     []taskGroup
	Stuck      map[int64]bool
	Events     []store.EpicEvent
	Decisions  []store.EpicDecision // approvals and acceptances (R52)
	Names      map[string]string
	Problems   []string
	RoundLimit int
	Work       store.EpicWork   // build tasks' outcomes (TQ-37, TQ-63)
	Merge      *store.MergeWork // the merge task, once accepted
	// AskCommit and AskFiles are the ask files the last build commit
	// changes; review shows them first (RL-30).
	AskCommit string
	AskFiles  []store.AskFileInput
	// ReviewNote is why the merge came back to review (RL-31), or "".
	ReviewNote string
	// Review is the newest review report and why the review was skipped.
	Review store.ReviewReport
	// OpenReview is true when the epic has a review task that is waiting,
	// ready or running, which the human may skip.
	OpenReview bool
	// Diagrams are the epic's pictures with captions, in order (RQ-9).
	Diagrams []store.Image
	// SendBacks are the feedback sent back so far, oldest first, with images.
	SendBacks []store.SendBack
	// SendBackText is feedback kept in the form after a refusal.
	SendBackText string
	// Changes links to the epic's changes on GitHub, by commit, so it keeps
	// working once the branch is merged; empty for other hosts (TQ-37).
	Changes string
	// WaitReasons is why the epic in review is not accepted automatically.
	WaitReasons []string
	// ApproveFiles is true when the project's setting approves ask files for
	// the accepted commit, so the page asks for no tick.
	ApproveFiles bool
}

// taskGroup is an epic's tasks in one state (TQ-36).
type taskGroup struct {
	State string
	Tasks []store.Task
}

// handleEpic shows an epic: the proposal, its breakdown versions and
// rounds, and its tasks by state (TQ-36, TQ-44, TQ-58).
func (s *Server) handleEpic(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "epic")
	if !ok {
		return
	}
	s.renderEpic(w, r, id, nil, http.StatusOK)
}

func (s *Server) renderEpic(w http.ResponseWriter, r *http.Request, id int64, problems []string, status int) {
	s.renderEpicText(w, r, id, problems, status, "")
}

// renderEpicText is renderEpic with feedback text kept in the send-back form.
func (s *Server) renderEpicText(w http.ResponseWriter, r *http.Request, id int64, problems []string, status int, text string) {
	e, err := s.store.Epic(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	s.follow(w, r, e.ProjectID)
	data := epicData{baseData: s.baseData(r), Epic: e, Problems: problems, SendBackText: text}
	var bs []store.Breakdown
	var tasks []store.Task
	var limits store.Limits
	if data.Project, err = s.store.Project(e.ProjectID); err == nil {
		if bs, err = s.store.Breakdowns(e.ID); err == nil {
			if tasks, err = s.store.Tasks(e.ProjectID); err == nil {
				if data.Stuck, err = s.store.StuckTasks(e.ProjectID); err == nil {
					if data.Events, err = s.store.EpicEvents(e.ID); err == nil {
						data.Decisions, err = s.store.EpicDecisions(e.ID)
					}
					if err == nil {
						if data.Names, err = s.store.ActorNames(); err == nil {
							if limits, err = s.store.Limits(); err == nil {
								if data.Work, err = s.store.EpicWork(e.ID); err == nil {
									if data.Merge, err = s.store.EpicMerge(e.ID); err == nil {
										if data.AskCommit, data.AskFiles, err = s.store.EpicAskFiles(e.ID); err == nil {
											if data.ReviewNote, err = s.store.EpicReviewNote(e.ID); err == nil {
												data.Review, err = s.store.EpicReview(e.ID)
											}
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}
	if err != nil {
		serverError(w, err)
		return
	}
	if data.Diagrams, err = s.store.EpicImages(e.ID); err != nil {
		serverError(w, err)
		return
	}
	if data.SendBacks, err = s.store.EpicSendBacks(e.ID); err != nil {
		serverError(w, err)
		return
	}
	data.RoundLimit = limits.RoundLimit
	steps, err := s.store.AutoSteps(e.ProjectID)
	if err != nil {
		serverError(w, err)
		return
	}
	for _, st := range steps {
		if st.Key == store.StepApproveProtected {
			data.ApproveFiles = st.On
		}
	}
	if data.WaitReasons, err = s.store.EpicWaitReasons(e.ID); err != nil {
		serverError(w, err)
		return
	}
	data.Changes = changesLink(data.Project, e, data.Work.LastCommit, data.Merge)
	for i := len(bs) - 1; i >= 0; i-- {
		data.Breakdowns = append(data.Breakdowns, bs[i])
	}
	for _, state := range []string{store.TaskRunning, store.TaskReady, store.TaskWaiting, store.TaskFailed, store.TaskDone, store.TaskSkipped, store.TaskCancelled} {
		g := taskGroup{State: state}
		for _, t := range tasks {
			if t.EpicID == e.ID && t.State == state {
				if t.Kind == store.KindReview && (state == store.TaskRunning || state == store.TaskReady || state == store.TaskWaiting) {
					data.OpenReview = true
				}
				g.Tasks = append(g.Tasks, t)
			}
		}
		if len(g.Tasks) > 0 {
			data.Groups = append(data.Groups, g)
		}
	}
	data.Active = "epics"
	if status != http.StatusOK {
		w.WriteHeader(status)
	}
	render(w, s.epicTmpl, "layout", data)
}

type epicFormData struct {
	baseData
	Epic         store.Epic
	Project      store.Project
	Input        store.EpicInput
	Requirements []store.Requirement // approved ones to pick from
	Others       []store.Epic        // epics it may depend on
	Problems     []string
}

func (s *Server) handleEpicEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "epic")
	if !ok {
		return
	}
	e, err := s.store.Epic(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	in := store.EpicInput{Title: e.Title, Goal: e.Goal, Criteria: e.Criteria, TestNote: e.TestNote, Priority: e.Priority}
	for _, q := range e.Requirements {
		in.Requirements = append(in.Requirements, q.Number)
	}
	for _, d := range e.DependsOn {
		in.DependsOnEpics = append(in.DependsOnEpics, d.Number)
	}
	s.renderEpicForm(w, r, e, in, nil)
}

func (s *Server) renderEpicForm(w http.ResponseWriter, r *http.Request, e store.Epic, in store.EpicInput, problems []string) {
	s.follow(w, r, e.ProjectID)
	data := epicFormData{baseData: s.baseData(r), Epic: e, Input: in, Problems: problems}
	var err error
	var reqs []store.Requirement
	var epics []store.Epic
	if data.Project, err = s.store.Project(e.ProjectID); err == nil {
		if reqs, err = s.store.Requirements(e.ProjectID); err == nil {
			epics, err = s.store.Epics(e.ProjectID)
		}
	}
	if err != nil {
		serverError(w, err)
		return
	}
	for _, q := range reqs {
		if q.Approved != nil {
			data.Requirements = append(data.Requirements, q)
		}
	}
	for _, o := range epics {
		if o.ID != e.ID {
			data.Others = append(data.Others, o)
		}
	}
	data.Active = "epics"
	if problems != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	render(w, s.epicFormTmpl, "layout", data)
}

func (s *Server) handleEpicUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "epic")
	if !ok {
		return
	}
	e, err := s.store.Epic(id)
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
	in := store.EpicInput{
		Title:    r.PostFormValue("title"),
		Goal:     r.PostFormValue("goal"),
		Criteria: r.PostFormValue("criteria"),
		TestNote: r.PostFormValue("test_note"),
	}
	in.Priority, _ = strconv.Atoi(r.PostFormValue("priority"))
	in.Requirements = formNumbers(r, "requirement")
	in.DependsOnEpics = formNumbers(r, "depends_on")
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	err = s.store.UpdateEpic(id, in, who)
	var verr *store.ValidationError
	var cerr *store.ConflictError
	switch {
	case errors.As(err, &verr):
		s.renderEpicForm(w, r, e, in, verr.Problems)
		return
	case errors.As(err, &cerr):
		s.renderEpic(w, r, id, []string{cerr.Reason}, http.StatusConflict)
		return
	case err != nil:
		serverError(w, err)
		return
	}
	redirect(w, r, fmt.Sprintf("/epics/%d", id))
}

func formNumbers(r *http.Request, key string) []int64 {
	var out []int64
	for _, v := range r.PostForm[key] {
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// epicAction runs one of the human's epic decisions (TQ-26).
func (s *Server) epicAction(do func(st *store.Store, id int64, r *http.Request, who string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "epic")
		if !ok {
			return
		}
		who := store.UserActor(sessionFromContext(r.Context()).UserID)
		err := do(s.store, id, r, who)
		var verr *store.ValidationError
		var cerr *store.ConflictError
		switch {
		case errors.As(err, &verr):
			s.renderEpic(w, r, id, verr.Problems, http.StatusUnprocessableEntity)
			return
		case errors.As(err, &cerr):
			s.renderEpic(w, r, id, []string{cerr.Reason}, http.StatusConflict)
			return
		case err != nil:
			actionError(w, r, err)
			return
		}
		s.waiters.wakeAll()
		redirect(w, r, fmt.Sprintf("/epics/%d", id))
	}
}

func simple(f func(*store.Store, int64, string) error) func(*store.Store, int64, *http.Request, string) error {
	return func(st *store.Store, id int64, _ *http.Request, who string) error { return f(st, id, who) }
}

func rejectEpic(st *store.Store, id int64, r *http.Request, who string) error {
	return st.RejectEpic(id, r.PostFormValue("feedback"), who)
}

func acceptEpic(st *store.Store, id int64, r *http.Request, who string) error {
	return st.AcceptEpicAsk(id, r.PostFormValue("commit"), r.PostFormValue("ask_ok"), who)
}

// githubRepo returns https://github.com/<owner>/<repo> for a repo address
// on GitHub, or "".
func githubRepo(repoURL string) string {
	u := strings.TrimSpace(repoURL)
	for _, p := range []string{"git@github.com:", "ssh://git@github.com/", "https://github.com/", "http://github.com/", "git://github.com/"} {
		if rest, ok := strings.CutPrefix(u, p); ok {
			rest = strings.TrimSuffix(strings.TrimSuffix(rest, "/"), ".git")
			if parts := strings.Split(rest, "/"); len(parts) == 2 && parts[0] != "" && parts[1] != "" {
				return "https://github.com/" + rest
			}
		}
	}
	return ""
}

// changesLink links to an epic's changes on GitHub (TQ-37): once merged,
// the merge commit, which GitHub shows against the base branch; before,
// the base branch compared with the epic's last commit. Commits, not the
// epic branch's name, so the link keeps working.
func changesLink(p store.Project, e store.Epic, last string, m *store.MergeWork) string {
	repo := githubRepo(p.RepoURL)
	if repo == "" {
		return ""
	}
	if e.State == store.EpicDone && m != nil {
		for i := len(m.Runs) - 1; i >= 0; i-- {
			if r := m.Runs[i]; r.Outcome == store.OutcomeSuccess && r.Commit != "" {
				return repo + "/commit/" + url.PathEscape(r.Commit)
			}
		}
	}
	commit := last
	if e.AcceptedCommit != "" {
		commit = e.AcceptedCommit
	}
	if commit == "" {
		return ""
	}
	return repo + "/compare/" + url.PathEscape(p.BaseBranch) + "..." + url.PathEscape(commit)
}
