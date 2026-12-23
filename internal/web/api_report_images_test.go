package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// replyWith claims the session's write task and returns the run.
func (s apiImageSetup) claimWrite() int64 {
	s.postImages(s.sid, "hello", nil, false)
	return s.mustClaim(s.wk).RunID
}

func (s apiImageSetup) report(run int64, imgs ...fakeworker.ReportImage) (fakeworker.Response, error) {
	return s.wk.Report(run, fakeworker.Report{Outcome: "success", Summary: "s", Reply: "Here you go", Images: imgs})
}

func (s apiImageSetup) workerMessages() []store.Message {
	var out []store.Message
	for _, m := range s.messages() {
		if m.Author == "worker" {
			out = append(out, m)
		}
	}
	return out
}

func (s apiImageSetup) imageRows() int {
	var n int
	s.st.DB().QueryRow(`SELECT COUNT(*) FROM images`).Scan(&n)
	return n
}

func TestReportImages(t *testing.T) {
	good := func(t *testing.T, seed int) []byte { return pngBytes(t, 6, 5, seed) }

	t.Run("two images with captions are accepted and shown", func(t *testing.T) {
		s := newAPIImageSetup(t)
		run := s.claimWrite()
		a, b := good(t, 1), good(t, 2)
		r, err := s.report(run, fakeworker.NewReportImage("a.png", "First idea", a), fakeworker.NewReportImage("", "Second idea", b))
		if err != nil || r.Status != 200 {
			t.Fatal(r.Status, string(r.Body), err)
		}
		ms := s.workerMessages()
		if len(ms) != 1 || len(ms[0].Images) != 2 || ms[0].Images[0].Caption != "First idea" || ms[0].Images[1].Name != "image" {
			t.Fatalf("messages: %+v", ms)
		}
		page := s.get("/sessions/" + itoa(s.sid)).Body.String()
		live := s.get("/sessions/" + itoa(s.sid) + "/live").Body.String()
		for _, body := range []string{page, live} {
			for _, want := range []string{"First idea", "Second idea", "Here you go", s.imageURL(ms[0].Images[0]), s.imageURL(ms[0].Images[1])} {
				if !strings.Contains(body, want) {
					t.Fatalf("missing %q", want)
				}
			}
			if !strings.Contains(body, "<figcaption>First idea</figcaption>") {
				t.Fatal("no figcaption")
			}
		}
		for i, want := range [][]byte{a, b} {
			if w := s.get(s.imageURL(ms[0].Images[i])); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), want) {
				t.Fatalf("image %d: %d", i, w.Code)
			}
		}
	})

	t.Run("each bad report is refused, keeps nothing, and a good one then works", func(t *testing.T) {
		big := append(good(t, 3), make([]byte, 10<<20)...)
		var eleven []fakeworker.ReportImage
		for i := 0; i < 11; i++ {
			eleven = append(eleven, fakeworker.NewReportImage("x.png", "cap", good(t, i)))
		}
		cases := []struct {
			name string
			imgs []fakeworker.ReportImage
			want string
		}{
			{"not an image", []fakeworker.ReportImage{fakeworker.NewReportImage("a.png", "ok", good(t, 1)), fakeworker.NewReportImage("b.txt", "Notes", []byte("hello"))}, "image 2 (Notes)"},
			{"too big", []fakeworker.ReportImage{fakeworker.NewReportImage("a.png", "Huge", big)}, "bigger than 10 MB"},
			{"no caption", []fakeworker.ReportImage{fakeworker.NewReportImage("a.png", "", good(t, 1))}, "image 1: the caption is required"},
			{"multi-line caption", []fakeworker.ReportImage{fakeworker.NewReportImage("a.png", "a\nb", good(t, 1))}, "one line"},
			{"long caption", []fakeworker.ReportImage{fakeworker.NewReportImage("a.png", strings.Repeat("x", 201), good(t, 1))}, "200 characters"},
			{"eleven", eleven, "10 images at most"},
			{"bad base64", []fakeworker.ReportImage{{Caption: "c", Data: "***"}}, "base64"},
		}
		s := newAPIImageSetup(t)
		run := s.claimWrite()
		for _, c := range cases {
			r, err := s.report(run, c.imgs...)
			if err != nil || r.Status != 400 || !strings.Contains(string(r.Body), c.want) {
				t.Fatalf("%s: %d %s", c.name, r.Status, r.Body)
			}
			if len(s.workerMessages()) != 0 || s.imageRows() != 0 || len(s.files()) != 0 {
				t.Fatalf("%s: something was kept", c.name)
			}
		}
		if r, _ := s.report(run, fakeworker.NewReportImage("a.png", "Fine", good(t, 1))); r.Status != 200 {
			t.Fatal(r.Status, string(r.Body))
		}
	})

	t.Run("good images with a bad draft leave no file", func(t *testing.T) {
		s := newAPIImageSetup(t)
		run := s.claimWrite()
		r, _ := s.wk.Report(run, fakeworker.Report{Outcome: "success", Summary: "s", Reply: "r",
			Drafts: []fakeworker.Draft{{}}, Images: []fakeworker.ReportImage{fakeworker.NewReportImage("a.png", "c", good(t, 1))}})
		if r.Status != 400 || len(s.files()) != 0 || s.imageRows() != 0 {
			t.Fatal(r.Status, string(r.Body), s.files())
		}
	})

	t.Run("the same report twice gives the same answer and no extra files", func(t *testing.T) {
		s := newAPIImageSetup(t)
		run := s.claimWrite()
		im := fakeworker.NewReportImage("a.png", "c", good(t, 1))
		r1, _ := s.report(run, im)
		r2, _ := s.report(run, im)
		if r1.Status != 200 || r2.Status != 200 || !bytes.Equal(r1.Body, r2.Body) {
			t.Fatal(r1.Status, r2.Status, string(r2.Body))
		}
		if len(s.workerMessages()) != 1 || len(s.files()) != 1 {
			t.Fatal(len(s.workerMessages()), s.files())
		}
		other, _ := s.report(run, fakeworker.NewReportImage("a.png", "different", good(t, 1)))
		if other.Status != 409 || len(s.files()) != 1 {
			t.Fatal(other.Status, s.files())
		}
	})

	t.Run("an expired or foreign run saves no file", func(t *testing.T) {
		s := newAPIImageSetup(t)
		run := s.claimWrite()
		pid2 := s.project("q")
		_, wk2 := s.worker("V", pid2)
		r, _ := wk2.Report(run, fakeworker.Report{Outcome: "success", Summary: "s", Reply: "r",
			Images: []fakeworker.ReportImage{fakeworker.NewReportImage("a.png", "c", good(t, 1))}})
		if r.Status != 403 || len(s.files()) != 0 {
			t.Fatal(r.Status, s.files())
		}
		s.clk.Advance(24 * time.Hour)
		r, _ = s.report(run, fakeworker.NewReportImage("a.png", "c", good(t, 1)))
		if r.Status != 409 || len(s.files()) != 0 || s.imageRows() != 0 {
			t.Fatal(r.Status, string(r.Body), s.files())
		}
	})

	t.Run("image folder away gives 503 and the same report works when it is back", func(t *testing.T) {
		s := newAPIImageSetup(t)
		run := s.claimWrite()
		marker := filepath.Join(s.dir, ".factory-hub-images")
		saved, _ := os.ReadFile(marker)
		os.Remove(marker)
		im := fakeworker.NewReportImage("a.png", "c", good(t, 1))
		r, _ := s.report(run, im)
		if r.Status != 503 || r.Err().Error != "image_unavailable" || len(s.workerMessages()) != 0 {
			t.Fatal(r.Status, string(r.Body))
		}
		os.WriteFile(marker, saved, 0o644)
		if r, _ = s.report(run, im); r.Status != 200 {
			t.Fatal(r.Status, string(r.Body))
		}
	})

	t.Run("images on a failure report are refused", func(t *testing.T) {
		s := newAPIImageSetup(t)
		run := s.claimWrite()
		r, _ := s.wk.Report(run, fakeworker.Report{Outcome: "failure", Summary: "s",
			Images: []fakeworker.ReportImage{fakeworker.NewReportImage("a.png", "c", good(t, 1))}})
		if r.Status != 400 || !strings.Contains(string(r.Body), "successful write report") || len(s.files()) != 0 {
			t.Fatal(r.Status, string(r.Body))
		}
	})

	t.Run("the next claim lists the reply's images with captions and they can be fetched", func(t *testing.T) {
		s := newAPIImageSetup(t)
		run := s.claimWrite()
		a := good(t, 1)
		if r, _ := s.report(run, fakeworker.NewReportImage("a.png", "Mockup", a)); r.Status != 200 {
			t.Fatal(r.Status, string(r.Body))
		}
		s.postImages(s.sid, "more", nil, false)
		claim := s.mustClaim(s.wk)
		var found bool
		for _, m := range claim.Write.Messages {
			for _, im := range m.Images {
				found = true
				if im.Caption != "Mockup" {
					t.Fatalf("caption %q", im.Caption)
				}
				r, _ := s.wk.FetchImage(claim.RunID, im.ID)
				if r.Status != 200 || !bytes.Equal(r.Body, a) {
					t.Fatal(r.Status)
				}
			}
		}
		if !found {
			t.Fatal("no image in claim")
		}
		raw, _ := json.Marshal(claim.Write.Messages)
		_ = raw
	})

	t.Run("a body over the limit is refused with the reason", func(t *testing.T) {
		s := newAPIImageSetup(t)
		run := s.claimWrite()
		huge := fakeworker.ReportImage{Caption: "c", Data: strings.Repeat("A", 161<<20)}
		r, _ := s.report(run, huge)
		if r.Status != http.StatusBadRequest || !strings.Contains(string(r.Body), "bigger than") {
			t.Fatal(r.Status, string(r.Body))
		}
	})
}
