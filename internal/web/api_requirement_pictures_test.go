package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// picReq adds a requirement with one uploaded picture through the form,
// approves it, and returns its number.
func (s planSetup) picReq(pid int64, title, caption string, data []byte) int64 {
	s.t.Helper()
	w := s.postReqForm(fmt.Sprintf("/projects/%d/requirements", pid), base(title, reqField{"upload_caption_0", caption}),
		[]reqFile{{"upload_file_0", "p.png", data}})
	if w.Code != http.StatusSeeOther {
		s.t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	rs, _ := s.st.Requirements(pid)
	n := rs[len(rs)-1].Number
	s.mustPost(fmt.Sprintf("/projects/%d/requirements/%d/approve", pid, n), nil)
	return n
}

func (s planSetup) reqOf(pid, n int64) store.Requirement {
	s.t.Helper()
	r, err := s.st.Requirement(pid, n)
	if err != nil {
		s.t.Fatal(err)
	}
	return r
}

type seenPicture struct {
	ID      int64  `json:"id"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Caption string `json:"caption"`
}

// claimPictures lists the pictures of every requirement version in a claim
// part, whatever its place in the part.
func claimPictures(t *testing.T, raw json.RawMessage) []seenPicture {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	var out []seenPicture
	var walk func(any)
	walk = func(x any) {
		switch x := x.(type) {
		case map[string]any:
			if ps, ok := x["pictures"].([]any); ok {
				for _, p := range ps {
					b, _ := json.Marshal(p)
					var sp seenPicture
					json.Unmarshal(b, &sp)
					out = append(out, sp)
				}
			}
			for _, y := range x {
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	walk(v)
	return out
}

func (s planSetup) wantOnly(c *fakeworker.Claim, raw json.RawMessage, want store.Image, data []byte, caption string) {
	s.t.Helper()
	ps := claimPictures(s.t, raw)
	if len(ps) != 1 || ps[0].ID != want.ID || ps[0].Caption != caption || ps[0].Size != want.Size || ps[0].SHA256 != want.SHA256 {
		s.t.Fatalf("%s claim pictures: %+v, want only image %d", c.Kind, ps, want.ID)
	}
	r, err := s.wk.FetchImage(c.RunID, want.ID)
	if err != nil || r.Status != 200 || !bytes.Equal(r.Body, data) {
		s.t.Fatalf("%s fetch: %d %v", c.Kind, r.Status, err)
	}
}

func TestRequirementPicturesInClaims(t *testing.T) {
	s := newPlanSetup(t, 0)
	oldData, newData := pngBytes(t, 8, 8, 1), pngBytes(t, 9, 9, 2)
	n := s.picReq(s.pid, "Pic", "old caption", oldData)
	oldPic := s.reqOf(s.pid, n).Approved.Pictures[0]

	// another project's picture, to be refused everywhere
	pid2 := s.project("other")
	n2 := s.picReq(pid2, "Foreign", "foreign", pngBytes(t, 7, 7, 3))
	foreign := s.reqOf(pid2, n2).Approved.Pictures[0]

	// the plan claim, before there is a newer draft
	s.startPlan(n)
	pc := s.claim("plan")
	s.wantOnly(pc, pc.Plan, oldPic, oldData, "old caption")
	if r, _ := s.wk.FetchImage(pc.RunID, foreign.ID); r.Status != http.StatusNotFound {
		t.Fatalf("foreign picture in a plan run: %d", r.Status)
	}
	s.accepted(pc, fakeworker.Report{Outcome: "success", Summary: "planned", Epics: []fakeworker.Epic{epicFor("Pic epic", n)}})
	e := s.epics()[0]
	s.mustPost("/epics/"+itoa(e.ID)+"/approve", nil)

	// a newer draft with another picture
	id := oldPic.ID
	w := s.postReqForm(fmt.Sprintf("/projects/%d/requirements/%d/edit", s.pid, n),
		base("Pic", reqField{"keep", itoa(id)}, reqField{fmt.Sprintf("keep_remove_%d", id), "1"}, reqField{"upload_caption_0", "new caption"}),
		[]reqFile{{"upload_file_0", "n.png", newData}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("edit %d %s", w.Code, w.Body.String())
	}
	r := s.reqOf(s.pid, n)
	if r.Draft == nil || len(r.Draft.Pictures) != 1 || r.Draft.Pictures[0].ID == oldPic.ID {
		t.Fatalf("draft: %+v", r.Draft)
	}
	newPic := r.Draft.Pictures[0]

	other := func(c *fakeworker.Claim) {
		t.Helper()
		if r, _ := s.wk.FetchImage(c.RunID, newPic.ID); r.Status != http.StatusNotFound {
			t.Fatalf("%s run got the draft's picture: %d", c.Kind, r.Status)
		}
		if r, _ := s.wk.FetchImage(c.RunID, foreign.ID); r.Status != http.StatusNotFound {
			t.Fatalf("%s run got another project's picture: %d", c.Kind, r.Status)
		}
	}

	sc := s.claimNew("split")
	s.wantOnly(sc, sc.Split, oldPic, oldData, "old caption")
	other(sc)
	s.accepted(sc, splitReport())
	cc := s.claimNew("check")
	s.wantOnly(cc, cc.Check, oldPic, oldData, "old caption")
	other(cc)
	s.accepted(cc, passReport())

	bc := s.claimBuild()
	s.wantOnly(bc, bc.Build, oldPic, oldData, "old caption")
	other(bc)
	w2 := s.addWorker()
	if r, _ := w2.FetchImage(bc.RunID, oldPic.ID); r.Status != http.StatusForbidden {
		t.Fatalf("another worker's fetch: %d", r.Status)
	}
	s.accepted(bc, done("c0ffee0"))
	if r, _ := s.wk.FetchImage(bc.RunID, oldPic.ID); r.Status != http.StatusConflict {
		t.Fatalf("fetch after the run ended: %d", r.Status)
	}
	s.accepted(s.claimBuild(), done("c0ffee1"))
	s.accepted(s.claimBuild(), done("c0ffee2"))

	// the newer version is approved; the epic stays linked to the old one
	s.mustPost(fmt.Sprintf("/projects/%d/requirements/%d/approve", s.pid, n), nil)
	if got := s.reqOf(s.pid, n).Approved.Pictures; len(got) != 1 || got[0].ID != newPic.ID {
		t.Fatalf("approved pictures: %+v", got)
	}
	rc := s.claimReview()
	s.wantOnly(rc, rc.Review, oldPic, oldData, "old caption")
	other(rc)
}

func (s planSetup) addWorker() *fakeworker.Worker {
	_, wk := s.worker("W2", s.pid)
	return wk
}

func TestRequirementPicturesLeftOut(t *testing.T) {
	s := newPlanSetup(t, 1)
	s.startPlan(1)
	c := s.claim("plan")
	if strings.Contains(string(c.Plan), `"pictures"`) {
		t.Fatalf("pictures key without pictures: %s", c.Plan)
	}

	// a fix claim never lists pictures
	n := s.picReq(s.pid, "Pic", "cap", pngBytes(t, 5, 5, 1))
	req := s.reqOf(s.pid, n)
	if len(req.Approved.Pictures) != 1 {
		t.Fatal("no picture")
	}
	out := claimJSON(&store.Claim{Fix: &store.FixContext{Requirements: []store.Requirement{req}}})
	b, _ := json.Marshal(out.Fix)
	if strings.Contains(string(b), `"pictures"`) {
		t.Fatalf("fix claim lists pictures: %s", b)
	}
	b, _ = json.Marshal(requirementToJSON(req))
	if !strings.Contains(string(b), `"pictures"`) {
		t.Fatalf("other claims lack pictures: %s", b)
	}
}

func TestRequirementPicturesWrite(t *testing.T) {
	s := newPlanSetup(t, 0)
	data := pngBytes(t, 8, 8, 1)
	n := s.picReq(s.pid, "Pic", "cap", data)
	pic := s.reqOf(s.pid, n).Approved.Pictures[0]
	pid2 := s.project("other")
	n2 := s.picReq(pid2, "Foreign", "foreign", pngBytes(t, 7, 7, 3))
	foreign := s.reqOf(pid2, n2).Approved.Pictures[0]

	sid := s.openSession(s.pid, s.wid)
	sessionData := pngBytes(t, 6, 6, 5)
	if w := s.postImages(sid, "see", []upFile{{"s.png", sessionData}}, false); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code, w.Body.String())
	}
	c := s.claim("write")

	// the claim lists the picture of each version, and it can be fetched
	var got []seenPicture
	for _, rq := range c.Write.Requirements {
		for _, v := range rq.Versions {
			for _, p := range v.Pictures {
				got = append(got, seenPicture{ID: p.ID, Caption: p.Caption})
			}
		}
	}
	if len(got) != 1 || got[0].ID != pic.ID || got[0].Caption != "cap" {
		t.Fatalf("write claim pictures: %+v", got)
	}
	if r, err := s.wk.FetchImage(c.RunID, pic.ID); err != nil || r.Status != 200 || !bytes.Equal(r.Body, data) {
		t.Fatalf("fetch requirement picture: %d %v", r.Status, err)
	}
	if r, _ := s.wk.FetchImage(c.RunID, foreign.ID); r.Status != http.StatusNotFound {
		t.Fatalf("another project's picture: %d", r.Status)
	}
	sessionImg := c.Write.Messages[0].Images[0]
	if r, err := s.wk.FetchImage(c.RunID, sessionImg.ID); err != nil || r.Status != 200 || !bytes.Equal(r.Body, sessionData) {
		t.Fatalf("fetch session image: %d %v", r.Status, err)
	}

	tests := c.Write.Requirements[0].Versions[0].Tests
	draft := func(pics []fakeworker.DraftPicture) fakeworker.Draft {
		d := fakeworker.Draft{Title: "From session", Text: "t", Priority: 3, Tests: []fakeworker.Test{{Title: "a", How: "b", Expected: "c", Kind: "automatic"}}}
		d.Pictures = &pics
		return d
	}
	report := func(d fakeworker.Draft) fakeworker.Report {
		return fakeworker.Report{Outcome: "success", Summary: "s", Reply: "drafted", Drafts: []fakeworker.Draft{d}}
	}
	before := len(s.reqs())

	// a foreign image: refused with 400, the image and the reason named
	r := s.refused(c, report(draft([]fakeworker.DraftPicture{{Image: foreign.ID}})))
	e := r.Err()
	if len(e.Problems) == 0 || !strings.Contains(strings.Join(e.Problems, " "), itoa(foreign.ID)) || !strings.Contains(strings.Join(e.Problems, " "), "not an image of this session") {
		t.Fatalf("problems: %+v", e)
	}
	if len(s.reqs()) != before {
		t.Fatal("a refused report made a draft")
	}

	// the corrected report works, and sent again gives the same answer
	good := report(draft([]fakeworker.DraftPicture{{Image: sessionImg.ID, Caption: "from the chat"}}))
	r1, err := s.wk.Report(c.RunID, good)
	if err != nil || r1.Status != 200 {
		t.Fatalf("corrected report: %v %v", r1, err)
	}
	rs := s.reqs()
	if len(rs) != before+1 {
		t.Fatalf("%d requirements, want %d", len(rs), before+1)
	}
	d := rs[len(rs)-1].Draft
	if d == nil || len(d.Pictures) != 1 || d.Pictures[0].ID != sessionImg.ID || d.Pictures[0].Caption != "from the chat" {
		t.Fatalf("draft: %+v", d)
	}
	r2, err := s.wk.Report(c.RunID, good)
	if err != nil || r2.Status != r1.Status || !bytes.Equal(r1.Body, r2.Body) {
		t.Fatalf("second report: %v %v, first %v", r2, err, r1)
	}
	if len(s.reqs()) != before+1 {
		t.Fatal("a second draft was made")
	}

	// a text-only report keeps the pictures and captions of the approved version
	s.send(sid, "more")
	c2 := s.claim("write")
	edit := fakeworker.Draft{Number: n, Title: "Pic edited", Text: "new text", Priority: 3}
	for _, tt := range tests {
		edit.Tests = append(edit.Tests, fakeworker.Test{Number: tt.Number, Title: tt.Title, How: tt.How, Expected: tt.Expected, Kind: tt.Kind})
	}
	s.accepted(c2, report(edit))
	rq := s.reqOf(s.pid, n)
	if rq.Draft == nil || rq.Draft.Title != "Pic edited" || len(rq.Draft.Pictures) != 1 || rq.Draft.Pictures[0].ID != pic.ID || rq.Draft.Pictures[0].Caption != "cap" {
		t.Fatalf("edited draft: %+v", rq.Draft)
	}
}

func (s planSetup) reqs() []store.Requirement {
	s.t.Helper()
	rs, err := s.st.Requirements(s.pid)
	if err != nil {
		s.t.Fatal(err)
	}
	return rs
}
