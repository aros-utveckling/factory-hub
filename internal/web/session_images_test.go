package web

import (
	"bytes"
	"database/sql"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

type upFile struct {
	name string
	data []byte
}

func pngBytes(t testing.TB, w, h, seed int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	im.Set(0, 0, color.RGBA{uint8(seed), uint8(seed >> 8), 7, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func multipartBody(text string, files []upFile) (string, []byte) {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	mw.WriteField("text", text)
	for _, f := range files {
		fw, _ := mw.CreateFormFile("images", f.name)
		fw.Write(f.data)
	}
	mw.Close()
	return mw.FormDataContentType(), b.Bytes()
}

// postImages sends a multipart message the way a browser does.
func (h *harness) postImages(sid int64, text string, files []upFile, htmx bool) *httptest.ResponseRecorder {
	h.t.Helper()
	ct, body := multipartBody(text, files)
	req := httptest.NewRequest(http.MethodPost, "/sessions/"+itoa(sid)+"/messages", bytes.NewReader(body))
	req.Header.Set("Content-Type", ct)
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	return h.roundTrip(req)
}

// imageSetup is an open session with a worker.
type imageSetup struct {
	*harness
	pid, wid, sid int64
	dir           string
}

func newImageSetup(t *testing.T) imageSetup {
	h := newHarness(t)
	pid := h.project("p")
	wid, _ := h.worker("W", pid)
	return imageSetup{h, pid, wid, h.openSession(pid, wid), h.srv.cfg.Images.Dir()}
}

// files lists the image files in the folder, not the marker.
func (s imageSetup) files() []string {
	es, _ := os.ReadDir(s.dir)
	var out []string
	for _, e := range es {
		if e.Name() != images.MarkerName {
			out = append(out, e.Name())
		}
	}
	return out
}

func (s imageSetup) messages() []store.Message {
	ms, err := s.st.Messages(s.sid)
	if err != nil {
		s.t.Fatal(err)
	}
	return ms
}

func (s imageSetup) imageURL(im store.Image) string {
	return fmt.Sprintf("/sessions/%d/images/%d", s.sid, im.ID)
}

func TestImages(t *testing.T) {
	t.Run("T105: two images on one message, then one image without text", func(t *testing.T) {
		s := newImageSetup(t)
		a, b, c := pngBytes(t, 20, 10, 1), pngBytes(t, 30, 30, 2), pngBytes(t, 5, 5, 3)
		if w := s.postImages(s.sid, "Look at these", []upFile{{"a.png", a}, {"b.png", b}}, false); w.Code != http.StatusSeeOther {
			t.Fatalf("send = %d %s", w.Code, w.Body.String())
		}
		if w := s.postImages(s.sid, "", []upFile{{"c.png", c}}, true); w.Code != http.StatusOK || w.Header().Get("X-Send-Refused") != "" {
			t.Fatalf("htmx send = %d %s", w.Code, w.Body.String())
		}
		ms := s.messages()
		if len(ms) != 2 || ms[0].Text != "Look at these" || len(ms[0].Images) != 2 || ms[1].Text != "" || len(ms[1].Images) != 1 {
			t.Fatalf("messages: %+v", ms)
		}
		page := s.get("/sessions/" + itoa(s.sid)).Body.String()
		for i, want := range [][]byte{a, b, c} {
			im := append(append([]store.Image{}, ms[0].Images...), ms[1].Images...)[i]
			if !strings.Contains(page, `href="`+s.imageURL(im)+`"`) {
				t.Fatalf("page lacks image %d", i)
			}
			w := s.get(s.imageURL(im))
			if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), want) || w.Header().Get("Content-Type") != "image/png" {
				t.Fatalf("image %d: %d %s", i, w.Code, w.Header())
			}
		}
	})

	t.Run("T106: wrong files are refused", func(t *testing.T) {
		big := append(pngBytes(t, 4, 4, 1), make([]byte, 10<<20)...)
		var eleven []upFile
		for i := 0; i < 11; i++ {
			eleven = append(eleven, upFile{fmt.Sprintf("p%d.png", i), pngBytes(t, 4, 4, i)})
		}
		cases := []struct {
			name  string
			files []upFile
			want  string // in the problem text
		}{
			{"text file named png", []upFile{{"notes.png", []byte("just words")}}, "notes.png"},
			{"too big", []upFile{{"huge.png", big}}, "huge.png: the image is bigger than 10 MB"},
			{"eleven images", eleven, "10 images at most"},
		}
		for _, htmx := range []bool{false, true} {
			for _, c := range cases {
				t.Run(fmt.Sprintf("%s htmx=%v", c.name, htmx), func(t *testing.T) {
					s := newImageSetup(t)
					w := s.postImages(s.sid, "my careful text", c.files, htmx)
					body := w.Body.String()
					if !strings.Contains(body, c.want) {
						t.Fatalf("answer lacks %q: %d %s", c.want, w.Code, body)
					}
					if htmx {
						if w.Code != http.StatusOK || w.Header().Get("HX-Retarget") == "" || w.Header().Get("HX-Reswap") == "" || w.Header().Get("X-Send-Refused") == "" {
							t.Fatalf("htmx answer: %d %v", w.Code, w.Header())
						}
					} else if w.Code != http.StatusUnprocessableEntity || !strings.Contains(body, ">my careful text</textarea>") {
						t.Fatalf("plain answer lacks the text: %d", w.Code)
					}
					if len(s.messages()) != 0 || len(s.files()) != 0 {
						t.Fatalf("something was kept: %v", s.files())
					}
					var n int
					s.st.DB().QueryRow(`SELECT COUNT(*) FROM images`).Scan(&n)
					if n != 0 {
						t.Fatalf("%d image rows", n)
					}
				})
			}
		}
	})

	t.Run("T106: today's refusals also go to the box for htmx", func(t *testing.T) {
		s := newImageSetup(t)
		w := s.postImages(s.sid, "  ", nil, true)
		if w.Code != http.StatusOK || w.Header().Get("X-Send-Refused") == "" || !strings.Contains(w.Body.String(), "empty") {
			t.Fatalf("empty: %d %v %s", w.Code, w.Header(), w.Body.String())
		}
		req := httptest.NewRequest(http.MethodPost, "/sessions/"+itoa(s.sid)+"/messages", strings.NewReader("text=hi"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		s.srv.Handler() // keep the harness cookie
		s.st.CloseSession(s.sid, "user:42")
		w = s.roundTrip(req)
		if w.Code != http.StatusOK || w.Header().Get("HX-Retarget") == "" || !strings.Contains(w.Body.String(), "closed") {
			t.Fatalf("closed: %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("T107: images need sign-in", func(t *testing.T) {
		s := newImageSetup(t)
		s.postImages(s.sid, "x", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}}, false)
		im := s.messages()[0].Images[0]
		_, wk := s.worker("W2", s.pid)
		for _, auth := range []string{"", "Bearer " + wk.Token} {
			req := httptest.NewRequest(http.MethodGet, s.imageURL(im), nil)
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			w := httptest.NewRecorder()
			s.srv.Handler().ServeHTTP(w, req)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" || strings.Contains(w.Header().Get("Content-Type"), "image") {
				t.Fatalf("auth %q: %d %v", auth, w.Code, w.Header())
			}
		}
	})

	t.Run("T121: a missing image folder breaks nothing and comes back", func(t *testing.T) {
		s := newImageSetup(t)
		img := pngBytes(t, 8, 8, 9)
		s.postImages(s.sid, "first", []upFile{{"a.png", img}}, false)
		im := s.messages()[0].Images[0]
		away := s.dir + ".away"
		if err := os.Rename(s.dir, away); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"/", "/sessions", "/tasks", "/sessions/" + itoa(s.sid), "/sessions/" + itoa(s.sid) + "/live"} {
			if w := s.get(p); w.Code != http.StatusOK {
				t.Fatalf("GET %s = %d", p, w.Code)
			}
		}
		if w := s.get(s.imageURL(im)); w.Code != http.StatusServiceUnavailable || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("image: %d %v", w.Code, w.Header())
		}
		w := s.postImages(s.sid, "with picture", []upFile{{"b.png", img}}, false)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "image folder is not available") || !strings.Contains(w.Body.String(), "with picture") {
			t.Fatalf("send image: %d %s", w.Code, w.Body.String())
		}
		if w := s.postImages(s.sid, "text only", nil, false); w.Code != http.StatusSeeOther {
			t.Fatalf("text send: %d", w.Code)
		}
		_, wk := s.worker("W3", s.pid)
		_ = wk
		if len(s.messages()) != 2 {
			t.Fatalf("messages: %+v", s.messages())
		}
		if err := os.Rename(away, s.dir); err != nil {
			t.Fatal(err)
		}
		if w := s.get(s.imageURL(im)); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), img) {
			t.Fatalf("image after return: %d", w.Code)
		}
		if len(s.files()) != 1 {
			t.Fatalf("files: %v", s.files())
		}
	})
}

func TestImageHeadersAndCaching(t *testing.T) {
	s := newImageSetup(t)
	s.postImages(s.sid, "x", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}}, false)
	w := s.get(s.imageURL(s.messages()[0].Images[0]))
	h := w.Header()
	if w.Code != 200 || h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") ||
		!strings.HasPrefix(h.Get("Cache-Control"), "private, max-age=") {
		t.Fatalf("headers: %d %v", w.Code, h)
	}
}

func TestImageSizesAndLazy(t *testing.T) {
	s := newImageSetup(t)
	s.postImages(s.sid, "x", []upFile{{"wide.png", pngBytes(t, 600, 300, 1)}, {"tall.png", pngBytes(t, 100, 400, 2)}, {"small.png", pngBytes(t, 50, 40, 3)}}, false)
	for _, page := range []string{s.get("/sessions/" + itoa(s.sid)).Body.String(), s.get("/sessions/" + itoa(s.sid) + "/live").Body.String()} {
		imgs := regexp.MustCompile(`<img [^>]*>`).FindAllString(page, -1)
		if len(imgs) != 3 {
			t.Fatalf("%d imgs", len(imgs))
		}
		for i, want := range []string{`width="240" height="120"`, `width="60" height="240"`, `width="50" height="40"`} {
			if !strings.Contains(imgs[i], want) || !strings.Contains(imgs[i], `loading="lazy"`) {
				t.Fatalf("img %d = %s, want %s", i, imgs[i], want)
			}
		}
	}
	if w, h := fitImage(1, 5000); w != 1 || h != 240 {
		t.Fatalf("thin: %d %d", w, h)
	}
}

func TestImagesManyAtOnce(t *testing.T) {
	s := newImageSetup(t)
	want := map[string][]byte{}
	n := 0
	for m := 0; m < 3; m++ {
		var fs []upFile
		for i := 0; i < 10; i++ {
			n++
			fs = append(fs, upFile{fmt.Sprintf("i%d.png", n), pngBytes(t, n, 3, n)})
		}
		if w := s.postImages(s.sid, "m", fs, false); w.Code != http.StatusSeeOther {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	var all []store.Image
	for _, m := range s.messages() {
		all = append(all, m.Images...)
	}
	var wg sync.WaitGroup
	for _, im := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := s.get(s.imageURL(im))
			if w.Code != 200 || w.Body.Len() != int(im.Size) {
				t.Errorf("image %d: %d", im.ID, w.Code)
			}
		}()
	}
	wg.Wait()
	_ = want
	if len(all) != 30 {
		t.Fatalf("%d images", len(all))
	}
}

func TestImagesHangingFolder(t *testing.T) {
	s := newImageSetup(t)
	s.postImages(s.sid, "x", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}}, false)
	im := s.messages()[0].Images[0]
	s.srv.cfg.Images.SetLimits(300*time.Millisecond, 300*time.Millisecond)
	marker := filepath.Join(s.dir, images.MarkerName)
	os.Remove(marker)
	if err := syscall.Mkfifo(marker, 0o644); err != nil {
		t.Skip("no named pipes:", err)
	}
	t.Cleanup(func() { // let the blocked opens finish
		if f, err := os.OpenFile(marker, os.O_RDWR, 0); err == nil {
			f.Close()
		}
	})
	start := time.Now()
	for _, p := range []string{"/", "/tasks", "/sessions/" + itoa(s.sid), "/sessions/" + itoa(s.sid) + "/live"} {
		if w := s.get(p); w.Code != 200 {
			t.Fatalf("GET %s = %d", p, w.Code)
		}
	}
	if time.Since(start) > time.Second {
		t.Fatalf("pages were slow: %v", time.Since(start))
	}
	start = time.Now()
	if w := s.get(s.imageURL(im)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("image: %d", w.Code)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("image took %v", time.Since(start))
	}
	if w := s.postImages(s.sid, "plain", nil, false); w.Code != http.StatusSeeOther {
		t.Fatalf("text send: %d", w.Code)
	}
	if w := s.postImages(s.sid, "pic", []upFile{{"b.png", pngBytes(t, 4, 4, 2)}}, false); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("image send: %d", w.Code)
	}
}

func TestImagesUnmountedFolder(t *testing.T) {
	s := newImageSetup(t)
	empty := t.TempDir()
	s.srv.cfg.Images = images.New(empty)
	w := s.postImages(s.sid, "keep me", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}}, false)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "not available") || !strings.Contains(w.Body.String(), "keep me") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if es, _ := os.ReadDir(empty); len(es) != 0 || len(s.messages()) != 0 {
		t.Fatalf("something was written: %v", es)
	}
}

func TestImageOfAnotherSession(t *testing.T) {
	s := newImageSetup(t)
	s.postImages(s.sid, "x", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}}, false)
	im := s.messages()[0].Images[0]
	p2 := s.project("two")
	w2, _ := s.worker("W2", p2)
	sid2 := s.openSession(p2, w2)
	if w := s.get(fmt.Sprintf("/sessions/%d/images/%d", sid2, im.ID)); w.Code != http.StatusNotFound {
		t.Fatalf("got %d", w.Code)
	}
}

func TestImageDatabaseFailureAfterSaving(t *testing.T) {
	s := newImageSetup(t)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(s.dir2(), "factory-hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER boom BEFORE INSERT ON message_images BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	w := s.postImages(s.sid, "x", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}}, false)
	if w.Code < 400 || len(s.messages()) != 0 || len(s.files()) != 0 {
		t.Fatalf("%d, messages %d, files %v", w.Code, len(s.messages()), s.files())
	}
}

func (h *harness) dir2() string { return h.dir }

func TestImageTotalLimit(t *testing.T) {
	s := newImageSetup(t)
	s.srv.uploadLimit = 1 << 20
	w := s.postImages(s.sid, "keep", []upFile{{"a.png", make([]byte, 700<<10)}, {"b.png", make([]byte, 700<<10)}}, false)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "in total") || len(s.messages()) != 0 || len(s.files()) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestSlowImageUploadIsNotCut(t *testing.T) {
	s := newImageSetup(t)
	srv := httptest.NewUnstartedServer(s.srv.Handler())
	srv.Config.ReadTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	slow := func(path, ct string, body []byte) (*http.Response, error) {
		pr, pw := io.Pipe()
		go func() {
			step := len(body)/4 + 1
			for i := 0; i < len(body); i += step {
				pw.Write(body[i:min(len(body), i+step)])
				time.Sleep(200 * time.Millisecond)
			}
			pw.Close()
		}()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, pr)
		req.Header.Set("Content-Type", ct)
		req.AddCookie(s.cookie)
		return client.Do(req)
	}
	ct, body := multipartBody("slow", []upFile{{"a.png", pngBytes(t, 4, 4, 1)}})
	resp, err := slow("/sessions/"+itoa(s.sid)+"/messages", ct, body)
	if err != nil || resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("slow upload: %v %v", resp, err)
	}
	resp.Body.Close()
	if len(s.messages()) != 1 {
		t.Fatalf("messages: %d", len(s.messages()))
	}
	resp, err = slow("/sessions/"+itoa(s.sid)+"/messages", "application/x-www-form-urlencoded", []byte(url.Values{"text": {strings.Repeat("a", 400)}}.Encode()))
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusSeeOther {
			t.Fatal("a slow plain post was not cut off")
		}
	}
	if len(s.messages()) != 1 {
		t.Fatalf("messages: %d", len(s.messages()))
	}
}
