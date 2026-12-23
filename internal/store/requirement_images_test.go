package store

import (
	"errors"
	"strings"
	"testing"
)

func picReq(title string, pics *[]PictureInput) RequirementInput {
	return RequirementInput{Title: title, Text: "text", Priority: 3, Pictures: pics,
		Tests: []TestInput{{Title: "t", How: "h", Expected: "e", Kind: "automatic"}}}
}

func pl(ps ...PictureInput) *[]PictureInput { return &ps }

// sessionImages sends a message with n images and returns their IDs.
func sessionImages(t *testing.T, x imgSetup, n int) []int64 {
	t.Helper()
	var imgs []Image
	for i := 0; i < n; i++ {
		imgs = append(imgs, img(strings.Repeat("f", i+1)+".png"))
	}
	if _, err := x.s.SendMessageImages(x.ss, "u", "m", imgs); err != nil {
		t.Fatal(err)
	}
	ms, _ := x.s.Messages(x.ss)
	var ids []int64
	for _, im := range ms[len(ms)-1].Images {
		ids = append(ids, im.ID)
	}
	return ids
}

func picIDs(v Version) []int64 {
	var out []int64
	for _, p := range v.Pictures {
		out = append(out, p.ID)
	}
	return out
}

func sameIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestRequirementPicturesLifecycle(t *testing.T) {
	x := newImgSetup(t)
	ids := sessionImages(t, x, 3)
	up := img("up.png")
	n, err := x.s.SaveDraft(x.pid, picReq("r", pl(PictureInput{Image: ids[1], Caption: " first "}, PictureInput{Upload: &up}, PictureInput{Image: ids[0]})), "user:1")
	if err != nil {
		t.Fatal(err)
	}
	r, _ := x.s.Requirement(x.pid, n)
	ps := r.Draft.Pictures
	if len(ps) != 3 || ps[0].ID != ids[1] || ps[0].Caption != "first" || ps[1].File != "up.png" || ps[1].Caption != "" || ps[2].ID != ids[0] {
		t.Fatalf("%+v", ps)
	}
	// Edited in place with the pictures left out: kept.
	if _, err := x.s.SaveDraft(x.pid, RequirementInput{Number: n, Title: "r2", Text: "t", Priority: 3, Tests: picReq("", nil).Tests}, "user:1"); err != nil {
		t.Fatal(err)
	}
	r, _ = x.s.Requirement(x.pid, n)
	if len(r.Draft.Pictures) != 3 || r.Draft.Pictures[0].Caption != "first" {
		t.Fatalf("in place: %+v", r.Draft.Pictures)
	}
	if err := x.s.ApproveDraft(x.pid, n, "user:1"); err != nil {
		t.Fatal(err)
	}
	old := picIDs(*r.Draft)
	// A text-only edit of the approved version makes a draft with the same pictures.
	if _, err := x.s.SaveDraft(x.pid, RequirementInput{Number: n, Title: "r3", Text: "t", Priority: 3, Tests: picReq("", nil).Tests}, "user:1"); err != nil {
		t.Fatal(err)
	}
	r, _ = x.s.Requirement(x.pid, n)
	if !sameIDs(picIDs(*r.Draft), old) || r.Draft.Pictures[0].Caption != "first" {
		t.Fatalf("new draft: %+v", r.Draft.Pictures)
	}
	// Empty list: the draft has none, the approved version keeps its own.
	before := count(t, x.s, "images")
	in := picReq("r3", pl())
	in.Number = n
	if _, err := x.s.SaveDraft(x.pid, in, "user:1"); err != nil {
		t.Fatal(err)
	}
	r, _ = x.s.Requirement(x.pid, n)
	if len(r.Draft.Pictures) != 0 || !sameIDs(picIDs(*r.Approved), old) {
		t.Fatalf("draft %+v approved %+v", r.Draft.Pictures, r.Approved.Pictures)
	}
	if got := count(t, x.s, "images"); got < before {
		t.Fatalf("images went from %d to %d", before, got)
	}
	if err := x.s.ApproveDraft(x.pid, n, "user:1"); err != nil {
		t.Fatal(err)
	}
	r, _ = x.s.Requirement(x.pid, n)
	if len(r.Approved.Pictures) != 0 || len(r.Versions) != 2 || !sameIDs(picIDs(r.Versions[1]), old) {
		t.Fatalf("%+v", r.Versions)
	}
	// RequirementImage finds a picture on any version, not another image.
	if _, err := x.s.RequirementImage(x.pid, n, ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := x.s.RequirementImage(x.pid, n, ids[2]); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	// A picture of an earlier version may be used again.
	in.Pictures = pl(PictureInput{Image: ids[0]})
	if _, err := x.s.SaveDraft(x.pid, in, "user:1"); err != nil {
		t.Fatal(err)
	}
}

func TestRequirementPicturesRefused(t *testing.T) {
	x := newImgSetup(t)
	ids := sessionImages(t, x, 12)
	var many []PictureInput
	for _, id := range ids[:11] {
		many = append(many, PictureInput{Image: id})
	}
	cases := map[string]struct {
		pics *[]PictureInput
		want string
	}{
		"eleven":  {&many, "at most 10"},
		"twice":   {pl(PictureInput{Image: ids[0]}, PictureInput{Image: ids[0]}), "given twice"},
		"newline": {pl(PictureInput{Image: ids[0], Caption: "a\nb"}), "one line"},
		"long":    {pl(PictureInput{Image: ids[0], Caption: strings.Repeat("x", 201)}), "longer than 200"},
		"unknown": {pl(PictureInput{Image: 9999}), "image 9999 is not from one of this project's sessions"},
	}
	for name, c := range cases {
		_, err := x.s.SaveDraft(x.pid, picReq("r", c.pics), "user:1")
		var ve *ValidationError
		if !errors.As(err, &ve) || !strings.Contains(strings.Join(ve.Problems, "|"), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := count(t, x.s, "requirements"); n != 0 {
		t.Errorf("%d requirements saved", n)
	}
	ok := strings.Repeat("x", 200)
	if _, err := x.s.SaveDraft(x.pid, picReq("r", pl(PictureInput{Image: ids[0], Caption: ok})), "user:1"); err != nil {
		t.Error(err)
	}
}

func TestRequirementPicturesOtherProject(t *testing.T) {
	x := newImgSetup(t)
	pid2, _ := x.s.CreateProject(Project{Name: "q", RepoURL: "https://example.com/q.git", BaseBranch: "main", TestApproach: "go test"})
	w2, _, _ := x.s.CreateWorker("w2")
	x.s.DB().Exec(`INSERT INTO worker_projects(worker_id, project_id) VALUES (?, ?)`, w2, pid2)
	ss2, err := x.s.OpenSession(pid2, w2)
	if err != nil {
		t.Fatal(err)
	}
	x.s.SendMessageImages(ss2, "u", "other", []Image{img("o.png")})
	ms2, _ := x.s.Messages(ss2)
	foreign := ms2[0].Images[0].ID
	_, err = x.s.SaveDraft(x.pid, picReq("r", pl(PictureInput{Image: foreign})), "user:1")
	var ve *ValidationError
	if !errors.As(err, &ve) || !strings.Contains(ve.Problems[0], "not from one of this project's sessions") {
		t.Fatal(err)
	}
	// Any session of the own project is fine.
	own := sessionImages(t, x, 1)
	if _, err := x.s.SaveDraft(x.pid, picReq("r", pl(PictureInput{Image: own[0]})), "user:1"); err != nil {
		t.Fatal(err)
	}
	// The list groups by session, newest first.
	l, err := x.s.ProjectSessionImages(x.pid)
	if err != nil || len(l) != 1 || l[0].SessionID != x.ss || len(l[0].Images) != 1 {
		t.Fatalf("%+v %v", l, err)
	}
}

func TestRequirementPicturesWriteReport(t *testing.T) {
	x := newImgSetup(t)
	own := sessionImages(t, x, 2)
	pid2, _ := x.s.CreateProject(Project{Name: "q", RepoURL: "https://example.com/q.git", BaseBranch: "main", TestApproach: "go test"})
	w2, _, _ := x.s.CreateWorker("w2")
	x.s.DB().Exec(`INSERT INTO worker_projects(worker_id, project_id) VALUES (?, ?)`, w2, pid2)
	ss2, _ := x.s.OpenSession(pid2, w2)
	x.s.SendMessageImages(ss2, "u", "other", []Image{img("o.png")})
	ms2, _ := x.s.Messages(ss2)
	foreign := ms2[0].Images[0].ID

	// An image in the own project but another session.
	x.s.CloseSession(x.ss, "user:1")
	ss3, err := x.s.OpenSession(x.pid, x.wid)
	if err != nil {
		t.Fatal(err)
	}
	x.s.SendMessageImages(ss3, "u", "third", []Image{img("t.png")})
	c, err := x.s.Claim(x.wid, x.token, ClaimRequest{Kinds: []string{KindWrite}})
	if err != nil || c == nil || c.Write == nil {
		t.Fatalf("claim: %+v %v", c, err)
	}
	run := c.Run.ID
	for name, id := range map[string]int64{"project": foreign, "session": own[0]} {
		_, err := x.s.SubmitReport(x.wid, run, Report{Outcome: OutcomeSuccess, Summary: "s", Reply: "r",
			Drafts: []RequirementInput{picReq("r", pl(PictureInput{Image: id}))}})
		var ve *ValidationError
		if !errors.As(err, &ve) || !strings.Contains(ve.Problems[0], "draft 1: image") || !strings.Contains(ve.Problems[0], "is not an image of this session") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if count(t, x.s, "requirements") != 0 {
		t.Fatal("a draft was stored")
	}
	if task, _ := x.s.Task(c.Task.ID); task.State != TaskRunning {
		t.Fatalf("state %s", task.State)
	}
	ms3, _ := x.s.Messages(ss3)
	if len(ms3) != 1 {
		t.Fatalf("a reply was stored: %d messages", len(ms3))
	}
	mine := ms3[0].Images[0].ID
	if _, err := x.s.SubmitReport(x.wid, run, Report{Outcome: OutcomeSuccess, Summary: "s", Reply: "r",
		Drafts: []RequirementInput{picReq("r", pl(PictureInput{Image: mine, Caption: "c"}))}}); err != nil {
		t.Fatal(err)
	}
	r, _ := x.s.Requirement(x.pid, 1)
	if len(r.Draft.Pictures) != 1 || r.Draft.Pictures[0].ID != mine {
		t.Fatalf("%+v", r.Draft)
	}
}

func TestMigration0016KeepsData(t *testing.T) {
	x := newImgSetup(t)
	ids := sessionImages(t, x, 1)
	// A requirement saved before pictures existed has no links.
	n, err := x.s.SaveDraft(x.pid, picReq("r", nil), "user:1")
	if err != nil {
		t.Fatal(err)
	}
	if c := count(t, x.s, "requirement_images"); c != 0 {
		t.Fatalf("%d links", c)
	}
	r, _ := x.s.Requirement(x.pid, n)
	if r.Draft == nil || len(r.Draft.Pictures) != 0 || len(r.Draft.Tests) != 1 {
		t.Fatalf("%+v", r)
	}
	if _, err := x.s.DB().Exec(`INSERT INTO requirement_images(version_id, image_id, position) VALUES (?, ?, 1)`, r.Draft.ID, ids[0]); err != nil {
		t.Fatal(err)
	}
	r, _ = x.s.Requirement(x.pid, n)
	if len(r.Draft.Pictures) != 1 || r.Draft.Pictures[0].Caption != "" {
		t.Fatalf("%+v", r.Draft.Pictures)
	}
	if count(t, x.s, "images") != 1 {
		t.Fatal("images changed")
	}
}
