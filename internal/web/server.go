// Package web implements the factory-hub web front-end: htmx-enhanced HTML
// pages served straight off the store (no separate API process — unlike
// cmpy, whose hmi this package is modeled on, everything runs in one
// binary). See login.go and session.go for the auth model: homeauth verifies
// identity AND, now that it owns this service's roles too, tells us which of
// them the signed-in user holds — factory-hub's own "user" role is what
// actually gates access here, granted from homeauth's admin console.
package web

import (
	"context"
	"html/template"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/version"
	"github.com/aros-utveckling/house-auth-client"
	"github.com/aros-utveckling/house-style"
)

// Config holds the environment this server needs, mirroring the env vars
// wired up in cmd/factory-hub/main.go.
type Config struct {
	Addr            string         // listen address, e.g. ":8080"
	AuthURL         string         // homeauth base URL, e.g. https://auth.kallsaby.se
	ServiceKey      string         // this service's homeauth service_key
	ServiceSecret   string         // this service's homeauth service secret
	RedirectURI     string         // OIDC callback registered with homeauth
	InsecureCookies bool           // drop the Secure cookie flag (plain-HTTP local dev only)
	Images          *images.Folder // the image folder; nil means always unavailable
}

type Server struct {
	cfg      Config
	auth     *authclient.Client
	store    *store.Store
	sessions *sessionStore
	waiters  *waiters

	// uploadLimit is the most bytes one upload may hold (tests lower it).
	uploadLimit int64

	// galleryPageSize is how many images a Gallery page shows (tests lower it).
	galleryPageSize int

	// stopping is closed when shutdown starts, so waiting claims end at
	// once instead of holding the server open.
	stopping chan struct{}
	stopOnce sync.Once

	// loc is the time zone pages show times in (TQ-65).
	loc atomic.Pointer[time.Location]

	loginTmpl       *template.Template
	homeTmpl        *template.Template
	projectFormTmpl *template.Template
	epicsTmpl       *template.Template
	tasksTmpl       *template.Template
	sessionsTmpl    *template.Template
	galleryTmpl     *template.Template

	requirementsTmpl    *template.Template
	requirementTmpl     *template.Template
	requirementFormTmpl *template.Template
	workersTmpl         *template.Template
	workerTmpl          *template.Template
	sessionTmpl         *template.Template
	taskTmpl            *template.Template
	settingsTmpl        *template.Template
	testsTmpl           *template.Template
	releaseTmpl         *template.Template
	epicTmpl            *template.Template
	epicFormTmpl        *template.Template

	http *http.Server
}

func New(cfg Config, st *store.Store) *Server {
	s := &Server{
		cfg:             cfg,
		auth:            authclient.NewClient(cfg.AuthURL),
		store:           st,
		sessions:        newSessionStore(),
		waiters:         newWaiters(),
		uploadLimit:     maxUploadBytes,
		galleryPageSize: galleryPageSize,
		stopping:        make(chan struct{}),
	}
	loc, err := st.TimeZone()
	if err != nil {
		loc, _ = time.LoadLocation(store.DefaultTimeZone)
	}
	s.loc.Store(loc)
	s.loginTmpl = s.parseStandalone("login")
	s.homeTmpl = s.parsePage("home.html")
	s.projectFormTmpl = s.parsePage("project_form.html")
	s.epicsTmpl = s.parsePage("epics.html")
	s.tasksTmpl = s.parsePage("tasks.html")
	s.sessionsTmpl = s.parsePage("sessions.html")
	s.galleryTmpl = s.parsePage("gallery.html")
	s.requirementsTmpl = s.parsePage("requirements.html")
	s.requirementTmpl = s.parsePage("requirement.html")
	s.requirementFormTmpl = s.parsePage("requirement_form.html")
	s.workersTmpl = s.parsePage("workers.html")
	s.workerTmpl = s.parsePage("worker.html")
	s.sessionTmpl = s.parsePage("session.html")
	s.taskTmpl = s.parsePage("task.html")
	s.settingsTmpl = s.parsePage("settings.html")
	s.testsTmpl = s.parsePage("tests.html")
	s.releaseTmpl = s.parsePage("release.html")
	s.epicTmpl = s.parsePage("epic.html")
	s.epicFormTmpl = s.parsePage("epic_form.html")

	mux := http.NewServeMux()
	s.routes(mux)
	s.http = &http.Server{
		Addr:         cfg.Addr,
		Handler:      mux,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}
	return s
}

func (s *Server) ListenAndServe() error { return s.http.ListenAndServe() }

// RunSweeper expires leases and closes idle sessions every interval until
// ctx ends. Call store.ResumeLeases before starting it (TQ-35).
func (s *Server) RunSweeper(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Sweep()
		}
	}
}

// Sweep runs the sweeper's work once.
func (s *Server) Sweep() {
	if err := s.store.ExpireLeases(); err != nil {
		log.Printf("factory-hub: expire leases: %v", err)
	}
	if err := s.store.CloseIdleSessions(); err != nil {
		log.Printf("factory-hub: close idle sessions: %v", err)
	}
	if n, err := s.store.CreateDailyTests(); err != nil {
		log.Printf("factory-hub: daily test runs: %v", err)
	} else if n > 0 {
		s.waiters.wakeAll() // test workers that wait get the new runs
	}
}

// Shutdown ends waiting claims with "no task", then stops the server once
// every request is done.
func (s *Server) Shutdown(ctx context.Context) error {
	s.stopOnce.Do(func() { close(s.stopping) })
	return s.http.Shutdown(ctx)
}

// Handler exposes the routed mux for tests.
func (s *Server) Handler() http.Handler { return s.http.Handler }

func (s *Server) routes(mux *http.ServeMux) {
	mux.Handle("GET /static/", http.FileServerFS(staticFS))
	mux.Handle("GET /house/", housestyle.Handler())
	// RL-9: a recipe's check step reads the version that runs.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok " + version.Version))
	})

	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("GET /login/oidc", s.handleOIDCStart)
	mux.HandleFunc("GET /oidc/callback", s.handleOIDCCallback)
	mux.HandleFunc("POST /logout", s.handleLogout)

	// The registered landing route also doubles as homeauth's
	// dashboard-launch target (?homeauth_token=...) — see handleRoot.
	mux.HandleFunc("GET /{$}", s.handleRoot)

	// App routes. Every one needs a browser session; worker routes live
	// under /api/worker and need a worker token instead (TQ-8).
	ui := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, s.requireSession(h)) }
	ui("POST /choice", s.handleChoice)
	ui("GET /requirements", s.handleRequirements)
	ui("GET /epics", s.handleEpics)
	ui("GET /tasks", s.handleTasks)
	ui("GET /sessions", s.handleSessions)
	ui("GET /gallery", s.handleGallery)
	ui("GET /projects", s.handleProjectsOld)
	ui("GET /projects/new", s.handleProjectNew)
	ui("POST /projects", s.handleProjectCreate)
	ui("GET /projects/{project}", s.handleProjectOld)
	ui("GET /projects/{project}/edit", s.handleProjectEdit)
	ui("POST /projects/{project}/edit", s.handleProjectUpdate)
	ui("GET /projects/{project}/requirements/new", s.handleRequirementNew)
	ui("POST /projects/{project}/requirements", s.handleRequirementCreate)
	ui("GET /projects/{project}/requirements/{number}", s.handleRequirement)
	ui("GET /projects/{project}/requirements/{number}/images/{image}", s.handleRequirementImage)
	ui("GET /projects/{project}/requirements/{number}/edit", s.handleRequirementEdit)
	ui("POST /projects/{project}/requirements/{number}/edit", s.handleRequirementUpdate)
	ui("POST /projects/{project}/requirements/accept-all", s.handleRequirementsAcceptAll)
	ui("POST /sessions/{session}/accept-all", s.handleSessionAcceptAll)
	ui("POST /projects/{project}/epics/approve-all", s.handleEpicsApproveAll)
	ui("POST /projects/{project}/requirements/{number}/approve", s.handleRequirementAction(formAction((*store.Store).ApproveDraft)))
	ui("POST /projects/{project}/requirements/{number}/discard", s.handleRequirementAction(formAction((*store.Store).DiscardDraft)))
	ui("POST /projects/{project}/requirements/{number}/retire", s.handleRequirementAction(formAction((*store.Store).RetireRequirement)))
	ui("POST /projects/{project}/requirements/{number}/results", s.handleRequirementAction(recordResult))
	ui("POST /projects/{project}/sessions", s.handleSessionOpen)
	ui("GET /sessions/{session}", s.handleSession)
	ui("GET /sessions/{session}/live", s.handleSessionLive)
	ui("POST /sessions/{session}/messages", s.handleSessionMessage)
	ui("POST /sessions/{session}/choices/{message}", s.handleSessionChoice)
	ui("GET /sessions/{session}/images/{image}", s.handleSessionImage)
	ui("POST /sessions/{session}/close", s.sessionAction(s.closeSession))
	ui("POST /sessions/{session}/reopen", s.sessionAction(s.reopenSession))
	ui("POST /sessions/{session}/move", s.sessionAction(s.moveSession))
	ui("POST /projects/{project}/plan", s.handleStartPlanning)
	ui("POST /projects/{project}/test-command", s.handleTestCommand)
	ui("POST /projects/{project}/automatic-steps", s.handleAutoSteps)
	ui("POST /projects/{project}/test-worker", s.handleTestWorker)
	ui("POST /projects/{project}/test-runs", s.handleStartTestRun)
	ui("GET /tests", s.handleTestPage)
	ui("GET /projects/{project}/tests", s.handleTestsOld)
	ui("GET /release", s.handleReleasePage)
	ui("GET /projects/{project}/release", s.handleReleaseOld)
	ui("POST /projects/{project}/release", s.handleReleaseStart)
	ui("POST /projects/{project}/release/{release}/go-back", s.handleReleaseGoBack)
	ui("POST /tasks/{task}/plan-from-fix", s.handlePlanFromFix)
	ui("POST /projects/{project}/tests/{number}/allow-fixes", s.handleAllowFixes)
	ui("GET /epics/{epic}", s.handleEpic)
	ui("GET /epics/{epic}/images/{image}", s.handleEpicImage)
	ui("GET /epics/{epic}/edit", s.handleEpicEdit)
	ui("POST /epics/{epic}/edit", s.handleEpicUpdate)
	ui("POST /epics/{epic}/approve", s.epicAction(simple((*store.Store).ApproveEpic)))
	ui("POST /epics/{epic}/reject", s.epicAction(rejectEpic))
	ui("POST /epics/{epic}/send-back", s.handleSendBack)
	ui("POST /epics/{epic}/accept", s.epicAction(acceptEpic))
	ui("POST /epics/{epic}/pause", s.epicAction(simple((*store.Store).PauseEpic)))
	ui("POST /epics/{epic}/resume", s.epicAction(simple((*store.Store).ResumeEpic)))
	ui("POST /epics/{epic}/skip-review", s.epicAction(simple((*store.Store).SkipReview)))
	ui("POST /epics/{epic}/cancel", s.epicAction(simple((*store.Store).CancelEpic)))
	ui("POST /epics/{epic}/go-ahead", s.epicAction(simple((*store.Store).GoAhead)))
	ui("POST /epics/{epic}/more-rounds", s.epicAction(simple((*store.Store).AllowMoreRounds)))
	ui("GET /tasks/{task}", s.handleTask)
	ui("POST /tasks/{task}/retry", s.taskAction((*store.Store).Retry))
	ui("POST /tasks/{task}/cancel", s.taskAction((*store.Store).Cancel))
	ui("POST /tasks/{task}/comments", s.handleComment)
	ui("GET /settings", s.handleSettings)
	ui("POST /settings", s.handleSettingsSave)
	ui("GET /workers", s.handleWorkers)
	ui("POST /workers", s.handleWorkerCreate)
	ui("GET /workers/{worker}", s.handleWorker)
	ui("POST /workers/{worker}/token", s.handleWorkerToken)
	ui("POST /workers/{worker}/revoke", s.handleWorkerRevoke)
	ui("POST /workers/{worker}/access", s.handleWorkerAccess)
	ui("POST /workers/{worker}/limits", s.handleWorkerLimits)
	ui("POST /capabilities", s.handleCapabilityAdd)
	ui("POST /capabilities/delete", s.handleCapabilityRemove)

	api := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, s.requireWorker(h)) }
	api("GET /api/worker/me", s.handleAPIMe)
	api("POST /api/worker/claim", s.handleAPIClaim)
	api("POST /api/worker/runs/{run}/renew", s.handleAPIRenew)
	api("POST /api/worker/runs/{run}/report", s.handleAPIReport)
	api("POST /api/worker/runs/{run}/give-back", s.handleAPIGiveBack)
	api("GET /api/worker/runs/{run}/images/{image}", s.handleAPIImage)
	api("POST /api/worker/runs/{run}/images", s.handleAPIRunImageUpload)
}

// --- session context plumbing ---

type ctxKey int

const ctxKeySession ctxKey = iota

func sessionFromContext(ctx context.Context) session {
	sess, _ := ctx.Value(ctxKeySession).(session)
	return sess
}

// requireSession redirects to /login when there's no valid session cookie,
// otherwise stashes the session in the request context.
func (s *Server) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		sess, ok := s.sessions.Get(cookie.Value)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		c, had, err := s.loadChoice(r)
		if err != nil {
			serverError(w, err)
			return
		}
		if had && r.Method == http.MethodGet && r.Header.Get("HX-Request") == "" {
			s.writeChoice(w, c.ID) // renewed when a full page is shown
		}
		ctx := context.WithValue(r.Context(), ctxKeySession, sess)
		ctx = context.WithValue(ctx, ctxKeyChoice, c)
		next(w, r.WithContext(ctx))
	}
}

// avatarInitials derives a single display letter from an email's local
// part, e.g. "per.lundin@example.se" -> "P".
func avatarInitials(email string) string {
	local := email
	for i, c := range email {
		if c == '@' {
			local = email[:i]
			break
		}
	}
	for _, c := range local {
		switch {
		case c >= 'a' && c <= 'z':
			return string(c - 32)
		case c >= 'A' && c <= 'Z':
			return string(c)
		}
	}
	return "?"
}

// baseData assembles the fields every shell page needs: the signed-in user's
// email, avatar letter, and which nav item to highlight. Grow this as you add
// shared chrome (notification counts, badges, …).
type baseData struct {
	Email  string
	Avatar string
	Active string
	// The header: every project, the chosen one (0 = All projects), the menu.
	ChoiceProjects []store.Project
	Chosen         int64
	Menu           []menuItem
	// Filter is set only by the Epics and Tasks pages; the dropdown form
	// carries its ticks when it is explicit.
	Filter *stateFilter
}

func (s *Server) baseData(r *http.Request) baseData {
	sess := sessionFromContext(r.Context())
	c := choiceFromContext(r.Context())
	return baseData{Email: sess.Email, Avatar: avatarInitials(sess.Email),
		ChoiceProjects: c.Projects, Chosen: c.ID, Menu: menu}
}
