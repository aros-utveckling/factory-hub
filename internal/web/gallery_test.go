package web

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
)

type galleryShot struct {
	name  string
	data  []byte
	cap   string
	by    string // "the human" or "a worker"
	place string // a text the place link must have
}

var figureRE = regexp.MustCompile(`(?s)<figure class="gallery__item">.*?</figure>`)
var fullRE = regexp.MustCompile(`<a class="gallery__pic" href="([^"]+)"`)
var placeRE = regexp.MustCompile(`<li><a href="([^"]+)">([^<]+)</a>`)

// galleryFigures reads the figures of a Gallery page.
func galleryFigures(t *testing.T, body string) []string {
	t.Helper()
	return figureRE.FindAllString(mainOf(t, body), -1)
}

// fillGallery puts one image of each kind in the project, one minute apart.
func fillGallery(t *testing.T, s planSetup) []galleryShot {
	t.Helper()
	var out []galleryShot
	tick := func() { s.clk.Advance(time.Minute) }
	sid := s.openSession(s.pid, s.wid)

	msg := pngBytes(t, 6, 6, 101)
	if w := s.postImages(sid, "look", []upFile{{"m.png", msg}}, false); w.Code != http.StatusSeeOther {
		t.Fatalf("send %d %s", w.Code, w.Body.String())
	}
	out = append(out, galleryShot{"message", msg, "", "the human", "Session " + itoa(sid)})
	tick()

	rep := pngBytes(t, 7, 7, 102)
	c := s.mustClaim(s.wk)
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "s", Reply: "Here",
		Images: []fakeworker.ReportImage{fakeworker.NewReportImage("r.png", "A worker idea", rep)}})
	out = append(out, galleryShot{"reply", rep, "A worker idea", "a worker", "Session " + itoa(sid)})
	tick()

	s.mustPost("/sessions/"+itoa(sid)+"/close", nil)
	ref := pngBytes(t, 8, 8, 103)
	w := s.postReqForm(fmt.Sprintf("/projects/%d/requirements", s.pid), base("Gallery req", reqField{"upload_caption_0", "A reference"}), []reqFile{{"upload_file_0", "u.png", ref}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	out = append(out, galleryShot{"reference", ref, "A reference", "the human", "Gallery req"})
	tick()

	e1, rc := s.reviewClaim()
	after, before := pngBytes(t, 30, 10, 104), pngBytes(t, 30, 12, 105)
	aID, bID := s.upload(rc.RunID, "a.png", after), s.upload(rc.RunID, "b.png", before)
	r := fullReview().FullParts("reqs/a.md", "reqs/b.md")
	r.NoScreenshots = ""
	r.Screenshots = []fakeworker.Screenshot{{Caption: "Task list", Size: "computer", Image: aID, Before: bID}}
	s.accepted(rc, r)
	out = append(out, galleryShot{"screenshot", after, "Task list", "a worker", "E" + itoa(s.epic(e1.ID).Number)},
		galleryShot{"before", before, "Task list", "a worker", "E" + itoa(s.epic(e1.ID).Number)})
	tick()

	dg := pngBytes(t, 9, 9, 106)
	e2 := s.epicWithDiagram("Diagram epic", dg)
	out = append(out, galleryShot{"diagram", dg, "A diagram", "a worker", "Diagram epic"})
	tick()

	fb := pngBytes(t, 10, 10, 107)
	if w := s.postSendBack(e2.ID, "mark-up", []upFile{{"f.png", fb}}); w.Code != http.StatusSeeOther {
		t.Fatalf("send back %d %s", w.Code, w.Body.String())
	}
	out = append(out, galleryShot{"feedback", fb, "", "the human", "Diagram epic"})
	tick()
	return out
}

func TestGalleryPage(t *testing.T) {
	t.Run("T124: all kinds of images with their origin", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		shots := fillGallery(t, s)
		s.choose(itoa(s.pid), "gallery")
		w := s.get("/gallery")
		if w.Code != 200 {
			t.Fatalf("GET /gallery = %d", w.Code)
		}
		figs := galleryFigures(t, w.Body.String())
		if len(figs) != len(shots) {
			t.Fatalf("%d figures, want %d", len(figs), len(shots))
		}
		for i, sh := range shots {
			f := figs[len(shots)-1-i] // newest first
			full := fullRE.FindStringSubmatch(f)
			if full == nil {
				t.Fatalf("%s: no full-size link in %s", sh.name, f)
			}
			if g := s.get(full[1]); g.Code != 200 || !bytes.Equal(g.Body.Bytes(), sh.data) {
				t.Errorf("%s: full size %s gives %d", sh.name, full[1], g.Code)
			}
			if !strings.Contains(f, "added by "+sh.by) || !regexp.MustCompile(`\d{4}-\d\d-\d\d \d\d:\d\d`).MatchString(f) {
				t.Errorf("%s: who or time missing: %s", sh.name, f)
			}
			if sh.cap != "" && !strings.Contains(f, sh.cap) {
				t.Errorf("%s: caption missing", sh.name)
			}
			if sh.cap == "" && strings.Contains(f, "gallery__caption") {
				t.Errorf("%s: unexpected caption", sh.name)
			}
			pl := placeRE.FindStringSubmatch(f)
			if pl == nil || !strings.Contains(pl[2], sh.place) {
				t.Errorf("%s: place link %v, want %q", sh.name, pl, sh.place)
				continue
			}
			if pg := s.get(pl[1]); pg.Code != 200 || !strings.Contains(pg.Body.String(), full[1]) {
				t.Errorf("%s: place %s (%d) does not hold %s", sh.name, pl[1], pg.Code, full[1])
			}
		}
	})

	t.Run("T125: the gallery follows the project dropdown", func(t *testing.T) {
		s := newTwoProjects(t)
		s.choose(itoa(s.a.pid), "gallery")
		page := mainOf(t, s.get("/gallery").Body.String())
		if n := len(figureRE.FindAllString(page, -1)); n != 1 || !strings.Contains(page, "/sessions/"+itoa(s.a.sessionID)) || strings.Contains(page, "/sessions/"+itoa(s.b.sessionID)+"\"") {
			t.Errorf("first project: %d figures: %s", n, page)
		}
		s.choose("all", "gallery")
		page = mainOf(t, s.get("/gallery").Body.String())
		if n := len(figureRE.FindAllString(page, -1)); n != 2 {
			t.Errorf("all projects: %d figures", n)
		}
		mustContain(t, "all projects", page, s.a.name, s.b.name, "/sessions/"+itoa(s.a.sessionID), "/sessions/"+itoa(s.b.sessionID))
		// Switching project on the page stays on Gallery, also on a later page.
		for _, from := range []string{"gallery"} {
			w := s.post("/choice", url.Values{"project": {itoa(s.b.pid)}, "page": {from}})
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/gallery" {
				t.Errorf("switch led to %d %q", w.Code, w.Header().Get("Location"))
			}
		}
	})

	t.Run("T126: an empty gallery", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		for _, c := range []string{itoa(s.pid), "all"} {
			s.choose(c, "gallery")
			w := s.get("/gallery")
			if w.Code != 200 || !strings.Contains(mainOf(t, w.Body.String()), "There are no images yet.") {
				t.Errorf("choice %s: %d", c, w.Code)
			}
		}
	})
}

func TestGalleryOneImageTwoPlaces(t *testing.T) {
	s := newPicSetup(t)
	si := s.sessionImage(5)
	n := s.create(base("Two places", reqField{"session_image", itoa(si.ID)}, reqField{fmt.Sprintf("session_caption_%d", si.ID), "shared"}), nil)
	s.choose(itoa(s.pid), "gallery")
	figs := galleryFigures(t, s.get("/gallery").Body.String())
	if len(figs) != 1 {
		t.Fatalf("%d figures", len(figs))
	}
	mustContain(t, "figure", figs[0], fmt.Sprintf(`href="/sessions/%d"`, s.sid), fmt.Sprintf(`href="/projects/%d/requirements/%d"`, s.pid, n), "shared")
}

func TestGalleryPaging(t *testing.T) {
	s := newImageSetup(t)
	s.srv.galleryPageSize = 5
	const total = 13
	for i := 0; i < total; i++ {
		if w := s.postImages(s.sid, "m", []upFile{{"x.png", pngBytes(t, 5, 5, 300+i)}}, false); w.Code != http.StatusSeeOther {
			t.Fatalf("send %d", w.Code)
		}
		s.clk.Advance(time.Second)
	}
	s.choose(itoa(s.pid), "gallery")
	seen := map[string]bool{}
	path := "/gallery"
	pages := 0
	for path != "" {
		pages++
		body := s.get(path).Body.String()
		figs := galleryFigures(t, body)
		if len(figs) > 5 || len(figs) == 0 {
			t.Fatalf("%s: %d figures", path, len(figs))
		}
		for _, f := range figs {
			if !strings.Contains(f, `loading="lazy"`) || !regexp.MustCompile(`width="\d+" height="\d+"`).MatchString(f) {
				t.Errorf("img not lazy or sized: %s", f)
			}
			u := fullRE.FindStringSubmatch(f)[1]
			if seen[u] {
				t.Errorf("%s shown twice", u)
			}
			seen[u] = true
		}
		if pages > 1 && !strings.Contains(body, `href="/gallery">Newest images`) {
			t.Errorf("%s: no link to the newest", path)
		}
		path = ""
		if m := regexp.MustCompile(`href="(/gallery\?before=\d+)">Older images`).FindStringSubmatch(body); m != nil {
			path = m[1]
		}
	}
	if len(seen) != total || pages != 3 {
		t.Errorf("%d images on %d pages", len(seen), pages)
	}
	// A bad before gives the first page.
	for _, q := range []string{"?before=x", "?before=999999", "?before=-3"} {
		if n := len(galleryFigures(t, s.get("/gallery"+q).Body.String())); n != 5 {
			t.Errorf("%s: %d figures", q, n)
		}
	}
}

func TestGalleryMissingFolder(t *testing.T) {
	s := newImageSetup(t)
	s.postImages(s.sid, "m", []upFile{{"x.png", pngBytes(t, 5, 5, 400)}, {"y.png", pngBytes(t, 5, 5, 401)}}, false)
	s.choose(itoa(s.pid), "gallery")
	if err := os.Rename(s.dir, s.dir+".away"); err != nil {
		t.Fatal(err)
	}
	w := s.get("/gallery")
	figs := galleryFigures(t, w.Body.String())
	if w.Code != 200 || len(figs) != 2 {
		t.Fatalf("%d, %d figures", w.Code, len(figs))
	}
	for _, f := range figs {
		mustContain(t, "figure", f, "This image is not available right now", "(the image may be unavailable)")
		if g := s.get(fullRE.FindStringSubmatch(f)[1]); g.Code != http.StatusServiceUnavailable {
			t.Errorf("image gives %d", g.Code)
		}
	}
}

func TestGalleryNoDeleteAndSignIn(t *testing.T) {
	s := newPlanSetup(t, 0)
	fillGallery(t, s)
	s.choose("all", "gallery")
	body := s.get("/gallery").Body.String()
	if m := deleteWords.FindString(body); m != "" {
		t.Errorf("gallery offers to delete: %q", m)
	}
	if strings.Contains(strings.ToLower(mainOf(t, body)), "<form") {
		t.Error("gallery has a form")
	}
	s.cookie = nil
	w := s.get("/gallery")
	if w.Code < 300 || w.Code > 399 || !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("signed out: %d %q", w.Code, w.Header().Get("Location"))
	}
}
