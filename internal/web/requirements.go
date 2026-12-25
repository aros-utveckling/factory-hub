package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

type requirementFormData struct {
	baseData
	Project  store.Project
	Input    store.RequirementInput
	Problems []string
	Return   string
	Pics     picturesView
}

// picRow is a picture already on the version, with its place in the form.
type picRow struct {
	Image   store.Image
	Caption string
	Remove  bool
}

// sessionPick is a session image the human may put on the requirement.
type sessionPick struct {
	Image   store.Image
	Caption string
	Checked bool
}

type sessionGroup struct {
	SessionID int64
	OpenedAt  string
	Picks     []sessionPick
}

type uploadRow struct {
	N       int
	Caption string
}

// picturesView is the Pictures section of the requirement form.
type picturesView struct {
	Rows   []picRow
	Groups []sessionGroup
	Shown  []uploadRow // the first upload rows
	More   []uploadRow // the rest, in a closed details
	Again  bool        // a refused save: files must be chosen again
}

// shownUploads is how many upload rows are open in the form.
const shownUploads = 2

// picForm is what the form said about pictures. A nil one means the form
// had no picture fields: the pictures stay as they are.
type picForm struct {
	keep       []int64
	keepCap    map[int64]string
	keepRemove map[int64]bool
	ticked     []int64
	sessCap    map[int64]string
	upCap      map[int]string
}

func idValues(vs []string) []int64 {
	var out []int64
	for _, v := range vs {
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

// parsePicForm reads the picture fields, or returns nil when the marker
// field is not there.
func parsePicForm(v url.Values) *picForm {
	if v.Get("pictures") == "" {
		return nil
	}
	pf := &picForm{keepCap: map[int64]string{}, keepRemove: map[int64]bool{}, sessCap: map[int64]string{}, upCap: map[int]string{}}
	pf.keep = idValues(v["keep"])
	for _, id := range pf.keep {
		k := strconv.FormatInt(id, 10)
		pf.keepCap[id] = strings.TrimSpace(v.Get("keep_caption_" + k))
		pf.keepRemove[id] = v.Get("keep_remove_"+k) != ""
	}
	pf.ticked = idValues(v["session_image"])
	for key, vals := range v {
		if id, err := strconv.ParseInt(strings.TrimPrefix(key, "session_caption_"), 10, 64); err == nil && strings.HasPrefix(key, "session_caption_") && len(vals) > 0 {
			pf.sessCap[id] = strings.TrimSpace(vals[0])
		}
		if n, err := strconv.Atoi(strings.TrimPrefix(key, "upload_caption_")); err == nil && strings.HasPrefix(key, "upload_caption_") && len(vals) > 0 {
			pf.upCap[n] = strings.TrimSpace(vals[0])
		}
	}
	return pf
}

// blankTestRows is how many empty test rows the form offers for new tests.
const blankTestRows = 2

func (s *Server) handleRequirementNew(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	pv, err := s.picturesView(p, nil, nil, nil)
	if err != nil {
		serverError(w, err)
		return
	}
	s.renderRequirementForm(w, r, p, store.RequirementInput{Priority: 3}, pv, nil)
}

func (s *Server) handleRequirementEdit(w http.ResponseWriter, r *http.Request) {
	p, req, ok := s.requirementFromPath(w, r)
	if !ok {
		return
	}
	cur := req.Current()
	in := store.RequirementInput{Number: req.Number, Title: cur.Title, Text: cur.Text, Priority: cur.Priority}
	for _, t := range cur.Tests {
		in.Tests = append(in.Tests, store.TestInput{Number: t.Number, Title: t.Title, How: t.How, Expected: t.Expected, Kind: t.Kind()})
	}
	var rows []picRow
	for _, im := range cur.Pictures {
		rows = append(rows, picRow{Image: im, Caption: im.Caption})
	}
	pv, err := s.picturesView(p, &req, rows, nil)
	if err != nil {
		serverError(w, err)
		return
	}
	s.renderRequirementForm(w, r, p, in, pv, nil)
}

// picturesView builds the Pictures section. rows are the pictures with a row
// of their own; pf, when given, fills in what the human had written.
func (s *Server) picturesView(p store.Project, req *store.Requirement, rows []picRow, pf *picForm) (picturesView, error) {
	pv := picturesView{Rows: rows, Again: pf != nil}
	have := map[int64]bool{}
	for _, r := range rows {
		have[r.Image.ID] = true
	}
	ticked := map[int64]bool{}
	var sessCap map[int64]string
	if pf != nil {
		for _, id := range pf.ticked {
			ticked[id] = true
		}
		sessCap = pf.sessCap
	}
	groups, err := s.store.ProjectSessionImages(p.ID)
	if err != nil {
		return pv, err
	}
	for _, g := range groups {
		sg := sessionGroup{SessionID: g.SessionID, OpenedAt: g.OpenedAt}
		for _, im := range g.Images {
			if have[im.ID] {
				continue
			}
			c := im.Caption
			if v, ok := sessCap[im.ID]; ok {
				c = v
			}
			sg.Picks = append(sg.Picks, sessionPick{Image: im, Caption: c, Checked: ticked[im.ID]})
		}
		if len(sg.Picks) > 0 {
			pv.Groups = append(pv.Groups, sg)
		}
	}
	for n := 0; n < max(0, store.MaxPictures-len(rows)); n++ {
		u := uploadRow{N: n}
		if pf != nil {
			u.Caption = pf.upCap[n]
		}
		if n < shownUploads {
			pv.Shown = append(pv.Shown, u)
		} else {
			pv.More = append(pv.More, u)
		}
	}
	return pv, nil
}

func (s *Server) renderRequirementForm(w http.ResponseWriter, r *http.Request, p store.Project, in store.RequirementInput, pv picturesView, problems []string) {
	for range blankTestRows {
		in.Tests = append(in.Tests, store.TestInput{})
	}
	s.follow(w, r, p.ID)
	data := requirementFormData{baseData: s.baseData(r), Project: p, Input: in, Problems: problems, Return: returnTo(r, ""), Pics: pv}
	data.Active = "requirements"
	if problems != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	render(w, s.requirementFormTmpl, "layout", data)
}

// requirementFromForm reads the requirement form. Test rows whose fields
// are all empty are left out, which is how a test is removed.
func requirementFromForm(r *http.Request) store.RequirementInput {
	r.ParseForm()
	prio, _ := strconv.Atoi(r.PostFormValue("priority"))
	in := store.RequirementInput{Title: r.PostFormValue("title"), Text: r.PostFormValue("text"), Priority: prio}
	f := r.PostForm
	for i := range f["test_title"] {
		at := func(key string) string {
			if i < len(f[key]) {
				return f[key][i]
			}
			return ""
		}
		t := store.TestInput{Title: at("test_title"), How: at("test_how"), Expected: at("test_expected"), Kind: at("test_kind")}
		if strings.TrimSpace(t.Title+t.How+t.Expected+t.Kind) == "" {
			continue
		}
		t.Number, _ = strconv.ParseInt(at("test_number"), 10, 64)
		in.Tests = append(in.Tests, t)
	}
	return in
}

// requirementPost is a read requirement form.
type requirementPost struct {
	in       store.RequirementInput
	pf       *picForm // nil: no picture fields
	files    map[string]formFile
	skipped  map[string]bool
	problems []string
}

// readRequirementPost reads the form, multipart or urlencoded, and sets
// r.Form and r.PostForm so the other readers of the form work. The caller
// runs cleanup.
func (s *Server) readRequirementPost(w http.ResponseWriter, r *http.Request) (rp requirementPost, cleanup func(), err error) {
	cleanup = func() {}
	rp.files, rp.skipped = map[string]formFile{}, map[string]bool{}
	if isMultipart(r) {
		var tmp string
		tmp, cleanup, err = s.uploadFolder(w, r, 4*s.uploadLimit)
		if err != nil {
			return rp, cleanup, err
		}
		fp := readParts(r, tmp, partOpts{all: true, soft: s.uploadLimit})
		r.PostForm = fp.Values
		r.Form = url.Values{}
		for k, v := range fp.Values {
			r.Form[k] = append([]string(nil), v...)
		}
		for k, v := range r.URL.Query() {
			r.Form[k] = append(r.Form[k], v...)
		}
		for _, f := range fp.Files {
			rp.files[f.Field] = f
		}
		rp.skipped, rp.problems = fp.Skipped, fp.Problems
	}
	rp.in = requirementFromForm(r)
	rp.pf = parsePicForm(r.PostForm)
	return rp, cleanup, nil
}

func (s *Server) handleRequirementCreate(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return
	}
	s.submitRequirement(w, r, p, nil)
}

func (s *Server) handleRequirementUpdate(w http.ResponseWriter, r *http.Request) {
	p, req, ok := s.requirementFromPath(w, r)
	if !ok {
		return
	}
	s.submitRequirement(w, r, p, &req)
}

// picSlot is one picture of a save: an image, or the index of a new file.
type picSlot struct {
	pic  store.PictureInput
	file int // index in the files to save, or -1
}

// submitRequirement saves the form as a draft. Any refusal shows the form
// again with everything written.
func (s *Server) submitRequirement(w http.ResponseWriter, r *http.Request, p store.Project, req *store.Requirement) {
	rp, cleanup, err := s.readRequirementPost(w, r)
	defer cleanup()
	if err != nil {
		serverError(w, err)
		return
	}
	in, pf, problems := rp.in, rp.pf, rp.problems
	known := map[int64]store.Image{}
	if req != nil {
		in.Number = req.Number
		for _, v := range req.Versions {
			for _, im := range v.Pictures {
				known[im.ID] = im
			}
		}
	}
	var rows []picRow
	if pf == nil && req != nil {
		for _, im := range req.Current().Pictures {
			rows = append(rows, picRow{Image: im, Caption: im.Caption})
		}
	}
	var slots []picSlot
	var paths, names []string
	if pf != nil {
		take := func(field string) int {
			f, ok := rp.files[field]
			if !ok {
				return -1
			}
			paths, names = append(paths, f.Path), append(names, f.Name)
			return len(paths) - 1
		}
		for _, id := range pf.keep {
			im, ok := known[id]
			if !ok {
				continue
			}
			rows = append(rows, picRow{Image: im, Caption: pf.keepCap[id], Remove: pf.keepRemove[id]})
			if pf.keepRemove[id] {
				continue // Remove wins over a new file
			}
			sl := picSlot{pic: store.PictureInput{Image: id, Caption: pf.keepCap[id]}, file: take("keep_file_" + strconv.FormatInt(id, 10))}
			slots = append(slots, sl)
		}
		for _, id := range pf.ticked {
			slots = append(slots, picSlot{pic: store.PictureInput{Image: id, Caption: pf.sessCap[id]}, file: -1})
		}
		var ns []int
		seen := map[int]bool{}
		note := func(key, prefix string) {
			if n, err := strconv.Atoi(strings.TrimPrefix(key, prefix)); err == nil && strings.HasPrefix(key, prefix) && n >= 0 && !seen[n] {
				seen[n] = true
				ns = append(ns, n)
			}
		}
		for k := range pf.upCap {
			note("upload_caption_"+strconv.Itoa(k), "upload_caption_")
		}
		for k := range rp.files {
			note(k, "upload_file_")
		}
		sort.Ints(ns)
		for _, n := range ns {
			field := "upload_file_" + strconv.Itoa(n)
			fi := take(field)
			if fi < 0 {
				if pf.upCap[n] != "" && !rp.skipped[field] {
					problems = append(problems, fmt.Sprintf("upload row %d: there is a caption but no file; choose the file again", n+1))
				}
				continue
			}
			slots = append(slots, picSlot{pic: store.PictureInput{Caption: pf.upCap[n]}, file: fi})
		}
		if len(slots) > store.MaxPictures {
			problems = append(problems, fmt.Sprintf("a requirement can have %d pictures at most, and %d were given", store.MaxPictures, len(slots)))
		}
	}
	show := func(problems []string) {
		pv, err := s.picturesView(p, req, rows, pf)
		if err != nil {
			serverError(w, err)
			return
		}
		pv.Again = pf != nil
		s.renderRequirementForm(w, r, p, in, pv, problems)
	}
	if len(problems) > 0 {
		show(problems)
		return
	}
	var saved []string
	if pf != nil {
		imgs, sv, probs, err := s.saveUploads(r, paths, names)
		if errors.Is(err, images.ErrUnavailable) {
			show([]string{imagesAwayForm})
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		if len(probs) > 0 {
			show(probs)
			return
		}
		saved = sv
		pics := make([]store.PictureInput, 0, len(slots))
		for _, sl := range slots {
			if sl.file >= 0 {
				im := imgs[sl.file]
				sl.pic.Upload = &im
			}
			pics = append(pics, sl.pic)
		}
		in.Pictures = &pics
	}
	who := store.UserActor(sessionFromContext(r.Context()).UserID)
	number, err := s.store.SaveDraft(p.ID, in, who)
	if err != nil && len(saved) > 0 {
		s.cfg.Images.Discard(context.WithoutCancel(r.Context()), saved)
	}
	var verr *store.ValidationError
	if errors.As(err, &verr) {
		show(verr.Problems)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, returnTo(r, fmt.Sprintf("/projects/%d/requirements/%d", p.ID, number)))
}

// imagesAwayForm is the reason given when a requirement form has new files
// and the image folder cannot take them.
const imagesAwayForm = "the image folder is not available right now, so nothing was saved; try again later, or save without new pictures"

// handleRequirementImage returns one picture of a requirement, on any of its
// versions. The page itself never touches the folder.
func (s *Server) handleRequirementImage(w http.ResponseWriter, r *http.Request) {
	p, req, ok := s.requirementFromPath(w, r)
	if !ok {
		return
	}
	iid, ok := pathID(w, r, "image")
	if !ok {
		return
	}
	im, err := s.store.RequirementImage(p.ID, req.Number, iid)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	s.serveImage(w, r, im)
}

type requirementData struct {
	baseData
	Project     store.Project
	Requirement store.Requirement
	Events      []store.RequirementEvent
	Plans       []store.PlanStart  // plan tasks that held it (R52)
	Results     []store.TestResult // RQ-16
	// CanRecord: human results may be recorded now (RQ-15).
	CanRecord bool
	Names     map[string]string
	Problems  []string
}

func (s *Server) handleRequirement(w http.ResponseWriter, r *http.Request) {
	p, req, ok := s.requirementFromPath(w, r)
	if !ok {
		return
	}
	s.renderRequirement(w, r, p, req, nil)
}

func (s *Server) renderRequirement(w http.ResponseWriter, r *http.Request, p store.Project, req store.Requirement, problems []string) {
	events, err := s.store.RequirementEvents(req.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	names, err := s.store.ActorNames()
	if err != nil {
		serverError(w, err)
		return
	}
	plans, err := s.store.RequirementPlans(req.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	results, err := s.store.TestResults(req.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	s.follow(w, r, p.ID)
	data := requirementData{baseData: s.baseData(r), Project: p, Requirement: req, Events: events, Plans: plans, Results: results, Names: names, Problems: problems,
		CanRecord: req.Progress == store.ProgressBuilt || req.Progress == store.ProgressFailing || req.Progress == store.ProgressVerified}
	data.Active = "requirements"
	if problems != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	render(w, s.requirementTmpl, "layout", data)
}

// handleRequirementAction approves, discards or retires. Only the human can
// reach these routes (RQ-1); the worker API has no such action.
func (s *Server) handleRequirementAction(action func(st *store.Store, projectID, number int64, who string, r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, req, ok := s.requirementFromPath(w, r)
		if !ok {
			return
		}
		who := store.UserActor(sessionFromContext(r.Context()).UserID)
		err := action(s.store, p.ID, req.Number, who, r)
		var verr *store.ValidationError
		var cerr *store.ConflictError
		switch {
		case errors.As(err, &verr):
			s.renderRequirement(w, r, p, req, verr.Problems)
			return
		case errors.As(err, &cerr):
			s.renderRequirement(w, r, p, req, []string{cerr.Reason})
			return
		case err != nil:
			serverError(w, err)
			return
		}
		s.waiters.wakeAll() // an approval may have started planning
		redirect(w, r, returnTo(r, fmt.Sprintf("/projects/%d/requirements/%d", p.ID, req.Number)))
	}
}

// formAction adapts a store action that needs no form values.
func formAction(f func(st *store.Store, projectID, number int64, who string) error) func(*store.Store, int64, int64, string, *http.Request) error {
	return func(st *store.Store, projectID, number int64, who string, _ *http.Request) error {
		return f(st, projectID, number, who)
	}
}

// recordResult keeps the human's result for a test they perform (RQ-15).
func recordResult(st *store.Store, projectID, number int64, who string, r *http.Request) error {
	test, _ := strconv.ParseInt(strings.TrimPrefix(r.PostFormValue("test"), "T"), 10, 64)
	return st.RecordHumanResult(projectID, number, test, r.PostFormValue("result"), r.PostFormValue("note"), who)
}

// returnTo is the form's "return" path if it is a local one, else def.
func returnTo(r *http.Request, def string) string {
	if v := r.FormValue("return"); strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "//") {
		return v
	}
	return def
}

func (s *Server) requirementFromPath(w http.ResponseWriter, r *http.Request) (store.Project, store.Requirement, bool) {
	p, ok := s.projectFromPath(w, r)
	if !ok {
		return p, store.Requirement{}, false
	}
	n, err := strconv.ParseInt(r.PathValue("number"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return p, store.Requirement{}, false
	}
	req, err := s.store.Requirement(p.ID, n)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return p, req, false
	}
	if err != nil {
		serverError(w, err)
		return p, req, false
	}
	return p, req, true
}

// chooseNote is what the "choose-project" partial says: what needs a chosen
// project, and whether there is no project at all.
type chooseNote struct {
	For        string
	NoProjects bool
}

type reqGroup struct {
	Project      store.Project
	Requirements []store.Requirement
}

type requirementsData struct {
	baseData
	Groups []reqGroup
	One    *store.Project // the chosen project, nil for All projects
	Accept *acceptForm    // Accept all, with one project chosen and drafts to approve
	Result *acceptResult
	Choose chooseNote
}

// handleRequirements is the Requirements page: the requirements of the
// chosen project, or of every project (RQ-18).
func (s *Server) handleRequirements(w http.ResponseWriter, r *http.Request) {
	s.renderRequirements(w, r, nil)
}

func (s *Server) renderRequirements(w http.ResponseWriter, r *http.Request, res *acceptResult) {
	data := requirementsData{baseData: s.baseData(r), Result: res}
	for _, p := range choiceFromContext(r.Context()).Projects {
		if data.Chosen != 0 && p.ID != data.Chosen {
			continue
		}
		reqs, err := s.store.Requirements(p.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		data.Groups = append(data.Groups, reqGroup{Project: p, Requirements: reqs})
		if data.Chosen != 0 {
			pp := p
			data.One = &pp
			if f := newAcceptForm("/projects/"+strconv.FormatInt(p.ID, 10)+"/requirements/accept-all", reqs); f.N > 0 {
				data.Accept = &f
			}
		}
	}
	data.Choose = chooseNote{For: "write a new requirement", NoProjects: len(data.ChoiceProjects) == 0}
	data.Active = "requirements"
	render(w, s.requirementsTmpl, "layout", data)
}

// HasRequirements: some shown project has a requirement.
func (d requirementsData) HasRequirements() bool {
	for _, g := range d.Groups {
		if len(g.Requirements) > 0 {
			return true
		}
	}
	return false
}
