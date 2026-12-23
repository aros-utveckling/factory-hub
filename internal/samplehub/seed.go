package samplehub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

var kinds = []string{"write", "plan", "split", "check", "build", "review"}

// seeder fills the hub the way users and a worker would: pages through the
// signed-in handler, reports through the worker API.
type seeder struct {
	h    *Hub
	base string
	web  *http.Client
	wk   *fakeworker.Worker
	pid  int64
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func (s *seeder) post(path string, form url.Values) error {
	resp, err := s.web.PostForm(s.base+path, form)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("POST %s: %d", path, resp.StatusCode)
	}
	return nil
}

func (s *seeder) claim(kind string) (*fakeworker.Claim, error) {
	c, r, err := s.wk.ClaimKinds(0, kinds, "", "")
	if err != nil {
		return nil, err
	}
	if c == nil || c.Kind != kind {
		return nil, fmt.Errorf("claim: want a %s task, got %v (%s)", kind, c, r)
	}
	return c, nil
}

func (s *seeder) report(c *fakeworker.Claim, rep fakeworker.Report) error {
	r, err := s.wk.Report(c.RunID, rep)
	if err != nil {
		return err
	}
	if r.Status != http.StatusOK {
		return fmt.Errorf("report on %s run %d: %s", c.Kind, c.RunID, r)
	}
	return nil
}

func (s *seeder) upload(runID int64, name string, data []byte) (int64, error) {
	r, err := s.wk.UploadImage(runID, name, data)
	if err != nil {
		return 0, err
	}
	var out struct{ ID int64 }
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &out) != nil || out.ID == 0 {
		return 0, fmt.Errorf("upload %s: %s", name, r)
	}
	return out.ID, nil
}

// seed fills the hub and returns the main page paths, the reviewed epic first.
func seed(h *Hub, base string) ([]string, error) {
	jar := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	s := &seeder{h: h, base: base, web: jar}
	st := h.store

	pid, err := st.CreateProject(store.Project{Name: "Snake Game", RepoURL: "git@example.com:snake.git", BaseBranch: "main", TestApproach: "Go tests with go test"})
	if err != nil {
		return nil, err
	}
	s.pid = pid
	wid, token, err := st.CreateWorker("sample-worker")
	if err != nil {
		return nil, err
	}
	if err := st.SetWorkerAccess(wid, nil, []int64{pid}); err != nil {
		return nil, err
	}
	s.wk = fakeworker.New(base, token)

	// Sign in once, so the user exists before anything is posted as them.
	if h.session() == nil {
		return nil, fmt.Errorf("the stand-in sign-in did not give a session")
	}

	ref, err := s.stored("start-page.png", 300, 180, 3)
	if err != nil {
		return nil, err
	}
	titles := []string{"Snake moves and grows", "Scores are kept", "Settings page", "Sound effects", "Leaderboard"}
	var nums []int64
	for i, t := range titles {
		var pics *[]store.PictureInput
		if i == 0 { // a reference picture on one requirement
			pics = &[]store.PictureInput{{Caption: "How the start page looks now", Upload: &ref}}
		}
		n, err := st.SaveDraft(pid, store.RequirementInput{Title: t, Text: t + " in the game.", Priority: 3, Pictures: pics,
			Tests: []store.TestInput{
				{Title: "Check " + strings.ToLower(t), How: "Run the automatic test.", Expected: "It passes.", Kind: "automatic"},
				{Title: "Look at " + strings.ToLower(t), How: "Open the game and try it.", Expected: "It looks right.", Kind: "human"},
			}}, "user:1")
		if err != nil {
			return nil, err
		}
		if err := st.ApproveDraft(pid, n, "user:1"); err != nil {
			return nil, err
		}
		nums = append(nums, n)
	}

	// One plan proposes five epics; epics 1-4 are approved in turn.
	form := url.Values{}
	for _, n := range nums {
		form.Add("requirement", itoa(n))
	}
	if err := s.post("/projects/"+itoa(pid)+"/plan", form); err != nil {
		return nil, err
	}
	c, err := s.claim("plan")
	if err != nil {
		return nil, err
	}
	goals := []string{"Moving snake", "Scores", "Settings", "Sound", "Leaderboard"}
	var proposed []fakeworker.Epic
	for i, g := range goals {
		ep := fakeworker.Epic{Goal: g, Criteria: g + " works", TestNote: "Go tests", Priority: 3, Requirements: []int64{nums[i]}}
		if g == "Sound" { // a diagram on a proposed epic
			d, err := pic(320, 200, 5)
			if err != nil {
				return nil, err
			}
			ep.Images = []fakeworker.ReportImage{fakeworker.NewReportImage("sound-flow.png", "How the sound is played", d)}
		}
		proposed = append(proposed, ep)
	}
	if err := s.report(c, fakeworker.Report{Outcome: "success", Summary: "planned", Epics: proposed}); err != nil {
		return nil, err
	}
	epics, err := st.Epics(pid)
	if err != nil {
		return nil, err
	}
	ids := map[string]int64{}
	for _, e := range epics {
		ids[e.Goal] = e.ID
	}

	// Epic 1: in review, with screenshots.
	if err := s.activate(ids["Moving snake"]); err != nil {
		return nil, err
	}
	if err := s.buildAndReview(1, []string{"reqs/req-game.md", "reqs/req-scores.md", "docs/doc-game.md"}, func(c *fakeworker.Claim) (fakeworker.Report, error) {
		return s.screenshotReview(c)
	}); err != nil {
		return nil, err
	}
	// Epic 2: in review, with a reason for no screenshots.
	if err := s.activate(ids["Scores"]); err != nil {
		return nil, err
	}
	if err := s.buildAndReview(2, []string{"reqs/req-game.md"}, func(c *fakeworker.Claim) (fakeworker.Report, error) {
		return fakeworker.Report{NoScreenshots: "Nothing visible changed: the score is kept in the database only."}, nil
	}); err != nil {
		return nil, err
	}
	// Epic 3: active, its build work not started, so it is not reviewed.
	if err := s.activate(ids["Settings"]); err != nil {
		return nil, err
	}
	// Epics 4 and 5 stay proposed.

	// A writing session with an image.
	sid, err := st.OpenSession(pid, wid)
	if err != nil {
		return nil, err
	}
	sketch, err := s.stored("sketch.png", 360, 200, 0)
	if err != nil {
		return nil, err
	}
	if _, err := st.SendMessageImages(sid, "user:1", "Here is a sketch of the start page.", []store.Image{sketch}); err != nil {
		return nil, err
	}

	// The worker answers with a reply and three drafts: a new one with a
	// test, a change to an approved requirement, and one without a test.
	c, err = s.claim("write")
	if err != nil {
		return nil, err
	}
	one := func(title string) []fakeworker.Test {
		return []fakeworker.Test{{Title: "Check " + title, How: "Run the automatic test.", Expected: "It passes.", Kind: "automatic"}}
	}
	if err := s.report(c, fakeworker.Report{Outcome: "success", Summary: "answered", Reply: "Here are three drafts from your sketch.", Drafts: []fakeworker.Draft{
		{Title: "Start page", Text: "The start page shows the title and a play button.", Priority: 3, Tests: one("the start page")},
		{Number: nums[1], Title: titles[1], Text: "Scores are kept between games.", Priority: 3, Tests: one("scores")},
		{Title: "High score banner", Text: "A banner shows the best score.", Priority: 2, Tests: []fakeworker.Test{}},
	}}); err != nil {
		return nil, err
	}

	return []string{
		"/epics/" + itoa(ids["Moving snake"]),
		"/epics/" + itoa(ids["Scores"]),
		"/epics/" + itoa(ids["Settings"]),
		"/epics/" + itoa(ids["Sound"]),
		"/", "/requirements", "/epics", "/tasks", "/sessions", "/sessions/" + itoa(sid), "/gallery",
		"/workers", "/tests", "/release", "/settings",
	}, nil
}

// activate approves an epic and takes it through split and check.
func (s *seeder) activate(epicID int64) error {
	if err := s.post("/epics/"+itoa(epicID)+"/approve", nil); err != nil {
		return err
	}
	c, err := s.claim("split")
	if err != nil {
		return err
	}
	drafts := []fakeworker.DraftTask{
		{Key: "D1", Title: "Skeleton", Brief: "Make it run", Criteria: "It starts", Tests: "start test", Priority: 4},
		{Key: "D2", Title: "Saving", Brief: "Save state", Criteria: "State survives", Tests: "save test", Priority: 3, DependsOn: []string{"D1"}},
		{Key: "D3", Title: "Menu", Brief: "Add a menu", Criteria: "The menu shows", Priority: 2, DependsOn: []string{"D1"}},
	}
	if err := s.report(c, fakeworker.Report{Outcome: "success", Summary: "split", Approach: "Small Go program.", Tasks: drafts}); err != nil {
		return err
	}
	if c, err = s.claim("check"); err != nil {
		return err
	}
	return s.report(c, fakeworker.Report{Outcome: "success", Summary: "checked"})
}

// buildAndReview finishes the three build tasks of the active epic and its
// review. part gives the screenshots or reason of the review.
func (s *seeder) buildAndReview(n int, askPaths []string, part func(*fakeworker.Claim) (fakeworker.Report, error)) error {
	for i := 0; i < 3; i++ {
		c, err := s.claim("build")
		if err != nil {
			return err
		}
		rep := fakeworker.Report{Outcome: "success", Summary: "built", Commit: fmt.Sprintf("a%d0%dbeef", n, i)}
		if i == 2 {
			for _, p := range askPaths {
				rep.AskFiles = append(rep.AskFiles, fakeworker.AskFile{Path: p, Diff: "+The snake moves one cell a step, see " + p + "."})
			}
		}
		if err := s.report(c, rep); err != nil {
			return err
		}
	}
	c, err := s.claim("review")
	if err != nil {
		return err
	}
	rep := fakeworker.Report{Outcome: "success", Summary: "reviewed", Tried: fakeworker.FullTried()}
	p, err := part(c)
	if err != nil {
		return err
	}
	rep.Screenshots, rep.NoScreenshots = p.Screenshots, p.NoScreenshots
	return s.report(c, rep.FullParts(askPaths...))
}

// screenshotReview uploads a changed view in phone and computer size, with
// before pictures, and a new view.
func (s *seeder) screenshotReview(c *fakeworker.Claim) (fakeworker.Report, error) {
	up := func(name string, w, h, seed int) (int64, error) {
		data, err := pic(w, h, seed)
		if err != nil {
			return 0, err
		}
		return s.upload(c.RunID, name, data)
	}
	var ids [7]int64
	for i, p := range []struct {
		name    string
		w, h, s int
	}{
		{"phone-before.png", 360, 640, 1}, {"phone-after.png", 360, 700, 2},
		{"computer-before.png", 1000, 600, 3}, {"computer-after.png", 1000, 600, 4},
		{"new-computer.png", 1000, 500, 5},
	} {
		id, err := up(p.name, p.w, p.h, p.s)
		if err != nil {
			return fakeworker.Report{}, err
		}
		ids[i] = id
	}
	return fakeworker.Report{Screenshots: []fakeworker.Screenshot{
		{Caption: "Start page on a phone", Size: "phone", Image: ids[1], Before: ids[0]},
		{Caption: "Start page on a computer", Size: "computer", Image: ids[3], Before: ids[2]},
		{Caption: "New score page", Size: "computer", Image: ids[4], NewView: true},
	}}, nil
}

// pic makes a deterministic picture: a header band, rows of bars and a
// colour that depends on seed.
func pic(w, h, seed int) ([]byte, error) {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	base := color.RGBA{uint8(40 + seed*37%180), uint8(90 + seed*53%140), uint8(200 - seed*29%120), 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{245, 245, 240, 255}
			switch {
			case y < h/8:
				c = base
			case (y/(h/10+1))%2 == 0 && x > w/10 && x < w-w/10 && (x/(w/8+1)+seed)%3 != 0:
				c = color.RGBA{base.B, base.R, base.G, 255}
			}
			im.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// stored writes a picture to the image folder and returns its row to store.
func (s *seeder) stored(name string, w, h, seed int) (store.Image, error) {
	data, err := pic(w, h, seed)
	if err != nil {
		return store.Image{}, err
	}
	k, err := images.Detect(data)
	if err != nil {
		return store.Image{}, err
	}
	sv, err := s.h.imgs.Save(context.Background(), data, k.Ext)
	if err != nil {
		return store.Image{}, err
	}
	return store.Image{File: sv.Name, Name: name, ContentType: k.ContentType, Size: sv.Size, Width: k.Width, Height: k.Height, SHA256: sv.SHA256}, nil
}
