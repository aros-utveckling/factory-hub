package web

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// The Epics, Tasks and Sessions pages: each lists its own kind for the
// chosen project, or for every project with a project column.

type epicRow struct {
	Project store.Project
	store.Epic
}

type taskRow struct {
	Project store.Project
	store.Task
	Stuck bool
}

type sessionRow struct {
	Project store.Project
	store.Session
}

type planRow struct {
	Project store.Project
	Task    store.Task
}

// scope returns the projects a list page shows and the chosen one, if any.
func (s *Server) scope(r *http.Request) ([]store.Project, *store.Project) {
	c := choiceFromContext(r.Context())
	var one *store.Project
	var out []store.Project
	for _, p := range c.Projects {
		if c.ID != 0 && p.ID != c.ID {
			continue
		}
		out = append(out, p)
		if c.ID != 0 {
			pp := p
			one = &pp
		}
	}
	return out, one
}

type epicsData struct {
	baseData
	One       *store.Project
	Epics     []epicRow
	OpenPlans []planRow
	// Plannable are the requirements that may be picked for planning
	// (RQ-7); only with one project chosen.
	Plannable []store.Requirement
	Choose    chooseNote
	Problems  []string
	Filter    *stateFilter
	AnyEpics  bool // the shown projects have epics, whatever is ticked
	Approve   *epicApproveForm
	Result    *epicResult
}

func (s *Server) handleEpics(w http.ResponseWriter, r *http.Request) {
	s.renderEpics(w, r, nil, http.StatusOK)
}

func (s *Server) renderEpics(w http.ResponseWriter, r *http.Request, problems []string, status int) {
	s.renderEpicsPage(w, r, problems, status, nil)
}

func (s *Server) renderEpicsPage(w http.ResponseWriter, r *http.Request, problems []string, status int, res *epicResult) {
	data := epicsData{baseData: s.baseData(r), Problems: problems, Result: res}
	var proposed []store.Epic
	projects, one := s.scope(r)
	data.One = one
	data.Filter = readStateFilter(r, "epics")
	data.baseData.Filter = data.Filter
	for _, p := range projects {
		epics, err := s.store.Epics(p.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		for _, e := range epics {
			data.AnyEpics = true
			if e.State == store.EpicProposed {
				proposed = append(proposed, e)
			}
			if !data.Filter.shows(e.State) {
				continue
			}
			data.Epics = append(data.Epics, epicRow{Project: p, Epic: e})
		}
		tasks, err := s.store.Tasks(p.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		for _, t := range tasks {
			if t.Kind == store.KindPlan && t.State != store.TaskDone && t.State != store.TaskCancelled {
				data.OpenPlans = append(data.OpenPlans, planRow{Project: p, Task: t})
			}
		}
		if one != nil {
			reqs, err := s.store.Requirements(p.ID)
			if err != nil {
				serverError(w, err)
				return
			}
			for _, q := range reqs {
				if q.Progress == store.ProgressUncovered || q.Progress == store.ProgressFailing {
					data.Plannable = append(data.Plannable, q)
				}
			}
		}
	}
	if one != nil && len(proposed) > 0 {
		f := &epicApproveForm{Action: "/projects/" + strconv.FormatInt(one.ID, 10) + "/epics/approve-all"}
		if data.Filter.Explicit {
			q := url.Values{"filter": {"1"}}
			for _, st := range data.Filter.Ticked() {
				q.Add("state", st)
			}
			f.Action += "?" + q.Encode()
		}
		for _, e := range proposed {
			f.Fields = append(f.Fields, acceptField{e.Number, store.EpicToken(e)})
		}
		f.N = len(proposed)
		data.Approve = f
	}
	data.Choose = chooseNote{For: "start planning", NoProjects: len(data.ChoiceProjects) == 0}
	data.Active = "epics"
	if status != http.StatusOK {
		w.WriteHeader(status)
	}
	render(w, s.epicsTmpl, "layout", data)
}

type tasksData struct {
	baseData
	One      *store.Project
	Tasks    []taskRow
	Choose   chooseNote
	Filter   *stateFilter
	AnyTasks bool
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	data := tasksData{baseData: s.baseData(r)}
	projects, one := s.scope(r)
	data.One = one
	data.Filter = readStateFilter(r, "tasks")
	data.baseData.Filter = data.Filter
	for _, p := range projects {
		tasks, err := s.store.Tasks(p.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		stuck, err := s.store.StuckTasks(p.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		for _, t := range tasks {
			data.AnyTasks = true
			if !data.Filter.shows(t.State) {
				continue
			}
			data.Tasks = append(data.Tasks, taskRow{Project: p, Task: t, Stuck: stuck[t.ID]})
		}
	}
	slices.SortStableFunc(data.Tasks, func(a, b taskRow) int { return int(b.ID - a.ID) })
	data.Choose = chooseNote{For: "see one project's tasks only", NoProjects: len(data.ChoiceProjects) == 0}
	data.Active = "tasks"
	render(w, s.tasksTmpl, "layout", data)
}

type sessionsData struct {
	baseData
	One          *store.Project
	Sessions     []sessionRow
	OpenSessions []sessionRow
	Workers      []store.Worker // the chosen project's workers
	Names        map[string]string
	Choose       chooseNote
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	data := sessionsData{baseData: s.baseData(r)}
	projects, one := s.scope(r)
	data.One = one
	var err error
	if data.Names, err = s.store.ActorNames(); err != nil {
		serverError(w, err)
		return
	}
	for _, p := range projects {
		ss, err := s.store.Sessions(p.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		for _, x := range ss {
			row := sessionRow{Project: p, Session: x}
			data.Sessions = append(data.Sessions, row)
			if x.Open() {
				data.OpenSessions = append(data.OpenSessions, row)
			}
		}
	}
	slices.SortStableFunc(data.Sessions, func(a, b sessionRow) int { return int(b.ID - a.ID) })
	if one != nil {
		all, err := s.store.Workers()
		if err != nil {
			serverError(w, err)
			return
		}
		for _, wk := range all {
			if slices.Contains(wk.ProjectIDs, one.ID) {
				data.Workers = append(data.Workers, wk)
			}
		}
	}
	data.Choose = chooseNote{For: "open a session", NoProjects: len(data.ChoiceProjects) == 0}
	data.Active = "sessions"
	render(w, s.sessionsTmpl, "layout", data)
}

// handleProjectsOld: GET /projects leads to Requirements, keeping the choice.
func (s *Server) handleProjectsOld(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/requirements", http.StatusSeeOther)
}

// handleProjectOld: GET /projects/{id} chooses that project and leads to
// Requirements. 303, so a cached redirect never skips the choice.
func (s *Server) handleProjectOld(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.choose(w, r, p.ID)
	http.Redirect(w, r, "/requirements", http.StatusSeeOther)
}
