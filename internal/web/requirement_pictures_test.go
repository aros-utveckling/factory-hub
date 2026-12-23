package web

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

type reqField struct{ k, v string }
type reqFile struct {
	field, name string
	data        []byte
}

// postReqForm sends the requirement form as a browser does: the fields and
// files in the order given.
func (h *harness) postReqForm(path string, fields []reqField, files []reqFile) *httptest.ResponseRecorder {
	h.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for _, f := range fields {
		mw.WriteField(f.k, f.v)
	}
	for _, f := range files {
		fw, _ := mw.CreateFormFile(f.field, f.name)
		fw.Write(f.data)
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, path, &b)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return h.roundTrip(req)
}

func base(title string, more ...reqField) []reqField {
	return append([]reqField{{"title", title}, {"text", "the text"}, {"priority", "3"}, {"test_title", "a test"}, {"test_how", "do"}, {"test_expected", "see"}, {"test_kind", "automatic"}, {"test_number", ""}, {"pictures", "1"}}, more...)
}

type picSetup struct {
	imageSetup
	reqPath string
}

func newPicSetup(t *testing.T) picSetup {
	return picSetup{imageSetup: newImageSetup(t)}
}

// sessionImage puts an image on a message of the session.
func (s picSetup) sessionImage(seed int) store.Image {
	s.t.Helper()
	before := len(s.messages())
	if w := s.postImages(s.sid, "see", []upFile{{"s.png", pngBytes(s.t, 6, 6, seed)}}, false); w.Code != http.StatusSeeOther {
		s.t.Fatalf("send %d %s", w.Code, w.Body.String())
	}
	ms := s.messages()
	return ms[before].Images[0]
}

func (s picSetup) create(fields []reqField, files []reqFile) int64 {
	s.t.Helper()
	w := s.postReqForm(fmt.Sprintf("/projects/%d/requirements", s.pid), fields, files)
	if w.Code != http.StatusSeeOther {
		s.t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	reqs, _ := s.st.Requirements(s.pid)
	return reqs[len(reqs)-1].Number
}

func (s picSetup) req(n int64) store.Requirement {
	s.t.Helper()
	r, err := s.st.Requirement(s.pid, n)
	if err != nil {
		s.t.Fatal(err)
	}
	return r
}

func (s picSetup) path(n int64) string { return fmt.Sprintf("/projects/%d/requirements/%d", s.pid, n) }

func (s picSetup) imageRows() int {
	var n int
	if err := s.st.DB().QueryRow(`SELECT COUNT(*) FROM images`).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func TestRequirementPictures(t *testing.T) {
	t.Run("T134: upload or use a session image", func(t *testing.T) {
		s := newPicSetup(t)
		si := s.sessionImage(5)
		up := pngBytes(t, 8, 8, 9)
		n := s.create(base("Pics",
			reqField{"upload_caption_0", "my upload"},
			reqField{"session_image", itoa(si.ID)}, reqField{fmt.Sprintf("session_caption_%d", si.ID), "from session"}),
			[]reqFile{{"upload_file_0", "u.png", up}})
		page := s.get(s.path(n)).Body.String()
		pics := s.req(n).Draft.Pictures
		if len(pics) != 2 || pics[0].Caption != "from session" || pics[1].Caption != "my upload" {
			t.Fatalf("pictures: %+v", pics)
		}
		// order: session images before uploads
		for _, pc := range pics {
			u := fmt.Sprintf("%s/images/%d", s.path(n), pc.ID)
			if !strings.Contains(page, `href="`+u+`"`) || !strings.Contains(page, "<figcaption>"+pc.Caption+"</figcaption>") {
				t.Fatalf("page lacks %s", u)
			}
			w := s.get(u)
			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" {
				t.Fatalf("%s: %d %v", u, w.Code, w.Header())
			}
			if pc.Caption == "my upload" && !bytes.Equal(w.Body.Bytes(), up) {
				t.Fatal("upload bytes differ")
			}
		}
	})

	t.Run("T136: a changed picture needs approval", func(t *testing.T) {
		s := newPicSetup(t)
		oldBytes, newBytes := pngBytes(t, 8, 8, 1), pngBytes(t, 9, 9, 2)
		n := s.create(base("Changed", reqField{"upload_caption_0", "old"}), []reqFile{{"upload_file_0", "o.png", oldBytes}})
		s.mustPost(s.path(n)+"/approve", url.Values{})
		oldID := s.req(n).Approved.Pictures[0].ID
		w := s.postReqForm(s.path(n)+"/edit", base("Changed", reqField{"keep", itoa(oldID)}, reqField{fmt.Sprintf("keep_caption_%d", oldID), "old"}),
			[]reqFile{{fmt.Sprintf("keep_file_%d", oldID), "n.png", newBytes}})
		if w.Code != http.StatusSeeOther {
			t.Fatalf("edit %d %s", w.Code, w.Body.String())
		}
		r := s.req(n)
		if r.Draft == nil || len(r.Draft.Pictures) != 1 || r.Draft.Pictures[0].ID == oldID || r.Approved.Pictures[0].ID != oldID {
			t.Fatalf("approved %+v draft %+v", r.Approved, r.Draft)
		}
		newID := r.Draft.Pictures[0].ID
		page := s.get(s.path(n)).Body.String()
		if !strings.Contains(page, fmt.Sprintf("/images/%d", oldID)) || !strings.Contains(page, fmt.Sprintf("/images/%d", newID)) {
			t.Fatal("page lacks one of the pictures")
		}
		s.mustPost(s.path(n)+"/approve", url.Values{})
		r = s.req(n)
		if r.Approved.Pictures[0].ID != newID || r.Versions[0].Pictures[0].ID != oldID && r.Versions[1].Pictures[0].ID != oldID {
			t.Fatalf("after approval: %+v", r.Versions)
		}
		if w := s.get(s.path(n) + fmt.Sprintf("/images/%d", oldID)); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), oldBytes) {
			t.Fatalf("old image: %d", w.Code)
		}
		if !strings.Contains(s.get(s.path(n)).Body.String(), fmt.Sprintf("/images/%d", oldID)) {
			t.Fatal("old version lost its picture")
		}
	})
}

func TestRequirementPicturesTextOnlyAndRemove(t *testing.T) {
	s := newPicSetup(t)
	n := s.create(base("Keep", reqField{"upload_caption_0", "cap"}), []reqFile{{"upload_file_0", "o.png", pngBytes(t, 8, 8, 1)}})
	s.mustPost(s.path(n)+"/approve", url.Values{})
	id := s.req(n).Approved.Pictures[0].ID
	files, imgs := len(s.files()), s.imageRows()

	// urlencoded post, no picture fields: pictures kept
	s.mustPost(s.path(n)+"/edit", url.Values{"title": {"Keep 2"}, "text": {"t"}, "priority": {"3"}, "test_title": {"a test"}, "test_how": {"do"}, "test_expected": {"see"}, "test_kind": {"automatic"}})
	if d := s.req(n).Draft; d == nil || len(d.Pictures) != 1 || d.Pictures[0].ID != id || d.Pictures[0].Caption != "cap" {
		t.Fatalf("urlencoded edit: %+v", d)
	}
	// the form with a changed caption on a draft stays one draft
	s.mustPost(s.path(n)+"/approve", url.Values{})
	w := s.postReqForm(s.path(n)+"/edit", base("Keep 2", reqField{"keep", itoa(id)}, reqField{fmt.Sprintf("keep_caption_%d", id), "new cap"}), nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	r := s.req(n)
	if r.Draft == nil || r.Draft.Pictures[0].Caption != "new cap" || r.Approved.Pictures[0].Caption != "cap" {
		t.Fatalf("caption change: %+v", r)
	}
	// remove
	s.postReqForm(s.path(n)+"/edit", base("Keep 2", reqField{"keep", itoa(id)}, reqField{fmt.Sprintf("keep_remove_%d", id), "1"}), nil)
	if r := s.req(n); len(r.Draft.Pictures) != 0 || len(r.Approved.Pictures) != 1 {
		t.Fatalf("remove: %+v", r)
	}
	if len(s.files()) != files || s.imageRows() != imgs {
		t.Fatal("removing a picture deleted the image")
	}
	if w := s.get(s.path(n) + fmt.Sprintf("/images/%d", id)); w.Code != http.StatusOK {
		t.Fatalf("image gone: %d", w.Code)
	}
}

func TestRequirementPicturesRefused(t *testing.T) {
	s := newPicSetup(t)
	good := pngBytes(t, 5, 5, 3)
	big := append(pngBytes(t, 4, 4, 1), make([]byte, 10<<20)...)
	check := func(name string, fields []reqField, files []reqFile, want string) {
		t.Run(name, func(t *testing.T) {
			f0, i0, r0 := len(s.files()), s.imageRows(), len(must(s.st.Requirements(s.pid)))
			w := s.postReqForm(fmt.Sprintf("/projects/%d/requirements", s.pid), fields, files)
			body := w.Body.String()
			if w.Code != http.StatusUnprocessableEntity || !strings.Contains(body, want) {
				t.Fatalf("%d, want %q: %s", w.Code, want, body)
			}
			for _, k := range []string{"My title", "the text", "a test", "kept caption", "chosen again"} {
				if !strings.Contains(body, k) {
					t.Errorf("form lost %q", k)
				}
			}
			if len(s.files()) != f0 || s.imageRows() != i0 || len(must(s.st.Requirements(s.pid))) != r0 {
				t.Error("something was saved")
			}
		})
	}
	flds := func(extra ...reqField) []reqField {
		return base("My title", append([]reqField{{"upload_caption_1", "kept caption"}}, extra...)...)
	}
	check("wrong kind", flds(), []reqFile{{"upload_file_0", "a.txt", []byte("hello")}, {"upload_file_1", "b.png", good}}, "a.txt")
	check("too big", flds(), []reqFile{{"upload_file_0", "huge.png", big}}, "huge.png: the image is bigger than 10 MB")
	var eleven []reqFile
	for i := 0; i < 11; i++ {
		eleven = append(eleven, reqFile{fmt.Sprintf("upload_file_%d", i+1), "x.png", pngBytes(t, 4, 4, i+20)})
	}
	check("eleven", flds(), eleven, "10 pictures at most")
	check("caption without file", flds(reqField{"upload_caption_2", "lonely"}), nil, "upload row 3")

	t.Run("too much in total keeps later fields", func(t *testing.T) {
		s.srv.uploadLimit = 1 << 20
		defer func() { s.srv.uploadLimit = maxUploadBytes }()
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		mw.WriteField("title", "My title")
		fw, _ := mw.CreateFormFile("upload_file_0", "a.png")
		fw.Write(append(pngBytes(t, 4, 4, 1), make([]byte, 2<<20)...))
		for _, f := range base("My title", reqField{"upload_caption_1", "kept caption"})[1:] {
			mw.WriteField(f.k, f.v)
		}
		mw.Close()
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/projects/%d/requirements", s.pid), &b)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		w := s.roundTrip(req)
		body := w.Body.String()
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "in total") || !strings.Contains(body, "kept caption") || !strings.Contains(body, "a test") {
			t.Fatalf("%d %s", w.Code, body)
		}
		if len(s.files()) != 0 {
			t.Fatal("file stored")
		}
	})

	t.Run("image folder away", func(t *testing.T) {
		s := newPicSetup(t)
		s.srv.cfg.Images = images.New(t.TempDir())
		w := s.postReqForm(fmt.Sprintf("/projects/%d/requirements", s.pid), base("My title"), []reqFile{{"upload_file_0", "a.png", good}})
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "nothing was saved") || !strings.Contains(w.Body.String(), "My title") {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		if w := s.postReqForm(fmt.Sprintf("/projects/%d/requirements", s.pid), base("My title"), nil); w.Code != http.StatusSeeOther {
			t.Fatalf("save without files: %d", w.Code)
		}
	})
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestRequirementPicturesForeignAndRoutes(t *testing.T) {
	s := newPicSetup(t)
	p2 := s.project("two")
	w2, _ := s.worker("W2", p2)
	sid2 := s.openSession(p2, w2)
	s.postImages(sid2, "x", []upFile{{"f.png", pngBytes(t, 4, 4, 77)}}, false)
	foreign := must(s.st.Messages(sid2))[0].Images[0]
	w := s.postReqForm(fmt.Sprintf("/projects/%d/requirements", s.pid), base("T", reqField{"session_image", itoa(foreign.ID)}), nil)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "not from one of this project") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	n := s.create(base("Own", reqField{"upload_caption_0", "c"}), []reqFile{{"upload_file_0", "o.png", pngBytes(t, 8, 8, 1)}})
	if w := s.get(s.path(n) + "/images/" + itoa(foreign.ID)); w.Code != http.StatusNotFound {
		t.Fatalf("not on the requirement: %d", w.Code)
	}
	id := s.req(n).Draft.Pictures[0].ID
	s.closeBrowser()
	w3 := s.get(s.path(n) + "/images/" + itoa(id))
	if w3.Code != http.StatusSeeOther || !strings.Contains(w3.Header().Get("Location"), "login") {
		t.Fatalf("signed out: %d %v", w3.Code, w3.Header())
	}
}

func TestRequirementPicturesFormAndReturn(t *testing.T) {
	s := newPicSetup(t)
	si := s.sessionImage(5)
	body := s.get(fmt.Sprintf("/projects/%d/requirements/new", s.pid)).Body.String()
	for _, want := range []string{`enctype="multipart/form-data"`, `name="pictures"`, `loading="lazy"`, fmt.Sprintf("/sessions/%d/images/%d", s.sid, si.ID), "10 MB"} {
		if !strings.Contains(body, want) {
			t.Errorf("form lacks %q", want)
		}
	}
	if !regexp.MustCompile(`<details class="pic-more">`).MatchString(body) {
		t.Error("no more-uploads details")
	}
	w := s.postReqForm(fmt.Sprintf("/projects/%d/requirements", s.pid), base("Ret", reqField{"return", "/requirements"}), nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/requirements" {
		t.Fatalf("return: %d %v", w.Code, w.Header())
	}
}
