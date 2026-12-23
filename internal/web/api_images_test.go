package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/images"
)

type apiImageSetup struct {
	imageSetup
	wk *fakeworker.Worker
}

func newAPIImageSetup(t *testing.T) apiImageSetup {
	h := newHarness(t)
	pid := h.project("p")
	wid, wk := h.worker("W", pid)
	return apiImageSetup{imageSetup{h, pid, wid, h.openSession(pid, wid), h.srv.cfg.Images.Dir()}, wk}
}

func TestWorkerImageAPI(t *testing.T) {
	t.Run("claim lists images in order and each is fetched intact", func(t *testing.T) {
		s := newAPIImageSetup(t)
		a, b, c := pngBytes(t, 5, 4, 1), pngBytes(t, 6, 4, 2), pngBytes(t, 7, 4, 3)
		s.postImages(s.sid, "first", []upFile{{"a.png", a}}, false)
		s.postImages(s.sid, "", []upFile{{"b.png", b}, {"c.png", c}}, false)
		claim := s.mustClaim(s.wk)
		ms := claim.Write.Messages
		if len(ms) != 2 || len(ms[0].Images) != 1 || len(ms[1].Images) != 2 {
			t.Fatalf("messages: %+v", ms)
		}
		if ms[1].Text == "" || !strings.Contains(ms[1].Text, "only images") {
			t.Fatalf("image-only text: %q", ms[1].Text)
		}
		if ms[1].Images[0].Name != "b.png" || ms[1].Images[1].Name != "c.png" {
			t.Fatalf("order: %+v", ms[1].Images)
		}
		for i, want := range [][]byte{b, c} {
			im := ms[1].Images[i]
			r, err := s.wk.FetchImage(claim.RunID, im.ID)
			if err != nil || r.Status != 200 {
				t.Fatalf("fetch: %v %v", r.Status, err)
			}
			sum := sha256.Sum256(r.Body)
			if string(r.Body) != string(want) || int64(len(r.Body)) != im.Size || hex.EncodeToString(sum[:]) != im.SHA256 || im.Type != "image/png" {
				t.Fatalf("image %d differs: %+v", i, im)
			}
		}
	})

	t.Run("an older worker that ignores images still works", func(t *testing.T) {
		s := newAPIImageSetup(t)
		s.postImages(s.sid, "plain", nil, false)
		s.postImages(s.sid, "pic", []upFile{{"a.png", pngBytes(t, 3, 3, 1)}}, false)
		r, err := s.wk.Do(http.MethodPost, "/api/worker/claim", map[string]any{"wait_seconds": 0})
		if err != nil || r.Status != 200 {
			t.Fatal(r, err)
		}
		var old struct {
			RunID int64 `json:"run_id"`
			Write struct {
				Messages []struct {
					Text string `json:"text"`
				} `json:"messages"`
			} `json:"write"`
		}
		if err := json.Unmarshal(r.Body, &old); err != nil || len(old.Write.Messages) != 2 {
			t.Fatal(err, string(r.Body))
		}
		var raw struct {
			Write struct {
				Messages []map[string]any `json:"messages"`
			} `json:"write"`
		}
		json.Unmarshal(r.Body, &raw)
		if _, has := raw.Write.Messages[0]["images"]; has {
			t.Fatal("a message without images has an images field")
		}
		if rr, _ := s.wk.Renew(old.RunID); rr.Status != 200 {
			t.Fatal(rr)
		}
		if rr, _ := s.wk.Report(old.RunID, fakeworker.Report{Outcome: "failure", Summary: "x"}); rr.Status != 200 {
			t.Fatal(rr)
		}
	})

	t.Run("not in the task, sent after the claim, other worker, ended run, no token, browser", func(t *testing.T) {
		s := newAPIImageSetup(t)
		s.postImages(s.sid, "m", []upFile{{"a.png", pngBytes(t, 3, 3, 1)}}, false)
		pid2 := s.project("q")
		wid2, wk2 := s.worker("V", pid2)
		sid2 := s.openSession(pid2, wid2)
		s.postImages(sid2, "other", []upFile{{"o.png", pngBytes(t, 3, 3, 9)}}, false)
		other := s.mustClaim(wk2)
		otherImg := other.Write.Messages[0].Images[0]

		claim := s.mustClaim(s.wk)
		mine := claim.Write.Messages[0].Images[0]
		s.postImages(s.sid, "later", []upFile{{"l.png", pngBytes(t, 3, 3, 5)}}, false)
		var later int64
		for _, m := range s.messages() {
			if m.Text == "later" {
				later = m.Images[0].ID
			}
		}
		code := func(w *fakeworker.Worker, run, img int64) (int, string) {
			r, err := w.FetchImage(run, img)
			if err != nil {
				t.Fatal(err)
			}
			return r.Status, r.Err().Error
		}
		if st, c := code(s.wk, claim.RunID, otherImg.ID); st != 404 || c != "no_such_image" {
			t.Fatalf("other session: %d %s", st, c)
		}
		if st, c := code(s.wk, claim.RunID, later); st != 404 || c != "no_such_image" {
			t.Fatalf("after claim: %d %s", st, c)
		}
		if st, c := code(s.wk, claim.RunID, 99999); st != 404 || c != "no_such_image" {
			t.Fatalf("unknown: %d %s", st, c)
		}
		if st, _ := code(wk2, claim.RunID, mine.ID); st != 403 {
			t.Fatalf("other worker: %d", st)
		}
		if st, _ := code(fakeworker.New(s.url(), ""), claim.RunID, mine.ID); st != 401 {
			t.Fatalf("no token: %d", st)
		}
		w := s.get(fmt.Sprintf("/api/worker/runs/%d/images/%d", claim.RunID, mine.ID))
		if w.Code == 200 {
			t.Fatal("a browser got the image through the worker API")
		}
		s.wk.Report(claim.RunID, fakeworker.Report{Outcome: "failure", Summary: "x"})
		if st, _ := code(s.wk, claim.RunID, mine.ID); st != 409 {
			t.Fatalf("ended: %d", st)
		}
	})

	t.Run("missing file gives 503 and the claim is not affected", func(t *testing.T) {
		s := newAPIImageSetup(t)
		s.postImages(s.sid, "m", []upFile{{"a.png", pngBytes(t, 3, 3, 1)}}, false)
		for _, f := range s.files() {
			os.Remove(filepath.Join(s.dir, f))
		}
		claim := s.mustClaim(s.wk)
		r, _ := s.wk.FetchImage(claim.RunID, claim.Write.Messages[0].Images[0].ID)
		if r.Status != 503 || r.Err().Error != "image_unavailable" {
			t.Fatal(r)
		}
	})

	t.Run("hanging folder gives 503 within the limit, claim answers at once", func(t *testing.T) {
		s := newAPIImageSetup(t)
		s.postImages(s.sid, "m", []upFile{{"a.png", pngBytes(t, 3, 3, 1)}}, false)
		s.srv.cfg.Images.SetLimits(300*time.Millisecond, 300*time.Millisecond)
		marker := filepath.Join(s.dir, images.MarkerName)
		os.Remove(marker)
		if err := syscall.Mkfifo(marker, 0o644); err != nil {
			t.Skip("no named pipes:", err)
		}
		t.Cleanup(func() {
			if f, err := os.OpenFile(marker, os.O_RDWR, 0); err == nil {
				f.Close()
			}
		})
		start := time.Now()
		claim := s.mustClaim(s.wk)
		if time.Since(start) > time.Second {
			t.Fatalf("claim took %v", time.Since(start))
		}
		start = time.Now()
		r, _ := s.wk.FetchImage(claim.RunID, claim.Write.Messages[0].Images[0].ID)
		if r.Status != 503 || r.Err().Error != "image_unavailable" || time.Since(start) > 3*time.Second {
			t.Fatal(r, time.Since(start))
		}
	})

	t.Run("a worker's fetch gets its image while a browser loads 30", func(t *testing.T) {
		s := newAPIImageSetup(t)
		for m := 0; m < 3; m++ {
			var fs []upFile
			for i := 0; i < 10; i++ {
				fs = append(fs, upFile{fmt.Sprintf("i%d.png", i), pngBytes(t, 3+i, 3+m, m*10+i)})
			}
			if w := s.postImages(s.sid, "m", fs, false); w.Code != http.StatusSeeOther {
				t.Fatal(w.Code)
			}
		}
		claim := s.mustClaim(s.wk)
		var wg sync.WaitGroup
		for _, m := range s.messages() {
			for _, im := range m.Images {
				wg.Add(1)
				go func() {
					defer wg.Done()
					s.get(s.imageURL(im))
				}()
			}
		}
		for _, m := range claim.Write.Messages {
			for _, im := range m.Images {
				wg.Add(1)
				go func() {
					defer wg.Done()
					r, err := s.wk.FetchImage(claim.RunID, im.ID)
					if err != nil || r.Status != 200 || int64(len(r.Body)) != im.Size {
						t.Errorf("fetch %d: %v %v", im.ID, r.Status, err)
					}
				}()
			}
		}
		wg.Wait()
	})
}
