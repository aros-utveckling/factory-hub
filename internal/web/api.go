package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// The worker API. Workers call it with "Authorization: Bearer <token>";
// browser cookies are ignored here, and a token gives no access to the UI
// (TQ-8). The server never calls a worker (TQ-25).

const (
	ctxKeyWorker ctxKey = iota + 100
	ctxKeyToken
)

func workerFromContext(ctx context.Context) store.Worker {
	w, _ := ctx.Value(ctxKeyWorker).(store.Worker)
	return w
}

// apiError is the body of every refused worker request.
type apiError struct {
	Error    string   `json:"error"`
	Reason   string   `json:"reason"`
	Problems []string `json:"problems,omitempty"`
	// Comments come with a build report refused for comments (TQ-49).
	Comments []commentJSON `json:"comments,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// requireWorker refuses a request without a valid, current token (TQ-7).
func (s *Server) requireWorker(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			writeJSON(w, http.StatusUnauthorized, apiError{Error: "bad_token", Reason: "missing bearer token"})
			return
		}
		wk, err := s.store.WorkerByToken(strings.TrimSpace(token))
		if err == store.ErrNotFound {
			writeJSON(w, http.StatusUnauthorized, apiError{Error: "bad_token", Reason: "unknown, replaced or revoked token"})
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyWorker, wk)
		next(w, r.WithContext(context.WithValue(ctx, ctxKeyToken, strings.TrimSpace(token))))
	}
}

type meResponse struct {
	ID           int64              `json:"id"`
	Name         string             `json:"name"`
	Capabilities []string           `json:"capabilities"`
	ProjectIDs   []int64            `json:"project_ids"`
	Limits       store.WorkerLimits `json:"limits"`
}

// handleAPIMe tells a worker who it is. Its optional query parameters are a
// limit request: usage_week, usage_5h, usage_read_at, reason and until. They
// save the usage and the reason; without a reason nothing is cleared.
func (s *Server) handleAPIMe(w http.ResponseWriter, r *http.Request) {
	wk := workerFromContext(r.Context())
	q := r.URL.Query()
	if q.Has("usage_week") || q.Has("usage_5h") || q.Has("usage_read_at") || q.Has("reason") || q.Has("until") {
		u, err := parseUsage(q.Get("usage_week"), q.Get("usage_5h"), q.Get("usage_read_at"), q.Has("usage_week") || q.Has("usage_5h") || q.Has("usage_read_at"))
		until := ""
		if err == nil && q.Get("until") != "" {
			var t time.Time
			if t, err = time.Parse(time.RFC3339, q.Get("until")); err != nil {
				err = errors.New("until must be an RFC 3339 time")
			} else {
				until = store.Stamp(t)
			}
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{Error: "invalid", Reason: err.Error()})
			return
		}
		if err := s.store.NoteWorker(wk.ID, u, q.Get("reason"), until); err != nil {
			serverError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, meResponse{ID: wk.ID, Name: wk.Name, Capabilities: nonNil(wk.Capabilities), ProjectIDs: nonNil(wk.ProjectIDs), Limits: wk.Limits()})
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// maxWait is the longest a claim may wait for work (long poll).
const maxWait = 30 * time.Second

// recheckEvery is how often a waiting claim looks again, in case a wake-up
// was missed or a lease expired.
const recheckEvery = time.Second

// claimRequest is a claim's body. Kinds are what the worker can do now;
// without them it gets only write tasks (TQ-62). Reason and Until say why
// it left kinds out and until when; the workers page shows them.
type claimRequest struct {
	WaitSeconds int      `json:"wait_seconds"`
	Kinds       []string `json:"kinds"`
	Reason      string   `json:"reason"`
	Until       string   `json:"until"`
	// Capabilities, when given, narrow the worker's capabilities for this
	// claim to the ones its boxes have.
	Capabilities *[]string `json:"capabilities"`
	// Recipes are the projects the worker has a release recipe for (RL-7).
	Recipes []int64 `json:"recipes"`
	// Version is the worker's own version.
	Version string `json:"version"`
	// Usage is what the worker last read (E10).
	Usage *struct {
		Week     *float64 `json:"week"`
		FiveHour *float64 `json:"five_hour"`
		ReadAt   string   `json:"read_at"`
	} `json:"usage"`
}

// handleAPIClaim gives the worker a task (200) or "no task" (204). With
// wait_seconds it holds the request open until work arrives or the time is
// up, so a new message reaches a waiting worker within a second or two
// (RQ-25) while only the worker ever opens a connection (TQ-25).
func (s *Server) handleAPIClaim(w http.ResponseWriter, r *http.Request) {
	wk := workerFromContext(r.Context())
	var req claimRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{Error: "invalid", Reason: "body must be JSON: " + err.Error()})
			return
		}
	}
	creq := store.ClaimRequest{Kinds: req.Kinds, Reason: req.Reason, Capabilities: req.Capabilities, Recipes: req.Recipes, Version: req.Version}
	if req.Usage != nil {
		u, err := parseUsageNumbers(req.Usage.Week, req.Usage.FiveHour, req.Usage.ReadAt)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{Error: "invalid", Reason: err.Error()})
			return
		}
		creq.Usage = u
	}
	if req.Until != "" {
		t, err := time.Parse(time.RFC3339, req.Until)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{Error: "invalid", Reason: "until must be an RFC 3339 time"})
			return
		}
		creq.Until = store.Stamp(t)
	}
	wait := min(max(time.Duration(req.WaitSeconds)*time.Second, 0), maxWait)
	deadline := time.Now().Add(wait)
	for {
		woken := s.waiters.channel(wk.ID)
		c, err := s.store.Claim(wk.ID, r.Context().Value(ctxKeyToken).(string), creq)
		if errors.Is(err, store.ErrBadToken) {
			writeJSON(w, http.StatusUnauthorized, apiError{Error: "bad_token", Reason: "the token was replaced or revoked"})
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		if c != nil {
			// Read the worker again: the claim may have waited while the human
			// changed its limits.
			cur, err := s.store.Worker(wk.ID)
			if err != nil {
				serverError(w, err)
				return
			}
			reply := claimJSON(c)
			reply.Limits = cur.Limits()
			writeJSON(w, http.StatusOK, reply)
			return
		}
		left := time.Until(deadline)
		if left <= 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-woken:
		case <-time.After(min(left, recheckEvery)):
		case <-s.stopping:
			w.WriteHeader(http.StatusNoContent) // shutting down: claim again later
			return
		case <-r.Context().Done():
			return
		}
	}
}

// handleAPIRenew extends the lease of a run the worker holds (TQ-13).
func (s *Server) handleAPIRenew(w http.ResponseWriter, r *http.Request) {
	wk := workerFromContext(r.Context())
	runID, ok := apiRunID(w, r)
	if !ok {
		return
	}
	rn, err := s.store.Renew(wk.ID, runID)
	if err != nil {
		apiRunError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, renewJSON{RunID: runID, LeaseEnd: rn.End.UTC().Format(time.RFC3339), Comments: commentsToJSON(rn.Comments)})
}

// renewJSON is a renewal's answer. Comments are those added since the
// worker last got them (TQ-48); empty for most renewals.
type renewJSON struct {
	RunID    int64         `json:"run_id"`
	LeaseEnd string        `json:"lease_end"`
	Comments []commentJSON `json:"comments"`
}

const (
	maxReportBody   = 160 << 20 // the whole report with its images
	maxReportImages = 100 << 20 // all images of one report together
	reportReadTime  = 10 * time.Minute
	reportWriteTime = 15 * time.Minute
)

// handleAPIReport takes a success or failure report (TQ-15). Images are
// checked and saved first, then the store writes everything in one
// transaction; files that no row uses are discarded afterwards.
func (s *Server) handleAPIReport(w http.ResponseWriter, r *http.Request) {
	wk := workerFromContext(r.Context())
	runID, ok := apiRunID(w, r)
	if !ok {
		return
	}
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(reportReadTime))
	rc.SetWriteDeadline(time.Now().Add(reportWriteTime))
	r.Body = http.MaxBytesReader(w, r.Body, maxReportBody)
	var rep store.Report
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rep); err != nil {
		var mbe *http.MaxBytesError
		reason := "body must be a JSON report: " + err.Error()
		if errors.As(err, &mbe) {
			reason = fmt.Sprintf("the report is bigger than %d MB; send fewer or smaller images", maxReportBody>>20)
		}
		writeJSON(w, http.StatusBadRequest, apiError{Error: "invalid", Reason: reason})
		return
	}
	var saved []string
	if len(reportImageGroups(&rep)) > 0 {
		var done bool
		saved, done = s.prepareReportImages(w, r, wk.ID, runID, &rep)
		if done {
			return
		}
	}
	discard := func(files []string) {
		if len(files) > 0 {
			s.cfg.Images.Discard(context.WithoutCancel(r.Context()), files)
		}
	}
	answer, err := s.store.SubmitReport(wk.ID, runID, rep)
	if err != nil {
		discard(saved)
		apiRunError(w, err)
		return
	}
	if len(saved) > 0 {
		var unused []string
		used, uerr := s.store.UsedImageFiles(saved)
		if uerr == nil {
			for _, f := range saved {
				if !used[f] {
					unused = append(unused, f)
				}
			}
			discard(unused)
		}
	}
	s.wakeSession(runID)
	s.waiters.wakeAll() // a plan, split or check report may have made new work
	w.Header().Set("Content-Type", "application/json")
	w.Write(answer)
}

// imageGroup is the images of one reply or one epic in a report. They are
// the report's own slices, so the changes show in the report.
type imageGroup struct {
	epic int // 1-based place of the epic in the report; 0 for a reply
	imgs []store.ReportImage
}

func (g imageGroup) label(i int) string {
	c := strings.TrimSpace(g.imgs[i].Caption)
	if g.epic > 0 {
		return fmt.Sprintf("epic %d, image %d (%s)", g.epic, i+1, c)
	}
	return fmt.Sprintf("image %d (%s)", i+1, c)
}

// reportImageGroups lists the images of a write report and of each epic of a
// plan report.
func reportImageGroups(rep *store.Report) []imageGroup {
	var gs []imageGroup
	if len(rep.Images) > 0 {
		gs = append(gs, imageGroup{imgs: rep.Images})
	}
	for i := range rep.Epics {
		if len(rep.Epics[i].Images) > 0 {
			gs = append(gs, imageGroup{epic: i + 1, imgs: rep.Epics[i].Images})
		}
	}
	return gs
}

// prepareReportImages decodes, checks and saves a report's images, those of a
// reply or of its epics. On return the report holds each image's SHA-256 and
// file facts and no bytes. done means an answer was already written. If the
// run is over, nothing is saved and SubmitReport gives the answer (a repeat,
// or 409).
func (s *Server) prepareReportImages(w http.ResponseWriter, r *http.Request, workerID, runID int64, rep *store.Report) (saved []string, done bool) {
	type item struct {
		g    imageGroup
		i    int
		data []byte
		kind images.Kind
	}
	var items []*item
	var problems []string
	total := 0
	for _, g := range reportImageGroups(rep) {
		if len(g.imgs) > maxImagesPerSend {
			if g.epic > 0 {
				problems = append(problems, fmt.Sprintf("epic %d: an epic can have %d diagrams at most, and %d were sent", g.epic, maxImagesPerSend, len(g.imgs)))
			} else {
				problems = append(problems, fmt.Sprintf("a reply can have %d images at most, and %d were sent", maxImagesPerSend, len(g.imgs)))
			}
		}
		for i := range g.imgs {
			im := &g.imgs[i]
			im.Name = store.CleanImageName(im.Name)
			if why := store.CheckCaption(im.Caption); why != "" {
				if g.epic > 0 {
					problems = append(problems, fmt.Sprintf("epic %d, image %d: %s", g.epic, i+1, why))
				} else {
					problems = append(problems, fmt.Sprintf("image %d: %s", i+1, why))
				}
			}
			b, err := base64.StdEncoding.DecodeString(im.Data)
			if err != nil {
				problems = append(problems, g.label(i)+": data is not valid base64")
				continue
			}
			im.Data = ""
			total += len(b)
			sum := sha256.Sum256(b)
			im.SHA256 = hex.EncodeToString(sum[:])
			items = append(items, &item{g: g, i: i, data: b})
		}
	}
	open, err := s.store.RunOpen(workerID, runID)
	if err != nil {
		apiRunError(w, err)
		return nil, true
	}
	if !open {
		return nil, false // SubmitReport answers; keep nothing
	}
	for _, it := range items {
		if len(it.data) > maxImageBytes {
			problems = append(problems, fmt.Sprintf("%s: the image is bigger than %d MB", it.g.label(it.i), maxImageBytes>>20))
			continue
		}
		k, err := images.Detect(it.data)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %s", it.g.label(it.i), reason(err)))
			continue
		}
		it.kind = k
	}
	if total > maxReportImages {
		problems = append(problems, fmt.Sprintf("the images are more than %d MB in total", maxReportImages>>20))
	}
	if len(problems) > 0 {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "invalid", Reason: "refused; nothing changed and the task is still running", Problems: problems})
		return nil, true
	}
	for _, it := range items {
		sv, err := s.cfg.Images.Save(r.Context(), it.data, it.kind.Ext)
		if err != nil {
			s.cfg.Images.Discard(context.WithoutCancel(r.Context()), saved)
			if errors.Is(err, images.ErrUnavailable) {
				writeJSON(w, http.StatusServiceUnavailable, apiError{Error: "image_unavailable", Reason: "the image folder is not available right now; nothing was kept and the task is still running; send the same report again later"})
			} else {
				serverError(w, err)
			}
			return nil, true
		}
		saved = append(saved, sv.Name)
		im := &it.g.imgs[it.i]
		im.File, im.ContentType, im.Size, im.Width, im.Height = sv.Name, it.kind.ContentType, sv.Size, it.kind.Width, it.kind.Height
	}
	return saved, false
}

// handleAPIGiveBack hands back the task a worker holds, with a reason and
// optionally when it can work again (TQ-61).
func (s *Server) handleAPIGiveBack(w http.ResponseWriter, r *http.Request) {
	wk := workerFromContext(r.Context())
	runID, ok := apiRunID(w, r)
	if !ok {
		return
	}
	var g store.GiveBack
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&g); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "invalid", Reason: "body must be a JSON give back: " + err.Error()})
		return
	}
	answer, err := s.store.GiveBackRun(wk.ID, runID, g)
	if err != nil {
		apiRunError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(answer)
}

// wakeSession wakes the worker of the run's session, in case the report
// created a follow-up write task.
func (s *Server) wakeSession(runID int64) {
	run, err := s.store.Run(runID)
	if err != nil {
		return
	}
	task, err := s.store.Task(run.TaskID)
	if err != nil || task.SessionID == 0 {
		return
	}
	if ss, err := s.store.Session(task.SessionID); err == nil {
		s.waiters.wake(ss.WorkerID)
	}
}

func apiRunID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("run"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusNotFound, apiError{Error: "no_such_run", Reason: "no run with that ID"})
		return 0, false
	}
	return id, true
}

// apiRunError answers a refused renewal or report.
func apiRunError(w http.ResponseWriter, err error) {
	var ended *store.RunEndedError
	var verr *store.ValidationError
	var pending *store.CommentsError
	switch {
	case errors.As(err, &pending):
		writeJSON(w, http.StatusBadRequest, apiError{Error: "invalid", Reason: "refused: answer these comments first; nothing changed and the task is still running",
			Problems: pending.Problems, Comments: commentsToJSON(pending.Comments)})
	case errors.As(err, &ended):
		reasons := map[string]string{
			"expired":          "the lease expired before this request",
			"cancelled":        "the task was cancelled or moved to another worker",
			"already_reported": "this run was already reported with a different report",
		}
		writeJSON(w, http.StatusConflict, apiError{Error: ended.Reason, Reason: reasons[ended.Reason]})
	case errors.As(err, &verr):
		writeJSON(w, http.StatusBadRequest, apiError{Error: "invalid", Reason: "refused; nothing changed and the task is still running", Problems: verr.Problems})
	case errors.Is(err, store.ErrNotYourRun):
		writeJSON(w, http.StatusForbidden, apiError{Error: "not_your_run", Reason: "another worker holds this run"})
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, apiError{Error: "no_such_run", Reason: "no run with that ID"})
	default:
		serverError(w, err)
	}
}

// parseUsage reads the usage query parameters of GET /me. given says that
// at least one part is there; then all three must be valid.
func parseUsage(week, fiveHour, readAt string, given bool) (*store.WorkerUsage, error) {
	if !given {
		return nil, nil
	}
	num := func(v string) *float64 {
		n, err := strconv.ParseFloat(v, 64)
		if v == "" || err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil
		}
		return &n
	}
	return parseUsageNumbers(num(week), num(fiveHour), readAt)
}

// parseUsageNumbers checks a usage: all three parts, whole and not negative
// percent, an RFC 3339 time. Values over 100 are accepted.
func parseUsageNumbers(week, fiveHour *float64, readAt string) (*store.WorkerUsage, error) {
	bad := errors.New("usage needs week and five-hour as whole percent, not negative, and read_at as an RFC 3339 time")
	if week == nil || fiveHour == nil || readAt == "" {
		return nil, bad
	}
	for _, v := range []float64{*week, *fiveHour} {
		if v < 0 || v != math.Trunc(v) || v > 1e9 {
			return nil, bad
		}
	}
	t, err := time.Parse(time.RFC3339, readAt)
	if err != nil {
		return nil, bad
	}
	return &store.WorkerUsage{Week: int(*week), FiveHour: int(*fiveHour), ReadAt: store.Stamp(t)}, nil
}

// handleAPIImage gives a worker one image of its running write task. The
// claim never reads the folder; only this does, through the same slots as the
// browser's reads, so it waits its turn and a healthy folder never gives 503.
func (s *Server) handleAPIImage(w http.ResponseWriter, r *http.Request) {
	wk := workerFromContext(r.Context())
	runID, ok := apiRunID(w, r)
	if !ok {
		return
	}
	iid, err := strconv.ParseInt(r.PathValue("image"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusNotFound, apiError{Error: "no_such_image", Reason: "no image with that ID in this run's task"})
		return
	}
	im, err := s.store.RunImage(wk.ID, runID, iid)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{Error: "no_such_image", Reason: "no image with that ID in this run's task"})
		return
	}
	if err != nil {
		apiRunError(w, err)
		return
	}
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(imageWriteTime))
	data, err := s.cfg.Images.Read(r.Context(), im.File, maxImageBytes, im.Size)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, apiError{Error: "image_unavailable", Reason: "the image cannot be read from the image folder right now; go on without it"})
		return
	}
	h := w.Header()
	h.Set("Content-Type", im.ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

// handleAPIRunImageUpload takes one picture of a review run (E16). The body
// is the raw picture and ?name= its original name. The hub decides the kind
// from the content. A picture of the same bytes in the same run gives the
// first one's ID. The worker uses the ID in its report.
func (s *Server) handleAPIRunImageUpload(w http.ResponseWriter, r *http.Request) {
	wk := workerFromContext(r.Context())
	runID, ok := apiRunID(w, r)
	if !ok {
		return
	}
	if err := s.store.CanUploadImage(wk.ID, runID); err != nil {
		apiRunError(w, err)
		return
	}
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(uploadReadTime))
	rc.SetWriteDeadline(time.Now().Add(uploadWriteTime))
	bad := func(reason string) {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "invalid", Reason: reason})
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxImageBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			bad(fmt.Sprintf("the picture is bigger than %d MB", maxImageBytes>>20))
			return
		}
		bad("the upload was cut off before it ended; try again")
		return
	}
	kind, err := images.Detect(data)
	if err != nil {
		bad(reason(err))
		return
	}
	ctx := context.WithoutCancel(r.Context())
	sv, err := s.cfg.Images.Save(r.Context(), data, kind.Ext)
	if errors.Is(err, images.ErrUnavailable) {
		writeJSON(w, http.StatusServiceUnavailable, apiError{Error: "image_unavailable", Reason: "the image folder is not available right now; try again later"})
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	im, existed, err := s.store.RecordRunImage(wk.ID, runID, store.Image{File: sv.Name, Name: r.URL.Query().Get("name"),
		ContentType: kind.ContentType, Size: sv.Size, Width: kind.Width, Height: kind.Height, SHA256: sv.SHA256})
	if err != nil || existed {
		s.cfg.Images.Discard(ctx, []string{sv.Name})
	}
	if err != nil {
		apiRunError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": im.ID, "width": im.Width, "height": im.Height})
}
