package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

type workersData struct {
	baseData
	Workers      []workerRow
	Capabilities []string
	Problems     []string
}

// workerRow is a worker with what the workers page shows about it (TQ-45).
type workerRow struct {
	store.Worker
	Status store.WorkerStatus
}

func (s *Server) handleWorkers(w http.ResponseWriter, r *http.Request) {
	s.renderWorkers(w, r, nil)
}

func (s *Server) renderWorkers(w http.ResponseWriter, r *http.Request, problems []string) {
	workers, err := s.store.Workers()
	if err != nil {
		serverError(w, err)
		return
	}
	caps, err := s.store.Capabilities()
	if err != nil {
		serverError(w, err)
		return
	}
	data := workersData{baseData: s.baseData(r), Capabilities: caps, Problems: problems}
	for _, wk := range workers {
		st, err := s.store.WorkerStatus(wk.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		data.Workers = append(data.Workers, workerRow{Worker: wk, Status: st})
	}
	data.Active = "workers"
	if problems != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	render(w, s.workersTmpl, "layout", data)
}

func (s *Server) handleWorkerCreate(w http.ResponseWriter, r *http.Request) {
	id, token, err := s.store.CreateWorker(r.PostFormValue("name"))
	var verr *store.ValidationError
	if errors.As(err, &verr) {
		s.renderWorkers(w, r, verr.Problems)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	s.renderWorker(w, r, id, token, nil)
}

type workerData struct {
	baseData
	Worker       store.Worker
	Status       store.WorkerStatus
	Token        string // only right after it was made (TQ-6)
	Capabilities []string
	Projects     []store.Project
	Problems     []string
}

func (s *Server) handleWorker(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "worker")
	if !ok {
		return
	}
	s.renderWorker(w, r, id, "", nil)
}

func (s *Server) renderWorker(w http.ResponseWriter, r *http.Request, id int64, token string, problems []string) {
	wk, err := s.store.Worker(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	status, err := s.store.WorkerStatus(id)
	if err != nil {
		serverError(w, err)
		return
	}
	caps, err := s.store.Capabilities()
	if err != nil {
		serverError(w, err)
		return
	}
	projects, err := s.store.Projects()
	if err != nil {
		serverError(w, err)
		return
	}
	data := workerData{baseData: s.baseData(r), Worker: wk, Status: status, Token: token, Capabilities: caps, Projects: projects, Problems: problems}
	data.Active = "workers"
	if problems != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	render(w, s.workerTmpl, "layout", data)
}

func (s *Server) handleWorkerToken(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "worker")
	if !ok {
		return
	}
	token, err := s.store.ReplaceToken(id)
	if err != nil {
		actionError(w, r, err)
		return
	}
	s.waiters.wake(id) // a waiting claim with the old token ends now (TQ-7)
	s.renderWorker(w, r, id, token, nil)
}

func (s *Server) handleWorkerRevoke(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "worker")
	if !ok {
		return
	}
	if err := s.store.RevokeToken(id); err != nil {
		actionError(w, r, err)
		return
	}
	s.waiters.wake(id) // a waiting claim ends now (TQ-7)
	redirect(w, r, "/workers/"+strconv.FormatInt(id, 10))
}

func (s *Server) handleWorkerAccess(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "worker")
	if !ok {
		return
	}
	r.ParseForm()
	var projects []int64
	for _, v := range r.PostForm["project"] {
		if pid, err := strconv.ParseInt(v, 10, 64); err == nil {
			projects = append(projects, pid)
		}
	}
	err := s.store.SetWorkerAccess(id, r.PostForm["capability"], projects)
	var verr *store.ValidationError
	if errors.As(err, &verr) {
		s.renderWorker(w, r, id, "", verr.Problems)
		return
	}
	if err != nil {
		actionError(w, r, err)
		return
	}
	redirect(w, r, "/workers/"+strconv.FormatInt(id, 10))
}

func (s *Server) handleCapabilityAdd(w http.ResponseWriter, r *http.Request) {
	err := s.store.AddCapability(r.PostFormValue("name"))
	var verr *store.ValidationError
	if errors.As(err, &verr) {
		s.renderWorkers(w, r, verr.Problems)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workers")
}

func (s *Server) handleCapabilityRemove(w http.ResponseWriter, r *http.Request) {
	err := s.store.RemoveCapability(r.PostFormValue("name"))
	var cerr *store.ConflictError
	if errors.As(err, &cerr) {
		s.renderWorkers(w, r, []string{cerr.Reason})
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workers")
}

// pathID parses a numeric path value, writing a 404 when it is not one.
func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return 0, false
	}
	return id, true
}

func (s *Server) handleWorkerLimits(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "worker")
	if !ok {
		return
	}
	err := s.store.SetWorkerLimits(id, r.PostFormValue("pace_ahead"), r.PostFormValue("cap_week"), r.PostFormValue("cap_5h"))
	var verr *store.ValidationError
	if errors.As(err, &verr) {
		s.renderWorker(w, r, id, "", verr.Problems)
		return
	}
	if err != nil {
		actionError(w, r, err)
		return
	}
	redirect(w, r, "/workers/"+strconv.FormatInt(id, 10))
}
